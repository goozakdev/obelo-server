package winres

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
)

// Standard Win32 resource type identifiers.
const (
	RTIcon      uint32 = 3
	RTGroupIcon uint32 = 14
	RTVersion   uint32 = 16
	RTManifest  uint32 = 24

	LangUSEnglish uint32 = 0x0409
)

// COFF machine and relocation constants for supported Windows GOARCH values.
const (
	imageFileMachineAMD64 uint16 = 0x8664
	imageFileMachineARM64 uint16 = 0xAA64
	imageFileMachineI386  uint16 = 0x014C

	imageRelAMD64Addr32NB uint16 = 0x0003
	imageRelARM64Addr32NB uint16 = 0x0002
	imageRelI386Dir32NB   uint16 = 0x0007

	// IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ
	rsrcSectionCharacteristics uint32 = 0x40000040
	imageSymClassStatic        uint8  = 3
)

// Resource represents a single leaf resource identified by (TypeID, NameID, LangID).
type Resource struct {
	TypeID uint32
	NameID uint32
	LangID uint32
	Data   []byte
}

// AppResourceSpec defines the complete set of resources to compile into a
// Windows .syso COFF object file.
type AppResourceSpec struct {
	Arch        string // "amd64", "arm64", or "386"
	ICOData     []byte // optional .ico file bytes
	Manifest    []byte // optional RT_MANIFEST (ID 1) XML bytes
	VersionInfo []byte // optional RT_VERSION (ID 1) binary bytes
	LanguageID  uint32 // defaults to LangUSEnglish (0x0409)
}

// BuildAppCOFF compiles an AppResourceSpec into a linkable Windows COFF .syso
// object file ready for `go build`.
func BuildAppCOFF(spec AppResourceSpec) ([]byte, error) {
	lang := spec.LanguageID
	if lang == 0 {
		lang = LangUSEnglish
	}

	var resources []Resource
	if len(spec.ICOData) > 0 {
		entries, err := ParseICO(spec.ICOData)
		if err != nil {
			return nil, err
		}
		grp, err := BuildGroupIconDir(entries, 1)
		if err != nil {
			return nil, err
		}
		for i, e := range entries {
			resources = append(resources, Resource{
				TypeID: RTIcon,
				NameID: uint32(i + 1),
				LangID: lang,
				Data:   e.Data,
			})
		}
		resources = append(resources, Resource{
			TypeID: RTGroupIcon,
			NameID: 1,
			LangID: lang,
			Data:   grp,
		})
	}

	if len(spec.VersionInfo) > 0 {
		resources = append(resources, Resource{
			TypeID: RTVersion,
			NameID: 1,
			LangID: lang,
			Data:   spec.VersionInfo,
		})
	}

	if len(spec.Manifest) > 0 {
		resources = append(resources, Resource{
			TypeID: RTManifest,
			NameID: 1,
			LangID: lang,
			Data:   spec.Manifest,
		})
	}

	return BuildCOFF(spec.Arch, resources)
}

// BuildCOFF serializes resources into a single-section (.rsrc) Windows COFF
// object file with ADDR32NB relocations so Go's linker embeds them cleanly into
// the output PE's resource directory.
func BuildCOFF(arch string, resources []Resource) ([]byte, error) {
	machine, relocType, err := coffTarget(arch)
	if err != nil {
		return nil, err
	}
	if len(resources) == 0 {
		return nil, fmt.Errorf("winres: no resources provided")
	}

	rsrcData, relocOffsets, err := buildRsrcSection(resources)
	if err != nil {
		return nil, err
	}
	if len(relocOffsets) > 0xFFFF {
		return nil, fmt.Errorf("winres: too many resource relocations (%d)", len(relocOffsets))
	}

	const (
		coffHeaderSize    = 20
		sectionHeaderSize = 40
		relocSize         = 10
		symbolSize        = 18
	)

	ptrToRawData := uint32(coffHeaderSize + sectionHeaderSize)
	ptrToRelocs := ptrToRawData + uint32(len(rsrcData))
	ptrToSymbols := ptrToRelocs + uint32(len(relocOffsets))*relocSize

	var out bytes.Buffer

	// 1. COFF File Header (20 bytes).
	writeU16(&out, machine)
	writeU16(&out, 1)            // NumberOfSections
	writeU32(&out, 0)            // TimeDateStamp (deterministic)
	writeU32(&out, ptrToSymbols) // PointerToSymbolTable
	writeU32(&out, 1)            // NumberOfSymbols (".rsrc")
	writeU16(&out, 0)            // SizeOfOptionalHeader
	writeU16(&out, 0)            // Characteristics

	// 2. Section Header for ".rsrc" (40 bytes).
	out.Write([]byte(".rsrc\x00\x00\x00"))
	writeU32(&out, 0)                          // VirtualSize
	writeU32(&out, 0)                          // VirtualAddress
	writeU32(&out, uint32(len(rsrcData)))      // SizeOfRawData
	writeU32(&out, ptrToRawData)               // PointerToRawData
	writeU32(&out, ptrToRelocs)                // PointerToRelocations
	writeU32(&out, 0)                          // PointerToLinenumbers
	writeU16(&out, uint16(len(relocOffsets)))  // NumberOfRelocations
	writeU16(&out, 0)                          // NumberOfLinenumbers
	writeU32(&out, rsrcSectionCharacteristics) // Characteristics

	// 3. Raw ".rsrc" section bytes.
	out.Write(rsrcData)

	// 4. COFF Relocations (10 bytes each).
	for _, rvaOff := range relocOffsets {
		writeU32(&out, rvaOff)    // VirtualAddress (offset within .rsrc)
		writeU32(&out, 0)         // SymbolTableIndex (symbol 0 = .rsrc)
		writeU16(&out, relocType) // Type (ADDR32NB / DIR32NB)
	}

	// 5. COFF Symbol Table (1 symbol, 18 bytes): static section symbol ".rsrc".
	out.Write([]byte(".rsrc\x00\x00\x00"))
	writeU32(&out, 0)                  // Value
	writeU16(&out, 1)                  // SectionNumber (1-based)
	writeU16(&out, 0)                  // Type
	out.WriteByte(imageSymClassStatic) // StorageClass
	out.WriteByte(0)                   // NumberOfAuxSymbols

	// 6. COFF String Table (4-byte length = 4, empty).
	writeU32(&out, 4)

	return out.Bytes(), nil
}

func coffTarget(arch string) (machine uint16, relocType uint16, err error) {
	switch arch {
	case "", "amd64":
		return imageFileMachineAMD64, imageRelAMD64Addr32NB, nil
	case "arm64":
		return imageFileMachineARM64, imageRelARM64Addr32NB, nil
	case "386":
		return imageFileMachineI386, imageRelI386Dir32NB, nil
	default:
		return 0, 0, fmt.Errorf("winres: unsupported target architecture %q (want amd64, arm64, or 386)", arch)
	}
}

// buildRsrcSection lays out the 3-level PE Resource Directory tree
// (Type -> Name/ID -> Language -> IMAGE_RESOURCE_DATA_ENTRY -> payloads)
// and returns the raw .rsrc section bytes plus the offsets of each
// IMAGE_RESOURCE_DATA_ENTRY.OffsetToData field requiring an ADDR32NB relocation.
func buildRsrcSection(resources []Resource) ([]byte, []uint32, error) {
	type langLeaf struct {
		langID uint32
		data   []byte
	}
	type nameNode struct {
		nameID uint32
		langs  []langLeaf
	}
	type typeNode struct {
		typeID uint32
		names  []nameNode
	}

	// Group by TypeID -> NameID -> LangID and reject duplicates.
	byType := make(map[uint32]map[uint32]map[uint32][]byte)
	for _, r := range resources {
		if byType[r.TypeID] == nil {
			byType[r.TypeID] = make(map[uint32]map[uint32][]byte)
		}
		if byType[r.TypeID][r.NameID] == nil {
			byType[r.TypeID][r.NameID] = make(map[uint32][]byte)
		}
		if _, dup := byType[r.TypeID][r.NameID][r.LangID]; dup {
			return nil, nil, fmt.Errorf("winres: duplicate resource (type=%d, name=%d, lang=%d)", r.TypeID, r.NameID, r.LangID)
		}
		byType[r.TypeID][r.NameID][r.LangID] = r.Data
	}

	// Sort all three levels ascending by numeric ID (required by Windows loader).
	var tree []typeNode
	typeIDs := sortedKeys(byType)
	for _, tid := range typeIDs {
		tn := typeNode{typeID: tid}
		nameIDs := sortedKeys(byType[tid])
		for _, nid := range nameIDs {
			nn := nameNode{nameID: nid}
			langIDs := sortedKeys(byType[tid][nid])
			for _, lid := range langIDs {
				nn.langs = append(nn.langs, langLeaf{
					langID: lid,
					data:   byType[tid][nid][lid],
				})
			}
			tn.names = append(tn.names, nn)
		}
		tree = append(tree, tn)
	}

	const (
		dirHeaderSize = 16
		dirEntrySize  = 8
		dataEntrySize = 16
		subdirBit     = uint32(0x80000000)
	)

	// Pass 1: compute exact offsets for every directory table, data entry, and payload.
	cursor := uint32(0)

	// Level 1: root Type directory.
	rootSize := uint32(dirHeaderSize + len(tree)*dirEntrySize)
	cursor += rootSize

	// Level 2: Name directories (one per Type).
	typeSubOff := make([]uint32, len(tree))
	for i, tn := range tree {
		typeSubOff[i] = cursor
		cursor += uint32(dirHeaderSize + len(tn.names)*dirEntrySize)
	}

	// Level 3: Language directories (one per Name).
	nameSubOff := make([][]uint32, len(tree))
	leafCount := 0
	for i, tn := range tree {
		nameSubOff[i] = make([]uint32, len(tn.names))
		for j, nn := range tn.names {
			nameSubOff[i][j] = cursor
			cursor += uint32(dirHeaderSize + len(nn.langs)*dirEntrySize)
			leafCount += len(nn.langs)
		}
	}

	// Data Entry table (one 16-byte IMAGE_RESOURCE_DATA_ENTRY per leaf).
	dataEntriesStart := cursor
	cursor += uint32(leafCount * dataEntrySize)

	// Payloads (4-byte aligned).
	type leafLayout struct {
		dataEntryOff uint32
		payloadOff   uint32
		data         []byte
	}
	leaves := make([]leafLayout, 0, leafCount)
	leafIdx := make([][][]int, len(tree))
	for i, tn := range tree {
		leafIdx[i] = make([][]int, len(tn.names))
		for j, nn := range tn.names {
			leafIdx[i][j] = make([]int, len(nn.langs))
			for k, ll := range nn.langs {
				cursor = align4(cursor)
				idx := len(leaves)
				leafIdx[i][j][k] = idx
				leaves = append(leaves, leafLayout{
					dataEntryOff: dataEntriesStart + uint32(idx*dataEntrySize),
					payloadOff:   cursor,
					data:         ll.data,
				})
				cursor += uint32(len(ll.data))
			}
		}
	}
	totalSize := align4(cursor)

	// Pass 2: serialize the .rsrc section buffer.
	var buf bytes.Buffer
	buf.Grow(int(totalSize))

	// Write Level 1 directory.
	writeDirHeader(&buf, len(tree))
	for i, tn := range tree {
		writeU32(&buf, tn.typeID)
		writeU32(&buf, subdirBit|typeSubOff[i])
	}

	// Write Level 2 directories.
	for i, tn := range tree {
		writeDirHeader(&buf, len(tn.names))
		for j, nn := range tn.names {
			writeU32(&buf, nn.nameID)
			writeU32(&buf, subdirBit|nameSubOff[i][j])
		}
	}

	// Write Level 3 directories.
	for i, tn := range tree {
		for j, nn := range tn.names {
			writeDirHeader(&buf, len(nn.langs))
			for k, ll := range nn.langs {
				idx := leafIdx[i][j][k]
				writeU32(&buf, ll.langID)
				writeU32(&buf, leaves[idx].dataEntryOff)
			}
		}
	}

	// Write IMAGE_RESOURCE_DATA_ENTRY table and collect relocation offsets.
	relocOffsets := make([]uint32, 0, len(leaves))
	for _, lf := range leaves {
		relocOffsets = append(relocOffsets, uint32(buf.Len()))
		writeU32(&buf, lf.payloadOff)        // OffsetToData (section-relative before link)
		writeU32(&buf, uint32(len(lf.data))) // Size
		writeU32(&buf, 0)                    // CodePage
		writeU32(&buf, 0)                    // Reserved
	}

	// Write 4-byte aligned payloads.
	for _, lf := range leaves {
		for uint32(buf.Len()) < lf.payloadOff {
			buf.WriteByte(0)
		}
		buf.Write(lf.data)
	}
	for uint32(buf.Len()) < totalSize {
		buf.WriteByte(0)
	}

	return buf.Bytes(), relocOffsets, nil
}

func writeDirHeader(buf *bytes.Buffer, idEntries int) {
	writeU32(buf, 0)                 // Characteristics
	writeU32(buf, 0)                 // TimeDateStamp
	writeU16(buf, 0)                 // MajorVersion
	writeU16(buf, 0)                 // MinorVersion
	writeU16(buf, 0)                 // NumberOfNamedEntries
	writeU16(buf, uint16(idEntries)) // NumberOfIdEntries
}

func sortedKeys[V any](m map[uint32]V) []uint32 {
	keys := make([]uint32, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

func align4(n uint32) uint32 {
	return (n + 3) &^ 3
}

func writeU16(buf *bytes.Buffer, v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	buf.Write(b[:])
}

func writeU32(buf *bytes.Buffer, v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	buf.Write(b[:])
}
