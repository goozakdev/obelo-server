package assets

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func TestWindowsICOEmbedded(t *testing.T) {
	if len(WindowsICO) < 6 {
		t.Fatalf("WindowsICO too short: %d bytes", len(WindowsICO))
	}
	if reserved := binary.LittleEndian.Uint16(WindowsICO[0:2]); reserved != 0 {
		t.Fatalf("ICO reserved field = %d, want 0", reserved)
	}
	if typ := binary.LittleEndian.Uint16(WindowsICO[2:4]); typ != 1 {
		t.Fatalf("ICO type field = %d, want 1", typ)
	}
	if count := binary.LittleEndian.Uint16(WindowsICO[4:6]); count == 0 {
		t.Fatal("ICO image count = 0, want > 0")
	}

	onDisk, err := os.ReadFile("obelo.ico")
	if err != nil {
		t.Fatalf("reading obelo.ico: %v", err)
	}
	if !bytes.Equal(WindowsICO, onDisk) {
		t.Fatal("embedded WindowsICO differs from obelo.ico on disk")
	}
}
