//go:build linux && !android && (amd64 || arm64)

package text

import (
	"errors"
	"fmt"
	"hash/maphash"
	"strings"
	"sync"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
	"github.com/ebitengine/purego"
	"github.com/go-text/typesetting/segmenter"

	"ekesti.dev/etch/internal/gfx/textbridge"
)

var log = textbridge.NewLogger("Pango")

// Pango lays out paragraphs: fontconfig finds the fonts and the fallbacks
// for what a font lacks, HarfBuzz shapes, and Pango breaks lines. Cairo
// rasterizes glyphs, with FreeType, in color for color fonts. They are the
// libraries GTK draws with, loaded with purego.

// pangoEngine shares Cairo/Pango state cleanly under System's layout mutex on
// raster misses so shaping and drawing never race.
func (e *pangoEngine) concurrentRaster() bool { return false }

func newEngine() engine {
	e, err := newPango()
	if err != nil {
		log.Error("text will not be displayed", "error", err)
		return &stubEngine{}
	}
	return e
}

const (
	pangoScale       = 1024
	pangoTabLeft     = 0
	pangoGlyphEmpty  = 0x0FFFFFFF
	pangoGlyphUnknow = 0x10000000

	pangoWrapWord      = 0
	pangoWrapWordChar  = 2
	pangoStyleNormal   = 0
	pangoStyleItalic   = 2
	pangoStretchNormal = 4
	pangoDirLTR        = 0
	pangoDirRTL        = 1

	cairoFormatARGB32          = 0
	cairoAntialiasDefault      = 0
	cairoAntialiasNone         = 1
	cairoAntialiasGray         = 2
	cairoAntialiasSubpixel     = 3
	cairoHintStyleDefault      = 0
	cairoHintStyleNone         = 1
	cairoHintStyleSlight       = 2
	cairoHintStyleMedium       = 3
	cairoHintStyleFull         = 4
	cairoHintMetricsOff        = 1
	cairoStatusSuccess         = 0
	fcResultMatch              = 0
	fcMatchPattern             = 0
	fcRGBANone                 = 5
	fcLangEqual                = 0
	fcSetApplication           = 1
	gTrue, gFalse          int = 1, 0
)

// Pango and cairo structs, as their headers lay them out.
type (
	gSList struct {
		data unsafe.Pointer
		next *gSList
	}
	pangoLayoutLine struct {
		layout     uintptr
		startIndex int32
		length     int32
		runs       *gSList
		flags      uint32
	}
	pangoGlyphItem struct {
		item   *pangoItem
		glyphs *pangoGlyphString
	}
	pangoItem struct {
		offset, length, numChars int32
		_                        int32
		shapeEngine, langEngine  uintptr
		font                     uintptr
		level                    uint8
	}
	pangoGlyphString struct {
		numGlyphs   int32
		glyphs      *pangoGlyphInfo
		logClusters *int32
	}
	pangoGlyphInfo struct {
		glyph                   uint32
		width, xOffset, yOffset int32
		attr                    uint32
	}
	cairoMatrix struct{ xx, yx, xy, yy, x0, y0 float64 }
	cairoGlyph  struct {
		index uint64
		x, y  float64
	}
	cairoTextExtents struct {
		xBearing, yBearing, width, height, xAdvance, yAdvance float64
	}
	pangoRectangle struct{ x, y, width, height int32 }
	fcFontSet      struct {
		nfont, sfont int32
		fonts        *uintptr
	}
)

var pangoLib struct {
	gObjectRef        func(obj uintptr) uintptr
	gObjectGetPointer func(object uintptr, name string, value *uintptr, end uintptr)
	gFree             func(p uintptr)

	fontMapListFamilies   func(fontMap uintptr, families **uintptr, n *int32)
	fontFamilyGetName     func(family uintptr) *byte
	fontFamilyIsMonospace func(family uintptr) bool

	fontMapNew                func() uintptr
	fontMapCreateContext      func(fontMap uintptr) uintptr
	fontMapLoadFont           func(fontMap, context, desc uintptr) uintptr
	contextSetFontOptions     func(context, options uintptr)
	contextSetRoundPositions  func(context uintptr, round int32)
	fontGetScaledFont         func(font uintptr) uintptr
	fontGetMetrics            func(font, language uintptr) uintptr
	fontDescribeAbsolute      func(font uintptr) uintptr
	fontGetHBFont             func(font uintptr) uintptr
	hbNominalGlyph            func(font uintptr, r rune, glyph *uint32) int32
	hbGlyphHAdvance           func(font uintptr, glyph uint32) int32
	hbFontGetDesignAxisCoords func(font uintptr, length *uint32) *float32
	metricsGetAscent          func(metrics uintptr) int32
	metricsGetUnderlinePos    func(metrics uintptr) int32
	metricsGetUnderlineThick  func(metrics uintptr) int32
	metricsGetStrikePos       func(metrics uintptr) int32
	metricsGetStrikeThick     func(metrics uintptr) int32
	metricsGetDescent         func(metrics uintptr) int32
	metricsGetHeight          func(metrics uintptr) int32
	metricsUnref              func(metrics uintptr)
	descNew                   func() uintptr
	descFree                  func(desc uintptr)
	descSetFamily             func(desc uintptr, family string)
	descSetWeight             func(desc uintptr, weight int32)
	descSetStyle              func(desc uintptr, style int32)
	descSetAbsoluteSize       func(desc uintptr, size float64)
	descGetSize               func(desc uintptr) int32
	descGetFamily             func(desc uintptr) *byte
	descGetWeight             func(desc uintptr) int32
	descGetStyle              func(desc uintptr) int32
	descGetStretch            func(desc uintptr) int32
	descGetVariations         func(desc uintptr) *byte              // Pango 1.42
	descSetVariations         func(desc uintptr, variations string) // Pango 1.42
	layoutNew                 func(context uintptr) uintptr
	tabArrayNew               func(size, pixels int32) uintptr
	tabArraySetTab            func(tabs uintptr, index, align, location int32)
	tabArrayFree              func(tabs uintptr)
	attrListNew               func() uintptr
	attrListInsert            func(list, attr uintptr)
	attrLetterSpacingNew      func(spacing int32) uintptr
	attrFontFeaturesNew       func(features string) uintptr // Pango 1.38
	attrFamilyNew             func(family string) uintptr
	attrFontDescNew           func(desc uintptr) uintptr
	attrShapeNew              func(ink, logical *pangoRectangle) uintptr
	attrLanguageNew           func(language uintptr) uintptr
	attrAllowBreaksNew        func(allow int32) uintptr // Pango 1.44
	languageFromString        func(tag string) uintptr
	languageGetDefault        func() uintptr
	fontMapConfigChanged      func(fontMap uintptr)
	fontMapSetConfig          func(fontMap, fcConfig uintptr)

	cairoFontOptionsCreate       func() uintptr
	cairoFontOptionsDestroy      func(options uintptr)
	cairoFontOptionsAntialias    func(options uintptr, antialias int32)
	cairoFontOptionsGetAntialias func(options uintptr) int32
	cairoFontOptionsHintMets     func(options uintptr, hint int32)
	cairoFontOptionsHintStyle    func(options uintptr, style int32)
	cairoFontOptionsSubpixel     func(options uintptr, order int32)

	cairoScaledFontFace       func(font uintptr) uintptr
	cairoFontFaceFromPattern  func(pattern uintptr) uintptr
	cairoFontFaceDestroy      func(face uintptr)
	cairoScaledFontMatrix     func(font uintptr, m *cairoMatrix)
	cairoScaledFontOptions    func(font, options uintptr)
	cairoScaledFontCreate     func(face uintptr, fontMatrix, ctm *cairoMatrix, options uintptr) uintptr
	cairoScaledFontStatus     func(font uintptr) int32
	cairoScaledFontDestroy    func(font uintptr)
	cairoScaledFontTextExtent func(font uintptr, utf8 *byte, extents *cairoTextExtents)
	cairoImageSurfaceCreate   func(format, width, height int32) uintptr
	cairoImageSurfaceData     func(surface uintptr) *byte
	cairoImageSurfaceStride   func(surface uintptr) int32
	cairoSurfaceDestroy       func(surface uintptr)
	cairoCreate               func(surface uintptr) uintptr
	cairoDestroy              func(cr uintptr)
	cairoSetSourceRGBA        func(cr uintptr, r, g, b, a float64)
	cairoVersion              func() int32
	fcConfigGetCurrent        func() uintptr
	fcInitLoadConfigAndFonts  func() uintptr
	fcConfigDestroy           func(config uintptr)
	fcConfigAppFontAddFile    func(config uintptr, file string) int32
	fcConfigGetFonts          func(config uintptr, set int32) *fcFontSet
	fcConfigParseFromMemory   func(config uintptr, xml string, complain int32) int32
	fcPatternGetString        func(pattern uintptr, object string, n int32, out **byte) int32
	fcPatternGetInteger       func(pattern uintptr, object string, n int32, out *int32) int32
	fcPatternGetBool          func(pattern uintptr, object string, n int32, out *int32) int32
	fcPatternCreate           func() uintptr
	fcPatternDestroy          func(pattern uintptr)
	fcPatternAddString        func(pattern uintptr, object, s string) int32
	fcPatternAddInteger       func(pattern uintptr, object string, value int32) int32
	fcPatternDuplicate        func(pattern uintptr) uintptr
	fcPatternDel              func(pattern uintptr, object string) int32
	fcFontSetAdd              func(set *fcFontSet, pattern uintptr) int32
	fcPatternGetLangSet       func(pattern uintptr, object string, n int32, out *uintptr) int32
	fcLangSetHasLang          func(langs uintptr, lang string) int32
	fcConfigSubstitute        func(config, pattern uintptr, kind int32) int32
	fcDefaultSubstitute       func(pattern uintptr)
	fcFontMatch               func(config, pattern uintptr, result *int32) uintptr

	// Direct C function symbols for zero-alloc hot-path c0rt calls.
	symGObjectUnref             uintptr
	symContextSetBaseDir        uintptr
	symFontGetGlyphExtents      uintptr
	symLayoutSetText            uintptr
	symLayoutSetFontDescription uintptr
	symLayoutSetWidth           uintptr
	symLayoutSetWrap            uintptr
	symLayoutSetAutoDir         uintptr
	symLayoutSetTabs            uintptr
	symLayoutSetAttributes      uintptr
	symLayoutGetLineCount       uintptr
	symLayoutGetLineReadonly    uintptr
	symAttrListUnref            uintptr
	symCairoScaledFontExtents   uintptr
	symCairoSetScaledFont       uintptr
	symCairoShowGlyphs          uintptr
	symCairoSurfaceFlush        uintptr
}

func gObjectUnref(obj uintptr) { c0rt.GP1(pangoLib.symGObjectUnref, obj) }

//go:uintptrescapes
func pangoCall1(fn, a0 uintptr) uintptr { return c0rt.GP1(fn, a0) }

//go:uintptrescapes
func pangoCall2(fn, a0, a1 uintptr) uintptr { return c0rt.GP2(fn, a0, a1) }

//go:uintptrescapes
func pangoCall3(fn, a0, a1, a2 uintptr) uintptr { return c0rt.GP3(fn, a0, a1, a2) }

//go:uintptrescapes
func pangoCall4(fn, a0, a1, a2, a3 uintptr) uintptr { return c0rt.GP4(fn, a0, a1, a2, a3) }

type pangoInkCacheEntry struct {
	font uintptr
	id   uint32
	ok   bool
	a, b float32
}

func loadPango() error {
	open := func(names ...string) (uintptr, error) {
		var last error
		for _, n := range names {
			h, err := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err == nil {
				return h, nil
			}
			last = err
		}
		return 0, last
	}
	gobject, err := open("libgobject-2.0.so.0")
	if err != nil {
		return err
	}
	pango, err := open("libpango-1.0.so.0")
	if err != nil {
		return err
	}
	glib, err := open("libglib-2.0.so.0")
	if err != nil {
		return err
	}
	pangocairo, err := open("libpangocairo-1.0.so.0")
	if err != nil {
		return err
	}
	cairo, err := open("libcairo.so.2")
	if err != nil {
		return err
	}
	var missing []string
	sym := func(lib uintptr, name string) uintptr {
		p, err := purego.Dlsym(lib, name)
		if err != nil || p == 0 {
			missing = append(missing, name)
			return 0
		}
		return p
	}
	bind := func(lib uintptr, fn any, name string) {
		if p := sym(lib, name); p != 0 {
			purego.RegisterFunc(fn, p)
		}
	}
	l := &pangoLib
	bind(gobject, &l.gObjectRef, "g_object_ref")
	bind(gobject, &l.gObjectGetPointer, "g_object_get")
	l.symGObjectUnref = sym(gobject, "g_object_unref")
	bind(glib, &l.gFree, "g_free")
	bind(pango, &l.fontMapListFamilies, "pango_font_map_list_families")
	bind(pango, &l.fontFamilyGetName, "pango_font_family_get_name")
	bind(pango, &l.fontFamilyIsMonospace, "pango_font_family_is_monospace")
	bind(pangocairo, &l.fontMapNew, "pango_cairo_font_map_new")
	bind(pangocairo, &l.contextSetFontOptions, "pango_cairo_context_set_font_options")
	bind(pangocairo, &l.fontGetScaledFont, "pango_cairo_font_get_scaled_font")
	bind(pango, &l.fontMapCreateContext, "pango_font_map_create_context")
	bind(pango, &l.fontMapLoadFont, "pango_font_map_load_font")
	l.symContextSetBaseDir = sym(pango, "pango_context_set_base_dir")
	bind(pango, &l.fontGetMetrics, "pango_font_get_metrics")
	bind(pango, &l.fontDescribeAbsolute, "pango_font_describe_with_absolute_size")
	bind(pango, &l.metricsGetAscent, "pango_font_metrics_get_ascent")
	bind(pango, &l.metricsGetUnderlinePos, "pango_font_metrics_get_underline_position")
	bind(pango, &l.metricsGetUnderlineThick, "pango_font_metrics_get_underline_thickness")
	bind(pango, &l.metricsGetStrikePos, "pango_font_metrics_get_strikethrough_position")
	bind(pango, &l.metricsGetStrikeThick, "pango_font_metrics_get_strikethrough_thickness")
	l.symFontGetGlyphExtents = sym(pango, "pango_font_get_glyph_extents")
	bind(pango, &l.metricsGetDescent, "pango_font_metrics_get_descent")
	bind(pango, &l.metricsUnref, "pango_font_metrics_unref")
	bind(pango, &l.descNew, "pango_font_description_new")
	bind(pango, &l.descFree, "pango_font_description_free")
	bind(pango, &l.descSetFamily, "pango_font_description_set_family")
	bind(pango, &l.descSetWeight, "pango_font_description_set_weight")
	bind(pango, &l.descSetStyle, "pango_font_description_set_style")
	bind(pango, &l.descSetAbsoluteSize, "pango_font_description_set_absolute_size")
	bind(pango, &l.descGetSize, "pango_font_description_get_size")
	bind(pango, &l.layoutNew, "pango_layout_new")
	l.symLayoutSetText = sym(pango, "pango_layout_set_text")
	l.symLayoutSetFontDescription = sym(pango, "pango_layout_set_font_description")
	l.symLayoutSetWidth = sym(pango, "pango_layout_set_width")
	l.symLayoutSetWrap = sym(pango, "pango_layout_set_wrap")
	l.symLayoutSetAutoDir = sym(pango, "pango_layout_set_auto_dir")
	l.symLayoutSetTabs = sym(pango, "pango_layout_set_tabs")
	bind(pango, &l.tabArrayNew, "pango_tab_array_new")
	bind(pango, &l.tabArraySetTab, "pango_tab_array_set_tab")
	bind(pango, &l.tabArrayFree, "pango_tab_array_free")
	l.symLayoutGetLineCount = sym(pango, "pango_layout_get_line_count")
	l.symLayoutGetLineReadonly = sym(pango, "pango_layout_get_line_readonly")
	l.symLayoutSetAttributes = sym(pango, "pango_layout_set_attributes")
	bind(pango, &l.attrListNew, "pango_attr_list_new")
	l.symAttrListUnref = sym(pango, "pango_attr_list_unref")
	bind(pango, &l.attrListInsert, "pango_attr_list_insert")
	bind(pango, &l.attrLetterSpacingNew, "pango_attr_letter_spacing_new")
	bind(pango, &l.attrFamilyNew, "pango_attr_family_new")
	bind(pango, &l.attrFontDescNew, "pango_attr_font_desc_new")
	bind(pango, &l.attrShapeNew, "pango_attr_shape_new")
	bind(pango, &l.attrLanguageNew, "pango_attr_language_new")
	bind(pango, &l.languageFromString, "pango_language_from_string")
	bind(pango, &l.languageGetDefault, "pango_language_get_default")
	bind(cairo, &l.cairoFontOptionsCreate, "cairo_font_options_create")
	bind(cairo, &l.cairoFontOptionsDestroy, "cairo_font_options_destroy")
	bind(cairo, &l.cairoFontOptionsAntialias, "cairo_font_options_set_antialias")
	bind(cairo, &l.cairoFontOptionsGetAntialias, "cairo_font_options_get_antialias")
	bind(cairo, &l.cairoFontOptionsHintMets, "cairo_font_options_set_hint_metrics")
	bind(cairo, &l.cairoFontOptionsHintStyle, "cairo_font_options_set_hint_style")
	bind(cairo, &l.cairoFontOptionsSubpixel, "cairo_font_options_set_subpixel_order")
	bind(cairo, &l.cairoScaledFontFace, "cairo_scaled_font_get_font_face")
	bind(cairo, &l.cairoFontFaceFromPattern, "cairo_ft_font_face_create_for_pattern")
	bind(cairo, &l.cairoFontFaceDestroy, "cairo_font_face_destroy")
	bind(cairo, &l.cairoScaledFontMatrix, "cairo_scaled_font_get_font_matrix")
	bind(cairo, &l.cairoScaledFontOptions, "cairo_scaled_font_get_font_options")
	bind(cairo, &l.cairoScaledFontCreate, "cairo_scaled_font_create")
	bind(cairo, &l.cairoScaledFontStatus, "cairo_scaled_font_status")
	bind(cairo, &l.cairoScaledFontDestroy, "cairo_scaled_font_destroy")
	l.symCairoScaledFontExtents = sym(cairo, "cairo_scaled_font_glyph_extents")
	bind(cairo, &l.cairoImageSurfaceCreate, "cairo_image_surface_create")
	bind(cairo, &l.cairoImageSurfaceData, "cairo_image_surface_get_data")
	bind(cairo, &l.cairoImageSurfaceStride, "cairo_image_surface_get_stride")
	l.symCairoSurfaceFlush = sym(cairo, "cairo_surface_flush")
	bind(cairo, &l.cairoSurfaceDestroy, "cairo_surface_destroy")
	bind(cairo, &l.cairoCreate, "cairo_create")
	bind(cairo, &l.cairoDestroy, "cairo_destroy")
	l.symCairoSetScaledFont = sym(cairo, "cairo_set_scaled_font")
	bind(cairo, &l.cairoSetSourceRGBA, "cairo_set_source_rgba")
	l.symCairoShowGlyphs = sym(cairo, "cairo_show_glyphs")
	bind(cairo, &l.cairoVersion, "cairo_version")
	if len(missing) > 0 {
		return fmt.Errorf("pango or cairo lacks %s", strings.Join(missing, ", "))
	}
	// Optional: Pango 1.44 and later, and what adding fonts needs.
	missing = nil
	bind(pango, &l.contextSetRoundPositions, "pango_context_set_round_glyph_positions")
	bind(pango, &l.attrFontFeaturesNew, "pango_attr_font_features_new")
	bind(pango, &l.attrAllowBreaksNew, "pango_attr_allow_breaks_new")
	bind(pango, &l.metricsGetHeight, "pango_font_metrics_get_height")
	bind(pango, &l.fontGetHBFont, "pango_font_get_hb_font")
	bind(pango, &l.descGetFamily, "pango_font_description_get_family")
	bind(pango, &l.descGetWeight, "pango_font_description_get_weight")
	bind(pango, &l.descGetStyle, "pango_font_description_get_style")
	bind(pango, &l.descGetStretch, "pango_font_description_get_stretch")
	bind(pango, &l.descGetVariations, "pango_font_description_get_variations")
	bind(pango, &l.descSetVariations, "pango_font_description_set_variations")
	bind(cairo, &l.cairoScaledFontTextExtent, "cairo_scaled_font_text_extents")
	if hb, err := open("libharfbuzz.so.0"); err == nil {
		bind(hb, &l.hbNominalGlyph, "hb_font_get_nominal_glyph")
		bind(hb, &l.hbGlyphHAdvance, "hb_font_get_glyph_h_advance")
		bind(hb, &l.hbFontGetDesignAxisCoords, "hb_font_get_var_coords_design")
	}
	if ft, err := open("libpangoft2-1.0.so.0"); err == nil {
		bind(ft, &l.fontMapConfigChanged, "pango_fc_font_map_config_changed")
		bind(ft, &l.fontMapSetConfig, "pango_fc_font_map_set_config")
	}
	if fc, err := open("libfontconfig.so.1"); err == nil {
		bind(fc, &l.fcConfigGetCurrent, "FcConfigGetCurrent")
		bind(fc, &l.fcInitLoadConfigAndFonts, "FcInitLoadConfigAndFonts")
		bind(fc, &l.fcConfigDestroy, "FcConfigDestroy")
		bind(fc, &l.fcConfigAppFontAddFile, "FcConfigAppFontAddFile")
		bind(fc, &l.fcConfigGetFonts, "FcConfigGetFonts")
		bind(fc, &l.fcConfigParseFromMemory, "FcConfigParseAndLoadFromMemory")
		bind(fc, &l.fcPatternGetString, "FcPatternGetString")
		bind(fc, &l.fcPatternGetInteger, "FcPatternGetInteger")
		bind(fc, &l.fcPatternGetBool, "FcPatternGetBool")
		bind(fc, &l.fcPatternCreate, "FcPatternCreate")
		bind(fc, &l.fcPatternDestroy, "FcPatternDestroy")
		bind(fc, &l.fcPatternAddString, "FcPatternAddString")
		bind(fc, &l.fcPatternAddInteger, "FcPatternAddInteger")
		bind(fc, &l.fcPatternDuplicate, "FcPatternDuplicate")
		bind(fc, &l.fcPatternDel, "FcPatternDel")
		bind(fc, &l.fcFontSetAdd, "FcFontSetAdd")
		bind(fc, &l.fcPatternGetLangSet, "FcPatternGetLangSet")
		bind(fc, &l.fcLangSetHasLang, "FcLangSetHasLang")
		bind(fc, &l.fcConfigSubstitute, "FcConfigSubstitute")
		bind(fc, &l.fcDefaultSubstitute, "FcDefaultSubstitute")
		bind(fc, &l.fcFontMatch, "FcFontMatch")
	}
	return nil
}

type pangoEngine struct {
	shapeScratch
	nativeFonts
	fontMap  uintptr
	context  uintptr
	fcConfig uintptr // lazy private FcConfig created on first register() (TXTPLAT-08)

	// Per-engine Fontconfig app-font bookkeeping for e.fcConfig.
	fcFiles map[string][]string
	fcGiven map[string][]string
	fcOwnOf map[uintptr][]string

	descs map[Style]uintptr // font descriptions, by style
	// fonts finds Fonts by their PangoFont, which they hold a reference
	// to until they are unreachable (nativeFonts).
	fonts  map[uintptr]*Font
	scaled map[scaledKey]uintptr

	// names are the names the app's fonts are listed under: the one the
	// app gave, or their own; appFamily the own family of each, by
	// lowercased name.
	names     []string
	appFamily map[string]string
	// uiFamily is the desktop's interface font, which system-ui stands for
	// before fontconfig's default.
	uiFamily string
	// The cairo antialiasing, hint style and subpixel order of the
	// desktop's settings (setFontRendering), as GTK has its labels draw.
	antialias, hintStyle, subpixels int32
	// languages are the PangoLanguages of tags.
	languages map[string]uintptr
	// hanFamilies are the families fontconfig picks for the languages
	// writing Han, by language and generic family (hanFamily).
	hanFamilies map[[2]string]string
	// seg and breaks find where lines may break (lineBreaks), and kept
	// where they may not (keptWords).
	seg    segmenter.Segmenter
	breaks []bool
	kept   []bool
	long   []*longEntry
	frame  uint64

	textSeed  maphash.Seed
	numbers   map[pangoStyleKey]*numberFont
	wrapFonts map[pangoStyleKey]*wrapFont
	wholes    map[pangoWholeKey]*keptWhole

	scratchSurf   uintptr
	scratchCr     uintptr
	scratchData   *byte
	scratchStride int
	scratchW      int32
	scratchH      int32
	scratchSF     uintptr

	pangoLayout    uintptr
	layoutDesc     uintptr
	layoutWidth    int32
	layoutWrap     int32
	layoutHasAttrs bool
	layoutHasTabs  bool
	layoutDir      int32
	utf8Buf        []byte
	utf8Index      []int

	inkScratch   pangoRectangle
	inkCache     [256]pangoInkCacheEntry
	glyphScratch cairoGlyph
	extScratch   cairoTextExtents
}

func (e *pangoEngine) resetLayout() {
	if e.pangoLayout != 0 {
		gObjectUnref(e.pangoLayout)
		e.pangoLayout = 0
	}
	e.layoutDesc = 0
	e.layoutWidth = -1
	e.layoutWrap = -1
	e.layoutHasAttrs = false
	e.layoutHasTabs = false
	e.layoutDir = -1
}

func (e *pangoEngine) resetScratchCr() {
	if e.scratchCr != 0 {
		pangoLib.cairoDestroy(e.scratchCr)
		e.scratchCr = 0
	}
	e.scratchSF = 0
}

// setFontRendering takes the desktop's settings (platform.FontRendering)
// for the fonts made from now on.
func (e *pangoEngine) setFontRendering(r FontRendering) {
	e.long = nil
	clear(e.numbers)
	clear(e.wrapFonts)
	clear(e.wholes)
	switch r.Antialias {
	case AntialiasNone:
		e.antialias = cairoAntialiasNone
	case AntialiasGray:
		e.antialias = cairoAntialiasGray
	case AntialiasSubpixel:
		e.antialias = cairoAntialiasSubpixel
	default:
		e.antialias = cairoAntialiasDefault
	}
	switch r.Hinting {
	case HintingNone:
		e.hintStyle = cairoHintStyleNone
	case HintingSlight:
		e.hintStyle = cairoHintStyleSlight
	case HintingMedium:
		e.hintStyle = cairoHintStyleMedium
	case HintingFull:
		e.hintStyle = cairoHintStyleFull
	default:
		e.hintStyle = cairoHintStyleDefault
	}
	switch r.Subpixels {
	case SubpixelRGB:
		e.subpixels = 1
	case SubpixelBGR:
		e.subpixels = 2
	case SubpixelVRGB:
		e.subpixels = 3
	case SubpixelVBGR:
		e.subpixels = 4
	default:
		e.subpixels = 0
	}
	e.applyOptions()
	e.resetScratchCr()
	clear(e.inkCache[:])
	for _, sf := range e.scaled {
		pangoLib.cairoScaledFontDestroy(sf)
	}
	clear(e.scaled)
	clear(e.fonts)
	e.dropScratch()
}

// applyOptions gives the context the desktop's antialiasing, hint style
// and subpixel order, with unhinted metrics and unrounded glyph positions:
// Pango shapes in 1x DIP units while rasterization scales for HiDPI and
// fractional display scales, so snapping advances/positions to whole DIPs
// distorts glyph spacing.
func (e *pangoEngine) applyOptions() {
	e.resetLayout()
	l := &pangoLib
	opts := l.cairoFontOptionsCreate()
	l.cairoFontOptionsAntialias(opts, e.antialias)
	l.cairoFontOptionsHintStyle(opts, e.hintStyle)
	l.cairoFontOptionsSubpixel(opts, e.subpixels)
	l.cairoFontOptionsHintMets(opts, cairoHintMetricsOff)
	l.contextSetFontOptions(e.context, opts)
	l.cairoFontOptionsDestroy(opts)
	if l.contextSetRoundPositions != nil {
		l.contextSetRoundPositions(e.context, int32(gFalse))
	}
}

func (e *pangoEngine) setUIFamily(family string) {
	if family == e.uiFamily {
		return
	}
	e.long = nil
	clear(e.numbers)
	clear(e.wrapFonts)
	clear(e.wholes)
	e.uiFamily = family
	e.resetLayout()
	for _, d := range e.descs {
		pangoLib.descFree(d)
	}
	clear(e.descs)
}

type scaledKey struct {
	font     *Font
	scale    float32
	subpixel bool
}

// pangoLoaded binds the functions of Pango and its libraries once, as
// engines are made apart, on the goroutine of each, and what one bound
// the others reuse.
var pangoLoaded = sync.OnceValue(loadPango)

func newPango() (*pangoEngine, error) {
	if err := pangoLoaded(); err != nil {
		return nil, err
	}
	l := &pangoLib
	e := &pangoEngine{
		descs:       map[Style]uintptr{},
		fonts:       map[uintptr]*Font{},
		scaled:      map[scaledKey]uintptr{},
		appFamily:   map[string]string{},
		languages:   map[string]uintptr{},
		hanFamilies: map[[2]string]string{},
		textSeed:    maphash.MakeSeed(),
		numbers:     map[pangoStyleKey]*numberFont{},
		wrapFonts:   map[pangoStyleKey]*wrapFont{},
		wholes:      map[pangoWholeKey]*keptWhole{},
	}
	// A font map of our own: the default one belongs to the thread that
	// asks for it, and goroutines move between threads.
	e.fontMap = l.fontMapNew()
	if e.fontMap == 0 {
		return nil, errors.New("pango_cairo_font_map_new failed")
	}
	e.context = l.fontMapCreateContext(e.fontMap)
	pinLCDFilter()
	// Until the app has the desktop's settings, GDK's defaults on X11
	// without a settings daemon: grayscale antialiasing, medium hinting.
	e.antialias, e.hintStyle = cairoAntialiasGray, cairoHintStyleMedium
	e.applyOptions()
	return e, nil
}

// lcdFilterRule gives fonts whose fontconfig settings name no LCD filter
// FreeType's (FIR5), which cairo 1.17 and later use for those by default.
// A filter fontconfig names is kept: a test of every value of an element
// holds where the element is missing, and no filter is above 3.
const lcdFilterRule = `<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig><match target="font">` +
	`<test qual="all" name="lcdfilter" compare="more"><int>3</int></test>` +
	`<edit name="lcdfilter" mode="assign"><const>lcddefault</const></edit></match></fontconfig>`

var pinLCDFilterOnce sync.Once

// pinLCDFilter has subpixel glyphs drawn with FreeType's LCD filter on
// cairo before 1.17 (as on Ubuntu 18.04) where fontconfig names none
// (#1025). Font options there have no public setter for the filter, and
// their default is FreeType's legacy filter, which leaves thin strokes
// pale with colored fringes; cairo takes the filter of a font's pattern
// over that default.
func pinLCDFilter() {
	pinLCDFilterOnce.Do(func() {
		l := &pangoLib
		if l.cairoVersion() >= 11700 || l.fcConfigGetCurrent == nil || l.fcConfigParseFromMemory == nil {
			return
		}
		l.fcConfigParseFromMemory(l.fcConfigGetCurrent(), lcdFilterRule, int32(gTrue))
	})
}
