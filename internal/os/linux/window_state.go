//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"math"

	wlsurf "ekesti.dev/wlx/surface"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	fractionalScaleDenom = 120.0
	scaleEpsilon         = 1e-4
)

// --- Scale & viewport ---

func (w *window) syncOutputScale() {
	if len(w.outputs) == 0 {
		w.updateScale(1)
		return
	}
	if w.b.outputs != nil {
		w.updateScale(float64(w.b.outputs.MaxScale(w.outputs)))
	}
}

func (w *window) effectiveScale(s float64) float64 {
	if s <= 0 {
		return 1.0
	}
	if !w.viewport.IsZero() {
		return s
	}
	if w.surface.IsZero() || w.surface.Version() < 3 {
		return 1.0
	}
	return float64(max(int32(math.Round(s)), 1))
}

func (w *window) updateScale(s float64) {
	if s <= 0 {
		return
	}
	s = w.effectiveScale(s)
	if math.Abs(s-w.scale) < scaleEpsilon {
		return
	}
	w.scale = s
	w.dropPendingShm()
	w.shmState.reset()
	w.renderChrome()
	if w.configured {
		w.emitResize()
	}
}

func (w *window) viewportDirty() bool {
	if w.closed || w.surface.IsZero() {
		return false
	}
	if w.viewport.IsZero() && w.surface.Version() < 3 {
		return false
	}
	return !w.viewportApplied ||
		w.appliedViewportW != int32(w.width) ||
		w.appliedViewportH != int32(w.height) ||
		w.appliedViewportScale != w.scale
}

func (w *window) opaqueDirty() bool {
	if w.closed || w.surface.IsZero() {
		return false
	}
	return !w.opaqueApplied ||
		w.appliedOpaque != w.opaque ||
		(w.opaque && (w.appliedOpaqueW != w.width || w.appliedOpaqueH != w.height))
}

func (w *window) desiredWindowGeometry() (x, y, width, height int32, ok bool) {
	if w.closed || w.surface.IsZero() || w.xdgSurface.IsZero() || w.xdgToplevel.IsZero() {
		return 0, 0, 0, 0, false
	}
	cw := int32(max(w.width, 1))
	ch := int32(max(w.height, 1))
	if w.wantsCSD() && w.visible && w.csdBar != nil && w.csdBar.visible {
		bh := int32(w.csdBar.height)
		return 0, -bh, cw, ch + bh, true
	}
	return 0, 0, cw, ch, true
}

func (w *window) windowGeometryDirty() bool {
	x, y, gw, gh, ok := w.desiredWindowGeometry()
	if !ok {
		return false
	}
	return !w.geomApplied ||
		w.appliedGeomX != x ||
		w.appliedGeomY != y ||
		w.appliedGeomW != gw ||
		w.appliedGeomH != gh
}

func (w *window) applyWindowGeometry() {
	x, y, gw, gh, ok := w.desiredWindowGeometry()
	if !ok {
		return
	}
	if w.geomApplied && w.appliedGeomX == x && w.appliedGeomY == y && w.appliedGeomW == gw && w.appliedGeomH == gh {
		return
	}
	_ = w.xdgSurface.SetWindowGeometry(x, y, gw, gh)
	w.geomApplied = true
	w.appliedGeomX = x
	w.appliedGeomY = y
	w.appliedGeomW = gw
	w.appliedGeomH = gh
}

func (w *window) invalidateAppliedSurfaceState() {
	w.viewportApplied = false
	w.opaqueApplied = false
	w.geomApplied = false
}

// hasPendingGeometryOrScale reports whether a mapped surface has a pending
// size or scale change waiting for a matching buffer-attach commit, or an
// uncommitted failed present whose queued state must not be committed by an
// unrelated bare wl_surface.commit.
func (w *window) hasPendingGeometryOrScale() bool {
	if w.failedPresentPending {
		return true
	}
	if !w.bufferCommitted {
		return false
	}
	if w.committedW != w.width || w.committedH != w.height || math.Abs(w.committedScale-w.scale) >= scaleEpsilon {
		return true
	}
	return w.viewportDirty()
}

// canBareCommit reports whether issuing a bufferless wl_surface.commit is
// protocol-safe right now: configured, outside unmapSync, and with no pending
// geometry/scale/opaque mismatch awaiting a buffer-coupled commit.
func (w *window) canBareCommit() bool {
	return !w.closed && !w.surface.IsZero() && w.configured && w.unmapSync.IsZero() && !w.hasPendingGeometryOrScale()
}

// flushSurfaceStateForPresent emits deferred viewport/buffer_scale, opaque
// region, and xdg window geometry right before an atomic buffer-attach commit.
// When bufW/bufH are positive (software wl_shm present) and no wp_viewport is
// bound, set_buffer_scale is emitted only if the buffer dimensions are evenly
// divisible by the target integer scale so we never trigger wl_surface::invalid_size.
func (w *window) flushSurfaceStateForPresent(bufW, bufH int) {
	canApplyViewport := true
	if bufW > 0 && bufH > 0 && w.viewport.IsZero() && w.surface.Version() >= 3 {
		sc := int(max(int32(math.Round(w.scale)), 1))
		if sc > 1 && (bufW%sc != 0 || bufH%sc != 0) {
			canApplyViewport = false
		}
	}
	if canApplyViewport {
		w.applyViewport()
	}
	w.applyOpaqueRegion()
	w.applyWindowGeometry()
}

func (w *window) applyViewport() {
	if w.closed {
		return
	}
	lw, lh := int32(w.width), int32(w.height)
	if w.viewportApplied && w.appliedViewportW == lw && w.appliedViewportH == lh && w.appliedViewportScale == w.scale {
		return
	}
	wlsurf.ApplyViewport(w.surface, w.viewport, lw, lh, w.scale)
	w.viewportApplied = true
	w.appliedViewportW = lw
	w.appliedViewportH = lh
	w.appliedViewportScale = w.scale
}

func (w *window) recordNormalSize() {
	if !w.maximized && !w.fullscreen {
		w.normalW = w.width
		w.normalH = w.height
	}
}

func (w *window) emitResize() {
	w.send(driver.SurfaceEvent{
		Kind:   driver.SurfaceResize,
		Width:  float64(w.width),
		Height: float64(w.height),
		Scale:  w.scale,
	})
}

// --- Configure pipeline ---

func (w *window) handleToplevelConfigure(width, height int32, states []byte) {
	st := wlsurf.DecodeToplevelStates(states)
	w.pendingW = int(width)
	w.pendingH = int(height)
	w.pendingMax = st.Maximized
	w.pendingFS = st.Fullscreen
	w.pendingAct = st.Activated
	w.pendingTiled = st.Tiled
	w.pendingSusp = st.Suspended
	w.pendingConf = true
}

func (w *window) handleXdgSurfaceConfigure(serial uint32) {
	if w.closed {
		return
	}
	if !w.unmapSync.IsZero() {
		// Ignore stale configures sent by the compositor before it processed
		// our unmap commit (prevents Sway wrong_configure_serial disconnects).
		w.pendingConf = false
		w.hasPendingCSD = false
		return
	}
	_ = w.xdgSurface.AckConfigure(serial)

	firstConfigure := !w.configured
	w.configured = true

	prevCSDH := w.csdHeight()
	if w.hasPendingCSD {
		w.hasPendingCSD = false
		w.csdMode = w.pendingCSD
	}

	resized := false
	if w.pendingConf {
		resized = w.applyPendingConfigure()
	}
	if w.csdHeight() != prevCSDH {
		w.applySizeLimits(false)
	}
	w.finishConfigure(firstConfigure, resized)
}

func (w *window) applyPendingConfigure() bool {
	w.pendingConf = false
	wasMax, wasFS := w.maximized, w.fullscreen
	w.maximized = w.pendingMax
	w.fullscreen = w.pendingFS
	w.tiled = w.pendingTiled
	w.suspended = w.pendingSusp

	resized := w.applyPendingSize(wasMax, wasFS)
	w.pendingW, w.pendingH = 0, 0
	w.notifyToplevelStateChanges(wasMax, wasFS)
	if !w.xdgToplevel.IsZero() {
		w.setFocused(w.pendingAct)
	}
	return resized
}

func (w *window) applyPendingSize(wasMax, wasFS bool) bool {
	restoring := (wasMax || wasFS) && !w.maximized && !w.fullscreen
	newW, newH := w.width, w.height
	if w.pendingW > 0 {
		newW = w.pendingW
	} else if restoring && w.normalW > 0 {
		newW = w.normalW
	}
	if w.pendingH > 0 {
		newH = max(w.pendingH-w.csdHeight(), 1)
	} else if restoring && w.normalH > 0 {
		newH = w.normalH
	}
	resized := newW != w.width || newH != w.height
	w.width, w.height = newW, newH
	if w.pendingW > 0 || w.pendingH > 0 {
		w.recordNormalSize()
	}
	return resized
}

func (w *window) notifyToplevelStateChanges(wasMax, wasFS bool) {
	if w.pendingAct && w.minimized {
		w.minimized = false
		w.syncATSPIWindow()
		if w.h != nil && !w.closed {
			w.h.Restored()
		}
	}
	if w.h == nil {
		return
	}
	if w.maximized != wasMax {
		if w.maximized {
			w.h.Maximized()
		} else {
			w.h.Unmaximized()
		}
	}
	if w.fullscreen != wasFS {
		if w.controls != nil {
			w.controls.setVisible(w.visible && !w.fullscreen)
		}
		if w.fullscreen {
			w.h.EnteredFullScreen()
		} else {
			w.h.LeftFullScreen()
		}
		if w.controls != nil && !w.closed && w.h != nil {
			w.h.TitleBarChanged()
		}
	}
}

func (w *window) handleLayerConfigure(serial, width, height uint32) {
	if w.closed || !w.unmapSync.IsZero() {
		return
	}
	_ = w.layerSurface.AckConfigure(serial)
	first := !w.configured
	w.configured = true
	newW, newH := w.width, w.height
	if cw := int(width); cw > 0 {
		newW = cw
	}
	if ch := int(height); ch > 0 {
		newH = ch
	}
	resized := newW != w.width || newH != w.height
	w.width, w.height = newW, newH
	w.finishConfigure(first, resized)
}

func (w *window) finishConfigure(first, resized bool) {
	w.syncATSPIWindow()
	w.controls.reposition()
	if w.visible && w.controls != nil {
		w.controls.setVisible(!w.fullscreen)
	}
	w.syncCSD()
	if first || resized {
		if resized && w.h != nil && !w.closed {
			w.h.Resized()
		}
		w.emitResize()
	}
	if first && w.visible {
		w.send(driver.SurfaceEvent{Kind: driver.SurfaceShown})
	}
	if w.frameRequested {
		w.armFrameCallback()
	}
}

// --- Bounds & size limits ---

func (w *window) SetBounds(r driver.Rect) {
	if !w.layerSurface.IsZero() && !w.closed {
		_ = w.layerSurface.SetAnchor(layerAnchorTopLeft)
		_ = w.layerSurface.SetMargin(int32(r.Y), 0, 0, int32(r.X))
		w.layerX, w.layerY, w.hasLayerPos = r.X, r.Y, true
		sizeChanging := r.Width > 0 && r.Height > 0 && (r.Width != w.width || r.Height != w.height)
		if r.Width > 0 && r.Height > 0 {
			_ = w.layerSurface.SetSize(uint32(r.Width), uint32(r.Height))
		}
		if !sizeChanging && w.canBareCommit() {
			_ = w.surface.Commit()
			w.b.flush()
		}
	}
	w.SetContentBounds(r)
}

func (w *window) Bounds() driver.Rect {
	if w.hasLayerPos {
		return driver.Rect{X: w.layerX, Y: w.layerY, Width: w.width, Height: w.height}
	}
	return driver.Rect{Width: w.width, Height: w.height}
}

func (w *window) ContentBounds() driver.Rect { return w.Bounds() }

func (w *window) SetContentBounds(r driver.Rect) {
	if r.Width <= 0 || r.Height <= 0 {
		return
	}
	w.width = r.Width
	w.height = r.Height
	if w.hasFlyoutSpec {
		w.flyoutSize = driver.Size{Width: r.Width, Height: r.Height}
	}
	w.recordNormalSize()
	w.syncATSPIWindow()
	if !w.resizable && !w.xdgToplevel.IsZero() {
		w.applySizeLimits(true)
	}
	w.controls.reposition()
	w.syncCSD()
	if w.configured && !w.closed {
		if w.h != nil {
			w.h.Resized()
		}
		w.emitResize()
	}
}

func (w *window) applySizeLimits(commit bool) {
	if w.closed || w.xdgToplevel.IsZero() {
		return
	}
	minS, maxS := w.minSize, w.maxSize
	if !w.resizable {
		minS = driver.Size{Width: w.width, Height: w.height}
		maxS = minS
	}
	csdH := w.csdHeight()
	if minS.Height > 0 {
		minS.Height += csdH
	}
	if maxS.Height > 0 {
		maxS.Height += csdH
	}
	minW, minH := max(minS.Width, 0), max(minS.Height, 0)
	maxW, maxH := max(maxS.Width, 0), max(maxS.Height, 0)
	if maxW > 0 && minW > maxW {
		maxW = minW
	}
	if maxH > 0 && minH > maxH {
		maxH = minH
	}
	_ = w.xdgToplevel.SetMinSize(int32(minW), int32(minH))
	_ = w.xdgToplevel.SetMaxSize(int32(maxW), int32(maxH))
	if commit && w.canBareCommit() {
		_ = w.surface.Commit()
		w.b.flush()
	}
}

func (w *window) SetMinimumSize(s driver.Size) {
	w.minSize = s
	w.applySizeLimits(true)
}

func (w *window) SetMaximumSize(s driver.Size) {
	w.maxSize = s
	w.applySizeLimits(true)
}

// --- Opaque & input regions ---

func (w *window) SetOpaque(opaque bool) {
	if w.opaque == opaque {
		return
	}
	w.opaque = opaque
}

func (w *window) applyOpaqueRegion() {
	if w.closed {
		return
	}
	if w.opaqueApplied && w.appliedOpaque == w.opaque && (!w.opaque || (w.appliedOpaqueW == w.width && w.appliedOpaqueH == w.height)) {
		return
	}
	if !w.opaque {
		wlsurf.ClearOpaqueRegion(w.surface)
	} else {
		wlsurf.SetOpaqueRegion(w.b.wl.Compositor, w.surface, int32(w.width), int32(w.height))
	}
	w.opaqueApplied = true
	w.appliedOpaque = w.opaque
	w.appliedOpaqueW = w.width
	w.appliedOpaqueH = w.height
}

func (w *window) SetIgnoreMouseEvents(v bool) {
	w.ignoreMouse = v
	w.applyInputRegion()
}

// SetInputRegion implements driver.InputRegionWindow via wl_surface.set_input_region.
// SetIgnoreMouseEvents(true) takes precedence while enabled.
func (w *window) SetInputRegion(region []driver.Rect) {
	if region == nil {
		w.inputRegion = w.inputRegion[:0]
		w.hasInputRegion = false
	} else {
		w.inputRegion = append(w.inputRegion[:0], region...)
		w.hasInputRegion = true
	}
	w.applyInputRegion()
}

func (w *window) applyInputRegion() {
	if w.controls != nil {
		w.controls.setIgnoreMouse(w.ignoreMouse)
	}
	if w.closed || w.surface.IsZero() || w.b.wl.Compositor.IsZero() {
		return
	}
	if !w.ignoreMouse && !w.hasInputRegion {
		wlsurf.ClearInputRegion(w.surface)
	} else {
		var stackBuf [8]wlsurf.Rect
		var rects []wlsurf.Rect
		if !w.ignoreMouse {
			if len(w.inputRegion) <= len(stackBuf) {
				rects = stackBuf[:0]
			} else {
				rects = make([]wlsurf.Rect, 0, len(w.inputRegion))
			}
			for _, r := range w.inputRegion {
				rects = append(rects, wlsurf.Rect{X: int32(r.X), Y: int32(r.Y), W: int32(r.Width), H: int32(r.Height)})
			}
		}
		wlsurf.SetInputRegion(w.b.wl.Compositor, w.surface, rects)
	}
	if w.canBareCommit() {
		_ = w.surface.Commit()
		w.b.flush()
	}
}
