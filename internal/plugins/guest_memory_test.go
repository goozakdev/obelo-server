package plugins_test

import (
	"context"
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins"
)

// A guest's linear memory is capped (ADR-0058, amended): one that asks for more than
// the cap is refused or told no, and never takes the host's memory with it.

func wasmLEB(v uint32) []byte {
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

func wasmSizedSection(id byte, content []byte) []byte {
	return append(append([]byte{id}, wasmLEB(uint32(len(content)))...), content...)
}

// memoryModule is a sink guest with minPages of memory declared and a deliver export.
// With growPages > 0 its _initialize grows memory by that many pages and executes
// `unreachable` if the grow was NOT refused (memory.grow answers -1).
func memoryModule(minPages, growPages uint32) []byte {
	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out = append(out, wasmSection(1, []byte{4, 0x60, 1, 0x7f, 1, 0x7f, 0x60, 1, 0x7f, 0, 0x60, 0, 0, 0x60, 2, 0x7f, 0x7f, 1, 0x7e})...)
	out = append(out, wasmSection(3, []byte{4, 0, 1, 2, 3})...)
	out = append(out, wasmSizedSection(5, append([]byte{1, 0x00}, wasmLEB(minPages)...))...)
	ex := []byte{5}
	ex = append(append(ex, wasmName("memory")...), 2, 0)
	ex = append(append(ex, wasmName("obelo_alloc")...), 0, 0)
	ex = append(append(ex, wasmName("obelo_free")...), 0, 1)
	ex = append(append(ex, wasmName("_initialize")...), 0, 2)
	ex = append(append(ex, wasmName("deliver")...), 0, 3)
	out = append(out, wasmSection(7, ex)...)
	initBody := []byte{0, 0x0b}
	if growPages > 0 {
		initBody = append([]byte{0, 0x41}, wasmLEB(growPages)...) // i32.const growPages
		initBody = append(initBody, 0x40, 0x00, 0x41, 0x7f, 0x47) // memory.grow; i32.const -1; i32.ne
		initBody = append(initBody, 0x04, 0x40, 0x00, 0x0b, 0x0b) // if unreachable end; end
	}
	code := []byte{4}
	code = append(code, 4, 0, 0x41, 0x10, 0x0b) // obelo_alloc: i32.const 16
	code = append(code, 2, 0, 0x0b)             // obelo_free
	code = append(code, wasmLEB(uint32(len(initBody)))...)
	code = append(code, initBody...)
	code = append(code, 4, 0, 0x42, 0x00, 0x0b) // deliver: i64.const 0
	return append(out, wasmSizedSection(10, code)...)
}

func TestAGuestCannotGrowItsMemoryPastTheCap(t *testing.T) {
	plugins.Parallel(t)
	f := newManagerFixture(t)
	over := uint32(plugins.GuestMemoryLimitPages) + 1024
	// memory.grow past the cap answers -1; the guest checks that and starts.
	if _, err := f.manager.InstallPackage(context.Background(), bareArchive(t, "grow-sink", "1.0.0", memoryModule(1, over), nil), plugins.SourceUpload); err != nil {
		t.Fatalf("a guest whose grow past the cap is refused should still install: %v", err)
	}
}

func TestAGuestDeclaringMoreMemoryThanTheCapIsRefusedAtInstall(t *testing.T) {
	plugins.Parallel(t)
	f := newManagerFixture(t)
	over := uint32(plugins.GuestMemoryLimitPages) + 1024
	_, err := f.manager.InstallPackage(context.Background(), bareArchive(t, "big-sink", "1.0.0", memoryModule(over, 0), nil), plugins.SourceUpload)
	if err == nil {
		t.Fatal("a module declaring more memory than the cap was installed")
	}
	assertPluginsDirEmpty(t, f.dir)
}
