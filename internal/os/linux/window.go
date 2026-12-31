//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"fmt"
	"time"

	"ekesti.dev/wlx"
	wlloop "ekesti.dev/wlx/loop"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wlr"
	"ekesti.dev/wlx/proto/wp"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	wlshm "ekesti.dev/wlx/shm"
	wlsurf "ekesti.dev/wlx/surface"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

type windowRole uint8

const (
	roleNone windowRole = iota
	roleToplevel
	rolePopup
	roleLayer
)

type window struct {
	b    *Backend
	id   uint64
	opts *driver.WindowOptions
	h    driver.WindowHandler
	role windowRole

	// Wayland protocol objects.
	surface         core.Surface
	xdgSurface      wlxdg.Surface
	xdgToplevel     wlxdg.Toplevel
	xdgPopup        wlxdg.Popup
	layerSurface    wlr.LayerSurfaceV1
	decoration      wlxdg.ToplevelDecorationV1
	fractionalScale wp.FractionalScaleV1
	viewport        wp.Viewport
	frameCallback   core.Callback
	unmapSync       core.Callback

	// Geometry and window state.
	title       string
	width       int
	height      int
	normalW     int
	normalH     int
	scale       float64 // exact scale factor (e.g. 1.0, 1.25, 1.5, 2.0)
	minSize     driver.Size
	maxSize     driver.Size
	configured  bool
	visible     bool
	focused     bool
	minimized   bool
	maximized   bool
	fullscreen  bool
	tiled       bool
	suspended   bool
	appHid      bool
	resizable   bool
	movable     bool
	minimizable bool
	maximizable bool
	closable    bool
	level       driver.WindowLevel
	hasShadow   bool
	opacity     float64
	ignoreMouse bool
	opaque      bool
	closed      bool

	// Input region and layer-shell placement.
	inputRegion    []driver.Rect
	hasInputRegion bool
	layerX         int
	layerY         int
	hasLayerPos    bool
	isOverlay      bool

	// Pending xdg_toplevel / xdg_popup / decoration configure state.
	pendingW      int
	pendingH      int
	pendingMax    bool
	pendingFS     bool
	pendingAct    bool
	pendingTiled  bool
	pendingSusp   bool
	pendingConf   bool
	csdMode       bool
	pendingCSD    bool
	hasPendingCSD bool

	// Frame pacing, unmap/remap handshake, cursor, and IME state.
	frameRequested   bool
	frameImmediate   bool
	framePacedWake   bool
	frameDeferred    bool
	firstFrameDone   bool
	unmapped         bool
	vulkanPresent    bool
	armedThisPresent bool
	pendingShow      bool
	pendingShowAct   bool
	cursor           driver.Cursor
	resizeEdge       uint32
	textInputState   driver.TextInputState
	textInputGen     uint64
	lastIMESurr      string
	lastIMECur       int
	lastIMEAnc       int
	hasLastIMESurr   bool
	dropFormats      []transfer.Format
	flyoutSpec       driver.Flyout
	hasFlyoutSpec    bool
	flyoutSize       driver.Size
	popupParent      *window
	idleTimer        *wlloop.Timer
	idleTimerFn      func()
	hasGrab          bool
	grabSerial       uint32

	// Software presentation fallback.
	shm           *wlshm.Ring
	pendingShm    *pendingShmFrame
	hasPendingShm bool
	shmState      shmTracker

	// Cached surface/output state to avoid redundant Wayland wire requests and scans.
	viewportApplied      bool
	appliedViewportW     int32
	appliedViewportH     int32
	appliedViewportScale float64
	opaqueApplied        bool
	appliedOpaque        bool
	appliedOpaqueW       int
	appliedOpaqueH       int
	geomApplied          bool
	appliedGeomX         int32
	appliedGeomY         int32
	appliedGeomW         int32
	appliedGeomH         int32
	bufferCommitted      bool
	committedW           int
	committedH           int
	committedScale       float64
	pendingVulkanPresent bool
	pendingPresentW      int
	pendingPresentH      int
	pendingPresentS      float64
	failedPresentPending bool
	refreshHz            float64
	refreshPeriod        time.Duration
	refreshValid         bool
	frameHandler         wlx.EventHandler

	// Optional hidden-titlebar window buttons overlay and fallback CSD titlebar.
	controls     *windowButtonsOverlay
	buttonsTheme string
	csdBar       *csdTitleBar

	// Input tracking state.
	clicks            driver.ClickCounter
	touch             driver.TouchGesture
	held              driver.HeldKeys
	clientComposition driver.InputComposition
	scrolling         bool
	scrollActiveX     bool
	scrollActiveY     bool

	// Pending zxdg_exported_v2 handles awaiting compositor handle events.
	pendingExports map[uint64]func()
	nextExportID   uint64

	// Outputs the surface currently overlaps (keyed by wl_output object ID).
	outputs map[uint32]bool
}

var (
	_ driver.Window             = (*window)(nil)
	_ driver.WaylandWindow      = (*window)(nil)
	_ driver.InputRegionWindow  = (*window)(nil)
	_ driver.Surface            = (*window)(nil)
	_ driver.DamageHost         = (*window)(nil)
	_ driver.DeltaAccessSurface = (*window)(nil)
)

type destroyable interface {
	IsZero() bool
	Destroy() error
}

func destroyProtocolObject[T destroyable](obj *T) {
	if !(*obj).IsZero() {
		_ = (*obj).Destroy()
		var zero T
		*obj = zero
	}
}

func cancelCallback(cb *core.Callback) {
	if !cb.IsZero() {
		cb.DestroyProxy()
		*cb = core.Callback{}
	}
}

func (b *Backend) NewWindow(opts *driver.WindowOptions, h driver.WindowHandler) (driver.Window, error) {
	b.nextWinID++
	w := &window{
		b:           b,
		id:          b.nextWinID,
		opts:        opts,
		h:           h,
		title:       opts.Title,
		width:       max(opts.Width, 1),
		height:      max(opts.Height, 1),
		scale:       1.0,
		minSize:     opts.MinSize,
		maxSize:     opts.MaxSize,
		resizable:   opts.Resizable,
		movable:     opts.Movable,
		minimizable: opts.Minimizable,
		maximizable: opts.Maximizable,
		closable:    opts.Closable,
		level:       opts.Level,
		hasShadow:   opts.HasShadow,
		opacity:     opts.Opacity,
		opaque:      !opts.Transparent && opts.Flyout == nil,
		unmapped:    true,
		cursor:      driver.CursorDefault,
		outputs:     map[uint32]bool{},
	}
	if opts.Flyout != nil {
		w.flyoutSpec = *opts.Flyout
		w.hasFlyoutSpec = true
	}
	if opts.StateBounds != nil && opts.StateBounds.Width > 0 && opts.StateBounds.Height > 0 {
		w.width = opts.StateBounds.Width
		w.height = opts.StateBounds.Height
	}
	w.normalW = w.width
	w.normalH = w.height
	if w.opacity <= 0 {
		w.opacity = 1
	}

	if err := w.initSurface(); err != nil {
		return nil, err
	}
	w.initScaling()
	if err := w.initRole(); err != nil {
		w.close(false)
		return nil, err
	}

	w.applyOpaqueRegion()
	w.initTitleBarControls()
	_ = w.surface.Commit()
	// Roundtrip so the compositor sends the initial xdg_surface.configure
	// (and fractional scale) before callers attach a Vulkan swapchain or
	// software wl_shm buffer (xdg-shell requires ack_configure before attach).
	if err := b.conn.Roundtrip(); err != nil {
		err = fmt.Errorf("wayland: newWindow roundtrip: %w", err)
		b.loopErr = err
		b.markQuitting()
		w.close(false)
		return nil, err
	}

	w.registerAccessibility()
	return w, nil
}

func (w *window) initSurface() error {
	surf, err := w.b.wl.Compositor.CreateSurface()
	if err != nil {
		return fmt.Errorf("wayland: wl_compositor.create_surface: %w", err)
	}
	w.surface = surf
	w.b.windows[surf.ID()] = w

	surf.SetListener(core.SurfaceListener{
		Enter: func(out core.Output) {
			if out.IsZero() {
				return
			}
			w.outputs[out.ID()] = true
			w.refreshValid = false
			if w.fractionalScale.IsZero() {
				w.syncOutputScale()
			}
		},
		Leave: func(out core.Output) {
			if out.IsZero() {
				return
			}
			delete(w.outputs, out.ID())
			w.refreshValid = false
			if w.fractionalScale.IsZero() {
				w.syncOutputScale()
			}
		},
		PreferredBufferScale: func(factor int32) {
			if w.fractionalScale.IsZero() && factor > 0 {
				w.updateScale(float64(factor))
			}
		},
	})
	return nil
}

func (w *window) initScaling() {
	if !w.b.wl.Viewporter.IsZero() {
		w.viewport, _ = w.b.wl.Viewporter.GetViewport(w.surface)
	}
	// Fractional rendering requires wp_viewport so physical buffer sizes map
	// cleanly to logical DIP dimensions without triggering wl_surface.invalid_size.
	if !w.viewport.IsZero() && !w.b.wl.FractionalScaleMgr.IsZero() {
		if fs, err := w.b.wl.FractionalScaleMgr.GetFractionalScale(w.surface); err == nil {
			w.fractionalScale = fs
			fs.SetListener(wp.FractionalScaleV1Listener{
				PreferredScale: func(scale uint32) {
					if s := float64(scale) / fractionalScaleDenom; s > 0 {
						w.updateScale(s)
					}
				},
			})
		}
	}
}

func (w *window) registerAccessibility() {
	if w.b.atspi == nil {
		return
	}
	w.b.atspi.RegisterWindow(w.id, w.title, func(ev driver.SurfaceEvent) {
		w.send(ev)
	})
	w.syncATSPIWindow()
	if w.b.atspi.Enabled() {
		w.send(driver.SurfaceEvent{Kind: driver.AccessibilityOn})
	}
}

func (w *window) syncATSPIWindow() {
	if w == nil || w.closed || w.b == nil || w.b.atspi == nil {
		return
	}
	w.b.atspi.SetWindowBounds(w.id, w.width, w.height)
	w.b.atspi.SetWindowState(w.id, w.focused, w.visible, w.minimized)
}

func (w *window) Close() { w.close(true) }

func (w *window) close(notifyHandler bool) {
	if w.closed {
		return
	}
	w.closeChildPopups()

	wasFocused := w.focused
	w.focused = false
	w.visible = false
	w.closed = true
	w.popupParent = nil
	w.hasGrab = false
	w.grabSerial = 0

	for _, cancel := range w.pendingExports {
		cancel()
	}
	w.pendingExports = nil
	w.pendingShow = false
	w.dropPendingShm()
	w.shmState.reset()

	w.detachBackendRefs()
	w.idleTimerFn = nil
	if w.idleTimer != nil {
		w.idleTimer.Disarm()
		if w.b != nil && w.b.loop != nil {
			w.b.loop.RemoveTimer(w.idleTimer)
		}
		w.idleTimer = nil
	}
	w.framePacedWake = false
	w.armedThisPresent = false
	w.pendingVulkanPresent = false
	w.bufferCommitted = false
	w.failedPresentPending = false
	cancelCallback(&w.frameCallback)
	cancelCallback(&w.unmapSync)

	if w.controls != nil {
		w.controls.destroy()
		w.controls = nil
	}
	if w.csdBar != nil {
		w.csdBar.destroy()
		w.csdBar = nil
	}
	if w.shm != nil {
		w.shm.Close()
		w.shm = nil
	}
	if notifyHandler && w.h != nil {
		w.h.Closed()
	}
	w.destroyWaylandObjects()
	w.b.flush()

	if notifyHandler && wasFocused && w.b.h != nil && !w.b.hasFocusedWindow() {
		w.b.h.DidResignActive()
	}
}

func (w *window) detachBackendRefs() {
	w.b.touchPts.removeWindow(w)
	if w.b.pointerFocus == w {
		w.b.pointerFocus = nil
	}
	if w.b.keyboardFocus == w {
		w.b.stopKeyRepeat()
		w.b.keyboardFocus = nil
	}
	if w.b.textInputFocus == w {
		w.b.textInputFocus = nil
	}
	if w.b.clip != nil {
		w.b.clip.cancelDrag(w)
		if w.b.clip.dndWindow == w {
			w.b.clip.dndWindow = nil
		}
	}
	if w.b.atspi != nil {
		w.b.atspi.UnregisterWindow(w.id)
	}
	if !w.surface.IsZero() {
		delete(w.b.windows, w.surface.ID())
	}
}

func (w *window) destroyWaylandObjects() {
	// Destroy in strict Wayland reverse-dependency order: auxiliary protocols,
	// then role objects, then xdg_surface, and finally wl_surface.
	destroyProtocolObject(&w.decoration)
	destroyProtocolObject(&w.fractionalScale)
	destroyProtocolObject(&w.viewport)
	destroyProtocolObject(&w.xdgToplevel)
	destroyProtocolObject(&w.xdgPopup)
	destroyProtocolObject(&w.layerSurface)
	destroyProtocolObject(&w.xdgSurface)
	destroyProtocolObject(&w.surface)
}

func (w *window) parentWindow() *window {
	if w.opts == nil {
		return nil
	}
	parent, _ := w.opts.Parent.(*window)
	if parent == nil || parent.closed {
		return nil
	}
	return parent
}

func (w *window) send(ev driver.SurfaceEvent) driver.EventOutcome {
	if w == nil || w.h == nil || w.closed {
		return driver.OutcomeIgnored
	}
	if ev.Kind == driver.PointerDown || ev.Kind == driver.SurfaceBlur {
		w.clientComposition.Reset()
	}
	if !w.held.Track(ev) {
		return driver.OutcomeIgnored
	}
	if ev.Timestamp == 0 {
		ev.Timestamp = driver.MonotonicNow()
	}
	return w.h.SurfaceEvent(ev)
}

func (w *window) commitText(text string) {
	if w == nil || w.closed {
		return
	}
	if c := w.textInputState.Client; c != nil {
		w.clientComposition.Replace(c, nil, text)
		return
	}
	if text != "" {
		w.send(driver.SurfaceEvent{Kind: driver.TextInput, Text: text})
	}
}

func (w *window) undecorated() bool {
	if w.opts == nil {
		return false
	}
	return w.opts.Frameless || w.opts.TitleBarStyle == "hidden" || w.opts.TitleBarStyle == "hiddenInset"
}

func (w *window) wantsCSD() bool {
	return !w.xdgToplevel.IsZero() && !w.undecorated() && !w.fullscreen && w.csdMode
}

func (w *window) csdHeight() int {
	if w.wantsCSD() {
		return csdTitleBarHeight
	}
	return 0
}

func (w *window) renderChrome() {
	if w.visible {
		w.controls.render()
	}
	w.csdBar.render()
}

func (w *window) onSettingsChanged(buttonLayoutChanged bool) {
	if w.closed {
		return
	}
	if !buttonLayoutChanged {
		w.renderChrome()
		return
	}
	w.reconcileTitleBarControls()
	if w.csdBar != nil {
		w.csdBar.reloadLayout()
	}
}

func (w *window) setFocused(focused bool) {
	if w == nil || w.closed || w.focused == focused {
		return
	}
	wasActive := w.b.hasFocusedWindow()
	w.focused = focused
	w.syncATSPIWindow()
	w.csdBar.render()
	if w.h != nil {
		if focused {
			w.h.Focused()
			w.send(driver.SurfaceEvent{Kind: driver.SurfaceFocus})
		} else {
			w.h.Blurred()
			w.send(driver.SurfaceEvent{Kind: driver.SurfaceBlur})
		}
	}
	if w.b.h != nil {
		nowActive := w.b.hasFocusedWindow()
		if nowActive != wasActive {
			if nowActive {
				w.b.h.DidBecomeActive()
			} else {
				w.b.h.DidResignActive()
			}
		}
	}
	if !focused && !w.closed && w.hasFlyoutSpec && w.flyoutSpec.Focusable && w.role == roleToplevel {
		if w.h == nil || w.h.ShouldClose() {
			w.Close()
		}
	}
}

// exportForeignHandle requests a zxdg_exported_v2 handle for Portal dialogs.
func (w *window) exportForeignHandle(ready func(parentID string, unexport func())) {
	if w == nil || w.closed || !w.visible || w.surface.IsZero() || w.xdgToplevel.IsZero() || w.b.wl.ExporterV2.IsZero() {
		ready("", nil)
		return
	}
	w.nextExportID++
	id := w.nextExportID
	cancel := wlsurf.ExportToplevel(w.b.conn, w.b.wl.ExporterV2, w.surface, func(handle string, unexport func()) {
		delete(w.pendingExports, id)
		if handle == "" {
			ready("", nil)
			return
		}
		ready("wayland:"+handle, unexport)
	})
	if cancel != nil {
		if w.pendingExports == nil {
			w.pendingExports = map[uint64]func(){}
		}
		w.pendingExports[id] = cancel
	}
}

// --- driver.Window core properties ---

func (w *window) Handle() uintptr {
	if w.closed || w.surface.IsZero() {
		return 0
	}
	if nh, ok := w.b.conn.(wlx.NativeHandles); ok {
		return nh.RawSurface(w.surface.Object)
	}
	return uintptr(w.surface.ID())
}

// WaylandHandles exposes raw wl_display* and wl_surface* handles for zero-copy
// GPU/DMA-BUF interop without triggering surface initialization.
func (w *window) WaylandHandles() (display, surface uintptr) {
	if w.closed || w.surface.IsZero() {
		return 0, 0
	}
	if nh, ok := w.b.conn.(wlx.NativeHandles); ok {
		return nh.RawDisplay(), nh.RawSurface(w.surface.Object)
	}
	return 0, 0
}

func (w *window) Surface() driver.Surface {
	if w.opts != nil && w.opts.Surface {
		return w
	}
	return nil
}

func (w *window) SetTitle(title string) {
	w.title = title
	if w.closed {
		return
	}
	if w.b.atspi != nil {
		w.b.atspi.SetWindowTitle(w.id, title)
	}
	if w.xdgToplevel.IsZero() {
		return
	}
	_ = w.xdgToplevel.SetTitle(title)
	w.csdBar.render()
	w.b.flush()
}

func (w *window) Title() string { return w.title }

func (w *window) SetResizable(v bool) {
	w.resizable = v
	w.applySizeLimits(true)
	w.renderChrome()
}

func (w *window) IsResizable() bool     { return w.resizable }
func (w *window) SetMovable(v bool)     { w.movable = v }
func (w *window) IsMovable() bool       { return w.movable }
func (w *window) SetMinimizable(v bool) { w.minimizable = v; w.renderChrome() }
func (w *window) IsMinimizable() bool   { return w.minimizable }
func (w *window) SetMaximizable(v bool) { w.maximizable = v; w.renderChrome() }
func (w *window) IsMaximizable() bool   { return w.maximizable }
func (w *window) SetClosable(v bool)    { w.closable = v; w.renderChrome() }
func (w *window) IsClosable() bool      { return w.closable }
func (w *window) SetLevel(level driver.WindowLevel) {
	w.level = level
	if w.closed || w.role != roleLayer || w.layerSurface.IsZero() {
		return
	}
	if w.layerSurface.Version() >= 2 {
		_ = w.layerSurface.SetLayer(w.layerShellLayer())
	}
	_ = w.layerSurface.SetExclusiveZone(w.layerExclusiveZone())
	_ = w.surface.Commit()
	w.b.flush()
}
func (w *window) Level() driver.WindowLevel { return w.level }
func (w *window) IsVisible() bool           { return w.visible && !w.closed }
func (w *window) IsFocused() bool           { return w.focused }
func (w *window) CornerRadius() float64     { return 0 }
func (w *window) IsMinimized() bool         { return w.minimized }
func (w *window) IsMaximized() bool         { return w.maximized }
func (w *window) IsFullScreen() bool        { return w.fullscreen }
func (w *window) SetOpacity(v float64)      { w.opacity = v }
func (w *window) Opacity() float64          { return w.opacity }
func (w *window) SetHasShadow(v bool)       { w.hasShadow = v }
func (w *window) HasShadow() bool           { return w.hasShadow }
func (w *window) IgnoresMouseEvents() bool {
	return w.ignoreMouse
}

func (w *window) SetWindowButtonsTheme(source string) {
	w.buttonsTheme = source
	if w.controls != nil {
		w.controls.themeSource = source
		if w.visible {
			w.controls.render()
		}
	}
}

func (w *window) TitleBar() driver.TitleBar {
	if w.controls == nil || w.fullscreen {
		return driver.TitleBar{}
	}
	tb := driver.TitleBar{Height: w.controls.height, Bottom: w.controls.height}
	if w.controls.leading {
		tb.Left = w.controls.width
	} else {
		tb.Right = w.controls.width
	}
	return tb
}

func (w *window) SetProgressBar(state string, value float64) {
	w.b.setProgress(state, value)
}

func (w *window) popupDepth() int {
	depth := 0
	for cur := w.popupParent; cur != nil && depth < 64; cur = cur.popupParent {
		depth++
	}
	return depth
}

// Unsupported/no-op driver.Window hooks on Wayland.
func (*window) SetRepresentedFile(string)       {}
func (*window) SetDocumentEdited(bool)          {}
func (*window) Blur()                           {}
func (*window) SetBackgroundColor(driver.Color) {}
func (*window) SetContentProtection(bool)       {}
func (*window) SetVibrancy(string)              {}
func (*window) SetVibrancyTint(*driver.Color)   {}
func (*window) SetActiveAppearance(bool)        {}
func (*window) SetSkipTaskbar(bool)             {}
func (*window) SetVisibleOnAllWorkspaces(bool)  {}

// Wayland compositors derive window icons from the .desktop app ID rather than per-window buffers.
func (*window) SetIcon([]byte) error { return driver.ErrUnsupported }
func (*window) SetMenu(*driver.Menu) {}
func (*window) SetAutoHideMenu(bool) {}
func (*window) FlashFrame(bool)      {}
