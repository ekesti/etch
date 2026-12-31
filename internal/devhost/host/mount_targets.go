package host

import (
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
)

func parseCompanionEdge(edge string) driver.CompanionEdge {
	switch strings.ToLower(strings.TrimSpace(edge)) {
	case "left":
		return driver.CompanionLeft
	case "top":
		return driver.CompanionTop
	case "bottom":
		return driver.CompanionBottom
	default:
		return driver.CompanionRight
	}
}

func companionSizeForConfig(cfg ctl.MountConfig) driver.Size {
	w := cfg.Width
	if w <= 0 {
		w = 360
	}
	h := cfg.Height
	if h <= 0 {
		h = 640
	}
	return driver.Size{Width: w, Height: h}
}

func (m *mountManager) applyEffectiveOnMain(eff ctl.MountConfig) {
	if m == nil || m.h == nil {
		return
	}
	if m.closedAtomic.Load() || !eff.Open || eff.Mode == ctl.MountInWindow {
		m.closeExternalWindowOnMain()
		return
	}

	b := m.h.cfg.Backend
	parentWin := m.h.primaryWindowOnMain()
	win := m.devWin
	tr := m.tracker

	if eff.Mode == ctl.MountAttachedPanel {
		if parentWin == nil || !driver.SupportsAttachedPanel(b) {
			m.closeExternalWindowOnMain()
			m.fallbackInWindow(eff)
			return
		}
		if parentWin.IsFullScreen() {
			if tr != nil {
				tr.OnParentFullScreen(true)
			}
			m.fallbackInWindow(eff)
			return
		}
		if win != nil && tr != nil {
			tr.SetEdge(parseCompanionEdge(eff.Edge))
			tr.SetSize(companionSizeForConfig(eff))
			tr.Sync()
			win.ShowInactive()
			return
		}
		m.closeExternalWindowOnMain()
		if err := m.openExternalWindowOnMain(eff, true); err != nil {
			m.fallbackInWindow(eff)
		}
		return
	}

	// ctl.MountDetachedWindow
	if win != nil && tr == nil {
		bnds := win.Bounds()
		if eff.Width > 0 && eff.Height > 0 && (bnds.Width != eff.Width || bnds.Height != eff.Height) {
			bnds.Width = eff.Width
			bnds.Height = eff.Height
			win.SetBounds(bnds)
		}
		win.Show()
		return
	}
	m.closeExternalWindowOnMain()
	if err := m.openExternalWindowOnMain(eff, false); err != nil {
		m.fallbackInWindow(eff)
	}
}

func (m *mountManager) fallbackInWindow(eff ctl.MountConfig) {
	eff.Mode = ctl.MountInWindow
	m.mu.Lock()
	m.active = eff
	m.mu.Unlock()
	if m.st != nil {
		m.st.Mount.Set(eff)
	}
	if m.h != nil && m.h.overlay != nil {
		m.h.overlay.SetDevToolsOpen(eff.Open)
		m.h.overlay.SetInWindowDrawer(eff.Open, eff)
	}
}

func (m *mountManager) openExternalWindowOnMain(eff ctl.MountConfig, attached bool) error {
	h := m.h
	if h == nil || h.cfg.Backend == nil || m.closedAtomic.Load() {
		return nil
	}
	b := h.cfg.Backend
	parentWin := h.primaryWindowOnMain()

	w := eff.Width
	if w <= 0 {
		w = 420
	}
	ht := eff.Height
	if ht <= 0 {
		ht = 640
	}
	opts := driver.WindowOptions{
		Title:         "Etch DevTools",
		Width:         w,
		Height:        ht,
		Resizable:     true,
		Movable:       true,
		Closable:      true,
		Focusable:     true,
		HasShadow:     true,
		Opacity:       1,
		Surface:       true,
		Panel:         attached,
		AttachedPanel: attached,
		Parent:        parentWin,
		Minimizable:   !attached,
		Maximizable:   !attached,
		SkipTaskbar:   attached,
	}
	if attached {
		opts.Level = driver.LevelFloating
	}
	if !attached {
		opts.Center = true
	}

	gen := m.winGen.Add(1)
	wh := &devToolsWinHandler{m: m, gen: gen}
	win, err := b.NewWindow(&opts, wh)
	if err != nil {
		return err
	}

	surf := win.Surface()
	var scale float32 = 1
	refreshPeriod := time.Second / 60
	if surf != nil {
		dw, dh, ds := surf.Size()
		if dw > 0 && dh > 0 {
			w = max(int(math.Round(dw)), 1)
			ht = max(int(math.Round(dh)), 1)
		}
		if ds > 0 {
			scale = float32(ds)
		}
		if rr := surf.RefreshRate(); rr > 0 {
			refreshPeriod = time.Second / time.Duration(max(int(rr), 60))
		}
	}

	pxW := max(int(math.Round(float64(w)*float64(scale))), 1)
	pxH := max(int(math.Round(float64(ht)*float64(scale))), 1)

	rtSurf := rt.NewSurface(nil, float32(w), float32(ht), scale)
	devView := uibridge.NewView(rtSurf, func(c *ui.Ctx) {
		devtools.RenderView(c, m.st)
	}, ui.RootOpts{DisableDevControl: true}).(*ui.Root)

	conn := &content.Conn{
		Surface:               surf,
		Host:                  surf,
		Clipboard:             b.Clipboard(),
		StartDrag:             win.StartDrag,
		TitleBarDoubleClicked: win.TitleBarDoubleClicked,
		Env: content.Env{
			Dark:          true,
			Scale:         float64(scale),
			RefreshPeriod: refreshPeriod,
			Focused:       !attached,
		},
		Post: h.postMain,
		OpenURL: func(rawURL string, done func(error)) {
			var oerr error
			if sh := b.Shell(); sh != nil {
				oerr = sh.OpenExternal(rawURL)
			} else {
				oerr = driver.ErrUnsupported
			}
			if done != nil {
				h.postMain(func() { done(oerr) })
			}
		},
		PopupMenu: func(menu *driver.Menu, x, y float64, chosen func(int)) {
			if menu == nil {
				return
			}
			wh.popupChosen = chosen
			b.PopupMenu(menu, win, &driver.Point{X: int(math.Round(x)), Y: int(math.Round(y))})
		},
		Ready: func() {
			if m.winGen.Load() != gen {
				return
			}
			if attached {
				win.ShowInactive()
			} else {
				win.Show()
			}
		},
	}

	// Publish pointers BEFORE AttachContent/Show/Tracker so synchronous main-thread
	// AppKit callbacks see live devConn/devWin on the main thread with zero locking.
	if m.winGen.Load() != gen || m.closedAtomic.Load() {
		if conn.Detach != nil {
			conn.Detach()
		}
		devView.Detach()
		win.Close()
		return nil
	}
	m.devWin = win
	m.devView = devView
	m.devSW = nil
	m.devConn = conn
	m.tracker = nil

	rtSurf.AttachContent(conn)
	if rtSurf.Renderer() == nil {
		if swR, err := rt.NewOffscreenRenderer("software", pxW, pxH, scale); err == nil && swR != nil {
			rtSurf.SetRenderer(swR)
			m.devSW = swR
		}
	}
	uibridge.RebuildFrame(devView)

	if attached && parentWin != nil {
		tr := driver.NewCompanionTracker(b, parentWin, win, parseCompanionEdge(eff.Edge), companionSizeForConfig(eff), 4)
		if m.winGen.Load() == gen && m.devWin == win && !m.closedAtomic.Load() {
			m.tracker = tr
			win.ShowInactive()
			tr.Sync()
		}
	} else if m.winGen.Load() == gen && !m.closedAtomic.Load() {
		win.Show()
	}
	if surf != nil {
		surf.RequestFrame(driver.FrameImmediate)
	}
	return nil
}

func (m *mountManager) closeExternalWindowOnMain() {
	if m == nil {
		return
	}
	m.winGen.Add(1)
	m.tracker = nil
	conn := m.devConn
	m.devConn = nil
	view := m.devView
	m.devView = nil
	devSW := m.devSW
	m.devSW = nil
	win := m.devWin
	m.devWin = nil

	if conn != nil && conn.Detach != nil {
		conn.Detach()
	}
	if view != nil {
		if rtSurf := uibridge.Surface(view); rtSurf != nil && devSW != nil && rtSurf.Renderer() == devSW {
			rtSurf.SetRenderer(nil)
		}
		view.Detach()
	}
	if devSW != nil {
		devSW.Destroy()
	}
	if win != nil {
		win.Close()
	}
	go func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()
}

func (m *mountManager) OnParentMoved() {
	if m == nil || m.tracker == nil {
		return
	}
	m.tracker.Sync()
}

func (m *mountManager) OnParentResized() {
	if m == nil || m.tracker == nil {
		return
	}
	m.tracker.Sync()
}

func (m *mountManager) OnParentFullScreen(inFS bool) {
	if m == nil || m.h == nil {
		return
	}
	cfg := m.Config()
	if m.tracker != nil {
		fallback := m.tracker.OnParentFullScreen(inFS)
		if fallback && cfg.Open {
			m.fallbackInWindow(cfg)
		} else {
			m.mu.Lock()
			m.active = cfg
			m.mu.Unlock()
			if m.st != nil {
				m.st.Mount.Set(cfg)
			}
			if m.h.overlay != nil {
				m.h.overlay.SetDevToolsOpen(cfg.Open)
				m.h.overlay.SetInWindowDrawer(cfg.Open && cfg.Mode == ctl.MountInWindow, cfg)
			}
		}
		return
	}
	if cfg.Open && cfg.Mode == ctl.MountAttachedPanel {
		if inFS {
			m.fallbackInWindow(cfg)
		} else {
			m.mu.Lock()
			m.active = cfg
			m.mu.Unlock()
			if m.st != nil {
				m.st.Mount.Set(cfg)
			}
			if m.h.overlay != nil {
				m.h.overlay.SetDevToolsOpen(cfg.Open)
				m.h.overlay.SetInWindowDrawer(false, cfg)
			}
			m.applyEffectiveOnMain(cfg)
		}
	}
}

func (m *mountManager) OnParentClosed() {
	if m == nil {
		return
	}
	m.closeExternalWindowOnMain()
}

type devToolsWinHandler struct {
	m           *mountManager
	gen         uint64
	popupChosen func(int)
}

func (w *devToolsWinHandler) active() bool {
	return w != nil && w.m != nil && w.m.winGen.Load() == w.gen
}

func (w *devToolsWinHandler) ShouldClose() bool { return true }
func (w *devToolsWinHandler) Closed() {
	if !w.active() {
		return
	}
	w.m.mu.Lock()
	cfg := w.m.cfg
	cfg.Open = false
	w.m.cfg = cfg
	w.m.active = cfg
	w.m.mu.Unlock()
	w.m.closeExternalWindowOnMain()
	if w.m.st != nil {
		w.m.st.Mount.Set(cfg)
	}
	if w.m.h != nil && w.m.h.overlay != nil {
		w.m.h.overlay.SetDevToolsOpen(false)
		w.m.h.overlay.SetInWindowDrawer(false, cfg)
	}
	if w.m.activeOverlayRefreshMask() == devtools.RefreshMaskNone {
		w.m.stopLiveTimer()
	}
	w.m.syncUpstreamProbeAsync(false)
}
func (w *devToolsWinHandler) Focused() {
	if !w.active() || w.m.devConn == nil {
		return
	}
	w.m.devConn.Env.Focused = true
	if w.m.devConn.EnvChanged != nil {
		w.m.devConn.EnvChanged(w.m.devConn.Env, content.EnvFocused)
	}
}
func (w *devToolsWinHandler) Blurred() {
	if !w.active() || w.m.devConn == nil {
		return
	}
	w.m.devConn.Env.Focused = false
	if w.m.devConn.EnvChanged != nil {
		w.m.devConn.EnvChanged(w.m.devConn.Env, content.EnvFocused)
	}
}
func (w *devToolsWinHandler) MenuItemClicked(id int) {
	fn := w.popupChosen
	w.popupChosen = nil
	if fn != nil {
		fn(id)
	}
}
func (w *devToolsWinHandler) Resized() {
	if !w.active() || w.m.tracker == nil {
		return
	}
	if sz, changed := w.m.tracker.AdoptCurrentSize(); changed {
		w.m.mu.Lock()
		w.m.cfg.Width = sz.Width
		w.m.cfg.Height = sz.Height
		w.m.active.Width = sz.Width
		w.m.active.Height = sz.Height
		w.m.customW = true
		w.m.customH = true
		cfg := w.m.cfg
		w.m.mu.Unlock()
		if w.m.st != nil {
			w.m.st.Mount.Set(cfg)
		}
	}
}
func (w *devToolsWinHandler) Moved()             {}
func (w *devToolsWinHandler) Minimized()         {}
func (w *devToolsWinHandler) Restored()          {}
func (w *devToolsWinHandler) Maximized()         {}
func (w *devToolsWinHandler) Unmaximized()       {}
func (w *devToolsWinHandler) EnteredFullScreen() {}
func (w *devToolsWinHandler) LeftFullScreen()    {}
func (w *devToolsWinHandler) TitleBarChanged()   {}

func (w *devToolsWinHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if !w.active() || w.m.devConn == nil || w.m.devConn.Event == nil {
		return driver.OutcomeIgnored
	}
	conn := w.m.devConn
	sw := w.m.devSW
	win := w.m.devWin

	if ev.Kind == driver.SurfaceResize && sw != nil && ev.Width > 0 && ev.Height > 0 && win != nil {
		scale := float32(1)
		if surf := win.Surface(); surf != nil {
			_, _, ds := surf.Size()
			if ds > 0 {
				scale = float32(ds)
			}
		}
		_ = sw.Resize(max(int(math.Round(ev.Width*float64(scale))), 1), max(int(math.Round(ev.Height*float64(scale))), 1), scale)
	}
	out := conn.Event(ev)
	if ev.Kind == driver.SurfaceFrame && sw != nil && win != nil && w.active() && w.m.devSW == sw {
		if surf := win.Surface(); surf != nil {
			if rr, ok := sw.(gpu.ReadbackRenderer); ok {
				if dw, dh, ds := surf.Size(); dw > 0 && dh > 0 {
					pxW := max(int(math.Round(dw*ds)), 1)
					pxH := max(int(math.Round(dh*ds)), 1)
					need := pxW * pxH * 4
					if cap(w.m.devPix) < need {
						w.m.devPix = make([]byte, need)
					}
					w.m.devPix = w.m.devPix[:need]
					if st, rw, rh, ok := rr.Readback(w.m.devPix); ok {
						w.m.devBGRA = swizzleRGBAToBGRA(w.m.devBGRA, w.m.devPix, st, rw, rh)
						surf.PresentPixels(w.m.devBGRA, st, rw, rh)
					}
				}
			}
		}
	}
	return out
}
