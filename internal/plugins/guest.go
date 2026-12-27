package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

// The hand-rolled ABI of ADR-0058 decision 3, host side. It is small enough to
// state in full:
//
//	EXPORTS the guest provides
//	  obelo_alloc(size u32) -> ptr u32   the host asks the guest for a buffer
//	  obelo_free(ptr u32)                the host gives one back
//	  <call>(ptr u32, len u32) -> i64    one per contract call: (ptr<<32 | len)
//	                                     of the JSON response, or 0
//	  last_error() -> i64                (ptr<<32 | len) of why the last call
//	                                     answered 0
//
//	IMPORTS the host provides, in module "obelo"
//	  http_fetch(ptr u32, len u32) -> i64  a FetchRequest in, a FetchResponse out,
//	                                       in a buffer the GUEST allocated
//	  log(level u32, ptr u32, len u32)     a line, prefixed with the Plugin id
//
// THE GUEST OWNS EVERY BUFFER ON BOTH SIDES. The host never fabricates a guest
// pointer: it calls obelo_alloc, writes, and frees. That is what makes a guest
// able to refuse a pointer it did not hand out, and it is why http_fetch calls
// back into obelo_alloc from inside the host function rather than inventing an
// address.
//
// A response is read out of guest memory BEFORE it is freed. Memory().Read
// returns a VIEW of the guest's linear memory, not a copy, so unmarshaling after
// the free would read a buffer the guest has been told it may reuse.

// The three fixed exports, plus the module name the host functions live under.
const (
	exportAlloc     = "obelo_alloc"
	exportFree      = "obelo_free"
	exportLastError = "last_error"

	// exportDeliver is the Event sink Extension point's one contract call
	// (pluginapi.EventSink.Deliver). A SinkDeliverRequest in, a
	// SinkDeliverResponse out.
	exportDeliver = "deliver"

	// hostModule is the namespace the host functions are imported from. A module
	// importing anything but this and wasi_snapshot_preview1 is refused at load,
	// before it is instantiated.
	hostModule = "obelo"

	// wasiModule is instantiated because a stock-Go guest imports it for its clock
	// and its random source and will not load without it — and then every
	// capability inside it is simply never configured (ADR-0058 decision 4).
	wasiModule = "wasi_snapshot_preview1"
)

// Log levels for the log host function. A guest passes the number; anything else
// is read as info, because a bad level is not worth losing the line over.
const (
	LogDebug uint32 = 0
	LogInfo  uint32 = 1
	LogWarn  uint32 = 2
	LogError uint32 = 3
)

// errNoExport is what a call into a function the module does not export answers.
var errNoExport = errors.New("the module does not export that call")

// errGuestRefused is a guest that RAN TO COMPLETION and answered the ABI's `0`
// with a sentence in last_error(): the module was entered, it did its work, it
// decided the call could not be answered, and it came back to say so. That is a
// different fact from a trap, a deadline kill or a response that is not the
// contract's shape, all of which say the instance is unusable, and
// callGuestUnder's policy is where the difference is spent.
//
// It is a SENTINEL rather than a string match, and the message it wraps is
// byte-for-byte what it always was — "the guest refused the call: <detail>" —
// because that sentence is on the Plugins screen and in operators' logs.
var errGuestRefused = errors.New("the guest refused the call")

// compiled is one Plugin's runtime and the module compiled into it. Compiling is
// the expensive half — 43 ms for a TinyGo guest, 606 ms for a stock-Go one — so it
// happens once, at load, and every instance after a trap or a deadline kill is
// rebuilt from this artifact in well under two milliseconds (ADR-0058 decision 7).
type compiled struct {
	rt     wazero.Runtime
	module wazero.CompiledModule
}

// compilationCache is ONE in-memory compilation cache for this whole process,
// shared by every Plugin's runtime (wazero supports exactly that, and it is what
// the type is for).
//
// Compiling a stock-Go guest is the expensive half — measured at ~670 ms for the
// bundled TMDB module, against ~20 ms when the cache answers — and this server
// compiles the SAME module far more often than once. Every install, uninstall,
// enable, disable and settings save goes through the Manager's rebuild-and-swap,
// which re-reads the whole plugins directory and recompiles EVERY module in it
// (that is deliberate: "a rebuild produces what a reboot would"). With the seven
// Bundled plugins of ADR-0059 that is about five seconds of recompilation each
// time an Admin flicks a switch, for bytes that did not change.
//
// It is keyed by the module's own bytes, so two Plugins that happen to ship the
// same module share the compiled code and a Plugin whose module was REPLACED
// compiles afresh — which is what the boot-time re-assert needs.
//
// It holds compiled code for the lifetime of the process, which is bounded by the
// number of DISTINCT modules a server has: a handful. It is created lazily so a
// binary that never loads a Plugin never allocates one.
var compilationCache = sync.OnceValue(wazero.NewCompilationCache)

// guestMemoryLimitPages caps one guest's linear memory: 4096 pages of 64 KiB, 256 MiB.
// wazero's default is 65536 pages (4 GiB), and a guest's pages are the host's own
// memory, so an uncapped guest that grows and touches them takes the whole server
// process down with the OOM killer — no strike, no rebuild. The stock-Go bundled
// modules run in a few tens of MiB; 256 MiB leaves an order of magnitude of headroom
// for a legitimate author and a bounded worst case per instance (an install probe runs
// beside the live one). A module whose declared MINIMUM is above the cap is refused when it
// is compiled; a declared MAXIMUM above it is clamped. One that grows past the cap is
// told so by memory.grow (-1), which a Go or Rust runtime turns into its own
// out-of-memory trap, a strike like any other.
const guestMemoryLimitPages = 4096

// Bounds on a guest's WebAssembly tables. wazero's WithMemoryLimitPages bounds
// linear memory only; without table caps, a tiny module can declare or
// table.grow a huge funcref/externref table and force the host to allocate
// hundreds of MiB. Every Go-compiled plugin uses a single fixed indirect-call
// table of ~6–7k entries with no declared maximum; clamping omitted maximums to
// the declared minimum keeps those modules working while preventing unbounded
// table.grow at runtime.
const (
	guestMaxTables       = 4
	guestMaxTableEntries = 65536
)

// boundWasmTables inspects a module's WebAssembly Table section (section id 4)
// before compilation: it refuses modules with too many tables or declared table
// sizes above guestMaxTableEntries, and writes an explicit maximum equal to min
// onto any table that omitted one so table.grow cannot expand it unboundedly.
func boundWasmTables(wasm []byte) ([]byte, error) {
	if len(wasm) < 8 || string(wasm[:4]) != "\x00asm" {
		return wasm, nil // let wazero report invalid header
	}
	pos := 8
	for pos < len(wasm) {
		secID := wasm[pos]
		pos++
		secLen, next, ok := readU32LEB(wasm, pos)
		if !ok || uint64(next)+uint64(secLen) > uint64(len(wasm)) {
			return wasm, nil // malformed section; let wazero report it
		}
		secStart := next
		secEnd := secStart + int(secLen)
		if secID == 4 {
			rebuilt, err := checkAndBoundTableSection(wasm[secStart:secEnd])
			if err != nil {
				return nil, err
			}
			out := make([]byte, 0, len(wasm)+len(rebuilt))
			out = append(out, wasm[:pos-1]...)
			out = append(out, 4)
			out = append(out, appendU32LEB(nil, uint32(len(rebuilt)))...)
			out = append(out, rebuilt...)
			out = append(out, wasm[secEnd:]...)
			return out, nil
		}
		pos = secEnd
	}
	return wasm, nil
}

func checkAndBoundTableSection(sec []byte) ([]byte, error) {
	count, pos, ok := readU32LEB(sec, 0)
	if !ok {
		return nil, fmt.Errorf("malformed wasm table section")
	}
	if count > guestMaxTables {
		return nil, fmt.Errorf("the module declares %d tables, over the limit of %d", count, guestMaxTables)
	}
	out := appendU32LEB(nil, count)
	var totalMax uint64
	for i := uint32(0); i < count; i++ {
		if pos+2 > len(sec) {
			return nil, fmt.Errorf("truncated wasm table definition")
		}
		refType := sec[pos]
		flags := sec[pos+1]
		pos += 2
		if flags != 0x00 && flags != 0x01 {
			return nil, fmt.Errorf("unsupported wasm table limit flags 0x%02x", flags)
		}
		minEntries, next, ok := readU32LEB(sec, pos)
		if !ok {
			return nil, fmt.Errorf("malformed wasm table minimum")
		}
		pos = next
		maxEntries := minEntries
		if flags == 0x01 {
			mx, next2, ok := readU32LEB(sec, pos)
			if !ok {
				return nil, fmt.Errorf("malformed wasm table maximum")
			}
			pos = next2
			if mx < minEntries {
				return nil, fmt.Errorf("wasm table maximum %d is less than minimum %d", mx, minEntries)
			}
			maxEntries = mx
		}
		if minEntries > guestMaxTableEntries {
			return nil, fmt.Errorf("the module declares a table of %d entries, over the limit of %d", minEntries, guestMaxTableEntries)
		}
		if maxEntries > guestMaxTableEntries {
			return nil, fmt.Errorf("the module declares a table maximum of %d entries, over the limit of %d", maxEntries, guestMaxTableEntries)
		}
		totalMax += uint64(maxEntries)
		if totalMax > guestMaxTableEntries {
			return nil, fmt.Errorf("the module's tables total %d entries, over the limit of %d", totalMax, guestMaxTableEntries)
		}
		// Always emit flags=0x01 (min + max) so tables that omitted a maximum
		// are clamped to min and cannot be grown via table.grow.
		out = append(out, refType, 0x01)
		out = appendU32LEB(out, minEntries)
		out = appendU32LEB(out, maxEntries)
	}
	if pos != len(sec) {
		return nil, fmt.Errorf("trailing bytes in wasm table section")
	}
	return out, nil
}

func readU32LEB(b []byte, pos int) (uint32, int, bool) {
	var result uint32
	var shift uint
	for i := 0; i < 5 && pos < len(b); i++ {
		v := b[pos]
		pos++
		if i == 4 && v > 0x0f {
			return 0, pos, false
		}
		result |= uint32(v&0x7f) << shift
		if v&0x80 == 0 {
			return result, pos, true
		}
		shift += 7
	}
	return 0, pos, false
}

func appendU32LEB(dst []byte, v uint32) []byte {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(dst, b)
		}
		dst = append(dst, b|0x80)
	}
}

// newRuntime builds the sandbox ADR-0058 decision 4 describes and compiles wasm
// into it: WASI instantiated and nothing inside it granted, the host module with
// exactly the functions this slice defines, and a per-call deadline the runtime
// itself enforces.
//
// WithCloseOnContextDone(true) is the only way to stop a guest that spins. It
// costs roughly 78 µs per call and is bought without argument, because the call it
// guards exists to make an HTTP request that takes 100–500 ms.
func newRuntime(ctx context.Context, wasm []byte, host *hostFuncs) (*compiled, error) {
	boundedWasm, err := boundWasmTables(wasm)
	if err != nil {
		return nil, err
	}
	cfg := wazero.NewRuntimeConfig().WithCloseOnContextDone(true).WithCompilationCache(compilationCache()).
		WithMemoryLimitPages(guestMemoryLimitPages)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("instantiating wasi: %w", err)
	}
	if err := host.instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	module, err := rt.CompileModule(ctx, boundedWasm)
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("compiling the module: %w", err)
	}
	if err := checkImports(module); err != nil {
		_ = rt.Close(ctx)
		return nil, err
	}
	if module.ExportedFunctions()[exportAlloc] == nil || module.ExportedFunctions()[exportFree] == nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("the module exports no %s/%s, so the host has no way to hand it a request",
			exportAlloc, exportFree)
	}
	return &compiled{rt: rt, module: module}, nil
}

// checkImports is the load-time half of the sandbox rule: a module asking for a
// namespace this host did not offer is refused BEFORE it is instantiated, so the
// question "what can this code call" is answered by reading the module rather than
// by watching it run.
func checkImports(module wazero.CompiledModule) error {
	for _, def := range module.ImportedFunctions() {
		mod, name, _ := def.Import()
		if mod != wasiModule && mod != hostModule {
			return fmt.Errorf("the module imports %s.%s; a Plugin may import only %s and %s",
				mod, name, wasiModule, hostModule)
		}
	}
	return nil
}

func (c *compiled) close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.rt.Close(ctx)
}

// instance is one live guest: one linear memory, one set of exports, NO
// concurrency. Two calls into it at once would share that memory, so the Plugin
// holds one instance and serializes every call through it (ADR-0058 decision 7).
type instance struct {
	mod         api.Module
	alloc       api.Function
	free        api.Function
	lastError   api.Function
	calls       map[string]api.Function
	freeTimeout time.Duration
	p           *Plugin
}

// instantiate creates a fresh guest from the compiled artifact, owned by p for
// the life of the instance: p.callDeadline is what caps this instance's Nanosleep
// (see below), and it moves every call callGuestUnder makes.
//
// WithStartFunctions("_initialize") is NOT optional. A -buildmode=c-shared guest
// exports _initialize rather than _start, wazero runs _start by default, and
// without this the FIRST call traps inside the guest's uninitialized runtime.
// WithName("") keeps instances anonymous so a rebuilt one does not collide with
// the module it replaces.
//
// WithSysWalltime/WithSysNanotime opt OUT of wazero's default fake clock, which
// advances 1 ms per read: pacing and retry backoff are the GUEST's job (ADR-0059
// decision 5), and pluginsdk.Pacer.Wait needs a clock it did not advance itself.
// Wall time and elapsed time are not secrets, so a real clock leaks nothing; what
// a real Nanosleep would cost is a guest that outlives its call deadline by
// sleeping past it, which is why the closure below caps it (see below).
//
// Nanosleep is real too, but NOT wazero's WithSysNanosleep: that is a plain
// time.Sleep with no ctx (internal/platform/time.go), and wazero's own deadline
// enforcement (WithCloseOnContextDone) only takes effect when the guest RE-ENTERS
// wasm — not while it is blocked inside a host call — so an uncapped real sleep
// lets a guest outlive its call budget by sleeping past it, and the eventual kill
// still costs a strike for however long the sleep ran. The closure below
// is real time.Sleep CAPPED at what is left of p.callDeadline: a guest still pays
// for oversleeping with a deadline kill, but the call returns at its budget
// rather than however long the guest asked to sleep for (ADR-0059 decision 6,
// the host backstop). Pairs with the SDK-side deadline
// (pluginapi.Settings.CallRemainingMillis, ADR-0059 decision 6), which lets a
// guest that honours ctx avoid the kill entirely by answering "unavailable"
// first; this is the backstop for the guest that does not.
func (c *compiled) instantiate(ctx context.Context, p *Plugin) (*instance, error) {
	cfg := wazero.NewModuleConfig().WithName("").WithStartFunctions("_initialize").
		WithSysWalltime().WithSysNanotime().
		WithNanosleep(func(ns int64) {
			d := time.Duration(ns)
			if d <= 0 {
				return
			}
			if remain := time.Until(p.callDeadline); remain < d {
				d = remain
			}
			if d > 0 {
				time.Sleep(d)
			}
		})
	mod, err := c.rt.InstantiateModule(ctx, c.module, cfg)
	if err != nil {
		return nil, fmt.Errorf("instantiating the module: %w", err)
	}
	inst := &instance{
		mod:         mod,
		alloc:       mod.ExportedFunction(exportAlloc),
		free:        mod.ExportedFunction(exportFree),
		lastError:   mod.ExportedFunction(exportLastError),
		calls:       map[string]api.Function{},
		freeTimeout: p.opts.FreeTimeout,
		p:           p,
	}
	if inst.alloc == nil || inst.free == nil {
		_ = mod.Close(ctx)
		return nil, fmt.Errorf("the module exports no %s/%s", exportAlloc, exportFree)
	}
	return inst, nil
}

func (i *instance) close(ctx context.Context) {
	if i == nil {
		return
	}
	// A module already closed by a deadline says so; there is nothing to do about
	// it and nothing to report, because the close is what we wanted.
	_ = i.mod.Close(ctx)
}

func (i *instance) call(name string) api.Function {
	if fn, ok := i.calls[name]; ok {
		return fn
	}
	fn := i.mod.ExportedFunction(name)
	i.calls[name] = fn
	return fn
}

// invokeResult carries non-error metadata from one guest invocation: bytes is
// the response payload size for the recycle budget (ADR-0058 decision 7), and
// freeErr records any host post-call cleanup failure (obelo_free or last_error)
// after the guest already answered. A non-nil freeErr tells callGuestUnder to
// discard and rebuild the instance on the next call without failing the
// answered call or counting a strike (ADR-0059 decision 6).
type invokeResult struct {
	bytes   int
	freeErr error
}

// cleanupTimeout returns the short bounded timeout for host post-call cleanup
// calls (obelo_free and last_error), falling back to DefaultFreeTimeout.
func (i *instance) cleanupTimeout() time.Duration {
	if i.freeTimeout > 0 {
		return i.freeTimeout
	}
	return DefaultFreeTimeout
}

// callCleanup invokes a guest cleanup export (obelo_free, last_error) under a
// short bounded timeout derived from context.WithoutCancel(ctx). An
// already-expired call deadline must not kill cleanup after the guest already
// answered (ADR-0059 decision 6), while a hanging guest allocator stays bounded
// so it cannot stall the host. Nanosleep is capped to the same deadline.
func (i *instance) callCleanup(ctx context.Context, fn api.Function, params ...uint64) ([]uint64, error) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), i.cleanupTimeout())
	defer cancel()
	if i.p != nil {
		prev := i.p.callDeadline
		if dl, ok := cleanupCtx.Deadline(); ok {
			i.p.callDeadline = dl
		}
		defer func() { i.p.callDeadline = prev }()
	}
	return fn.Call(cleanupCtx, params...)
}

func (i *instance) freeBuf(ctx context.Context, ptr uint32) error {
	if _, err := i.callCleanup(ctx, i.free, uint64(ptr)); err != nil {
		return fmt.Errorf("guest free: %w", err)
	}
	return nil
}

// invoke is the whole hand-rolled ABI in one function: ask the guest for a
// buffer, write the request JSON into it, call the export, read the packed
// pointer/length it answers with, copy the bytes out, give both buffers back.
//
// It returns the number of response bytes alongside the error so the caller can
// hold the recycle budget ADR-0058 decision 7 requires: a guest's linear memory
// only ever grows, so an instance answering large payloads has to be retired on a
// byte budget rather than kept forever.
func (i *instance) invoke(ctx context.Context, name string, req, out any) (invokeResult, error) {
	fn := i.call(name)
	if fn == nil {
		return invokeResult{}, fmt.Errorf("%w: %s", errNoExport, name)
	}
	in, err := json.Marshal(req)
	if err != nil {
		return invokeResult{}, fmt.Errorf("encoding the request: %w", err)
	}
	res, err := i.alloc.Call(ctx, uint64(len(in)))
	if err != nil {
		return invokeResult{}, fmt.Errorf("guest allocator: %w", err)
	}
	ptr := uint32(res[0])
	if !i.mod.Memory().Write(ptr, in) {
		return invokeResult{}, errors.New("writing the request into guest memory")
	}

	packed, callErr := fn.Call(ctx, uint64(ptr), uint64(len(in)))
	if callErr != nil {
		// The call itself failed (trap, deadline kill, etc.). callGuestUnder
		// closes and discards this instance anyway, so do not invoke obelo_free
		// on a trapped or already-closed module.
		return invokeResult{}, callErr
	}
	if len(packed) == 0 || packed[0] == 0 {
		// Read last_error and free the request buffer under the short bounded
		// cleanup context so an expired call deadline cannot clobber the refusal
		// detail or kill a kept instance.
		detail, cleanupErr := i.guestError(ctx)
		if cleanupErr == nil {
			cleanupErr = i.freeBuf(ctx, ptr)
		}
		return invokeResult{freeErr: cleanupErr}, fmt.Errorf("%w: %s", errGuestRefused, detail)
	}

	rptr, rlen := uint32(packed[0]>>32), uint32(packed[0])
	buf, ok := i.mod.Memory().Read(rptr, rlen)
	if !ok {
		return invokeResult{}, errors.New("reading the response out of guest memory")
	}
	// Read handed back a VIEW of guest memory. Unmarshal BEFORE freeing either
	// buffer: freeing first would let a failing obelo_free close the module
	// before we read a valid answer, or let the guest reuse rptr's bytes.
	if err := json.Unmarshal(buf, out); err != nil {
		return invokeResult{bytes: int(rlen)}, fmt.Errorf("the guest's response is not the contract's shape: %w", err)
	}

	// The guest answered with a valid response and out is populated. Free both
	// buffers under a short bounded cleanup context detached from the call
	// deadline. If freeing ptr fails (trap, timeout, closed module), stop there
	// rather than paying a second timeout on rptr; callGuestUnder will discard
	// the instance without failing this answered call or adding a strike.
	freeErr := i.freeBuf(ctx, ptr)
	if freeErr == nil {
		freeErr = i.freeBuf(ctx, rptr)
	}
	return invokeResult{bytes: int(rlen), freeErr: freeErr}, nil
}

// guestError reads the detail behind a 0 answer. A guest that exports no error
// channel, or whose channel is empty, gets a sentence rather than an empty
// message: "the call failed" with nothing after it is the least useful line a log
// can carry.
func (i *instance) guestError(ctx context.Context) (string, error) {
	if i.lastError == nil {
		return "(the guest exports no " + exportLastError + ", so there is no detail)", nil
	}
	packed, err := i.callCleanup(ctx, i.lastError)
	if err != nil {
		return "(no detail)", fmt.Errorf("guest last_error: %w", err)
	}
	if len(packed) == 0 || packed[0] == 0 {
		return "(no detail)", nil
	}
	ptr := uint32(packed[0] >> 32)
	buf, ok := i.mod.Memory().Read(ptr, uint32(packed[0]))
	if !ok {
		return "(unreadable detail)", nil
	}
	// last_error hands back a fresh guest buffer, like every other response. Copy
	// it out, then give it back: a kept instance (refusalIsAnAnswer) would
	// otherwise leak one buffer per refusal until it trapped.
	detail := string(buf)
	if ferr := i.freeBuf(ctx, ptr); ferr != nil {
		return detail, ferr
	}
	return detail, nil
}
