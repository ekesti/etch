package pkgcmd

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
)

const rpmRelease = "1"

var rpmArchMap = map[string]struct {
	name string
	num  uint16
}{
	"amd64":   {"x86_64", 1},
	"arm64":   {"aarch64", 19},
	"386":     {"i386", 1},
	"arm":     {"armv7hl", 12},
	"riscv64": {"riscv64", 22},
}

var rpmVersionRe = regexp.MustCompile(`[^A-Za-z0-9._+~^]+`)

// RPMVersion converts a semantic version string into an RPM-compatible version.
func RPMVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, build, _ := strings.Cut(v, "+")
	v, pre, _ := strings.Cut(v, "-")
	if pre != "" {
		v += "~" + pre
	}
	if build != "" {
		v += "+" + build
	}
	if v = rpmVersionRe.ReplaceAllString(v, "_"); v == "" {
		return "0"
	}
	return v
}

// RPMArch returns the RPM architecture name for goarch.
func RPMArch(goarch string) (string, bool) {
	a, ok := rpmArchMap[goarch]
	return a.name, ok
}

type rpmPayloadFile struct {
	absPath string // leading slash, e.g. "/opt/app/app"
	mode    uint16 // POSIX mode including file type bits
	data    []byte // file content (for regular files)
	linkTo  string // symlink target (for symlinks)
	mtime   uint32
}

// BuildRPMFlat builds a pure-Go RPM v3 binary package from a flat Linux staging
// directory, installing app files under /opt/<slug> with desktop entry, hicolor
// icons, optional MIME package XML, and /usr/bin command symlinks.
func BuildRPMFlat(cfg *appconfig.Config, stageDir, execName, goarch string, installed []string, iconPath string) (string, error) {
	archInfo, ok := rpmArchMap[goarch]
	if !ok {
		return "", fmt.Errorf("unsupported RPM architecture %q", goarch)
	}
	if cfg == nil {
		cfg = &appconfig.Config{}
		cfg.ApplyDefaults()
	}
	slug := cfg.Slug
	if slug == "" {
		slug = appconfig.Slugify(cfg.Name)
	}
	ver := RPMVersion(cfg.Version)
	now := uint32(time.Now().UTC().Unix())

	var files []rpmPayloadFile
	seenPaths := map[string]bool{}
	addFile := func(f rpmPayloadFile) {
		f.absPath = path.Clean("/" + strings.TrimPrefix(f.absPath, "/"))
		if seenPaths[f.absPath] {
			return
		}
		seenPaths[f.absPath] = true
		if f.mtime == 0 {
			f.mtime = now
		}
		files = append(files, f)
	}
	addDir := func(p string) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o040755, mtime: now})
	}
	addReg := func(p string, data []byte, perm uint16) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o100000 | (perm & 0o7777), data: data, mtime: now})
	}
	addLink := func(p, target string) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o120777, linkTo: target, mtime: now})
	}

	optDir := "/opt/" + slug
	addDir(optDir)

	for _, entry := range optEntries(installed, execName) {
		full := filepath.Join(stageDir, entry)
		err := filepath.WalkDir(full, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, err := filepath.Rel(stageDir, p)
			if err != nil {
				return err
			}
			target := optDir + "/" + filepath.ToSlash(rel)
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			switch {
			case info.IsDir():
				addDir(target)
			case info.Mode()&os.ModeSymlink != 0:
				link, err := os.Readlink(p)
				if err != nil {
					return err
				}
				addLink(target, link)
			default:
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				perm := uint16(0o644)
				if info.Mode().Perm()&0o111 != 0 {
					perm = 0o755
				}
				addReg(target, data, perm)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}

	for _, cmd := range cfg.Linux.Command {
		addLink("/usr/bin/"+cmd, "../../opt/"+slug+"/"+execName)
	}
	if xmlData := MIMEPackageXML(cfg); xmlData != "" {
		addReg("/usr/share/mime/packages/"+slug+".xml", []byte(xmlData), 0o644)
	}
	icons, err := linuxHicolorIcons(iconPath)
	if err != nil {
		return "", err
	}
	hasIcon := len(icons) > 0
	desktop := LinuxDesktopEntry(cfg, optDir+"/"+execName, slug, hasIcon)
	addReg("/usr/share/applications/"+slug+".desktop", []byte(desktop), 0o644)

	for _, ic := range icons {
		addReg("/"+ic.targetPath(slug), ic.data, 0o644)
	}

	outPath := filepath.Join(stageDir, fmt.Sprintf("%s-%s-%s.%s.rpm", slug, ver, rpmRelease, archInfo.name))
	if err := writeRPMArchive(cfg, slug, ver, archInfo.name, archInfo.num, now, files, outPath); err != nil {
		return "", err
	}
	return outPath, nil
}

// BuildRPM builds a pure-Go RPM v3 binary package from a built Linux .AppDir
// bundle, installing under /opt/<slug> with desktop entry, hicolor icons, and
// /usr/bin symlinks.
func BuildRPM(cfg *appconfig.Config, appDir, goarch, outPath string) error {
	archInfo, ok := rpmArchMap[goarch]
	if !ok {
		return fmt.Errorf("unsupported RPM architecture %q", goarch)
	}
	if cfg == nil {
		cfg = &appconfig.Config{}
		cfg.ApplyDefaults()
	}
	slug := cfg.Slug
	if slug == "" {
		slug = appconfig.Slugify(cfg.Name)
	}
	ver := RPMVersion(cfg.Version)
	execName := cfg.ExecutableName()
	now := uint32(time.Now().UTC().Unix())

	var files []rpmPayloadFile
	seenPaths := map[string]bool{}
	addFile := func(f rpmPayloadFile) {
		f.absPath = path.Clean("/" + strings.TrimPrefix(f.absPath, "/"))
		if seenPaths[f.absPath] {
			return
		}
		seenPaths[f.absPath] = true
		if f.mtime == 0 {
			f.mtime = now
		}
		files = append(files, f)
	}
	addDir := func(p string) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o040755, mtime: now})
	}
	addReg := func(p string, data []byte, perm uint16) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o100000 | (perm & 0o7777), data: data, mtime: now})
	}
	addLink := func(p, target string) {
		addFile(rpmPayloadFile{absPath: p, mode: 0o120777, linkTo: target, mtime: now})
	}

	optDir := "/opt/" + slug
	addDir(optDir)

	binDir := filepath.Join(appDir, "usr", "bin")
	binSrc := filepath.Join(binDir, execName)
	binData, err := os.ReadFile(binSrc)
	if err != nil {
		return fmt.Errorf("missing AppDir binary %s: %w", binSrc, err)
	}
	addReg(optDir+"/"+execName, binData, 0o755)

	copyAppDirResources := func(srcRoot, skipName string) error {
		if _, serr := os.Stat(srcRoot); serr != nil {
			return nil
		}
		return filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || p == srcRoot {
				return werr
			}
			rel, rerr := filepath.Rel(srcRoot, p)
			if rerr != nil {
				return rerr
			}
			slashRel := filepath.ToSlash(rel)
			if skipName != "" && slashRel == skipName {
				return nil
			}
			target := optDir + "/" + slashRel
			if d.IsDir() {
				addDir(target)
				return nil
			}
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			info, _ := d.Info()
			perm := uint16(0o644)
			if info != nil && info.Mode().Perm()&0o111 != 0 {
				perm = 0o755
			}
			addReg(target, data, perm)
			return nil
		})
	}
	if err := copyAppDirResources(binDir, execName); err != nil {
		return err
	}
	if err := copyAppDirResources(filepath.Join(appDir, "usr", "share", slug), ""); err != nil {
		return err
	}

	if desktopData, err := os.ReadFile(filepath.Join(appDir, execName+".desktop")); err == nil {
		rewritten := strings.ReplaceAll(string(desktopData),
			"Exec="+execName,
			"Exec=/opt/"+slug+"/"+execName)
		rewritten = strings.ReplaceAll(rewritten,
			`Exec="`+execName+`"`,
			`Exec="/opt/`+slug+`/`+execName+`"`)
		addReg("/usr/share/applications/"+slug+".desktop", []byte(rewritten), 0o644)
	}

	iconRoot := filepath.Join(appDir, "usr", "share", "icons", "hicolor")
	if _, err := os.Stat(iconRoot); err == nil {
		_ = filepath.WalkDir(iconRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return werr
			}
			rel, _ := filepath.Rel(filepath.Join(appDir, "usr"), p)
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			addReg("/usr/"+filepath.ToSlash(rel), data, 0o644)
			return nil
		})
	}

	cmds := cfg.Linux.Command
	if len(cmds) == 0 {
		cmds = []string{slug}
	}
	for _, cmd := range cmds {
		addLink("/usr/bin/"+cmd, "/opt/"+slug+"/"+execName)
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return writeRPMArchive(cfg, slug, ver, archInfo.name, archInfo.num, now, files, outPath)
}

func writeRPMArchive(cfg *appconfig.Config, slug, ver, archName string, archNum uint16, now uint32, files []rpmPayloadFile, outPath string) error {
	slices.SortFunc(files, func(a, b rpmPayloadFile) int {
		return strings.Compare(a.absPath, b.absPath)
	})

	cpioRaw, err := buildCPIONewc(files)
	if err != nil {
		return err
	}
	var gzBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := gz.Write(cpioRaw); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	payload := gzBuf.Bytes()

	header := buildRPMMainHeader(cfg, slug, ver, archName, now, files)
	sigHeader := buildRPMSigHeader(header, payload, uint32(len(cpioRaw)))
	lead := buildRPMLead(fmt.Sprintf("%s-%s-%s", slug, ver, rpmRelease), archNum)

	var out bytes.Buffer
	out.Grow(len(lead) + len(sigHeader) + len(header) + len(payload))
	out.Write(lead)
	out.Write(sigHeader)
	out.Write(header)
	out.Write(payload)
	return os.WriteFile(outPath, out.Bytes(), 0o644)
}

func buildRPMLead(nevra string, archNum uint16) []byte {
	var lead [96]byte
	lead[0], lead[1], lead[2], lead[3] = 0xed, 0xab, 0xee, 0xdb
	lead[4] = 3                                     // major
	lead[5] = 0                                     // minor
	binary.BigEndian.PutUint16(lead[6:8], 0)        // binary package
	binary.BigEndian.PutUint16(lead[8:10], archNum) // architecture
	copy(lead[10:75], nevra)                        // 65 bytes + NUL
	binary.BigEndian.PutUint16(lead[76:78], 1)      // Linux OS
	binary.BigEndian.PutUint16(lead[78:80], 5)      // header-style signature
	return lead[:]
}

const (
	rpmTypeInt16       uint32 = 3
	rpmTypeInt32       uint32 = 4
	rpmTypeString      uint32 = 6
	rpmTypeBin         uint32 = 7
	rpmTypeStringArray uint32 = 8
	rpmTypeI18NString  uint32 = 9
)

type rpmTag struct {
	id    uint32
	typ   uint32
	count uint32
	data  []byte
}

func rpmStringTag(id uint32, s string) rpmTag {
	return rpmTag{id: id, typ: rpmTypeString, count: 1, data: append([]byte(s), 0)}
}

func rpmI18NTag(id uint32, s string) rpmTag {
	return rpmTag{id: id, typ: rpmTypeI18NString, count: 1, data: append([]byte(s), 0)}
}

func rpmStringArrayTag(id uint32, vals []string) rpmTag {
	var b bytes.Buffer
	for _, v := range vals {
		b.WriteString(v)
		b.WriteByte(0)
	}
	return rpmTag{id: id, typ: rpmTypeStringArray, count: uint32(len(vals)), data: b.Bytes()}
}

func rpmInt32Tag(id uint32, vals ...uint32) rpmTag {
	b := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint32(b[4*i:], v)
	}
	return rpmTag{id: id, typ: rpmTypeInt32, count: uint32(len(vals)), data: b}
}

func rpmInt16Tag(id uint32, vals ...uint16) rpmTag {
	b := make([]byte, 2*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint16(b[2*i:], v)
	}
	return rpmTag{id: id, typ: rpmTypeInt16, count: uint32(len(vals)), data: b}
}

func rpmBinTag(id uint32, data []byte) rpmTag {
	return rpmTag{id: id, typ: rpmTypeBin, count: uint32(len(data)), data: data}
}

func encodeRPMHeader(regionTag uint32, tags []rpmTag, padTo8 bool) []byte {
	sorted := slices.Clone(tags)
	slices.SortFunc(sorted, func(a, b rpmTag) int {
		if a.id < b.id {
			return -1
		}
		if a.id > b.id {
			return 1
		}
		return 0
	})

	type indexEntry struct {
		id     uint32
		typ    uint32
		offset uint32
		count  uint32
	}

	var store bytes.Buffer
	entries := make([]indexEntry, 0, len(sorted)+1)

	for _, t := range sorted {
		align := 1
		switch t.typ {
		case rpmTypeInt16:
			align = 2
		case rpmTypeInt32:
			align = 4
		}
		for store.Len()%align != 0 {
			store.WriteByte(0)
		}
		entries = append(entries, indexEntry{
			id:     t.id,
			typ:    t.typ,
			offset: uint32(store.Len()),
			count:  t.count,
		})
		store.Write(t.data)
	}

	// Immutable region tag (62 for signature header, 63 for main header).
	nindex := uint32(len(entries) + 1)
	regionOffset := uint32(store.Len())
	var regionTrailer [16]byte
	binary.BigEndian.PutUint32(regionTrailer[0:4], regionTag)
	binary.BigEndian.PutUint32(regionTrailer[4:8], rpmTypeBin)
	neg := -int32(nindex * 16)
	binary.BigEndian.PutUint32(regionTrailer[8:12], uint32(neg))
	binary.BigEndian.PutUint32(regionTrailer[12:16], 16)
	store.Write(regionTrailer[:])

	allEntries := make([]indexEntry, 0, nindex)
	allEntries = append(allEntries, indexEntry{
		id:     regionTag,
		typ:    rpmTypeBin,
		offset: regionOffset,
		count:  16,
	})
	allEntries = append(allEntries, entries...)

	var out bytes.Buffer
	out.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0x00, 0x00, 0x00, 0x00})
	_ = binary.Write(&out, binary.BigEndian, nindex)
	_ = binary.Write(&out, binary.BigEndian, uint32(store.Len()))
	for _, e := range allEntries {
		_ = binary.Write(&out, binary.BigEndian, e.id)
		_ = binary.Write(&out, binary.BigEndian, e.typ)
		_ = binary.Write(&out, binary.BigEndian, e.offset)
		_ = binary.Write(&out, binary.BigEndian, e.count)
	}
	out.Write(store.Bytes())
	if padTo8 {
		for out.Len()%8 != 0 {
			out.WriteByte(0)
		}
	}
	return out.Bytes()
}

func buildRPMMainHeader(cfg *appconfig.Config, slug, ver, arch string, buildTime uint32, files []rpmPayloadFile) []byte {
	summary := strings.TrimSpace(cfg.Linux.Comment)
	if summary == "" {
		summary = cfg.Name
	}
	license := strings.TrimSpace(cfg.License)
	if license == "" {
		license = "Proprietary"
	}
	packager := strings.TrimSpace(cfg.Linux.Maintainer)
	if packager == "" {
		packager = cfg.PublisherName()
	}

	var (
		totalSize  uint32
		fileSizes  = make([]uint32, len(files))
		fileModes  = make([]uint16, len(files))
		fileRdevs  = make([]uint16, len(files))
		fileMtimes = make([]uint32, len(files))
		fileDigest = make([]string, len(files))
		fileLinks  = make([]string, len(files))
		fileFlags  = make([]uint32, len(files))
		fileUsers  = make([]string, len(files))
		fileGroups = make([]string, len(files))
		dirIndexes = make([]uint32, len(files))
		baseNames  = make([]string, len(files))
		dirNames   []string
		dirMap     = map[string]uint32{}
	)

	for i, f := range files {
		dir, base := path.Split(f.absPath)
		if dir == "" {
			dir = "/"
		}
		idx, ok := dirMap[dir]
		if !ok {
			idx = uint32(len(dirNames))
			dirMap[dir] = idx
			dirNames = append(dirNames, dir)
		}
		dirIndexes[i] = idx
		baseNames[i] = base
		fileModes[i] = f.mode
		fileMtimes[i] = f.mtime
		fileUsers[i] = "root"
		fileGroups[i] = "root"
		switch f.mode & 0o170000 {
		case 0o100000:
			fileSizes[i] = uint32(len(f.data))
			totalSize += uint32(len(f.data))
			sum := sha256.Sum256(f.data)
			fileDigest[i] = hex.EncodeToString(sum[:])
		case 0o120000:
			fileSizes[i] = uint32(len(f.linkTo))
			fileLinks[i] = f.linkTo
		}
	}

	const rpmSenseRPMLib uint32 = 1<<24 | 1<<1 | 1<<3 // RPMSENSE_RPMLIB | LESS | EQUAL
	reqFlags := []uint32{rpmSenseRPMLib, rpmSenseRPMLib, rpmSenseRPMLib}
	reqNames := []string{
		"rpmlib(CompressedFileNames)",
		"rpmlib(FileDigests)",
		"rpmlib(PayloadFilesHavePrefix)",
	}
	reqVers := []string{"3.0.4-1", "4.6.0-1", "4.0-1"}

	tags := []rpmTag{
		rpmStringTag(1000, slug),
		rpmStringTag(1001, ver),
		rpmStringTag(1002, rpmRelease),
		rpmI18NTag(1004, summary),
		rpmI18NTag(1005, summary),
		rpmInt32Tag(1006, buildTime),
		rpmInt32Tag(1009, totalSize),
		rpmStringTag(1014, license),
		rpmStringTag(1015, packager),
		rpmI18NTag(1016, "Applications/System"),
		rpmStringTag(1021, "linux"),
		rpmStringTag(1022, arch),
		rpmInt32Tag(1028, fileSizes...),
		rpmInt16Tag(1030, fileModes...),
		rpmInt16Tag(1033, fileRdevs...),
		rpmInt32Tag(1034, fileMtimes...),
		rpmStringArrayTag(1035, fileDigest),
		rpmStringArrayTag(1036, fileLinks),
		rpmInt32Tag(1037, fileFlags...),
		rpmStringArrayTag(1039, fileUsers),
		rpmStringArrayTag(1040, fileGroups),
		rpmStringTag(1044, fmt.Sprintf("%s-%s-%s.src.rpm", slug, ver, rpmRelease)),
		rpmInt32Tag(1048, reqFlags...),
		rpmStringArrayTag(1049, reqNames),
		rpmStringArrayTag(1050, reqVers),
		rpmInt32Tag(1116, dirIndexes...),
		rpmStringArrayTag(1117, baseNames),
		rpmStringArrayTag(1118, dirNames),
		rpmStringTag(1124, "cpio"),
		rpmStringTag(1125, "gzip"),
		rpmStringTag(1126, "9"),
		rpmInt32Tag(5011, 8), // PGPHASHALGO_SHA256
	}
	return encodeRPMHeader(63, tags, false)
}

func buildRPMSigHeader(mainHeader, payload []byte, payloadUncompressed uint32) []byte {
	hdrSHA1 := sha1.Sum(mainHeader)
	hdrSHA256 := sha256.Sum256(mainHeader)
	md5Hash := md5.New()
	md5Hash.Write(mainHeader)
	md5Hash.Write(payload)
	md5Sum := md5Hash.Sum(nil)

	tags := []rpmTag{
		rpmStringTag(269, hex.EncodeToString(hdrSHA1[:])),
		rpmStringTag(273, hex.EncodeToString(hdrSHA256[:])),
		rpmInt32Tag(1000, uint32(len(mainHeader)+len(payload))),
		rpmBinTag(1004, md5Sum),
		rpmInt32Tag(1007, payloadUncompressed),
	}
	return encodeRPMHeader(62, tags, true)
}

func buildCPIONewc(files []rpmPayloadFile) ([]byte, error) {
	var buf bytes.Buffer
	writeEntry := func(ino uint32, name string, mode uint32, mtime uint32, body []byte) {
		nameBytes := append([]byte(name), 0)
		nlink := uint32(1)
		if mode&0o170000 == 0o040000 {
			nlink = 2
		}
		fmt.Fprintf(&buf, "070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X",
			ino, mode, 0, 0, nlink, mtime, uint32(len(body)), 0, 0, 0, 0, uint32(len(nameBytes)), 0)
		buf.Write(nameBytes)
		for buf.Len()%4 != 0 {
			buf.WriteByte(0)
		}
		if len(body) > 0 {
			buf.Write(body)
			for buf.Len()%4 != 0 {
				buf.WriteByte(0)
			}
		}
	}

	for i, f := range files {
		cpioName := "." + f.absPath
		var body []byte
		switch f.mode & 0o170000 {
		case 0o100000:
			body = f.data
		case 0o120000:
			body = []byte(f.linkTo)
		}
		writeEntry(uint32(i+1), cpioName, uint32(f.mode), f.mtime, body)
	}
	writeEntry(0, "TRAILER!!!", 0, 0, nil)
	return buf.Bytes(), nil
}
