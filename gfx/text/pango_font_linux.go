//go:build linux && !android && (amd64 || arm64)

package text

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unsafe"
)

// pangoFamily returns the family list of a style for Pango, where
// fontconfig knows the generic families, and system-ui is the desktop's
// interface font, ui, when the app knows it. The family before returns
// for the first generic family, if any, goes before it, or after the
// list without one.
func pangoFamily(list, ui string, before func(generic string) string) string {
	var out []string
	systemUI := []string{"system-ui", "sans-serif"}
	if ui != "" {
		systemUI = []string{ui, "system-ui", "sans-serif"}
	}
	insert := func(generic string) {
		if before != nil {
			if f := before(generic); f != "" {
				out = append(out, f)
			}
			before = nil
		}
	}
	for _, f := range familyList(list) {
		switch g := generic(f); g {
		case "system-ui":
			insert(g)
			out = append(out, systemUI...)
		case "":
			out = append(out, f)
		default:
			insert(g)
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		insert("system-ui")
		out = append(out, systemUI...)
	}
	insert("system-ui")
	return strings.Join(out, ",")
}

// hanFamily returns the family fontconfig picks for a generic family in
// a language that writes Han, as fc-match does, when that family's font
// supports the language; "" otherwise.
func (e *pangoEngine) hanFamily(lang, generic string) string {
	lang = fcHanLang(lang)
	if generic == "system-ui" {
		generic = "sans-serif"
	}
	key := [2]string{lang, generic}
	if f, ok := e.hanFamilies[key]; ok {
		return f
	}
	l := &pangoLib
	family := ""
	if l.fcFontMatch != nil && l.fcLangSetHasLang != nil && l.fcPatternGetString != nil {
		p := l.fcPatternCreate()
		l.fcPatternAddString(p, "family", generic)
		l.fcPatternAddString(p, "lang", lang)
		l.fcConfigSubstitute(e.fcConfig, p, fcMatchPattern)
		l.fcDefaultSubstitute(p)
		var result int32
		if m := l.fcFontMatch(e.fcConfig, p, &result); m != 0 {
			var name *byte
			var langs uintptr
			if l.fcPatternGetString(m, "family", 0, &name) == fcResultMatch &&
				l.fcPatternGetLangSet(m, "lang", 0, &langs) == fcResultMatch && l.fcLangSetHasLang(langs, lang) == fcLangEqual {
				family = cString(name)
			}
			l.fcPatternDestroy(m)
		}
		l.fcPatternDestroy(p)
	}
	if len(e.hanFamilies) >= 512 {
		clear(e.hanFamilies)
	}
	e.hanFamilies[key] = family
	return family
}

// fcHanLang returns fontconfig's language for a language that writes
// Han: ja, ko, or zh-cn, zh-tw, zh-hk, zh-mo or zh-sg for Chinese, by
// script and region.
func fcHanLang(tag string) string {
	parts := strings.FieldsFunc(strings.ToLower(tag), func(r rune) bool { return r == '-' || r == '_' })
	if len(parts) == 0 {
		return "zh-cn"
	}
	switch parts[0] {
	case "ja", "ko":
		return parts[0]
	}
	script, region := "", ""
	for _, p := range parts[1:] {
		switch {
		case len(p) == 4 && script == "":
			script = p
		case len(p) == 2 && region == "":
			region = p
		}
	}
	switch {
	case (region == "tw" || region == "hk" || region == "mo") && script != "hans":
		return "zh-" + region
	case region == "sg" && script != "hant":
		return "zh-sg"
	case script == "hant":
		return "zh-tw"
	case script == "" && parts[0] == "yue":
		return "zh-hk"
	}
	return "zh-cn"
}

func (e *pangoEngine) desc(style Style) uintptr {
	key := Style{Family: style.Family, Size: style.FontSize(), Weight: style.weight(), Italic: style.Italic}
	if d, ok := e.descs[key]; ok {
		return d
	}
	l := &pangoLib
	if len(e.descs) >= 256 {
		for _, d := range e.descs {
			l.descFree(d)
		}
		clear(e.descs)
		e.layoutDesc = 0
	}
	d := l.descNew()
	l.descSetFamily(d, pangoFamily(key.Family, e.uiFamily, nil))
	l.descSetWeight(d, int32(key.Weight))
	if key.Italic {
		l.descSetStyle(d, pangoStyleItalic)
	} else {
		l.descSetStyle(d, pangoStyleNormal)
	}
	l.descSetAbsoluteSize(d, float64(key.Size)*pangoScale)
	e.fixTTCWeight(d, key.Weight)
	e.descs[key] = d
	return d
}

// Pango 1.58.2 mistakes a nonzero TTC face index (low 16 bits of FC_INDEX)
// for a named instance (high 16 bits). HarfBuzz then shapes at the default
// weight while FreeType draws at Fontconfig's wght. Only on a mismatch,
// select Regular or Bold on the same face and set wght explicitly.
func (e *pangoEngine) fixTTCWeight(d uintptr, weight int) {
	l := &pangoLib
	if l.descSetVariations == nil || l.fcPatternGetInteger == nil || l.fcPatternGetString == nil ||
		l.fontGetHBFont == nil || l.hbFontGetDesignAxisCoords == nil {
		return
	}
	base := 400
	if weight >= 600 {
		base = 700
	}
	var font uintptr
	if weight != base {
		font = l.fontMapLoadFont(e.fontMap, e.context, d)
	}
	// An explicit empty value clears any wght inherited from the base
	// description when this font is used for a span.
	l.descSetVariations(d, "")
	if font == 0 {
		return
	}
	defer gObjectUnref(font)
	var pattern uintptr
	l.gObjectGetPointer(font, "pattern", &pattern, 0)
	var index int32
	if pattern == 0 || l.fcPatternGetInteger(pattern, "index", 0, &index) != fcResultMatch || index <= 0 || index>>16 != 0 {
		return
	}
	var vars, file *byte
	if l.fcPatternGetString(pattern, "fontvariations", 0, &vars) != fcResultMatch ||
		l.fcPatternGetString(pattern, "file", 0, &file) != fcResultMatch {
		return
	}
	variation := cString(vars)
	value, ok := strings.CutPrefix(variation, "wght=")
	if !ok {
		return
	}
	want, err := strconv.ParseFloat(value, 32)
	actual, single := singleAxisCoord(font)
	if err != nil || !single || actual == float32(want) {
		return
	}
	l.descSetWeight(d, int32(base))
	l.descSetVariations(d, variation)
	if named := l.fontMapLoadFont(e.fontMap, e.context, d); named != 0 {
		defer gObjectUnref(named)
		var p uintptr
		l.gObjectGetPointer(named, "pattern", &p, 0)
		var namedIndex int32
		var path *byte
		got, single := singleAxisCoord(named)
		if single && got == float32(want) && p != 0 &&
			l.fcPatternGetInteger(p, "index", 0, &namedIndex) == fcResultMatch && namedIndex>>16 > 0 && namedIndex&0xffff == index &&
			l.fcPatternGetString(p, "file", 0, &path) == fcResultMatch && cString(path) == cString(file) {
			return
		}
	}
	l.descSetWeight(d, int32(weight))
	l.descSetVariations(d, "")
}

// Don't infer the position of wght in fonts with multiple axes.
func singleAxisCoord(font uintptr) (float32, bool) {
	if hb := pangoLib.fontGetHBFont(font); hb != 0 {
		var n uint32
		if coords := pangoLib.hbFontGetDesignAxisCoords(hb, &n); n == 1 && coords != nil {
			return *coords, true
		}
	}
	return 0, false
}

func (e *pangoEngine) font(style Style) *Font {
	font := pangoLib.fontMapLoadFont(e.fontMap, e.context, e.desc(style))
	if font == 0 {
		return nil
	}
	f := e.fontOf(font)
	gObjectUnref(font)
	return f
}

// fcFontColor queries Fontconfig's "color" bool property on a PangoFcFont's
// borrowed pattern so color emoji fonts are classified eagerly at fontOf time
// (before the first glyph is rasterized).
func fcFontColor(font uintptr) (color, known bool) {
	l := &pangoLib
	if font == 0 || l.gObjectGetPointer == nil || l.fcPatternGetBool == nil {
		return false, false
	}
	var pattern uintptr
	l.gObjectGetPointer(font, "pattern", &pattern, 0)
	if pattern == 0 {
		return false, false
	}
	var val int32
	if l.fcPatternGetBool(pattern, "color", 0, &val) == fcResultMatch {
		return val != 0, true
	}
	return false, false
}

// fontOf returns the Font of a PangoFont.
func (e *pangoEngine) fontOf(font uintptr) *Font {
	if f, ok := e.fonts[font]; ok {
		return f
	}
	l := &pangoLib
	l.gObjectRef(font)
	f := &Font{native: font}
	e.own(f)
	color, colorKnown := fcFontColor(font)
	if colorKnown {
		f.setColor(color)
	}
	var descName string
	if d := l.fontDescribeAbsolute(font); d != 0 {
		f.Size = float32(l.descGetSize(d)) / pangoScale
		if l.descGetFamily != nil && l.descGetWeight != nil && l.descGetStyle != nil {
			if fam := cString(l.descGetFamily(d)); fam != "" {
				stretch := int32(pangoStretchNormal)
				if l.descGetStretch != nil {
					stretch = l.descGetStretch(d)
				}
				var vars string
				if l.descGetVariations != nil {
					vars = cString(l.descGetVariations(d))
				}
				switch {
				case vars != "":
					descName = fmt.Sprintf("%s:%d:%d:%d:%s", fam, l.descGetWeight(d), l.descGetStyle(d), stretch, vars)
				case stretch != pangoStretchNormal:
					descName = fmt.Sprintf("%s:%d:%d:%d", fam, l.descGetWeight(d), l.descGetStyle(d), stretch)
				default:
					descName = fmt.Sprintf("%s:%d:%d", fam, l.descGetWeight(d), l.descGetStyle(d))
				}
			}
		}
		l.descFree(d)
	}
	if m := l.fontGetMetrics(font, 0); m != 0 {
		f.Ascent = float32(l.metricsGetAscent(m)) / pangoScale
		f.Descent = float32(l.metricsGetDescent(m)) / pangoScale
		// Hinted metrics are whole pixels (DIPs), rounded up.
		f.underlineTop = float32(l.metricsGetUnderlinePos(m)) / pangoScale
		f.underlineThick = float32(l.metricsGetUnderlineThick(m)) / pangoScale
		f.strikeTop = float32(l.metricsGetStrikePos(m)) / pangoScale
		f.strikeThick = float32(l.metricsGetStrikeThick(m)) / pangoScale
		if l.metricsGetHeight != nil {
			f.LineGap = max(float32(l.metricsGetHeight(m))/pangoScale-f.Ascent-f.Descent, 0)
		}
		l.metricsUnref(m)
	}
	if sf := l.fontGetScaledFont(font); sf != 0 {
		if l.cairoScaledFontTextExtent != nil {
			capSample := [2]byte{'H', 0}
			var ext cairoTextExtents
			l.cairoScaledFontTextExtent(sf, &capSample[0], &ext)
			if ext.yBearing < 0 {
				f.CapHeight = float32(-ext.yBearing)
			}
		}
		// Pre-create an independent unhinted 1x cairo_scaled_font_t from a
		// duplicated FcPattern while s.mu is already held so GlyphPath never
		// accesses PangoFont concurrently or acquires s.mu (MT-01 / TXTPLAT-10).
		if !(colorKnown && color) {
			if outlineSF := createOutlineScaledFont(font, sf); outlineSF != 0 {
				of := &pangoOutlineFont{scaledFont: outlineSF}
				runtime.AddCleanup(of, destroyPangoOutlineFont, outlineSF)
				f.data = of
			}
		}
	}
	if f.CapHeight <= 0 && f.Ascent > 0 {
		f.CapHeight = f.Ascent * 0.72
	}
	if descName != "" {
		f.face = glyphFaceKey{
			faceName: descName,
			sizeBits: math.Float32bits(f.Size),
			color:    color,
			valid:    true,
		}
	}
	e.fonts[font] = f
	return f
}

// fontMapFamilies lists the font map's families as fontconfig knows
// them, with the app's under their own names, without the generic families
// Pango adds (Sans, Serif, Monospace, System-ui), which are aliases rather
// than fonts.
func (e *pangoEngine) fontMapFamilies() []FontFamily {
	l := &pangoLib
	var arr *uintptr
	var n int32
	l.fontMapListFamilies(e.fontMap, &arr, &n)
	if arr != nil {
		defer l.gFree(uintptr(unsafe.Pointer(arr)))
	}
	var out []FontFamily
	for _, fam := range unsafe.Slice(arr, int(n)) {
		name := cString(l.fontFamilyGetName(fam))
		switch strings.ToLower(name) {
		case "", "sans", "serif", "monospace", "system-ui":
			continue
		}
		out = append(out, FontFamily{Name: name, Monospaced: l.fontFamilyIsMonospace(fam)})
	}
	return out
}

// appFamilies lists the families of the app's fonts, monospaced as
// fontconfig says their own families are.
func (e *pangoEngine) appFamilies() []FontFamily {
	if len(e.names) == 0 {
		return nil
	}
	mono := map[string]bool{} // by lowercased name
	for _, f := range e.fontMapFamilies() {
		mono[strings.ToLower(f.Name)] = f.Monospaced
	}
	out := make([]FontFamily, len(e.names))
	for i, name := range e.names {
		out[i] = FontFamily{Name: name, Monospaced: mono[strings.ToLower(e.appFamily[strings.ToLower(name)])]}
	}
	return out
}

// systemFamilies lists the font map's families without the app's, which it
// holds under their own names and the ones the app gave, as it is: a
// Pango font map is not thread-safe, so it lists them under the lock, as
// quickly as fontconfig does.
func (e *pangoEngine) systemFamilies() func() []FontFamily {
	app := map[string]bool{}
	for name, own := range e.appFamily {
		app[name] = true
		app[strings.ToLower(own)] = true
	}
	var out []FontFamily
	for _, f := range e.fontMapFamilies() {
		if !app[strings.ToLower(f.Name)] {
			out = append(out, f)
		}
	}
	return func() []FontFamily { return out }
}

// writeCacheFile writes data to path in dir unless path is there, through
// a temporary file of its own renamed into place, so that processes that
// write the same file at once neither break each other's rename nor leave
// a file cut short (#682). A rename that fails while another process put
// path there leaves that file, as its bytes are the same.
func writeCacheFile(dir, path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		if _, serr := os.Stat(path); serr == nil {
			return nil
		}
	}
	return err
}

// ensurePrivateConfig lazily creates an isolated FcConfig owned exclusively
// by e and attaches it to e.fontMap so registering fonts never mutates
// process-global FcConfigGetCurrent() (TXTPLAT-08 / MT-16).
func (e *pangoEngine) ensurePrivateConfig() (uintptr, error) {
	if e.fcConfig != 0 {
		return e.fcConfig, nil
	}
	l := &pangoLib
	if l.fcInitLoadConfigAndFonts == nil || l.fcConfigDestroy == nil || l.fontMapSetConfig == nil {
		return 0, errors.New("etch: adding fonts needs fontconfig and PangoFT2")
	}
	cfg := l.fcInitLoadConfigAndFonts()
	if cfg == 0 {
		return 0, errors.New("etch: FcInitLoadConfigAndFonts failed")
	}
	// Preserve #1025 LCD filter rule on cairo < 1.17 for the private FcConfig.
	if l.cairoVersion() < 11700 && l.fcConfigParseFromMemory != nil {
		l.fcConfigParseFromMemory(cfg, lcdFilterRule, int32(gTrue))
	}
	l.fontMapSetConfig(e.fontMap, cfg)
	e.fcConfig = cfg
	return cfg, nil
}

// register adds a font file to e's private fontconfig configuration, from the
// user's cache directory, and its faces again under family.
func (e *pangoEngine) register(data []byte, family string) error {
	e.long = nil
	l := &pangoLib
	if l.fcConfigAppFontAddFile == nil || l.fcFontSetAdd == nil || l.fontMapConfigChanged == nil {
		return errors.New("etch: adding fonts needs fontconfig and PangoFT2")
	}
	sum := sha256.Sum256(data)
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "etch", "fonts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("etch: cannot add font: %w", err)
	}
	path := filepath.Join(dir, hex.EncodeToString(sum[:16])+".font")
	if err := writeCacheFile(dir, path, data); err != nil {
		return fmt.Errorf("etch: cannot add font: %w", err)
	}
	config, err := e.ensurePrivateConfig()
	if err != nil {
		return err
	}
	names, err := e.addFontFile(config, path)
	if err != nil {
		return err
	}
	if family != "" {
		if len(names) == 0 {
			return errors.New("etch: cannot add font: no family name")
		}
		if !strings.EqualFold(names[0], family) && !addFamily(config, path, family) ||
			!e.giveFamilies(config, path, []string{family}) {
			return errors.New("etch: cannot add font under another family name")
		}
		// Listed under the name the app gave it, which is the one it uses.
		e.appFamily[strings.ToLower(family)] = names[0]
		e.names = append(e.names, family)
	} else {
		if !e.giveFamilies(config, path, names) {
			return errors.New("etch: cannot add font")
		}
		for _, name := range names {
			e.appFamily[strings.ToLower(name)] = name
			e.names = append(e.names, name)
		}
	}
	l.fontMapConfigChanged(e.fontMap)
	// Fonts and descriptions found before may resolve differently now.
	e.resetLayout()
	clear(e.inkCache[:])
	clear(e.numbers)
	clear(e.wrapFonts)
	clear(e.wholes)
	for _, d := range e.descs {
		l.descFree(d)
	}
	clear(e.descs)
	clear(e.hanFamilies)
	return nil
}

// addFontFile adds a file of the app's fonts to e's private fontconfig
// configuration, once, and returns the own families of its faces.
func (e *pangoEngine) addFontFile(config uintptr, path string) ([]string, error) {
	if names, ok := e.fcFiles[path]; ok {
		return names, nil
	}
	if pangoLib.fcConfigAppFontAddFile(config, path) == 0 {
		return nil, errors.New("etch: cannot add font: not a font fontconfig reads")
	}
	// Read before takeFamilies edits the faces' families.
	names := fontFamilies(config, path)
	if e.fcFiles == nil {
		e.fcFiles = map[string][]string{}
		e.fcGiven = map[string][]string{}
		e.fcOwnOf = map[uintptr][]string{}
	}
	e.fcFiles[path] = names
	return names, nil
}

// givenFamily marks the faces addFamily adds, with the family they are
// added under.
const givenFamily = "etchgivenfamily"

// addFamily adds the faces of a file of the app's fonts again, under a
// family the app gives them alone, rather than as an alias of their own
// family: so the family holds only the files registered under it, matched
// by weight and style among them, as on macOS (#1224). Their own family
// keeps them as before.
func addFamily(config uintptr, path, family string) bool {
	l := &pangoLib
	set := l.fcConfigGetFonts(config, fcSetApplication)
	if set == nil || set.nfont <= 0 {
		return false
	}
	var faces []uintptr
	for _, p := range unsafe.Slice(set.fonts, set.nfont) {
		var file, given *byte
		if l.fcPatternGetString(p, "file", 0, &file) != fcResultMatch || cString(file) != path {
			continue
		}
		if l.fcPatternGetString(p, givenFamily, 0, &given) != fcResultMatch {
			faces = append(faces, p)
		} else if strings.EqualFold(cString(given), family) {
			return true // added before
		}
	}
	for _, p := range faces {
		q := l.fcPatternDuplicate(p)
		if q == 0 {
			return false
		}
		l.fcPatternDel(q, "family")
		l.fcPatternDel(q, "familylang")
		if l.fcPatternAddString(q, "family", family) == 0 || l.fcPatternAddString(q, "familylang", "en") == 0 ||
			l.fcPatternAddString(q, givenFamily, family) == 0 || l.fcFontSetAdd(set, q) == 0 {
			l.fcPatternDestroy(q)
			return false
		}
	}
	return len(faces) > 0
}

// giveFamilies notes families the app gives a file of its fonts on e's private
// FcConfig, and takes them from the own families of the files it gave others.
func (e *pangoEngine) giveFamilies(config uintptr, path string, families []string) bool {
	for _, f := range families {
		if !slices.ContainsFunc(e.fcGiven[path], func(g string) bool { return strings.EqualFold(g, f) }) {
			e.fcGiven[path] = append(e.fcGiven[path], f)
		}
	}
	return e.takeFamilies(config)
}

// takeFamilies leaves a family the app gives to the files it gave it: the
// faces of other files, of their own family, are no longer found under it,
// but under the families the app gave them, so the faces of a family
// that declare the same weight, as Selawik's Light and Semilight, are
// told apart whichever the app registers first (#1224).
func (e *pangoEngine) takeFamilies(config uintptr) bool {
	l := &pangoLib
	set := l.fcConfigGetFonts(config, fcSetApplication)
	if set == nil || set.nfont <= 0 || l.fcPatternDel == nil {
		return false
	}
	taken := map[string]bool{}
	for _, families := range e.fcGiven {
		for _, f := range families {
			taken[strings.ToLower(f)] = true
		}
	}
	for _, p := range unsafe.Slice(set.fonts, set.nfont) {
		var file, given *byte
		if l.fcPatternGetString(p, "file", 0, &file) != fcResultMatch ||
			l.fcPatternGetString(p, givenFamily, 0, &given) == fcResultMatch {
			continue
		}
		gave := e.fcGiven[cString(file)]
		if len(gave) == 0 {
			continue
		}
		own, edited := e.fcOwnOf[p]
		if !edited {
			own = patternFamilies(p)
		}
		keep := slices.DeleteFunc(slices.Clone(own), func(f string) bool {
			return taken[strings.ToLower(f)] && !slices.ContainsFunc(gave, func(g string) bool { return strings.EqualFold(g, f) })
		})
		if len(keep) == len(own) && !edited {
			continue
		}
		e.fcOwnOf[p] = own
		if len(keep) == 0 {
			// Found under a family the app gave it, as its faces are.
			keep = gave[:1]
		}
		if edited && slices.Equal(patternFamilies(p), keep) {
			continue
		}
		l.fcPatternDel(p, "family")
		l.fcPatternDel(p, "familylang")
		for _, f := range keep {
			if l.fcPatternAddString(p, "family", f) == 0 || l.fcPatternAddString(p, "familylang", "en") == 0 {
				return false
			}
		}
	}
	return true
}

// patternFamilies returns the families a fontconfig pattern lists.
func patternFamilies(p uintptr) []string {
	l := &pangoLib
	var families []string
	for n := int32(0); ; n++ {
		var family *byte
		if l.fcPatternGetString(p, "family", n, &family) != fcResultMatch {
			return families
		}
		families = append(families, cString(family))
	}
}

// fontFamilies returns the own families of the app's fonts from a file.
func fontFamilies(config uintptr, path string) []string {
	l := &pangoLib
	if l.fcConfigGetFonts == nil || l.fcPatternGetString == nil {
		return nil
	}
	set := l.fcConfigGetFonts(config, fcSetApplication)
	if set == nil || set.nfont <= 0 {
		return nil
	}
	var names []string
	for _, p := range unsafe.Slice(set.fonts, set.nfont) {
		var file, family, given *byte
		if l.fcPatternGetString(p, "file", 0, &file) != fcResultMatch || cString(file) != path ||
			l.fcPatternGetString(p, givenFamily, 0, &given) == fcResultMatch {
			continue
		}
		if l.fcPatternGetString(p, "family", 0, &family) == fcResultMatch {
			names = append(names, cString(family))
		}
	}
	return names
}

func cString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

func (e *pangoEngine) fontCount() int { return len(e.fonts) }

// trimFonts evicts the oldest-used Fonts down to keep entries.
func (e *pangoEngine) trimFonts(keep int) []*Font {
	e.long = nil
	if keep < 0 {
		keep = 0
	}
	if len(e.fonts) <= keep {
		return nil
	}
	type kv struct {
		native uintptr
		f      *Font
	}
	items := make([]kv, 0, len(e.fonts))
	for nat, f := range e.fonts {
		items = append(items, kv{native: nat, f: f})
	}
	slices.SortFunc(items, func(a, b kv) int {
		return cmp.Compare(atomic.LoadUint64(&a.f.lastUsed), atomic.LoadUint64(&b.f.lastUsed))
	})
	dropN := len(items) - keep
	evicted := make([]*Font, 0, dropN)
	gone := make(map[*Font]struct{}, dropN)
	for _, item := range items[:dropN] {
		delete(e.fonts, item.native)
		evicted = append(evicted, item.f)
		gone[item.f] = struct{}{}
	}
	for sk, sf := range e.scaled {
		if _, ok := gone[sk.font]; ok {
			if sf == e.scratchSF {
				e.resetScratchCr()
			}
			pangoLib.cairoScaledFontDestroy(sf)
			delete(e.scaled, sk)
		}
	}
	clear(e.inkCache[:])
	clear(e.numbers)
	clear(e.wrapFonts)
	clear(e.wholes)
	e.dropScratch()
	return evicted
}

// forgetFonts lets go of the Fonts made so far, and of their cairo
// fonts, which a Font drawing on makes anew. Their Pango fonts go with
// them, once nothing refers to them (releaseFonts).
func (e *pangoEngine) forgetFonts() {
	e.resetLayout()
	e.resetScratchCr()
	clear(e.inkCache[:])
	clear(e.numbers)
	clear(e.wrapFonts)
	clear(e.wholes)
	for _, sf := range e.scaled {
		pangoLib.cairoScaledFontDestroy(sf)
	}
	clear(e.scaled)
	clear(e.fonts)
	e.long = nil
	e.dropScratch()
}

// releaseFonts releases the Pango fonts of the Fonts nothing refers to.
func (e *pangoEngine) releaseFonts() { e.releaseDead(gObjectUnref) }

// close releases what the engine holds of Pango and cairo once its System
// is unreachable (engineCloser): its cairo fonts, its Pango fonts, its
// font descriptions, its context and its font map, along with fontconfig's
// font-map thread. The PangoLanguages
// are Pango's, which keeps them for good, and the app's fonts are in
// fontconfig's configuration, which every engine shares.
func (e *pangoEngine) close() {
	l := &pangoLib
	e.forgetFonts()
	e.closeFonts(gObjectUnref)
	if e.scratchSurf != 0 {
		l.cairoSurfaceDestroy(e.scratchSurf)
		e.scratchSurf = 0
		e.scratchData = nil
		e.scratchStride = 0
		e.scratchW, e.scratchH = 0, 0
	}
	e.utf8Buf = nil
	e.utf8Index = nil
	for _, d := range e.descs {
		l.descFree(d)
	}
	clear(e.descs)
	gObjectUnref(e.context)
	gObjectUnref(e.fontMap)
	e.context, e.fontMap = 0, 0
	if e.fcConfig != 0 {
		if l.fcConfigDestroy != nil {
			l.fcConfigDestroy(e.fcConfig)
		}
		e.fcConfig = 0
	}
	clear(e.fcFiles)
	clear(e.fcGiven)
	clear(e.fcOwnOf)
}
