package offscreen

import (
	"errors"
	"math"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/sys/transfer"
	"ekesti.dev/etch/ui"
)

// OffscreenViewOptions configures a headless / 3D-mapped OffscreenView.
type OffscreenViewOptions struct {
	Backend        string
	Renderer       gpu.Renderer
	Resources      gpu.Resources
	Width          float64
	Height         float64
	Scale          float32
	Env            input.Env
	ViewOptions    ui.RootOpts
	Post           func(func())
	OnRequestFrame func()
	OnReady        func()
	OnCursor       func(input.Cursor)
	OnTextInput    func(input.TextInputState)
	OnAccessDelta  func(*input.AccessDelta)
	OnAccessTree   func(*input.AccessTree)
}

// OffscreenView pairs a retained ui.View with a headless L1 rt.Surface and L0 gpu.Renderer
// supporting input routing, cursor tracking, readback, and zero-copy texture export.
type OffscreenView struct {
	v           *ui.Root
	surf        *rt.Surface
	renderer    gpu.Renderer
	ownRenderer bool
	resources   gpu.Resources
	opts        OffscreenViewOptions

	rdg        gpu.RDGCompiler
	plan       gpu.RDGPlan
	dirtyRects []geom.RectF

	width, height float64
	scale         float32
	pxW, pxH      int
	now           time.Duration
	needsFrame    atomic.Bool
	readyFired    bool
	cursor        input.Cursor
	readbackBuf   []byte
	initErr       error
}

// NewOffscreenViewE constructs a ui.View bound to a headless offscreen Surface and Renderer,
// returning an error if creating the requested offscreen renderer fails.
func NewOffscreenViewE(root func(*ui.Ctx), opts OffscreenViewOptions) (*OffscreenView, error) {
	ov, err := newOffscreenView(root, opts, true)
	if err != nil {
		return nil, err
	}
	return ov, nil
}

// NewOffscreenView constructs a ui.View bound to a headless offscreen Surface and Renderer.
func NewOffscreenView(root func(*ui.Ctx), opts OffscreenViewOptions) *OffscreenView {
	ov, _ := newOffscreenView(root, opts, false)
	return ov
}

func newOffscreenView(root func(*ui.Ctx), opts OffscreenViewOptions, failOnErr bool) (*OffscreenView, error) {
	w := opts.Width
	if w <= 0 {
		w = 800
	}
	h := opts.Height
	if h <= 0 {
		h = 600
	}
	scale := opts.Scale
	if scale <= 0 {
		if opts.Env.Scale > 0 {
			scale = float32(opts.Env.Scale)
		} else {
			scale = 1
		}
	}
	pxW := max(int(math.Round(w*float64(scale))), 1)
	pxH := max(int(math.Round(h*float64(scale))), 1)

	r := opts.Renderer
	ownRenderer := false
	var initErr error
	if r == nil {
		created, err := rt.NewOffscreenRenderer(opts.Backend, pxW, pxH, scale)
		if err != nil {
			if failOnErr {
				return nil, err
			}
			initErr = err
		} else {
			r = created
			ownRenderer = true
		}
	}

	// Keep surf's internal renderer nil so OffscreenView drives r.Render with opts.Resources
	// (including external TextureRegistry / ImageCache) and physical pixel dimensions.
	surf := rt.NewSurface(nil, float32(w), float32(h), scale)
	env := opts.Env
	env.Scale = float64(scale)

	ov := &OffscreenView{surf: surf, renderer: r, ownRenderer: ownRenderer, resources: opts.Resources, opts: opts, width: w, height: h, scale: scale, pxW: pxW, pxH: pxH, initErr: initErr}
	ov.needsFrame.Store(true)

	var hostSurf driver.Surface = &offscreenHostSurface{ov: ov}
	if opts.OnAccessDelta != nil {
		hostSurf = &offscreenDeltaHostSurface{offscreenHostSurface: offscreenHostSurface{ov: ov}}
	}
	surf.AttachConn(&content.Conn{
		Surface: hostSurf,
		Host:    hostSurf,
		Env:     env,
		Post:    opts.Post,
	})
	surf.SetEnv(env, input.EnvAll)
	surf.SetResources(opts.Resources)

	surf.SetWakeFunc(ov.markNeedsFrame)

	wrappedRoot := root
	if opts.Resources.Textures != nil && root != nil {
		reg := opts.Resources.Textures
		wrappedRoot = func(c *ui.Ctx) {
			ProvideTextureRegistry(c, reg, func() {
				root(c)
			})
		}
	}
	ov.v = uibridge.NewView(surf, wrappedRoot, &opts.ViewOptions).(*ui.Root)
	return ov, initErr
}

// Err returns any renderer initialization error encountered by NewOffscreenView.
func (o *OffscreenView) Err() error {
	if o == nil {
		return nil
	}
	return o.initErr
}

// View returns the underlying retained ui.View.
func (o *OffscreenView) View() *ui.Root {
	if o != nil {
		return o.v
	}
	return nil
}
func (o *OffscreenView) Surface() *rt.Surface {
	if o != nil {
		return o.surf
	}
	return nil
}
func (o *OffscreenView) Renderer() gpu.Renderer {
	if o != nil {
		return o.renderer
	}
	return nil
}

// Render steps one frame on the offscreen view and renders it to the offscreen gpu.Renderer.
func (o *OffscreenView) Render() {
	if o == nil || o.v == nil || o.surf == nil {
		return
	}
	o.needsFrame.Store(false)
	o.now += 16 * time.Millisecond
	rendered, _ := uibridge.StepFrame(o.v, 16*time.Millisecond, o.now)
	if rendered || !o.readyFired {
		o.renderScene()
	}
}

func (o *OffscreenView) renderScene() {
	if o.renderer == nil || o.surf == nil {
		return
	}
	ws := o.surf.WorkScene()
	age := o.renderer.BufferAge()
	rects, areaFrac, _ := o.surf.ResolveDirtyRects(age, o.dirtyRects[:0])
	o.dirtyRects = rects
	ws.DirtyRects = append(ws.DirtyRects[:0], rects...)
	cull := rt.SelectSceneCullMode(o.renderer.Caps(), ws, areaFrac, false)
	vp := geom.RectF{W: o.width, H: o.height}
	o.rdg.Compile(ws, o.renderer.Caps(), cull, vp, &o.plan)

	stats, err := o.renderer.Render(ws, &o.plan, o.surf.ResolvedResources())
	if err != nil {
		if errors.Is(err, gpu.ErrFrameSkipped) {
			o.surf.MarkFrameSkipped()
			o.needsFrame.Store(true)
		}
		return
	}
	if err := o.renderer.Present(); err != nil {
		if errors.Is(err, gpu.ErrFrameSkipped) {
			o.surf.MarkFrameSkipped()
			o.needsFrame.Store(true)
		}
		return
	}
	o.surf.CommitDirty()
	o.surf.LastStats = stats
	if !o.readyFired {
		o.readyFired = true
		if o.opts.OnReady != nil {
			o.opts.OnReady()
		}
	}
}

// NeedsFrame reports whether the offscreen view has pending dirty work or motion.
func (o *OffscreenView) NeedsFrame() bool {
	return o != nil && o.surf != nil && o.needsFrame.Load()
}

// ExportTexture returns a zero-copy GPU or software descriptor for the rendered surface.
func (o *OffscreenView) ExportTexture() (gpu.ExternalTextureDesc, bool) {
	if exp, ok := o.Renderer().(gpu.OffscreenTargetExporter); ok {
		return exp.ExportOffscreenTexture()
	}
	return gpu.ExternalTextureDesc{}, false
}

// ExportPassTexture returns a zero-copy descriptor for an ExportLayer subtree pass.
func (o *OffscreenView) ExportPassTexture(exportID uint16) (gpu.ExternalTextureDesc, bool) {
	if exp, ok := o.Renderer().(gpu.ExportPassReader); ok {
		return exp.ExportPassTexture(exportID)
	}
	return gpu.ExternalTextureDesc{}, false
}

// Readback captures the rendered surface as tightly packed RGBA8 pixels.
func (o *OffscreenView) Readback() (width, height int, rgba []byte) {
	if o == nil || o.renderer == nil {
		return 0, 0, nil
	}
	return gpu.ReadbackPixels(o.renderer, o.pxW, o.pxH, &o.readbackBuf)
}

// ReadbackExportPass captures an ExportLayer subtree pass as RGBA8 pixels.
func (o *OffscreenView) ReadbackExportPass(exportID uint16, dst []byte) (stride, width, height int, ok bool) {
	if exp, ok := o.Renderer().(gpu.ExportPassReader); ok {
		return exp.ReadbackExportPass(exportID, dst)
	}
	return 0, 0, 0, false
}

// DispatchEvent forwards a synthesized input.SurfaceEvent to the offscreen view.
func (o *OffscreenView) DispatchEvent(ev input.SurfaceEvent) input.EventOutcome {
	if o == nil || o.v == nil {
		return input.OutcomeIgnored
	}
	out := uibridge.DispatchEvent(o.v, ev)
	o.syncCursorAfterEvent(ev)
	return out
}

func (o *OffscreenView) syncCursorAfterEvent(ev input.SurfaceEvent) {
	if o == nil || o.surf == nil {
		return
	}
	switch ev.Kind {
	case input.PointerMove, input.PointerDown, input.PointerUp, input.PointerLeave, input.PointerCancel, input.SurfaceBlur:
		if cur := o.surf.HitCursorAtTarget(); cur != o.cursor {
			o.cursor = cur
			if o.opts.OnCursor != nil {
				o.opts.OnCursor(cur)
			}
		}
	}
}

// Resize updates logical DIP size and DPI scale on the offscreen view.
func (o *OffscreenView) Resize(widthDIP, heightDIP float64, scale float32) {
	if o == nil || o.surf == nil || widthDIP <= 0 || heightDIP <= 0 {
		return
	}
	if scale <= 0 {
		scale = o.scale
	}
	prevScale := o.scale
	o.width, o.height, o.scale = widthDIP, heightDIP, scale
	o.pxW = max(int(math.Round(widthDIP*float64(scale))), 1)
	o.pxH = max(int(math.Round(heightDIP*float64(scale))), 1)
	// Resize surface before SetEnv so SetEnv observes the updated scale and does not
	// recursively re-invoke Surface.Resize with stale dimensions.
	o.surf.Resize(float32(widthDIP), float32(heightDIP), scale)
	if scale != prevScale || o.surf.Env().Scale != float64(scale) {
		env := o.surf.Env()
		env.Scale = float64(scale)
		o.surf.SetEnv(env, input.EnvScale)
	}
	if o.renderer != nil {
		if err := o.renderer.Resize(o.pxW, o.pxH, scale); err != nil {
			o.surf.Dirty().MarkFull()
			o.surf.WorkScene().FullPoolDirty = true
		}
	}
	o.needsFrame.Store(true)
}

// SetAccessibility toggles assistive technology sync on the offscreen view.
func (o *OffscreenView) SetAccessibility(enabled bool) {
	if o == nil || o.v == nil {
		return
	}
	kind := input.AccessibilityOff
	if enabled {
		kind = input.AccessibilityOn
	}
	uibridge.DispatchEvent(o.v, input.SurfaceEvent{Kind: kind})
}

func (o *OffscreenView) markNeedsFrame() {
	if o == nil || o.surf == nil {
		return
	}
	o.needsFrame.Store(true)
	if o.opts.OnRequestFrame != nil {
		o.opts.OnRequestFrame()
	}
}

type offscreenHostSurface struct {
	ov *OffscreenView
}

func (h *offscreenHostSurface) Caps() driver.HostCaps        { return 0 }
func (h *offscreenHostSurface) Native() driver.SurfaceNative { return driver.SurfaceNative{} }
func (h *offscreenHostSurface) Size() (width, height, scale float64) {
	if h.ov == nil {
		return 0, 0, 1
	}
	return h.ov.width, h.ov.height, float64(h.ov.scale)
}
func (h *offscreenHostSurface) RefreshRate() float64               { return 60 }
func (h *offscreenHostSurface) Occluded() bool                     { return false }
func (h *offscreenHostSurface) WideGamut() bool                    { return false }
func (h *offscreenHostSurface) ShowsMaterial() bool                { return false }
func (h *offscreenHostSurface) RequestFrame(driver.FrameUrgency)   { h.ov.markNeedsFrame() }
func (h *offscreenHostSurface) FrameNow()                          { h.ov.markNeedsFrame() }
func (h *offscreenHostSurface) SetFrameRate(float64)               {}
func (h *offscreenHostSurface) SetResidency(driver.ResidencyTier)  {}
func (h *offscreenHostSurface) SetBackground(driver.Color)         {}
func (h *offscreenHostSurface) SetOpaque(bool)                     {}
func (h *offscreenHostSurface) FirstFrame()                        {}
func (h *offscreenHostSurface) PresentPixels([]byte, int, int, int) {}
func (h *offscreenHostSurface) SetCursor(c driver.Cursor) {
	if h.ov != nil && c != h.ov.cursor {
		h.ov.cursor = c
		if h.ov.opts.OnCursor != nil {
			h.ov.opts.OnCursor(c)
		}
	}
}
func (h *offscreenHostSurface) SetTextInput(t driver.TextInputState) {
	if h.ov != nil && h.ov.opts.OnTextInput != nil {
		h.ov.opts.OnTextInput(t)
	}
}
func (h *offscreenHostSurface) UpdateAccessibility(tree *driver.AccessTree) {
	if h.ov != nil && h.ov.opts.OnAccessTree != nil {
		h.ov.opts.OnAccessTree(tree)
	}
}
func (h *offscreenHostSurface) StartDataDrag(driver.DragRequest) {}
func (h *offscreenHostSurface) CancelDataDrag()                  {}
func (h *offscreenHostSurface) SetDropFormats([]transfer.Format) {}

type offscreenDeltaHostSurface struct {
	offscreenHostSurface
}

func (h *offscreenDeltaHostSurface) ApplyAccessibilityDelta(delta *driver.AccessDelta) {
	if h.ov == nil {
		return
	}
	if h.ov.opts.OnAccessDelta != nil {
		h.ov.opts.OnAccessDelta(delta)
	}
	if h.ov.opts.OnAccessTree != nil {
		h.ov.opts.OnAccessTree(h.ov.AccessTree())
	}
}

func (o *OffscreenView) Cursor() input.Cursor {
	if o == nil {
		return 0
	}
	return o.cursor
}
func (o *OffscreenView) TextInputState() input.TextInputState {
	if o == nil || o.surf == nil {
		return input.TextInputState{}
	}
	return o.surf.TextInputState()
}
func (o *OffscreenView) AccessTree() *input.AccessTree {
	if o == nil || o.surf == nil {
		return nil
	}
	return o.surf.AccessTree()
}

// Close detaches the View, destroys the Surface, and destroys an owned offscreen gpu.Renderer cleanly.
func (o *OffscreenView) Close() {
	if o == nil {
		return
	}
	o.needsFrame.Store(false)
	if o.surf != nil {
		o.surf.SetWakeFunc(nil)
		o.surf.AttachConn(nil)
	}
	if o.v != nil {
		o.v.Detach()
		o.v = nil
	}
	if o.surf != nil {
		o.surf.Destroy()
		o.surf = nil
	}
	if o.ownRenderer && o.renderer != nil {
		o.renderer.Destroy()
	}
	o.renderer = nil
	o.ownRenderer = false
	o.readbackBuf = nil
	o.dirtyRects = nil
}

// SurfaceMap maps 3D rays or projected 2D coordinates into local DIP coordinates
// inside an OffscreenView (UI-in-3D pointer/ray-cast picking).
type SurfaceMap interface {
	MapRay(origin, dir [3]float64) (xDIP, yDIP, t float64, hit bool)
	MapPoint(screenX, screenY float64) (xDIP, yDIP float64, hit bool)
}

// PlanarSurfaceMap maps rays onto an oriented 3D rectangle defined by top-left
// Origin, top-edge vector UAxis, and left-edge vector VAxis (U right, V down).
// The front face normal is cross(VAxis, UAxis) in right-handed coordinates.
type PlanarSurfaceMap struct {
	Origin      [3]float64
	UAxis       [3]float64
	VAxis       [3]float64
	WidthDIP    float64
	HeightDIP   float64
	DoubleSided bool
}

func cross3(a, b [3]float64) [3]float64 {
	return [3]float64{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func dot3(a, b [3]float64) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

func (m *PlanarSurfaceMap) rayUV(origin, dir [3]float64, cullBack bool) (u, v, t float64, ok bool) {
	if m == nil || m.WidthDIP <= 0 || m.HeightDIP <= 0 {
		return 0, 0, 0, false
	}
	if cullBack && dot3(dir, cross3(m.VAxis, m.UAxis)) >= 0 {
		return 0, 0, 0, false
	}
	pvec := cross3(dir, m.VAxis)
	det := dot3(m.UAxis, pvec)
	if math.Abs(det) < 1e-9 {
		return 0, 0, 0, false
	}
	invDet := 1.0 / det
	tvec := [3]float64{origin[0] - m.Origin[0], origin[1] - m.Origin[1], origin[2] - m.Origin[2]}
	qvec := cross3(tvec, m.UAxis)
	return dot3(tvec, pvec) * invDet, dot3(dir, qvec) * invDet, dot3(m.VAxis, qvec) * invDet, true
}

// MapRay intersects the ray origin + t*dir (t >= 0) with the planar quad.
func (m *PlanarSurfaceMap) MapRay(origin, dir [3]float64) (xDIP, yDIP, t float64, hit bool) {
	const uvEps = 1e-6
	u, v, t, ok := m.rayUV(origin, dir, !m.DoubleSided)
	if !ok || u < -uvEps || u > 1+uvEps || v < -uvEps || v > 1+uvEps || t < -uvEps {
		return 0, 0, 0, false
	}
	return min(max(u, 0), 1) * m.WidthDIP, min(max(v, 0), 1) * m.HeightDIP, max(t, 0), true
}

// MapPoint returns false on 3D planar maps; project through the camera into MapRay instead.
func (*PlanarSurfaceMap) MapPoint(_, _ float64) (float64, float64, bool) {
	return 0, 0, false
}

// ProjectiveSurfaceMap maps 2D screen/window points onto a perspective-warped
// screen quad (Corners ordered top-left, top-right, bottom-right, bottom-left)
// into local DIP coordinates via exact 3x3 inverse planar homography.
type ProjectiveSurfaceMap struct {
	Corners   [4][2]float64
	WidthDIP  float64
	HeightDIP float64
}

func (m *ProjectiveSurfaceMap) inverseHomography() ([9]float64, bool) {
	x0, y0 := m.Corners[0][0], m.Corners[0][1]
	x1, y1 := m.Corners[1][0], m.Corners[1][1]
	x2, y2 := m.Corners[2][0], m.Corners[2][1]
	x3, y3 := m.Corners[3][0], m.Corners[3][1]

	dx1 := x1 - x2
	dx2 := x3 - x2
	dx3 := x0 - x1 + x2 - x3
	dy1 := y1 - y2
	dy2 := y3 - y2
	dy3 := y0 - y1 + y2 - y3

	detG := dx1*dy2 - dy1*dx2
	if math.Abs(detG) < 1e-12 {
		return [9]float64{}, false
	}
	g := (dx3*dy2 - dy3*dx2) / detG
	h := (dx1*dy3 - dy1*dx3) / detG

	a := x1 - x0 + g*x1
	b := x3 - x0 + h*x3
	c := x0
	d := y1 - y0 + g*y1
	e := y3 - y0 + h*y3
	f := y0

	m00 := e*1 - f*h
	m01 := c*h - b*1
	m02 := b*f - c*e
	m10 := f*g - d*1
	m11 := a*1 - c*g
	m12 := c*d - a*f
	m20 := d*h - e*g
	m21 := b*g - a*h
	m22 := a*e - b*d
	det := a*m00 + b*m10 + c*m20
	if math.Abs(det) < 1e-12 {
		return [9]float64{}, false
	}
	inv := 1.0 / det
	return [9]float64{
		m00 * inv, m01 * inv, m02 * inv,
		m10 * inv, m11 * inv, m12 * inv,
		m20 * inv, m21 * inv, m22 * inv,
	}, true
}

func (m *ProjectiveSurfaceMap) projectUV(sx, sy float64) (u, v float64, ok bool) {
	if m == nil || m.WidthDIP <= 0 || m.HeightDIP <= 0 {
		return 0, 0, false
	}
	inv, ok := m.inverseHomography()
	if !ok {
		return 0, 0, false
	}
	w := inv[6]*sx + inv[7]*sy + inv[8]
	if math.Abs(w) < 1e-12 {
		return 0, 0, false
	}
	return (inv[0]*sx + inv[1]*sy + inv[2]) / w, (inv[3]*sx + inv[4]*sy + inv[5]) / w, true
}

// MapPoint unprojects (screenX, screenY) onto local DIP coordinates inside the quad.
func (m *ProjectiveSurfaceMap) MapPoint(screenX, screenY float64) (xDIP, yDIP float64, hit bool) {
	const uvEps = 1e-6
	u, v, ok := m.projectUV(screenX, screenY)
	if !ok || u < -uvEps || u > 1+uvEps || v < -uvEps || v > 1+uvEps {
		return 0, 0, false
	}
	return min(max(u, 0), 1) * m.WidthDIP, min(max(v, 0), 1) * m.HeightDIP, true
}

// MapRay returns false on 2D projective maps.
func (*ProjectiveSurfaceMap) MapRay(_, _ [3]float64) (float64, float64, float64, bool) {
	return 0, 0, 0, false
}

// SurfaceRouteTarget pairs a spatial SurfaceMap with its destination OffscreenView.
type SurfaceRouteTarget struct {
	View *OffscreenView
	Map  SurfaceMap
}

// SurfaceInputRouter dispatches 3D ray-cast and projected 2D pointer/keyboard
// events across multiple OffscreenView targets with hover, pointer capture,
// and keyboard focus tracking.
type SurfaceInputRouter struct {
	targets    []SurfaceRouteTarget
	hoverIdx   int
	captureIdx int
	focusIdx   int
}

func NewSurfaceInputRouter() *SurfaceInputRouter {
	return &SurfaceInputRouter{hoverIdx: -1, captureIdx: -1, focusIdx: -1}
}
func (r *SurfaceInputRouter) Add(view *OffscreenView, m SurfaceMap) int {
	r.targets = append(r.targets, SurfaceRouteTarget{View: view, Map: m})
	return len(r.targets) - 1
}
func (r *SurfaceInputRouter) HoveredIndex() int {
	if r != nil {
		return r.hoverIdx
	}
	return -1
}
func (r *SurfaceInputRouter) FocusedIndex() int {
	if r != nil {
		return r.focusIdx
	}
	return -1
}

func (r *SurfaceInputRouter) pickRay(origin, dir [3]float64) (idx int, x, y float64, ok bool) {
	bestIdx, bestT := -1, math.Inf(1)
	var bestX, bestY float64
	for i, tgt := range r.targets {
		if tgt.View != nil && tgt.Map != nil {
			if lx, ly, t, hit := tgt.Map.MapRay(origin, dir); hit && t < bestT {
				bestIdx, bestT, bestX, bestY = i, t, lx, ly
			}
		}
	}
	return bestIdx, bestX, bestY, bestIdx >= 0
}
func (r *SurfaceInputRouter) pickPoint(sx, sy float64) (idx int, x, y float64, ok bool) {
	for i := len(r.targets) - 1; i >= 0; i-- {
		if tgt := r.targets[i]; tgt.View != nil && tgt.Map != nil {
			if lx, ly, hit := tgt.Map.MapPoint(sx, sy); hit {
				return i, lx, ly, true
			}
		}
	}
	return -1, 0, 0, false
}

func (r *SurfaceInputRouter) dispatchMappedPointer(idx int, x, y float64, ev input.SurfaceEvent) input.EventOutcome {
	if idx != r.hoverIdx {
		if r.hoverIdx >= 0 && r.hoverIdx < len(r.targets) && r.targets[r.hoverIdx].View != nil {
			leave := ev
			leave.Kind = input.PointerLeave
			r.targets[r.hoverIdx].View.DispatchEvent(leave)
		}
		r.hoverIdx = idx
	}
	if idx < 0 || idx >= len(r.targets) || r.targets[idx].View == nil {
		return input.OutcomeIgnored
	}
	ev.X = x
	ev.Y = y
	return r.targets[idx].View.DispatchEvent(ev)
}

// RouteRay dispatches a pointer event cast along 3D ray origin + t*dir.
func (r *SurfaceInputRouter) RouteRay(origin, dir [3]float64, ev input.SurfaceEvent) input.EventOutcome {
	return r.routeMapped(
		ev,
		func(tgt SurfaceRouteTarget) (float64, float64, bool) {
			if pm, ok := tgt.Map.(*PlanarSurfaceMap); ok {
				u, v, t, ok := pm.rayUV(origin, dir, false)
				if !ok || t < -1e-6 {
					return 0, 0, false
				}
				return u * pm.WidthDIP, v * pm.HeightDIP, true
			}
			x, y, _, ok := tgt.Map.MapRay(origin, dir)
			return x, y, ok
		},
		func() (int, float64, float64, bool) { return r.pickRay(origin, dir) },
	)
}

// RoutePoint dispatches a pointer event at 2D screen coordinates (screenX, screenY).
func (r *SurfaceInputRouter) RoutePoint(screenX, screenY float64, ev input.SurfaceEvent) input.EventOutcome {
	return r.routeMapped(
		ev,
		func(tgt SurfaceRouteTarget) (float64, float64, bool) {
			if pm, ok := tgt.Map.(*ProjectiveSurfaceMap); ok {
				u, v, ok := pm.projectUV(screenX, screenY)
				return u * pm.WidthDIP, v * pm.HeightDIP, ok
			}
			return tgt.Map.MapPoint(screenX, screenY)
		},
		func() (int, float64, float64, bool) { return r.pickPoint(screenX, screenY) },
	)
}

func (r *SurfaceInputRouter) routeMapped(
	ev input.SurfaceEvent,
	mapCaptured func(SurfaceRouteTarget) (float64, float64, bool),
	pick func() (int, float64, float64, bool),
) input.EventOutcome {
	if r == nil {
		return input.OutcomeIgnored
	}
	if r.captureIdx >= 0 && r.captureIdx < len(r.targets) {
		tgt := r.targets[r.captureIdx]
		releaseCapture := ev.Kind == input.PointerCancel || (ev.Kind == input.PointerUp && ev.Buttons == 0)
		var out input.EventOutcome
		if tgt.Map != nil && tgt.View != nil {
			if x, y, ok := mapCaptured(tgt); ok {
				ev.X, ev.Y = x, y
				out = tgt.View.DispatchEvent(ev)
			} else if releaseCapture {
				// Emit PointerCancel (never PointerUp at a stale coordinate) so the
				// captured view clears pressed/captured state without firing a false OnClick.
				cancelEv := ev
				cancelEv.Kind = input.PointerCancel
				cancelEv.Buttons = 0
				out = tgt.View.DispatchEvent(cancelEv)
			}
		}
		if releaseCapture {
			r.captureIdx = -1
			if hitIdx, hx, hy, hitOK := pick(); hitOK {
				if hitIdx != r.hoverIdx {
					moveEv := ev
					moveEv.Kind = input.PointerMove
					r.dispatchMappedPointer(hitIdx, hx, hy, moveEv)
				}
			} else {
				r.dispatchMappedPointer(-1, 0, 0, ev)
			}
		}
		return out
	}

	idx, x, y, hit := pick()
	if !hit {
		return r.dispatchMappedPointer(-1, 0, 0, ev)
	}
	if ev.Kind == input.PointerDown {
		r.captureIdx, r.focusIdx = idx, idx
	}
	return r.dispatchMappedPointer(idx, x, y, ev)
}

// RouteFocusEvent forwards keyboard/IME events to the currently focused target
// (falling back to the first target if none was explicitly clicked).
func (r *SurfaceInputRouter) RouteFocusEvent(ev input.SurfaceEvent) input.EventOutcome {
	if r == nil || len(r.targets) == 0 {
		return input.OutcomeIgnored
	}
	idx := r.focusIdx
	if idx < 0 || idx >= len(r.targets) {
		idx = 0
	}
	if r.targets[idx].View == nil {
		return input.OutcomeIgnored
	}
	return r.targets[idx].View.DispatchEvent(ev)
}
