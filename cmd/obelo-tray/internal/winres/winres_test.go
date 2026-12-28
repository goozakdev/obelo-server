package winres

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/goozakdev/obelo-server/packaging/assets"
)

func TestParseICOAndGroupIconDir(t *testing.T) {
	entries, err := ParseICO(assets.WindowsICO)
	if err != nil {
		t.Fatalf("ParseICO(assets.WindowsICO): %v", err)
	}
	if len(entries) < 5 {
		t.Fatalf("expected multi-resolution obelo.ico (>=5 sizes), got %d", len(entries))
	}

	seen := make(map[int]bool)
	for _, e := range entries {
		seen[e.PixelWidth()] = true
		if e.PixelWidth() != e.PixelHeight() {
			t.Errorf("non-square icon entry %dx%d", e.PixelWidth(), e.PixelHeight())
		}
		if len(e.Data) == 0 {
			t.Errorf("empty image data for %dpx entry", e.PixelWidth())
		}
	}
	for _, want := range []int{16, 32, 48, 256} {
		if !seen[want] {
			t.Errorf("obelo.ico missing expected %dpx resolution", want)
		}
	}

	grp, err := BuildGroupIconDir(entries, 1)
	if err != nil {
		t.Fatalf("BuildGroupIconDir: %v", err)
	}
	wantLen := 6 + len(entries)*14
	if len(grp) != wantLen {
		t.Fatalf("GRPICONDIR len = %d, want %d", len(grp), wantLen)
	}
	if got := binary.LittleEndian.Uint16(grp[4:6]); int(got) != len(entries) {
		t.Fatalf("GRPICONDIR count = %d, want %d", got, len(entries))
	}
	for i, e := range entries {
		off := 6 + i*14
		if gotSize := binary.LittleEndian.Uint32(grp[off+8 : off+12]); int(gotSize) != len(e.Data) {
			t.Errorf("entry %d BytesInRes = %d, want %d", i, gotSize, len(e.Data))
		}
		if gotID := binary.LittleEndian.Uint16(grp[off+12 : off+14]); int(gotID) != i+1 {
			t.Errorf("entry %d nID = %d, want %d", i, gotID, i+1)
		}
	}
}

func TestParseICOErrors(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"bad header", []byte{1, 0, 1, 0, 1, 0}},
		{"cursor type", []byte{0, 0, 2, 0, 1, 0}},
		{"zero images", []byte{0, 0, 1, 0, 0, 0}},
		{"truncated dir", []byte{0, 0, 1, 0, 1, 0, 16, 16}},
		{"out of bounds payload", []byte{
			0, 0, 1, 0, 1, 0,
			16, 16, 0, 0, 1, 0, 32, 0,
			100, 0, 0, 0, // size=100
			22, 0, 0, 0, // offset=22 (past end)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseICO(tc.data); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in   string
		want [4]uint16
	}{
		{"0.2.0", [4]uint16{0, 2, 0, 0}},
		{"v1.2.3", [4]uint16{1, 2, 3, 0}},
		{"V2.4.6.8", [4]uint16{2, 4, 6, 8}},
		{"v0.2.0-rc.1+abc123", [4]uint16{0, 2, 0, 0}},
		{"dev", [4]uint16{0, 0, 0, 0}},
		{"", [4]uint16{0, 0, 0, 0}},
		{"99999.0.0", [4]uint16{0, 0, 0, 0}},
	}
	for _, tc := range cases {
		if got := ParseVersion(tc.in); got != tc.want {
			t.Errorf("ParseVersion(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestBuildVersionInfo(t *testing.T) {
	raw := BuildVersionInfo(VersionMetadata{
		Version:          "v1.4.2-beta.1",
		CompanyName:      "Obelo",
		FileDescription:  "Obelo Media Server",
		InternalName:     "obelo-tray",
		OriginalFilename: "obelo-tray.exe",
		ProductName:      "Obelo Media Server",
	})

	if len(raw) < 92 {
		t.Fatalf("VS_VERSION_INFO too short: %d bytes", len(raw))
	}
	if wLen := int(binary.LittleEndian.Uint16(raw[0:2])); wLen != len(raw) {
		t.Fatalf("root wLength = %d, want %d", wLen, len(raw))
	}
	if wValLen := binary.LittleEndian.Uint16(raw[2:4]); wValLen != 52 {
		t.Fatalf("root wValueLength = %d, want 52 (VS_FIXEDFILEINFO)", wValLen)
	}
	// Verify VS_FIXEDFILEINFO signature 0xFEEF04BD is present and 4-byte aligned.
	var sigBytes [4]byte
	binary.LittleEndian.PutUint32(sigBytes[:], 0xFEEF04BD)
	sigIdx := bytes.Index(raw, sigBytes[:])
	if sigIdx < 0 {
		t.Fatal("VS_FIXEDFILEINFO signature 0xFEEF04BD not found")
	}
	if sigIdx%4 != 0 {
		t.Fatalf("VS_FIXEDFILEINFO offset %d is not 4-byte aligned", sigIdx)
	}
	ms := binary.LittleEndian.Uint32(raw[sigIdx+8 : sigIdx+12])
	ls := binary.LittleEndian.Uint32(raw[sigIdx+12 : sigIdx+16])
	if ms != (1<<16)|4 || ls != (2<<16)|0 {
		t.Fatalf("fixed version MS/LS = 0x%x/0x%x, want 1.4.2.0", ms, ls)
	}

	// Verify UTF-16LE strings are embedded.
	for _, needle := range []string{"VS_VERSION_INFO", "StringFileInfo", "040904B0", "1.4.2.0", "v1.4.2-beta.1", "obelo-tray.exe", "VarFileInfo", "Translation"} {
		wantBytes := encodeUTF16Units(utf16.Encode([]rune(needle)))
		if !bytes.Contains(raw, wantBytes) {
			t.Errorf("VS_VERSION_INFO missing UTF-16LE string %q", needle)
		}
	}
}

func TestBuildManifestValidXML(t *testing.T) {
	xmlBytes := BuildManifest("Obelo.Tray", "Obelo Media Server", "v0.3.1")
	var doc any
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		t.Fatalf("BuildManifest produced invalid XML: %v\n%s", err, string(xmlBytes))
	}
	s := string(xmlBytes)
	for _, want := range []string{
		`version="0.3.1.0"`,
		`name="Obelo.Tray"`,
		`level="asInvoker"`,
		`PerMonitorV2`,
		`longPathAware`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("manifest missing %q", want)
		}
	}
}

func TestBuildAppCOFF(t *testing.T) {
	entries, err := ParseICO(assets.WindowsICO)
	if err != nil {
		t.Fatalf("ParseICO: %v", err)
	}

	coff, err := BuildAppCOFF(AppResourceSpec{
		Arch:        "amd64",
		ICOData:     assets.WindowsICO,
		VersionInfo: BuildVersionInfo(VersionMetadata{Version: "0.2.0"}),
		Manifest:    BuildManifest("Obelo.Tray", "Obelo Media Server", "0.2.0"),
	})
	if err != nil {
		t.Fatalf("BuildAppCOFF: %v", err)
	}

	// Verify COFF file header (amd64, 1 section, 1 symbol).
	if got := binary.LittleEndian.Uint16(coff[0:2]); got != imageFileMachineAMD64 {
		t.Fatalf("COFF Machine = 0x%x, want 0x%x", got, imageFileMachineAMD64)
	}
	if got := binary.LittleEndian.Uint16(coff[2:4]); got != 1 {
		t.Fatalf("COFF NumberOfSections = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(coff[12:16]); got != 1 {
		t.Fatalf("COFF NumberOfSymbols = %d, want 1", got)
	}

	// Verify .rsrc section header.
	sec := coff[20:60]
	if string(sec[0:8]) != ".rsrc\x00\x00\x00" {
		t.Fatalf("section name = %q, want .rsrc", sec[0:8])
	}
	sizeOfRaw := binary.LittleEndian.Uint32(sec[16:20])
	ptrToRaw := binary.LittleEndian.Uint32(sec[20:24])
	ptrToRelocs := binary.LittleEndian.Uint32(sec[24:28])
	numRelocs := int(binary.LittleEndian.Uint16(sec[32:34]))

	// Expected leaves: len(entries) RT_ICON + 1 RT_GROUP_ICON + 1 RT_VERSION + 1 RT_MANIFEST.
	wantLeaves := len(entries) + 3
	if numRelocs != wantLeaves {
		t.Fatalf("NumberOfRelocations = %d, want %d", numRelocs, wantLeaves)
	}
	if ptrToRaw != 60 {
		t.Fatalf("PointerToRawData = %d, want 60", ptrToRaw)
	}
	if ptrToRelocs != ptrToRaw+sizeOfRaw {
		t.Fatalf("PointerToRelocations = %d, want %d", ptrToRelocs, ptrToRaw+sizeOfRaw)
	}

	// Verify every relocation points inside .rsrc to symbol 0 with ADDR32NB.
	rsrc := coff[ptrToRaw : ptrToRaw+sizeOfRaw]
	for i := 0; i < numRelocs; i++ {
		off := int(ptrToRelocs) + i*10
		va := binary.LittleEndian.Uint32(coff[off : off+4])
		sym := binary.LittleEndian.Uint32(coff[off+4 : off+8])
		typ := binary.LittleEndian.Uint16(coff[off+8 : off+10])
		if sym != 0 || typ != imageRelAMD64Addr32NB {
			t.Fatalf("reloc %d = (sym=%d, type=0x%x), want (0, 0x%x)", i, sym, typ, imageRelAMD64Addr32NB)
		}
		if va+16 > sizeOfRaw {
			t.Fatalf("reloc %d VA=%d out of .rsrc bounds (%d)", i, va, sizeOfRaw)
		}
		dataOff := binary.LittleEndian.Uint32(rsrc[va : va+4])
		dataSize := binary.LittleEndian.Uint32(rsrc[va+4 : va+8])
		if dataOff+dataSize > sizeOfRaw {
			t.Fatalf("data entry %d payload [%d:%d] out of .rsrc bounds (%d)", i, dataOff, dataOff+dataSize, sizeOfRaw)
		}
	}
}
