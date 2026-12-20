package plugins_test

import (
	"context"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins"
)

// tableModule builds a minimal sink guest declaring tables with given specs.
// If growAndFill > 0, _initialize calls table.grow(0, null, growAndFill) and
// table.fill(0, 0, null, growAndFill).
func tableModule(tables [][3]uint32, growAndFill uint32) []byte {
	// each table spec: {flags (0=min only, 1=min+max), min, max}
	out := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out = append(out, wasmSection(1, []byte{4, 0x60, 1, 0x7f, 1, 0x7f, 0x60, 1, 0x7f, 0, 0x60, 0, 0, 0x60, 2, 0x7f, 0x7f, 1, 0x7e})...)
	out = append(out, wasmSection(3, []byte{4, 0, 1, 2, 3})...)

	tsec := wasmLEB(uint32(len(tables)))
	for _, spec := range tables {
		tsec = append(tsec, 0x70, byte(spec[0]))
		tsec = append(tsec, wasmLEB(spec[1])...)
		if spec[0] == 1 {
			tsec = append(tsec, wasmLEB(spec[2])...)
		}
	}
	out = append(out, wasmSizedSection(4, tsec)...)
	out = append(out, wasmSizedSection(5, []byte{1, 0x00, 1})...)

	ex := []byte{5}
	ex = append(append(ex, wasmName("memory")...), 2, 0)
	ex = append(append(ex, wasmName("obelo_alloc")...), 0, 0)
	ex = append(append(ex, wasmName("obelo_free")...), 0, 1)
	ex = append(append(ex, wasmName("_initialize")...), 0, 2)
	ex = append(append(ex, wasmName("deliver")...), 0, 3)
	out = append(out, wasmSection(7, ex)...)

	initBody := []byte{0, 0x0b}
	if growAndFill > 0 {
		// ref.null func; i32.const growAndFill; table.grow 0; drop;
		// i32.const 0; ref.null func; i32.const growAndFill; table.fill 0; end
		initBody = []byte{0, 0xd0, 0x70, 0x41}
		initBody = append(initBody, wasmLEB(growAndFill)...)
		initBody = append(initBody, 0xfc, 0x0f, 0x00, 0x1a) // table.grow 0; drop
		initBody = append(initBody, 0x41, 0x00, 0xd0, 0x70, 0x41)
		initBody = append(initBody, wasmLEB(growAndFill)...)
		initBody = append(initBody, 0xfc, 0x11, 0x00, 0x0b) // table.fill 0; end
	}
	code := []byte{4}
	code = append(code, 4, 0, 0x41, 0x10, 0x0b) // obelo_alloc
	code = append(code, 2, 0, 0x0b)             // obelo_free
	code = append(code, wasmLEB(uint32(len(initBody)))...)
	code = append(code, initBody...)
	code = append(code, 4, 0, 0x42, 0x00, 0x0b) // deliver
	return append(out, wasmSizedSection(10, code)...)
}

// TestGuestTableCapsRefuseOversizedAndUnboundedGrowth verifies Finding #8.
func TestGuestTableCapsRefuseOversizedAndUnboundedGrowth(t *testing.T) {
	plugins.Parallel(t)

	cases := []struct {
		name        string
		tables      [][3]uint32
		growAndFill uint32
	}{
		{"declared min over cap", [][3]uint32{{0, 70000, 0}}, 0},
		{"declared max over cap", [][3]uint32{{1, 10, 70000}}, 0},
		{"multiple tables sum over cap", [][3]uint32{{1, 10, 40000}, {1, 10, 40000}}, 0},
		{"too many tables", [][3]uint32{{1, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 1, 1}, {1, 1, 1}}, 0},
		{"min-0 unbounded table.grow+fill", [][3]uint32{{0, 0, 0}}, 1 << 20},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newManagerFixture(t)
			wasm := tableModule(tc.tables, tc.growAndFill)
			pkg := bareArchive(t, "tbl-bad", "1.0.0", wasm, nil)
			if _, err := f.manager.InstallPackage(context.Background(), pkg, plugins.SourceUpload); err == nil {
				t.Fatalf("case %q was installed, want refusal", tc.name)
			}
			assertPluginsDirEmpty(t, f.dir)
		})
	}
}

// TestInstallFromURLRefusesCGNATAndReservedAddresses verifies NEEDS-VAL #6.
func TestInstallFromURLRefusesCGNATAndReservedAddresses(t *testing.T) {
	plugins.Parallel(t)
	m := plugins.NewManager(plugins.ManagerConfig{})
	for _, raw := range []string{
		"http://100.100.100.100/p.zip",
		"http://100.64.0.1/p.zip",
		"http://240.0.0.1/p.zip",
		"http://0.0.0.0/p.zip",
	} {
		_, err := m.InstallFromURL(context.Background(), raw)
		if err == nil {
			t.Errorf("InstallFromURL(%q) succeeded, want refusal", raw)
			continue
		}
		if !strings.Contains(err.Error(), "own network") {
			t.Errorf("InstallFromURL(%q) err = %q, want own-network refusal", raw, err)
		}
	}
}
