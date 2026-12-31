package client

import (
	"errors"
	"image"
	"sync"
	"time"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

func (w *remoteWindow) NewGPURenderer() gpu.Renderer { return NewWindowRenderer(w.b, w.id) }

type remoteWindow struct {
	b       *Backend
	id      uint32
	h       driver.WindowHandler
	surface bool

	mu        sync.RWMutex
	title     string
	metrics   proto.WindowMetrics
	resizable bool
	movable   bool
	minimiz   bool
	maximiz   bool
	closable  bool
	level     driver.WindowLevel
	opacity   float64
	hasShadow bool
	ignorePtr bool
	closed    bool

	hasLastTI bool
	lastTI    proto.TextInputWire

	dragDone   func(transfer.Result)
	localDrags map[string]any
}

func (b *Backend) NewWindow(opts *driver.WindowOptions, h driver.WindowHandler) (driver.Window, error) {
	req := proto.CreateWindowFromOptions(opts)
	isFlyout := opts != nil && opts.Flyout != nil
	if opts != nil {
		if pw, ok := opts.Parent.(*remoteWindow); ok && pw != nil {
			req.ParentWinID = pw.id
		}
		if isFlyout {
			req.Hidden = true
		}
	}
	reqID, wait := b.armWinCreateWaiter()
	req.ReqID = reqID
	if err := b.writeJSON(proto.MsgCreateWindow, req); err != nil {
		b.dropWinCreateWaiter(reqID)
		return nil, err
	}
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	var res rpcResult
	select {
	case res = <-wait:
	case <-b.quitCh:
		b.dropWinCreateWaiter(reqID)
		return nil, errClosed
	case <-t.C:
		b.dropWinCreateWaiter(reqID)
		return nil, errors.New("devhost/client: CreateWindow timed out")
	}
	if res.err != nil {
		return nil, res.err
	}
	created, err := proto.DecodeJSON[proto.WindowCreated](res.payload)
	if err != nil {
		return nil, err
	}
	if created.Error != "" {
		return nil, errors.New(created.Error)
	}

	op := 1.0
	hasShadow := true
	resizable, movable, minimiz, maximiz, closable := true, true, true, true, true
	var level driver.WindowLevel
	title := req.Title
	if opts != nil {
		if opts.Opacity > 0 {
			op = opts.Opacity
		}
		hasShadow = opts.HasShadow
		resizable = opts.Resizable
		movable = opts.Movable
		minimiz = opts.Minimizable
		maximiz = opts.Maximizable
		closable = opts.Closable
		level = opts.Level
	}
	w := &remoteWindow{
		b:          b,
		id:         created.WinID,
		h:          h,
		surface:    req.Surface,
		title:      title,
		metrics:    created.Metrics,
		resizable:  resizable,
		movable:    movable,
		minimiz:    minimiz,
		maximiz:    maximiz,
		closable:   closable,
		level:      level,
		opacity:    op,
		hasShadow:  hasShadow,
		localDrags: make(map[string]any),
	}
	b.winMu.Lock()
	b.wins[w.id] = w
	if !isFlyout {
		if w.id <= 1 {
			b.single = w
		}
		b.activeWinID.Store(w.id)
	}
	b.winMu.Unlock()
	return w, nil
}

func (w *remoteWindow) sendWinOp(op proto.WindowOp) {
	op.WinID = w.id
	_ = w.b.writeJSON(proto.MsgWindowOp, op)
}

func (w *remoteWindow) sendSurfOp(op proto.SurfaceOp) {
	op.WinID = w.id
	_ = w.b.writeJSON(proto.MsgSurfaceOp, op)
}

// --- driver.Window ---

func (w *remoteWindow) Handle() uintptr { return uintptr(w.id) }
func (w *remoteWindow) Surface() driver.Surface {
	if !w.surface {
		return nil
	}
	return w
}

func (w *remoteWindow) SetTitle(title string) {
	w.mu.Lock()
	w.title = title
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetTitle, Text: title})
}
func (w *remoteWindow) Title() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.title
}
func (w *remoteWindow) SetRepresentedFile(string) {}
func (w *remoteWindow) SetDocumentEdited(bool)    {}
func (w *remoteWindow) SetBounds(r driver.Rect) {
	w.mu.Lock()
	w.metrics.Bounds = r
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetBounds, Rect: r})
}
func (w *remoteWindow) Bounds() driver.Rect {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.Bounds
}
func (w *remoteWindow) SetContentBounds(r driver.Rect) {
	w.mu.Lock()
	w.metrics.ContentBounds = r
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetContentBound, Rect: r})
}
func (w *remoteWindow) ContentBounds() driver.Rect {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.ContentBounds
}
func (w *remoteWindow) SetMinimumSize(s driver.Size) {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetMinSize, Size: s})
}
func (w *remoteWindow) SetMaximumSize(s driver.Size) {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetMaxSize, Size: s})
}
func (w *remoteWindow) SetResizable(v bool) {
	w.mu.Lock()
	w.resizable = v
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetResizable, Bool: v})
}
func (w *remoteWindow) IsResizable() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.resizable }
func (w *remoteWindow) SetMovable(v bool) {
	w.mu.Lock()
	w.movable = v
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetMovable, Bool: v})
}
func (w *remoteWindow) IsMovable() bool     { w.mu.RLock(); defer w.mu.RUnlock(); return w.movable }
func (w *remoteWindow) SetMinimizable(bool) {}
func (w *remoteWindow) IsMinimizable() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.minimiz }
func (w *remoteWindow) SetMaximizable(bool) {}
func (w *remoteWindow) IsMaximizable() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.maximiz }
func (w *remoteWindow) SetClosable(bool)    {}
func (w *remoteWindow) IsClosable() bool    { w.mu.RLock(); defer w.mu.RUnlock(); return w.closable }
func (w *remoteWindow) SetLevel(level driver.WindowLevel) {
	w.mu.Lock()
	w.level = level
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetLevel, Int: int(level)})
}
func (w *remoteWindow) Level() driver.WindowLevel { w.mu.RLock(); defer w.mu.RUnlock(); return w.level }
func (w *remoteWindow) Show() {
	w.mu.Lock()
	w.metrics.Visible = true
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpShow})
}
func (w *remoteWindow) ShowInactive() {
	w.mu.Lock()
	w.metrics.Visible = true
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpShowInactive})
}
func (w *remoteWindow) Hide() {
	w.mu.Lock()
	w.metrics.Visible = false
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpHide})
}
func (w *remoteWindow) IsVisible() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.metrics.Visible }
func (w *remoteWindow) Focus()          { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpFocus}) }
func (w *remoteWindow) Blur()           { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpBlur}) }
func (w *remoteWindow) IsFocused() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.metrics.Focused }
func (w *remoteWindow) CornerRadius() float64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.CornerRadius
}
func (w *remoteWindow) Minimize() { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpMinimize}) }
func (w *remoteWindow) IsMinimized() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.Minimized
}
func (w *remoteWindow) Maximize()   { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpMaximize}) }
func (w *remoteWindow) Unmaximize() { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpUnmaximize}) }
func (w *remoteWindow) IsMaximized() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.Maximized
}
func (w *remoteWindow) Restore() { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpRestore}) }
func (w *remoteWindow) SetFullScreen(v bool) {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetFullScreen, Bool: v})
}
func (w *remoteWindow) IsFullScreen() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.FullScreen
}
func (w *remoteWindow) Center() { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpCenter}) }
func (w *remoteWindow) SetBackgroundColor(c driver.Color) {
	cp := c
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetBG, Color: &cp})
}
func (w *remoteWindow) SetOpacity(v float64) {
	w.mu.Lock()
	w.opacity = v
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetOpacity, Float: v})
}
func (w *remoteWindow) Opacity() float64 { w.mu.RLock(); defer w.mu.RUnlock(); return w.opacity }
func (w *remoteWindow) SetHasShadow(v bool) {
	w.mu.Lock()
	w.hasShadow = v
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetHasShadow, Bool: v})
}
func (w *remoteWindow) HasShadow() bool { w.mu.RLock(); defer w.mu.RUnlock(); return w.hasShadow }
func (w *remoteWindow) SetIgnoreMouseEvents(v bool) {
	w.mu.Lock()
	w.ignorePtr = v
	w.mu.Unlock()
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetIgnoreMouse, Bool: v})
}
func (w *remoteWindow) IgnoresMouseEvents() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.ignorePtr
}
func (w *remoteWindow) SetContentProtection(bool) {}
func (w *remoteWindow) SetVibrancy(material string) {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetVibrancy, Text: material})
}
func (w *remoteWindow) SetVibrancyTint(c *driver.Color) {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpSetVibrancyTint, Color: c})
}
func (w *remoteWindow) SetActiveAppearance(bool)       {}
func (w *remoteWindow) SetWindowButtonsTheme(string)   {}
func (w *remoteWindow) SetProgressBar(string, float64) {}
func (w *remoteWindow) FlashFrame(bool)                {}
func (w *remoteWindow) SetSkipTaskbar(bool)            {}
func (w *remoteWindow) SetVisibleOnAllWorkspaces(bool) {}
func (w *remoteWindow) SetIcon([]byte) error           { return nil }
func (w *remoteWindow) SetMenu(m *driver.Menu) {
	if w == nil || w.b == nil {
		return
	}
	_ = w.b.writeJSON(proto.MsgSetWindowMenu, proto.SetWindowMenuReq{WinID: w.id, Menu: m})
}
func (w *remoteWindow) SetAutoHideMenu(bool) {}
func (w *remoteWindow) TitleBar() driver.TitleBar {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.TitleBar
}
func (w *remoteWindow) StartDrag() { w.sendWinOp(proto.WindowOp{Kind: proto.WinOpStartDrag}) }
func (w *remoteWindow) TitleBarDoubleClicked() {
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpTitleDouble})
}
func (w *remoteWindow) PlaceFlyout(f driver.Flyout, size driver.Size) {
	if size.Width > 0 && size.Height > 0 {
		w.mu.Lock()
		w.metrics.SurfWidth = float64(size.Width)
		w.metrics.SurfHeight = float64(size.Height)
		w.metrics.Bounds.Width = size.Width
		w.metrics.Bounds.Height = size.Height
		w.metrics.ContentBounds.Width = size.Width
		w.metrics.ContentBounds.Height = size.Height
		w.mu.Unlock()
	}
	w.sendWinOp(proto.WindowOp{
		Kind:   proto.WinOpPlaceFlyout,
		Flyout: proto.FlyoutToWire(&f),
		Size:   size,
	})
}
func (w *remoteWindow) Close() {
	w.mu.Lock()
	already := w.closed
	w.closed = true
	w.mu.Unlock()
	if already {
		return
	}
	if w.b != nil {
		w.b.winMu.Lock()
		delete(w.b.wins, w.id)
		if w.b.single == w {
			w.b.single = nil
		}
		w.b.winMu.Unlock()
	}
	w.sendWinOp(proto.WindowOp{Kind: proto.WinOpClose})
	if w.h != nil {
		w.h.Closed()
	}
}

// --- driver.RenderHost & driver.SurfaceInput ---

func (w *remoteWindow) Caps() driver.HostCaps {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.Caps &^ (driver.CapEmbeddedViews | driver.CapMetalLayer | driver.CapDirectComposition)
}
func (w *remoteWindow) Native() driver.SurfaceNative { return driver.SurfaceNative{} }
func (w *remoteWindow) Size() (width, height, scale float64) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.SurfWidth, w.metrics.SurfHeight, w.metrics.Scale
}
func (w *remoteWindow) RefreshRate() float64 {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.RefreshRate
}
func (w *remoteWindow) Occluded() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.Occluded
}
func (w *remoteWindow) WideGamut() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.WideGamut
}
func (w *remoteWindow) ShowsMaterial() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.metrics.ShowsMaterial
}

func (w *remoteWindow) RequestFrame(urgency driver.FrameUrgency) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpRequestFrame, Urgency: urgency})
}

func (w *remoteWindow) FrameNow() {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpFrameNow})
}

func (w *remoteWindow) SetFrameRate(fps float64) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetFrameRate, FPS: fps})
}
func (w *remoteWindow) SetResidency(tier driver.ResidencyTier) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetResidency, Residency: tier})
}
func (w *remoteWindow) SetBackground(c driver.Color) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetBackground, Color: c})
}
func (w *remoteWindow) SetOpaque(opaque bool) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetOpaque, Bool: opaque})
}
func (w *remoteWindow) FirstFrame() {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpFirstFrame})
}
func (w *remoteWindow) PresentPixels([]byte, int, int, int) {}

func (w *remoteWindow) SetCursor(c driver.Cursor) {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetCursor, Cursor: c})
}
func (w *remoteWindow) SetTextInput(t driver.TextInputState) {
	ti := proto.TextInputWire{
		Active:        t.Active,
		Purpose:       t.Purpose,
		Caret:         t.Caret,
		Text:          t.Text,
		Start:         t.Start,
		End:           t.End,
		NoInputMethod: t.NoInputMethod,
	}
	w.mu.Lock()
	if w.hasLastTI {
		if !ti.Active && !w.lastTI.Active {
			w.mu.Unlock()
			return
		}
		if w.lastTI == ti {
			w.mu.Unlock()
			return
		}
	} else if !ti.Active {
		w.hasLastTI = true
		w.lastTI = ti
		w.mu.Unlock()
		return
	}
	w.hasLastTI = true
	w.lastTI = ti
	w.mu.Unlock()
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetTextInput, TextInput: &ti})
}
func (w *remoteWindow) UpdateAccessibility(*driver.AccessTree) {}
func (w *remoteWindow) SetDropFormats(fmts []transfer.Format) {
	cp := append([]transfer.Format(nil), fmts...)
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpSetDropFormats, DropFormats: cp})
}
func (w *remoteWindow) StartDataDrag(req driver.DragRequest) {
	items, err := transferToWire(req.Data)
	if err != nil {
		if req.Done != nil {
			req.Done(transfer.Result{Canceled: true, Err: err})
		}
		return
	}
	w.mu.Lock()
	w.dragDone = req.Done
	if req.Session != "" && req.Data.Formats() != nil {
		// Retain intra-app local payload by session key cleanly in Process B heap.
		w.localDrags[req.Session] = req.Data
	}
	w.mu.Unlock()

	wire := &proto.DragStartWire{
		Session: req.Session, Operations: req.Operations,
		X: req.X, Y: req.Y, Width: req.Width, Height: req.Height, HotX: req.HotX, HotY: req.HotY,
		Preview: req.Preview, Items: items,
	}
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpStartDataDrag, Drag: wire})
}
func (w *remoteWindow) CancelDataDrag() {
	w.sendSurfOp(proto.SurfaceOp{Kind: proto.SurfOpCancelDataDrag})
}

// --- Event dispatch (on Process B main goroutine) ---

func (w *remoteWindow) applyMetrics(m proto.WindowMetrics) {
	w.mu.Lock()
	w.metrics = m
	w.mu.Unlock()
}

func (w *remoteWindow) handleWindowEvent(ev proto.WindowEvent) {
	w.applyMetrics(ev.Metrics)
	if w.h == nil {
		if ev.ReqID != 0 && w.b != nil {
			_ = w.b.writeSyncReply(proto.SyncReply{ReqID: ev.ReqID, Bool: true})
		}
		return
	}
	switch ev.Kind {
	case proto.WinEvShouldClose:
		ok := w.h.ShouldClose()
		if ev.ReqID != 0 {
			_ = w.b.writeSyncReply(proto.SyncReply{
				ReqID: ev.ReqID,
				Bool:  ok,
			})
		}
	case proto.WinEvClosed:
		w.mu.Lock()
		already := w.closed
		w.closed = true
		w.mu.Unlock()
		if already {
			return
		}
		if w.b != nil {
			w.b.winMu.Lock()
			if w.b.wins[w.id] == w {
				delete(w.b.wins, w.id)
			}
			if w.b.single == w {
				w.b.single = nil
			}
			w.b.winMu.Unlock()
		}
		w.h.Closed()
	case proto.WinEvFocused:
		w.h.Focused()
	case proto.WinEvBlurred:
		w.h.Blurred()
	case proto.WinEvResized:
		w.h.Resized()
	case proto.WinEvMoved:
		w.h.Moved()
	case proto.WinEvMinimized:
		w.h.Minimized()
	case proto.WinEvRestored:
		w.h.Restored()
	case proto.WinEvMaximized:
		w.h.Maximized()
	case proto.WinEvUnmaximized:
		w.h.Unmaximized()
	case proto.WinEvEnteredFS:
		w.h.EnteredFullScreen()
	case proto.WinEvLeftFS:
		w.h.LeftFullScreen()
	case proto.WinEvTitleBar:
		w.h.TitleBarChanged()
	}
}

func (w *remoteWindow) handleSurfaceEvent(msg proto.SurfaceEventMsg) {
	e := msg.Event
	if w.b != nil && w.b.hasClockOffset {
		if e.Timestamp > 0 {
			e.Timestamp += w.b.clockOffset
			if e.Timestamp < 1 {
				e.Timestamp = 1
			}
		}
		if e.TargetPresent > 0 {
			e.TargetPresent += w.b.clockOffset
			if e.TargetPresent < 1 {
				e.TargetPresent = 1
			}
		}
	}
	if e.RefreshPeriod <= 0 {
		if rr := w.RefreshRate(); rr > 0 {
			e.RefreshPeriod = time.Second / time.Duration(max(int(rr), 60))
		}
	}
	switch e.Kind {
	case driver.SurfaceResize:
		w.mu.Lock()
		if e.Width > 0 {
			w.metrics.SurfWidth = e.Width
		}
		if e.Height > 0 {
			w.metrics.SurfHeight = e.Height
		}
		if e.Scale > 0 {
			w.metrics.Scale = e.Scale
		}
		w.mu.Unlock()
	}
	if e.Drag != nil && e.Drag.Session != "" {
		w.mu.RLock()
		if localVal, ok := w.localDrags[e.Drag.Session]; ok {
			e.Drag.Local = localVal
		}
		w.mu.RUnlock()
	}
	var outcome driver.EventOutcome
	var dragOp transfer.Operation
	if w.h != nil {
		outcome = w.h.SurfaceEvent(e)
		if e.Drag != nil {
			dragOp = e.Drag.Operation
		}
	}
	if msg.ReqID != 0 {
		_ = w.b.writeSyncReply(proto.SyncReply{
			ReqID:   msg.ReqID,
			Outcome: outcome,
			DragOp:  dragOp,
		})
	}
}

func (w *remoteWindow) handleDragDone(dd proto.DragDone) {
	w.mu.Lock()
	fn := w.dragDone
	w.dragDone = nil
	clear(w.localDrags)
	w.mu.Unlock()
	if fn != nil {
		var err error
		if dd.Err != "" {
			err = errors.New(dd.Err)
		}
		fn(transfer.Result{
			Operation: dd.Operation,
			Canceled:  dd.Canceled,
			Escaped:   dd.Escaped,
			Point:     image.Pt(dd.PointX, dd.PointY),
			Err:       err,
		})
	}
}
