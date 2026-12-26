//go:build windows && (amd64 || arm64)

package windows

import (
	"math"
	"slices"
	"time"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

// Under-surface native view embedding on Windows uses a non-topmost
// DirectComposition target (IDCompositionDevice::CreateTargetForHwnd with
// topmost = FALSE) on the surface's child HWND. Etch's GPU (D3D12) or software
// compositor renders onto the topmost DirectComposition target (topmost = TRUE)
// with premultiplied alpha so transparent holes punched by ui.NativeView reveal
// the embedded visuals underneath while Etch popovers, menus, and chrome
// composite cleanly above them.
//
// Embedded views support two content patterns:
//   - view == 0: allocates a host clip visual + content visual (IDCompositionVisual*)
//     for visual-hosted engines (which retrieve SurfaceHWND, WindowHWND,
//     DCompDevice, and Visual via NativeHandles and attach a ViewInputDelegate).
//   - view != 0: attaches an existing same-device IDCompositionVisual* via
//     AddVisual, or a DXGI swapchain / DirectComposition surface (IUnknown*)
//     via IDCompositionVisual::SetContent.

var (
	_ driver.ViewSurface           = (*surface)(nil)
	_ driver.EmbeddedView          = (*embeddedView)(nil)
	_ driver.NativeEmbeddedView    = (*embeddedView)(nil)
	_ driver.DelegatedEmbeddedView = (*embeddedView)(nil)
	_ driver.ViewInputHost         = (*embedInputHost)(nil)
)

var (
	iidIDCompositionVisual = guid("4d93059d-097b-4651-9a60-f0f25116e2f3")

	// Test hooks (replaced only in package windows unit tests).
	embedDCompAvailable = func() bool { return has(procDCompositionCreateDevice2) }
	newEmbedLayerFn     = newEmbedLayer
)

// DirectComposition COM vtable slots and Win32 mouse key masks beyond
// compositor.go and overlay.go (from dcomp.h / winuser.h).
const (
	dcompVisualSetTransformMatrix = 8  // IDCompositionVisual::SetTransform(const D2D_MATRIX_3X2_F&)
	dcompVisualSetClipRect        = 14 // IDCompositionVisual::SetClip(const D2D_RECT_F&)
	dcompVisualRemoveVisual       = 17 // IDCompositionVisual::RemoveVisual(IDCompositionVisual*)

	mkLButton  = 0x0001
	mkRButton  = 0x0002
	mkShift    = 0x0004
	mkControl  = 0x0008
	mkMButton  = 0x0010
	mkXButton1 = 0x0020
	mkXButton2 = 0x0040
	mkAnyMouse = mkLButton | mkRButton | mkMButton | mkXButton1 | mkXButton2
)

// embedLayer owns a surface's non-topmost DirectComposition visual tree on a
// rendering-device-less IDCompositionDevice so D3D12 GPU resets do not tear
// down embedded visuals unless DWM itself invalidates the composition device.
type embedLayer struct {
	hwnd   uintptr
	dcomp  uintptr // IDCompositionDevice*
	target uintptr // IDCompositionTarget* (non-topmost)
	root   uintptr // IDCompositionVisual*
	lostFn func() bool
}

func newEmbedLayer(hwnd uintptr) (*embedLayer, error) {
	if !embedDCompAvailable() {
		return nil, driver.Unsupported("windows: DirectComposition unavailable for embedded views")
	}
	l := &embedLayer{hwnd: hwnd}
	hr, _, _ := procDCompositionCreateDevice2.Call(0, uintptr(unsafe.Pointer(&iidIDCompositionDevice)), uintptr(unsafe.Pointer(&l.dcomp)))
	if failed(hr) || l.dcomp == 0 {
		return nil, hresultError("DCompositionCreateDevice2", hr)
	}
	if hr := comCall(l.dcomp, dcompDevCreateTargetForHwnd, hwnd, 0, uintptr(unsafe.Pointer(&l.target))); failed(hr) || l.target == 0 {
		l.free()
		return nil, hresultError("IDCompositionDevice::CreateTargetForHwnd(non-topmost)", hr)
	}
	if hr := comCall(l.dcomp, dcompDevCreateVisual, uintptr(unsafe.Pointer(&l.root))); failed(hr) || l.root == 0 {
		l.free()
		return nil, hresultError("IDCompositionDevice::CreateVisual", hr)
	}
	if hr := comCall(l.target, dcompTargetSetRoot, l.root); failed(hr) {
		l.free()
		return nil, hresultError("IDCompositionTarget::SetRoot", hr)
	}
	if hr := comCall(l.dcomp, dcompDevCommit); failed(hr) {
		l.free()
		return nil, hresultError("IDCompositionDevice::Commit", hr)
	}
	return l, nil
}

func (l *embedLayer) isValid() bool {
	if l == nil {
		return false
	}
	if l.lostFn != nil {
		return !l.lostFn()
	}
	if l.dcomp == 0 || l.target == 0 || l.root == 0 {
		return false
	}
	var valid int32
	hr := comCall(l.dcomp, dcompDevCheckDeviceState, uintptr(unsafe.Pointer(&valid)))
	return !failed(hr) && valid != 0
}

func (l *embedLayer) createVisual() (uintptr, error) {
	if l == nil || l.dcomp == 0 {
		return 0, nil
	}
	var v uintptr
	if hr := comCall(l.dcomp, dcompDevCreateVisual, uintptr(unsafe.Pointer(&v))); failed(hr) || v == 0 {
		return 0, hresultError("IDCompositionDevice::CreateVisual", hr)
	}
	return v, nil
}

func (l *embedLayer) createEffectGroup() uintptr {
	if l == nil || l.dcomp == 0 {
		return 0
	}
	var g uintptr
	if hr := comCall(l.dcomp, dcompDevCreateEffectGroup, uintptr(unsafe.Pointer(&g))); failed(hr) {
		return 0
	}
	return g
}

func (l *embedLayer) createRectangleClip() uintptr {
	if l == nil || l.dcomp == 0 {
		return 0
	}
	var c uintptr
	if hr := comCall(l.dcomp, dcompDevCreateRectangleClip, uintptr(unsafe.Pointer(&c))); failed(hr) {
		return 0
	}
	return c
}

func (l *embedLayer) commit() error {
	if l == nil || l.dcomp == 0 {
		return nil
	}
	if hr := comCall(l.dcomp, dcompDevCommit); failed(hr) {
		return hresultError("IDCompositionDevice::Commit", hr)
	}
	return nil
}

func (l *embedLayer) free() {
	if l == nil {
		return
	}
	if l.root != 0 {
		comCall(l.root, dcompVisualRemoveAll)
	}
	if l.target != 0 {
		comCall(l.target, dcompTargetSetRoot, 0)
	}
	if l.dcomp != 0 {
		comCall(l.dcomp, dcompDevCommit)
	}
	for _, p := range []*uintptr{&l.root, &l.target, &l.dcomp} {
		release(*p)
		*p = 0
	}
}

func setVisualTransform(visual uintptr, x, y, sx, sy float32) {
	if visual == 0 {
		return
	}
	m := [6]float32{sx, 0, 0, sy, x, y} // D2D_MATRIX_3X2_F
	comCall(visual, dcompVisualSetTransformMatrix, uintptr(unsafe.Pointer(&m)))
}

func clipVisualRect(visual uintptr, w, h float32) {
	if visual == 0 {
		return
	}
	r := [4]float32{0, 0, max(w, 0), max(h, 0)} // D2D_RECT_F
	comCall(visual, dcompVisualSetClipRect, uintptr(unsafe.Pointer(&r)))
}

// clampCornerRadii scales corner radii (TL, TR, BR, BL) so opposing corners
// never exceed the box dimensions, avoiding DirectComposition clip errors.
func clampCornerRadii(width, height float32, radii [4]float32) [4]float32 {
	if width <= 0 || height <= 0 {
		return [4]float32{}
	}
	for i, r := range radii {
		if r < 0 || math.IsNaN(float64(r)) || math.IsInf(float64(r), 0) {
			radii[i] = 0
		}
	}
	scale := float32(1)
	if sum := radii[0] + radii[1]; sum > width {
		scale = min(scale, width/sum)
	}
	if sum := radii[3] + radii[2]; sum > width {
		scale = min(scale, width/sum)
	}
	if sum := radii[0] + radii[3]; sum > height {
		scale = min(scale, height/sum)
	}
	if sum := radii[1] + radii[2]; sum > height {
		scale = min(scale, height/sum)
	}
	if scale < 1 {
		for i := range radii {
			radii[i] *= scale
		}
	}
	return radii
}

// embeddedView is one embedded native view placed under a Windows surface.
type embeddedView struct {
	s      *surface
	closed bool

	// Supplied content handles (at most one is non-zero).
	content     uintptr // AddRef'd IUnknown* attached via SetContent
	childVisual uintptr // AddRef'd IDCompositionVisual* attached via AddVisual

	// DirectComposition visuals owned by s.embed.dcomp.
	clipVis    uintptr
	contentVis uintptr
	corners    uintptr // IDCompositionRectangleClip*
	effect     uintptr // IDCompositionEffectGroup*

	delegate driver.ViewInputDelegate

	placement  driver.ViewPlacement
	shown      bool
	lastBounds rect
	lastDPI    int
	lastVis    bool
	boundsSent bool

	viewAt    [2]float32
	viewScale [2]float32
}

func (s *surface) supportsEmbeddedViews() bool {
	return s != nil && embedDCompAvailable()
}

func (s *surface) embedHostVisible() bool {
	if s == nil || s.w == nil || s.w.closed {
		return false
	}
	if s.w.hwnd == 0 {
		return true
	}
	return s.w.IsVisible() && s.w.state != sizeMinimized
}

// clearSurfaceGDI paints s.hwnd's redirection bitmap with the window's opaque
// background brush when transitioning from GDI software blits to DirectComposition
// so stale GDI frames do not show behind translucent embedded views.
func (s *surface) clearSurfaceGDI() {
	if s == nil || s.hwnd == 0 {
		return
	}
	brush := s.effectiveBgBrush()
	if brush == 0 {
		return
	}
	var r rect
	procGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&r)))
	dc, _, _ := procGetDC.Call(s.hwnd)
	if dc == 0 {
		return
	}
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), brush)
	procReleaseDC.Call(s.hwnd, dc)
	procGdiFlush.Call()
}

// EmbedView attaches a native DirectComposition visual/content under s, or
// allocates an empty host IDCompositionVisual* when view == 0.
func (s *surface) EmbedView(view uintptr) (driver.EmbeddedView, error) {
	if s == nil || s.w == nil || s.w.closed {
		return nil, errDestroyed
	}
	if s.embed != nil && (s.embedNeedsRecover || !s.embed.isValid()) {
		s.recoverEmbedLayer()
	}

	createdLayer := false
	l := s.embed
	if l == nil {
		var err error
		l, err = newEmbedLayerFn(s.hwnd)
		if err != nil {
			return nil, err
		}
		createdLayer = true
	}

	v := &embeddedView{
		s:         s,
		viewScale: [2]float32{1, 1},
	}
	fail := func(err error) (driver.EmbeddedView, error) {
		v.releaseVisuals(l)
		if createdLayer {
			l.free()
		}
		return nil, err
	}

	if l.dcomp != 0 {
		clipVis, err := l.createVisual()
		if err != nil {
			return fail(err)
		}
		v.clipVis = clipVis

		contentVis, err := l.createVisual()
		if err != nil {
			return fail(err)
		}
		v.contentVis = contentVis

		if hr := comCall(v.clipVis, dcompVisualAddVisual, v.contentVis, 1, 0); failed(hr) {
			return fail(hresultError("IDCompositionVisual::AddVisual(content)", hr))
		}
		if view != 0 {
			if childVis := queryInterface(view, &iidIDCompositionVisual); childVis != 0 {
				if hr := comCall(v.contentVis, dcompVisualAddVisual, childVis, 1, 0); failed(hr) {
					release(childVis)
					return fail(hresultError("IDCompositionVisual::AddVisual(child)", hr))
				}
				v.childVisual = childVis
			} else {
				if hr := comCall(v.contentVis, dcompVisualSetContent, view); failed(hr) {
					return fail(hresultError("IDCompositionVisual::SetContent", hr))
				}
				addRef(view)
				v.content = view
			}
		}
	}

	if createdLayer {
		s.embed = l
		if !s.w.noRedirect {
			// Upgrade an opaque redirected HWND to DirectComposition presentation
			// so Etch's GPU/software surface presents premultiplied alpha over
			// the non-topmost embedded views target.
			wasPixels := s.pixels
			s.pixels = false
			s.lastPix = nil
			s.lastStride, s.lastW, s.lastH = 0, 0, 0
			if wasPixels {
				s.clearSurfaceGDI()
			}
			s.send(driver.SurfaceEvent{Kind: driver.SurfaceRenew})
			if s.hwnd != 0 {
				procInvalidateRectW.Call(s.hwnd, 0, 0)
			}
		}
	}
	s.embeddedViews = append(s.embeddedViews, v)
	return v, nil
}

// PlaceViews places, clips, rounds, fades, and z-orders embedded views under s.
// Unchanged steady-state calls perform zero allocations and zero COM calls.
func (s *surface) PlaceViews(views []driver.ViewPlacement) {
	if s == nil || s.w == nil || s.w.closed {
		return
	}
	if s.embed == nil && len(s.embeddedViews) == 0 {
		if len(views) == 0 {
			s.embedPlacedInit = true
		}
		return
	}
	if s.embed != nil && (s.embedNeedsRecover || !s.embed.isValid()) {
		if !s.recoverEmbedLayer() {
			s.storePlaced(views, s.dpi(), s.embedHostVisible())
			return
		}
	}

	dpi := s.dpi()
	hostVisible := s.embedHostVisible()
	if s.embedPlacedInit &&
		!s.embedNeedsRecover &&
		s.embedPlacedDPI == dpi &&
		s.embedPlacedVis == hostVisible &&
		driver.ViewPlacementsEqual(s.embedPlaced, views) {
		return
	}

	s.storePlaced(views, dpi, hostVisible)
	s.applyPlacedViews(dpi, hostVisible)
}

func (s *surface) storePlaced(views []driver.ViewPlacement, dpi int, hostVisible bool) {
	totalCovers := 0
	for i := range views {
		totalCovers += len(views[i].Covers)
	}
	if cap(s.embedCoversBuf) < totalCovers {
		s.embedCoversBuf = make([]driver.RectF, 0, totalCovers)
	} else {
		s.embedCoversBuf = s.embedCoversBuf[:0]
	}

	prevLen := len(s.embedPlaced)
	if cap(s.embedPlaced) < len(views) {
		s.embedPlaced = make([]driver.ViewPlacement, 0, len(views))
	} else {
		s.embedPlaced = s.embedPlaced[:0]
	}
	for _, p := range views {
		if len(p.Covers) > 0 {
			start := len(s.embedCoversBuf)
			s.embedCoversBuf = append(s.embedCoversBuf, p.Covers...)
			end := len(s.embedCoversBuf)
			p.Covers = s.embedCoversBuf[start:end:end]
		} else {
			p.Covers = nil
		}
		s.embedPlaced = append(s.embedPlaced, p)
	}
	if len(s.embedPlaced) < prevLen {
		clear(s.embedPlaced[len(s.embedPlaced):prevLen])
	}
	s.embedPlacedInit = true
	s.embedPlacedDPI = dpi
	s.embedPlacedVis = hostVisible
}

func (s *surface) applyPlacedViews(dpi int, hostVisible bool) {
	shown := s.embedShownScratch[:0]
	for i := range s.embedPlaced {
		p := s.embedPlaced[i]
		v, ok := p.View.(*embeddedView)
		if !ok || v == nil || v.s != s || v.closed {
			continue
		}
		if p.Frame.W <= 0 || p.Frame.H <= 0 || p.Clip.W <= 0 || p.Clip.H <= 0 {
			continue
		}
		if slices.Contains(shown, v) {
			continue
		}
		v.placement = p
		v.placement.Covers = nil
		v.shown = true
		shown = append(shown, v)
	}

	for _, v := range s.embeddedViews {
		if !slices.Contains(shown, v) && v.shown {
			v.shown = false
			if s.embedHover == v {
				s.embedHover = nil
				if v.delegate != nil {
					v.delegate.OnMouse(wmMouseLeave, 0, 0, 0, 0)
				}
			}
			if s.embedCapture == v {
				s.embedCapture = nil
				if s.hwnd != 0 {
					if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
						procReleaseCapture.Call()
					}
				}
			}
			if v.isFocused() && !s.w.destroying && s.hwnd != 0 {
				procSetFocus.Call(s.hwnd)
			}
		}
	}

	if !slices.Equal(shown, s.embedStacked) {
		if s.embed != nil && s.embed.root != 0 {
			comCall(s.embed.root, dcompVisualRemoveAll)
			prev := uintptr(0)
			for _, v := range shown {
				if v.clipVis != 0 {
					comCall(s.embed.root, dcompVisualAddVisual, v.clipVis, 1, prev)
					prev = v.clipVis
				}
			}
		}
		prevStackLen := len(s.embedStacked)
		s.embedStacked = append(s.embedStacked[:0], shown...)
		if len(s.embedStacked) < prevStackLen {
			clear(s.embedStacked[len(s.embedStacked):prevStackLen])
		}
	}
	clear(shown)
	s.embedShownScratch = shown[:0]

	for _, v := range s.embeddedViews {
		v.applyPlacement(dpi, hostVisible)
	}

	if s.embed != nil {
		if err := s.embed.commit(); err != nil && !s.embed.isValid() {
			s.recoverEmbedLayer()
		}
	}
}

func (v *embeddedView) applyPlacement(dpi int, hostVisible bool) {
	if v == nil || v.closed || v.s == nil {
		return
	}
	if dpi <= 0 {
		dpi = 96
	}
	k := float64(dpi) / 96.0
	px := func(val float64) float32 { return float32(math.Round(val * k)) }

	f, c := v.placement.Frame, v.placement.Clip
	cx, cy := px(c.X), px(c.Y)
	cw := max(px(c.X+c.W)-cx, 0)
	ch := max(px(c.Y+c.H)-cy, 0)
	fx, fy := px(f.X), px(f.Y)
	width := max(px(f.X+f.W)-fx, 0)
	height := max(px(f.Y+f.H)-fy, 0)

	at := [2]float32{fx, fy}
	scale := [2]float32{1, 1}
	if sx, sy := v.placement.Scale(); sx != 1 || sy != 1 {
		pw, ph := v.placement.Size()
		width = max(px(pw), 1)
		height = max(px(ph), 1)
		at = [2]float32{float32(f.X * k), float32(f.Y * k)}
		scale = [2]float32{float32(f.W*k) / width, float32(f.H*k) / height}
	}
	v.viewAt = at
	v.viewScale = scale

	if l := v.s.embed; l != nil && l.dcomp != 0 && v.clipVis != 0 && v.contentVis != 0 && v.shown {
		clipVisualRect(v.clipVis, cw, ch)
		setVisualTransform(v.clipVis, cx, cy, 1, 1)

		op := v.placement.Opacity
		if op < 0 {
			op = 0
		} else if op > 1 {
			op = 1
		}
		if op < 1 {
			if v.effect == 0 {
				v.effect = l.createEffectGroup()
			}
			if v.effect != 0 {
				dcompEffectSetOpacityFloat(v.effect, float32(op))
				comCall(v.clipVis, dcompVisualSetEffect, v.effect)
			}
		} else if v.effect != 0 {
			comCall(v.clipVis, dcompVisualSetEffect, 0)
		}

		setVisualTransform(v.contentVis, at[0]-cx, at[1]-cy, scale[0], scale[1])

		var radii [4]float32
		for i, r := range v.placement.Radii {
			if r > 0 && !math.IsNaN(r) && !math.IsInf(r, 0) {
				radii[i] = float32(r * k)
			}
		}
		v.applyRoundedCorners(l, width, height, clampCornerRadii(width, height, radii))
	}

	if d := v.delegate; d != nil {
		visible := v.shown && hostVisible
		var bounds rect
		if v.shown {
			bounds = rect{
				Left:   int32(fx),
				Top:    int32(fy),
				Right:  int32(fx + width),
				Bottom: int32(fy + height),
			}
		} else if v.boundsSent {
			bounds = v.lastBounds
		}
		if !v.boundsSent || bounds != v.lastBounds || dpi != v.lastDPI || visible != v.lastVis {
			v.boundsSent = true
			v.lastBounds = bounds
			v.lastDPI = dpi
			v.lastVis = visible
			d.SetBounds(bounds.Left, bounds.Top, bounds.Right, bounds.Bottom, dpi, visible)
		}
	}
}

func (v *embeddedView) applyRoundedCorners(l *embedLayer, width, height float32, radii [4]float32) {
	if radii == [4]float32{} || width <= 0 || height <= 0 {
		if v.corners != 0 {
			comCall(v.contentVis, dcompVisualSetClipObj, 0)
			release(v.corners)
			v.corners = 0
		}
		return
	}
	if v.corners == 0 {
		v.corners = l.createRectangleClip()
		if v.corners == 0 {
			return
		}
		comCall(v.contentVis, dcompVisualSetClipObj, v.corners)
	}
	c := v.corners
	dcompClipSetLeftFloat(c, 0)
	dcompClipSetTopFloat(c, 0)
	dcompClipSetRightFloat(c, width)
	dcompClipSetBottomFloat(c, height)
	// ViewPlacement.Radii is clockwise (TL, TR, BR, BL).
	dcompClipSetTLRadiusXFloat(c, radii[0])
	dcompClipSetTLRadiusYFloat(c, radii[0])
	dcompClipSetTRRadiusXFloat(c, radii[1])
	dcompClipSetTRRadiusYFloat(c, radii[1])
	dcompClipSetBLRadiusXFloat(c, radii[3])
	dcompClipSetBLRadiusYFloat(c, radii[3])
	dcompClipSetBRRadiusXFloat(c, radii[2])
	dcompClipSetBRRadiusYFloat(c, radii[2])
}

// syncEmbedVisibility notifies visual-hosted delegates when the host window is
// shown, hidden, minimized, or restored without waiting for a UI frame.
func (s *surface) syncEmbedVisibility() {
	if s == nil || len(s.embeddedViews) == 0 {
		return
	}
	dpi := s.dpi()
	hostVisible := s.embedHostVisible()
	s.embedPlacedVis = hostVisible
	for _, v := range s.embeddedViews {
		if v != nil && !v.closed && v.delegate != nil {
			v.applyPlacement(dpi, hostVisible)
		}
	}
}

// invalidateEmbedLayer tears down device-bound DirectComposition visuals on
// DWM reset and marks the surface for deferred recovery in Backend.recompose.
func (s *surface) invalidateEmbedLayer() {
	if s == nil || s.embed == nil {
		return
	}
	for _, v := range s.embeddedViews {
		if v == nil || v.closed {
			continue
		}
		v.releaseDeviceVisuals()
	}
	s.embed.free()
	s.embed = nil
	clear(s.embedStacked)
	s.embedStacked = s.embedStacked[:0]
	s.embedNeedsRecover = true
}

// recoverEmbedLayer recreates the non-topmost DirectComposition tree after a
// DWM device reset, re-attaching content or notifying delegates of their new
// IDCompositionVisual* handles.
func (s *surface) recoverEmbedLayer() bool {
	if s == nil || s.w == nil || s.w.closed {
		return false
	}
	if s.embed != nil {
		s.invalidateEmbedLayer()
	}
	l, err := newEmbedLayerFn(s.hwnd)
	if err != nil {
		s.embedNeedsRecover = true
		if s.w.b != nil {
			s.w.b.scheduleCompose(50 * time.Millisecond)
		}
		return false
	}
	s.embed = l
	s.embedNeedsRecover = false
	for _, v := range s.embeddedViews {
		if v == nil || v.closed {
			continue
		}
		if l.dcomp != 0 {
			clipVis, err := l.createVisual()
			if err != nil {
				s.invalidateEmbedLayer()
				return false
			}
			contentVis, err := l.createVisual()
			if err != nil {
				release(clipVis)
				s.invalidateEmbedLayer()
				return false
			}
			if hr := comCall(clipVis, dcompVisualAddVisual, contentVis, 1, 0); failed(hr) {
				release(contentVis)
				release(clipVis)
				s.invalidateEmbedLayer()
				return false
			}
			v.clipVis = clipVis
			v.contentVis = contentVis
			if v.content != 0 {
				comCall(v.contentVis, dcompVisualSetContent, v.content)
			}
		}
		if v.delegate != nil {
			v.delegate.OnVisualChanged(l.dcomp, v.contentVis)
		}
	}
	if len(s.embedPlaced) > 0 {
		s.applyPlacedViews(s.dpi(), s.embedHostVisible())
	} else {
		_ = l.commit()
	}
	return true
}

func (v *embeddedView) toViewPx(x, y int32) (int32, int32) {
	sx, sy := v.viewScale[0], v.viewScale[1]
	if sx == 0 {
		sx = 1
	}
	if sy == 0 {
		sy = 1
	}
	return int32(math.Round(float64((float32(x) - v.viewAt[0]) / sx))),
		int32(math.Round(float64((float32(y) - v.viewAt[1]) / sy)))
}

func (v *embeddedView) isFocused() bool {
	return v != nil && !v.closed && v.delegate != nil && v.delegate.IsFocused()
}

func (v *embeddedView) Focus() {
	if v == nil || v.closed || !v.shown || v.delegate == nil {
		return
	}
	v.delegate.Focus()
}

func (v *embeddedView) Blur() {
	if v == nil || v.closed || v.s == nil || v.s.w == nil || v.s.w.closed {
		return
	}
	if v.isFocused() && !v.s.w.destroying && v.s.hwnd != 0 {
		procSetFocus.Call(v.s.hwnd)
	}
}

func (v *embeddedView) TabInto(back bool) {
	if v == nil || v.closed || !v.shown || v.delegate == nil {
		return
	}
	v.delegate.TabInto(back)
}

func (v *embeddedView) NativeHandles() driver.EmbeddedViewHandles {
	if v == nil || v.closed || v.s == nil || v.s.w == nil || v.s.w.closed || v.s.embed == nil {
		return driver.EmbeddedViewHandles{}
	}
	return driver.EmbeddedViewHandles{
		SurfaceHWND: v.s.hwnd,
		WindowHWND:  v.s.w.hwnd,
		DCompDevice: v.s.embed.dcomp,
		Visual:      v.contentVis,
	}
}

func (v *embeddedView) SetInputDelegate(d driver.ViewInputDelegate) driver.ViewInputHost {
	if v == nil {
		return &embedInputHost{}
	}
	if v.closed {
		return &embedInputHost{v: v}
	}
	if d == nil && v.s != nil {
		if v.s.embedHover == v {
			v.s.embedHover = nil
		}
		if v.s.embedCapture == v {
			v.s.embedCapture = nil
			if v.s.hwnd != 0 {
				if capHwnd, _, _ := procGetCapture.Call(); capHwnd == v.s.hwnd {
					procReleaseCapture.Call()
				}
			}
		}
	}
	v.delegate = d
	v.boundsSent = false
	if d != nil && v.shown && v.s != nil {
		v.applyPlacement(v.s.dpi(), v.s.embedHostVisible())
	}
	return &embedInputHost{v: v}
}

func (v *embeddedView) releaseDeviceVisuals() {
	if v.contentVis != 0 {
		if v.content != 0 {
			comCall(v.contentVis, dcompVisualSetContent, 0)
		}
		if v.childVisual != 0 {
			comCall(v.contentVis, dcompVisualRemoveVisual, v.childVisual)
		}
		if v.corners != 0 {
			comCall(v.contentVis, dcompVisualSetClipObj, 0)
		}
	}
	if v.clipVis != 0 {
		if v.effect != 0 {
			comCall(v.clipVis, dcompVisualSetEffect, 0)
		}
		if v.contentVis != 0 {
			comCall(v.clipVis, dcompVisualRemoveVisual, v.contentVis)
		}
	}
	for _, p := range []*uintptr{&v.corners, &v.effect, &v.childVisual, &v.contentVis, &v.clipVis} {
		release(*p)
		*p = 0
	}
}

func (v *embeddedView) releaseVisuals(l *embedLayer) {
	v.releaseDeviceVisuals()
	if v.content != 0 {
		release(v.content)
		v.content = 0
	}
	if l != nil && l.dcomp != 0 {
		_ = l.commit()
	}
}

func (v *embeddedView) Close() {
	if v == nil || v.closed {
		return
	}
	s := v.s
	hadFocus := v.isFocused()
	v.closed = true
	v.shown = false
	v.delegate = nil

	if s != nil {
		if hadFocus && s.w != nil && !s.w.destroying && s.hwnd != 0 {
			procSetFocus.Call(s.hwnd)
		}
		if s.embedHover == v {
			s.embedHover = nil
		}
		if s.embedCapture == v {
			s.embedCapture = nil
			if s.hwnd != 0 {
				if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
					procReleaseCapture.Call()
				}
			}
		}
		if s.dropTarget != 0 {
			if dt := dropTargets[s.dropTarget]; dt != nil && dt.embedView == v {
				dt.embedView = nil
			}
		}
		s.embedPlaced = slices.DeleteFunc(s.embedPlaced, func(p driver.ViewPlacement) bool {
			return p.View == driver.EmbeddedView(v)
		})
		if i := slices.Index(s.embedStacked, v); i >= 0 {
			if s.embed != nil && s.embed.root != 0 && v.clipVis != 0 {
				comCall(s.embed.root, dcompVisualRemoveVisual, v.clipVis)
			}
			s.embedStacked = slices.Delete(s.embedStacked, i, i+1)
		}
		s.embeddedViews = slices.DeleteFunc(s.embeddedViews, func(x *embeddedView) bool { return x == v })
		v.releaseVisuals(s.embed)
	} else {
		v.releaseVisuals(nil)
	}
}

func (s *surface) closeEmbeddedViews() {
	if s == nil {
		return
	}
	for len(s.embeddedViews) > 0 {
		s.embeddedViews[len(s.embeddedViews)-1].Close()
	}
	if s.embed != nil {
		s.embed.free()
		s.embed = nil
	}
	clear(s.embedPlaced)
	s.embedPlaced = s.embedPlaced[:0]
	s.embedCoversBuf = s.embedCoversBuf[:0]
	clear(s.embedStacked)
	s.embedStacked = s.embedStacked[:0]
	clear(s.embedShownScratch)
	s.embedShownScratch = s.embedShownScratch[:0]
	s.embedHover = nil
	s.embedCapture = nil
	s.embedPlacedInit = false
	s.embedNeedsRecover = false
}

// embedViewAt returns the topmost embedded view hit at (x, y) in surface DIPs,
// respecting Frame, Clip, Covers, and rounded corners.
func (s *surface) embedViewAt(x, y float64) *embeddedView {
	for i := len(s.embedPlaced) - 1; i >= 0; i-- {
		p := &s.embedPlaced[i]
		if !p.At(x, y) {
			continue
		}
		if v, ok := p.View.(*embeddedView); ok && v != nil && !v.closed && v.shown {
			return v
		}
	}
	return nil
}

func isEmbedMouseMessage(m uint32) bool {
	switch m {
	case wmMouseMove,
		wmLButtonDown, wmLButtonDblClk, wmLButtonUp,
		wmRButtonDown, wmRButtonDblClk, wmRButtonUp,
		wmMButtonDown, wmMButtonDblClk, wmMButtonUp,
		wmXButtonDown, wmXButtonDblClk, wmXButtonUp,
		wmMouseWheel, wmMouseHWheel:
		return true
	}
	return false
}

// forwardEmbedMouse routes Win32 mouse/wheel messages on s.hwnd to the
// hit-tested or captured visual-hosted embedded view's ViewInputDelegate.
func (s *surface) forwardEmbedMouse(m uint32, wp, lp uintptr) bool {
	if !isEmbedMouseMessage(m) {
		return false
	}
	if len(s.embedPlaced) == 0 && s.embedCapture == nil && s.embedHover == nil {
		return false
	}
	pt := point{int32(int16(loword(lp))), int32(int16(hiword(lp)))}
	if (m == wmMouseWheel || m == wmMouseHWheel) && s.hwnd != 0 {
		procScreenToClient.Call(s.hwnd, uintptr(unsafe.Pointer(&pt)))
	}
	x, y := s.toDIP(pt.X), s.toDIP(pt.Y)

	v := s.embedCapture
	if v != nil && (v.closed || v.delegate == nil) {
		s.embedCapture = nil
		if s.hwnd != 0 {
			if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
				procReleaseCapture.Call()
			}
		}
		v = nil
	}
	if v == nil && s.buttons == 0 {
		if hit := s.embedViewAt(x, y); hit != nil && hit.delegate != nil {
			v = hit
		}
	}

	if v != s.embedHover {
		if h := s.embedHover; h != nil && !h.closed && h.delegate != nil {
			h.delegate.OnMouse(wmMouseLeave, 0, 0, 0, 0)
		}
		s.embedHover = v
	}

	if v == nil || v.closed || v.delegate == nil {
		return false
	}

	keys := loword(wp)
	var data uint32
	switch m {
	case wmMouseWheel, wmMouseHWheel:
		data = uint32(int32(int16(hiword(wp))))
	case wmXButtonDown, wmXButtonUp, wmXButtonDblClk:
		data = uint32(hiword(wp))
	}
	lx, ly := v.toViewPx(pt.X, pt.Y)

	switch m {
	case wmMouseWheel, wmMouseHWheel:
		return v.delegate.OnMouse(m, keys, data, lx, ly)

	case wmMouseMove:
		if !v.delegate.OnMouse(m, keys, data, lx, ly) {
			return false
		}
		if !s.tracking && s.hwnd != 0 {
			tme := trackMouseEvent{Flags: tmeLeaveFlag, Track: s.hwnd}
			tme.Size = uint32(unsafe.Sizeof(tme))
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			s.tracking = true
		}
		// Inform Etch of pointer motion so hovered Etch widgets clear cleanly.
		s.send(driver.SurfaceEvent{Kind: driver.PointerMove, X: x, Y: y, Mods: s.currentModsWithMK(wp)})
		return true

	case wmLButtonDown, wmLButtonDblClk, wmRButtonDown, wmRButtonDblClk, wmMButtonDown, wmMButtonDblClk, wmXButtonDown, wmXButtonDblClk:
		acquiredCapture := false
		if s.embedCapture == nil {
			s.embedCapture = v
			acquiredCapture = true
			if s.hwnd != 0 {
				procSetCapture.Call(s.hwnd)
			}
		}
		if m != wmXButtonDown && m != wmXButtonDblClk {
			button := 0
			switch m {
			case wmRButtonDown, wmRButtonDblClk:
				button = 1
			case wmMButtonDown, wmMButtonDblClk:
				button = 2
			}
			s.send(driver.SurfaceEvent{
				Kind:   driver.ViewPress,
				X:      x,
				Y:      y,
				Button: button,
				Mods:   s.currentModsWithMK(wp),
				View:   v,
			})
		}
		if v.closed || v.delegate == nil {
			if s.embedCapture == v {
				s.embedCapture = nil
				if s.hwnd != 0 {
					if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
						procReleaseCapture.Call()
					}
				}
			}
			return true
		}
		if !v.delegate.IsFocused() {
			v.delegate.Focus()
		}
		if !v.delegate.OnMouse(m, keys, data, lx, ly) {
			if acquiredCapture && s.embedCapture == v {
				s.embedCapture = nil
				if s.hwnd != 0 {
					if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
						procReleaseCapture.Call()
					}
				}
			}
			return false
		}
		return true

	case wmLButtonUp, wmRButtonUp, wmMButtonUp, wmXButtonUp:
		wasCaptured := s.embedCapture == v
		handled := v.delegate.OnMouse(m, keys, data, lx, ly)
		if wasCaptured && keys&mkAnyMouse == 0 {
			s.embedCapture = nil
			if s.hwnd != 0 {
				if capHwnd, _, _ := procGetCapture.Call(); capHwnd == s.hwnd {
					procReleaseCapture.Call()
				}
			}
			// Re-evaluate hover now that capture ended.
			nextHover := s.embedViewAt(x, y)
			if nextHover != nil && nextHover.delegate == nil {
				nextHover = nil
			}
			if nextHover != s.embedHover {
				if h := s.embedHover; h != nil && !h.closed && h.delegate != nil {
					h.delegate.OnMouse(wmMouseLeave, 0, 0, 0, 0)
				}
				s.embedHover = nextHover
			}
		}
		return handled || wasCaptured
	}
	return false
}

// embedMouseLeave informs the currently hovered embedded view that the pointer
// left the surface.
func (s *surface) embedMouseLeave() {
	if h := s.embedHover; h != nil {
		s.embedHover = nil
		if !h.closed && h.delegate != nil {
			h.delegate.OnMouse(wmMouseLeave, 0, 0, 0, 0)
		}
	}
}

// embedCursor applies the cursor desired by the embedded view under the pointer
// (or holding mouse capture) and reports whether it handled WM_SETCURSOR.
func (s *surface) embedCursor() bool {
	v := s.embedCapture
	if v == nil && len(s.embedPlaced) > 0 && s.buttons == 0 {
		if s.hwnd != 0 {
			var pt point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procScreenToClient.Call(s.hwnd, uintptr(unsafe.Pointer(&pt)))
			v = s.embedViewAt(s.toDIP(pt.X), s.toDIP(pt.Y))
		} else {
			v = s.embedHover
		}
	}
	if v != nil && !v.closed && v.delegate != nil {
		if hcur, ok := v.delegate.Cursor(); ok {
			procSetCursor.Call(hcur)
			return true
		}
	}
	return false
}

// embedCursorActive reports whether an embedded view currently owns the cursor
// so surface.SetCursor avoids overwriting it while Etch clears hover state.
func (s *surface) embedCursorActive() bool {
	v := s.embedCapture
	if v == nil {
		v = s.embedHover
	}
	if v == nil || v.closed || v.delegate == nil {
		return false
	}
	_, ok := v.delegate.Cursor()
	return ok
}

// embedInputHost implements driver.ViewInputHost for an embeddedView.
type embedInputHost struct {
	v *embeddedView
}

func (h *embedInputHost) runOnMain(fn func()) {
	if h == nil || h.v == nil || h.v.s == nil || h.v.s.w == nil {
		return
	}
	b := h.v.s.w.b
	if b == nil || b.h == nil || b.IsMainThread() {
		fn()
		return
	}
	b.post(fn)
}

func (h *embedInputHost) NotifyCursorChanged() {
	h.runOnMain(func() {
		v := h.v
		if v == nil || v.closed || v.delegate == nil || v.s == nil || v.s.w == nil || v.s.w.closed {
			return
		}
		if v.s.embedHover == v || v.s.embedCapture == v {
			if hcur, ok := v.delegate.Cursor(); ok {
				procSetCursor.Call(hcur)
			}
		}
	})
}

func (h *embedInputHost) TabOut(back bool) {
	h.runOnMain(func() {
		v := h.v
		if v == nil || v.closed || v.s == nil || v.s.w == nil || v.s.w.closed {
			return
		}
		if v.s.hwnd != 0 && !v.s.w.destroying {
			procSetFocus.Call(v.s.hwnd)
		}
		ev := driver.SurfaceEvent{
			Kind: driver.ViewTabOut,
			Key:  driver.KeyTab,
			View: v,
		}
		if back {
			ev.Mods = driver.ModShift
		}
		v.s.send(ev)
	})
}

func (h *embedInputHost) UnhandledKey(key driver.Key, physical driver.Key, code input.KeyCode, mods driver.Modifiers, repeat bool) {
	h.runOnMain(func() {
		v := h.v
		if v == nil || v.closed || v.s == nil || v.s.w == nil || v.s.w.closed {
			return
		}
		v.s.send(driver.SurfaceEvent{
			Kind:        driver.ViewKey,
			Key:         key,
			PhysicalKey: physical,
			Code:        code,
			Mods:        mods,
			Repeat:      repeat,
			View:        v,
		})
	})
}
