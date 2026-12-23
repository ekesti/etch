package gpu

import (
	"image"
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

// DirtyStatus classifies the resolved main-framebuffer damage state for a frame.
type DirtyStatus uint8

const (
	// DirtyFull requires redrawing the entire framebuffer (e.g. no prior frame,
	// full-frame damage, merged area >= 55%, or a non-ExportOnly LayerOpExport).
	DirtyFull DirtyStatus = iota
	// DirtyPartial has one or more non-empty merged pixel rectangles to redraw.
	// When DirtyPartial is returned, len(pxOut) > 0 and len(dipOut) > 0.
	DirtyPartial
	// DirtyEmpty means sc.DirtyRects was provided, no non-ExportOnly export forces
	// a full redraw, and every dirty rect fell outside the framebuffer (or had
	// zero clamped pixel area). When BufferAge >= 1, the preserved main framebuffer
	// requires no clears or main-pass draws while ExportOnly passes still execute.
	DirtyEmpty
)

func expandDirtyRects(dipBuf []geom.RectF, x0, y0, x1, y1 float64) bool {
	if x1 <= x0 || y1 <= y0 {
		return false
	}
	changed := false
	for j := range dipBuf {
		dr := &dipBuf[j]
		if dr.X < x1 && dr.X+dr.W > x0 && dr.Y < y1 && dr.Y+dr.H > y0 && (x0 < dr.X || y0 < dr.Y || x1 > dr.X+dr.W || y1 > dr.Y+dr.H) {
			ux0, uy0, ux1, uy1 := min(dr.X, x0), min(dr.Y, y0), max(dr.X+dr.W, x1), max(dr.Y+dr.H, y1)
			*dr = geom.RectF{X: ux0, Y: uy0, W: ux1 - ux0, H: uy1 - uy0}
			changed = true
		}
	}
	return changed
}

// ResolveActiveDirtyRects expands sc.DirtyRects against sc.LayerOps and KindCustom
// items carrying CustomBindBackdrop (returning DirtyFull when a non-ExportOnly
// LayerOpExport forces a full-frame render), quantizes them into clamped physical
// pixel rectangles in [0, width) x [0, height), iteratively merges any overlapping
// pixel rectangles so partial-dirty passes never double-blend, and populates dipOut
// with the corresponding logical-space rectangles.
//
// Returns DirtyFull when sc.DirtyRects is empty, a non-ExportOnly export is present,
// or merged dirty area is >= 55% of the framebuffer; DirtyEmpty when sc.DirtyRects
// was non-empty but clamped to zero framebuffer pixels; and DirtyPartial otherwise.
// Both dipBuf and pxBuf are reused in place for zero steady-state allocations.
func ResolveActiveDirtyRects(
	sc *scene.GPUScene,
	vpW, vpH, scale float32,
	width, height int,
	dipBuf []geom.RectF,
	pxBuf []image.Rectangle,
) (dipOut []geom.RectF, pxOut []image.Rectangle, status DirtyStatus) {
	dipBuf = dipBuf[:0]
	pxBuf = pxBuf[:0]
	if sc == nil || len(sc.DirtyRects) == 0 || width <= 0 || height <= 0 {
		return dipBuf, pxBuf, DirtyFull
	}
	if scale <= 0 {
		scale = 1
	}
	for i := range sc.LayerOps {
		if sc.LayerOps[i].Kind == scene.LayerOpExport && !sc.LayerOps[i].ExportOnly {
			return dipBuf[:0], pxBuf, DirtyFull
		}
	}
	for _, dr := range sc.DirtyRects {
		if dr.W > 0 && dr.H > 0 {
			dipBuf = append(dipBuf, dr)
		}
	}
	if len(dipBuf) == 0 {
		return dipBuf[:0], pxBuf[:0], DirtyEmpty
	}
	hasCustomBackdrop := false
	for i := 1; i < len(sc.CustomBindings); i++ {
		if sc.CustomBindings[i].Flags&scene.CustomBindBackdrop != 0 {
			hasCustomBackdrop = true
			break
		}
	}
	maxPasses := len(sc.LayerOps)
	if hasCustomBackdrop {
		maxPasses += len(sc.Items)
	}
	for pass := 0; pass < maxPasses; pass++ {
		changed := false
		for _, op := range sc.LayerOps {
			if op.Bounds.W <= 0 || op.Bounds.H <= 0 || op.Kind == scene.LayerOpPop || op.Kind == scene.LayerOpMaskEnd || (op.Kind == scene.LayerOpExport && op.ExportOnly) {
				continue
			}
			pad := float64(op.EffectPad)
			if op.BlurRadius > 0 {
				pad = max(pad, math.Ceil(float64(op.BlurRadius)*3))
			}
			x0, y0 := max(op.Bounds.X-pad, 0), max(op.Bounds.Y-pad, 0)
			x1, y1 := min(op.Bounds.X+op.Bounds.W+pad, float64(vpW)), min(op.Bounds.Y+op.Bounds.H+pad, float64(vpH))
			if expandDirtyRects(dipBuf, x0, y0, x1, y1) {
				changed = true
			}
		}
		if hasCustomBackdrop {
			for i := range sc.Items {
				if kind, _, _ := scene.UnpackItemKind(sc.Items[i].Kind); kind != scene.KindCustom {
					continue
				}
				_, bindID := scene.ResolveCustomItem(sc, uint32(i))
				if int(bindID) == 0 || int(bindID) >= len(sc.CustomBindings) {
					continue
				}
				cb := sc.CustomBindings[bindID]
				if cb.Flags&scene.CustomBindBackdrop == 0 {
					continue
				}
				it := sc.Items[i]
				xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
				if int(xfIdx) >= len(sc.Transforms) {
					continue
				}
				sr, ok := scene.ProjectRectH(sc.Transforms[xfIdx], geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])})
				if !ok || sr.W <= 0 || sr.H <= 0 {
					continue
				}
				pad := 0.0
				if cb.BackdropBlur > 0 {
					pad = math.Ceil(float64(cb.BackdropBlur) * 3)
				}
				x0, y0 := max(sr.X-pad, 0), max(sr.Y-pad, 0)
				x1, y1 := min(sr.X+sr.W+pad, float64(vpW)), min(sr.Y+sr.H+pad, float64(vpH))
				if expandDirtyRects(dipBuf, x0, y0, x1, y1) {
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	for _, dr := range dipBuf {
		px0 := max(int(math.Floor(dr.X*float64(scale))), 0)
		py0 := max(int(math.Floor(dr.Y*float64(scale))), 0)
		px1 := min(int(math.Ceil((dr.X+dr.W)*float64(scale))), width)
		py1 := min(int(math.Ceil((dr.Y+dr.H)*float64(scale))), height)
		if px1 > px0 && py1 > py0 {
			pxBuf = append(pxBuf, image.Rect(px0, py0, px1, py1))
		}
	}
	if len(pxBuf) == 0 {
		return dipBuf[:0], pxBuf[:0], DirtyEmpty
	}
	// Iteratively merge any overlapping pixel rects so partial-dirty scissor passes never double-blend.
	for merged := true; merged; {
		merged = false
		for i := 0; i < len(pxBuf); i++ {
			for j := i + 1; j < len(pxBuf); {
				if pxBuf[i].Overlaps(pxBuf[j]) {
					last := len(pxBuf) - 1
					pxBuf[i], pxBuf[j], pxBuf, merged = pxBuf[i].Union(pxBuf[j]), pxBuf[last], pxBuf[:last], true
				} else {
					j++
				}
			}
		}
	}
	invScale := 1.0 / float64(scale)
	dipBuf = dipBuf[:0]
	var areaPx int64
	for _, rc := range pxBuf {
		wPx, hPx := rc.Dx(), rc.Dy()
		areaPx += int64(wPx) * int64(hPx)
		dipBuf = append(dipBuf, geom.RectF{X: float64(rc.Min.X) * invScale, Y: float64(rc.Min.Y) * invScale, W: float64(wPx) * invScale, H: float64(hPx) * invScale})
	}
	if float64(areaPx) >= float64(width)*float64(height)*0.55 {
		return dipBuf[:0], pxBuf[:0], DirtyFull
	}
	return dipBuf, pxBuf, DirtyPartial
}

// PackDirtyRectsF32 packs logical dirty rectangles into float32 [x, y, w, h] tuples for GPU upload.
func PackDirtyRectsF32(dst [][4]float32, rects []geom.RectF) [][4]float32 {
	dst = dst[:0]
	for _, dr := range rects {
		dst = append(dst, [4]float32{float32(dr.X), float32(dr.Y), float32(dr.W), float32(dr.H)})
	}
	return dst
}
