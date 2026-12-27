package etch

import (
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// OnClose is called when the window is about to close. Call
// e.PreventDefault to keep it open, except when the OS ends the session
// (see Application.OnBeforeQuit): the window closes then all the same.
func (w *Window) OnClose(fn func(e *CloseEvent)) (off func()) { return w.onClose.add(fn, false) }

// OnClosed is called after the window has been closed.
func (w *Window) OnClosed(fn func()) (off func()) { return w.onClosed.add(fn, false) }

// OnFocus is called when the window gains focus.
func (w *Window) OnFocus(fn func()) (off func()) { return w.onFocus.add(fn, false) }

// OnBlur is called when the window loses focus.
func (w *Window) OnBlur(fn func()) (off func()) { return w.onBlur.add(fn, false) }

// OnShow is called when the window is shown.
func (w *Window) OnShow(fn func()) (off func()) { return w.onShow.add(fn, false) }

// OnHide is called when the window is hidden.
func (w *Window) OnHide(fn func()) (off func()) { return w.onHide.add(fn, false) }

// OnReadyToShow is called once, when the window's Content presented its
// first frame. Create the window with Hidden and call Show here to avoid
// a visual flash; hidden windows draw their first frame while hidden.
func (w *Window) OnReadyToShow(fn func()) (off func()) { return w.onReadyToShow.add(fn, false) }

// OnResize is called after the window was resized.
func (w *Window) OnResize(fn func()) (off func()) { return w.onResize.add(fn, false) }

// OnFileDrop is called when files, for example from Finder or Explorer, are
// dropped on the window without being consumed by an element drop target,
// with X and Y in DIPs.
func (w *Window) OnFileDrop(fn func(e *FileDropEvent)) (off func()) {
	return w.onFileDrop.add(fn, false)
}

// OnMove is called after the window was moved.
func (w *Window) OnMove(fn func()) (off func()) { return w.onMove.add(fn, false) }

// OnMaximize is called when the window is maximized.
func (w *Window) OnMaximize(fn func()) (off func()) { return w.onMaximize.add(fn, false) }

// OnUnmaximize is called when the window leaves the maximized state.
func (w *Window) OnUnmaximize(fn func()) (off func()) { return w.onUnmaximize.add(fn, false) }

// OnMinimize is called when the window is minimized.
func (w *Window) OnMinimize(fn func()) (off func()) { return w.onMinimize.add(fn, false) }

// OnRestore is called when the window is restored from minimized.
func (w *Window) OnRestore(fn func()) (off func()) { return w.onRestore.add(fn, false) }

// OnEnterFullScreen is called when the window entered full screen.
func (w *Window) OnEnterFullScreen(fn func()) (off func()) {
	return w.onEnterFullScreen.add(fn, false)
}

// OnLeaveFullScreen is called when the window left full screen.
func (w *Window) OnLeaveFullScreen(fn func()) (off func()) {
	return w.onLeaveFullScreen.add(fn, false)
}

func (w *Window) readyToShow() {
	if w.readyShow {
		return
	}
	w.readyShow = true
	fire(&w.onReadyToShow)
}

// windowHandler receives native window events.
type windowHandler struct{ w *Window }

func (h *windowHandler) ShouldClose() bool {
	if h.w.native == nil || h.w.closing {
		return false
	}
	h.w.closing = true
	defer func() { h.w.closing = false }()
	e := &CloseEvent{Window: h.w}
	fire1(&h.w.onClose, e)
	if h.w.native == nil {
		return false
	}
	if !e.prevented {
		h.w.closeState()
	}
	return !e.prevented
}

func (h *windowHandler) Closed() {
	w := h.w
	if w.closed || w.native == nil {
		return
	}
	w.closed = true
	if w.stateTimer != nil {
		w.stateTimer.Stop()
		w.stateTimer = nil
	}
	w.cancelDataDrag()
	w.destroyEmbeddedViews()
	w.detachContent()

	windows.Lock()
	w.native = nil
	for i, x := range windows.list {
		if x == w {
			windows.list = append(windows.list[:i:i], windows.list[i+1:]...)
			break
		}
	}
	if w.flyout != nil {
		windows.flyouts--
	}
	ctlVirtualFocus.CompareAndSwap(w, nil)
	if windows.focused == w {
		windows.focused = nil
		scheduleActive()
	}
	var children []*Window
	for _, x := range windows.list {
		if x.parent == w {
			children = append(children, x)
		}
	}
	windows.Unlock()
	w.visible.Store(false)
	w.destroyed.Store(true)

	if w.stateKey != "" {
		windowStates.mu.Lock()
		deferred := windowStates.deferSave
		windowStates.mu.Unlock()
		if deferred == 0 {
			saveWindowStates()
		}
	}

	// Children close with their parent, which reports the last window
	// once they are all gone.
	closingParents++
	for _, c := range children {
		c.destroy()
	}
	closingParents--

	fire(&w.onClosed)
	if closingParents == 0 && !hasWindows() {
		App.lastWindowClosed()
	}
}

// closingParents counts the windows closing their children (main thread
// only).
var closingParents int

func (h *windowHandler) Focused() {
	if h.w.native == nil {
		return
	}
	// Real OS focus (e.g., user physically clicked a window) reconciles cleanly
	// by releasing simulated virtual focus back to native OS focus tracking.
	prevVirtual := ctlVirtualFocus.Swap(nil)
	if prevVirtual != nil && prevVirtual != h.w && prevVirtual.native != nil && !prevVirtual.destroyed.Load() {
		blurWindowContentAndCallbacks(prevVirtual)
	}
	windows.Lock()
	windows.focused = h.w
	windows.Unlock()
	focusCount++
	h.w.focusKnown, h.w.focusedAt = true, focusCount
	h.w.lastFocusSeq.Store(focusCount)
	h.w.visible.Store(h.w.native.IsVisible())
	if c := h.w.conn.Load(); c != nil && !c.Env.Focused {
		c.Env.Focused = true
		if c.EnvChanged != nil {
			c.EnvChanged(c.Env, content.EnvFocused)
		}
	}
	scheduleActive()
	if prevVirtual != h.w {
		fire(&h.w.onFocus)
	}
}

func (h *windowHandler) Blurred() {
	if h.w.native == nil {
		return
	}
	if ctlVirtualFocus.Load() != nil {
		// While simulated ctl focus is active, ignore real OS blur events so the
		// virtually focused window stays active while the user works in other apps.
		return
	}
	windows.Lock()
	if windows.focused == h.w {
		windows.focused = nil
	}
	windows.Unlock()
	if c := h.w.conn.Load(); c != nil && c.Env.Focused {
		c.Env.Focused = false
		if c.EnvChanged != nil {
			c.EnvChanged(c.Env, content.EnvFocused)
		}
	}
	scheduleActive()
	fire(&h.w.onBlur)
}

func (h *windowHandler) MenuItemClicked(id int) {
	if h.w.native != nil && host.MenuItemClicked != nil {
		host.MenuItemClicked(id, h.w)
	}
}

func (h *windowHandler) ThumbButtonClicked(id int) {
	if h.w.native != nil && h.w.thumbClick != nil && id >= 0 && id < len(h.w.thumbButtons) {
		h.w.thumbClick(id)
	}
}

func (w *Window) refreshContentCorners() {
	if c := w.conn.Load(); c != nil {
		if r := w.contentCorners(); c.Env.ContentCorners != r {
			c.Env.ContentCorners = r
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvContentCorners)
			}
		}
	}
}

func (h *windowHandler) Resized() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.placeFlyouts()
	h.w.syncSurfaceEnv()
	fire(&h.w.onResize)
}
func (h *windowHandler) Moved() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.placeFlyouts()
	h.w.syncSurfaceEnv()
	fire(&h.w.onMove)
}
func (h *windowHandler) Minimized() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.syncSurfaceEnv()
	fire(&h.w.onMinimize)
}
func (h *windowHandler) Restored() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.syncSurfaceEnv()
	fire(&h.w.onRestore)
}
func (h *windowHandler) Maximized() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.refreshContentCorners()
	fire(&h.w.onMaximize)
}
func (h *windowHandler) Unmaximized() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.refreshContentCorners()
	fire(&h.w.onUnmaximize)
}
func (h *windowHandler) EnteredFullScreen() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.refreshContentCorners()
	fire(&h.w.onEnterFullScreen)
}
func (h *windowHandler) LeftFullScreen() {
	if h.w.native == nil {
		return
	}
	h.w.stateChanged()
	h.w.refreshContentCorners()
	fire(&h.w.onLeaveFullScreen)
}
func (h *windowHandler) TitleBarChanged() {
	if c := h.w.conn.Load(); c != nil {
		var tb driver.TitleBar
		if h.w.hiddenTitleBar && h.w.native != nil {
			tb = h.w.native.TitleBar()
		}
		if c.Env.TitleBar != tb {
			c.Env.TitleBar = tb
			if c.EnvChanged != nil {
				c.EnvChanged(c.Env, content.EnvTitleBar)
			}
		}
	}
}
