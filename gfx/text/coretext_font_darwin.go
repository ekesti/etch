//go:build darwin

package text

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// nsWeight converts a CSS weight to NSFont's (and Core Text's) scale, from
// -1 to 1.
func nsWeight(w int) float64 {
	steps := [...]float64{-0.8, -0.6, -0.4, 0, 0.23, 0.3, 0.4, 0.56, 0.62}
	f := (float64(max(100, min(w, 900))) - 100) / 100
	i := min(int(f), len(steps)-2)
	return steps[i] + (steps[i+1]-steps[i])*(f-float64(i))
}

// systemFont returns the system font, or its monospaced kind, owned.
func (e *coreText) systemFont(size float32, weight int, italic, mono bool) uintptr {
	// An autorelease pool belongs to a thread, which the goroutine must
	// not leave before popping it, or Objective-C crashes.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objcPoolPush()
	defer objcPoolPop(pool)
	sel := "systemFontOfSize:weight:"
	if mono {
		sel = "monospacedSystemFontOfSize:weight:"
	}
	var font uintptr
	if cls := objc.ID(objc.GetClass("NSFont")); cls != 0 && objc.Send[bool](cls, objc.RegisterName("respondsToSelector:"), objc.RegisterName(sel)) {
		if font = uintptr(cls.Send(objc.RegisterName(sel), float64(size), nsWeight(weight))); font != 0 {
			cfRetain(font)
		}
	}
	if font == 0 {
		if mono {
			font = e.named("Menlo", size, weight, false)
		} else {
			font = ctUIFontForLanguage(ctFontUIFontSystem, float64(size), 0)
			// iOS has no NSFont: the weight goes in the system font's
			// descriptor, as UIFont's systemFontOfSize:weight: does.
			if runtime.GOOS == "ios" && font != 0 && weight != 400 {
				if f := e.weighted(font, size, weight); f != 0 {
					cfRelease(font)
					font = f
				}
			}
		}
	}
	if font != 0 && italic {
		if f := ctFontWithTraits(font, 0, 0, ctFontItalicTrait, ctFontItalicTrait); f != 0 {
			cfRelease(font)
			font = f
		}
	}
	return font
}

// weighted returns font at a weight, owned, or 0: a copy of it with the
// weight trait in its descriptor, which picks the system font's face of
// that weight.
func (e *coreText) weighted(font uintptr, size float32, weight int) uintptr {
	w := cfFloat(nsWeight(weight))
	defer cfRelease(w)
	traits := cfDictionary([]uintptr{ct.weightTrait}, []uintptr{w})
	defer cfRelease(traits)
	attrs := cfDictionary([]uintptr{ct.traitsAttribute}, []uintptr{traits})
	defer cfRelease(attrs)
	desc := ctDescriptorWithAttrs(attrs)
	if desc == 0 {
		return 0
	}
	defer cfRelease(desc)
	return ctFontWithAttrs(font, float64(size), nil, desc)
}

// named returns a font of a family the system has, owned, or 0.
func (e *coreText) named(family string, size float32, weight int, italic bool) uintptr {
	desc := e.cachedNamedDesc(family, weight, italic)
	if desc == 0 {
		return 0
	}
	return ctFontWithDescriptor(desc, float64(size), 0)
}

func (e *coreText) cachedNamedDesc(family string, weight int, italic bool) uintptr {
	key := descKey{family: family, weight: weight, italic: italic}
	if desc, ok := e.namedDescs[key]; ok {
		return desc
	}
	if len(e.namedDescs) >= 512 {
		e.releaseNamedDescs()
	}
	desc := namedDesc(family, weight, italic)
	e.namedDescs[key] = desc
	return desc
}

func (e *coreText) releaseNamedDescs() {
	for _, desc := range e.namedDescs {
		if desc != 0 {
			cfRelease(desc)
		}
	}
	clear(e.namedDescs)
}

// namedDesc returns the descriptor of the face of a family the system has
// that best matches a weight and italics, owned, or 0.
func namedDesc(family string, weight int, italic bool) uintptr {
	name := cfString(family)
	defer cfRelease(name)
	symbolic := int32(0)
	if italic {
		symbolic |= ctFontItalicTrait
	}
	if weight >= 700 {
		symbolic |= ctFontBoldTrait
	}
	w := cfFloat(nsWeight(weight))
	defer cfRelease(w)
	s := cfNumberCreate(0, cfNumberSInt32Type, unsafe.Pointer(&symbolic))
	defer cfRelease(s)
	traits := cfDictionary([]uintptr{ct.weightTrait, ct.symbolicTrait}, []uintptr{w, s})
	defer cfRelease(traits)
	attrs := cfDictionary([]uintptr{ct.familyNameAttribute, ct.traitsAttribute}, []uintptr{name, traits})
	defer cfRelease(attrs)
	desc := ctDescriptorWithAttrs(attrs)
	if desc == 0 {
		return 0
	}
	defer cfRelease(desc)
	mandatory := []uintptr{ct.familyNameAttribute}
	set := cfSetCreate(0, &mandatory[0], 1, ct.setCallbacks)
	defer cfRelease(set)
	return ctDescriptorMatching(desc, set)
}

func hasSerifFamily(families []string) bool {
	for _, f := range families {
		if generic(f) == "serif" {
			return true
		}
	}
	return false
}

// macCJKSerifLang normalizes a BCP 47 tag to the CJK serif cascade order bucket
// so e.primary caches separate serif cascades per CJK script (TXTPLAT-12 / MT-16).
func macCJKSerifLang(lang string) string {
	low := strings.ToLower(lang)
	switch {
	case strings.HasPrefix(low, "ja"):
		return "ja"
	case strings.HasPrefix(low, "ko"):
		return "ko"
	case strings.Contains(low, "hant") || strings.Contains(low, "-tw") || strings.Contains(low, "-hk") || strings.Contains(low, "-mo"):
		return "zh-Hant"
	case strings.HasPrefix(low, "zh") || strings.HasPrefix(low, "yue") || strings.HasPrefix(low, "cmn"):
		return "zh-Hans"
	default:
		return ""
	}
}

func macCJKSerifFamilies(lang string) []string {
	switch lang {
	case "ja":
		return []string{"Hiragino Mincho ProN", "Songti SC", "Songti TC", "AppleMyungjo"}
	case "ko":
		return []string{"AppleMyungjo", "Songti SC", "Hiragino Mincho ProN", "Songti TC"}
	case "zh-Hant":
		return []string{"Songti TC", "Songti SC", "Hiragino Mincho ProN", "AppleMyungjo"}
	default:
		return []string{"Songti SC", "Songti TC", "Hiragino Mincho ProN", "AppleMyungjo"}
	}
}

func (e *coreText) appendCJKSerifCascade(descs []uintptr, key Style, added *bool) []uintptr {
	if *added {
		return descs
	}
	*added = true
	for _, name := range macCJKSerifFamilies(key.Lang) {
		if d := e.cachedNamedDesc(name, key.Weight, key.Italic); d != 0 {
			cfRetain(d)
			descs = append(descs, d)
		}
	}
	return descs
}

// ctFont returns the CTFont of a style.
func (e *coreText) ctFont(style Style) uintptr {
	families := familyList(style.Family)
	var serifLang string
	if hasSerifFamily(families) {
		serifLang = macCJKSerifLang(style.Lang)
	}
	key := Style{Family: style.Family, Size: style.FontSize(), Weight: style.weight(), Italic: style.Italic, Features: style.Features, Lang: serifLang}
	if f, ok := e.primary[key]; ok {
		return f
	}
	if len(e.primary) >= 256 {
		e.forgetPrimary()
	}
	if key.Features != "" {
		// The font without the features, with them.
		base := key
		base.Features = ""
		font := e.ctFont(base)
		if with := withFeatures(font, features(key.Features)); with != 0 {
			font = with
		} else {
			cfRetain(font)
		}
		e.primary[key] = font
		return font
	}
	var font uintptr
	chosen := -1
	chosenGeneric := ""
	for i, family := range families {
		chosen = i
		g := generic(family)
		chosenGeneric = g
		switch g {
		case "system-ui", "sans-serif":
			font = e.systemFont(key.Size, key.Weight, key.Italic, false)
		case "monospace":
			font = e.systemFont(key.Size, key.Weight, key.Italic, true)
		case "serif":
			for _, name := range []string{"Times New Roman", "Times", "Georgia"} {
				if font = e.named(name, key.Size, key.Weight, key.Italic); font != 0 {
					break
				}
			}
		default:
			if faces, ok := e.registered[strings.ToLower(family)]; ok {
				font = registeredFont(faces, key)
			} else {
				font = e.named(family, key.Size, key.Weight, key.Italic)
			}
		}
		if font != 0 {
			break
		}
	}
	if font == 0 {
		font = e.systemFont(key.Size, key.Weight, key.Italic, false)
	} else if ct.cascadeList != 0 {
		// The families after it (including generic fallbacks and CJK serif)
		// come before the system's default cascade for what it lacks.
		var descs []uintptr
		serifCJKAdded := false
		if chosenGeneric == "serif" {
			descs = e.appendCJKSerifCascade(descs, key, &serifCJKAdded)
		}
		for _, family := range families[chosen+1:] {
			switch g := generic(family); g {
			case "system-ui", "sans-serif":
				if ctFontCopyDescriptor != nil {
					if tmp := e.systemFont(key.Size, key.Weight, key.Italic, false); tmp != 0 {
						if d := ctFontCopyDescriptor(tmp); d != 0 {
							descs = append(descs, d) // already owned (+1)
						}
						cfRelease(tmp)
					}
				}
			case "monospace":
				if ctFontCopyDescriptor != nil {
					if tmp := e.systemFont(key.Size, key.Weight, key.Italic, true); tmp != 0 {
						if d := ctFontCopyDescriptor(tmp); d != 0 {
							descs = append(descs, d) // already owned (+1)
						}
						cfRelease(tmp)
					}
				}
			case "serif":
				for _, name := range []string{"Times New Roman", "Times", "Georgia"} {
					if d := e.cachedNamedDesc(name, key.Weight, key.Italic); d != 0 {
						cfRetain(d)
						descs = append(descs, d)
						break
					}
				}
				descs = e.appendCJKSerifCascade(descs, key, &serifCJKAdded)
			default:
				if faces, ok := e.registered[strings.ToLower(family)]; ok {
					if d := registeredDesc(faces, key); d != 0 {
						cfRetain(d)
						descs = append(descs, d)
					}
				} else if d := e.cachedNamedDesc(family, key.Weight, key.Italic); d != 0 {
					cfRetain(d)
					descs = append(descs, d)
				}
			}
		}
		if len(descs) > 0 {
			array := cfArrayCreate(0, &descs[0], len(descs), ct.arrayCallbacks)
			attrs := cfDictionary([]uintptr{ct.cascadeList}, []uintptr{array})
			desc := ctDescriptorWithAttrs(attrs)
			if with := ctFontWithAttrs(font, 0, nil, desc); with != 0 {
				cfRelease(font)
				font = with
			}
			for _, obj := range append(descs, array, attrs, desc) {
				cfRelease(obj)
			}
		}
	}
	e.primary[key] = font
	return font
}

// obliqueSkew slants synthetic italics by 14°, as WebKit does.
var obliqueSkew = math.Tan(14 * math.Pi / 180)

// syntheticItalic returns a slanted copy of a font without an italic face,
// owned, or 0 when it has one. Core Text's y axis points up, so a positive
// c moves the glyph's top right. A font already transformed is left as it
// is, and color glyphs stay upright, as Core Text draws their bitmaps.
func syntheticItalic(font uintptr) uintptr {
	if font == 0 || ctFontGetSymbolicTraits(font)&(ctFontItalicTrait|ctFontColorGlyphsTrait) != 0 {
		return 0
	}
	matrix := ctFontGetMatrix(font)
	if matrix.c != 0 {
		return 0
	}
	matrix.c = obliqueSkew
	return ctFontWithAttrs(font, 0, &matrix, 0)
}

// runFont returns the Font of a run's CTFont, slanted when the run is
// italic and the font has no italic face: the font of an italic style, or
// one Core Text fell back to for glyphs it lacks, as CJK fonts.
func (e *coreText) runFont(font uintptr, italic bool) *Font {
	base := e.fontOf(font)
	if !italic {
		return base
	}
	if f, ok := e.oblique[base]; ok {
		return f
	}
	f := base
	if with := syntheticItalic(font); with != 0 {
		f = e.fontOf(with)
		cfRelease(with)
	}
	e.oblique[base] = f
	return f
}

// noKerning reports whether features turn kerning off, which Core Text
// does by a kern of 0 rather than by the feature.
func noKerning(list string) bool {
	for _, f := range features(list) {
		if f.tag == [4]byte{'k', 'e', 'r', 'n'} && f.value == 0 {
			return true
		}
	}
	return false
}

// withFeatures returns a copy of font with OpenType features, owned, or 0
// when Core Text takes no features by tag.
func withFeatures(font uintptr, fs []feature) uintptr {
	if len(fs) == 0 || ct.featureSettings == 0 || ct.featureTag == 0 || ct.featureValue == 0 {
		return 0
	}
	settings := make([]uintptr, len(fs))
	for i, f := range fs {
		tag := cfString(string(f.tag[:]))
		v := int64(f.value)
		value := cfNumberCreate(0, cfNumberSInt64Type, unsafe.Pointer(&v))
		settings[i] = cfDictionary([]uintptr{ct.featureTag, ct.featureValue}, []uintptr{tag, value})
		cfRelease(tag)
		cfRelease(value)
	}
	array := cfArrayCreate(0, &settings[0], len(settings), ct.arrayCallbacks)
	for _, s := range settings {
		cfRelease(s)
	}
	attrs := cfDictionary([]uintptr{ct.featureSettings}, []uintptr{array})
	cfRelease(array)
	desc := ctDescriptorWithAttrs(attrs)
	cfRelease(attrs)
	defer cfRelease(desc)
	return ctFontWithAttrs(font, 0, nil, desc) // size 0 keeps the font's
}

// registeredFont returns the font of the face of a registered family that
// best matches a style, owned.
func registeredFont(faces []registeredFace, style Style) uintptr {
	return ctFontWithDescriptor(registeredDesc(faces, style), float64(style.FontSize()), 0)
}

// registeredDesc returns the descriptor of the face of a registered family
// that best matches a style, not owned.
func registeredDesc(faces []registeredFace, style Style) uintptr {
	want := nsWeight(style.weight())
	best := -1
	score := func(f registeredFace) float64 {
		s := math.Abs(f.weight - want)
		if f.italic != style.Italic {
			s += 4
		}
		return s
	}
	for i, f := range faces {
		if best < 0 || score(f) < score(faces[best]) {
			best = i
		}
	}
	return faces[best].desc
}

func (e *coreText) font(style Style) *Font {
	f := e.ctFont(style)
	if f == 0 {
		return nil
	}
	return e.fontOf(f)
}

// fontOf returns the Font of a CTFont.
func (e *coreText) fontOf(font uintptr) *Font {
	if f, ok := e.native[font]; ok {
		return f
	}
	h := cfHash(font)
	for _, f := range e.fonts[h] {
		if f.native == font || cfEqual(f.native, font) {
			return f
		}
	}
	cfRetain(font)
	color := ctFontGetSymbolicTraits(font)&ctFontColorGlyphsTrait != 0
	var psName string
	if ctFontCopyPostScript != nil {
		if ps := ctFontCopyPostScript(font); ps != 0 {
			psName = goString(ps)
			cfRelease(ps)
		}
	}
	if psName != "" {
		if m := ctFontGetMatrix(font); m.c != 0 {
			psName = fmt.Sprintf("%s|m%g", psName, m.c)
		}
	}
	size := float32(ctFontGetSize(font))
	f := &Font{
		Size:      size,
		Ascent:    float32(ctFontGetAscent(font)),
		Descent:   float32(ctFontGetDescent(font)),
		LineGap:   float32(ctFontGetLeading(font)),
		CapHeight: float32(ctFontGetCapHeight(font)),
		native:    font,
		shaded:    e.smooth && !color,
		// Smoothing thickens glyphs, whatever the user's setting.
		thickens:   !color,
		colorState: fontColorState(color),
		face: glyphFaceKey{
			faceName: psName,
			sizeBits: math.Float32bits(size),
			color:    color,
			valid:    psName != "",
		},
	}
	e.own(f)
	e.fonts[h] = append(e.fonts[h], f)
	e.native[font] = f
	return f
}

// appFamilies lists the families of the app's fonts, monospaced when
// a registered face's symbolic traits say so.
func (e *coreText) appFamilies() []FontFamily {
	var out []FontFamily
	for _, name := range e.names {
		mono := slices.ContainsFunc(e.registered[strings.ToLower(name)], func(f registeredFace) bool { return f.mono })
		out = append(out, FontFamily{Name: name, Monospaced: mono})
	}
	return out
}

// systemFamilies lists the font manager's families, which hold none of the
// app's, monospaced when their regular font's symbolic traits say so: Core
// Text alone, which is thread-safe, without the engine's state.
func (e *coreText) systemFamilies() func() []FontFamily {
	return func() []FontFamily {
		arr := ctAvailableFamilyNames()
		if arr == 0 {
			return nil
		}
		defer cfRelease(arr)
		var out []FontFamily
		for i := range cfArrayGetCount(arr) {
			name := goString(cfArrayGetValueAtIndex(arr, i))
			if name == "" || strings.HasPrefix(name, ".") {
				continue // the system's hidden families
			}
			out = append(out, FontFamily{Name: name, Monospaced: monospacedFamily(name)})
		}
		return out
	}
}

// monospacedFamily reports whether a family's regular font is monospaced.
func monospacedFamily(family string) bool {
	desc := namedDesc(family, 400, false)
	if desc == 0 {
		return false
	}
	defer cfRelease(desc)
	traits := ctDescriptorAttribute(desc, ct.traitsAttribute)
	if traits == 0 {
		return false
	}
	defer cfRelease(traits)
	s := cfDictionaryGetValue(traits, ct.symbolicTrait)
	if s == 0 {
		return false
	}
	var v int64
	cfNumberGetValue(s, cfNumberSInt64Type, unsafe.Pointer(&v))
	return v&ctFontMonoSpaceTrait != 0
}

func (e *coreText) register(data []byte, family string) error {
	if ctSym.descriptorsFromData == 0 {
		return errors.New("etch: adding fonts needs macOS 10.13 or later")
	}
	if len(data) == 0 {
		return errors.New("etch: no font data")
	}
	d := cfDataCreate(0, &data[0], len(data))
	defer cfRelease(d)
	descs := ctDescriptorsFromData(d)
	if descs == 0 {
		return errors.New("etch: cannot add font: not a font Core Text reads")
	}
	defer cfRelease(descs)
	n := cfArrayGetCount(descs)
	if n == 0 {
		return errors.New("etch: cannot add font: not a font Core Text reads")
	}
	for i := range n {
		desc := cfArrayGetValueAtIndex(descs, i)
		face := registeredFace{desc: cfRetain(desc)}
		var name string
		if s := ctDescriptorAttribute(desc, ct.familyNameAttribute); s != 0 {
			name = goString(s)
			cfRelease(s)
		}
		if traits := ctDescriptorAttribute(desc, ct.traitsAttribute); traits != 0 {
			if w := cfDictionaryGetValue(traits, ct.weightTrait); w != 0 {
				cfNumberGetValue(w, cfNumberFloat64Type, unsafe.Pointer(&face.weight))
			}
			if s := cfDictionaryGetValue(traits, ct.symbolicTrait); s != 0 {
				var v int64
				cfNumberGetValue(s, cfNumberSInt64Type, unsafe.Pointer(&v))
				face.italic = v&ctFontItalicTrait != 0
			}
			cfRelease(traits)
		}
		if font := ctFontWithDescriptor(desc, 12, 0); font != 0 {
			face.mono = ctFontGetSymbolicTraits(font)&ctFontMonoSpaceTrait != 0
			cfRelease(font)
		}
		// A family the app gives holds only the faces it gave it, apart
		// from their own family's, so the faces of a family that declare
		// the same weight, as Selawik's Light and Semilight, are told
		// apart whichever the app registers first (#1224).
		if gave := strings.ToLower(cmp.Or(family, name)); gave != "" {
			e.gaveFaces[gave] = append(e.gaveFaces[gave], face)
			if own := strings.ToLower(name); own != "" && own != gave {
				e.ownFaces[own] = append(e.ownFaces[own], face)
			}
		} else {
			cfRelease(face.desc)
			continue
		}
		// Listed under the name the app gave it, which is the one it
		// uses, or its own.
		e.names = append(e.names, cmp.Or(family, name))
	}
	clear(e.registered)
	maps.Copy(e.registered, e.ownFaces)
	maps.Copy(e.registered, e.gaveFaces)
	e.forgetPrimary()
	return nil
}

// forgetPrimary lets go of the fonts of styles, and of their attributes.
func (e *coreText) forgetPrimary() {
	for _, f := range e.primary {
		cfRelease(f)
	}
	clear(e.primary)
	for _, a := range e.attrs {
		cfRelease(a)
	}
	clear(e.attrs)
	e.releaseShaping()
	clear(e.numbers)
	clear(e.simpleRuns)
	clear(e.wrapFonts)
}

func (e *coreText) fontCount() int {
	n := 0
	for _, fs := range e.fonts {
		n += len(fs)
	}
	return n
}

// trimFonts evicts the least-recently-used Fonts down to keep entries without
// clearing warm active fonts or cached layouts.
func (e *coreText) trimFonts(keep int) []*Font {
	if keep < 0 {
		keep = 0
	}
	total := e.fontCount()
	if total <= keep {
		return nil
	}
	all := make([]*Font, 0, total)
	for _, fs := range e.fonts {
		all = append(all, fs...)
	}
	slices.SortFunc(all, func(a, b *Font) int {
		return cmp.Compare(atomic.LoadUint64(&a.lastUsed), atomic.LoadUint64(&b.lastUsed))
	})
	dropN := len(all) - keep
	evicted := all[:dropN]
	gone := make(map[*Font]struct{}, len(evicted))
	for _, f := range evicted {
		gone[f] = struct{}{}
		delete(e.native, f.native)
		delete(e.oblique, f)
		delete(e.wrapFonts, f.native)
	}
	clear(e.numbers)
	clear(e.simpleRuns)
	e.segCache.release()
	for k, t := range e.typesetters {
		if t.whole != nil && t.whole.font != nil {
			if _, ok := gone[t.whole.font]; ok {
				e.dropTypesetter(k, t)
			}
		}
	}
	e.long = slices.DeleteFunc(e.long, func(lt *longText) bool {
		return longLinesHaveFont(lt.lines, gone)
	})
	for f, ob := range e.oblique {
		if _, ok := gone[ob]; ok {
			delete(e.oblique, f)
		}
	}
	for k := range e.bands {
		if _, ok := gone[k.font]; ok {
			delete(e.bands, k)
		}
	}
	for h, fs := range e.fonts {
		kept := fs[:0]
		for _, f := range fs {
			if _, ok := gone[f]; !ok {
				kept = append(kept, f)
			}
		}
		if len(kept) == 0 {
			delete(e.fonts, h)
		} else {
			e.fonts[h] = kept
		}
	}
	e.dropScratch()
	return evicted
}

// forgetFonts lets go of the Fonts made so far, and of what is known of
// them; the fonts of styles stay. Their CTFonts go with them, once
// nothing refers to them (releaseFonts).
func (e *coreText) forgetFonts() {
	clear(e.fonts)
	clear(e.native)
	clear(e.oblique)
	clear(e.bands)
	clear(e.numbers)
	clear(e.simpleRuns)
	clear(e.wrapFonts)
	e.releaseShaping()
	e.dropScratch()
}

func longLinesHaveFont(lines []shapedLine, gone map[*Font]struct{}) bool {
	for _, sl := range lines {
		for _, r := range sl.runs {
			if r.font != nil {
				if _, ok := gone[r.font]; ok {
					return true
				}
			}
			for _, g := range r.glyphs {
				if g.Font != nil {
					if _, ok := gone[g.Font]; ok {
						return true
					}
				}
			}
		}
	}
	return false
}

// releaseFonts releases the CTFonts of the Fonts nothing refers to.
func (e *coreText) releaseFonts() { e.releaseDead(cfRelease) }

// close releases what the engine holds of Core Text and Core Graphics
// once its System is unreachable (engineCloser): the fonts of its styles,
// with their attributes and typesetters, its CTFonts, its paragraph
// styles, its color space, its italic attribute's name and the
// descriptors of the app's fonts it registered.
func (e *coreText) close() {
	e.forgetPrimary()
	e.releaseNamedDescs()
	e.forgetFonts()
	e.closeFonts(cfRelease)
	release := func(obj uintptr) {
		if obj != 0 {
			cfRelease(obj)
		}
	}
	for _, p := range e.tabStyles {
		release(p)
	}
	clear(e.tabStyles)
	for i, p := range e.styles {
		release(p)
		e.styles[i] = 0
	}
	if e.maskCtx != 0 {
		cgContextRelease(e.maskCtx)
		e.maskCtx = 0
	}
	if e.colorCtx != 0 {
		cgContextRelease(e.colorCtx)
		e.colorCtx = 0
	}
	e.maskBuf, e.colorBuf, e.glyphOut = nil, nil, nil
	release(e.srgb)
	release(e.italic)
	release(e.upright)
	e.srgb, e.italic, e.upright = 0, 0, 0
	// Each face is in gaveFaces once, retained once; ownFaces and
	// registered hold the same faces.
	for _, faces := range e.gaveFaces {
		for _, f := range faces {
			release(f.desc)
		}
	}
	clear(e.gaveFaces)
	clear(e.ownFaces)
	clear(e.registered)
}
