//go:build linux && !android && (amd64 || arm64)

package text

import (
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cairoFormatA8      int32 = 2
	cairoPathMoveTo    int32 = 0
	cairoPathLineTo    int32 = 1
	cairoPathCurveTo   int32 = 2
	cairoPathClosePath int32 = 3
)

// cairoPath mirrors Cairo's C cairo_path_t on 64-bit Linux (LP64: 24 bytes,
// with 4 bytes of alignment padding between status and data).
type cairoPath struct {
	_       structs.HostLayout
	status  int32
	data    *cairoPathData
	numData int32
}

// cairoPathData mirrors Cairo's 16-byte cairo_path_data_t union. Each path
// command begins with a cairoPathHeader element followed by (length-1) points.
type cairoPathData struct {
	_    structs.HostLayout
	x, y float64
}

type cairoPathHeader struct {
	_        structs.HostLayout
	dataType int32
	length   int32
}

// pangoOutlineFont holds an independent unhinted 1x cairo_scaled_font_t
// created from a duplicated FcPattern inside pangoEngine.fontOf (while s.mu
// is held) so outline_linux.go never touches PangoFont or acquires s.mu
// (avoiding self-deadlock when UI callers invoke GlyphPath under textbridge.Lock).
type pangoOutlineFont struct {
	scaledFont uintptr
}

var (
	linuxPathMu     sync.Mutex
	linuxPathOnce   sync.Once
	linuxPathSurf   uintptr
	linuxPathCR     uintptr
	linuxPathLastSF uintptr
	linuxPathLib    struct {
		cairoNewPath     func(cr uintptr)
		cairoGlyphPath   func(cr uintptr, glyphs *cairoGlyph, numGlyphs int32)
		cairoCopyPath    func(cr uintptr) *cairoPath
		cairoPathDestroy func(path *cairoPath)
	}
)

func loadLinuxOutlineSyms() bool {
	linuxPathOnce.Do(func() {
		cairo, err := purego.Dlopen("libcairo.so.2", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil || cairo == 0 {
			return
		}
		bind := func(fn any, name string) bool {
			p, err := purego.Dlsym(cairo, name)
			if err != nil || p == 0 {
				return false
			}
			purego.RegisterFunc(fn, p)
			return true
		}
		if !bind(&linuxPathLib.cairoNewPath, "cairo_new_path") ||
			!bind(&linuxPathLib.cairoGlyphPath, "cairo_glyph_path") ||
			!bind(&linuxPathLib.cairoCopyPath, "cairo_copy_path") ||
			!bind(&linuxPathLib.cairoPathDestroy, "cairo_path_destroy") {
			linuxPathLib.cairoNewPath = nil
			linuxPathLib.cairoGlyphPath = nil
			linuxPathLib.cairoCopyPath = nil
			linuxPathLib.cairoPathDestroy = nil
		}
	})
	return linuxPathLib.cairoNewPath != nil &&
		linuxPathLib.cairoGlyphPath != nil &&
		linuxPathLib.cairoCopyPath != nil &&
		linuxPathLib.cairoPathDestroy != nil
}

// createOutlineScaledFont builds an independent unhinted 1x DIP
// cairo_scaled_font_t from a duplicated FcPattern while s.mu is held.
func createOutlineScaledFont(font, src uintptr) uintptr {
	l := &pangoLib
	if font == 0 || src == 0 ||
		l.cairoScaledFontMatrix == nil ||
		l.cairoFontOptionsCreate == nil || l.cairoFontOptionsDestroy == nil ||
		l.cairoFontOptionsHintStyle == nil || l.cairoFontOptionsHintMets == nil ||
		l.cairoScaledFontCreate == nil || l.cairoScaledFontStatus == nil ||
		l.cairoScaledFontDestroy == nil {
		return 0
	}
	var m cairoMatrix
	l.cairoScaledFontMatrix(src, &m)
	var face uintptr
	ownFace := false
	if l.gObjectGetPointer != nil && l.fcPatternDuplicate != nil && l.fcPatternDestroy != nil &&
		l.cairoFontFaceFromPattern != nil && l.cairoFontFaceDestroy != nil {
		var original uintptr
		l.gObjectGetPointer(font, "pattern", &original, 0)
		if original != 0 {
			if pat := l.fcPatternDuplicate(original); pat != 0 {
				face = l.cairoFontFaceFromPattern(pat)
				l.fcPatternDestroy(pat)
				ownFace = face != 0
			}
		}
	}
	if face == 0 && l.cairoScaledFontFace != nil {
		face = l.cairoScaledFontFace(src)
	}
	if face == 0 {
		return 0
	}
	if ownFace {
		defer l.cairoFontFaceDestroy(face)
	}
	identity := cairoMatrix{xx: 1, yy: 1}
	opts := l.cairoFontOptionsCreate()
	if opts == 0 {
		return 0
	}
	l.cairoFontOptionsHintStyle(opts, cairoHintStyleNone)
	l.cairoFontOptionsHintMets(opts, cairoHintMetricsOff)
	sf := l.cairoScaledFontCreate(face, &m, &identity, opts)
	l.cairoFontOptionsDestroy(opts)
	if sf == 0 {
		return 0
	}
	if l.cairoScaledFontStatus(sf) != cairoStatusSuccess {
		l.cairoScaledFontDestroy(sf)
		return 0
	}
	return sf
}

func destroyPangoOutlineFont(sf uintptr) {
	if sf == 0 {
		return
	}
	linuxPathMu.Lock()
	if linuxPathLastSF == sf {
		linuxPathLastSF = 0
	}
	if pangoLib.cairoScaledFontDestroy != nil {
		pangoLib.cairoScaledFontDestroy(sf)
	}
	linuxPathMu.Unlock()
}

// parseCairoPathData converts Cairo's y-down DIP path data array into y-up DIP
// PathSeg segments (matching outline_darwin.go and outline_windows.go).
func parseCairoPathData(data []cairoPathData) []PathSeg {
	n := len(data)
	if n == 0 {
		return nil
	}
	var segs []PathSeg
	for i := 0; i < n; {
		hdr := (*cairoPathHeader)(unsafe.Pointer(&data[i]))
		step := int(hdr.length)
		if step <= 0 || i+step > n {
			break
		}
		switch hdr.dataType {
		case cairoPathMoveTo:
			if step >= 2 {
				p := data[i+1]
				segs = append(segs, PathSeg{
					Op:  PathMove,
					Pts: [3][2]float32{{float32(p.x), float32(-p.y)}},
				})
			}
		case cairoPathLineTo:
			if step >= 2 {
				p := data[i+1]
				segs = append(segs, PathSeg{
					Op:  PathLine,
					Pts: [3][2]float32{{float32(p.x), float32(-p.y)}},
				})
			}
		case cairoPathCurveTo:
			if step >= 4 {
				p1, p2, p3 := data[i+1], data[i+2], data[i+3]
				segs = append(segs, PathSeg{
					Op: PathCubic,
					Pts: [3][2]float32{
						{float32(p1.x), float32(-p1.y)},
						{float32(p2.x), float32(-p2.y)},
						{float32(p3.x), float32(-p3.y)},
					},
				})
			}
		case cairoPathClosePath:
			segs = append(segs, PathSeg{Op: PathClose})
		}
		i += step
	}
	if len(segs) == 0 {
		return nil
	}
	return segs
}

// glyphPath extracts the vector outline of glyph id of f at f's DIP em size
// via Cairo's cairo_glyph_path, returning unhinted segments in DIPs with y up
// (matching outline_darwin.go and outline_windows.go). Color fonts return nil
// so callers use ColorGlyphBitmap / AtlasColor instead of monochrome silhouettes.
// It uses only the independent cairo_scaled_font_t pre-created in fontOf and
// serializes exclusively on linuxPathMu (never acquiring System.mu) so callers
// holding textbridge.Lock cannot self-deadlock (MT-01 / TXTPLAT-10).
func glyphPath(f *Font, id uint32) []PathSeg {
	if f == nil || f.native == 0 || f.Size <= 0 || f.isColor() {
		return nil
	}
	defer runtime.KeepAlive(f)
	of, ok := f.data.(*pangoOutlineFont)
	if !ok || of == nil || of.scaledFont == 0 {
		return nil
	}
	defer runtime.KeepAlive(of)
	if id == pangoGlyphEmpty || id&pangoGlyphUnknow != 0 {
		return nil
	}
	l := &pangoLib
	if l.cairoImageSurfaceCreate == nil ||
		l.cairoCreate == nil || l.cairoDestroy == nil ||
		l.cairoSurfaceDestroy == nil || l.symCairoSetScaledFont == 0 {
		return nil
	}
	if !loadLinuxOutlineSyms() {
		return nil
	}

	linuxPathMu.Lock()
	defer linuxPathMu.Unlock()

	if linuxPathCR == 0 {
		surf := l.cairoImageSurfaceCreate(cairoFormatA8, 1, 1)
		if surf == 0 {
			return nil
		}
		cr := l.cairoCreate(surf)
		if cr == 0 {
			l.cairoSurfaceDestroy(surf)
			return nil
		}
		linuxPathSurf = surf
		linuxPathCR = cr
		linuxPathLastSF = 0
	}

	sf := of.scaledFont
	if sf != linuxPathLastSF {
		pangoCall2(l.symCairoSetScaledFont, linuxPathCR, sf)
		linuxPathLastSF = sf
	}
	linuxPathLib.cairoNewPath(linuxPathCR)
	g := cairoGlyph{index: uint64(id), x: 0, y: 0}
	linuxPathLib.cairoGlyphPath(linuxPathCR, &g, 1)

	path := linuxPathLib.cairoCopyPath(linuxPathCR)
	linuxPathLib.cairoNewPath(linuxPathCR)
	if path == nil {
		return nil
	}
	defer linuxPathLib.cairoPathDestroy(path)

	if path.status != cairoStatusSuccess || path.data == nil || path.numData <= 0 {
		return nil
	}
	return parseCairoPathData(unsafe.Slice(path.data, int(path.numData)))
}
