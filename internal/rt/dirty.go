package rt

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

const (
	dirtyRingLen     = 4
	maxDirtyRects    = 4
	dirtyMergePadDIP = 16.0
)

type dirtySlot struct {
	rects [maxDirtyRects]geom.RectF
	count int
	full  bool
}

// DirtyGrid tracks up to 4 disjoint per-frame damage rects across physical swapchain BufferAge.
// Zero heap allocations per frame.
type DirtyGrid struct {
	slots      [dirtyRingLen]dirtySlot
	ringCursor int
	pending    dirtySlot
	vpW, vpH   float32
}

// MarkFull marks the entire viewport dirty for the current frame.
func (g *DirtyGrid) MarkFull() { g.pending.full = true }

// Invalidate marks the entire viewport and all swapchain history slots dirty.
func (g *DirtyGrid) Invalidate() {
	g.pending = dirtySlot{full: true}
	for i := range g.slots {
		g.slots[i] = dirtySlot{full: true}
	}
}

// Resize invalidates prior damage history when viewport dimensions change.
func (g *DirtyGrid) Resize(w, h float32) {
	if w != g.vpW || h != g.vpH {
		g.vpW, g.vpH = w, h
		g.Invalidate()
	}
}

func addDisjointRect(s *dirtySlot, cr geom.RectF, vpArea float64) {
	if s.full || cr.W <= 0 || cr.H <= 0 {
		return
	}
	for {
		for i := 0; i < s.count; i++ {
			a := s.rects[i]
			if a.X-dirtyMergePadDIP <= cr.X+cr.W && cr.X-dirtyMergePadDIP <= a.X+a.W && a.Y-dirtyMergePadDIP <= cr.Y+cr.H && cr.Y-dirtyMergePadDIP <= a.Y+a.H {
				cr = unionRectF(a, cr)
				s.count--
				s.rects[i], s.rects[s.count] = s.rects[s.count], geom.RectF{}
				i = -1
			}
		}
		if s.count < maxDirtyRects {
			s.rects[s.count] = cr
			s.count++
			break
		}
		var all [maxDirtyRects + 1]geom.RectF
		copy(all[:maxDirtyRects], s.rects[:])
		all[maxDirtyRects] = cr
		bestI, bestJ, bestCost := 0, 1, 1e30
		for i := 0; i < len(all); i++ {
			for j := i + 1; j < len(all); j++ {
				u := unionRectF(all[i], all[j])
				if cost := u.W*u.H - all[i].W*all[i].H - all[j].W*all[j].H; cost < bestCost {
					bestCost, bestI, bestJ = cost, i, j
				}
			}
		}
		cr = unionRectF(all[bestI], all[bestJ])
		s.count = 0
		for k := 0; k < len(all); k++ {
			if k != bestI && k != bestJ {
				s.rects[s.count] = all[k]
				s.count++
			}
		}
		s.rects[s.count] = geom.RectF{}
	}
	var sum float64
	for i := 0; i < s.count && vpArea > 0; i++ {
		sum += s.rects[i].W * s.rects[i].H
	}
	if vpArea > 0 && sum/vpArea >= 0.55 {
		s.full, s.count = true, 0
	}
}

// MarkRect marks 1px-inflated viewport-clamped damage into up to 4 disjoint rects.
func (g *DirtyGrid) MarkRect(r geom.RectF) {
	if g.pending.full || !(r.W > 0 && r.H > 0) || !(g.vpW > 0 && g.vpH > 0) ||
		math.IsNaN(r.X+r.Y+r.W+r.H) || math.IsInf(r.X, 0) || math.IsInf(r.Y, 0) || math.IsInf(r.W, 0) || math.IsInf(r.H, 0) {
		return
	}
	rx0, ry0 := max(r.X-1, 0), max(r.Y-1, 0)
	rx1, ry1 := min(r.X+r.W+1, float64(g.vpW)), min(r.Y+r.H+1, float64(g.vpH))
	if !(rx1 > rx0 && ry1 > ry0) {
		return
	}
	addDisjointRect(&g.pending, geom.RectF{X: rx0, Y: ry0, W: rx1 - rx0, H: ry1 - ry0}, float64(g.vpW)*float64(g.vpH))
}

// Resolve computes up to 4 disjoint dirty rects for bufferAge without committing pending damage.
// Call Commit() once rendering actually acquires a target surface.
func (g *DirtyGrid) Resolve(bufferAge uint32, dst []geom.RectF) (rects []geom.RectF, areaFrac float32, full bool) {
	dst = dst[:0]
	if g.vpW <= 0 || g.vpH <= 0 || bufferAge == 0 || bufferAge > dirtyRingLen {
		return dst, 1.0, true
	}

	vpArea := float64(g.vpW) * float64(g.vpH)
	out := g.pending
	if out.full {
		return dst, 1.0, true
	}
	for age := uint32(1); age < bufferAge; age++ {
		sl := &g.slots[(g.ringCursor-int(age-1)+dirtyRingLen*2)%dirtyRingLen]
		if sl.full {
			return dst, 1.0, true
		}
		for i := 0; i < sl.count; i++ {
			addDisjointRect(&out, sl.rects[i], vpArea)
			if out.full {
				return dst, 1.0, true
			}
		}
	}
	if out.count == 0 {
		return dst, 0, false
	}
	var sum float64
	for i := 0; i < out.count; i++ {
		dst = append(dst, out.rects[i])
		sum += out.rects[i].W * out.rects[i].H
	}
	return dst, float32(sum / vpArea), false
}

// Commit advances pending damage into the ring history after a successful render.
func (g *DirtyGrid) Commit() {
	g.ringCursor = (g.ringCursor + 1) % dirtyRingLen
	g.slots[g.ringCursor] = g.pending
	g.pending = dirtySlot{}
}

// CommitAndResolve commits current-frame damage into the history ring and resolves
// up to 4 disjoint rects required for a physical surface of bufferAge (0 allocs).
func (g *DirtyGrid) CommitAndResolve(bufferAge uint32, dst []geom.RectF) (rects []geom.RectF, areaFrac float32, full bool) {
	rects, areaFrac, full = g.Resolve(bufferAge, dst)
	g.Commit()
	return rects, areaFrac, full
}

// SelectSceneCullMode selects CPU_DrawList vs GPU_Cull based on hardware Caps and dirty area.
func SelectSceneCullMode(caps gpu.Caps, sc *scene.GPUScene, areaFrac float32, hasActivePan bool) scene.CullMode {
	if sc == nil {
		return scene.CullCPU
	}
	cfg := scene.DefaultIMRThresholds()
	if caps.MemorylessStencil {
		cfg = scene.DefaultTBDRThresholds()
	}
	n := len(sc.Items)
	estVisible := int(float32(n) * max(areaFrac, 0.01))
	return scene.SelectCullMode(n, estVisible, areaFrac, hasActivePan, cfg)
}
