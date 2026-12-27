package host

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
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

// StandaloneDevToolsConfig configures a standalone visual DevTools Workbench
// window attached directly to any non-live (or --live) Etch ctl socket,
// reusing internal/devhost/devtools with zero duplicated UI.
type StandaloneDevToolsConfig struct {
	Backend         driver.Backend
	Addr            string
	Title           string
	Background      bool
	Width           int
	Height          int
	RefreshInterval time.Duration
	OnClose         func()
}

type reconnectingDevClient struct {
	mu     sync.Mutex
	addr   string
	cli    *ctl.Client
	closed atomic.Bool
}

func newReconnectingDevClient(addr string) *reconnectingDevClient {
	return &reconnectingDevClient{addr: strings.TrimSpace(addr)}
}

func (c *reconnectingDevClient) SetAddr(addr string) {
	c.mu.Lock()
	addr = strings.TrimSpace(addr)
	if c.addr != addr {
		if c.cli != nil {
			_ = c.cli.Close()
			c.cli = nil
		}
		c.addr = addr
	}
	c.mu.Unlock()
}

func (c *reconnectingDevClient) Reset() {
	c.mu.Lock()
	if c.cli != nil {
		_ = c.cli.Close()
		c.cli = nil
	}
	c.mu.Unlock()
}

func (c *reconnectingDevClient) Close() error {
	c.closed.Store(true)
	c.Reset()
	return nil
}

func (c *reconnectingDevClient) Command(cmdLine string) (ctl.Response, error) {
	if c == nil || c.closed.Load() {
		return ctl.Response{}, errors.New("devtools: client closed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.addr == "" {
		return ctl.Response{}, errors.New("devtools: control address not configured")
	}
	if c.cli == nil {
		cli, err := ctl.DialTimeout(c.addr, 750*time.Millisecond)
		if err != nil {
			return ctl.Response{}, err
		}
		c.cli = cli
	}
	resp, err := c.cli.Command(cmdLine)
	if err != nil {
		_ = c.cli.Close()
		c.cli = nil
		if c.closed.Load() {
			return ctl.Response{}, err
		}
		cli, derr := ctl.DialTimeout(c.addr, 750*time.Millisecond)
		if derr != nil {
			return ctl.Response{}, derr
		}
		c.cli = cli
		resp, err = c.cli.Command(cmdLine)
		if err != nil {
			_ = c.cli.Close()
			c.cli = nil
			return ctl.Response{}, err
		}
	}
	return resp, nil
}

func (c *reconnectingDevClient) DoJSON(cmdLine string, dst any) error {
	resp, err := c.Command(cmdLine)
	if err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		return errors.New("ctl: command failed")
	}
	if dst != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, dst, ctl.JSONOptions())
	}
	return nil
}

func (c *reconnectingDevClient) Capabilities() (ctl.Capabilities, error) {
	var caps ctl.Capabilities
	if err := c.DoJSON(ctl.CmdCapabilities, &caps); err != nil {
		return ctl.Capabilities{}, err
	}
	return caps, nil
}

// StandaloneDevTools hosts the canonical internal/devhost/devtools Workbench
// in a detached native window against any Etch ctl socket (non-live `etch dev`
// or `ETCH_PROBE_ADDR`).
type StandaloneDevTools struct {
	cfg    StandaloneDevToolsConfig
	client *reconnectingDevClient
	st     *devtools.Store

	mainMu   sync.Mutex
	mainQ    []func()
	mainQuit bool

	workerOnce  sync.Once
	workerStop  chan struct{}
	workerWake  chan struct{}
	workerDone  chan struct{}
	pendingMask atomic.Uint32
	asyncMu     sync.Mutex
	asyncQueue  []mountAsyncTask

	closed      atomic.Bool
	closeOnce   sync.Once
	readyCh     chan struct{}
	readyOnce   sync.Once
	backendInit atomic.Bool

	// Main-thread owned window & rendering state.
	win     driver.Window
	view    *ui.Root
	conn    *content.Conn
	devSW   gpu.Renderer
	devPix  []byte
	devBGRA []byte
}

// NewStandaloneDevTools creates a visual DevTools workbench connected to cfg.Addr.
func NewStandaloneDevTools(cfg StandaloneDevToolsConfig) (*StandaloneDevTools, error) {
	if cfg.Backend == nil {
		return nil, errors.New("devtools: backend is required")
	}
	if strings.TrimSpace(cfg.Addr) == "" {
		return nil, errors.New("devtools: control address is required")
	}
	if strings.TrimSpace(cfg.Title) == "" {
		cfg.Title = "Etch DevTools"
	}
	if cfg.Width <= 0 {
		cfg.Width = 520
	}
	if cfg.Height <= 0 {
		cfg.Height = 760
	}
	if cfg.RefreshInterval <= 0 {
		cfg.RefreshInterval = 500 * time.Millisecond
	}

	cli := newReconnectingDevClient(cfg.Addr)
	st := devtools.NewStore(cli)
	st.Mount.Set(ctl.MountConfig{
		Mode:   ctl.MountDetachedWindow,
		Open:   true,
		Width:  cfg.Width,
		Height: cfg.Height,
	})

	dt := &StandaloneDevTools{
		cfg:        cfg,
		client:     cli,
		st:         st,
		workerStop: make(chan struct{}),
		workerWake: make(chan struct{}, 1),
		workerDone: make(chan struct{}),
		readyCh:    make(chan struct{}),
	}

	st.RunAsync = dt.enqueueAsync
	st.OnMountRequest = func(mc ctl.MountConfig) {
		if !mc.Open {
			dt.Close()
		}
	}
	st.OnScrubChange = func(captureID uint64, maxItem, maxSpan int) {
		dt.enqueueAsync(func() {
			if maxItem < 0 && maxSpan < 0 {
				_, _ = dt.client.Command(ctl.CmdCapture + " exit")
				return
			}
			_, _ = dt.client.Command(fmt.Sprintf("%s scrub %d %d %d", ctl.CmdCapture, captureID, maxItem, maxSpan))
		}, nil)
	}
	st.OnCopyText = func(txt string) {
		if txt == "" {
			return
		}
		dt.postMain(func() {
			if cb := dt.cfg.Backend.Clipboard(); cb != nil {
				cb.WriteText(txt)
			}
		})
	}
	return dt, nil
}

// Store returns the underlying devtools.Store (useful for tests and inspection).
func (d *StandaloneDevTools) Store() *devtools.Store {
	if d == nil {
		return nil
	}
	return d.st
}

// ScheduleRefresh queues an asynchronous masked refresh on the background worker.
func (d *StandaloneDevTools) ScheduleRefresh(mask uint32) {
	if d == nil || d.closed.Load() || mask == 0 {
		return
	}
	d.startWorker()
	d.pendingMask.Or(mask)
	d.wakeWorker()
}

// NotifyReload resets the ctl connection after a Build-Before-Swap reload and
// schedules a full refresh once the swapped child process binds its socket.
func (d *StandaloneDevTools) NotifyReload() {
	if d == nil || d.closed.Load() {
		return
	}
	d.client.Reset()
	d.enqueueAsync(func() {
		// Brief retry window for newly-swapped child ctl socket to accept.
		for range 10 {
			if d.closed.Load() {
				return
			}
			if resp, err := d.client.Command("ping"); err == nil && resp.OK {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if caps, err := d.client.Capabilities(); err == nil {
			d.st.SetCapabilities(caps)
		}
		d.st.RefreshMaskSync(devtools.RefreshMaskAll)
	}, func() {
		d.st.Bump()
	})
}

// Run initializes the backend and runs the DevTools window event loop on the
// calling (locked OS main) thread until ctx is canceled, the window closes, or
// Close is called.
func (d *StandaloneDevTools) Run(ctx context.Context) error {
	if d == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if err := d.cfg.Backend.Init(d, driver.AppOptions{Name: d.cfg.Title, Background: d.cfg.Background || envBackgroundEnabled()}); err != nil {
		d.readyOnce.Do(func() { close(d.readyCh) })
		d.stopWorker()
		_ = d.client.Close()
		return err
	}
	d.backendInit.Store(true)

	if err := d.openWindowOnMain(); err != nil {
		d.readyOnce.Do(func() { close(d.readyCh) })
		d.stopWorker()
		_ = d.client.Close()
		return err
	}
	d.readyOnce.Do(func() { close(d.readyCh) })

	// Start periodic live refresh and initial full sync.
	d.startWorker()
	d.ScheduleRefresh(devtools.RefreshMaskAll)

	stopRefresh := make(chan struct{})
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		ticker := time.NewTicker(d.cfg.RefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopRefresh:
				return
			case <-ctx.Done():
				d.Close()
				return
			case <-ticker.C:
				if d.closed.Load() {
					return
				}
				d.ScheduleRefresh(devtools.RefreshMaskTab)
			}
		}
	}()

	var runErr error
	if !d.closed.Load() {
		runErr = d.cfg.Backend.Run()
	}

	close(stopRefresh)
	<-refreshDone
	d.closeOnce.Do(func() {
		d.closed.Store(true)
	})
	d.stopWorker()
	d.Dispatch()
	d.teardownWindowOnMain()
	_ = d.client.Close()
	if d.cfg.OnClose != nil {
		d.cfg.OnClose()
	}
	return runErr
}

// Close shuts down the DevTools window and makes Run return. Safe from any goroutine.
func (d *StandaloneDevTools) Close() {
	if d == nil {
		return
	}
	d.closeOnce.Do(func() {
		d.closed.Store(true)
		_ = d.client.Close()
		if d.backendInit.Load() {
			if d.cfg.Backend.IsMainThread() {
				d.teardownWindowOnMain()
				d.cfg.Backend.Quit()
			} else {
				d.postMain(func() {
					d.teardownWindowOnMain()
					d.cfg.Backend.Quit()
				})
				d.cfg.Backend.Quit()
			}
		}
	})
}

func (d *StandaloneDevTools) postMain(fn func()) bool {
	if d == nil || fn == nil {
		return false
	}
	d.mainMu.Lock()
	if d.mainQuit {
		d.mainMu.Unlock()
		return false
	}
	d.mainQ = append(d.mainQ, fn)
	d.mainMu.Unlock()
	if d.backendInit.Load() {
		d.cfg.Backend.Signal()
	}
	return true
}

// driver.AppHandler implementation.
func (d *StandaloneDevTools) Ready() {}
func (d *StandaloneDevTools) Dispatch() {
	for {
		d.mainMu.Lock()
		if len(d.mainQ) == 0 {
			d.mainMu.Unlock()
			return
		}
		q := d.mainQ
		d.mainQ = nil
		d.mainMu.Unlock()
		for _, fn := range q {
			if fn != nil {
				fn()
			}
		}
	}
}
func (d *StandaloneDevTools) Post(fn func()) bool                 { return d.postMain(fn) }
func (d *StandaloneDevTools) QuitRequested() bool                 { d.Close(); return true }
func (d *StandaloneDevTools) Terminating()                        { d.Close() }
func (d *StandaloneDevTools) Activated(hasVisible bool)           {}
func (d *StandaloneDevTools) DidBecomeActive()                    {}
func (d *StandaloneDevTools) DidResignActive()                    {}
func (d *StandaloneDevTools) OpenURLs([]string)                   {}
func (d *StandaloneDevTools) OpenFiles([]string)                  {}
func (d *StandaloneDevTools) MenuItemClicked(int)                 {}
func (d *StandaloneDevTools) ThemeChanged()                       {}
func (d *StandaloneDevTools) DisplaysChanged()                    {}
func (d *StandaloneDevTools) LocaleChanged()                      {}
func (d *StandaloneDevTools) PowerEvent(string)                   {}
func (d *StandaloneDevTools) NetworkChanged(driver.NetworkStatus) {}
func (d *StandaloneDevTools) HotkeyPressed(int)                   {}
func (d *StandaloneDevTools) HotkeyBound(int, string)             {}
func (d *StandaloneDevTools) NotificationClicked(string)          {}
func (d *StandaloneDevTools) MemoryWarning()                      {}

func (d *StandaloneDevTools) startWorker() {
	d.workerOnce.Do(func() {
		go d.runWorker()
	})
}

func (d *StandaloneDevTools) stopWorker() {
	d.workerOnce.Do(func() {
		close(d.workerDone)
	})
	select {
	case <-d.workerStop:
	default:
		close(d.workerStop)
	}
	<-d.workerDone
}

func (d *StandaloneDevTools) wakeWorker() {
	select {
	case d.workerWake <- struct{}{}:
	default:
	}
}

func (d *StandaloneDevTools) enqueueAsync(work, onDone func()) {
	if d == nil || d.closed.Load() || work == nil {
		return
	}
	d.startWorker()
	d.asyncMu.Lock()
	d.asyncQueue = append(d.asyncQueue, mountAsyncTask{work: work, onDone: onDone})
	d.asyncMu.Unlock()
	d.wakeWorker()
}

func (d *StandaloneDevTools) runWorker() {
	defer close(d.workerDone)
	for {
		for {
			if d.closed.Load() {
				return
			}
			d.asyncMu.Lock()
			var task mountAsyncTask
			hasTask := len(d.asyncQueue) > 0
			if hasTask {
				task = d.asyncQueue[0]
				d.asyncQueue = d.asyncQueue[1:]
			}
			d.asyncMu.Unlock()
			if hasTask {
				if task.work != nil {
					task.work()
				}
				if task.onDone != nil && !d.closed.Load() {
					doneFn := task.onDone
					d.postMain(func() {
						if !d.closed.Load() {
							doneFn()
						}
					})
				}
				continue
			}

			mask := d.pendingMask.Swap(0)
			if mask == 0 {
				break
			}
			if mask&devtools.RefreshMaskAll != 0 {
				if caps, err := d.client.Capabilities(); err == nil {
					d.st.SetCapabilities(caps)
				}
			}
			d.st.RefreshMaskSync(mask)
			if !d.closed.Load() {
				d.postMain(func() {
					if !d.closed.Load() {
						d.st.Bump()
					}
				})
			}
		}

		select {
		case <-d.workerStop:
			return
		case <-d.workerWake:
		}
	}
}

func (d *StandaloneDevTools) openWindowOnMain() error {
	b := d.cfg.Backend
	w, ht := d.cfg.Width, d.cfg.Height
	opts := driver.WindowOptions{
		Title:       d.cfg.Title,
		Width:       w,
		Height:      ht,
		Resizable:   true,
		Movable:     true,
		Closable:    true,
		Minimizable: true,
		Maximizable: true,
		Focusable:   true,
		HasShadow:   true,
		Center:      true,
		Opacity:     1,
		Surface:     true,
	}
	wh := &standaloneDevWinHandler{d: d}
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
		devtools.RenderView(c, d.st)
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
			Focused:       true,
		},
		Post: func(fn func()) { d.postMain(fn) },
		OpenURL: func(rawURL string, done func(error)) {
			var oerr error
			if sh := b.Shell(); sh != nil {
				oerr = sh.OpenExternal(rawURL)
			} else {
				oerr = driver.ErrUnsupported
			}
			if done != nil {
				d.postMain(func() { done(oerr) })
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
			if !d.closed.Load() && d.win == win {
				win.Show()
			}
		},
	}

	d.win = win
	d.view = devView
	d.conn = conn
	d.devSW = nil

	rtSurf.AttachContent(conn)
	if rtSurf.Renderer() == nil {
		if swR, rerr := rt.NewOffscreenRenderer("software", pxW, pxH, scale); rerr == nil && swR != nil {
			rtSurf.SetRenderer(swR)
			d.devSW = swR
		}
	}
	uibridge.RebuildFrame(devView)
	win.Show()
	if surf != nil {
		surf.RequestFrame(driver.FrameImmediate)
	}
	return nil
}

func (d *StandaloneDevTools) teardownWindowOnMain() {
	if d == nil {
		return
	}
	conn := d.conn
	d.conn = nil
	view := d.view
	d.view = nil
	sw := d.devSW
	d.devSW = nil
	win := d.win
	d.win = nil

	if conn != nil && conn.Detach != nil {
		conn.Detach()
	}
	if view != nil {
		if rtSurf := uibridge.Surface(view); rtSurf != nil && sw != nil && rtSurf.Renderer() == sw {
			rtSurf.SetRenderer(nil)
		}
		view.Detach()
	}
	if sw != nil {
		sw.Destroy()
	}
	if win != nil {
		win.Close()
	}
	go func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()
}

type standaloneDevWinHandler struct {
	d           *StandaloneDevTools
	popupChosen func(int)
}

func (w *standaloneDevWinHandler) ShouldClose() bool { return true }
func (w *standaloneDevWinHandler) Closed()           { w.d.Close() }
func (w *standaloneDevWinHandler) Focused() {
	if w.d.conn != nil {
		w.d.conn.Env.Focused = true
		if w.d.conn.EnvChanged != nil {
			w.d.conn.EnvChanged(w.d.conn.Env, content.EnvFocused)
		}
	}
}
func (w *standaloneDevWinHandler) Blurred() {
	if w.d.conn != nil {
		w.d.conn.Env.Focused = false
		if w.d.conn.EnvChanged != nil {
			w.d.conn.EnvChanged(w.d.conn.Env, content.EnvFocused)
		}
	}
}
func (w *standaloneDevWinHandler) MenuItemClicked(id int) {
	fn := w.popupChosen
	w.popupChosen = nil
	if fn != nil {
		fn(id)
	}
}
func (w *standaloneDevWinHandler) Resized()           {}
func (w *standaloneDevWinHandler) Moved()             {}
func (w *standaloneDevWinHandler) Minimized()         {}
func (w *standaloneDevWinHandler) Restored()          {}
func (w *standaloneDevWinHandler) Maximized()         {}
func (w *standaloneDevWinHandler) Unmaximized()       {}
func (w *standaloneDevWinHandler) EnteredFullScreen() {}
func (w *standaloneDevWinHandler) LeftFullScreen()    {}
func (w *standaloneDevWinHandler) TitleBarChanged()   {}

func (w *standaloneDevWinHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	d := w.d
	if d == nil || d.closed.Load() || d.conn == nil || d.conn.Event == nil {
		return driver.OutcomeIgnored
	}
	if ev.Kind == driver.SurfaceResize && d.devSW != nil && ev.Width > 0 && ev.Height > 0 && d.win != nil {
		scale := float32(1)
		if surf := d.win.Surface(); surf != nil {
			_, _, ds := surf.Size()
			if ds > 0 {
				scale = float32(ds)
			}
		}
		_ = d.devSW.Resize(max(int(math.Round(ev.Width*float64(scale))), 1), max(int(math.Round(ev.Height*float64(scale))), 1), scale)
	}
	out := d.conn.Event(ev)
	if ev.Kind == driver.SurfaceFrame && d.devSW != nil && d.win != nil && !d.closed.Load() {
		if surf := d.win.Surface(); surf != nil {
			if rr, ok := d.devSW.(gpu.ReadbackRenderer); ok {
				if dw, dh, ds := surf.Size(); dw > 0 && dh > 0 {
					pxW := max(int(math.Round(dw*ds)), 1)
					pxH := max(int(math.Round(dh*ds)), 1)
					need := pxW * pxH * 4
					if cap(d.devPix) < need {
						d.devPix = make([]byte, need)
					}
					d.devPix = d.devPix[:need]
					if st, rw, rh, ok := rr.Readback(d.devPix); ok {
						d.devBGRA = swizzleRGBAToBGRA(d.devBGRA, d.devPix, st, rw, rh)
						surf.PresentPixels(d.devBGRA, st, rw, rh)
					}
				}
			}
		}
	}
	return out
}
