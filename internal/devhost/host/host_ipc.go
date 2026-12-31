package host

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

func (c *clientConn) sendMsg(kind proto.MsgKind, payload []byte) error {
	if c == nil || c.closed.Load() {
		return net.ErrClosed
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.fw.WriteFrame(kind, payload)
}

func (c *clientConn) sendJSON(kind proto.MsgKind, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.sendMsg(kind, b)
}

func (c *clientConn) close() {
	if c == nil {
		return
	}
	if c.closed.CompareAndSwap(false, true) {
		if c.done != nil {
			close(c.done)
		}
		if c.conn != nil {
			_ = c.conn.Close()
		}
	}
}

func (h *Host) acceptLoop() {
	defer h.wg.Done()
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.clientMu.Lock()
		h.nextClientGen++
		cc := &clientConn{
			gen:  h.nextClientGen,
			conn: conn,
			fw:   proto.NewFrameWriter(conn),
			done: make(chan struct{}),
		}
		prev := h.client
		h.client = cc
		h.clientMu.Unlock()
		if prev != nil {
			h.failAllSyncWaiters()
			h.postMain(h.closeTransientWindowsOnMain)
			prev.close()
		}
		h.wg.Add(1)
		go h.serveClient(cc)
	}
}

func (h *Host) serveClient(cc *clientConn) {
	defer h.wg.Done()
	defer func() {
		cc.close()
		h.clientMu.Lock()
		wasActive := h.client == cc
		if wasActive {
			h.client = nil
		}
		h.clientMu.Unlock()
		if wasActive {
			h.failAllSyncWaiters()
			h.postMain(h.closeTransientWindowsOnMain)
		}
	}()

	fr := proto.NewFrameReader(cc.conn)
	for {
		kind, payload, err := fr.ReadFrame()
		if err != nil {
			return
		}
		if !h.isClientActive(cc) {
			return
		}
		switch kind {
		case proto.MsgHello:
			hello, _ := proto.DecodeJSON[proto.Hello](payload)
			if err := h.handleHello(cc, hello); err != nil {
				return
			}
		case proto.MsgCreateWindow:
			cw, err := proto.DecodeJSON[proto.CreateWindow](payload)
			if err != nil {
				return
			}
			h.handleCreateWindow(cc, cw)
		case proto.MsgWindowOp:
			if op, err := proto.DecodeJSON[proto.WindowOp](payload); err == nil {
				h.handleWindowOp(cc, op)
			}
		case proto.MsgSurfaceOp:
			if op, err := proto.DecodeJSON[proto.SurfaceOp](payload); err == nil {
				h.handleSurfaceOp(cc, op)
			}
		case proto.MsgPopupMenu:
			if req, err := proto.DecodeJSON[proto.PopupMenuReq](payload); err == nil {
				h.postMain(func() {
					if !h.isClientActive(cc) || h.cfg.Backend == nil {
						return
					}
					var pw driver.Window
					if req.WinID != 0 {
						pw = h.wins[req.WinID]
					}
					if req.Menu != nil {
						h.cfg.Backend.PopupMenu(req.Menu, pw, req.Pos)
					}
				})
			}
		case proto.MsgSetAppMenu:
			if req, err := proto.DecodeJSON[proto.SetAppMenuReq](payload); err == nil {
				h.postMain(func() {
					if !h.isClientActive(cc) {
						return
					}
					h.setCachedAppMenu(req.Menu)
					if h.cfg.Backend != nil {
						h.cfg.Backend.SetApplicationMenu(req.Menu)
					}
				})
			}
		case proto.MsgSetWindowMenu:
			if req, err := proto.DecodeJSON[proto.SetWindowMenuReq](payload); err == nil {
				h.postMain(func() {
					if !h.isClientActive(cc) {
						return
					}
					h.setCachedWindowMenu(req.WinID, req.Menu)
					if w := h.wins[req.WinID]; w != nil {
						w.SetMenu(req.Menu)
					}
				})
			}
		case proto.MsgUpdateMenuItem:
			if req, err := proto.DecodeJSON[proto.UpdateMenuItemReq](payload); err == nil {
				h.postMain(func() {
					if !h.isClientActive(cc) {
						return
					}
					h.updateCachedMenuItem(req.Item)
					if h.cfg.Backend != nil && req.Item != nil {
						h.cfg.Backend.UpdateMenuItem(req.Item)
					}
				})
			}
		case proto.MsgHostRPCReq:
			if req, err := proto.DecodeJSON[proto.HostRPCReq](payload); err == nil {
				h.handleHostRPC(cc, req)
			}
		case proto.MsgSyncReply:
			if sr, err := proto.DecodeSyncReply(payload); err == nil {
				if h.isClientActive(cc) {
					h.resolveSyncWaiter(sr)
				}
			}
		case proto.MsgStatePut:
			if sp, err := proto.DecodeStatePut(payload); err == nil {
				if !h.isClientActive(cc) {
					return
				}
				if sp.Delete {
					h.vault.Delete(sp.Key)
				} else {
					_ = h.vault.Put(sp.Key, sp.Value)
				}
			}
		case proto.MsgStateGet:
			if sg, err := proto.DecodeStateGet(payload); err == nil {
				if !h.isClientActive(cc) {
					return
				}
				rep := proto.StateReply{ReqID: sg.ReqID}
				if sg.All {
					rep.Entries = h.vault.GetAll()
					rep.Found = len(rep.Entries) > 0
				} else if v, ok := h.vault.Get(sg.Key); ok {
					rep.Found = true
					rep.Entries = []proto.StateEntry{{Key: sg.Key, Value: v}}
				}
				_ = cc.sendMsg(proto.MsgStateReply, proto.EncodeStateReply(rep))
			}
		case proto.MsgStateClear:
			if !h.isClientActive(cc) {
				return
			}
			h.vault.Clear()
		case proto.MsgFrame:
			ready, inline, err := proto.DecodeFrameReady(payload)
			if err != nil {
				continue
			}
			h.handleFrameAsync(cc, ready, inline)
		case proto.MsgQuit:
			return
		}
	}
}

func (h *Host) handleHello(cc *clientConn, hello proto.Hello) error {
	if !h.isClientActive(cc) {
		return net.ErrClosed
	}
	hostRecvNS := int64(driver.MonotonicNow())
	if cc != nil && hello.ClientMonoNS > 0 {
		cc.clockOffsetNS.Store(hostRecvNS - hello.ClientMonoNS)
		cc.hasClockOffset.Store(true)
	}
	if h.cfg.Backend != nil {
		select {
		case <-h.backendReady:
		case <-cc.doneChan():
			return net.ErrClosed
		case <-h.quitCh:
			return net.ErrClosed
		case <-time.After(3 * time.Second):
		}
	}
	if !h.isClientActive(cc) {
		return net.ErrClosed
	}
	ack, ok := runOnMainResult(h, func() proto.HelloAck {
		out := proto.HelloAck{
			Version:     proto.FrameVersion2,
			RefreshRate: 60,
			Scale:       1,
			GPUCaps:     h.probeHostCapsOnMain(),
			HostMonoNS:  int64(driver.MonotonicNow()),
		}
		if h.cfg.Backend != nil {
			out.Dark = h.cfg.Backend.Theme().IsDark()
			out.Prefs = h.cfg.Backend.Theme().Preferences()
			out.UIFont = h.cfg.Backend.Theme().UIFont()
			out.FontRendering = h.cfg.Backend.Theme().FontRendering()
			if cb, ok := h.cfg.Backend.(driver.CapabilityBackend); ok {
				out.Capabilities = cb.Capabilities()
			} else {
				out.Capabilities = driver.CapAll
			}
			disps := h.cfg.Backend.Screen().Displays()
			out.Displays = disps
			if len(disps) > 0 && disps[0].ScaleFactor > 0 {
				out.Scale = disps[0].ScaleFactor
			}
			if sp, ok := h.cfg.Backend.(driver.SpellingProvider); ok && sp.Spelling() != nil {
				out.Spelling = true
			}
		}
		return out
	})
	if !ok {
		ack = proto.HelloAck{
			Version:     proto.FrameVersion2,
			RefreshRate: 60,
			Scale:       1,
			HostMonoNS:  int64(driver.MonotonicNow()),
		}
	}
	h.shmMu.RLock()
	shm := h.shm
	if shm != nil {
		ack.SHMPath = shm.Path()
		ack.SHMSlotSize = shm.SlotSize()
	}
	h.shmMu.RUnlock()
	if !h.isClientActive(cc) {
		return net.ErrClosed
	}
	return cc.sendJSON(proto.MsgHelloAck, ack)
}

func (h *Host) handleCreateWindow(cc *clientConn, cw proto.CreateWindow) {
	if !h.isClientActive(cc) {
		return
	}
	select {
	case <-h.backendReady:
	case <-cc.doneChan():
		return
	case <-h.quitCh:
		return
	case <-time.After(3 * time.Second):
	}
	if !h.isClientActive(cc) {
		return
	}

	type winRes struct {
		winID   uint32
		reused  bool
		metrics proto.WindowMetrics
		err     error
	}
	ch := make(chan winRes, 1)
	h.postMain(func() {
		// Always signal ch on early return so serveClient never blocks forever.
		if h.closedOrQuitting() || !h.isClientActive(cc) {
			ch <- winRes{err: net.ErrClosed}
			return
		}
		if h.cfg.Backend == nil {
			canReusePrimary := h.winCreated && !cc.ownsWin(1) && !cw.Panel && cw.Flyout == nil
			winID := uint32(1)
			reused := false
			if canReusePrimary {
				winID = 1
				reused = true
			} else if h.winCreated || cw.Panel || cw.Flyout != nil {
				if h.nextWinID < 2 {
					h.nextWinID = 2
				}
				winID = h.nextWinID
				h.nextWinID++
			} else if h.nextWinID < 2 {
				h.nextWinID = 2
			}
			w := max(cw.Width, 1)
			ht := max(cw.Height, 1)
			m := proto.WindowMetrics{
				SurfWidth:  float64(w),
				SurfHeight: float64(ht),
				Scale:      1,
				Visible:    !cw.Hidden && cw.Flyout == nil,
			}
			h.winCreated = true
			cc.claimWin(winID)
			h.winMetrics[winID] = m
			ch <- winRes{winID: winID, reused: reused, metrics: m}
			return
		}

		// Reuse primary persistent host window ONLY during hot-reload/standby handover
		// when this connection does not already own WinID == 1.
		if existing := h.wins[1]; existing != nil && !cc.ownsWin(1) && !cw.Panel && cw.Flyout == nil {
			opts := cw.ToDriverOptions()
			wasStandby := h.standbyCreated
			reused := !wasStandby
			h.standbyCreated = false
			if opts != nil {
				if opts.Title != "" {
					existing.SetTitle(opts.Title)
				}
				if wasStandby {
					existing.SetResizable(opts.Resizable)
					existing.SetMovable(opts.Movable)
					existing.SetClosable(opts.Closable)
					existing.SetLevel(opts.Level)
					existing.SetHasShadow(opts.HasShadow)
					if opts.MinSize.Width > 0 || opts.MinSize.Height > 0 {
						existing.SetMinimumSize(opts.MinSize)
					}
					if opts.MaxSize.Width > 0 || opts.MaxSize.Height > 0 {
						existing.SetMaximumSize(opts.MaxSize)
					}
					if opts.Width > 0 && opts.Height > 0 {
						cb := existing.ContentBounds()
						if cb.Width != opts.Width || cb.Height != opts.Height {
							existing.SetContentBounds(driver.Rect{X: cb.X, Y: cb.Y, Width: opts.Width, Height: opts.Height})
							if opts.Center {
								existing.Center()
							}
						}
					}
					if opts.FullScreen {
						existing.SetFullScreen(true)
					} else if opts.Maximized {
						existing.Maximize()
					}
					if cw.Hidden {
						existing.Hide()
					}
				} else if opts.MinSize.Width > 0 || opts.MinSize.Height > 0 || opts.MaxSize.Width > 0 || opts.MaxSize.Height > 0 {
					if opts.MinSize.Width > 0 || opts.MinSize.Height > 0 {
						existing.SetMinimumSize(opts.MinSize)
					}
					if opts.MaxSize.Width > 0 || opts.MaxSize.Height > 0 {
						existing.SetMaximumSize(opts.MaxSize)
					}
					if !existing.IsMaximized() && !existing.IsFullScreen() {
						b := existing.Bounds()
						if b.Width > 0 && b.Height > 0 {
							w, ht := driver.ClampWindowSize(b.Width, b.Height, opts.MinSize, opts.MaxSize)
							if w != b.Width || ht != b.Height {
								existing.SetBounds(driver.Rect{X: b.X, Y: b.Y, Width: w, Height: ht})
							}
						}
					}
				}
			}
			cc.claimWin(1)
			m := snapshotMetrics(existing, opts)
			if cw.Hidden {
				m.Visible = existing.IsVisible()
			}
			h.winMetrics[1] = m
			ch <- winRes{winID: 1, reused: reused, metrics: m}
			return
		}

		winID := uint32(1)
		if h.wins[1] != nil || cw.Panel || cw.Flyout != nil {
			if h.nextWinID < 2 {
				h.nextWinID = 2
			}
			winID = h.nextWinID
			h.nextWinID++
		} else if h.nextWinID < 2 {
			h.nextWinID = 2
		}

		opts := cw.ToDriverOptions()
		if cw.ParentWinID != 0 {
			opts.Parent = h.wins[cw.ParentWinID]
		}
		w, err := h.cfg.Backend.NewWindow(opts, &hostWindowHandler{h: h, winID: winID})
		if err != nil {
			ch <- winRes{err: err}
			return
		}
		if pref := strings.ToLower(strings.TrimSpace(h.cfg.GPUPref)); pref != "software" && pref != "sw" {
			if surf := w.Surface(); surf != nil {
				_ = surf.Native()
			}
		}
		h.wins[winID] = w
		h.winCreated = true
		cc.claimWin(winID)
		m := snapshotMetrics(w, opts)
		if cw.Hidden || cw.Flyout != nil {
			m.Visible = w.IsVisible()
		}
		h.winMetrics[winID] = m
		if winID == 1 && h.mount != nil && h.mount.IsOpen() {
			h.mount.applyEffectiveOnMain(h.mount.Config())
		}
		ch <- winRes{winID: winID, metrics: m}
	})

	var res winRes
	select {
	case res = <-ch:
	case <-cc.doneChan():
		return
	case <-h.quitCh:
		return
	}
	if res.err != nil {
		_ = cc.sendJSON(proto.MsgWindowCreated, proto.WindowCreated{ReqID: cw.ReqID, Error: res.err.Error()})
		return
	}
	if !h.isClientActive(cc) {
		return
	}
	if cc != nil && res.winID == 1 {
		cc.reusedStartup.Store(res.reused)
	}
	_ = cc.sendJSON(proto.MsgWindowCreated, proto.WindowCreated{
		ReqID:   cw.ReqID,
		WinID:   res.winID,
		Reused:  res.reused,
		Metrics: res.metrics,
	})
	if res.reused && res.winID == 1 && res.metrics.Visible && h.isClientActive(cc) {
		// Kick an immediate SurfaceFrame so newly swapped Process B paints onto the reused window.
		h.forwardSurfaceEvent(1, driver.SurfaceEvent{
			Kind:      driver.SurfaceFrame,
			Paced:     true,
			Timestamp: driver.MonotonicNow(),
		})
	}
}

func snapshotMetrics(w driver.Window, opts *driver.WindowOptions) proto.WindowMetrics {
	m := proto.WindowMetrics{
		Bounds:        w.Bounds(),
		ContentBounds: w.ContentBounds(),
		TitleBar:      w.TitleBar(),
		CornerRadius:  w.CornerRadius(),
		Scale:         1,
		RefreshRate:   60,
		Visible:       w.IsVisible() || opts != nil,
		Focused:       w.IsFocused(),
		Minimized:     w.IsMinimized(),
		Maximized:     w.IsMaximized(),
		FullScreen:    w.IsFullScreen(),
	}
	if opts != nil {
		m.SurfWidth = float64(max(opts.Width, 1))
		m.SurfHeight = float64(max(opts.Height, 1))
	}
	if surf := w.Surface(); surf != nil {
		sw, sh, sc := surf.Size()
		if sw > 0 && sh > 0 {
			m.SurfWidth, m.SurfHeight = sw, sh
		}
		if sc > 0 {
			m.Scale = sc
		}
		if rr := surf.RefreshRate(); rr > 0 {
			m.RefreshRate = rr
		}
		m.Caps = surf.Caps()
		m.Occluded = surf.Occluded()
		m.WideGamut = surf.WideGamut()
		m.ShowsMaterial = surf.ShowsMaterial()
	}
	return m
}

func (h *Host) handleWindowOp(cc *clientConn, op proto.WindowOp) {
	if !h.isClientActive(cc) {
		return
	}
	h.postMain(func() {
		if !h.isClientActive(cc) {
			return
		}
		if op.Kind == proto.WinOpClose {
			cc.releaseWin(op.WinID)
			w := h.wins[op.WinID]
			if w == nil && op.WinID == 1 {
				w = h.primaryWindowOnMain()
			}
			if op.WinID > 1 {
				h.destroyChildRendererOnMain(op.WinID)
				h.setWinTextInput(op.WinID, false)
				delete(h.wins, op.WinID)
				delete(h.winMetrics, op.WinID)
				if w != nil {
					w.Close()
				}
				return
			}
			// During hot-reload transitions, preserve Process A's persistent primary window
			// so Process B #2 takes over without flicker; for explicit Window.Close() during
			// normal execution, close the primary window so host and client stay in sync.
			if h.isReloadTransition() {
				return
			}
			h.teardownPrimaryWindowOnMain()
			h.setWinTextInput(1, false)
			delete(h.wins, 1)
			delete(h.winMetrics, 1)
			h.winCreated = len(h.wins) > 0
			if w != nil {
				w.Close()
			}
			return
		}
		w := h.wins[op.WinID]
		if w == nil && op.WinID == 1 {
			w = h.primaryWindowOnMain()
		}
		if w == nil {
			return
		}
		reused := op.WinID <= 1 && cc != nil && cc.reusedStartup.Load()
		switch op.Kind {
		case proto.WinOpPlaceFlyout:
			if op.Flyout != nil {
				w.PlaceFlyout(*op.Flyout.ToDriver(), op.Size)
				h.winMetrics[op.WinID] = snapshotMetrics(w, nil)
			}
			return
		case proto.WinOpShow:
			wasVisible := w.IsVisible()
			if !wasVisible {
				if reused || (h.backgroundMode() && (h.cfg.Backend == nil || !h.cfg.Backend.App().IsActive())) {
					w.ShowInactive()
				} else {
					w.Show()
				}
			}
			h.winMetrics[op.WinID] = snapshotMetrics(w, nil)
			if op.WinID == 1 {
				h.kickInitialFrameOnMain(cc, wasVisible)
			}
			return
		case proto.WinOpShowInactive:
			wasVisible := w.IsVisible()
			if !wasVisible {
				w.ShowInactive()
			}
			h.winMetrics[op.WinID] = snapshotMetrics(w, nil)
			if op.WinID == 1 {
				h.kickInitialFrameOnMain(cc, wasVisible)
			}
			return
		case proto.WinOpFocus:
			if !reused && !(h.backgroundMode() && (h.cfg.Backend == nil || !h.cfg.Backend.App().IsActive())) {
				w.Focus()
			}
			return
		case proto.WinOpSetVibrancy:
			w.SetVibrancy(op.Text)
			return
		case proto.WinOpSetVibrancyTint:
			w.SetVibrancyTint(op.Color)
			return
		case proto.WinOpSetTitle:
			w.SetTitle(op.Text)
			return
		case proto.WinOpSetBounds:
			w.SetBounds(op.Rect)
			return
		case proto.WinOpSetContentBound:
			w.SetContentBounds(op.Rect)
			return
		case proto.WinOpSetMinSize:
			w.SetMinimumSize(op.Size)
			return
		case proto.WinOpSetMaxSize:
			w.SetMaximumSize(op.Size)
			return
		case proto.WinOpSetLevel:
			w.SetLevel(driver.WindowLevel(op.Int))
			return
		case proto.WinOpSetOpacity:
			w.SetOpacity(op.Float)
			return
		case proto.WinOpSetBG:
			if op.Color != nil {
				w.SetBackgroundColor(*op.Color)
			}
			return
		}
		if fn, ok := winZeroOps[op.Kind]; ok {
			fn(w)
			return
		}
		if fn, ok := winBoolOps[op.Kind]; ok {
			fn(w, op.Bool)
		}
	})
}

func (h *Host) kickInitialFrameOnMain(cc *clientConn, wasVisible bool) {
	w := h.primaryWindowOnMain()
	if w == nil || w.Surface() == nil {
		return
	}
	if !wasVisible {
		h.clientReqFrame.Store(true)
		w.Surface().RequestFrame(driver.FrameImmediate)
		return
	}
	if cc != nil {
		_ = cc.sendMsg(proto.MsgSurfaceEvent, proto.AppendSurfaceEvent(nil, proto.SurfaceEventMsg{
			WinID: 1,
			Event: driver.SurfaceEvent{
				Kind:      driver.SurfaceFrame,
				Paced:     true,
				Timestamp: driver.MonotonicNow(),
			},
		}))
	}
}

var (
	winZeroOps = map[proto.WindowOpKind]func(driver.Window){
		proto.WinOpHide:        driver.Window.Hide,
		proto.WinOpBlur:        driver.Window.Blur,
		proto.WinOpCenter:      driver.Window.Center,
		proto.WinOpMinimize:    driver.Window.Minimize,
		proto.WinOpMaximize:    driver.Window.Maximize,
		proto.WinOpUnmaximize:  driver.Window.Unmaximize,
		proto.WinOpRestore:     driver.Window.Restore,
		proto.WinOpStartDrag:   driver.Window.StartDrag,
		proto.WinOpTitleDouble: driver.Window.TitleBarDoubleClicked,
	}
	winBoolOps = map[proto.WindowOpKind]func(driver.Window, bool){
		proto.WinOpSetFullScreen:  driver.Window.SetFullScreen,
		proto.WinOpSetResizable:   driver.Window.SetResizable,
		proto.WinOpSetMovable:     driver.Window.SetMovable,
		proto.WinOpSetHasShadow:   driver.Window.SetHasShadow,
		proto.WinOpSetIgnoreMouse: driver.Window.SetIgnoreMouseEvents,
	}
)

func (h *Host) handleSurfaceOp(cc *clientConn, op proto.SurfaceOp) {
	if !h.isClientActive(cc) {
		return
	}
	h.postMain(func() {
		if !h.isClientActive(cc) {
			return
		}
		w := h.wins[op.WinID]
		if w == nil && op.WinID == 1 {
			w = h.primaryWindowOnMain()
		}
		if w == nil {
			return
		}
		surf := w.Surface()
		if surf == nil {
			return
		}
		switch op.Kind {
		case proto.SurfOpRequestFrame:
			if op.WinID <= 1 {
				h.clientReqFrame.Store(true)
			}
			surf.RequestFrame(op.Urgency)
		case proto.SurfOpFrameNow:
			if op.WinID <= 1 {
				h.clientReqFrame.Store(true)
			}
			surf.FrameNow()
		case proto.SurfOpSetFrameRate:
			surf.SetFrameRate(op.FPS)
		case proto.SurfOpSetResidency:
			tier := op.Residency
			if op.WinID <= 1 {
				// Guard visible host surface from being paused into Hidden residency during Process B idle/reload.
				if !surf.Occluded() {
					if tier == driver.ResidencyHidden {
						tier = driver.ResidencyTier1A
					} else if tier == driver.ResidencyTier1B && h.clientReqFrame.Load() {
						tier = driver.ResidencyActive
					}
				}
				surf.SetResidency(tier)
				if h.renderer != nil {
					h.renderer.SetResidency(tier)
				}
			} else {
				surf.SetResidency(tier)
				if cr := h.childRenderers[op.WinID]; cr != nil && cr.r != nil {
					cr.r.SetResidency(tier)
				}
			}
		case proto.SurfOpSetBackground:
			surf.SetBackground(op.Color)
		case proto.SurfOpSetOpaque:
			surf.SetOpaque(op.Bool)
		case proto.SurfOpFirstFrame:
			if op.WinID <= 1 {
				if !h.firstSent {
					h.firstSent = true
					surf.FirstFrame()
				}
			} else {
				surf.FirstFrame()
			}
		case proto.SurfOpSetCursor:
			surf.SetCursor(op.Cursor)
		case proto.SurfOpSetDropFormats:
			surf.SetDropFormats(op.DropFormats)
		case proto.SurfOpSetTextInput:
			if op.TextInput != nil {
				winID := op.WinID
				if winID == 0 {
					winID = 1
				}
				h.setWinTextInput(winID, op.TextInput.Active)
				surf.SetTextInput(driver.TextInputState{
					Active:        op.TextInput.Active,
					Purpose:       op.TextInput.Purpose,
					Caret:         op.TextInput.Caret,
					Text:          op.TextInput.Text,
					Start:         op.TextInput.Start,
					End:           op.TextInput.End,
					NoInputMethod: op.TextInput.NoInputMethod,
				})
			}
		case proto.SurfOpStartDataDrag:
			if op.Drag != nil {
				winID := op.WinID
				if winID == 0 {
					winID = 1
				}
				done := func(res transfer.Result) {
					errText := ""
					if res.Err != nil {
						errText = res.Err.Error()
					}
					if !h.isClientActive(cc) {
						return
					}
					target := cc
					if target == nil {
						target = h.activeClient()
					}
					if target != nil {
						_ = target.sendJSON(proto.MsgDragDone, proto.DragDone{
							WinID: winID, Operation: res.Operation, Canceled: res.Canceled, Escaped: res.Escaped,
							PointX: res.Point.X, PointY: res.Point.Y, Err: errText,
						})
					}
				}
				data, err := wireToTransferValidated(op.Drag.Items)
				if err != nil {
					done(transfer.Result{Canceled: true, Err: err})
					return
				}
				req := driver.DragRequest{
					Data: data, Operations: op.Drag.Operations, Session: op.Drag.Session,
					X: op.Drag.X, Y: op.Drag.Y, Preview: op.Drag.Preview,
					Width: op.Drag.Width, Height: op.Drag.Height, HotX: op.Drag.HotX, HotY: op.Drag.HotY,
					Done: done,
				}
				if err := driver.ValidateDragRequest(&req); err != nil {
					done(transfer.Result{Canceled: true, Err: err})
					return
				}
				surf.StartDataDrag(req)
			}
		case proto.SurfOpCancelDataDrag:
			surf.CancelDataDrag()
		}
	})
}

func setRPCErr(rep *proto.HostRPCReply, err error) {
	if err == nil {
		return
	}
	rep.Err = err.Error()
	if errors.Is(err, driver.ErrUnsupported) {
		rep.Unsupported = true
	}
}

func rawJSON(v any) jsontext.Value { b, _ := json.Marshal(v); return jsontext.Value(b) }

func transferToWire(data transfer.Data) []proto.DragItemWire {
	var out []proto.DragItemWire
	for _, it := range data.Items() {
		fmap := make(map[transfer.Format][]byte)
		for _, f := range it.Formats() {
			if raw, err := it.Read(f); err == nil {
				fmap[f] = raw
			}
		}
		out = append(out, proto.DragItemWire{Formats: fmap})
	}
	return out
}

func isValidWireFormat(f transfer.Format) bool {
	return f != "" && !strings.ContainsAny(string(f), "\x00\r\n")
}

func wireToTransfer(wire []proto.DragItemWire) transfer.Data {
	items := make([]transfer.Item, 0, len(wire))
	for _, wi := range wire {
		reps := make([]transfer.Representation, 0, len(wi.Formats))
		for fk, raw := range wi.Formats {
			if !isValidWireFormat(fk) {
				continue
			}
			reps = append(reps, transfer.Bytes(fk, raw))
		}
		if len(reps) == 0 {
			continue
		}
		items = append(items, transfer.NewItem(reps...))
	}
	return transfer.New(items...)
}

func wireToTransferValidated(wire []proto.DragItemWire) (transfer.Data, error) {
	if len(wire) == 0 {
		return transfer.Data{}, errors.New("etch: a data drag needs non-reserved representations")
	}
	items := make([]transfer.Item, 0, len(wire))
	for _, wi := range wire {
		if len(wi.Formats) == 0 {
			return transfer.Data{}, errors.New("etch: a data drag needs non-reserved representations")
		}
		reps := make([]transfer.Representation, 0, len(wi.Formats))
		for fk, raw := range wi.Formats {
			if !isValidWireFormat(fk) {
				return transfer.Data{}, errors.New("etch: invalid drag transfer format")
			}
			reps = append(reps, transfer.Bytes(fk, raw))
		}
		items = append(items, transfer.NewItem(reps...))
	}
	return transfer.New(items...), nil
}

func (h *Host) handleClipboardSubRPC(b driver.Backend, req proto.HostRPCReq, rep *proto.HostRPCReply) {
	cb := b.Clipboard()
	if cb == nil {
		rep.Err = "clipboard unavailable"
		return
	}
	switch req.Op {
	case "clip.read_text":
		rep.Text = cb.ReadText()
	case "clip.write_text":
		cb.WriteText(req.Text)
	case "clip.read_html":
		rep.Text = cb.ReadHTML()
	case "clip.write_html":
		cb.WriteHTML(req.Text)
	case "clip.read_image":
		rep.Bytes = cb.ReadImage()
	case "clip.write_image":
		setRPCErr(rep, cb.WriteImage(req.Bytes))
	case "clip.clear":
		cb.Clear()
	case "clip.available_formats":
		rep.Strings = cb.AvailableFormats()
	case "clip.transfer_formats":
		rep.Data = rawJSON(cb.Formats())
	case "clip.flush":
		setRPCErr(rep, cb.Flush())
	case "clip.close":
		cb.Close()
	case "clip.read_data":
		var fmts []transfer.Format
		_ = json.Unmarshal(req.Arg, &fmts)
		if data, err := cb.ReadData(fmts); err != nil {
			setRPCErr(rep, err)
		} else {
			rep.Data = rawJSON(transferToWire(data))
		}
	case "clip.write_data":
		var wire []proto.DragItemWire
		_ = json.Unmarshal(req.Arg, &wire)
		setRPCErr(rep, cb.WriteData(wireToTransfer(wire), req.Bool, nil))
	}
}

func (h *Host) handleHostRPC(cc *clientConn, req proto.HostRPCReq) {
	if !h.isClientActive(cc) {
		return
	}
	h.postMain(func() {
		if !h.isClientActive(cc) {
			return
		}
		rep := proto.HostRPCReply{ReqID: req.ReqID}
		b := h.cfg.Backend
		if b == nil {
			rep.Err, rep.Unsupported = "host backend unavailable", true
			_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
			return
		}
		var pw driver.Window
		if req.WinID != 0 {
			pw = h.wins[req.WinID]
		}
		switch req.Op {
		case "theme.set_source":
			b.Theme().SetSource(req.Text)
			rep.Bool = b.Theme().IsDark()
		case "screen.cursor_point":
			rep.Data = rawJSON(b.Screen().CursorPoint())
		case "menu.popup":
			var pm proto.PopupMenuReq
			_ = json.Unmarshal(req.Arg, &pm)
			if pm.Menu != nil {
				if pw == nil && pm.WinID != 0 {
					pw = h.wins[pm.WinID]
				}
				h.activeModalRPCs.Add(1)
				b.PopupMenu(pm.Menu, pw, pm.Pos)
				h.activeModalRPCs.Add(-1)
			}
		case "def.show":
			if pw == nil && req.WinID <= 1 {
				pw = h.primaryWindowOnMain()
			}
			if pw != nil {
				if ds, ok := pw.Surface().(driver.DefinitionSurface); ok {
					var f driver.DefinitionFont
					_ = json.Unmarshal(req.Arg, &f)
					rep.Bool = ds.ShowDefinition(req.Text, req.X, req.Y, f)
				}
			}
		case "dialog.open":
			var o driver.OpenDialogOptions
			_ = json.Unmarshal(req.Arg, &o)
			h.activeModalRPCs.Add(1)
			var doneOnce sync.Once
			b.Dialogs().ShowOpenDialog(pw, &o, func(paths []string, err error) {
				doneOnce.Do(func() { h.activeModalRPCs.Add(-1) })
				rep.Strings = paths
				setRPCErr(&rep, err)
				_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
			})
			return
		case "dialog.save":
			var o driver.SaveDialogOptions
			_ = json.Unmarshal(req.Arg, &o)
			h.activeModalRPCs.Add(1)
			var doneOnce sync.Once
			b.Dialogs().ShowSaveDialog(pw, &o, func(path string, err error) {
				doneOnce.Do(func() { h.activeModalRPCs.Add(-1) })
				rep.Text = path
				setRPCErr(&rep, err)
				_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
			})
			return
		case "dialog.message":
			var o driver.MessageBoxOptions
			_ = json.Unmarshal(req.Arg, &o)
			h.activeModalRPCs.Add(1)
			var doneOnce sync.Once
			b.Dialogs().ShowMessageBox(pw, &o, func(res driver.MessageBoxResult, err error) {
				doneOnce.Do(func() { h.activeModalRPCs.Add(-1) })
				rep.Data = rawJSON(res)
				setRPCErr(&rep, err)
				_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
			})
			return
		case "shell.open_external":
			setRPCErr(&rep, b.Shell().OpenExternal(req.Text))
		case "shell.open_path":
			setRPCErr(&rep, b.Shell().OpenPath(req.Text))
		case "shell.show_in_folder":
			setRPCErr(&rep, b.Shell().ShowItemInFolder(req.Text))
		case "shell.trash":
			setRPCErr(&rep, b.Shell().TrashItem(req.Text))
		case "shell.trash_result":
			var err error
			rep.Text, err = b.Shell().TrashItemResult(req.Text)
			setRPCErr(&rep, err)
		case "shell.preview":
			setRPCErr(&rep, b.Shell().PreviewItem(req.Text))
		case "shell.beep":
			b.Shell().Beep()
		case "shell.file_icon":
			var err error
			rep.Bytes, err = b.Shell().FileIcon(req.Text, req.Int)
			setRPCErr(&rep, err)
		case "shell.type_icon":
			var err error
			rep.Bytes, err = b.Shell().TypeIcon(req.Text, req.Int)
			setRPCErr(&rep, err)
		case "shell.open_app":
			setRPCErr(&rep, b.Shell().OpenApplication(req.Text))
		case "shell.default_app":
			app, err := b.Shell().DefaultApp(req.Text)
			rep.Data = rawJSON(app)
			setRPCErr(&rep, err)
		case "app.set_policy":
			b.App().SetActivationPolicy(req.Text)
		case "app.activate":
			b.App().Activate()
		case "app.allow_fg":
			b.App().AllowForeground()
		case "app.hide":
			b.App().Hide()
		case "app.unhide":
			b.App().Unhide()
		case "app.is_hidden":
			rep.Bool = b.App().IsHidden()
		case "app.is_active":
			rep.Bool = b.App().IsActive()
		case "app.set_badge":
			b.App().SetBadge(req.Text)
		case "app.badge":
			rep.Text = b.App().Badge()
		case "app.bounce":
			rep.Int = b.App().Bounce(req.Bool)
		case "app.cancel_bounce":
			b.App().CancelBounce(req.Int)
		case "app.set_dock_icon":
			setRPCErr(&rep, b.App().SetDockIcon(req.Bytes))
		case "app.set_dock_menu":
			var m *driver.Menu
			_ = json.Unmarshal(req.Arg, &m)
			b.App().SetDockMenu(m)
		case "app.show_about":
			var o driver.AboutPanelOptions
			_ = json.Unmarshal(req.Arg, &o)
			b.App().ShowAboutPanel(o)
		case "app.pref_langs":
			rep.Strings = b.App().PreferredLanguages()
		case "app.region":
			rep.Data = rawJSON(b.App().Region())
		case "app.saved_locale":
			rep.Text, rep.Bool = b.App().SavedLocale()
		case "app.save_locale":
			rep.Bool = b.App().SaveLocale(req.Text)
		case "app.set_langs":
			b.App().SetLanguages(req.Strings, req.Bool)
		case "app.reg_scheme":
			setRPCErr(&rep, b.App().RegisterURLScheme(req.Text, req.Text2, req.Text3))
		case "app.unreg_scheme":
			setRPCErr(&rep, b.App().UnregisterURLScheme(req.Text, req.Text2, req.Text3))
		case "app.is_scheme":
			rep.Bool = b.App().IsURLSchemeRegistered(req.Text, req.Text2, req.Text3)
		case "app.set_login":
			setRPCErr(&rep, b.App().SetOpenAtLogin(req.Bool, req.Text, req.Text2, req.Text3))
		case "app.open_login":
			rep.Bool = b.App().OpenAtLogin(req.Text, req.Text2, req.Text3)
		case "app.opened_login":
			rep.Bool = b.App().OpenedAtLogin()
		case "app.package":
			info, ok := b.App().Package()
			rep.Bool, rep.Data = ok, rawJSON(info)
		case "app.add_recent":
			setRPCErr(&rep, b.App().AddRecentDocument(req.Text))
		case "app.clear_recent":
			setRPCErr(&rep, b.App().ClearRecentDocuments())
		case "app.set_jumplist":
			var jl driver.JumpList
			_ = json.Unmarshal(req.Arg, &jl)
			setRPCErr(&rep, b.App().SetJumpList(jl))
		default:
			if strings.HasPrefix(req.Op, "clip.") {
				h.handleClipboardSubRPC(b, req, &rep)
			} else if strings.HasPrefix(req.Op, "spell.") {
				h.handleSpellingRPC(cc, b, req, rep)
				return
			}
		}
		_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
	})
}

func (h *Host) handleSpellingRPC(cc *clientConn, b driver.Backend, req proto.HostRPCReq, rep proto.HostRPCReply) bool {
	spProv, ok := b.(driver.SpellingProvider)
	var sp driver.Spelling
	if ok {
		sp = spProv.Spelling()
	}
	if sp == nil {
		rep.Unsupported = true
		_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
		return true
	}
	switch req.Op {
	case "spell.check":
		rep.Data = rawJSON(sp.CheckText(req.Text, req.Bool))
	case "spell.guesses":
		rep.Strings = sp.Guesses(req.Text, req.Int, req.Int2)
	case "spell.correction":
		rep.Text = sp.Correction(req.Text, req.Int, req.Int2)
	case "spell.learn":
		sp.LearnWord(req.Text)
	case "spell.unlearn":
		sp.UnlearnWord(req.Text)
	case "spell.has_learned":
		rep.Bool = sp.HasLearnedWord(req.Text)
	case "spell.auto_correct":
		rep.Bool = sp.CorrectsAutomatically()
	case "spell.predicts_inline":
		rep.Bool = sp.PredictsInline()
	case "spell.predict":
		sp.Predict(req.Text, req.Int, func(s string) {
			rep.Text = s
			_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
		})
		return true
	}
	_ = cc.sendJSON(proto.MsgHostRPCReply, rep)
	return true
}

func (h *Host) allocSyncWaiter() (uint64, chan proto.SyncReply) {
	ch := make(chan proto.SyncReply, 1)
	h.syncMu.Lock()
	h.nextSyncID++
	id := h.nextSyncID
	h.pendingSync[id] = ch
	h.syncMu.Unlock()
	return id, ch
}

func (h *Host) wakeSyncWaiters() {
	if h == nil || h.syncWaitDepth.Load() <= 0 {
		return
	}
	if h.cfg.Backend != nil {
		select {
		case <-h.backendReady:
			h.cfg.Backend.Wake()
		default:
		}
	}
}

func (h *Host) resolveSyncWaiter(sr proto.SyncReply) {
	h.syncMu.Lock()
	ch := h.pendingSync[sr.ReqID]
	delete(h.pendingSync, sr.ReqID)
	h.syncMu.Unlock()
	if ch != nil {
		ch <- sr
		h.wakeSyncWaiters()
	}
}

func (h *Host) dropSyncWaiter(id uint64) {
	h.syncMu.Lock()
	delete(h.pendingSync, id)
	h.syncMu.Unlock()
}

func (h *Host) failAllSyncWaiters() {
	h.syncMu.Lock()
	had := len(h.pendingSync) > 0
	for id, ch := range h.pendingSync {
		delete(h.pendingSync, id)
		close(ch)
	}
	h.syncMu.Unlock()
	if had {
		h.wakeSyncWaiters()
	}
}

const (
	maxSyncWaitDepth = 4
	maxModalSyncWait = 5 * time.Minute
)

// waitSyncReply waits for a synchronous IPC reply from Process B.
// When called on Host's main thread, it re-entrantly pumps h.Dispatch() and
// Backend.Step() so HostRPCs made by Process B inside ShouldClose/DataDrop
// (such as unsaved-changes dialogs, clipboard reads, or NewWindow) execute
// without AB-BA deadlock.
func (h *Host) waitSyncReply(reqID uint64, waitCh chan proto.SyncReply, timeout time.Duration) (proto.SyncReply, bool) {
	if !h.isMainThread() {
		t := time.NewTimer(timeout)
		defer t.Stop()
		select {
		case rep, ok := <-waitCh:
			return rep, ok
		case <-h.quitCh:
			h.dropSyncWaiter(reqID)
			return proto.SyncReply{}, false
		case <-t.C:
			h.dropSyncWaiter(reqID)
			return proto.SyncReply{}, false
		}
	}

	depth := h.syncWaitDepth.Add(1)
	defer h.syncWaitDepth.Add(-1)
	if depth > maxSyncWaitDepth {
		h.dropSyncWaiter(reqID)
		return proto.SyncReply{}, false
	}

	deadline := time.Now().Add(timeout)
	modalDeadline := time.Now().Add(maxModalSyncWait)

	if h.cfg.Backend == nil {
		for {
			h.Dispatch()
			select {
			case rep, ok := <-waitCh:
				return rep, ok
			case <-h.quitCh:
				h.dropSyncWaiter(reqID)
				return proto.SyncReply{}, false
			default:
			}
			now := time.Now()
			if h.activeModalRPCs.Load() > 0 {
				if !now.Before(modalDeadline) {
					h.dropSyncWaiter(reqID)
					return proto.SyncReply{}, false
				}
				deadline = now.Add(timeout)
			} else if !now.Before(deadline) {
				h.dropSyncWaiter(reqID)
				return proto.SyncReply{}, false
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				rem = time.Millisecond
			}
			t := time.NewTimer(rem)
			select {
			case rep, ok := <-waitCh:
				t.Stop()
				return rep, ok
			case <-h.postWake:
				t.Stop()
			case <-h.quitCh:
				t.Stop()
				h.dropSyncWaiter(reqID)
				return proto.SyncReply{}, false
			case <-t.C:
			}
		}
	}

	for {
		h.Dispatch()
		select {
		case rep, ok := <-waitCh:
			return rep, ok
		case <-h.quitCh:
			h.dropSyncWaiter(reqID)
			return proto.SyncReply{}, false
		default:
		}
		now := time.Now()
		if h.activeModalRPCs.Load() > 0 {
			if !now.Before(modalDeadline) {
				h.dropSyncWaiter(reqID)
				return proto.SyncReply{}, false
			}
			deadline = now.Add(timeout)
		} else if !now.Before(deadline) {
			h.dropSyncWaiter(reqID)
			return proto.SyncReply{}, false
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			rem = time.Millisecond
		}
		wakeTimer := time.AfterFunc(rem, func() {
			h.cfg.Backend.Wake()
		})
		h.cfg.Backend.Step()
		wakeTimer.Stop()
	}
}

func (h *Host) forwardWindowEvent(winID uint32, kind proto.WindowEventKind) {
	c := h.activeClient()
	if c == nil {
		return
	}
	var m proto.WindowMetrics
	if w := h.wins[winID]; w != nil {
		m = snapshotMetrics(w, nil)
	}
	_ = c.sendJSON(proto.MsgWindowEvent, proto.WindowEvent{
		WinID:   winID,
		Kind:    kind,
		Metrics: m,
	})
}

func (h *Host) forwardWindowEventSync(winID uint32, kind proto.WindowEventKind, defaultVal bool) bool {
	c := h.activeClient()
	if c == nil {
		return defaultVal
	}
	if kind == proto.WinEvShouldClose && h.isMainThread() {
		if h.activeShouldClose[winID] {
			return false
		}
		h.activeShouldClose[winID] = true
		defer delete(h.activeShouldClose, winID)
	}
	var m proto.WindowMetrics
	if w := h.wins[winID]; w != nil {
		m = snapshotMetrics(w, nil)
	}
	reqID, waitCh := h.allocSyncWaiter()
	if err := c.sendJSON(proto.MsgWindowEvent, proto.WindowEvent{
		WinID: winID, ReqID: reqID, Kind: kind, Metrics: m,
	}); err != nil {
		h.dropSyncWaiter(reqID)
		return defaultVal
	}
	rep, ok := h.waitSyncReply(reqID, waitCh, 500*time.Millisecond)
	if !ok {
		return defaultVal
	}
	return rep.Bool
}

func (h *Host) forwardSurfaceEvent(winID uint32, ev driver.SurfaceEvent) driver.EventOutcome {
	return h.forwardSurfaceEventMode(winID, ev, false)
}

func (h *Host) forwardSurfaceEventSync(winID uint32, ev driver.SurfaceEvent) driver.EventOutcome {
	return h.forwardSurfaceEventMode(winID, ev, true)
}

func surfaceEventNeedsSyncReply(kind driver.SurfaceEventKind) bool {
	switch kind {
	case driver.DataDragOver, driver.DataDrop,
		driver.FileDragOver, driver.FileDrop,
		driver.SurfaceCommandEnabled,
		driver.DragRegionAt,
		driver.PointerLookUp:
		return true
	default:
		return false
	}
}

func (h *Host) forwardSurfaceEventMode(winID uint32, ev driver.SurfaceEvent, forceSync bool) driver.EventOutcome {
	c := h.activeClient()
	if c == nil {
		return driver.OutcomeIgnored
	}
	isPrimaryFrame := winID <= 1 && ev.Kind == driver.SurfaceFrame
	if isPrimaryFrame {
		if h.pendingFrames.Load() >= 1 {
			h.deferredFrameRetry.Store(true)
			return driver.OutcomeDeferred
		}
		if ev.Paced {
			if fwdNS := h.primaryFrameForwardedNS.Load(); fwdNS > 0 {
				period := ev.RefreshPeriod
				if period <= 0 {
					period = 16 * time.Millisecond
				}
				guard := min(max(period/2, 2*time.Millisecond), 6*time.Millisecond)
				elapsed := time.Duration(int64(driver.MonotonicNow()) - fwdNS)
				if elapsed < guard {
					h.deferredFrameRetry.Store(true)
					if h.pendingFrames.Load() == 0 {
						rem := guard - elapsed
						if rem > guard {
							rem = guard
						}
						h.armDeferredRetryTimer(rem)
					}
					return driver.OutcomeDeferred
				}
			}
			if h.renderer != nil {
				if fw, ok := h.renderer.(gpu.FrameWaiter); ok && !fw.Ready(h.wakeDrawableForPrimary) {
					h.drawableDeferrals.Add(1)
					return driver.OutcomeDeferred
				}
			}
		}
	}
	if ev.Kind == driver.SurfaceResize && (ev.Width <= 0 || ev.Height <= 0) {
		if w := h.wins[winID]; w != nil {
			if surf := w.Surface(); surf != nil {
				sw, sh, ssc := surf.Size()
				if sw > 0 && sh > 0 {
					ev.Width, ev.Height = sw, sh
				}
				if ev.Scale <= 0 && ssc > 0 {
					ev.Scale = ssc
				}
			}
		}
	}

	needSync := forceSync || surfaceEventNeedsSyncReply(ev.Kind)
	var reqID uint64
	var waitCh chan proto.SyncReply
	if needSync {
		reqID, waitCh = h.allocSyncWaiter()
	}

	wireEv := ev
	var wireDrag driver.DataDragEvent
	if ev.Drag != nil {
		wireDrag = *ev.Drag
		if len(wireDrag.Formats) == 0 && len(wireDrag.Offer.Formats) > 0 {
			wireDrag.Formats = wireDrag.Offer.Formats
		}
		if len(ev.Drag.Data.Items()) > 0 {
			wireDrag.Resolved = false
		}
		wireEv.Drag = &wireDrag
	}
	msg := proto.SurfaceEventMsg{
		WinID: winID,
		ReqID: reqID,
		Event: wireEv,
	}
	if ev.Drag != nil && len(ev.Drag.Data.Items()) > 0 {
		msg.DragItems = transferToWire(ev.Drag.Data)
	}
	raw := proto.AppendSurfaceEvent(nil, msg)
	if isPrimaryFrame {
		h.primaryFrameForwardedNS.Store(int64(driver.MonotonicNow()))
		h.deferredFrameRetry.Store(false)
		h.cancelDeferredRetryTimer()
	}
	if err := c.sendMsg(proto.MsgSurfaceEvent, raw); err != nil {
		if isPrimaryFrame {
			h.primaryFrameForwardedNS.Store(0)
		}
		if reqID != 0 {
			h.dropSyncWaiter(reqID)
		}
		return driver.OutcomeIgnored
	}
	if !needSync {
		if ev.Kind == driver.KeyPressed && h.isWinTextInputActive(winID) && hostKeyMayProduceTextInput(ev) {
			return driver.OutcomeTextInput
		}
		return driver.OutcomeHandled
	}

	rep, ok := h.waitSyncReply(reqID, waitCh, 250*time.Millisecond)
	if !ok {
		return driver.OutcomeIgnored
	}
	if ev.Drag != nil && rep.DragOp != 0 {
		ev.Drag.Operation = rep.DragOp
	}
	return rep.Outcome
}

func (h *Host) cancelDeferredRetryTimer() {
	if h == nil {
		return
	}
	h.deferredRetryMu.Lock()
	h.deferredRetryGen++
	if h.deferredRetryTimer != nil {
		h.deferredRetryTimer.Stop()
		h.deferredRetryTimer = nil
	}
	h.deferredRetryMu.Unlock()
}

func (h *Host) armDeferredRetryTimer(delay time.Duration) {
	if h == nil || h.closedOrQuitting() {
		return
	}
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	h.deferredRetryMu.Lock()
	if h.deferredRetryTimer != nil {
		h.deferredRetryTimer.Stop()
	}
	h.deferredRetryGen++
	gen := h.deferredRetryGen
	h.deferredRetryTimer = time.AfterFunc(delay, func() {
		h.deferredRetryMu.Lock()
		if h.deferredRetryGen != gen {
			h.deferredRetryMu.Unlock()
			return
		}
		h.deferredRetryTimer = nil
		h.deferredRetryMu.Unlock()
		if h.closedOrQuitting() || h.pendingFrames.Load() > 0 {
			return
		}
		h.postMain(func() {
			h.deferredRetryMu.Lock()
			stale := h.deferredRetryGen != gen
			h.deferredRetryMu.Unlock()
			if stale || h.closedOrQuitting() || h.pendingFrames.Load() > 0 {
				return
			}
			if !h.deferredFrameRetry.Swap(false) {
				return
			}
			if win := h.primaryWindowOnMain(); win != nil {
				if surf := win.Surface(); surf != nil {
					surf.FrameNow()
				}
			}
		})
	})
	h.deferredRetryMu.Unlock()
}

func (h *Host) setCachedAppMenu(m *driver.Menu) {
	if h == nil {
		return
	}
	h.menuMu.Lock()
	h.appMenu = m
	h.menuMu.Unlock()
}

func (h *Host) setCachedWindowMenu(winID uint32, m *driver.Menu) {
	if h == nil {
		return
	}
	if winID == 0 {
		winID = 1
	}
	h.menuMu.Lock()
	if h.winMenus == nil {
		h.winMenus = make(map[uint32]*driver.Menu, 2)
	}
	if m == nil {
		delete(h.winMenus, winID)
	} else {
		h.winMenus[winID] = m
	}
	h.menuMu.Unlock()
}

func (h *Host) updateCachedMenuItem(it *driver.MenuItem) {
	if h == nil || it == nil {
		return
	}
	h.menuMu.Lock()
	defer h.menuMu.Unlock()
	var patch func(m *driver.Menu) bool
	patch = func(m *driver.Menu) bool {
		if m == nil {
			return false
		}
		for _, cur := range m.Items {
			if cur == nil {
				continue
			}
			if cur.ID == it.ID {
				cur.Label = it.Label
				cur.Accelerator = it.Accelerator
				cur.Enabled = it.Enabled
				cur.Visible = it.Visible
				cur.Checked = it.Checked
				return true
			}
			if cur.Submenu != nil && patch(cur.Submenu) {
				return true
			}
		}
		return false
	}
	if h.appMenu != nil {
		patch(h.appMenu)
	}
	for _, wm := range h.winMenus {
		patch(wm)
	}
}

func (h *Host) cachedMenusForWin(winID uint32) []*driver.Menu {
	if h == nil {
		return nil
	}
	if winID == 0 {
		winID = 1
	}
	h.menuMu.RLock()
	defer h.menuMu.RUnlock()
	var out []*driver.Menu
	if wm := h.winMenus[winID]; wm != nil {
		out = append(out, wm)
	}
	if h.appMenu != nil {
		out = append(out, h.appMenu)
	}
	return out
}

func (h *Host) setWinTextInput(winID uint32, active bool) {
	if h == nil || winID == 0 {
		return
	}
	h.textInputMu.Lock()
	if active {
		if h.winTextInput == nil {
			h.winTextInput = make(map[uint32]bool, 4)
		}
		h.winTextInput[winID] = true
	} else {
		delete(h.winTextInput, winID)
	}
	h.textInputMu.Unlock()
}

func (h *Host) isWinTextInputActive(winID uint32) bool {
	if h == nil || winID == 0 {
		return false
	}
	h.textInputMu.Lock()
	active := h.winTextInput[winID]
	h.textInputMu.Unlock()
	return active
}

func (h *Host) clearAllWinTextInput() {
	if h == nil {
		return
	}
	h.textInputMu.Lock()
	clear(h.winTextInput)
	h.textInputMu.Unlock()
}

func hostKeyMayProduceTextInput(ev driver.SurfaceEvent) bool {
	if ev.Text != "" {
		return true
	}
	if ev.Mods&(driver.ModCtrl|driver.ModSuper) != 0 {
		return false
	}
	switch ev.Key {
	case driver.KeyUnknown, driver.KeySpace, driver.KeyMinus, driver.KeyEqual, driver.KeyComma, driver.KeyPeriod,
		driver.KeySlash, driver.KeySemicolon, driver.KeyQuote, driver.KeyBracketLeft, driver.KeyBracketRight, driver.KeyBackslash, driver.KeyBackquote:
		return true
	}
	return (ev.Key >= driver.Key0 && ev.Key <= driver.Key9) || (ev.Key >= driver.KeyA && ev.Key <= driver.KeyZ)
}

// --- Per-Window Driver Handler ---

type hostWindowHandler struct {
	h     *Host
	winID uint32
}

func (wh *hostWindowHandler) ShouldClose() bool {
	return wh.h.forwardWindowEventSync(wh.winID, proto.WinEvShouldClose, true)
}
func (wh *hostWindowHandler) Closed() {
	if c := wh.h.activeClient(); c != nil {
		c.releaseWin(wh.winID)
	}
	if wh.winID == 1 {
		wh.h.teardownPrimaryWindowOnMain()
	} else {
		wh.h.destroyChildRendererOnMain(wh.winID)
	}
	wh.h.setWinTextInput(wh.winID, false)
	_, had := wh.h.wins[wh.winID]
	delete(wh.h.wins, wh.winID)
	delete(wh.h.winMetrics, wh.winID)
	wh.h.winCreated = len(wh.h.wins) > 0
	if had {
		wh.h.forwardWindowEvent(wh.winID, proto.WinEvClosed)
	}
}
func (wh *hostWindowHandler) Focused() { wh.h.forwardWindowEvent(wh.winID, proto.WinEvFocused) }
func (wh *hostWindowHandler) Blurred() { wh.h.forwardWindowEvent(wh.winID, proto.WinEvBlurred) }
func (wh *hostWindowHandler) MenuItemClicked(id int) {
	if c := wh.h.activeClient(); c != nil {
		_ = c.sendJSON(proto.MsgMenuClick, proto.MenuClickMsg{WinID: wh.winID, ItemID: id})
	}
}
func (wh *hostWindowHandler) Resized() {
	if wh.winID == 1 && wh.h.mount != nil {
		wh.h.runOnMainSafe(func() { wh.h.mount.OnParentResized() })
	}
	wh.h.forwardWindowEvent(wh.winID, proto.WinEvResized)
}
func (wh *hostWindowHandler) Moved() {
	if wh.winID == 1 && wh.h.mount != nil {
		wh.h.runOnMainSafe(func() { wh.h.mount.OnParentMoved() })
	}
	wh.h.forwardWindowEvent(wh.winID, proto.WinEvMoved)
}
func (wh *hostWindowHandler) Minimized()   { wh.h.forwardWindowEvent(wh.winID, proto.WinEvMinimized) }
func (wh *hostWindowHandler) Restored()    { wh.h.forwardWindowEvent(wh.winID, proto.WinEvRestored) }
func (wh *hostWindowHandler) Maximized()   { wh.h.forwardWindowEvent(wh.winID, proto.WinEvMaximized) }
func (wh *hostWindowHandler) Unmaximized() { wh.h.forwardWindowEvent(wh.winID, proto.WinEvUnmaximized) }
func (wh *hostWindowHandler) EnteredFullScreen() {
	if wh.winID == 1 && wh.h.mount != nil {
		wh.h.runOnMainSafe(func() { wh.h.mount.OnParentFullScreen(true) })
	}
	wh.h.forwardWindowEvent(wh.winID, proto.WinEvEnteredFS)
}
func (wh *hostWindowHandler) LeftFullScreen() {
	if wh.winID == 1 && wh.h.mount != nil {
		wh.h.runOnMainSafe(func() { wh.h.mount.OnParentFullScreen(false) })
	}
	wh.h.forwardWindowEvent(wh.winID, proto.WinEvLeftFS)
}
func (wh *hostWindowHandler) TitleBarChanged() {
	wh.h.forwardWindowEvent(wh.winID, proto.WinEvTitleBar)
}
func (wh *hostWindowHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if wh.winID == 1 {
		return wh.h.handleHostSurfaceEvent(ev)
	}
	return wh.h.forwardSurfaceEvent(wh.winID, ev)
}

// Keep direct Host implementations of WindowHandler for backwards compatibility with callers/tests.
func (h *Host) ShouldClose() bool  { return (&hostWindowHandler{h: h, winID: 1}).ShouldClose() }
func (h *Host) Closed()            { (&hostWindowHandler{h: h, winID: 1}).Closed() }
func (h *Host) Focused()           { (&hostWindowHandler{h: h, winID: 1}).Focused() }
func (h *Host) Blurred()           { (&hostWindowHandler{h: h, winID: 1}).Blurred() }
func (h *Host) Resized()           { (&hostWindowHandler{h: h, winID: 1}).Resized() }
func (h *Host) Moved()             { (&hostWindowHandler{h: h, winID: 1}).Moved() }
func (h *Host) Minimized()         { (&hostWindowHandler{h: h, winID: 1}).Minimized() }
func (h *Host) Restored()          { (&hostWindowHandler{h: h, winID: 1}).Restored() }
func (h *Host) Maximized()         { (&hostWindowHandler{h: h, winID: 1}).Maximized() }
func (h *Host) Unmaximized()       { (&hostWindowHandler{h: h, winID: 1}).Unmaximized() }
func (h *Host) EnteredFullScreen() { (&hostWindowHandler{h: h, winID: 1}).EnteredFullScreen() }
func (h *Host) LeftFullScreen()    { (&hostWindowHandler{h: h, winID: 1}).LeftFullScreen() }
func (h *Host) TitleBarChanged()   { (&hostWindowHandler{h: h, winID: 1}).TitleBarChanged() }
func (h *Host) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	return h.handleHostSurfaceEvent(ev)
}
