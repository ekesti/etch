//go:build windows && (amd64 || arm64)

package text

import (
	"cmp"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

// has reports whether a collection has a family.
func has(coll uintptr, family string) bool {
	name := utf16z(family)
	var index uint32
	var exists int32
	hr := call(coll, collectionFindFamilyName, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&index)), uintptr(unsafe.Pointer(&exists)))
	return !failed(hr) && exists != 0
}

func (e *dwrite) hasSystem(family string) bool {
	key := strings.ToLower(family)
	ok, seen := e.exists[key]
	if !seen {
		ok = has(e.system, family)
		e.exists[key] = ok
	}
	return ok
}

// setUIFamily overrides the family "system-ui" resolves to when set via
// System.SetUIFamily, clearing cached formats and fallbacks while keeping
// existing Font instances intact.
func (e *dwrite) setUIFamily(family string) {
	if family == e.uiFamily {
		return
	}
	e.uiFamily = family
	for _, f := range e.formats {
		release(f)
	}
	clear(e.formats)
	for _, fb := range e.fallbacks {
		if fb != 0 {
			release(fb)
		}
	}
	clear(e.fallbacks)
	clear(e.numbers)
	clear(e.wholes)
	clear(e.wrapFonts)
	e.long = nil
}

// resolveNamed resolves a single non-generic family name against app and system collections.
func (e *dwrite) resolveNamed(f string) (name string, custom, ok bool) {
	if n, found := e.aliases[strings.ToLower(f)]; found {
		return n, true, true
	}
	if e.hasSystem(f) {
		return f, false, true
	}
	return "", false, false
}

// family returns the first family of a list the app or the system has,
// and whether it is the app's.
func (e *dwrite) family(list string) (string, bool) {
	for _, f := range familyList(list) {
		if g := generic(f); g != "" {
			if g == "system-ui" && e.uiFamily != "" {
				if name, custom, ok := e.resolveNamed(e.uiFamily); ok {
					return name, custom
				}
			}
			for _, name := range dwGeneric[g] {
				if e.hasSystem(name) {
					return name, false
				}
			}
			continue
		}
		if name, custom, ok := e.resolveNamed(f); ok {
			return name, custom
		}
	}
	if e.uiFamily != "" {
		if name, custom, ok := e.resolveNamed(e.uiFamily); ok {
			return name, custom
		}
	}
	for _, name := range dwGeneric["system-ui"] {
		if e.hasSystem(name) {
			return name, false
		}
	}
	return "Segoe UI", false
}

func (e *dwrite) collection(custom bool) uintptr {
	if custom {
		return e.custom
	}
	return e.system
}

func dwStyle(italic bool) uintptr {
	if italic {
		return fontStyleItalic
	}
	return fontStyleNormal
}

// localeName returns the locale name DirectWrite takes for a language, which
// text formats shape with and the font fallback picks fonts by: the
// language's tag, or for "" the user's locale of regional formats
// (GetUserDefaultLocaleName), as text without a language had.
func (e *dwrite) localeName(lang string) []uint16 {
	if lang == "" {
		return e.locale
	}
	return utf16z(lang)
}

func (e *dwrite) format(style Style) uintptr {
	family, custom := e.family(style.Family)
	key := formatKey{style.Family, family, custom, style.weight(), style.Italic, style.FontSize(), style.Lang}
	if f, ok := e.formats[key]; ok {
		return f
	}
	if len(e.formats) >= 256 {
		for _, f := range e.formats {
			release(f)
		}
		clear(e.formats)
	}
	name := utf16z(family)
	var format uintptr
	hr := dwCreateTextFormat(e.factory, &name[0], e.collection(custom), uintptr(key.weight), dwStyle(key.italic), fontStretchNormal, key.size, &e.localeName(key.lang)[0], &format)
	if failed(hr) {
		return 0
	}
	// The families of the list after the one it draws with come before the
	// system's for what that one lacks; IDWriteTextFormat1 came with
	// Windows 8.1.
	if fb := e.fallback(style.Family); fb != 0 {
		if f1 := queryInterface(format, &iidIDWriteTextFormat1); f1 != 0 {
			call(f1, format1SetFontFallback, fb)
			release(f1)
		}
	}
	e.formats[key] = format
	return format
}

// dwCJKRanges covers CJK ideographs, kana, hangul, and CJK punctuation so
// generic "serif" fallback selects real Windows CJK serif fonts without
// intercepting Latin, Greek, symbol, or emoji glyphs.
var dwCJKRanges = [][2]uint32{
	{0x2E80, 0x2FDF},   // CJK Radicals Supplement, Kangxi Radicals
	{0x3000, 0x30FF},   // CJK Symbols & Punctuation, Hiragana, Katakana
	{0x3100, 0x319F},   // Bopomofo, Hangul Compatibility Jamo, Kanbun
	{0x31C0, 0x31FF},   // CJK Strokes, Katakana Phonetic Extensions
	{0x3200, 0x9FFF},   // Enclosed CJK, CJK Unified Ideographs + Ext A
	{0xAC00, 0xD7AF},   // Hangul Syllables
	{0xF900, 0xFAFF},   // CJK Compatibility Ideographs
	{0xFE30, 0xFE4F},   // CJK Compatibility Forms
	{0xFF00, 0xFFEF},   // Halfwidth and Fullwidth Forms
	{0x20000, 0x2FA1F}, // CJK Unified Ideographs Extensions B-F & Supplement
}

type dwLocaleFallback struct {
	locale   string
	families []string
}

var dwSerifCJKFallbacks = []dwLocaleFallback{
	{locale: "ja", families: []string{"Yu Mincho", "MS PMincho", "MS Mincho"}},
	{locale: "ko", families: []string{"Batang", "Gungsuh"}},
	{locale: "zh-Hant", families: []string{"PMingLiU", "MingLiU"}},
	{locale: "zh-Hans", families: []string{"SimSun", "NSimSun"}},
	{locale: "", families: []string{"SimSun", "NSimSun", "PMingLiU", "Yu Mincho", "Batang"}},
}

type dwFamilyRef struct {
	name   string
	custom bool
}

// resolveFamilyChain returns the ordered deduplicated list of installed
// families for a CSS-style family list, plus whether the list includes the
// generic "serif" family (which adds CJK serif fallbacks).
func (e *dwrite) resolveFamilyChain(list string) (chain []dwFamilyRef, hasSerif bool) {
	seen := map[string]bool{}
	add := func(name string, custom bool) {
		key := strings.ToLower(name)
		if custom {
			key = "c:" + key
		}
		if !seen[key] {
			seen[key] = true
			chain = append(chain, dwFamilyRef{name: name, custom: custom})
		}
	}
	for _, f := range familyList(list) {
		if g := generic(f); g != "" {
			if g == "serif" {
				hasSerif = true
				for _, name := range []string{"Times New Roman", "Cambria", "Georgia"} {
					if e.hasSystem(name) {
						add(name, false)
						break
					}
				}
				continue
			}
			if g == "system-ui" && e.uiFamily != "" {
				if name, custom, ok := e.resolveNamed(e.uiFamily); ok {
					add(name, custom)
					continue
				}
			}
			for _, name := range dwGeneric[g] {
				if e.hasSystem(name) {
					add(name, false)
					break
				}
			}
			continue
		}
		if name, custom, ok := e.resolveNamed(f); ok {
			add(name, custom)
		}
	}
	return chain, hasSerif
}

// cjkSerifForLang returns the ordered installed Windows CJK serif families
// best matching lang (BCP 47 tag).
func (e *dwrite) cjkSerifForLang(lang string) []string {
	low := strings.ToLower(lang)
	var preferred []string
	switch {
	case strings.HasPrefix(low, "ja"):
		preferred = []string{"Yu Mincho", "MS PMincho", "MS Mincho", "SimSun", "NSimSun"}
	case strings.HasPrefix(low, "ko"):
		preferred = []string{"Batang", "Gungsuh", "SimSun", "NSimSun"}
	case strings.Contains(low, "hant") || strings.Contains(low, "-tw") || strings.Contains(low, "-hk") || strings.Contains(low, "-mo"):
		preferred = []string{"PMingLiU", "MingLiU", "SimSun", "NSimSun"}
	default:
		preferred = []string{"SimSun", "NSimSun", "PMingLiU", "Yu Mincho", "Batang"}
	}
	var out []string
	for _, name := range preferred {
		if e.hasSystem(name) {
			out = append(out, name)
		}
	}
	return out
}

// fallback returns a font fallback trying the families of a list after the
// first the app or the system has, plus CJK serif fonts when the list names
// "serif", before the system's own fallback; 0 when there are none.
func (e *dwrite) fallback(list string) uintptr {
	if fb, ok := e.fallbacks[list]; ok {
		return fb
	}
	chain, hasSerif := e.resolveFamilyChain(list)
	var families []dwFamilyRef
	if len(chain) > 1 {
		families = chain[1:]
	}
	var fb uintptr
	defer func() {
		if len(e.fallbacks) >= 256 {
			for _, old := range e.fallbacks {
				if old != 0 {
					release(old)
				}
			}
			clear(e.fallbacks)
		}
		e.fallbacks[list] = fb
	}()
	if (len(families) == 0 && !hasSerif) || e.factory2 == 0 {
		return 0
	}
	var builder uintptr
	if failed(call(e.factory2, factory2CreateFallbackBuilder, uintptr(unsafe.Pointer(&builder)))) {
		return 0
	}
	defer release(builder)
	// DWRITE_UNICODE_RANGE: all of Unicode.
	all := [2]uint32{0, 0x10FFFF}
	for _, f := range families {
		name := utf16z(f.name)
		names := []*uint16{&name[0]}
		dwFallbackAddMapping(builder, &all, 1, &names[0], 1, e.collection(f.custom), nil, nil, 1)
		runtime.KeepAlive(name)
		runtime.KeepAlive(names)
	}
	if hasSerif {
		for _, lf := range dwSerifCJKFallbacks {
			var u16s [][]uint16
			var ptrs []*uint16
			for _, fam := range lf.families {
				if e.hasSystem(fam) {
					u := utf16z(fam)
					u16s = append(u16s, u)
					ptrs = append(ptrs, &u[0])
				}
			}
			if len(ptrs) == 0 {
				continue
			}
			var loc []uint16
			var locPtr *uint16
			if lf.locale != "" {
				loc = utf16z(lf.locale)
				locPtr = &loc[0]
			}
			dwFallbackAddMapping(builder, &dwCJKRanges[0], uint32(len(dwCJKRanges)), &ptrs[0], uint32(len(ptrs)), e.system, locPtr, nil, 1)
			runtime.KeepAlive(u16s)
			runtime.KeepAlive(ptrs)
			runtime.KeepAlive(loc)
		}
	}
	var system uintptr
	if !failed(call(e.factory2, factory2GetSystemFontFallback, uintptr(unsafe.Pointer(&system)))) {
		call(builder, fallbackAddMappings, system)
		release(system)
	}
	call(builder, fallbackCreate, uintptr(unsafe.Pointer(&fb)))
	return fb
}

func (e *dwrite) font(style Style) *Font {
	family, custom := e.family(style.Family)
	face := e.face(family, custom, style.weight(), style.Italic).face
	if face == 0 {
		return nil
	}
	return e.fontOf(face, style.FontSize(), false, false)
}

// face returns the face of a family that a weight and style match: the
// face DirectWrite matches, or the instance of its variable font at the
// weight, when its named instances lack the weight and its weight axis
// has it.
func (e *dwrite) face(family string, custom bool, weight int, italic bool) dwFace {
	key := faceKey{family, custom, weight, italic}
	f, ok := e.faces[key]
	if !ok {
		if len(e.faces) >= 512 {
			for k, old := range e.faces {
				delete(e.thin, old.face)
				delete(e.faceNames, old.face)
				release(old.face)
				delete(e.faces, k)
				if len(e.faces) < 512 {
					break
				}
			}
		}
		f.face = e.matchFace(e.collection(custom), family, weight, italic)
		if inst := weightInstance(f.face, weight); inst != 0 {
			release(f.face)
			f = dwFace{inst, true}
		}
		e.faces[key] = f
		if f.face != 0 {
			e.faceNames[f.face] = fmt.Sprintf("%s:%d:%t", family, weight, italic)
		}
	}
	return f
}

// axisValue is a DWRITE_FONT_AXIS_VALUE, and axisRange a
// DWRITE_FONT_AXIS_RANGE.
type axisValue struct {
	tag   uint32
	value float32
}

type axisRange struct {
	tag      uint32
	min, max float32
}

const tagWght = 'w' | 'g'<<8 | 'h'<<16 | 't'<<24

func weightAxis(weight int) axisValue {
	return axisValue{tagWght, float32(weight)}
}

// weightInstance returns the instance of a variable font face at a value
// of its weight axis other than its own, with the face's values of the
// other axes (Segoe UI Variable Display's optical size among them); 0
// when the face is not variable (or Windows older than 10 1803), its
// weight axis lacks the weight, or the face is of the weight.
func weightInstance(face uintptr, weight int) uintptr {
	if face == 0 {
		return 0
	}
	f5 := queryInterface(face, &iidIDWriteFontFace5)
	if f5 == 0 {
		return 0
	}
	defer release(f5)
	n := uint32(call(f5, face5GetFontAxisValueCount))
	if n == 0 {
		return 0
	}
	values := make([]axisValue, n)
	if failed(call(f5, face5GetFontAxisValues, uintptr(unsafe.Pointer(&values[0])), uintptr(n))) {
		return 0
	}
	var res uintptr
	if failed(call(f5, face5GetFontResource, uintptr(unsafe.Pointer(&res)))) {
		return 0
	}
	defer release(res)
	ranges := make([]axisRange, call(res, resourceGetFontAxisCount))
	if len(ranges) == 0 || failed(call(res, resourceGetFontAxisRanges, uintptr(unsafe.Pointer(&ranges[0])), uintptr(len(ranges)))) {
		return 0
	}
	w := float32(weight)
	r := slices.IndexFunc(ranges, func(r axisRange) bool { return r.tag == tagWght })
	v := slices.IndexFunc(values, func(v axisValue) bool { return v.tag == tagWght })
	if r < 0 || v < 0 || w < ranges[r].min || w > ranges[r].max || values[v].value == w {
		return 0
	}
	values[v].value = w
	var inst uintptr
	if failed(call(res, resourceCreateFontFace, call(face, faceGetSimulations), uintptr(unsafe.Pointer(&values[0])), uintptr(n), uintptr(unsafe.Pointer(&inst)))) {
		return 0
	}
	return inst
}

// matchFace returns the face of a family that best matches a weight and
// style.
func (e *dwrite) matchFace(coll uintptr, family string, weight int, italic bool) uintptr {
	name := utf16z(family)
	var index uint32
	var exists int32
	if failed(call(coll, collectionFindFamilyName, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&index)), uintptr(unsafe.Pointer(&exists)))) || exists == 0 {
		return 0
	}
	var fam, font, face uintptr
	if failed(call(coll, collectionGetFontFamily, uintptr(index), uintptr(unsafe.Pointer(&fam)))) {
		return 0
	}
	defer release(fam)
	if failed(call(fam, familyGetFirstMatchingFont, uintptr(weight), fontStretchNormal, dwStyle(italic), uintptr(unsafe.Pointer(&font)))) {
		return 0
	}
	defer release(font)
	if failed(call(font, fontCreateFontFace, uintptr(unsafe.Pointer(&face)))) {
		return 0
	}
	return face
}

// fontOf returns the Font of a face at a size, for text a Font of a color
// face that draws its glyphs' outlines in monochrome, for cell one that
// draws its glyphs in the middle of a color face's cells (textGlyph).
func (e *dwrite) fontOf(face uintptr, size float32, text, cell bool) *Font {
	key := fontKey{face, size, text, cell}
	if f, ok := e.fonts[key]; ok {
		return f
	}
	e.settings()
	call(face, comAddRef)
	var m dwFontMetrics
	call(face, faceGetMetrics, uintptr(unsafe.Pointer(&m)))
	em := size / float32(max(m.designUnitsPerEm, 1))
	color := !text && isColor(face)
	shaded := !color && !e.aliased && e.text.Contrast > 0
	thickens := !color && !e.aliased
	var faceKeyName string
	if name := e.faceNames[face]; name != "" {
		faceKeyName = name
		if text {
			faceKeyName += "|t"
		} else if cell {
			faceKeyName += "|c"
		}
	}
	f := &Font{Size: size, Ascent: float32(m.ascent) * em, Descent: float32(m.descent) * em, LineGap: float32(m.lineGap) * em, CapHeight: float32(m.capHeight) * em, native: face, shaded: shaded, thickens: thickens, thin: e.isThin(face), colorState: fontColorState(color),
		underlineTop: float32(m.underlinePosition) * em, underlineThick: float32(m.underlineThickness) * em,
		strikeTop: float32(m.strikethroughPosition) * em, strikeThick: float32(m.strikethroughThickness) * em,
		face: glyphFaceKey{
			faceName: faceKeyName,
			sizeBits: math.Float32bits(size),
			color:    color,
			shaded:   shaded,
			thickens: thickens,
			valid:    faceKeyName != "",
		}}
	if cell {
		f.data = &cellShifts{m: map[uint32]float32{}}
	}
	e.own(f)
	e.fonts[key] = f
	return f
}

// cellShifts are how far right, in DIPs, the glyphs of a cell Font draw
// from their origin (fontOf), by glyph: the middle of the cell, wider than
// the glyph, a color face laid them out in. The layout keeps the origin
// and the cell's advance, which carets and hit testing go by.
type cellShifts struct {
	mu sync.RWMutex
	m  map[uint32]float32
}

func (e *dwrite) fontCount() int { return len(e.fonts) }

// trimFonts evicts the oldest-used Fonts down to keep entries.
func (e *dwrite) trimFonts(keep int) []*Font {
	e.long = nil
	if keep < 0 {
		keep = 0
	}
	if len(e.fonts) <= keep {
		return nil
	}
	type kv struct {
		k fontKey
		f *Font
	}
	items := make([]kv, 0, len(e.fonts))
	for k, f := range e.fonts {
		items = append(items, kv{k: k, f: f})
	}
	slices.SortFunc(items, func(a, b kv) int {
		return cmp.Compare(atomic.LoadUint64(&a.f.lastUsed), atomic.LoadUint64(&b.f.lastUsed))
	})
	dropN := len(items) - keep
	evicted := make([]*Font, 0, dropN)
	for _, item := range items[:dropN] {
		delete(e.fonts, item.k)
		evicted = append(evicted, item.f)
	}
	clear(e.numbers)
	clear(e.wholes)
	clear(e.wrapFonts)
	e.dropScratch()
	return evicted
}

// forgetFonts lets go of the Fonts made so far; the faces of the families
// stay. The Fonts' references to their faces go with them, once nothing
// refers to them (releaseFonts).
func (e *dwrite) forgetFonts() {
	clear(e.fonts)
	clear(e.thin)
	clear(e.numbers)
	clear(e.wholes)
	clear(e.wrapFonts)
	e.long = nil
	e.dropScratch()
}

// releaseFonts releases the faces of the Fonts nothing refers to.
func (e *dwrite) releaseFonts() { e.releaseDead(release) }

// close releases what the engine holds of DirectWrite once its System is
// unreachable (engineCloser): its text formats, font fallbacks, faces and
// rendering parameters, the app's fonts it registered with their
// collection and loader, which it unregisters, the system's collection
// and its references to the factory, which DirectWrite shares.
func (e *dwrite) close() {
	e.forgetFonts()
	e.closeFonts(release)
	for _, f := range e.formats {
		release(f)
	}
	clear(e.formats)
	for _, fb := range e.fallbacks {
		release(fb)
	}
	clear(e.fallbacks)
	for _, face := range e.faces {
		release(face.face)
	}
	clear(e.faces)
	clear(e.thin)
	release(e.params)
	release(e.custom)
	for _, f := range e.app {
		release(f.file)
		for _, g := range f.given {
			release(g.ref)
		}
	}
	e.app = nil
	if e.loader != 0 {
		call(e.factory, factoryUnregisterFontFileLoader, e.loader)
		release(e.loader)
	}
	release(e.system)
	for _, f := range []uintptr{e.factory5, e.factory4, e.factory3, e.factory2, e.factory} {
		release(f)
	}
	e.params, e.custom, e.loader, e.system = 0, 0, 0, 0
	e.factory, e.factory2, e.factory3, e.factory4, e.factory5 = 0, 0, 0, 0, 0
}
