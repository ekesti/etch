package uitest

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	pubgpu "ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/gpu"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// Backend selects the offscreen rendering backend for a TestView.
type Backend string

const (
	// BackendSoftware selects the deterministic CPU software renderer (default when empty).
	BackendSoftware Backend = "software"
	// BackendNoop disables rendering for layout, event, and accessibility-only tests.
	BackendNoop Backend = "noop"
	// BackendMetal selects the macOS Metal offscreen renderer.
	BackendMetal Backend = "metal"
	// BackendVulkan selects the Vulkan offscreen renderer.
	BackendVulkan Backend = "vulkan"
	// BackendD3D12 selects the Windows D3D12 offscreen renderer.
	BackendD3D12 Backend = "d3d12"
)

// BackendFromGPU converts a gfx/gpu.BackendKind to a uitest.Backend.
func BackendFromGPU(kind pubgpu.BackendKind) Backend {
	switch kind {
	case pubgpu.BackendMetal:
		return BackendMetal
	case pubgpu.BackendVulkan:
		return BackendVulkan
	case pubgpu.BackendD3D12:
		return BackendD3D12
	default:
		return BackendSoftware
	}
}

// TestRootOpts configures an isolated virtual-clock L2 test/benchmark harness.
type TestRootOpts struct {
	Width              int
	Height             int
	Scale              float64
	Backend            Backend
	ReducedMotion      *bool
	RespectTextScale   *bool
	CornerStyle        ui.CornerStyle
	Context            context.Context
	DisableTasks       bool
	DisableDiagnostics bool
}

// Harness owns the headless surface, virtual clock, and offscreen renderer
// backing a TestRoot.
type Harness struct {
	surface  *rt.Surface
	renderer gpu.Renderer
	view     *ui.Root

	resources         gpu.Resources
	rdg               gpu.RDGCompiler
	plan              gpu.RDGPlan
	dirtyRects        []geom.RectF
	now               time.Duration
	width             float32
	height            float32
	scale             float32
	pxW               int
	pxH               int
	pending           atomic.Bool
	steppedAny        bool
	renderedAny       bool
	cursor            input.Cursor
	textInput         input.TextInputState
	accessTree        *AccessTree
	announces         []string
	alerts            []string
	lastAnnouncements []string
	lastAlerts        []string
	defs              []DefinitionRecord
	baseEnv           osinput.Env
	hasBaseEnv        bool
	override          EnvOverride
	readbackBuf       []byte
}

// TestRoot pairs a ui.Root with a deterministic virtual-clock Harness.
type TestRoot struct {
	view    *ui.Root
	harness *Harness
	backend Backend
	rootFn  func(*ui.Ctx)
	opts    TestRootOpts
}

// Root returns the underlying *ui.Root driven by tv.
func (tv *TestRoot) Root() *ui.Root {
	if tv == nil {
		return nil
	}
	return tv.view
}

// Harness returns the underlying virtual-clock *Harness backing tv.
func (tv *TestRoot) Harness() *Harness {
	if tv == nil {
		return nil
	}
	return tv.harness
}

// NewTestRoot constructs an isolated virtual-clock TestRoot backed by a
// headless surface and offscreen renderer ("software" by default).
func NewTestRoot(root func(*ui.Ctx), opts TestRootOpts) (*TestRoot, error) {
	w := opts.Width
	if w <= 0 {
		w = 800
	}
	h := opts.Height
	if h <= 0 {
		h = 600
	}
	scale := float32(opts.Scale)
	if scale <= 0 {
		scale = 1
	}
	backend := opts.Backend
	if backend == "" {
		backend = BackendSoftware
	}
	pxW := max(int(math.Round(float64(w)*float64(scale))), 1)
	pxH := max(int(math.Round(float64(h)*float64(scale))), 1)

	var (
		r   gpu.Renderer
		err error
	)
	if backend != BackendNoop && backend != "none" {
		r, err = rt.NewOffscreenRenderer(string(backend), pxW, pxH, scale)
		if err != nil {
			return nil, err
		}
	}

	// Keep rt.Surface's internal renderer nil so Harness drives r.Render with
	// physical pixel dimensions and opts.Resources cleanly.
	surf := rt.NewSurface(nil, float32(w), float32(h), scale)
	if opts.ReducedMotion != nil {
		surf.SetReducedMotion(*opts.ReducedMotion)
	}
	env := osinput.Env{Scale: float64(scale), Focused: true, Active: true}
	if opts.ReducedMotion != nil {
		env.Preferences.ReduceMotion = *opts.ReducedMotion
	}
	surf.SetEnv(env, osinput.EnvAll)

	harness := &Harness{
		surface:    surf,
		renderer:   r,
		width:      float32(w),
		height:     float32(h),
		scale:      scale,
		pxW:        pxW,
		pxH:        pxH,
		baseEnv:    env,
		hasBaseEnv: true,
	}
	harness.pending.Store(true)
	surf.SetWakeFunc(func() {
		harness.pending.Store(true)
	})
	surf.SetDefinitionFunc(func(word string, x, y float64, family string, size float64, weight int, italic bool) bool {
		harness.defs = append(harness.defs, DefinitionRecord{
			Text: word,
			X:    x,
			Y:    y,
			Font: DefinitionFont{Family: family, Size: size, Weight: weight, Italic: italic},
		})
		return true
	})

	vOpts := ui.RootOpts{
		ReducedMotion:    opts.ReducedMotion,
		RespectTextScale: opts.RespectTextScale,
		CornerStyle:      opts.CornerStyle,
		Context:          opts.Context,
		DisableTasks:     opts.DisableTasks,
	}
	v := uibridge.NewView(surf, root, &vOpts).(*ui.Root)
	harness.view = v
	if !opts.DisableDiagnostics {
		v.Dev().SetDiagnostics(true)
	}
	return &TestRoot{
		view:    v,
		harness: harness,
		backend: backend,
		rootFn:  root,
		opts:    opts,
	}, nil
}

// Root returns the *ui.Root owned by h.
func (h *Harness) Root() *ui.Root {
	if h == nil {
		return nil
	}
	return h.view
}

// StepFrame advances the virtual clock by dt, runs L2/L1 frame stepping, and
// renders to the offscreen gpu.Renderer when dirty or on initial frame.
func (h *Harness) StepFrame(dt time.Duration) bool {
	if h == nil || h.view == nil || h.surface == nil {
		return false
	}
	if dt < 0 {
		dt = 0
	}
	h.pending.Store(false)
	h.steppedAny = true
	h.now += dt
	rendered, _ := uibridge.StepFrame(h.view, dt, h.now)
	ann, alt := h.surface.TakeNotices()
	h.announces = append(h.announces, ann...)
	h.alerts = append(h.alerts, alt...)
	h.lastAnnouncements = append(h.lastAnnouncements[:0], ann...)
	h.lastAlerts = append(h.lastAlerts[:0], alt...)
	if h.surface.AccessibilityOn() {
		tree := fromOSAccessTree(h.surface.AccessTree())
		if tree == nil {
			tree = &AccessTree{}
		}
		tree.Announcements = append([]string(nil), ann...)
		tree.Alerts = append([]string(nil), alt...)
		h.accessTree = tree
	} else {
		h.accessTree = nil
	}
	if rendered || !h.renderedAny {
		if h.renderer != nil {
			h.renderScene()
		} else {
			h.renderedAny = true
		}
		return true
	}
	return false
}

func (h *Harness) activeResources() gpu.Resources {
	res := h.resources
	if h.surface != nil {
		sres := h.surface.ResolvedResources()
		if sres.MaskAtlas != nil {
			res.MaskAtlas = sres.MaskAtlas
		}
		if sres.ColorAtlas != nil {
			res.ColorAtlas = sres.ColorAtlas
		}
		if sres.ShapeAtlas != nil {
			res.ShapeAtlas = sres.ShapeAtlas
		}
		if sres.Images != nil {
			res.Images = sres.Images
		}
		if sres.Textures != nil {
			res.Textures = sres.Textures
		}
		if sres.Materials != nil {
			res.Materials = sres.Materials
		}
		if sres.AtlasLocker != nil {
			res.AtlasLocker = sres.AtlasLocker
		}
	}
	return res
}

func (h *Harness) renderScene() {
	if h.renderer == nil || h.surface == nil {
		return
	}
	ws := h.surface.WorkScene()
	age := h.renderer.BufferAge()
	rects, areaFrac, _ := h.surface.CommitDirtyRects(age, h.dirtyRects[:0])
	h.dirtyRects = rects
	ws.DirtyRects = append(ws.DirtyRects[:0], rects...)
	cull := rt.SelectSceneCullMode(h.renderer.Caps(), ws, areaFrac, h.surface.MotionActive())
	vp := geom.RectF{W: float64(h.width), H: float64(h.height)}
	h.rdg.Compile(ws, h.renderer.Caps(), cull, vp, &h.plan)

	stats, err := h.renderer.Render(ws, &h.plan, h.activeResources())
	if err != nil {
		return
	}
	h.surface.RecordFrameStats(stats)
	_ = h.renderer.Present()
	h.renderedAny = true
}

// Advance advances the harness virtual clock without stepping a frame.
func (h *Harness) Advance(dt time.Duration) time.Duration {
	if h == nil {
		return 0
	}
	if dt > 0 {
		h.now += dt
	}
	return h.now
}

// Resize updates logical DIP dimensions and DPI scale on both Surface and Renderer.
func (h *Harness) Resize(w, height int, scale float64) {
	if h == nil || h.surface == nil {
		return
	}
	sc := float32(scale)
	if sc <= 0 {
		sc = h.scale
	}
	h.width, h.height, h.scale = float32(w), float32(height), sc
	h.pxW = max(int(math.Round(float64(w)*float64(sc))), 1)
	h.pxH = max(int(math.Round(float64(height)*float64(sc))), 1)
	h.baseEnv.Scale = float64(sc)
	h.override.Scale = nil
	h.surface.Resize(h.width, h.height, h.scale)
	if h.renderer != nil {
		_ = h.renderer.Resize(h.pxW, h.pxH, h.scale)
	}
	h.pending.Store(true)
}

func (h *Harness) syncScale(sc float32) {
	if h == nil || sc <= 0 || sc == h.scale {
		return
	}
	h.scale = sc
	h.pxW = max(int(math.Round(float64(h.width)*float64(sc))), 1)
	h.pxH = max(int(math.Round(float64(h.height)*float64(sc))), 1)
	if h.renderer != nil {
		_ = h.renderer.Resize(h.pxW, h.pxH, h.scale)
	}
}

// SendEvent dispatches a synthesized Event synchronously to the View.
func (h *Harness) SendEvent(ev Event) EventOutcome {
	if h == nil || h.view == nil {
		return OutcomeIgnored
	}
	if !h.steppedAny {
		h.StepFrame(0)
	}
	osEv := toOSSurfaceEvent(ev)
	if osEv.Timestamp == 0 {
		osEv.Timestamp = h.now
	}
	out := uibridge.DispatchEvent(h.view, osEv)
	h.syncCursorAfterEvent(osEv)
	return EventOutcome(out)
}

func (h *Harness) syncCursorAfterEvent(ev osinput.SurfaceEvent) {
	if h == nil || h.surface == nil {
		return
	}
	switch ev.Kind {
	case osinput.PointerMove, osinput.PointerDown, osinput.PointerUp, osinput.PointerLeave, osinput.PointerCancel, osinput.SurfaceBlur:
		h.cursor = h.surface.HitCursorAtTarget()
	}
}

// Readback reads back the offscreen framebuffer as a fresh slice of tightly packed premultiplied RGBA8 pixels.
func (h *Harness) Readback() (w, height int, rgba []byte) {
	if h == nil {
		return 0, 0, nil
	}
	r := h.renderer
	if r == nil && h.surface != nil {
		tmp, err := rt.NewOffscreenRenderer("software", h.pxW, h.pxH, h.scale)
		if err != nil {
			return 0, 0, nil
		}
		defer tmp.Destroy()
		ws := h.surface.WorkScene()
		vp := geom.RectF{W: float64(h.width), H: float64(h.height)}
		cull := rt.SelectSceneCullMode(tmp.Caps(), ws, 1, false)
		var plan gpu.RDGPlan
		var rdg gpu.RDGCompiler
		rdg.Compile(ws, tmp.Caps(), cull, vp, &plan)
		if _, err := tmp.Render(ws, &plan, h.activeResources()); err != nil {
			return 0, 0, nil
		}
		_ = tmp.Present()
		r = tmp
	}
	w, height, px := gpu.ReadbackPixels(r, h.pxW, h.pxH, &h.readbackBuf)
	if len(px) == 0 {
		return w, height, nil
	}
	return w, height, append([]byte(nil), px...)
}

// SetAccessibility enables or disables accessibility emission on the surface.
func (h *Harness) SetAccessibility(on bool) {
	if h == nil || h.view == nil {
		return
	}
	h.baseEnv.AccessibilityOn = on
	kind := osinput.AccessibilityOff
	if on {
		kind = osinput.AccessibilityOn
	}
	uibridge.DispatchEvent(h.view, osinput.SurfaceEvent{Kind: kind, Timestamp: h.now})
	h.pending.Store(true)
}

// AccessTree returns the latest accessibility tree snapshot if available.
func (h *Harness) AccessTree() (*AccessTree, bool) {
	if h == nil {
		return nil, false
	}
	if h.surface != nil && h.surface.AccessibilityOn() {
		tree := fromOSAccessTree(h.surface.AccessTree())
		if tree == nil {
			tree = &AccessTree{}
		}
		tree.Announcements = append([]string(nil), h.lastAnnouncements...)
		tree.Alerts = append([]string(nil), h.lastAlerts...)
		h.accessTree = tree
		return tree, true
	}
	if h.accessTree == nil {
		return nil, false
	}
	return h.accessTree, true
}

// Announcements returns recorded accessibility announcements.
func (h *Harness) Announcements() []string {
	if h == nil || len(h.announces) == 0 {
		return nil
	}
	return append([]string(nil), h.announces...)
}

// Alerts returns recorded accessibility alerts.
func (h *Harness) Alerts() []string {
	if h == nil || len(h.alerts) == 0 {
		return nil
	}
	return append([]string(nil), h.alerts...)
}

// ClearAnnouncements clears recorded accessibility announcements and alerts.
func (h *Harness) ClearAnnouncements() {
	if h != nil {
		h.announces = h.announces[:0]
		h.alerts = h.alerts[:0]
	}
}

// TextInputState returns the current IME / text input state.
func (h *Harness) TextInputState() input.TextInputState {
	if h == nil {
		return input.TextInputState{}
	}
	if h.surface != nil {
		if ti := h.surface.TextInputState(); ti.Active || ti.Text != "" {
			return ti
		}
	}
	return h.textInput
}

// Cursor returns the active pointer cursor shape.
func (h *Harness) Cursor() input.Cursor {
	if h == nil {
		return 0
	}
	if h.surface != nil && h.surface.Cursor() != 0 {
		return h.surface.Cursor()
	}
	return h.cursor
}

// Definitions returns recorded ShowDefinition invocations.
func (h *Harness) Definitions() []DefinitionRecord {
	if h == nil || len(h.defs) == 0 {
		return nil
	}
	return append([]DefinitionRecord(nil), h.defs...)
}

// FramePending reports whether the harness has a pending frame or active tasks.
func (h *Harness) FramePending() bool {
	if h == nil {
		return false
	}
	return h.pending.Load() || (h.view != nil && h.view.ActiveTasks() > 0)
}

// Close destroys the offscreen renderer.
func (h *Harness) Close() {
	if h != nil && h.renderer != nil {
		h.renderer.Destroy()
		h.renderer = nil
	}
}

func (tv *TestRoot) StepFrame(dt time.Duration) bool { return tv.harness.StepFrame(dt) }

// IdleStatus summarizes active work preventing a view from settling idle.
type IdleStatus struct {
	Idle                    bool
	ActiveChannels          int
	ActiveInteractiveLeases int
	PendingScopes           int
	ActiveTasks             int
	ActiveTimers            int
}

// IdleStatus returns the view's current idle/activity counters.
func (tv *TestRoot) IdleStatus() IdleStatus {
	if tv == nil || tv.view == nil || uibridge.AuditIdle == nil {
		return IdleStatus{Idle: true}
	}
	r := uibridge.AuditIdle(tv.view)
	return IdleStatus{
		Idle:                    r.Idle,
		ActiveChannels:          r.ActiveChannels,
		ActiveInteractiveLeases: r.ActiveInteractiveLeases,
		PendingScopes:           r.PendingScopes,
		ActiveTasks:             r.ActiveTasks,
		ActiveTimers:            r.ActiveTimers,
	}
}

// Settle steps frames until idle or maxFrames (default 60) is reached, returning
// the number of frames stepped.
func (tv *TestRoot) Settle(maxFrames ...int) int {
	if tv == nil || tv.harness == nil {
		return 0
	}
	limit := 60
	if len(maxFrames) > 0 && maxFrames[0] > 0 {
		limit = maxFrames[0]
	}
	stepped := 0
	for i := 0; i < limit; i++ {
		if !tv.StepFrame(16 * time.Millisecond) {
			break
		}
		stepped++
	}
	return stepped
}

func (tv *TestRoot) Advance(dt time.Duration) time.Duration {
	return tv.harness.Advance(dt)
}
func (tv *TestRoot) Resize(w, h int, scale float64) { tv.harness.Resize(w, h, scale) }
func (tv *TestRoot) SendEvent(ev Event) EventOutcome {
	return tv.harness.SendEvent(ev)
}
func (tv *TestRoot) Readback() (w, h int, rgba []byte) { return tv.harness.Readback() }

func (tv *TestRoot) Close() {
	if tv == nil {
		return
	}
	if tv.view != nil {
		tv.view.Detach()
	}
	if tv.harness != nil {
		tv.harness.Close()
	}
}

// AuditRebuildParity renders a fresh full rebuild from scratch at current state and compares
// pixel output against tv's incremental state, allowing per-channel deltas up to maxDelta.
func (tv *TestRoot) AuditRebuildParity(maxDelta float64) error {
	w, hPx, got := tv.Readback()
	if w <= 0 || hPx <= 0 || len(got) == 0 {
		return tv.view.Dev().AuditParity(maxDelta)
	}
	sc := float64(tv.harness.surface.Scale())
	if sc <= 0 {
		sc = 1
	}
	dipW := max(int(float64(w)/sc+0.5), 1)
	dipH := max(int(float64(hPx)/sc+0.5), 1)
	fresh, err := NewTestRoot(tv.rootFn, TestRootOpts{
		Width:              dipW,
		Height:             dipH,
		Scale:              sc,
		Backend:            tv.backend,
		ReducedMotion:      tv.opts.ReducedMotion,
		RespectTextScale:   tv.opts.RespectTextScale,
		CornerStyle:        tv.opts.CornerStyle,
		DisableTasks:       true,
		DisableDiagnostics: true,
	})
	if err != nil {
		return err
	}
	defer fresh.Close()
	fresh.harness.surface.SetEnv(tv.harness.surface.Env(), osinput.EnvAll)
	fresh.StepFrame(0)
	_, _, want := fresh.Readback()
	tol := int(math.Max(math.Round(maxDelta), 0))
	return comparePixels("ui-incremental-vs-full", got, want, w, hPx, tol)
}

func comparePixels(label string, got, want []byte, w, h, maxDelta int) error {
	need := w * h * 4
	if len(got) < need || len(want) < need {
		return fmt.Errorf("%s: short pixel buffer got=%d want=%d need=%d", label, len(got), len(want), need)
	}
	for y := 0; y < h; y++ {
		row := y * w * 4
		for x := 0; x < w; x++ {
			i := row + x*4
			for ch := 0; ch < 4; ch++ {
				d := int(got[i+ch]) - int(want[i+ch])
				if d < 0 {
					d = -d
				}
				if d > maxDelta {
					return fmt.Errorf("%s: pixel mismatch at (%d,%d) ch=%d got=%v want=%v (delta=%d > %d)",
						label, x, y, ch, got[i:i+4], want[i:i+4], d, maxDelta)
				}
			}
		}
	}
	return nil
}
