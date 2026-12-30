//go:build windows && (amd64 || arm64)

package text

import (
	"fmt"
	"hash/maphash"
	"sync"
	"syscall"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/textbridge"
)

var log = textbridge.NewLogger("DirectWrite")

// DirectWrite lays out paragraphs with IDWriteTextLayout, which finds the
// fonts, falls back to others for what a font lacks, shapes, and breaks
// lines, and hands its glyph runs to a renderer (an IDWriteTextRenderer
// implemented here); IDWriteGlyphRunAnalysis rasterizes glyphs, layer by
// layer for color fonts such as Segoe UI Emoji. Fonts are those of the
// system's font collection, memory mapped and shared by every process,
// and those the app registers, in a collection of its own.
//
// Glyphs look as Direct2D draws them with the system's settings: in the
// rendering mode and grid fitting DirectWrite recommends for their font
// and size, with ClearType where the system smooths fonts with it (on
// opaque backgrounds), aliased where it does not smooth them, and blended
// with the gamma and contrast of the system's rendering parameters, which
// renderers apply (TextParams).

func newEngine() engine {
	e, err := newDWrite()
	if err != nil {
		log.Error("text will not be displayed", "error", err)
		return &stubEngine{}
	}
	return e
}

var (
	dwriteDLL           = syscall.NewLazyDLL(systemDir() + `\dwrite.dll`)
	procDWriteCreate    = dwriteDLL.NewProc("DWriteCreateFactory")
	kernel32DLL         = syscall.NewLazyDLL(systemDir() + `\kernel32.dll`)
	procUserLocaleName  = kernel32DLL.NewProc("GetUserDefaultLocaleName")
	procPreferredLangs  = kernel32DLL.NewProc("GetUserPreferredUILanguages")
	procRegGetValue     = syscall.NewLazyDLL(systemDir() + `\advapi32.dll`).NewProc("RegGetValueW")
	procSystemDirectory = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")
	procSystemParams    = syscall.NewLazyDLL(systemDir() + `\user32.dll`).NewProc("SystemParametersInfoW")
)

func systemDir() string {
	buf := make([]uint16, 260)
	n, _, _ := procSystemDirectory.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || int(n) > len(buf) {
		return `C:\Windows\System32`
	}
	return syscall.UTF16ToString(buf[:n])
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	iidIUnknown             = guid{0x00000000, 0x0000, 0x0000, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIDWriteFactory       = guid{0xb859ee5a, 0xd838, 0x4b5b, [8]byte{0xa2, 0xe8, 0x1a, 0xdc, 0x7d, 0x93, 0xdb, 0x48}}
	iidIDWriteFactory2      = guid{0x0439fc60, 0xca44, 0x4994, [8]byte{0x8d, 0xee, 0x3a, 0x9a, 0xf7, 0xb7, 0x32, 0xec}}
	iidIDWriteFactory5      = guid{0x958db99a, 0xbe2a, 0x4f09, [8]byte{0xaf, 0x7d, 0x65, 0x18, 0x98, 0x03, 0xd1, 0xd3}}
	iidIDWriteFont1         = guid{0xacd16696, 0x8c14, 0x4f5d, [8]byte{0x87, 0x7e, 0xfe, 0x3f, 0xc1, 0xd3, 0x27, 0x38}}
	iidIDWriteFontFace2     = guid{0xd8b768ff, 0x64bc, 0x4e66, [8]byte{0x98, 0x2b, 0xec, 0x8e, 0x87, 0xf6, 0x93, 0xf7}}
	iidIDWriteFontFace3     = guid{0xd37d7598, 0x09be, 0x4222, [8]byte{0xa2, 0x36, 0x20, 0x81, 0x34, 0x1c, 0xc1, 0xf2}}
	iidIDWriteFontFace5     = guid{0x98eff3a5, 0xb667, 0x479a, [8]byte{0xb1, 0x45, 0xe2, 0xfa, 0x5b, 0x9f, 0xdc, 0x29}}
	iidIDWriteFactory3      = guid{0x9a1b41c3, 0xd3bb, 0x466a, [8]byte{0x87, 0xfc, 0xfe, 0x67, 0x55, 0x6a, 0x3b, 0x65}}
	iidIDWriteFactory4      = guid{0x4b0b5bd3, 0x0797, 0x4549, [8]byte{0x8a, 0xc5, 0xfe, 0x91, 0x5c, 0xc5, 0x38, 0x56}}
	iidIDWriteFontFace4     = guid{0x27f2a904, 0x4eb8, 0x441d, [8]byte{0x96, 0x78, 0x05, 0x63, 0xf5, 0x3e, 0x3e, 0x2f}}
	iidIDWriteGeometrySink  = guid{0x2cd9069e, 0x12e2, 0x11dc, [8]byte{0x9f, 0xed, 0x00, 0x11, 0x43, 0xa0, 0x55, 0xf9}}
	iidIDWriteRendParams1   = guid{0x94413cf4, 0xa6fc, 0x4248, [8]byte{0x8b, 0x50, 0x66, 0x74, 0x34, 0x8f, 0xca, 0xd3}}
	iidIDWritePixelSnapping = guid{0xeaf3a2da, 0xecf4, 0x4d24, [8]byte{0xb6, 0x44, 0xb3, 0x4f, 0x68, 0x42, 0x02, 0x4b}}
	iidIDWriteTextRenderer  = guid{0xef8a8135, 0x5cc6, 0x45fe, [8]byte{0x88, 0x25, 0xc5, 0xa0, 0x72, 0x4e, 0xb8, 0x19}}
	iidIDWriteTextLayout1   = guid{0x9064d822, 0x80a7, 0x465c, [8]byte{0xa9, 0x86, 0xdf, 0x65, 0xf7, 0x8b, 0x8f, 0xeb}}
	iidIDWriteTextFormat1   = guid{0x5f174b49, 0x0d8b, 0x4cfb, [8]byte{0x8b, 0xca, 0xf1, 0xcc, 0xe9, 0xd0, 0x6c, 0x67}}
	iidIDWriteTextLayout4   = guid{0x05a9bf42, 0x223f, 0x4441, [8]byte{0xb5, 0xfb, 0x82, 0x63, 0x68, 0x5f, 0x55, 0xe9}}
)

// Vtable indices, from the Windows SDK headers.
const (
	// IUnknown
	comQueryInterface = 0
	comAddRef         = 1
	comRelease        = 2

	// IDWriteFactory
	factoryGetSystemFontCollection  = 3
	factoryCreateRenderingParams    = 10
	factoryRegisterFontFileLoader   = 13
	factoryUnregisterFontFileLoader = 14
	factoryCreateTypography         = 16
	// IDWriteFactory2
	factory2GetSystemFontFallback = 26
	factory2CreateFallbackBuilder = 27
	fallbackAddMappings           = 4
	fallbackCreate                = 5
	format1SetFontFallback        = 34
	// IDWriteFactory3
	factory3CreateFontCollectionFromFontSet = 37
	// IDWriteFactory5
	factory5CreateFontSetBuilder         = 43
	factory5CreateInMemoryFontFileLoader = 44

	// IDWriteFontCollection
	collectionGetFontFamilyCount = 3
	collectionGetFontFamily      = 4
	collectionFindFamilyName     = 5
	collectionGetFontFromFace    = 6
	// IDWriteFontFamily
	familyGetFamilyNames       = 6
	familyGetFirstMatchingFont = 7
	// IDWriteFont
	fontGetFontFamily  = 3
	fontCreateFontFace = 13
	// IDWriteFont1
	font1IsMonospacedFont = 17
	// IDWriteFontFace
	faceGetSimulations        = 6
	faceGetMetrics            = 8
	faceGetDesignGlyphMetrics = 10
	faceGetGlyphIndices       = 11
	// IDWriteFontFace2
	face2IsColorFont = 30
	// IDWriteFontFace4
	face4GetGlyphImageData     = 51
	face4ReleaseGlyphImageData = 52
	// IDWriteFontFace5
	face5GetFontAxisValueCount = 53
	face5GetFontAxisValues     = 54
	face5GetFontResource       = 56
	// IDWriteFontResource
	resourceGetFontAxisCount  = 5
	resourceGetFontAxisRanges = 7
	resourceCreateFontFace    = 13
	// IDWriteRenderingParams
	paramsGetPixelGeometry = 6
	paramsGetRenderingMode = 7
	// IDWriteLocalizedStrings
	stringsGetCount            = 3
	stringsFindLocaleName      = 4
	stringsGetLocaleNameLength = 5
	stringsGetLocaleName       = 6
	stringsGetStringLength     = 7
	stringsGetString           = 8

	// IDWriteTextFormat, and IDWriteTextLayout which extends it
	formatSetTextAlignment     = 3
	formatSetWordWrapping      = 5
	formatSetReadingDirection  = 6
	layoutSetFontCollection    = 30
	layoutSetFontFamilyName    = 31
	layoutSetFontWeight        = 32
	layoutSetFontStyle         = 33
	layoutSetInlineObject      = 39
	layoutSetTypography        = 40
	layoutSetLocaleName        = 41
	layoutGetLineMetrics       = 59
	layoutGetClusterMetrics    = 62
	layoutHitTestTextPosition  = 65
	layout4SetFontAxisValues   = 84
	typographyAddFontFeature   = 3
	glyphsGetAlphaTextureBound = 3
	glyphsCreateAlphaTexture   = 4
	colorRunsMoveNext       = 3
	colorRunsGetCurrentRun  = 4
	colorRuns1GetCurrentRun = 5
	// IDWriteFontSetBuilder, and IDWriteFontSetBuilder1
	builderAddFontFaceReference = 3 // with properties
	builderCreateFontSet        = 6
	builderAddFontFile          = 7
	// IDWriteFontSet
	setGetFontCount         = 3
	setGetFontFaceReference = 4
	setGetPropertyValues    = 9 // of a font
	// IDWriteInMemoryFontFileLoader
	loaderCreateInMemoryFontFileReference = 4
)

// DirectWrite enumerations.
const (
	fontStyleNormal   = 0
	fontStyleItalic   = 2
	fontStretchNormal = 5

	// DWRITE_FONT_PROPERTY_ID: the family names, and the last property.
	propertyWWSFamilyName         = 1
	propertyTypographicFamilyName = 2
	propertyWin32FamilyName       = 5
	propertyTypographicFaceName   = 13

	wordWrappingWrap      = 0
	wordWrappingNoWrap    = 1
	wordWrappingWholeWord = 3

	readingDirectionRTL   = 1
	textAlignmentTrailing = 1

	renderingModeAliased          = 1
	renderingModeGDIClassic       = 2
	renderingModeGDINatural       = 3
	renderingModeNatural          = 4
	renderingModeNaturalSymmetric = 5
	renderingModeOutline          = 6
	renderingModeDownsampled      = 7 // DWRITE_RENDERING_MODE1_NATURAL_SYMMETRIC_DOWNSAMPLED
	measuringModeNatural          = 0
	gridFitModeDefault            = 0
	antialiasModeClearType        = 0
	antialiasModeGrayscale        = 1
	outlineThresholdAntialiased   = 0
	outlineThresholdAliased       = 1
	textureAliased1x1             = 0
	textureClearType3x1           = 1
	pixelGeometryFlat             = 0
	pixelGeometryBGR              = 2

	spiGetFontSmoothing      = 0x004A
	spiGetFontSmoothingType  = 0x200A
	feFontSmoothingClearType = 2

	errNoColor                     = 0x8898500C
	errNotSufficientBuffer         = 0x8007007A
	errNoInterface                 = 0x80004002
	factoryTypeShared              = 0
	paletteIndexForeground         = 0xFFFF
	maxLayoutHeight        float32 = 1 << 24

	// DWRITE_GLYPH_IMAGE_FORMATS flags for IDWriteFactory4::TranslateColorGlyphRun.
	glyphImageFormatNone              = 0x00000000
	glyphImageFormatTrueType          = 0x00000001
	glyphImageFormatCFF               = 0x00000002
	glyphImageFormatCOLR              = 0x00000004
	glyphImageFormatSVG               = 0x00000008
	glyphImageFormatPNG               = 0x00000010
	glyphImageFormatJPEG              = 0x00000020
	glyphImageFormatTIFF              = 0x00000040
	glyphImageFormatPremultipliedBGRA = 0x00000080

	// dwGlyphMissing marks a non-whitespace .notdef (glyph 0) so dwrite.glyph
	// can draw a consistent tofu box if the font's own .notdef has no ink.
	dwGlyphMissing uint32 = 0x10000000
)

// DirectWrite structs.
type (
	dwGlyphRun struct {
		fontFace      uintptr
		fontEmSize    float32
		glyphCount    uint32
		glyphIndices  *uint16
		glyphAdvances *float32
		glyphOffsets  *dwGlyphOffset
		isSideways    int32
		bidiLevel     uint32
	}
	dwGlyphOffset struct {
		advanceOffset, ascenderOffset float32
	}
	dwGlyphRunDescription struct {
		localeName   *uint16
		text         *uint16
		textLength   uint32
		clusterMap   *uint16
		textPosition uint32
	}
	dwColorGlyphRun struct {
		glyphRun                         dwGlyphRun
		glyphRunDescription              uintptr
		baselineOriginX, baselineOriginY float32
		runColor                         [4]float32
		paletteIndex                     uint16
	}
	dwColorGlyphRun1 struct {
		dwColorGlyphRun
		glyphImageFormat uint32
		measuringMode    uint32
	}
	dwGlyphImageData struct {
		imageData              uintptr
		imageDataSize          uint32
		uniqueDataId           uint32
		pixelsPerEm            uint32
		pixelWidth             uint32
		pixelHeight            uint32
		horizontalLeftOriginX  int32
		horizontalLeftOriginY  int32
		horizontalRightOriginX int32
		horizontalRightOriginY int32
		verticalTopOriginX     int32
		verticalTopOriginY     int32
		verticalBottomOriginX  int32
		verticalBottomOriginY  int32
	}
	dwLineMetrics struct {
		length, trailingWhitespaceLength, newlineLength uint32
		height, baseline                                float32
		isTrimmed                                       int32
	}
	// DWRITE_CLUSTER_METRICS, its flags canWrapLineAfter, isWhitespace,
	// isNewline, isSoftHyphen and isRightToLeft from the lowest bit.
	dwClusterMetrics struct {
		width  float32
		length uint16
		flags  uint16
	}
	dwHitTestMetrics struct {
		textPosition, length     uint32
		left, top, width, height float32
		bidiLevel                uint32
		isText, isTrimmed        int32
	}
	dwFontMetrics struct {
		designUnitsPerEm, ascent, descent uint16
		lineGap                           int16
		capHeight, xHeight                uint16
		underlinePosition                 int16
		underlineThickness                uint16
		strikethroughPosition             int16
		strikethroughThickness            uint16
	}
	dwGlyphMetrics struct {
		leftSideBearing                    int32
		advanceWidth                       uint32
		rightSideBearing, topSideBearing   int32
		advanceHeight                      uint32
		bottomSideBearing, verticalOriginY int32
	}
	dwRect         struct{ left, top, right, bottom int32 }
	dwFontProperty struct {
		id            uint32
		value, locale *uint16
	}
)

// ptr converts an address from DirectWrite to a pointer.
func ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

func vtable(obj uintptr, i int) uintptr {
	return *(*uintptr)(unsafe.Add(ptr(*(*uintptr)(ptr(obj))), i*int(unsafe.Sizeof(uintptr(0)))))
}

// call calls method i of COM object obj. Pointers converted to uintptr in
// the call stay valid until it returns (go:uintptrescapes).
//
//go:uintptrescapes
func call(obj uintptr, i int, args ...uintptr) uintptr {
	var a [16]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(vtable(obj, i), a[:n+1]...)
	return r
}

// Float-arg / float-return DirectWrite COM methods generated by c0.
//
//c0:com noreenter
var (
	//c0:slot 15
	dwCreateTextFormat func(this uintptr, family *uint16, coll uintptr, weight, style, stretch uintptr, size float32, locale *uint16, out *uintptr) uintptr
	//c0:slot 18
	dwCreateTextLayout func(this uintptr, text *uint16, n uint32, format uintptr, width, height float32, out *uintptr) uintptr
	//c0:slot 23
	dwCreateGlyphRunAnalysis func(this uintptr, run *dwGlyphRun, pixelsPerDip float32, transform, rendering, measuring uintptr, x, y float32, out *uintptr) uintptr
	//c0:slot 28
	dwTranslateColorGlyphRun func(this uintptr, x, y float32, run *dwGlyphRun, desc, measuring, transform, palette uintptr, out *uintptr) uintptr
	//c0:slot 40
	dwFactory4TranslateColorGlyphRun func(this uintptr, origin dwPoint2F, run *dwGlyphRun, desc, formats, measuring, transform, palette uintptr, out *uintptr) uintptr
	//c0:slot 14 reenter
	dwFaceGetGlyphRunOutline func(this uintptr, emSize float32, glyphIndices *uint16, glyphAdvances *float32, glyphOffsets *dwGlyphOffset, glyphCount uint32, isSideways, isRightToLeft int32, sink uintptr) uintptr
	//c0:slot 30
	dwFactory2CreateGlyphRunAnalysis func(this uintptr, run *dwGlyphRun, transform, rendering, measuring, gridFit, antialias uintptr, x, y float32, out *uintptr) uintptr
	//c0:slot 31
	dwFactory3CreateGlyphRunAnalysis func(this uintptr, run *dwGlyphRun, transform, rendering, measuring, gridFit, antialias uintptr, x, y float32, out *uintptr) uintptr
	//c0:slot 3
	dwFallbackAddMapping func(this uintptr, ranges *[2]uint32, nRanges uint32, names **uint16, nNames uint32, coll uintptr, locale, base *uint16, scale float32) uintptr
	//c0:slot 3
	dwParamsGetGamma func(this uintptr) float32
	//c0:slot 4
	dwParamsGetEnhancedContrast func(this uintptr) float32
	//c0:slot 5
	dwParamsGetClearTypeLevel func(this uintptr) float32
	//c0:slot 8
	dwParams1GetGrayscaleEnhancedContrast func(this uintptr) float32
	//c0:slot 34
	dwFace2GetRecMode func(this uintptr, size, dpiX, dpiY float32, transform uintptr, sideways int32, threshold, measuring, params uintptr, mode, gridFit *uint32) uintptr
	//c0:slot 44
	dwFace3GetRecMode func(this uintptr, size, dpiX, dpiY float32, transform uintptr, sideways int32, threshold, measuring, params uintptr, mode, gridFit *uint32) uintptr
	//c0:slot 8
	dwFormatSetIncrementalTab func(this uintptr, stop float32) uintptr
	//c0:slot 35
	dwLayoutSetFontSize func(this uintptr, size float32, r uintptr) uintptr
	//c0:slot 58 reenter
	dwLayoutDraw func(this, context, renderer uintptr, x, y float32) uintptr
	//c0:slot 69
	dwLayout1SetCharacterSpacing func(this uintptr, leading, trailing, minAdvance float32, r uintptr) uintptr
)

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func release(obj uintptr) {
	if obj != 0 {
		call(obj, comRelease)
	}
}

func queryInterface(obj uintptr, iid *guid) uintptr {
	var out uintptr
	if failed(call(obj, comQueryInterface, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) {
		return 0
	}
	return out
}

func utf16z(s string) []uint16 {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return []uint16{0}
	}
	return u
}

// dwGeneric are the families the generic families stand for, best first.
var dwGeneric = map[string][]string{
	"system-ui":  {"Segoe UI Variable Text", "Segoe UI", "Microsoft YaHei UI", "Yu Gothic UI", "Malgun Gothic", "Tahoma", "Arial"},
	"sans-serif": {"Segoe UI", "Microsoft YaHei UI", "Yu Gothic UI", "Malgun Gothic", "Arial"},
	"serif":      {"Times New Roman", "Cambria", "Georgia", "SimSun", "NSimSun", "PMingLiU", "Yu Mincho", "Batang"},
	"monospace":  {"Cascadia Mono", "Consolas", "Courier New"},
}

type dwrite struct {
	shapeScratch
	nativeFonts
	factory  uintptr // IDWriteFactory
	factory2 uintptr // IDWriteFactory2, from Windows 8.1
	factory3 uintptr // IDWriteFactory3, from Windows 10
	factory4 uintptr // IDWriteFactory4, from Windows 10 1607
	factory5 uintptr // IDWriteFactory5, from Windows 10 1703
	system   uintptr // the system font collection
	uiFamily string  // override for system-ui when set via SetUIFamily
	locale   []uint16
	// han is the locale of Han characters in no language that writes
	// them, which would otherwise take locale (userHanLanguage); nil when
	// they keep it. It is read the first time a text has such characters
	// (userHan), and hanRead says whether it was.
	han     []uint16
	hanRead bool

	exists  map[string]bool // whether the system has a family
	formats map[formatKey]uintptr
	// fallbacks are the font fallbacks of family lists, 0 for a list of
	// one family.
	fallbacks map[string]uintptr
	faces     map[faceKey]dwFace
	faceNames map[uintptr]string
	// fonts are the Fonts of faces at sizes, which hold a reference to
	// their face until they are unreachable (nativeFonts).
	fonts map[fontKey]*Font
	// numbers holds what text formats shape numbers into (shapeNumber).
	numbers map[formatKey]*numberFont
	// wholes are the texts wrapping lately, shaped into one line, wrapFonts
	// what wrapping them keeps for text formats (wrapWhole), textSeed seeds
	// the hashes of their keys, and frame counts the frames.
	wholes    map[wholeKey]*keptWhole
	wrapFonts map[formatKey]*wrapFont
	long      []*longEntry
	textSeed  maphash.Seed
	frame     uint64
	thin      map[uintptr]bool // whether a font face is too thin for antialiasing

	// The system's settings for text (settings): its rendering parameters,
	// the correction renderers apply, whether it smooths fonts with
	// ClearType, on a panel of blue, green and red subpixels, at what
	// level, and whether it does not smooth them.
	settingsOnce sync.Once
	params       uintptr // IDWriteRenderingParams
	text         textParams
	gamma        float32
	clearType    bool
	bgr          bool
	clearLevel   float32
	aliased      bool
	grayLUT         [shadesCount + 1][256]byte
	thinLUT         [shadesCount + 1][256]byte
	subpixelLUT     [shadesCount + 1][256]byte
	thinSubpixelLUT [shadesCount + 1][256]byte

	// The fonts the app registers, a collection of them, the family name
	// of each name they are registered under, and the names they are
	// listed under: the one the app gave, or their own.
	loader  uintptr
	app     []appFont
	custom  uintptr
	aliases map[string]string
	names   []string

	// firsts is room for the code unit starting the cluster of each glyph of
	// a run (run).
	firsts []uint32
}

// appFont is a font file the app registers: its own families, the
// families the app gave it, its own when it gave none, and its faces under
// the one it gave, when that is not its own.
type appFont struct {
	file  uintptr
	names []string
	gave  []string
	given []givenFace
}

// givenFace is a face of the app's fonts under a family the app gave it,
// which a font set holds apart from the face's own family (#1224).
type givenFace struct {
	ref   uintptr // IDWriteFontFaceReference
	props []fontProperty
}

type fontProperty struct {
	id            uint32
	value, locale string
}

type formatKey struct {
	list   string // the family list, whose others the fallback tries
	family string
	custom bool
	weight int
	italic bool
	size   float32
	lang   string // Style.Lang, "" for the user's locale
}

type faceKey struct {
	family string
	custom bool
	weight int
	italic bool
}

// dwFace is the face of a family that a weight and style match.
type dwFace struct {
	face uintptr
	// axis says the face is an instance of a variable font at the weight,
	// on its weight axis, which none of the family's named instances has:
	// DirectWrite matches weights against those (Segoe UI Variable's 500
	// draws its Semibold, 600), so the text it draws takes the weight as
	// the axis's value too (weightAxes, #2137).
	axis bool
}

type fontKey struct {
	face uintptr
	size float32
	text bool // a color face drawing in monochrome (emojiCluster)
	// cell marks a monochrome face drawing symbols in the wider cells of
	// a color face's (textGlyph), whose Font's data is a cellShifts.
	cell bool
}

func newDWrite() (*dwrite, error) {
	if err := procDWriteCreate.Find(); err != nil {
		return nil, err
	}
	e := &dwrite{
		exists:    map[string]bool{},
		formats:   map[formatKey]uintptr{},
		fallbacks: map[string]uintptr{},
		faces:     map[faceKey]dwFace{},
		faceNames: map[uintptr]string{},
		fonts:     map[fontKey]*Font{},
		numbers:   map[formatKey]*numberFont{},
		wholes:    map[wholeKey]*keptWhole{},
		wrapFonts: map[formatKey]*wrapFont{},
		textSeed:  maphash.MakeSeed(),
		thin:      map[uintptr]bool{},
		aliases:   map[string]string{},
	}
	hr, _, _ := procDWriteCreate.Call(factoryTypeShared, uintptr(unsafe.Pointer(&iidIDWriteFactory)), uintptr(unsafe.Pointer(&e.factory)))
	if failed(hr) || e.factory == 0 {
		return nil, fmt.Errorf("DWriteCreateFactory failed (HRESULT %#08x)", uint32(hr))
	}
	e.factory2 = queryInterface(e.factory, &iidIDWriteFactory2)
	e.factory3 = queryInterface(e.factory, &iidIDWriteFactory3)
	e.factory4 = queryInterface(e.factory, &iidIDWriteFactory4)
	e.factory5 = queryInterface(e.factory, &iidIDWriteFactory5)
	if hr := call(e.factory, factoryGetSystemFontCollection, uintptr(unsafe.Pointer(&e.system)), 0); failed(hr) {
		return nil, fmt.Errorf("IDWriteFactory::GetSystemFontCollection failed (HRESULT %#08x)", uint32(hr))
	}
	buf := make([]uint16, 85)
	if n, _, _ := procUserLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n > 0 {
		e.locale = buf[:n]
	} else {
		e.locale = utf16z("en-US")
	}
	return e, nil
}

// userHan returns the locale of Han characters in no language that writes
// them (han), reading it the first time: unless the user's locale writes
// them, the first language that does of the user's display languages, or
// else of the languages of their profile (#1479).
func (e *dwrite) userHan() []uint16 {
	if !e.hanRead {
		e.hanRead = true
		if han := resolveUserHanLanguage(syscall.UTF16ToString(e.locale), preferredLanguages, userProfileLanguages); han != "" {
			e.han = utf16z(han)
		}
	}
	return e.han
}

// userProfileLanguages returns the languages of the user's profile, in
// order: those of Settings > Time & language > Language & region, with or
// without their language pack, as GlobalizationPreferences.Languages and
// Get-WinUserLanguageList return them. Windows keeps them, from Windows 8,
// in the value Languages of HKCU\Control Panel\International\User Profile,
// which this reads: in microseconds, where the Windows Runtime's class
// takes milliseconds the first time and a COM apartment on the thread,
// and text is laid out on any. A Windows without the value has none.
func userProfileLanguages() []string {
	const (
		hkeyCurrentUser = 0x80000001
		rrfRtRegMultiSz = 0x00000020
		errorMoreData   = 234
	)
	key := utf16z(`Control Panel\International\User Profile`)
	name := utf16z("Languages")
	size := uint32(256)
	for range 3 {
		buf := make([]uint16, (size+1)/2)
		size = uint32(len(buf) * 2)
		r, _, _ := procRegGetValue.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(&key[0])), uintptr(unsafe.Pointer(&name[0])), rrfRtRegMultiSz, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
		switch r {
		case 0:
			return splitMultiString(buf[:min(int(size/2), len(buf))])
		case errorMoreData: // size is now the value's, which may grow again
		default:
			return nil
		}
	}
	return nil
}

// preferredLanguages returns the user's display languages, in order
// (GetUserPreferredUILanguages), as the backend reads them: those of the
// user's languages whose language pack is installed.
func preferredLanguages() []string {
	const muiLanguageName = 0x8
	var count, size uint32
	if ok, _, _ := procPreferredLangs.Call(muiLanguageName, uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&size))); ok == 0 || size == 0 {
		return nil
	}
	buf := make([]uint16, size)
	if ok, _, _ := procPreferredLangs.Call(muiLanguageName, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); ok == 0 {
		return nil
	}
	return splitMultiString(buf)
}
