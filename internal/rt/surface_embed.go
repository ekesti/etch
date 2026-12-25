package rt

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
)

// NativeViewPlacement mirrors driver.ViewPlacement for rt/uitest bridges
// without requiring ui/uitest to import internal/os/driver.
type NativeViewPlacement struct {
	View          input.EmbeddedView
	Frame, Clip   geom.RectF
	Width, Height float64
	Radii         [4]float64
	Opacity       float64
	Covers        []geom.RectF
}

type nativeViewTestHost struct {
	resolve   func(handle any) input.EmbeddedView
	place     func(views []NativeViewPlacement)
	setOpaque func(opaque bool)
}

// SetNativeViewTestHost attaches a synthetic embedded-view host to s for
// headless uitest verification without altering HasConn() or virtual clocks.
func (s *Surface) SetNativeViewTestHost(
	resolve func(handle any) input.EmbeddedView,
	place func(views []NativeViewPlacement),
	setOpaque func(opaque bool),
) {
	if s == nil {
		return
	}
	if resolve == nil && place == nil && setOpaque == nil {
		s.nvTestHost = nil
		return
	}
	s.nvTestHost = &nativeViewTestHost{
		resolve:   resolve,
		place:     place,
		setOpaque: setOpaque,
	}
}

// ResolveEmbeddedView resolves a host-managed native view handle (such as
// *etch.NativeView or a uitest mock) to its live input.EmbeddedView for this
// surface's connection, returning nil if unsupported, destroyed, or cross-window.
func (s *Surface) ResolveEmbeddedView(handle any) input.EmbeddedView {
	if s == nil || handle == nil {
		return nil
	}
	if s.nvTestHost != nil && s.nvTestHost.resolve != nil {
		if ev := s.nvTestHost.resolve(handle); ev != nil {
			return ev
		}
	}
	if c := s.connPtr.Load(); c != nil {
		if host.ResolveEmbeddedView != nil {
			if ev := host.ResolveEmbeddedView(handle, c); ev != nil {
				return ev
			}
		}
		if cev, ok := handle.(content.EmbeddedView); ok {
			if ev := cev.SurfaceView(c); ev != nil {
				return ev
			}
		}
	}
	if ev, ok := handle.(input.EmbeddedView); ok {
		return ev
	}
	return nil
}

func (s *Surface) resetNativeViewState() {
	if s == nil {
		return
	}
	clear(s.placedScratch)
	s.placedScratch = s.placedScratch[:0]
	s.placedCoversScratch = s.placedCoversScratch[:0]
	s.placedCoverSpans = s.placedCoverSpans[:0]
	s.placedInertFlags = s.placedInertFlags[:0]
	clear(s.lastPlaced)
	s.lastPlaced = s.lastPlaced[:0]
	s.lastPlacedCovers = s.lastPlacedCovers[:0]
	clear(s.nvTestScratch)
	s.nvTestScratch = s.nvTestScratch[:0]
	s.placedInit = false
	s.hadPlacedViews = false
	s.hasLastOpaque = false
	s.hasLastBg = false
}

func intersectRectF(a, b geom.RectF) geom.RectF {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return geom.RectF{X: x0, Y: y0}
	}
	return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func snapRectDIP(r geom.RectF, scale float64) geom.RectF {
	if scale <= 0 {
		scale = 1
	}
	x0 := math.Round(r.X * scale)
	y0 := math.Round(r.Y * scale)
	x1 := math.Round((r.X + r.W) * scale)
	y1 := math.Round((r.Y + r.H) * scale)
	return geom.RectF{X: x0 / scale, Y: y0 / scale, W: max((x1-x0)/scale, 0), H: max((y1-y0)/scale, 0)}
}

func rectContainsRectF(outer, inner geom.RectF) bool {
	return inner.X >= outer.X && inner.Y >= outer.Y &&
		inner.X+inner.W <= outer.X+outer.W && inner.Y+inner.H <= outer.Y+outer.H
}

func hitRegionIsInert(h *hit.Region) bool {
	return h.Flags&^(hit.FlagExplicitZ|hit.FlagModalExempt) == 0 &&
		!h.HasHandler && h.Cursor == 0 && h.ScrollChX == 0 && h.ScrollChY == 0 && h.CustomHit == nil
}

// resolveNativeViews projects all SceneMeta.NativeViews through live L1
// Transforms, Clips, LayerOps, and Hits into s.placedScratch without heap
// allocations once scratch buffers are warm.
func (s *Surface) resolveNativeViews() {
	clear(s.placedScratch)
	s.placedScratch = s.placedScratch[:0]
	s.placedCoversScratch = s.placedCoversScratch[:0]
	s.placedCoverSpans = s.placedCoverSpans[:0]
	s.placedInertFlags = s.placedInertFlags[:0]
	if s.curMeta == nil || len(s.curMeta.NativeViews) == 0 {
		return
	}
	vp := s.DIPViewport()
	if vp.W <= 0 || vp.H <= 0 {
		return
	}
	sc := float64(max(s.scale, 1))
	xfs := s.workScene.Transforms
	layerOps := s.workScene.LayerOps
	hits := s.curMeta.Hits

	for i := range s.curMeta.NativeViews {
		nv := &s.curMeta.NativeViews[i]
		if nv.View == nil || nv.ContentBox.W <= 0 || nv.ContentBox.H <= 0 {
			continue
		}
		upright := true
		sx, sy, tx, ty := 1.0, 1.0, 0.0, 0.0
		var frame geom.RectF
		var layoutW, layoutH float64
		if nv.XFIdx != 0 && int(nv.XFIdx) < len(xfs) {
			xf := xfs[nv.XFIdx]
			if xf.FrontFacing == 0 {
				continue
			}
			if xf.IsPersp == 0 && xf.H[0][1] == 0 && xf.H[1][0] == 0 && xf.H[0][0] > 0 && xf.H[1][1] > 0 {
				sx, sy = float64(xf.H[0][0]), float64(xf.H[1][1])
				tx, ty = float64(xf.H[0][3]), float64(xf.H[1][3])
			} else {
				upright = false
				proj, ok := scene.ProjectRectH(xf, nv.ContentBox)
				if !ok {
					continue
				}
				frame = snapRectDIP(proj, sc)
				layoutW, layoutH = frame.W, frame.H
			}
		}
		if upright {
			if math.Abs(sx-1) > 1e-5 || math.Abs(sy-1) > 1e-5 {
				page := snapRectDIP(nv.ContentBox, sc)
				frame = geom.RectF{
					X: sx*page.X + tx,
					Y: sy*page.Y + ty,
					W: sx * page.W,
					H: sy * page.H,
				}
				layoutW, layoutH = page.W, page.H
			} else {
				raw := geom.RectF{
					X: nv.ContentBox.X + tx,
					Y: nv.ContentBox.Y + ty,
					W: nv.ContentBox.W,
					H: nv.ContentBox.H,
				}
				frame = snapRectDIP(raw, sc)
				layoutW, layoutH = frame.W, frame.H
			}
		}
		clip := intersectRectF(frame, vp)
		if nv.ClipIdx >= 0 {
			if wc, ok := s.projectClipChain(nv.ClipIdx); ok {
				clip = intersectRectF(clip, wc)
			}
		}
		if frame.W <= 0 || frame.H <= 0 || clip.W <= 0 || clip.H <= 0 {
			continue
		}

		// Deduplicate repeated placements of the same EmbeddedView within a
		// single frame (e.g. Presence exit transition), preferring non-inert.
		dupIdx := -1
		for j := range s.placedScratch {
			if s.placedScratch[j].View == nv.View {
				dupIdx = j
				break
			}
		}
		if dupIdx >= 0 {
			if nv.Inert || !s.placedInertFlags[dupIdx] {
				continue
			}
			copy(s.placedScratch[dupIdx:], s.placedScratch[dupIdx+1:])
			s.placedScratch[len(s.placedScratch)-1] = driver.ViewPlacement{}
			s.placedScratch = s.placedScratch[:len(s.placedScratch)-1]
			copy(s.placedCoverSpans[dupIdx:], s.placedCoverSpans[dupIdx+1:])
			s.placedCoverSpans = s.placedCoverSpans[:len(s.placedCoverSpans)-1]
			copy(s.placedInertFlags[dupIdx:], s.placedInertFlags[dupIdx+1:])
			s.placedInertFlags = s.placedInertFlags[:len(s.placedInertFlags)-1]
		}

		var radii [4]float64
		if upright {
			for k := range 4 {
				if r := float64(nv.InnerRadii[k]); r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0) {
					radii[k] = r
				}
			}
		}

		opacity := float64(nv.StaticOpacity)
		for k := 0; k < int(nv.LayerOpCount); k++ {
			opIdx := nv.LayerOpIdx[k]
			if opIdx >= 0 && int(opIdx) < len(layerOps) {
				opacity *= float64(layerOps[opIdx].Opacity)
			}
		}
		if opacity < 0 || math.IsNaN(opacity) {
			opacity = 0
		} else if opacity > 1 {
			opacity = 1
		}

		covStart := len(s.placedCoversScratch)
		if nv.Inert {
			s.placedCoversScratch = append(s.placedCoversScratch, clip)
		} else {
			startHit := nv.HitEndIdx
			if startHit < 0 {
				startHit = 0
			}
			for hi := startHit; hi < len(hits); hi++ {
				h := &hits[hi]
				if h.NodeID == nv.NodeID || h.Flags&hit.FlagPassThrough != 0 || hitRegionIsInert(h) {
					continue
				}
				r := geom.RectF{
					X: h.Bounds.X - float64(h.HitSlop[3]),
					Y: h.Bounds.Y - float64(h.HitSlop[0]),
					W: h.Bounds.W + float64(h.HitSlop[1]+h.HitSlop[3]),
					H: h.Bounds.H + float64(h.HitSlop[0]+h.HitSlop[2]),
				}
				if r.W <= 0 || r.H <= 0 {
					continue
				}
				if h.XFIdx != 0 && int(h.XFIdx) < len(xfs) {
					if xfs[h.XFIdx].FrontFacing == 0 {
						continue
					}
					pr, ok := scene.ProjectRectH(xfs[h.XFIdx], r)
					if !ok {
						continue
					}
					r = pr
				}
				if h.ClipIdx >= 0 {
					if hc, ok := s.projectClipChain(h.ClipIdx); ok {
						r = intersectRectF(r, hc)
					}
				}
				r = intersectRectF(r, clip)
				if r.W <= 0 || r.H <= 0 {
					continue
				}
				subsumed := false
				for _, prev := range s.placedCoversScratch[covStart:] {
					if rectContainsRectF(prev, r) {
						subsumed = true
						break
					}
				}
				if subsumed {
					continue
				}
				s.placedCoversScratch = append(s.placedCoversScratch, r)
			}
		}
		covEnd := len(s.placedCoversScratch)

		s.placedScratch = append(s.placedScratch, driver.ViewPlacement{
			View:    nv.View,
			Frame:   frame,
			Clip:    clip,
			Width:   layoutW,
			Height:  layoutH,
			Radii:   radii,
			Opacity: opacity,
		})
		s.placedCoverSpans = append(s.placedCoverSpans, [2]int{covStart, covEnd})
		s.placedInertFlags = append(s.placedInertFlags, nv.Inert)
	}

	for i := range s.placedScratch {
		span := s.placedCoverSpans[i]
		if span[1] > span[0] {
			s.placedScratch[i].Covers = s.placedCoversScratch[span[0]:span[1]:span[1]]
		}
	}
}

func (s *Surface) wantSurfaceOpaque() bool {
	if s.curMeta == nil || !s.curMeta.Opaque || s.env.ShowsMaterial || len(s.placedScratch) > 0 {
		return false
	}
	return true
}

func (s *Surface) applySurfaceOpaque(opaque bool) {
	s.lastOpaque = opaque
	s.hasLastOpaque = true
	if c := s.connPtr.Load(); c != nil && c.Host != nil {
		c.Host.SetOpaque(opaque)
	}
	if s.nvTestHost != nil && s.nvTestHost.setOpaque != nil {
		s.nvTestHost.setOpaque(opaque)
	}
}

func (s *Surface) syncSurfaceOpaqueBeforeRender() {
	if s.curMeta == nil {
		return
	}
	if !s.wantSurfaceOpaque() && (!s.hasLastOpaque || s.lastOpaque) {
		s.applySurfaceOpaque(false)
	}
}

func (s *Surface) syncSurfaceOpaqueAfterPlace() {
	if s.curMeta == nil {
		return
	}
	if s.wantSurfaceOpaque() && (!s.hasLastOpaque || !s.lastOpaque) {
		s.applySurfaceOpaque(true)
	}
}

func (s *Surface) saveLastPlaced(src []driver.ViewPlacement) {
	prevLen := len(s.lastPlaced)
	s.lastPlaced = append(s.lastPlaced[:0], src...)
	if len(src) < prevLen {
		clear(s.lastPlaced[len(src):prevLen])
	}
	s.lastPlacedCovers = s.lastPlacedCovers[:0]
	for _, p := range src {
		s.lastPlacedCovers = append(s.lastPlacedCovers, p.Covers...)
	}
	off := 0
	for i := range s.lastPlaced {
		n := len(s.lastPlaced[i].Covers)
		if n > 0 {
			s.lastPlaced[i].Covers = s.lastPlacedCovers[off : off+n : off+n]
			off += n
		} else {
			s.lastPlaced[i].Covers = nil
		}
	}
}

func (s *Surface) callPlaceViews(views []driver.ViewPlacement) {
	if c := s.connPtr.Load(); c != nil && c.PlaceViews != nil {
		c.PlaceViews(views)
	}
	if s.nvTestHost != nil && s.nvTestHost.place != nil {
		if len(views) == 0 {
			clear(s.nvTestScratch)
			s.nvTestScratch = s.nvTestScratch[:0]
			s.nvTestHost.place(nil)
			return
		}
		prevLen := len(s.nvTestScratch)
		s.nvTestScratch = s.nvTestScratch[:0]
		for _, p := range views {
			s.nvTestScratch = append(s.nvTestScratch, NativeViewPlacement{
				View:    p.View,
				Frame:   p.Frame,
				Clip:    p.Clip,
				Width:   p.Width,
				Height:  p.Height,
				Radii:   p.Radii,
				Opacity: p.Opacity,
				Covers:  p.Covers,
			})
		}
		if len(s.nvTestScratch) < prevLen {
			clear(s.nvTestScratch[len(s.nvTestScratch):prevLen])
		}
		s.nvTestHost.place(s.nvTestScratch)
	}
}

func (s *Surface) syncPlacedViews() {
	if len(s.placedScratch) > 0 {
		if !s.placedInit || !driver.ViewPlacementsEqual(s.lastPlaced, s.placedScratch) {
			s.saveLastPlaced(s.placedScratch)
			s.placedInit = true
			s.hadPlacedViews = true
			s.callPlaceViews(s.placedScratch)
		}
		return
	}
	if s.hadPlacedViews {
		clear(s.lastPlaced)
		s.lastPlaced = s.lastPlaced[:0]
		s.lastPlacedCovers = s.lastPlacedCovers[:0]
		s.placedInit = true
		s.hadPlacedViews = false
		s.callPlaceViews(nil)
	}
}

func (s *Surface) snapshotNativeViewTargets() []NativeViewSnapshotTarget {
	if s == nil {
		return nil
	}
	src := s.lastPlaced
	if len(src) == 0 && len(s.placedScratch) > 0 {
		src = s.placedScratch
	}
	if len(src) == 0 && s.curMeta != nil && len(s.curMeta.NativeViews) > 0 {
		s.resolveNativeViews()
		src = s.placedScratch
	}
	if len(src) == 0 {
		return nil
	}
	var out []NativeViewSnapshotTarget
	for _, p := range src {
		if p.View == nil || p.Opacity <= 0 || p.Frame.W <= 0 || p.Frame.H <= 0 || p.Clip.W <= 0 || p.Clip.H <= 0 {
			continue
		}
		fn := ResolveNativeViewSnapshotter(p.View)
		if fn == nil {
			continue
		}
		p.Covers = nil
		out = append(out, NativeViewSnapshotTarget{
			Placement:   p,
			Snapshotter: fn,
		})
	}
	return out
}

func (s *Surface) handleSurfaceRenew() {
	s.rendererMu.Lock()
	var cancelHost driver.IdleTimerHost
	if s.renderer != nil || s.ownedRenderer {
		_ = s.recreateHostRendererLocked(false)
	} else if conn := s.connPtr.Load(); conn != nil && conn.Surface != nil && !s.residencyDestroyed {
		if r := attachDefaultHostRenderer(conn.Surface); r != nil {
			s.ownedRenderer = true
			cancelHost = s.installRendererLocked(r)
		}
	}
	s.rendererMu.Unlock()
	if cancelHost != nil {
		cancelHost.CancelIdleTimer()
	}
	s.hasLastBg = false
	s.hasLastOpaque = false
	s.placedInit = false
	s.dirty.MarkFull()
	s.workScene.FullPoolDirty = true
	s.dirtyRender = true
	s.forceRender = true
	if !s.inStepFrame.Load() {
		s.wakeWithUrgency(true)
	}
}
