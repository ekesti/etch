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

var (
	linuxPathMu   sync.Mutex
	linuxPathOnce sync.Once
	linuxPathLib  struct {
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
		if !bind(&linuxPathLib.cairoGlyphPath, "cairo_glyph_path") ||
			!bind(&linuxPathLib.cairoCopyPath, "cairo_copy_path") ||
			!bind(&linuxPathLib.cairoPathDestroy, "cairo_path_destroy") {
			linuxPathLib.cairoGlyphPath = nil
			linuxPathLib.cairoCopyPath = nil
			linuxPathLib.cairoPathDestroy = nil
		}
	})
	return linuxPathLib.cairoGlyphPath != nil &&
		linuxPathLib.cairoCopyPath != nil &&
		linuxPathLib.cairoPathDestroy != nil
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
func glyphPath(f *Font, id uint32) []PathSeg {
	if f == nil || f.native == 0 || f.Size <= 0 || f.isColor() {
		return nil
	}
	defer runtime.KeepAlive(f)
	if id == pangoGlyphEmpty || id&pangoGlyphUnknow != 0 {
		return nil
	}
	l := &pangoLib
	if l.fontGetScaledFont == nil || l.cairoImageSurfaceCreate == nil ||
		l.cairoCreate == nil || l.cairoDestroy == nil ||
		l.cairoSurfaceDestroy == nil || l.symCairoSetScaledFont == 0 {
		return nil
	}
	if !loadLinuxOutlineSyms() {
		return nil
	}

	linuxPathMu.Lock()
	defer linuxPathMu.Unlock()

	src := l.fontGetScaledFont(f.native)
	if src == 0 {
		return nil
	}

	// Build an unhinted 1x DIP scaled font from src so vector outlines match
	// CoreText/DirectWrite unhinted DIP geometry across arbitrary GPU scales.
	sf := src
	var ownedSF uintptr
	if l.cairoScaledFontFace != nil && l.cairoScaledFontMatrix != nil &&
		l.cairoFontOptionsCreate != nil && l.cairoFontOptionsDestroy != nil &&
		l.cairoFontOptionsHintStyle != nil && l.cairoFontOptionsHintMets != nil &&
		l.cairoScaledFontCreate != nil && l.cairoScaledFontStatus != nil &&
		l.cairoScaledFontDestroy != nil {
		if face := l.cairoScaledFontFace(src); face != 0 {
			var m cairoMatrix
			l.cairoScaledFontMatrix(src, &m)
			identity := cairoMatrix{xx: 1, yy: 1}
			opts := l.cairoFontOptionsCreate()
			l.cairoFontOptionsHintStyle(opts, cairoHintStyleNone)
			l.cairoFontOptionsHintMets(opts, cairoHintMetricsOff)
			cand := l.cairoScaledFontCreate(face, &m, &identity, opts)
			l.cairoFontOptionsDestroy(opts)
			if cand != 0 {
				if l.cairoScaledFontStatus(cand) == cairoStatusSuccess {
					sf = cand
					ownedSF = cand
				} else {
					l.cairoScaledFontDestroy(cand)
				}
			}
		}
	}
	if ownedSF != 0 {
		defer l.cairoScaledFontDestroy(ownedSF)
	}

	surf := l.cairoImageSurfaceCreate(cairoFormatA8, 1, 1)
	if surf == 0 {
		return nil
	}
	defer l.cairoSurfaceDestroy(surf)

	cr := l.cairoCreate(surf)
	if cr == 0 {
		return nil
	}
	defer l.cairoDestroy(cr)

	pangoCall2(l.symCairoSetScaledFont, cr, sf)
	g := cairoGlyph{index: uint64(id), x: 0, y: 0}
	linuxPathLib.cairoGlyphPath(cr, &g, 1)

	path := linuxPathLib.cairoCopyPath(cr)
	if path == nil {
		return nil
	}
	defer linuxPathLib.cairoPathDestroy(path)

	if path.status != cairoStatusSuccess || path.data == nil || path.numData <= 0 {
		return nil
	}
	return parseCairoPathData(unsafe.Slice(path.data, int(path.numData)))
}
