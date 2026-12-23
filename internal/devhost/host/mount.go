package host

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/ui"
)

type mountAsyncTask struct {
	work   func()
	onDone func()
}

// hostDevClient dispatches DevTools Store commands directly in-process via ctlSrv.ExecCommand,
// eliminating loopback TCP socket contention and main-thread socket deadlocks.
type hostDevClient struct {
	h *Host
}

func (c *hostDevClient) Command(cmdLine string) (ctl.Response, error) {
	if c == nil || c.h == nil || c.h.ctlSrv == nil {
		return ctl.Response{}, errors.New("devtools: host ctl server unavailable")
	}
	return c.h.ctlSrv.ExecCommand(cmdLine), nil
}

func (c *hostDevClient) DoJSON(cmdLine string, dst any) error {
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

func (c *hostDevClient) Capabilities() (ctl.Capabilities, error) {
	if c != nil && c.h != nil && c.h.bridge != nil {
		return c.h.bridge.capabilities(), nil
	}
	return ctl.Capabilities{LiveHost: true}, nil
}

func (c *hostDevClient) Close() error { return nil }

type mountManager struct {
	h      *Host
	mu     sync.Mutex
	st     *devtools.Store
	cli    *hostDevClient
	cfg    ctl.MountConfig
	active ctl.MountConfig

	workerOnce   sync.Once
	workerStop   chan struct{}
	workerWake   chan struct{}
	pendingMask  atomic.Uint32
	closedAtomic atomic.Bool
	asyncMu      sync.Mutex
	asyncQueue   []mountAsyncTask
	closed       bool

	// Frame-driven live refresh throttling (zero timers/wakeups when closed or app is idle).
	liveMu                sync.Mutex
	liveInterval          time.Duration
	lastLiveRefresh       time.Time
	liveTimer             *time.Timer
	lastSyncedOverlay     string
	lastSyncedOverlayAddr string

	// Upstream probe delta mask tracking — strictly runWorker-owned (FIFO serialized via asyncQueue).
	workerProbeAddr        string
	workerDevToolsOpen     bool
	workerOverlayNeedsAttr bool
	workerAddedMask        probe.Mask

	// External DevTools window state — strictly OS main-thread owned (zero mainMu locks).
	winGen  atomic.Uint64
	devWin  driver.Window
	devView *ui.Root
	devSW   gpu.Renderer
	devPix  []byte
	devBGRA []byte
	devConn *content.Conn
	tracker *driver.CompanionTracker
	customW bool
	customH bool
}

func newMountManager(h *Host) *mountManager {
	def := ctl.MountConfig{
		Mode:   ctl.MountInWindow,
		Edge:   "bottom",
		Width:  420,
		Height: 280,
	}
	if h != nil && driver.SupportsAttachedPanel(h.cfg.Backend) {
		def = ctl.MountConfig{
			Mode:   ctl.MountAttachedPanel,
			Edge:   "right",
			Width:  360,
			Height: 640,
		}
	}
	cli := &hostDevClient{h: h}
	st := devtools.NewStore(cli)
	m := &mountManager{
		h:            h,
		st:           st,
		cli:          cli,
		cfg:          def,
		active:       def,
		workerStop:   make(chan struct{}),
		workerWake:   make(chan struct{}, 1),
		liveInterval: 250 * time.Millisecond,
	}
	st.Mount.Set(def)
	st.RunAsync = m.enqueueAsync
	st.OnMountRequest = func(cfg ctl.MountConfig) {
		_, _ = m.SetConfig(cfg)
	}
	st.OnPickToggle = func(active bool) {
		if h == nil {
			return
		}
		if h.picker != nil {
			h.picker.SetActive(active)
		}
		if h.overlay != nil {
			h.overlay.SetPickerActive(active)
		}
	}
	st.OnScrubChange = func(captureID uint64, maxItem, maxSpan int) {
		if h == nil {
			return
		}
		if maxItem < 0 && maxSpan < 0 {
			h.ExitScrub()
			return
		}
		_ = h.SetScrubState(captureID, maxItem, maxSpan)
	}
	dirtyOverlay := func() {
		if h != nil && h.overlay != nil {
			h.scheduleOverlayComposite()
		}
	}
	st.OnHoverNodeChange = func(*ui.DevNodeInfo) { dirtyOverlay() }
	st.OnOverlayPinsChange = func() {
		dirtyOverlay()
		m.syncOverlayUpstreamAsync()
	}
	st.OnCopyText = func(txt string) {
		if h != nil {
			h.copyToClipboard(txt)
		}
	}
	st.OnFlashCtlHint = func(ev devtools.CtlActivityEvent) {
		if h != nil && h.overlay != nil {
			h.overlay.PushCtlHint(ev)
		}
	}
	return m
}

func (m *mountManager) Store() *devtools.Store {
	if m == nil {
		return nil
	}
	return m.st
}

func (m *mountManager) Config() ctl.MountConfig {
	if m == nil {
		return ctl.MountConfig{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *mountManager) IsOpen() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Open
}

func (m *mountManager) startWorker() {
	if m == nil || m.closedAtomic.Load() {
		return
	}
	m.workerOnce.Do(func() {
		go m.runWorker()
	})
}

func (m *mountManager) enqueueAsync(work func(), onDone func()) {
	if m == nil || m.closedAtomic.Load() || work == nil {
		return
	}
	m.startWorker()
	m.asyncMu.Lock()
	m.asyncQueue = append(m.asyncQueue, mountAsyncTask{work: work, onDone: onDone})
	m.asyncMu.Unlock()
	m.wakeWorker()
}

func (m *mountManager) wakeWorker() {
	select {
	case m.workerWake <- struct{}{}:
	default:
	}
}

func (m *mountManager) ScheduleRefresh(mask uint32) {
	if m == nil || m.closedAtomic.Load() || mask == 0 {
		return
	}
	m.startWorker()
	m.pendingMask.Or(mask)
	m.wakeWorker()
}

func (m *mountManager) activeOverlayRefreshMask() uint32 {
	if m == nil || m.st == nil {
		return devtools.RefreshMaskNone
	}
	switch debugOverlayMode(m.st) {
	case probe.OverlayLayout, probe.OverlayHits:
		return devtools.RefreshMaskTree
	case probe.OverlayRebuildHotspots:
		mask := devtools.RefreshMaskL1
		if len(m.st.NodesSnapshot()) == 0 {
			mask |= devtools.RefreshMaskTree
		}
		return mask
	case probe.OverlayAll:
		return devtools.RefreshMaskTree | devtools.RefreshMaskL1
	default:
		return devtools.RefreshMaskNone
	}
}

func (m *mountManager) syncOverlayUpstreamAsync() {
	if m == nil || m.st == nil || m.closedAtomic.Load() {
		return
	}
	mode := m.st.OverlayMaskSnapshot()
	needAttr := mode == "rebuilds" || mode == "all"
	var addr string
	if m.h != nil && m.h.bridge != nil {
		addr = m.h.bridge.upstreamAddr()
	}
	if addr == "" {
		m.enqueueAsync(func() {
			m.workerOverlayNeedsAttr = needAttr
		}, nil)
		return
	}
	m.liveMu.Lock()
	if m.lastSyncedOverlay == mode && m.lastSyncedOverlayAddr == addr {
		m.liveMu.Unlock()
		return
	}
	if m.lastSyncedOverlayAddr == "" && mode == "off" {
		m.lastSyncedOverlay = mode
		m.lastSyncedOverlayAddr = addr
		m.liveMu.Unlock()
		m.enqueueAsync(func() {
			m.workerOverlayNeedsAttr = false
		}, nil)
		return
	}
	m.lastSyncedOverlay = mode
	m.lastSyncedOverlayAddr = addr
	m.liveMu.Unlock()
	m.enqueueAsync(func() {
		_, _ = m.h.bridge.upstreamCommand(ctl.CmdProbe + " overlay " + mode)
		curAddr := addr
		if m.h != nil && m.h.bridge != nil {
			if a := m.h.bridge.upstreamAddr(); a != "" {
				curAddr = a
			}
		}
		m.workerOverlayNeedsAttr = needAttr
		m.reconcileUpstreamProbeOnWorker(curAddr)
	}, nil)
}

func (m *mountManager) wantLiveTabRefresh() bool {
	if m == nil || m.st == nil {
		return true
	}
	if m.st.ActiveTab != nil && m.st.ActiveTab.Peek() == devtools.TabPerf &&
		m.st.PerfLive != nil && !m.st.PerfLive.Peek() {
		return false
	}
	return true
}

// OnAppFrame notifies DevTools that Process A presented a new application frame.
// When DevTools is closed and no tree/scope overlay is active, it is a zero-cost no-op.
// When open (or when layout/hits/rebuilds/all overlay needs fresh node/scope snapshots),
// it schedules a throttled refresh (with a single trailing-edge timer for bursts) so
// Perf/L1/Elements and active debug overlays stay in sync while burning zero wakeups at idle.
func (m *mountManager) OnAppFrame() {
	if m == nil || m.closedAtomic.Load() {
		return
	}
	isOpen := m.IsOpen()
	ovMask := m.activeOverlayRefreshMask()
	if !isOpen && ovMask == devtools.RefreshMaskNone {
		return
	}
	refreshMask := ovMask
	if isOpen && m.wantLiveTabRefresh() {
		refreshMask |= devtools.RefreshMaskTab
	}
	if refreshMask == devtools.RefreshMaskNone {
		return
	}
	now := time.Now()
	if m.h != nil && m.h.nowFn != nil {
		now = m.h.nowFn()
	}
	m.liveMu.Lock()
	interval := m.liveInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	// Heavy structural tabs (Elements/Controls/Vault) and background debug overlay refreshes
	// poll slower during active app motion/typing so Process B isn't hammered with full-tree JSON.
	if interval >= 150*time.Millisecond {
		fastTab := isOpen && m.st != nil && m.st.ActiveTab != nil &&
			(m.st.ActiveTab.Peek() == devtools.TabPerf || m.st.ActiveTab.Peek() == devtools.TabL1)
		if !fastTab && interval < 500*time.Millisecond {
			interval = 500 * time.Millisecond
		}
	}
	elapsed := now.Sub(m.lastLiveRefresh)
	if elapsed >= interval && m.liveTimer == nil {
		m.lastLiveRefresh = now
		m.liveMu.Unlock()
		m.ScheduleRefresh(refreshMask)
		return
	}
	if m.liveTimer == nil {
		delay := interval - elapsed
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		m.liveTimer = time.AfterFunc(delay, func() {
			m.liveMu.Lock()
			m.liveTimer = nil
			if m.closedAtomic.Load() {
				m.liveMu.Unlock()
				return
			}
			openNow := m.IsOpen()
			maskNow := m.activeOverlayRefreshMask()
			if openNow && m.wantLiveTabRefresh() {
				maskNow |= devtools.RefreshMaskTab
			}
			if maskNow == devtools.RefreshMaskNone {
				m.liveMu.Unlock()
				return
			}
			nowTick := time.Now()
			if m.h != nil && m.h.nowFn != nil {
				nowTick = m.h.nowFn()
			}
			m.lastLiveRefresh = nowTick
			m.liveMu.Unlock()
			m.ScheduleRefresh(maskNow)
		})
	}
	m.liveMu.Unlock()
}

func (m *mountManager) stopLiveTimer() {
	if m == nil {
		return
	}
	m.liveMu.Lock()
	if m.liveTimer != nil {
		m.liveTimer.Stop()
		m.liveTimer = nil
	}
	m.liveMu.Unlock()
}

func (m *mountManager) syncUpstreamProbeAsync(open bool) {
	if m == nil || m.h == nil || m.h.bridge == nil || m.closedAtomic.Load() {
		return
	}
	m.enqueueAsync(func() {
		m.workerDevToolsOpen = open
		curAddr := m.h.bridge.upstreamAddr()
		if curAddr == "" {
			return
		}
		m.reconcileUpstreamProbeOnWorker(curAddr)
	}, nil)
}

func (m *mountManager) queryUpstreamProbeMask() (probe.Mask, bool) {
	if m == nil || m.h == nil || m.h.bridge == nil {
		return probe.MaskOff, false
	}
	resp, err := m.h.bridge.upstreamCommand(ctl.CmdProbe + " status")
	if err != nil || !resp.OK || len(resp.Data) == 0 {
		return probe.MaskOff, false
	}
	var st struct {
		Mask uint32 `json:"mask"`
	}
	if err := json.Unmarshal(resp.Data, &st); err != nil {
		return probe.MaskOff, false
	}
	return probe.Mask(st.Mask), true
}

func probeMaskCommandSpec(bits probe.Mask) string {
	var parts []string
	if bits&probe.MaskFrame != 0 {
		parts = append(parts, "frame")
	}
	if bits&probe.MaskPhases != 0 {
		parts = append(parts, "phases")
	}
	if bits&probe.MaskJank != 0 {
		parts = append(parts, "jank")
	}
	if bits&probe.MaskAttribution != 0 {
		parts = append(parts, "attr")
	}
	if bits&probe.MaskGPU != 0 {
		parts = append(parts, "gpu")
	}
	if bits&probe.MaskMemory != 0 {
		parts = append(parts, "mem")
	}
	if bits&probe.MaskInput != 0 {
		parts = append(parts, "input")
	}
	if bits&probe.MaskSpans != 0 {
		parts = append(parts, "spans")
	}
	return strings.Join(parts, ",")
}

// reconcileUpstreamProbeOnWorker updates upstream probe mask deltas strictly on runWorker,
// adding only bits not already enabled by the user and clearing only bits DevTools added.
func (m *mountManager) reconcileUpstreamProbeOnWorker(addr string) {
	if addr == "" || m.h == nil || m.h.bridge == nil {
		return
	}
	if m.workerProbeAddr != addr {
		m.workerProbeAddr = addr
		m.workerAddedMask = probe.MaskOff
	}
	var desired probe.Mask
	if m.workerDevToolsOpen {
		desired |= probe.MaskFrame | probe.MaskJank | probe.MaskInput
	}
	if m.workerOverlayNeedsAttr {
		desired |= probe.MaskFrame | probe.MaskAttribution
	}

	missing := desired &^ m.workerAddedMask
	if missing != probe.MaskOff {
		if cur, ok := m.queryUpstreamProbeMask(); ok {
			toAdd := missing &^ cur
			if toAdd != probe.MaskOff {
				if spec := probeMaskCommandSpec(toAdd); spec != "" {
					if resp, err := m.h.bridge.upstreamCommand(ctl.CmdProbe + " mask add " + spec); err == nil && resp.OK {
						m.workerAddedMask |= probe.ParseMask(spec) &^ cur
					}
				}
			}
		}
	}

	toClear := m.workerAddedMask &^ desired
	if toClear != probe.MaskOff {
		if spec := probeMaskCommandSpec(toClear); spec != "" {
			if resp, err := m.h.bridge.upstreamCommand(ctl.CmdProbe + " mask clear " + spec); err == nil && resp.OK {
				m.workerAddedMask &^= toClear
			}
		}
	}
}

func (m *mountManager) runWorker() {
	for {
		select {
		case <-m.workerStop:
			return
		case <-m.workerWake:
		}
		for {
			if m.closedAtomic.Load() {
				return
			}
			m.asyncMu.Lock()
			var tasks []mountAsyncTask
			if len(m.asyncQueue) > 0 {
				tasks = append(tasks, m.asyncQueue...)
				m.asyncQueue = m.asyncQueue[:0]
			}
			m.asyncMu.Unlock()

			didWork := false
			for _, t := range tasks {
				didWork = true
				if t.work != nil {
					t.work()
				}
				if t.onDone != nil && m.h != nil {
					fn := t.onDone
					m.h.postMain(fn)
				}
			}

			if mask := m.pendingMask.Swap(0); mask != 0 && m.st != nil {
				didWork = true
				// Refresh synchronously first so Store data is populated BEFORE poking UI on main thread.
				m.st.RefreshMaskSync(mask)
				m.postPokeAfterRefresh()
			}
			if !didWork {
				break
			}
		}
	}
}

// NotifyCtlActivity wakes the DevTools UI on the OS main thread after an
// external `etch ctl` command is recorded so the Ctl tab animates the new
// message immediately even while the app itself is idle.
func (m *mountManager) NotifyCtlActivity() {
	if m == nil || m.h == nil || m.closedAtomic.Load() {
		return
	}
	m.h.postMain(func() {
		if m.closedAtomic.Load() {
			return
		}
		if m.st != nil {
			m.st.Bump()
		}
		if m.IsOpen() {
			if m.devView != nil {
				uibridge.RebuildFrame(m.devView)
				if m.devWin != nil {
					if surf := m.devWin.Surface(); surf != nil {
						surf.RequestFrame(driver.FrameImmediate)
					}
				}
			} else if m.h != nil {
				m.h.scheduleOverlayComposite()
			}
		}
	})
}

func (m *mountManager) postPokeAfterRefresh() {
	if m == nil || m.h == nil {
		return
	}
	m.h.postMain(func() {
		if m.closedAtomic.Load() {
			return
		}
		if m.st != nil {
			m.st.Bump()
		}
		// Only trigger a standalone overlay composite when App frames are idle;
		// while App frames are actively flowing, the next paced frame composites
		// the updated overlay without burning an extra swapchain Present().
		appActive := m.h.pendingFrames.Load() > 0 ||
			(m.h.lastFrameAtNS > 0 && int64(driver.MonotonicNow())-m.h.lastFrameAtNS < int64(60*time.Millisecond))
		if !appActive {
			m.h.scheduleOverlayComposite()
		}
		if m.devView != nil {
			uibridge.RebuildFrame(m.devView)
			if m.devWin != nil {
				if surf := m.devWin.Surface(); surf != nil {
					surf.RequestFrame(driver.FrameImmediate)
				}
			}
		}
	})
}

func normalizeMountConfig(req ctl.MountConfig, cur ctl.MountConfig, backend driver.Backend) (ctl.MountConfig, error) {
	out := req
	if out.Mode == "" {
		out.Mode = cur.Mode
		if out.Mode == "" {
			out.Mode = ctl.MountInWindow
		}
	}
	switch out.Mode {
	case ctl.MountInWindow, ctl.MountDetachedWindow:
	case ctl.MountAttachedPanel:
		if !driver.SupportsAttachedPanel(backend) {
			out.Mode = ctl.MountInWindow
		}
	default:
		return ctl.MountConfig{}, fmt.Errorf("mount: invalid mount mode %q", out.Mode)
	}
	if out.Edge == "" {
		out.Edge = cur.Edge
		if out.Edge == "" {
			if out.Mode == ctl.MountAttachedPanel {
				out.Edge = "right"
			} else {
				out.Edge = "bottom"
			}
		}
	} else {
		switch strings.ToLower(out.Edge) {
		case "left", "right", "top", "bottom":
			out.Edge = strings.ToLower(out.Edge)
		default:
			return ctl.MountConfig{}, fmt.Errorf("mount: invalid edge %q", out.Edge)
		}
	}
	if out.Width <= 0 {
		out.Width = cur.Width
		if out.Width <= 0 {
			out.Width = 420
		}
	}
	if out.Height <= 0 {
		out.Height = cur.Height
		if out.Height <= 0 {
			if out.Mode == ctl.MountInWindow {
				out.Height = 280
			} else {
				out.Height = 640
			}
		}
	}
	return out, nil
}

func (m *mountManager) Toggle() ctl.MountConfig {
	if m == nil {
		return ctl.MountConfig{}
	}
	cur := m.Config()
	cur.Open = !cur.Open
	actual, _ := m.SetConfig(cur)
	return actual
}

func (m *mountManager) OpenTab(tab devtools.TabID) {
	if m == nil || m.st == nil {
		return
	}
	m.st.ActiveTab.Set(tab)
	cur := m.Config()
	if !cur.Open {
		cur.Open = true
		_, _ = m.SetConfig(cur)
	}
	m.ScheduleRefresh(devtools.RefreshMaskTab)
}

func (m *mountManager) SetConfig(req ctl.MountConfig) (ctl.MountConfig, error) {
	if m == nil {
		return ctl.MountConfig{}, errors.New("mount: unavailable")
	}
	var backend driver.Backend
	if m.h != nil {
		backend = m.h.cfg.Backend
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ctl.MountConfig{}, errors.New("mount: closed")
	}
	norm, err := normalizeMountConfig(req, m.cfg, backend)
	if err != nil {
		m.mu.Unlock()
		return m.cfg, err
	}
	m.cfg = norm
	m.active = norm
	m.mu.Unlock()

	if m.st != nil {
		m.st.Mount.Set(norm)
	}
	if m.h != nil && m.h.overlay != nil {
		m.h.overlay.SetDevToolsOpen(norm.Open)
		m.h.overlay.SetInWindowDrawer(norm.Open && norm.Mode == ctl.MountInWindow, norm)
	}
	if norm.Open {
		m.syncUpstreamProbeAsync(true)
		m.ScheduleRefresh(devtools.RefreshMaskTab)
	} else {
		if m.activeOverlayRefreshMask() == devtools.RefreshMaskNone {
			m.stopLiveTimer()
		}
		m.syncUpstreamProbeAsync(false)
	}
	if m.h != nil && m.h.cfg.Backend != nil {
		m.h.postMain(func() {
			m.applyEffectiveOnMain(norm)
		})
	}
	return norm, nil
}

func (m *mountManager) stopWorker() {
	if m == nil {
		return
	}
	m.stopLiveTimer()
	m.mu.Lock()
	if !m.closed {
		m.closed = true
	}
	m.mu.Unlock()
	if m.closedAtomic.CompareAndSwap(false, true) {
		close(m.workerStop)
	}
}

func (m *mountManager) destroyOnMain() {
	if m == nil {
		return
	}
	m.stopWorker()
	m.closeExternalWindowOnMain()
	if m.cli != nil {
		_ = m.cli.Close()
	}
}

func (m *mountManager) Destroy() {
	if m == nil {
		return
	}
	m.stopWorker()
	if m.h != nil && m.h.cfg.Backend != nil {
		_ = m.h.runOnMainSafe(m.closeExternalWindowOnMain)
	} else {
		m.closeExternalWindowOnMain()
	}
	if m.cli != nil {
		_ = m.cli.Close()
	}
}
