package plugins

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Minimal handcrafted WebAssembly modules for testing host obelo_free /
// last_error cleanup behavior deterministically (no timing races on external
// binaries).
//
// Linear memory layout (1 page = 64 KiB):
//   [0..3]   uint32 callCount   (incremented on every deliver call)
//   [4..7]   uint32 freeCount   (incremented on every obelo_free call)
//   [8..11]  uint32 freedPtr1   (ptr passed to 1st obelo_free call)
//   [12..15] uint32 freedPtr2   (ptr passed to 2nd obelo_free call)
//   [64..]   static payload     (response JSON or last_error text)
//   [256..]  request buffer     (returned by obelo_alloc)

type freeTestSpec struct {
	payload    string // static bytes placed at offset 64
	refuse     bool   // if true, deliver returns 0 and last_error returns payload
	trapOnFree uint32 // if > 0, obelo_free traps (unreachable) on that 1-based call
	spinOnFree uint32 // if > 0, obelo_free spins forever on that 1-based call
}

func testWasmULEB(v uint32) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func testWasmSLEB(v int64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0) {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

func testWasmSec(id byte, body []byte) []byte {
	return append(append([]byte{id}, testWasmULEB(uint32(len(body)))...), body...)
}

func testWasmStr(s string) []byte {
	return append(testWasmULEB(uint32(len(s))), []byte(s)...)
}

func testWasmFunc(body []byte) []byte {
	// 0 local declarations followed by body and end (0x0b).
	full := make([]byte, 0, len(body)+2)
	full = append(full, 0x00)
	full = append(full, body...)
	full = append(full, 0x0b)
	return append(testWasmULEB(uint32(len(full))), full...)
}

func freeTestModule(spec freeTestSpec) []byte {
	const (
		payloadOff = 64
		allocOff   = 256
	)
	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}

	// Section 1: Types
	// 0: (i32) -> (i32)       obelo_alloc
	// 1: (i32) -> ()          obelo_free
	// 2: () -> ()             _initialize
	// 3: (i32, i32) -> (i64)  deliver
	// 4: () -> (i64)          last_error
	types := []byte{
		5,
		0x60, 1, 0x7f, 1, 0x7f,
		0x60, 1, 0x7f, 0,
		0x60, 0, 0,
		0x60, 2, 0x7f, 0x7f, 1, 0x7e,
		0x60, 0, 1, 0x7e,
	}
	out = append(out, testWasmSec(1, types)...)

	// Section 3: Functions (indices 0..4 map to types 0..4)
	out = append(out, testWasmSec(3, []byte{5, 0, 1, 2, 3, 4})...)

	// Section 5: Memory (1 page minimum, no max)
	out = append(out, testWasmSec(5, []byte{1, 0x00, 1})...)

	// Section 7: Exports
	ex := []byte{6}
	ex = append(append(ex, testWasmStr("memory")...), 0x02, 0)
	ex = append(append(ex, testWasmStr(exportAlloc)...), 0x00, 0)
	ex = append(append(ex, testWasmStr(exportFree)...), 0x00, 1)
	ex = append(append(ex, testWasmStr("_initialize")...), 0x00, 2)
	ex = append(append(ex, testWasmStr(exportDeliver)...), 0x00, 3)
	ex = append(append(ex, testWasmStr(exportLastError)...), 0x00, 4)
	out = append(out, testWasmSec(7, ex)...)

	// Section 10: Code
	// func 0: obelo_alloc(size) -> allocOff
	allocBody := append([]byte{0x41}, testWasmSLEB(allocOff)...)

	// func 1: obelo_free(ptr)
	// Increment mem[4] (freeCount).
	var freeBody []byte
	freeBody = append(freeBody,
		0x41, 4, // i32.const 4
		0x41, 4, // i32.const 4
		0x28, 2, 0, // i32.load align=2 offset=0
		0x41, 1, // i32.const 1
		0x6a,       // i32.add
		0x36, 2, 0, // i32.store align=2 offset=0
	)
	// If freeCount == 1, store ptr at mem[8].
	freeBody = append(freeBody,
		0x41, 4, 0x28, 2, 0, // load freeCount
		0x41, 1, 0x46, // i32.eq 1
		0x04, 0x40, // if
		0x41, 8, // addr 8
		0x20, 0, // local.get 0 (ptr)
		0x36, 2, 0, // i32.store
		0x0b, // end
	)
	// If freeCount == 2, store ptr at mem[12].
	freeBody = append(freeBody,
		0x41, 4, 0x28, 2, 0, // load freeCount
		0x41, 2, 0x46, // i32.eq 2
		0x04, 0x40, // if
		0x41, 12, // addr 12
		0x20, 0, // local.get 0 (ptr)
		0x36, 2, 0, // i32.store
		0x0b, // end
	)
	if spec.trapOnFree > 0 {
		freeBody = append(freeBody, 0x41, 4, 0x28, 2, 0) // load freeCount
		freeBody = append(freeBody, 0x41)
		freeBody = append(freeBody, testWasmSLEB(int64(spec.trapOnFree))...)
		freeBody = append(freeBody,
			0x46,       // i32.eq
			0x04, 0x40, // if
			0x00, // unreachable
			0x0b, // end
		)
	}
	if spec.spinOnFree > 0 {
		freeBody = append(freeBody, 0x41, 4, 0x28, 2, 0) // load freeCount
		freeBody = append(freeBody, 0x41)
		freeBody = append(freeBody, testWasmSLEB(int64(spec.spinOnFree))...)
		freeBody = append(freeBody,
			0x46,       // i32.eq
			0x04, 0x40, // if
			0x03, 0x40, // loop
			0x0c, 0x00, // br 0
			0x0b, // end loop
			0x0b, // end if
		)
	}

	// func 2: _initialize()
	var initBody []byte

	// func 3: deliver(ptr, len) -> i64
	packed := int64(uint64(payloadOff)<<32 | uint64(len(spec.payload)))
	deliverRet := packed
	if spec.refuse {
		deliverRet = 0
	}
	var deliverBody []byte
	deliverBody = append(deliverBody,
		0x41, 0, 0x41, 0, 0x28, 2, 0, 0x41, 1, 0x6a, 0x36, 2, 0, // mem[0]++
		0x42, // i64.const
	)
	deliverBody = append(deliverBody, testWasmSLEB(deliverRet)...)

	// func 4: last_error() -> i64
	errRet := int64(0)
	if spec.refuse {
		errRet = packed
	}
	lastErrBody := append([]byte{0x42}, testWasmSLEB(errRet)...)

	code := []byte{5}
	code = append(code, testWasmFunc(allocBody)...)
	code = append(code, testWasmFunc(freeBody)...)
	code = append(code, testWasmFunc(initBody)...)
	code = append(code, testWasmFunc(deliverBody)...)
	code = append(code, testWasmFunc(lastErrBody)...)
	out = append(out, testWasmSec(10, code)...)

	// Section 11: Data segment placing payload at payloadOff
	if len(spec.payload) > 0 {
		data := []byte{1, 0x00, 0x41} // 1 active segment, memidx 0, i32.const
		data = append(data, testWasmSLEB(payloadOff)...)
		data = append(data, 0x0b) // end offset expr
		data = append(data, testWasmULEB(uint32(len(spec.payload)))...)
		data = append(data, []byte(spec.payload)...)
		out = append(out, testWasmSec(11, data)...)
	}

	return out
}

type testLogCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *testLogCapture) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *testLogCapture) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func newFreeTestPlugin(t *testing.T, id string, spec freeTestSpec, opts Options) (*Plugin, *testLogCapture) {
	t.Helper()
	logs := &testLogCapture{}
	opts.Logf = logs.logf
	opts = opts.withDefaults()

	p := newPlugin(id, t.TempDir(), opts)
	p.resolveLimits()

	c, err := newRuntime(context.Background(), freeTestModule(spec), &hostFuncs{p: p})
	if err != nil {
		t.Fatalf("newRuntime: %v", err)
	}
	p.compiled = c
	t.Cleanup(func() { p.close(context.Background()) })
	return p, logs
}

func readGuestU32(t *testing.T, inst *instance, off uint32) uint32 {
	t.Helper()
	b, ok := inst.mod.Memory().Read(off, 4)
	if !ok {
		t.Fatalf("Memory().Read(%d, 4) failed", off)
	}
	return binary.LittleEndian.Uint32(b)
}

// waitDeadlineOnUnmarshal decodes a {"delivered":true} response after waiting
// for ctx to expire, deterministically triggering the race where the call
// deadline passes right after the guest returned its response and before the
// host invokes obelo_free.
type waitDeadlineOnUnmarshal struct {
	waitCtx   context.Context
	Delivered bool `json:"delivered"`
}

func (w *waitDeadlineOnUnmarshal) UnmarshalJSON(b []byte) error {
	if w.waitCtx != nil {
		<-w.waitCtx.Done()
	}
	var raw struct {
		Delivered bool `json:"delivered"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	w.Delivered = raw.Delivered
	return nil
}

// TestGuestFreeSucceedsAfterCallDeadlineExpires proves the primary regression
// of obelo-server-9ssn: when the call context hits context.DeadlineExceeded
// after the guest export returns a valid response and before the host calls
// obelo_free, both request- and response-buffer frees run under their own
// bounded cleanup context, succeed, leave the instance pooled and healthy, and
// count zero strikes.
func TestGuestFreeSucceedsAfterCallDeadlineExpires(t *testing.T) {
	parallel(t)
	p, logs := newFreeTestPlugin(t, "free-after-deadline", freeTestSpec{
		payload: `{"delivered":true}`,
	}, Options{
		CallTimeout: time.Second,
		FreeTimeout: time.Second,
	})

	callCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	out := waitDeadlineOnUnmarshal{waitCtx: callCtx}
	err := p.callGuestUnder(callCtx, callPolicy{budget: time.Second}, exportDeliver, nil,
		func(context.Context) any { return map[string]string{"hello": "world"} }, &out)
	if err != nil {
		t.Fatalf("callGuestUnder returned error after guest answered: %v", err)
	}
	if !errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		t.Fatalf("test setup error: callCtx.Err() = %v, want context.DeadlineExceeded", callCtx.Err())
	}
	if !out.Delivered {
		t.Fatal("decoded response Delivered = false, want true")
	}
	if st := p.Status(); st.Disabled || st.LastError != "" {
		t.Fatalf("status = %+v, want enabled with no lastError", st)
	}
	if p.failures != 0 {
		t.Fatalf("failures = %d, want 0", p.failures)
	}
	if p.instance == nil {
		t.Fatal("instance was discarded even though cleanup succeeded under its own bounded context")
	}
	if got := readGuestU32(t, p.instance, 0); got != 1 {
		t.Fatalf("callCount = %d, want 1", got)
	}
	if got := readGuestU32(t, p.instance, 4); got != 2 {
		t.Fatalf("freeCount = %d, want 2 (both request and response buffers freed)", got)
	}
	if got := readGuestU32(t, p.instance, 8); got != 256 {
		t.Fatalf("first freed ptr = %d, want 256 (request buffer)", got)
	}
	if got := readGuestU32(t, p.instance, 12); got != 64 {
		t.Fatalf("second freed ptr = %d, want 64 (response buffer)", got)
	}

	// A follow-up call reuses the same healthy instance.
	var second struct {
		Delivered bool `json:"delivered"`
	}
	if err := p.callGuestUnder(context.Background(), callPolicy{budget: time.Second}, exportDeliver, nil,
		func(context.Context) any { return map[string]string{"hello": "again"} }, &second); err != nil {
		t.Fatalf("second callGuestUnder: %v", err)
	}
	if !second.Delivered {
		t.Fatal("second Delivered = false, want true")
	}
	if got := readGuestU32(t, p.instance, 0); got != 2 {
		t.Fatalf("callCount after second call = %d, want 2 (same instance reused)", got)
	}
	if got := readGuestU32(t, p.instance, 4); got != 4 {
		t.Fatalf("freeCount after second call = %d, want 4", got)
	}
	if logs.all() != "" {
		t.Errorf("unexpected log output on clean free: %s", logs.all())
	}
}

// TestGuestFreeFailureAfterValidResponseDoesNotStrikeOrMisclassify proves that
// if obelo_free itself fails (traps) after the guest already returned a valid
// response — on either the request buffer or the response buffer — the host
// returns the valid answer cleanly, does not misclassify it as bad response
// shape, does not count a strike, and discards the instance so the next call
// starts fresh.
func TestGuestFreeFailureAfterValidResponseDoesNotStrikeOrMisclassify(t *testing.T) {
	parallel(t)
	cases := []struct {
		name       string
		trapOnFree uint32
	}{
		{name: "request buffer free traps", trapOnFree: 1},
		{name: "response buffer free traps", trapOnFree: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, logs := newFreeTestPlugin(t, "free-trap", freeTestSpec{
				payload:    `{"delivered":true}`,
				trapOnFree: tc.trapOnFree,
			}, Options{
				CallTimeout: time.Second,
				FreeTimeout: time.Second,
			})

			const calls = DefaultFailureThreshold + 2
			for i := 1; i <= calls; i++ {
				var out struct {
					Delivered bool `json:"delivered"`
				}
				err := p.callGuestUnder(context.Background(), callPolicy{budget: time.Second}, exportDeliver, nil,
					func(context.Context) any { return map[string]int{"call": i} }, &out)
				if err != nil {
					t.Fatalf("call %d returned error after valid response: %v", i, err)
				}
				if !out.Delivered {
					t.Fatalf("call %d Delivered = false, want true", i)
				}
				if p.instance != nil {
					t.Fatalf("call %d left broken instance pooled; want it discarded", i)
				}
			}

			if st := p.Status(); st.Disabled || st.LastError != "" {
				t.Fatalf("status = %+v, want enabled with no lastError after %d calls", st, calls)
			}
			if p.failures != 0 {
				t.Fatalf("failures = %d, want 0", p.failures)
			}
			allLogs := logs.all()
			if !strings.Contains(allLogs, "guest cleanup failed after response; discarding instance") {
				t.Errorf("expected cleanup warning in logs, got:\n%s", allLogs)
			}
			if strings.Contains(allLogs, "not the contract's shape") || strings.Contains(allLogs, "consecutive failures") {
				t.Errorf("misleading error or failure count in logs:\n%s", allLogs)
			}
		})
	}

	t.Run("secret call withholds cleanup error detail", func(t *testing.T) {
		p, logs := newFreeTestPlugin(t, "free-trap-secret", freeTestSpec{
			payload:    `{"delivered":true}`,
			trapOnFree: 1,
		}, Options{
			CallTimeout: time.Second,
			FreeTimeout: time.Second,
		})

		var out struct {
			Delivered bool `json:"delivered"`
		}
		err := p.callGuestUnder(context.Background(), callPolicy{budget: time.Second, secret: true}, exportDeliver, nil,
			func(context.Context) any { return map[string]string{"password": "s3cr3t"} }, &out)
		if err != nil || !out.Delivered {
			t.Fatalf("secret call = (%+v, %v), want valid answer", out, err)
		}
		allLogs := logs.all()
		if !strings.Contains(allLogs, "during a call that carries a credential; discarding instance") {
			t.Errorf("expected redacted cleanup log, got:\n%s", allLogs)
		}
		if strings.Contains(allLogs, "unreachable") || strings.Contains(allLogs, "guest free:") {
			t.Errorf("secret call leaked cleanup error detail in logs:\n%s", allLogs)
		}
	})
}

// TestHangingGuestFreeIsBoundedByFreeTimeout proves that detaching obelo_free
// from the call deadline does not let a misbehaving guest allocator hang the
// host: a spinning obelo_free is killed promptly at FreeTimeout (well below
// CallTimeout), the instance is discarded, and the already-answered response is
// returned without a strike.
func TestHangingGuestFreeIsBoundedByFreeTimeout(t *testing.T) {
	parallel(t)
	cases := []struct {
		name       string
		spinOnFree uint32
	}{
		{name: "request buffer free spins", spinOnFree: 1},
		{name: "response buffer free spins", spinOnFree: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const (
				callTimeout = 10 * time.Second
				freeTimeout = 150 * time.Millisecond
			)
			p, logs := newFreeTestPlugin(t, "free-spin", freeTestSpec{
				payload:    `{"delivered":true}`,
				spinOnFree: tc.spinOnFree,
			}, Options{
				CallTimeout: callTimeout,
				FreeTimeout: freeTimeout,
			})

			start := time.Now()
			var out struct {
				Delivered bool `json:"delivered"`
			}
			err := p.callGuestUnder(context.Background(), callPolicy{budget: callTimeout}, exportDeliver, nil,
				func(context.Context) any { return map[string]string{"k": "v"} }, &out)
			elapsed := time.Since(start)

			if err != nil {
				t.Fatalf("callGuestUnder returned error after valid response: %v", err)
			}
			if !out.Delivered {
				t.Fatal("Delivered = false, want true")
			}
			if elapsed < 100*time.Millisecond {
				t.Fatalf("elapsed = %v, unexpectedly shorter than freeTimeout (%v)", elapsed, freeTimeout)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("elapsed = %v, want bounded near freeTimeout (%v), far below callTimeout (%v)",
					elapsed, freeTimeout, callTimeout)
			}
			if p.instance != nil {
				t.Fatal("instance was not discarded after hanging obelo_free")
			}
			if st := p.Status(); st.Disabled || st.LastError != "" {
				t.Fatalf("status = %+v, want enabled with no lastError", st)
			}
			if p.failures != 0 {
				t.Fatalf("failures = %d, want 0", p.failures)
			}
			if !strings.Contains(logs.all(), "context deadline exceeded") {
				t.Errorf("expected free timeout in logs, got:\n%s", logs.all())
			}
		})
	}
}

// TestGuestRefusalCleanupUnderExpiredDeadlineAndFreeFailure covers the third
// cleanup path (refusal + last_error + request-buffer free): an already-expired
// call ctx still allows last_error and obelo_free to succeed, and a failing
// obelo_free during a refusal preserves errGuestRefused while discarding the
// broken instance even when refusalIsAnAnswer is true.
func TestGuestRefusalCleanupUnderExpiredDeadlineAndFreeFailure(t *testing.T) {
	parallel(t)

	t.Run("refusal with failing free preserves refusal and discards instance", func(t *testing.T) {
		p, logs := newFreeTestPlugin(t, "refuse-free-trap", freeTestSpec{
			payload:    "rejected key",
			refuse:     true,
			trapOnFree: 1,
		}, Options{
			CallTimeout: time.Second,
			FreeTimeout: time.Second,
		})

		const calls = DefaultFailureThreshold + 2
		for i := 1; i <= calls; i++ {
			var out struct{}
			err := p.callGuestUnder(context.Background(), callPolicy{
				budget:            time.Second,
				refusalIsAnAnswer: true,
			}, exportDeliver, nil, func(context.Context) any { return map[string]int{"i": i} }, &out)
			if !errors.Is(err, errGuestRefused) {
				t.Fatalf("call %d err = %v, want errGuestRefused", i, err)
			}
			if !strings.Contains(err.Error(), "rejected key") {
				t.Fatalf("call %d err = %q, want guest detail preserved", i, err)
			}
			if p.instance != nil {
				t.Fatalf("call %d kept instance after cleanup failure; want it discarded", i)
			}
		}

		if st := p.Status(); st.Disabled {
			t.Fatalf("status = %+v, want enabled (refusalIsAnAnswer counts no strikes)", st)
		}
		if p.failures != 0 {
			t.Fatalf("failures = %d, want 0", p.failures)
		}
		if !strings.Contains(logs.all(), "guest cleanup failed after response; discarding instance") {
			t.Errorf("expected cleanup warning in logs, got:\n%s", logs.all())
		}
	})

	t.Run("last_error and freeBuf succeed under already-expired ctx", func(t *testing.T) {
		p, _ := newFreeTestPlugin(t, "refuse-expired-ctx", freeTestSpec{
			payload: "status 401",
			refuse:  true,
		}, Options{
			CallTimeout: time.Second,
			FreeTimeout: time.Second,
		})
		inst, err := p.compiled.instantiate(context.Background(), p)
		if err != nil {
			t.Fatalf("instantiate: %v", err)
		}
		defer inst.close(context.Background())

		expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		detail, cleanupErr := inst.guestError(expired)
		if cleanupErr != nil {
			t.Fatalf("guestError under expired ctx returned cleanupErr = %v", cleanupErr)
		}
		if detail != "status 401" {
			t.Fatalf("detail = %q, want %q", detail, "status 401")
		}
		if err := inst.freeBuf(expired, 256); err != nil {
			t.Fatalf("freeBuf under expired ctx = %v, want nil", err)
		}
		if got := readGuestU32(t, inst, 4); got != 2 {
			t.Fatalf("freeCount = %d, want 2 (last_error buffer + request buffer)", got)
		}
	})
}

// TestMalformedResponseStillReportsBadShapeAndStrikes guards the boundary: an
// actual JSON shape error is still reported with the contract-shape message,
// discards the instance, and counts toward the failure threshold.
func TestMalformedResponseStillReportsBadShapeAndStrikes(t *testing.T) {
	parallel(t)
	p, _ := newFreeTestPlugin(t, "bad-shape", freeTestSpec{
		payload: `{not valid json`,
	}, Options{
		CallTimeout: time.Second,
		FreeTimeout: time.Second,
	})

	for i := 1; i <= DefaultFailureThreshold; i++ {
		var out struct {
			Delivered bool `json:"delivered"`
		}
		err := p.callGuestUnder(context.Background(), callPolicy{budget: time.Second}, exportDeliver, nil,
			func(context.Context) any { return map[string]int{"i": i} }, &out)
		if err == nil {
			t.Fatalf("call %d succeeded on malformed JSON", i)
		}
		if !strings.Contains(err.Error(), "the guest's response is not the contract's shape") {
			t.Fatalf("call %d err = %q, want bad-shape error", i, err)
		}
		if p.instance != nil {
			t.Fatalf("call %d left instance pooled after malformed response", i)
		}
	}

	if st := p.Status(); !st.Disabled {
		t.Fatalf("status = %+v, want disabled after %d malformed responses", st, DefaultFailureThreshold)
	}
}
