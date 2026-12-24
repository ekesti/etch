//go:build darwin

package text

import (
	"fmt"
	"hash/maphash"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/go-text/typesetting/segmenter"

	"ekesti.dev/etch/internal/gfx/textbridge"
)

var log = textbridge.NewLogger("Core Text")

// Core Text lays out paragraphs: a typesetter finds the fonts, falls back
// to others for what a font lacks, shapes, and suggests line breaks, and
// Core Graphics rasterizes glyphs, in color for color fonts such as Apple
// Color Emoji, and the others with font smoothing, as AppKit draws text.
// The system font comes from NSFont, which knows its weights.

func newEngine() engine {
	e, err := newCoreText()
	if err != nil {
		log.Error("text will not be displayed", "error", err)
		return &stubEngine{}
	}
	return e
}

func (e *coreText) concurrentRaster() bool { return true }

// Core Foundation, Core Text and Core Graphics structs passed by value.
type cfRange struct{ location, length int }

type cgPoint struct{ x, y float64 }

type cgSize struct{ w, h float64 }

type cgRect struct{ x, y, w, h float64 }

type cgAffineTransform struct{ a, b, c, d, tx, ty float64 }

type ctParagraphStyleSetting struct {
	spec  uint32
	size  uintptr
	value unsafe.Pointer
}

const (
	cfStringEncodingUTF8 = 0x08000100
	cfNumberSInt32Type   = 3
	cfNumberSInt64Type   = 4
	cfNumberFloat64Type  = 6

	ctFontUIFontSystem         = 2
	ctFontItalicTrait          = 1 << 0
	ctFontBoldTrait            = 1 << 1
	ctFontMonoSpaceTrait       = 1 << 10
	ctFontColorGlyphsTrait     = 1 << 13
	ctFontOrientationDefault   = 0
	ctRunStatusRightToLeft     = 1 << 0
	ctTabStopsSpec             = 4
	ctDefaultTabIntervalSpec   = 5
	ctBaseWritingDirectionSpec = 13

	cgImageAlphaOnly             = 7
	cgImageAlphaPremultipliedLst = 1
	cgBitmapByteOrder32Big       = 4 << 12
)

var ct struct {
	keyCallbacks        uintptr
	valueCallbacks      uintptr
	setCallbacks        uintptr
	arrayCallbacks      uintptr
	fontAttributeName   uintptr
	paragraphStyleName  uintptr
	familyNameAttribute uintptr
	traitsAttribute     uintptr
	weightTrait         uintptr
	symbolicTrait       uintptr
	srgbName            uintptr

	// Optional: tracking (macOS 10.12) and OpenType features by tag
	// (macOS 10.13).
	trackingName    uintptr
	kernName        uintptr
	cascadeList     uintptr
	languageName    uintptr // kCTLanguageAttributeName, macOS 10.8
	featureSettings uintptr
	featureTag      uintptr
	featureValue    uintptr
}

var ctSym struct {
	release, retain, hash, equal                                                            uintptr
	stringWithCharacters, stringWithBytes, stringGetLength, stringGetCharacters             uintptr
	dictionaryCreate, dictionaryGetValue, arrayGetCount, arrayGetValueAtIndex               uintptr
	setCreate, arrayCreate, numberCreate, numberGetValue                                    uintptr
	attributedString, attributedMutable, attributedSubstring, attributedSet, attributedRemove uintptr
	dataCreate, dataGetLength, dataGetBytePtr                                                 uintptr
	fontWithDescriptor, uiFontForLanguage, fontWithTraits, fontWithAttrs, fontCopyDescriptor  uintptr
	descriptorWithAttrs, descriptorMatching, descriptorAttribute, descriptorsFromData       uintptr
	availableFamilyNames                                                                    uintptr
	fontGetAscent, fontGetDescent, fontGetLeading, fontGetSize, fontGetMatrix               uintptr
	fontGetSymbolicTraits, fontGetUnderlinePos, fontGetUnderlineThick                       uintptr
	fontGetXHeight, fontGetCapHeight, fontGetUnitsPerEm                                     uintptr
	fontCopyPostScript, fontCopyTable, fontCreatePath, fontGetBoundingRects, fontDrawGlyphs uintptr
	paragraphStyleCreate, typesetterCreate, suggestLineBreak, typesetterCreateLine          uintptr
	lineCreate, lineGetGlyphRuns, lineGetStringRange                                        uintptr
	runGetGlyphCount, runGetStringRange, runGetStatus, runGetAttributes                     uintptr
	runGetGlyphs, runGetPositions, runGetAdvances, runGetStringIndices                      uintptr
	colorSpaceWithName, colorSpaceDeviceRGB, bitmapContextCreate                            uintptr
	contextRelease, contextSaveGState, contextRestoreGState                                 uintptr
	contextAntialias, contextSmoothFonts, contextAllowSubpixelPos, contextSubpixelPos       uintptr
	contextAllowQuantize, contextQuantize, contextScaleCTM, contextSetFill                  uintptr
	pathApply, pathRelease, poolPush, poolPop                                               uintptr
}

//c0:c noreenter
var (
	//c0:fn ctSym.release
	ctCFRelease func(obj uintptr)
	//c0:fn ctSym.retain
	cfRetain func(obj uintptr) uintptr
	//c0:fn ctSym.hash
	cfHash func(obj uintptr) uint
	//c0:fn ctSym.equal
	cfEqual func(a, b uintptr) bool
	//c0:fn ctSym.stringWithCharacters
	cfStringWithChars func(alloc uintptr, chars *uint16, n int) uintptr
	//c0:fn ctSym.stringWithBytes
	cfStringWithBytes func(alloc uintptr, bytes *byte, n int, encoding uint32, external bool) uintptr
	//c0:fn ctSym.stringGetLength
	cfStringGetLength func(s uintptr) int
	//c0:fn ctSym.stringGetCharacters
	cfStringGetChars func(s uintptr, r cfRange, out *uint16)
	//c0:fn ctSym.dictionaryCreate
	cfDictionaryCreate func(alloc uintptr, keys, values *uintptr, n int, keyCallbacks, valueCallbacks uintptr) uintptr
	//c0:fn ctSym.dictionaryGetValue
	cfDictionaryGetValue func(d, key uintptr) uintptr
	//c0:fn ctSym.arrayGetCount
	cfArrayGetCount func(a uintptr) int
	//c0:fn ctSym.arrayGetValueAtIndex
	cfArrayGetValueAtIndex func(a uintptr, i int) uintptr
	//c0:fn ctSym.setCreate
	cfSetCreate func(alloc uintptr, values *uintptr, n int, callbacks uintptr) uintptr
	//c0:fn ctSym.arrayCreate
	cfArrayCreate func(alloc uintptr, values *uintptr, n int, callbacks uintptr) uintptr
	//c0:fn ctSym.numberCreate
	cfNumberCreate func(alloc uintptr, typ int, value unsafe.Pointer) uintptr
	//c0:fn ctSym.numberGetValue
	cfNumberGetValue func(n uintptr, typ int, value unsafe.Pointer) bool
	//c0:fn ctSym.attributedString
	cfAttributedString func(alloc, str, attrs uintptr) uintptr
	//c0:fn ctSym.attributedMutable
	cfAttributedMutable func(alloc uintptr, max int, attributed uintptr) uintptr
	//c0:fn ctSym.attributedSubstring
	cfAttributedSubstring func(alloc, attributed uintptr, r cfRange) uintptr
	//c0:fn ctSym.attributedSet
	cfAttributedSet func(attributed uintptr, r cfRange, name, value uintptr)
	//c0:fn ctSym.attributedRemove
	cfAttributedRemove func(attributed uintptr, r cfRange, name uintptr)
	//c0:fn ctSym.dataCreate
	cfDataCreate func(alloc uintptr, bytes *byte, n int) uintptr
	//c0:fn ctSym.dataGetLength
	cfDataGetLength func(data uintptr) int
	//c0:fn ctSym.dataGetBytePtr
	cfDataGetBytePtr func(data uintptr) *byte
	//c0:fn ctSym.fontWithDescriptor
	ctFontWithDescriptor func(desc uintptr, size float64, matrix uintptr) uintptr
	//c0:fn ctSym.uiFontForLanguage
	ctUIFontForLanguage func(typ uint32, size float64, language uintptr) uintptr
	//c0:fn ctSym.fontWithTraits
	ctFontWithTraits func(font uintptr, size float64, matrix uintptr, value, mask uint32) uintptr
	//c0:fn ctSym.fontWithAttrs
	ctFontWithAttrs func(font uintptr, size float64, matrix *cgAffineTransform, desc uintptr) uintptr
	//c0:fn ctSym.fontCopyDescriptor
	ctFontCopyDescriptor func(font uintptr) uintptr
	//c0:fn ctSym.descriptorWithAttrs
	ctDescriptorWithAttrs func(attrs uintptr) uintptr
	//c0:fn ctSym.descriptorMatching
	ctDescriptorMatching func(desc, mandatory uintptr) uintptr
	//c0:fn ctSym.descriptorAttribute
	ctDescriptorAttribute func(desc, name uintptr) uintptr
	//c0:fn ctSym.descriptorsFromData
	ctDescriptorsFromData func(data uintptr) uintptr
	//c0:fn ctSym.availableFamilyNames
	ctAvailableFamilyNames func() uintptr
	//c0:fn ctSym.fontGetAscent
	ctFontGetAscent func(font uintptr) float64
	//c0:fn ctSym.fontGetDescent
	ctFontGetDescent func(font uintptr) float64
	//c0:fn ctSym.fontGetLeading
	ctFontGetLeading func(font uintptr) float64
	//c0:fn ctSym.fontGetSize
	ctFontGetSize func(font uintptr) float64
	//c0:fn ctSym.fontGetMatrix
	ctFontGetMatrix func(font uintptr) cgAffineTransform
	//c0:fn ctSym.fontGetSymbolicTraits
	ctFontGetSymbolicTraits func(font uintptr) uint32
	//c0:fn ctSym.fontGetUnderlinePos
	ctFontGetUnderlinePos func(font uintptr) float64
	//c0:fn ctSym.fontGetUnderlineThick
	ctFontGetUnderlineThick func(font uintptr) float64
	//c0:fn ctSym.fontGetXHeight
	ctFontGetXHeight func(font uintptr) float64
	//c0:fn ctSym.fontGetCapHeight
	ctFontGetCapHeight func(font uintptr) float64
	//c0:fn ctSym.fontGetUnitsPerEm
	ctFontGetUnitsPerEm func(font uintptr) uint32
	//c0:fn ctSym.fontCopyPostScript
	ctFontCopyPostScript func(font uintptr) uintptr
	//c0:fn ctSym.fontCopyTable
	ctFontCopyTable func(font uintptr, tag uint32, options uint32) uintptr
	//c0:fn ctSym.fontCreatePath
	ctFontCreatePath func(font uintptr, glyph uint16, matrix uintptr) uintptr
	//c0:fn ctSym.fontGetBoundingRects
	ctFontGetBoundingRects func(font uintptr, orientation uint32, glyphs *uint16, rects *cgRect, n int) cgRect
	//c0:fn ctSym.fontDrawGlyphs
	ctFontDrawGlyphs func(font uintptr, glyphs *uint16, positions *cgPoint, n int, context uintptr)
	//c0:fn ctSym.paragraphStyleCreate
	ctParagraphStyleCreate func(settings *ctParagraphStyleSetting, n int) uintptr
	//c0:fn ctSym.typesetterCreate
	ctTypesetterCreate func(str uintptr) uintptr
	//c0:fn ctSym.suggestLineBreak
	ctSuggestLineBreak func(typesetter uintptr, start int, width float64) int
	//c0:fn ctSym.typesetterCreateLine
	ctTypesetterCreateLine func(typesetter uintptr, r cfRange) uintptr
	//c0:fn ctSym.lineCreate
	ctLineCreate func(str uintptr) uintptr
	//c0:fn ctSym.lineGetGlyphRuns
	ctLineGetGlyphRuns func(line uintptr) uintptr
	//c0:fn ctSym.lineGetStringRange
	ctLineGetStringRange func(line uintptr) cfRange
	//c0:fn ctSym.runGetGlyphCount
	ctRunGetGlyphCount func(run uintptr) int
	//c0:fn ctSym.runGetStringRange
	ctRunGetStringRange func(run uintptr) cfRange
	//c0:fn ctSym.runGetStatus
	ctRunGetStatus func(run uintptr) uint32
	//c0:fn ctSym.runGetAttributes
	ctRunGetAttributes func(run uintptr) uintptr
	//c0:fn ctSym.runGetGlyphs
	ctRunGetGlyphs func(run uintptr, r cfRange, out *uint16)
	//c0:fn ctSym.runGetPositions
	ctRunGetPositions func(run uintptr, r cfRange, out *cgPoint)
	//c0:fn ctSym.runGetAdvances
	ctRunGetAdvances func(run uintptr, r cfRange, out *cgSize)
	//c0:fn ctSym.runGetStringIndices
	ctRunGetStringIndices func(run uintptr, r cfRange, out *int)
	//c0:fn ctSym.colorSpaceWithName
	cgColorSpaceWithName func(name uintptr) uintptr
	//c0:fn ctSym.colorSpaceDeviceRGB
	cgColorSpaceDeviceRGB func() uintptr
	//c0:fn ctSym.bitmapContextCreate
	cgBitmapContextCreate func(data unsafe.Pointer, w, h, bitsPerComponent, bytesPerRow int, space uintptr, info uint32) uintptr
	//c0:fn ctSym.contextRelease
	cgContextRelease func(ctx uintptr)
	//c0:fn ctSym.contextSaveGState
	cgContextSaveGState func(ctx uintptr)
	//c0:fn ctSym.contextRestoreGState
	cgContextRestoreGState func(ctx uintptr)
	//c0:fn ctSym.contextAntialias
	cgContextAntialias func(ctx uintptr, on bool)
	//c0:fn ctSym.contextSmoothFonts
	cgContextSmoothFonts func(ctx uintptr, on bool)
	//c0:fn ctSym.contextAllowSubpixelPos
	cgContextAllowSubpixelPos func(ctx uintptr, on bool)
	//c0:fn ctSym.contextSubpixelPos
	cgContextSubpixelPos func(ctx uintptr, on bool)
	//c0:fn ctSym.contextAllowQuantize
	cgContextAllowQuantize func(ctx uintptr, on bool)
	//c0:fn ctSym.contextQuantize
	cgContextQuantize func(ctx uintptr, on bool)
	//c0:fn ctSym.contextScaleCTM
	cgContextScaleCTM func(ctx uintptr, sx, sy float64)
	//c0:fn ctSym.contextSetFill
	cgContextSetFill func(ctx uintptr, r, g, b, a float64)
	//c0:fn ctSym.pathApply reenter
	cgPathApply func(path, info, fn uintptr)
	//c0:fn ctSym.pathRelease
	cgPathRelease func(path uintptr)
	//c0:fn ctSym.poolPush
	objcPoolPush func() uintptr
	//c0:fn ctSym.poolPop reenter
	objcPoolPop func(pool uintptr)
)

func cfRelease(obj uintptr) {
	if obj != 0 {
		ctCFRelease(obj)
	}
}

func loadCoreText() error {
	var missing []string
	lib := func(path string) uintptr {
		h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			missing = append(missing, path)
		}
		return h
	}
	addr := func(lib uintptr, name string) uintptr {
		sym, err := purego.Dlsym(lib, name)
		if err != nil || sym == 0 {
			missing = append(missing, name)
		}
		return sym
	}
	value := func(lib uintptr, name string) uintptr {
		p := addr(lib, name)
		if p == 0 {
			return 0
		}
		return **(**uintptr)(unsafe.Pointer(&p))
	}
	cf := lib("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	text := lib("/System/Library/Frameworks/CoreText.framework/CoreText")
	cg := lib("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	objcLib := lib("/usr/lib/libobjc.A.dylib")
	if runtime.GOOS != "ios" {
		lib("/System/Library/Frameworks/AppKit.framework/AppKit") // NSFont
	}
	if len(missing) > 0 {
		return fmt.Errorf("cannot load %s", strings.Join(missing, ", "))
	}

	ctSym.release = addr(cf, "CFRelease")
	ctSym.retain = addr(cf, "CFRetain")
	ctSym.hash = addr(cf, "CFHash")
	ctSym.equal = addr(cf, "CFEqual")
	ctSym.stringWithCharacters = addr(cf, "CFStringCreateWithCharacters")
	ctSym.stringWithBytes = addr(cf, "CFStringCreateWithBytes")
	ctSym.stringGetLength = addr(cf, "CFStringGetLength")
	ctSym.stringGetCharacters = addr(cf, "CFStringGetCharacters")
	ctSym.dictionaryCreate = addr(cf, "CFDictionaryCreate")
	ctSym.dictionaryGetValue = addr(cf, "CFDictionaryGetValue")
	ctSym.arrayGetCount = addr(cf, "CFArrayGetCount")
	ctSym.arrayGetValueAtIndex = addr(cf, "CFArrayGetValueAtIndex")
	ctSym.setCreate = addr(cf, "CFSetCreate")
	ctSym.arrayCreate = addr(cf, "CFArrayCreate")
	ctSym.numberCreate = addr(cf, "CFNumberCreate")
	ctSym.numberGetValue = addr(cf, "CFNumberGetValue")
	ctSym.attributedString = addr(cf, "CFAttributedStringCreate")
	ctSym.attributedMutable = addr(cf, "CFAttributedStringCreateMutableCopy")
	ctSym.attributedSubstring = addr(cf, "CFAttributedStringCreateWithSubstring")
	ctSym.attributedSet = addr(cf, "CFAttributedStringSetAttribute")
	ctSym.attributedRemove = addr(cf, "CFAttributedStringRemoveAttribute")
	ctSym.dataCreate = addr(cf, "CFDataCreate")
	ctSym.dataGetLength = addr(cf, "CFDataGetLength")
	ctSym.dataGetBytePtr = addr(cf, "CFDataGetBytePtr")
	ctSym.fontWithDescriptor = addr(text, "CTFontCreateWithFontDescriptor")
	ctSym.uiFontForLanguage = addr(text, "CTFontCreateUIFontForLanguage")
	ctSym.fontWithTraits = addr(text, "CTFontCreateCopyWithSymbolicTraits")
	ctSym.fontWithAttrs = addr(text, "CTFontCreateCopyWithAttributes")
	ctSym.fontCopyDescriptor = addr(text, "CTFontCopyFontDescriptor")
	ctSym.descriptorWithAttrs = addr(text, "CTFontDescriptorCreateWithAttributes")
	ctSym.descriptorMatching = addr(text, "CTFontDescriptorCreateMatchingFontDescriptor")
	ctSym.descriptorAttribute = addr(text, "CTFontDescriptorCopyAttribute")
	ctSym.availableFamilyNames = addr(text, "CTFontManagerCopyAvailableFontFamilyNames")
	ctSym.fontGetAscent = addr(text, "CTFontGetAscent")
	ctSym.fontGetDescent = addr(text, "CTFontGetDescent")
	ctSym.fontGetLeading = addr(text, "CTFontGetLeading")
	ctSym.fontGetSize = addr(text, "CTFontGetSize")
	ctSym.fontGetMatrix = addr(text, "CTFontGetMatrix")
	ctSym.fontGetSymbolicTraits = addr(text, "CTFontGetSymbolicTraits")
	ctSym.fontGetUnderlinePos = addr(text, "CTFontGetUnderlinePosition")
	ctSym.fontGetUnderlineThick = addr(text, "CTFontGetUnderlineThickness")
	ctSym.fontGetXHeight = addr(text, "CTFontGetXHeight")
	ctSym.fontGetCapHeight = addr(text, "CTFontGetCapHeight")
	ctSym.fontGetUnitsPerEm = addr(text, "CTFontGetUnitsPerEm")
	ctSym.fontCopyPostScript = addr(text, "CTFontCopyPostScriptName")
	ctSym.fontCopyTable = addr(text, "CTFontCopyTable")
	ctSym.fontCreatePath = addr(text, "CTFontCreatePathForGlyph")
	ctSym.fontGetBoundingRects = addr(text, "CTFontGetBoundingRectsForGlyphs")
	ctSym.fontDrawGlyphs = addr(text, "CTFontDrawGlyphs")
	ctSym.paragraphStyleCreate = addr(text, "CTParagraphStyleCreate")
	ctSym.typesetterCreate = addr(text, "CTTypesetterCreateWithAttributedString")
	ctSym.suggestLineBreak = addr(text, "CTTypesetterSuggestLineBreak")
	ctSym.typesetterCreateLine = addr(text, "CTTypesetterCreateLine")
	ctSym.lineCreate = addr(text, "CTLineCreateWithAttributedString")
	ctSym.lineGetGlyphRuns = addr(text, "CTLineGetGlyphRuns")
	ctSym.lineGetStringRange = addr(text, "CTLineGetStringRange")
	ctSym.runGetGlyphCount = addr(text, "CTRunGetGlyphCount")
	ctSym.runGetStringRange = addr(text, "CTRunGetStringRange")
	ctSym.runGetStatus = addr(text, "CTRunGetStatus")
	ctSym.runGetAttributes = addr(text, "CTRunGetAttributes")
	ctSym.runGetGlyphs = addr(text, "CTRunGetGlyphs")
	ctSym.runGetPositions = addr(text, "CTRunGetPositions")
	ctSym.runGetAdvances = addr(text, "CTRunGetAdvances")
	ctSym.runGetStringIndices = addr(text, "CTRunGetStringIndices")
	ctSym.colorSpaceDeviceRGB = addr(cg, "CGColorSpaceCreateDeviceRGB")
	ctSym.bitmapContextCreate = addr(cg, "CGBitmapContextCreate")
	ctSym.contextRelease = addr(cg, "CGContextRelease")
	ctSym.contextSaveGState = addr(cg, "CGContextSaveGState")
	ctSym.contextRestoreGState = addr(cg, "CGContextRestoreGState")
	ctSym.contextAntialias = addr(cg, "CGContextSetShouldAntialias")
	ctSym.contextSmoothFonts = addr(cg, "CGContextSetShouldSmoothFonts")
	ctSym.contextAllowSubpixelPos = addr(cg, "CGContextSetAllowsFontSubpixelPositioning")
	ctSym.contextSubpixelPos = addr(cg, "CGContextSetShouldSubpixelPositionFonts")
	ctSym.contextAllowQuantize = addr(cg, "CGContextSetAllowsFontSubpixelQuantization")
	ctSym.contextQuantize = addr(cg, "CGContextSetShouldSubpixelQuantizeFonts")
	ctSym.contextScaleCTM = addr(cg, "CGContextScaleCTM")
	ctSym.contextSetFill = addr(cg, "CGContextSetRGBFillColor")
	ctSym.pathApply = addr(cg, "CGPathApply")
	ctSym.pathRelease = addr(cg, "CGPathRelease")
	ctSym.poolPush = addr(objcLib, "objc_autoreleasePoolPush")
	ctSym.poolPop = addr(objcLib, "objc_autoreleasePoolPop")

	ct.keyCallbacks = addr(cf, "kCFTypeDictionaryKeyCallBacks")
	ct.valueCallbacks = addr(cf, "kCFTypeDictionaryValueCallBacks")
	ct.setCallbacks = addr(cf, "kCFTypeSetCallBacks")
	ct.arrayCallbacks = addr(cf, "kCFTypeArrayCallBacks")
	ct.fontAttributeName = value(text, "kCTFontAttributeName")
	ct.paragraphStyleName = value(text, "kCTParagraphStyleAttributeName")
	ct.familyNameAttribute = value(text, "kCTFontFamilyNameAttribute")
	ct.traitsAttribute = value(text, "kCTFontTraitsAttribute")
	ct.weightTrait = value(text, "kCTFontWeightTrait")
	ct.symbolicTrait = value(text, "kCTFontSymbolicTrait")
	if len(missing) > 0 {
		return fmt.Errorf("missing %s", strings.Join(missing, ", "))
	}

	optional := func(lib uintptr, name string) uintptr {
		if p, err := purego.Dlsym(lib, name); err == nil && p != 0 {
			return **(**uintptr)(unsafe.Pointer(&p))
		}
		return 0
	}
	ct.trackingName = optional(text, "kCTTrackingAttributeName")
	ct.kernName = optional(text, "kCTKernAttributeName")
	ct.cascadeList = optional(text, "kCTFontCascadeListAttribute")
	ct.languageName = optional(text, "kCTLanguageAttributeName")
	ct.featureSettings = optional(text, "kCTFontFeatureSettingsAttribute")
	ct.featureTag = optional(text, "kCTFontOpenTypeFeatureTag")
	ct.featureValue = optional(text, "kCTFontOpenTypeFeatureValue")
	initDelegates(text, optional)
	// Optional: adding fonts from memory (macOS 10.13), sRGB by name.
	if sym, err := purego.Dlsym(text, "CTFontManagerCreateFontDescriptorsFromData"); err == nil && sym != 0 {
		ctSym.descriptorsFromData = sym
	}
	if sym, err := purego.Dlsym(cg, "CGColorSpaceCreateWithName"); err == nil && sym != 0 {
		ctSym.colorSpaceWithName = sym
		if p, err := purego.Dlsym(cg, "kCGColorSpaceSRGB"); err == nil && p != 0 {
			ct.srgbName = **(**uintptr)(unsafe.Pointer(&p))
		}
	}
	return nil
}

type coreText struct {
	shapeScratch
	nativeFonts
	styles [2]uintptr // paragraph styles: left-to-right, right-to-left
	srgb   uintptr
	smooth bool // the user leaves font smoothing on
	// bands caches where glyphs' outlines cross underlines (inkInBand),
	// by Font: a CTFont's address may be another's once it is released.
	bands map[bandKey][2]float32
	// tabStyles are paragraph styles with tab stops every so many points
	// (Style.TabSize), owned.
	tabStyles map[tabStyleKey]uintptr

	primary    map[Style]uintptr   // the CTFont of each style
	namedDescs map[descKey]uintptr // cached CTFontDescriptor per (family, weight, italic)
	fonts      map[uint][]*Font    // by CFHash of their CTFont
	// native finds Fonts by their CTFont, which they retain until they
	// are unreachable (nativeFonts).
	native map[uintptr]*Font
	// oblique maps an upright Font to its synthetic italic variant. Both
	// are retained by fonts, and have distinct glyph/outline cache keys.
	oblique map[*Font]*Font
	// delegates size the inline objects of the text being laid out.
	delegates delegates
	// italic names an attribute that marks the runes of italic spans in a
	// italic and upright are CFString markers set under key e.italic so Core Text
	// splits runs where a Span toggles italic on or off relative to the base style.
	italic  uintptr
	upright uintptr
	// attrs are the attributes of strings in a font of primary, in each
	// direction, without tracking or kerning, owned.
	attrs map[attrsKey]uintptr
	// typesetters are those of text wrapped lately (shape), owned, and frame
	// counts the frames.
	typesetters map[typesetterKey]*keptTypesetter
	// long are the long texts last typeset (long_darwin.go).
	long []*longText
	// textSeed seeds the hashes of their keys.
	textSeed maphash.Seed

	// Reusable scratch contexts and FFI argument storage (guarded by System.mu).
	maskBuf, colorBuf []byte
	maskCtx, colorCtx uintptr
	glyphOut          []byte
	glyphID           uint16
	glyphRect         cgRect
	glyphPos          cgPoint
	// numbers holds what fonts shape numbers into (shapeNumber).
	numbers map[numberKey]*numberFont
	// simpleRuns holds cached ASCII+CJK simple-run shaping per font.
	simpleRuns   map[numberKey]*simpleRunFont
	shapePlainFn shapePlain
	// wrapFonts holds what wrapping keeps for fonts (wrapKept).
	wrapFonts map[uintptr]*wrapFont
	segCache  segmentShapeCache
	frame     uint64
	// seg and breaks find where lines may break (lineBreaks).
	seg    segmenter.Segmenter
	breaks []bool

	// Buffers shape reuses: the text in UTF-16 with the rune of each code
	// unit, the attributes of the string, the code unit of each rune, and
	// what Core Text tells of a run.
	u16          []uint16
	index, at    []int
	keys, values []uintptr
	runIDs       []uint16
	runPoints    []cgPoint
	runAdvances  []cgSize
	runIndices   []int

	// registered holds the faces of each family, by lowercased name:
	// the faces the app gave it, or else the faces of their own family
	// that the app gave another (registerFaces).
	registered map[string][]registeredFace
	gaveFaces  map[string][]registeredFace
	ownFaces   map[string][]registeredFace
	// names are the families the app's fonts are listed under, one per
	// face: the name it gave them, or their own.
	names []string
}

type attrsKey struct {
	font uintptr
	rtl  bool
	lang string
}

type descKey struct {
	family string
	weight int
	italic bool
}

type registeredFace struct {
	desc   uintptr
	weight float64 // -1 to 1
	italic bool
	mono   bool
}

// coreTextLoaded binds the functions of Core Text and its frameworks
// once, as engines are made apart, on the goroutine of each, and what
// one bound the others reuse.
var coreTextLoaded = sync.OnceValue(loadCoreText)

func newCoreText() (*coreText, error) {
	if err := coreTextLoaded(); err != nil {
		return nil, err
	}
	e := &coreText{
		primary:     map[Style]uintptr{},
		namedDescs:  map[descKey]uintptr{},
		fonts:       map[uint][]*Font{},
		native:      map[uintptr]*Font{},
		oblique:     map[*Font]*Font{},
		attrs:       map[attrsKey]uintptr{},
		typesetters: map[typesetterKey]*keptTypesetter{},
		textSeed:    maphash.MakeSeed(),
		numbers:     map[numberKey]*numberFont{},
		simpleRuns:  map[numberKey]*simpleRunFont{},
		wrapFonts:   map[uintptr]*wrapFont{},
		tabStyles:   map[tabStyleKey]uintptr{},
		registered:  map[string][]registeredFace{},
		gaveFaces:   map[string][]registeredFace{},
		ownFaces:    map[string][]registeredFace{},
		bands:       map[bandKey][2]float32{},
		italic:      cfString("EtchItalic"),
		upright:     cfString("EtchUpright"),
	}
	for i, dir := range [2]int8{0, 1} { // kCTWritingDirectionLeftToRight, RightToLeft
		d := dir
		s := ctParagraphStyleSetting{spec: ctBaseWritingDirectionSpec, size: 1, value: unsafe.Pointer(&d)}
		e.styles[i] = ctParagraphStyleCreate(&s, 1)
		runtime.KeepAlive(&d)
	}
	if ctSym.colorSpaceWithName != 0 && ct.srgbName != 0 {
		e.srgb = cgColorSpaceWithName(ct.srgbName)
	}
	if e.srgb == 0 {
		e.srgb = cgColorSpaceDeviceRGB()
	}
	// iOS smooths no text: it draws glyphs as Core Graphics does.
	e.smooth = runtime.GOOS != "ios" && fontSmoothing()
	return e, nil
}

// fontSmoothing reports whether the user leaves font smoothing on: AppKit
// turns it off when AppleFontSmoothing is 0, or not a number, which Core
// Graphics' bitmap contexts do not heed.
func fontSmoothing() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objcPoolPush()
	defer objcPoolPop(pool)
	cls := objc.ID(objc.GetClass("NSUserDefaults"))
	if cls == 0 {
		return true
	}
	defaults := cls.Send(objc.RegisterName("standardUserDefaults"))
	key := cfString("AppleFontSmoothing")
	defer cfRelease(key)
	if defaults.Send(objc.RegisterName("objectForKey:"), key) == 0 {
		return true
	}
	return objc.Send[int](defaults, objc.RegisterName("integerForKey:"), key) != 0
}

func cfString(s string) uintptr {
	if s == "" {
		return cfStringWithBytes(0, nil, 0, cfStringEncodingUTF8, false)
	}
	p := unsafe.StringData(s)
	cf := cfStringWithBytes(0, p, len(s), cfStringEncodingUTF8, false)
	runtime.KeepAlive(s)
	return cf
}

func goString(s uintptr) string {
	n := cfStringGetLength(s)
	if n <= 0 {
		return ""
	}
	buf := make([]uint16, n)
	cfStringGetChars(s, cfRange{0, n}, &buf[0])
	return string(utf16.Decode(buf))
}

func cfDictionary(keys, values []uintptr) uintptr {
	return cfDictionaryCreate(0, &keys[0], &values[0], len(keys), ct.keyCallbacks, ct.valueCallbacks)
}

func cfFloat(v float64) uintptr { return cfNumberCreate(0, cfNumberFloat64Type, unsafe.Pointer(&v)) }
