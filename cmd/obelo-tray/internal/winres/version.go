package winres

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// VersionMetadata describes the Windows VS_VERSION_INFO resource stamped into
// an executable's Properties -> Details tab.
type VersionMetadata struct {
	Version          string // e.g. "0.2.0" or "v0.2.0-rc.1"
	CompanyName      string
	FileDescription  string
	InternalName     string
	OriginalFilename string
	ProductName      string
}

// ParseVersion converts a semantic or dotted version string (such as "v0.2.0",
// "0.2.0-rc.1+abc", or "1.2.3.4") into a 4-part Windows file/product version
// tuple [major, minor, patch, build]. Unparseable or dev strings fall back to
// [0, 0, 0, 0].
func ParseVersion(raw string) [4]uint16 {
	var out [4]uint16
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return out
	}

	parts := strings.Split(s, ".")
	for i := 0; i < len(parts) && i < 4; i++ {
		n, err := strconv.ParseUint(parts[i], 10, 16)
		if err != nil {
			return [4]uint16{}
		}
		out[i] = uint16(n)
	}
	return out
}

// FormatQuadVersion formats a 4-part Windows version tuple as "a.b.c.d".
func FormatQuadVersion(v [4]uint16) string {
	return fmt.Sprintf("%d.%d.%d.%d", v[0], v[1], v[2], v[3])
}

// BuildVersionInfo encodes a Win32 RT_VERSION (VS_VERSIONINFO) resource payload
// with a VS_FIXEDFILEINFO header, US-English Unicode StringFileInfo table, and
// matching VarFileInfo Translation block.
func BuildVersionInfo(meta VersionMetadata) []byte {
	v := ParseVersion(meta.Version)
	quad := FormatQuadVersion(v)
	productVer := strings.TrimSpace(meta.Version)
	if productVer == "" {
		productVer = quad
	}

	// Build ordered StringTable entries.
	type kv struct{ k, v string }
	entries := []kv{
		{"CompanyName", defaultStr(meta.CompanyName, "Obelo")},
		{"FileDescription", defaultStr(meta.FileDescription, "Obelo Media Server")},
		{"FileVersion", quad},
		{"InternalName", defaultStr(meta.InternalName, "obelo-tray")},
		{"OriginalFilename", defaultStr(meta.OriginalFilename, "obelo-tray.exe")},
		{"ProductName", defaultStr(meta.ProductName, "Obelo Media Server")},
		{"ProductVersion", productVer},
	}

	stringChildren := make([][]byte, 0, len(entries))
	for _, entry := range entries {
		stringChildren = append(stringChildren, encodeVersionString(entry.k, entry.v))
	}
	stringTable := encodeVersionBlock("040904B0", 1, 0, nil, stringChildren)
	stringFileInfo := encodeVersionBlock("StringFileInfo", 1, 0, nil, [][]byte{stringTable})

	var translation [4]byte
	binary.LittleEndian.PutUint16(translation[0:2], 0x0409) // US English
	binary.LittleEndian.PutUint16(translation[2:4], 0x04B0) // Unicode (1200)
	varEntry := encodeVersionBlock("Translation", 0, uint16(len(translation)), translation[:], nil)
	varFileInfo := encodeVersionBlock("VarFileInfo", 1, 0, nil, [][]byte{varEntry})

	fixed := buildFixedFileInfo(v)
	return encodeVersionBlock("VS_VERSION_INFO", 0, uint16(len(fixed)), fixed, [][]byte{stringFileInfo, varFileInfo})
}

func buildFixedFileInfo(v [4]uint16) []byte {
	var b [52]byte
	binary.LittleEndian.PutUint32(b[0:4], 0xFEEF04BD)                        // dwSignature
	binary.LittleEndian.PutUint32(b[4:8], 0x00010000)                        // dwStrucVersion (1.0)
	binary.LittleEndian.PutUint32(b[8:12], (uint32(v[0])<<16)|uint32(v[1]))  // dwFileVersionMS
	binary.LittleEndian.PutUint32(b[12:16], (uint32(v[2])<<16)|uint32(v[3])) // dwFileVersionLS
	binary.LittleEndian.PutUint32(b[16:20], (uint32(v[0])<<16)|uint32(v[1])) // dwProductVersionMS
	binary.LittleEndian.PutUint32(b[20:24], (uint32(v[2])<<16)|uint32(v[3])) // dwProductVersionLS
	binary.LittleEndian.PutUint32(b[24:28], 0x0000003F)                      // dwFileFlagsMask (VS_FFI_FILEFLAGSMASK)
	binary.LittleEndian.PutUint32(b[28:32], 0)                               // dwFileFlags
	binary.LittleEndian.PutUint32(b[32:36], 0x00040004)                      // dwFileOS (VOS_NT_WINDOWS32)
	binary.LittleEndian.PutUint32(b[36:40], 0x00000001)                      // dwFileType (VFT_APP)
	binary.LittleEndian.PutUint32(b[40:44], 0)                               // dwFileSubtype
	binary.LittleEndian.PutUint32(b[44:48], 0)                               // dwFileDateMS
	binary.LittleEndian.PutUint32(b[48:52], 0)                               // dwFileDateLS
	return b[:]
}

func encodeVersionString(key, val string) []byte {
	valUnits := utf16.Encode([]rune(val))
	valUnits = append(valUnits, 0) // NUL terminator
	valBytes := encodeUTF16Units(valUnits)
	// Per Microsoft String structure spec, wValueLength is the length in WORDs
	// (UTF-16 code units, including the NUL terminator) when wType == 1.
	return encodeVersionBlock(key, 1, uint16(len(valUnits)), valBytes, nil)
}

func encodeVersionBlock(key string, wType uint16, wValueLength uint16, value []byte, children [][]byte) []byte {
	var buf bytes.Buffer
	// Reserve 6-byte header (wLength, wValueLength, wType).
	buf.Write(make([]byte, 6))

	keyUnits := utf16.Encode([]rune(key))
	keyUnits = append(keyUnits, 0)
	buf.Write(encodeUTF16Units(keyUnits))

	if len(value) > 0 {
		pad4(&buf)
		buf.Write(value)
	}

	for _, child := range children {
		pad4(&buf)
		buf.Write(child)
	}

	out := buf.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	binary.LittleEndian.PutUint16(out[2:4], wValueLength)
	binary.LittleEndian.PutUint16(out[4:6], wType)
	return out
}

func encodeUTF16Units(units []uint16) []byte {
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], u)
	}
	return out
}

func pad4(buf *bytes.Buffer) {
	if rem := buf.Len() % 4; rem != 0 {
		var zeros [3]byte
		buf.Write(zeros[:4-rem])
	}
}

func defaultStr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}
