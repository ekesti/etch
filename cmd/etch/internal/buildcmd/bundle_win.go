package buildcmd

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	rtIcon      uint32 = 3
	rtGroupIcon uint32 = 14
	rtVersion   uint32 = 16
	rtManifest  uint32 = 24
	langENUS    uint32 = 0x0409

	coffMachineAMD64 uint16 = 0x8664
	coffMachineARM64 uint16 = 0xAA64
	coffMachine386   uint16 = 0x014C

	relocAMD64Addr32NB uint16 = 0x0003
	relocARM64Addr32NB uint16 = 0x0002
	reloc386Dir32NB    uint16 = 0x0007

	scnRsrcFlags uint32 = 0x40000040 // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ
)

type winResLeaf struct {
	id   uint32
	data []byte
}

type winResGroup struct {
	typeID uint32
	items  []winResLeaf
}

func writeWindowsSyso(pkgDir, targetArch, name, displayName, bundleID, version, copyright string, icoBytes []byte) (func(), error) {
	if targetArch == "" {
		targetArch = "amd64"
	}
	unlock, err := lockWindowsSyso(pkgDir, targetArch)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := func() { unlock() }

	// Clean up stale temporary Etch .syso files for this architecture only so
	// concurrent multi-arch builds against the same pkgDir never delete each other's files.
	if stale, err := filepath.Glob(filepath.Join(pkgDir, fmt.Sprintf("rsrc_etch_*_windows_%s.syso", targetArch))); err == nil {
		for _, p := range stale {
			_ = os.Remove(p)
		}
	}
	machine, relocType, err := coffTargetForArch(targetArch)
	if err != nil {
		cleanupOnErr()
		return nil, err
	}
	if bundleID == "" {
		bundleID = "com.ekesti.etch.app"
	}
	if version == "" {
		version = "0.1.0"
	}
	if displayName == "" {
		displayName = name
	}

	var groups []winResGroup
	if len(icoBytes) > 0 {
		icons, groupData, ierr := parseICOForResources(icoBytes)
		if ierr != nil {
			cleanupOnErr()
			return nil, fmt.Errorf("parse windows icon: %w", ierr)
		}
		if len(icons) > 0 {
			groups = append(groups, winResGroup{typeID: rtIcon, items: icons})
			groups = append(groups, winResGroup{typeID: rtGroupIcon, items: []winResLeaf{{id: 1, data: groupData}}})
		}
	}

	verBytes := buildVSVersionInfo(displayName, bundleID, version, copyright)
	groups = append(groups, winResGroup{
		typeID: rtVersion,
		items:  []winResLeaf{{id: 1, data: verBytes}},
	})

	manifestBytes := buildWindowsManifest(name, version, bundleID)
	groups = append(groups, winResGroup{
		typeID: rtManifest,
		items:  []winResLeaf{{id: 1, data: manifestBytes}},
	})

	slices.SortFunc(groups, func(a, b winResGroup) int {
		if a.typeID < b.typeID {
			return -1
		}
		if a.typeID > b.typeID {
			return 1
		}
		return 0
	})

	coffBytes := buildCOFFRsrc(machine, relocType, groups)
	f, err := os.CreateTemp(pkgDir, fmt.Sprintf("rsrc_etch_*_windows_%s.syso", targetArch))
	if err != nil {
		cleanupOnErr()
		return nil, err
	}
	sysoPath := f.Name()
	_, writeErr := f.Write(coffBytes)
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(sysoPath)
		cleanupOnErr()
		return nil, writeErr
	}
	if closeErr != nil {
		_ = os.Remove(sysoPath)
		cleanupOnErr()
		return nil, closeErr
	}
	return func() {
		_ = os.Remove(sysoPath)
		unlock()
	}, nil
}

func coffTargetForArch(arch string) (machine uint16, relocType uint16, err error) {
	switch arch {
	case "amd64", "":
		return coffMachineAMD64, relocAMD64Addr32NB, nil
	case "arm64":
		return coffMachineARM64, relocARM64Addr32NB, nil
	case "386":
		return coffMachine386, reloc386Dir32NB, nil
	default:
		return 0, 0, fmt.Errorf("unsupported Windows architecture %q for resource embedding", arch)
	}
}

func buildCOFFRsrc(machine, relocType uint16, groups []winResGroup) []byte {
	// Resource directory layout:
	//   Root dir (typeID -> Type dir)
	//   Type dirs (itemID -> Lang dir)
	//   Lang dirs (langENUS -> DataEntry)
	//   DataEntries (16 bytes each)
	//   Payloads (aligned to 8 bytes)
	type dirLayout struct {
		rootOff    int
		typeOffs   []int
		langOffs   [][]int
		dataOffs   [][]int
		payloadOff [][]int
		totalSize  int
	}
	dirSize := func(n int) int { return 16 + n*8 }

	var dl dirLayout
	cursor := 0
	dl.rootOff = cursor
	cursor += dirSize(len(groups))

	dl.typeOffs = make([]int, len(groups))
	for i, g := range groups {
		dl.typeOffs[i] = cursor
		cursor += dirSize(len(g.items))
	}

	dl.langOffs = make([][]int, len(groups))
	for i, g := range groups {
		dl.langOffs[i] = make([]int, len(g.items))
		for j := range g.items {
			dl.langOffs[i][j] = cursor
			cursor += dirSize(1)
		}
	}

	dl.dataOffs = make([][]int, len(groups))
	for i, g := range groups {
		dl.dataOffs[i] = make([]int, len(g.items))
		for j := range g.items {
			dl.dataOffs[i][j] = cursor
			cursor += 16
		}
	}

	dl.payloadOff = make([][]int, len(groups))
	for i, g := range groups {
		dl.payloadOff[i] = make([]int, len(g.items))
		for j, it := range g.items {
			cursor = alignUp(cursor, 8)
			dl.payloadOff[i][j] = cursor
			cursor += len(it.data)
		}
	}
	cursor = alignUp(cursor, 4)
	dl.totalSize = cursor

	rsrc := make([]byte, dl.totalSize)
	writeDir := func(off, idEntries int) {
		binary.LittleEndian.PutUint16(rsrc[off+14:], uint16(idEntries))
	}
	writeEntry := func(off int, id, target uint32) {
		binary.LittleEndian.PutUint32(rsrc[off:], id)
		binary.LittleEndian.PutUint32(rsrc[off+4:], target)
	}

	writeDir(dl.rootOff, len(groups))
	var relocOffsets []uint32
	for i, g := range groups {
		writeEntry(dl.rootOff+16+i*8, g.typeID, 0x80000000|uint32(dl.typeOffs[i]))
		writeDir(dl.typeOffs[i], len(g.items))
		for j, it := range g.items {
			writeEntry(dl.typeOffs[i]+16+j*8, it.id, 0x80000000|uint32(dl.langOffs[i][j]))
			writeDir(dl.langOffs[i][j], 1)
			dOff := dl.dataOffs[i][j]
			writeEntry(dl.langOffs[i][j]+16, langENUS, uint32(dOff))
			pOff := dl.payloadOff[i][j]
			binary.LittleEndian.PutUint32(rsrc[dOff:], uint32(pOff))
			binary.LittleEndian.PutUint32(rsrc[dOff+4:], uint32(len(it.data)))
			relocOffsets = append(relocOffsets, uint32(dOff))
			copy(rsrc[pOff:], it.data)
		}
	}

	const coffHdrSize = 20
	const sectHdrSize = 40
	rawOff := coffHdrSize + sectHdrSize
	relocOff := rawOff + len(rsrc)
	symOff := relocOff + len(relocOffsets)*10

	out := make([]byte, symOff+18+4)
	// IMAGE_FILE_HEADER
	binary.LittleEndian.PutUint16(out[0:], machine)
	binary.LittleEndian.PutUint16(out[2:], 1)
	binary.LittleEndian.PutUint32(out[8:], uint32(symOff))
	binary.LittleEndian.PutUint32(out[12:], 1)
	// IMAGE_SECTION_HEADER (.rsrc)
	copy(out[coffHdrSize:], ".rsrc")
	binary.LittleEndian.PutUint32(out[coffHdrSize+8:], uint32(len(rsrc)))
	binary.LittleEndian.PutUint32(out[coffHdrSize+16:], uint32(len(rsrc)))
	binary.LittleEndian.PutUint32(out[coffHdrSize+20:], uint32(rawOff))
	binary.LittleEndian.PutUint32(out[coffHdrSize+24:], uint32(relocOff))
	binary.LittleEndian.PutUint16(out[coffHdrSize+32:], uint16(len(relocOffsets)))
	binary.LittleEndian.PutUint32(out[coffHdrSize+36:], scnRsrcFlags)

	copy(out[rawOff:], rsrc)

	for i, ro := range relocOffsets {
		off := relocOff + i*10
		binary.LittleEndian.PutUint32(out[off:], ro)
		binary.LittleEndian.PutUint32(out[off+4:], 0) // symbol 0: .rsrc
		binary.LittleEndian.PutUint16(out[off+8:], relocType)
	}

	// Single static section symbol ".rsrc"
	copy(out[symOff:], ".rsrc")
	binary.LittleEndian.PutUint16(out[symOff+12:], 1) // SectionNumber (1-based)
	out[symOff+16] = 3                                // IMAGE_SYM_CLASS_STATIC
	// String table size (4 bytes == empty string table)
	binary.LittleEndian.PutUint32(out[symOff+18:], 4)
	return out
}

func alignUp(n, align int) int {
	rem := n % align
	if rem == 0 {
		return n
	}
	return n + (align - rem)
}

func parseVersion4(v string) (uint16, uint16, uint16, uint16) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var nums [4]uint16
	for i := 0; i < len(parts) && i < 4; i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 && n <= 0xFFFF {
			nums[i] = uint16(n)
		}
	}
	return nums[0], nums[1], nums[2], nums[3]
}

func appendUTF16Z(b []byte, s string) []byte {
	u := utf16.Encode([]rune(s))
	for _, c := range u {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return binary.LittleEndian.AppendUint16(b, 0)
}

func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func buildVersionBlock(wValueLen, wType uint16, key string, value []byte, children ...[]byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0, 0}) // placeholder wLength
	_ = binary.Write(&b, binary.LittleEndian, wValueLen)
	_ = binary.Write(&b, binary.LittleEndian, wType)
	b.Write(appendUTF16Z(nil, key))
	buf := pad4(b.Bytes())
	if len(value) > 0 {
		buf = append(buf, value...)
		if len(children) > 0 {
			buf = pad4(buf)
		}
	}
	for i, ch := range children {
		buf = pad4(buf)
		buf = append(buf, ch...)
		if i+1 < len(children) {
			buf = pad4(buf)
		}
	}
	binary.LittleEndian.PutUint16(buf[0:], uint16(len(buf)))
	return buf
}

func buildVSVersionInfo(name, bundleID, version, copyright string) []byte {
	v0, v1, v2, v3 := parseVersion4(version)
	verStr := fmt.Sprintf("%d.%d.%d.%d", v0, v1, v2, v3)
	ms := (uint32(v0) << 16) | uint32(v1)
	ls := (uint32(v2) << 16) | uint32(v3)

	fixed := make([]byte, 52)
	binary.LittleEndian.PutUint32(fixed[0:], 0xFEEF04BD)  // dwSignature
	binary.LittleEndian.PutUint32(fixed[4:], 0x00010000)  // dwStrucVersion
	binary.LittleEndian.PutUint32(fixed[8:], ms)          // dwFileVersionMS
	binary.LittleEndian.PutUint32(fixed[12:], ls)         // dwFileVersionLS
	binary.LittleEndian.PutUint32(fixed[16:], ms)         // dwProductVersionMS
	binary.LittleEndian.PutUint32(fixed[20:], ls)         // dwProductVersionLS
	binary.LittleEndian.PutUint32(fixed[24:], 0x3F)       // dwFileFlagsMask
	binary.LittleEndian.PutUint32(fixed[32:], 0x00040004) // VOS_NT_WINDOWS32
	binary.LittleEndian.PutUint32(fixed[36:], 1)          // VFT_APP

	strEntry := func(k, v string) []byte {
		u16 := appendUTF16Z(nil, v)
		return buildVersionBlock(uint16(len(u16)/2), 1, k, u16)
	}
	// Keys sorted cleanly for deterministic output; includes EtchIdentifier for App.Package().
	strEntries := [][]byte{
		strEntry("EtchIdentifier", bundleID),
		strEntry("FileDescription", name),
		strEntry("FileVersion", verStr),
	}
	if copyright != "" {
		strEntries = append(strEntries, strEntry("LegalCopyright", copyright))
	}
	strEntries = append(strEntries,
		strEntry("ProductName", name),
		strEntry("ProductVersion", version),
	)
	strTable := buildVersionBlock(0, 1, "040904b0", nil, strEntries...)
	strFileInfo := buildVersionBlock(0, 1, "StringFileInfo", nil, strTable)

	transVal := []byte{0x09, 0x04, 0xb0, 0x04} // lang 0x0409, codePage 0x04b0
	varEntry := buildVersionBlock(4, 0, "Translation", transVal)
	varFileInfo := buildVersionBlock(0, 1, "VarFileInfo", nil, varEntry)

	return buildVersionBlock(uint16(len(fixed)), 0, "VS_VERSION_INFO", fixed, strFileInfo, varFileInfo)
}

func buildWindowsManifest(name, version, bundleID string) []byte {
	v0, v1, v2, v3 := parseVersion4(version)
	ver4 := fmt.Sprintf("%d.%d.%d.%d", v0, v1, v2, v3)
	ident := bundleID
	if ident == "" {
		ident = name
	}
	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="%s" processorArchitecture="*" name="%s" type="win32"/>
  <description>%s</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
`, ver4, xmlEscape(ident), xmlEscape(name))
	return []byte(xml)
}

func parseICOForResources(raw []byte) (icons []winResLeaf, groupData []byte, err error) {
	if len(raw) < 6 {
		return nil, nil, fmt.Errorf("file too short for ICO header")
	}
	resType := binary.LittleEndian.Uint16(raw[2:])
	count := int(binary.LittleEndian.Uint16(raw[4:]))
	if resType != 1 || count <= 0 {
		return nil, nil, fmt.Errorf("not a valid ICO image (type=%d count=%d)", resType, count)
	}
	hdrEnd := 6 + count*16
	if len(raw) < hdrEnd {
		return nil, nil, fmt.Errorf("truncated ICO directory")
	}

	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))     // reserved
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))     // type = 1 (icon)
	_ = binary.Write(&grp, binary.LittleEndian, uint16(count)) // count

	icons = make([]winResLeaf, 0, count)
	for i := range count {
		entry := raw[6+i*16 : 6+(i+1)*16]
		bytesInRes := binary.LittleEndian.Uint32(entry[8:])
		imgOff := binary.LittleEndian.Uint32(entry[12:])
		endOff := uint64(imgOff) + uint64(bytesInRes)
		if bytesInRes == 0 || endOff > uint64(len(raw)) {
			return nil, nil, fmt.Errorf("invalid ICO entry %d bounds (%d+%d > %d)", i, imgOff, bytesInRes, len(raw))
		}
		id := uint32(i + 1)
		data := append([]byte(nil), raw[imgOff:endOff]...)
		icons = append(icons, winResLeaf{id: id, data: data})

		// GRPICONDIRENTRY: first 12 bytes match ICONDIRENTRY, followed by uint16 nID.
		grp.Write(entry[:12])
		_ = binary.Write(&grp, binary.LittleEndian, uint16(id))
	}
	return icons, grp.Bytes(), nil
}
