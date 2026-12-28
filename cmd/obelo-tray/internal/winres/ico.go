// Package winres implements zero-dependency Windows icon parsing, version
// info / manifest encoding, and COFF .syso resource compilation for Go builds.
package winres

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ICOEntry describes a single icon image extracted from a Windows .ico file.
type ICOEntry struct {
	Width      byte   // 0 encodes 256 px per ICO specification
	Height     byte   // 0 encodes 256 px per ICO specification
	ColorCount byte   // 0 when >= 8bpp
	Reserved   byte   // 0
	Planes     uint16 // color planes (typically 1)
	BitCount   uint16 // bits per pixel (typically 32)
	Data       []byte // raw DIB (BITMAPINFOHEADER + pixels) or PNG image bytes
}

// PixelWidth returns the decoded pixel width (mapping 0 -> 256).
func (e ICOEntry) PixelWidth() int {
	if e.Width == 0 {
		return 256
	}
	return int(e.Width)
}

// PixelHeight returns the decoded pixel height (mapping 0 -> 256).
func (e ICOEntry) PixelHeight() int {
	if e.Height == 0 {
		return 256
	}
	return int(e.Height)
}

const (
	icoHeaderSize    = 6
	icoDirEntrySize  = 16
	grpDirEntrySize  = 14
	icoResourceType  = 1
	maxICOImageCount = 256
)

// ParseICO parses a Windows .ico container into its constituent icon images.
func ParseICO(data []byte) ([]ICOEntry, error) {
	if len(data) < icoHeaderSize {
		return nil, errors.New("winres: ico data truncated before header")
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	typ := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || typ != icoResourceType {
		return nil, fmt.Errorf("winres: invalid ico header (reserved=%d type=%d)", reserved, typ)
	}
	if count == 0 {
		return nil, errors.New("winres: ico contains no images")
	}
	if count > maxICOImageCount {
		return nil, fmt.Errorf("winres: ico image count %d exceeds maximum %d", count, maxICOImageCount)
	}

	dirEnd := icoHeaderSize + count*icoDirEntrySize
	if len(data) < dirEnd {
		return nil, errors.New("winres: ico data truncated inside directory")
	}

	entries := make([]ICOEntry, 0, count)
	for i := 0; i < count; i++ {
		off := icoHeaderSize + i*icoDirEntrySize
		size := uint64(binary.LittleEndian.Uint32(data[off+8 : off+12]))
		imgOff := uint64(binary.LittleEndian.Uint32(data[off+12 : off+16]))
		if size == 0 {
			return nil, fmt.Errorf("winres: ico entry %d has zero payload size", i)
		}
		if imgOff > uint64(len(data)) || size > uint64(len(data))-imgOff {
			return nil, fmt.Errorf("winres: ico entry %d payload [%d:%d] out of bounds (len=%d)", i, imgOff, imgOff+size, len(data))
		}
		img := make([]byte, size)
		copy(img, data[imgOff:imgOff+size])

		entries = append(entries, ICOEntry{
			Width:      data[off],
			Height:     data[off+1],
			ColorCount: data[off+2],
			Reserved:   data[off+3],
			Planes:     binary.LittleEndian.Uint16(data[off+4 : off+6]),
			BitCount:   binary.LittleEndian.Uint16(data[off+6 : off+8]),
			Data:       img,
		})
	}
	return entries, nil
}

// BuildGroupIconDir serializes entries into a Win32 GRPICONDIR structure
// (6-byte NEWHEADER + N 14-byte GRPICONDIRENTRY records) with consecutive
// 16-bit resource IDs starting at firstID.
//
// This format is required both for PE RT_GROUP_ICON resources and as the input
// buffer to user32!LookupIconIdFromDirectoryEx.
func BuildGroupIconDir(entries []ICOEntry, firstID uint16) ([]byte, error) {
	if len(entries) == 0 {
		return nil, errors.New("winres: cannot build group icon directory with zero entries")
	}
	if int(firstID)+len(entries)-1 > 0xFFFF {
		return nil, errors.New("winres: icon resource ID overflow")
	}

	buf := make([]byte, icoHeaderSize+len(entries)*grpDirEntrySize)
	binary.LittleEndian.PutUint16(buf[0:2], 0)
	binary.LittleEndian.PutUint16(buf[2:4], icoResourceType)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(len(entries)))

	for i, e := range entries {
		off := icoHeaderSize + i*grpDirEntrySize
		buf[off] = e.Width
		buf[off+1] = e.Height
		buf[off+2] = e.ColorCount
		buf[off+3] = e.Reserved
		planes := e.Planes
		if planes == 0 {
			planes = 1
		}
		bitCount := e.BitCount
		if bitCount == 0 {
			bitCount = 32
		}
		binary.LittleEndian.PutUint16(buf[off+4:off+6], planes)
		binary.LittleEndian.PutUint16(buf[off+6:off+8], bitCount)
		binary.LittleEndian.PutUint32(buf[off+8:off+12], uint32(len(e.Data)))
		binary.LittleEndian.PutUint16(buf[off+12:off+14], firstID+uint16(i))
	}
	return buf, nil
}
