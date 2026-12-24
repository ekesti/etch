package host

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const (
	defaultMaxSnapFrames = 64
	defaultMaxSnapBytes  = 8 << 20 // 8 MiB budget across stripped .etch-snap ring
	hostTimingRingCap    = 128
	diffOverlayDuration  = 1800 * time.Millisecond
)

// Config configures the Process A persistent Etch Scene Host.
type Config struct {
	Backend         driver.Backend
	Addr            string
	CtlAddr         string
	UpstreamCtlAddr string
	SHMDir          string
	GPUPref         string
	AppName         string
	ShowDiff        bool
	AlwaysShowPill  bool
	MaxSnapFrames   int
	MaxSnapBytes    int64
	OnQuit          func()
}

// Host is Process A in live/dev mode: it owns the persistent OS/mock window(s),
// decodes ETCHFRM2 frames from Process B over SHM/IPC, renders via gpu.Renderer
// strictly on the OS main thread, preserves Session State Vault entries across
// reloads, and records bounded .etch-snap frames.
type Host struct {
	cfg Config

	ln           net.Listener
	addr         string
	shmMu        sync.RWMutex
	shm          *proto.SHMRing
	vault        *StateVault
	rec          *probe.Recorder
	xray         *xrayStore
	bridge       *ctlBridge
	ctlSrv       *ctl.Server
	ctlAddr      string
	nowFn        func() time.Time
	backendReady chan struct{}
	backendOnce  sync.Once

	quitCh       chan struct{}
	quitOnce     sync.Once
	cleanupOnce  sync.Once
	runDone      chan struct{}
	runDoneOnce  sync.Once
	teardownOnce sync.Once
	runState     atomic.Uint32 // 0=idle, 1=Run active, 2=Quit claimed pre-Run
	wg           sync.WaitGroup

	// Leaf-only lock for active client connection state (never held across OS/GPU/I/O).
	clientMu      sync.Mutex
	nextClientGen uint64
	client        *clientConn
	syncMu       sync.Mutex
	nextSyncID   uint64
	pendingSync  map[uint64]chan proto.SyncReply
	textInputMu  sync.Mutex
	winTextInput map[uint32]bool

	// Main-thread-owned window, GPU, scene, overlay & mount state (ZERO locks held over OS/GPU/UI).
	wins                  map[uint32]driver.Window
	winMetrics            map[uint32]proto.WindowMetrics
	winDropFmts           map[uint32][]byte
	childRenderers        map[uint32]*childRendState
	activeShouldClose     map[uint32]bool
	childPkt              proto.FramePacket
	childPlan             gpu.RDGPlan
	childPix              []byte
	childBGRA             []byte
	nextWinID             uint32
	winCreated            bool
	standbyCreated        bool
	firstSent             bool
	renderer              gpu.Renderer
	hasCachedCaps         bool
	cachedCaps            gpu.Caps
	rdg                   gpu.RDGCompiler
	rdgPlan               gpu.RDGPlan
	res                   gpu.Resources
	curPkt                proto.FramePacket
	hasPkt                bool
	lastRenderedClientGen uint64
	genOffset             uint64
	lastPix               []byte
	bgraScratch           []byte
	lastStride            int
	lastW                 int
	lastH                 int
	lastScale             float32
	bufferAgeCount        uint32
	lastFrameAtNS         int64
	scrubActive           bool
	scrubCaptureID        uint64
	scrubMaxItem          int
	scrubMaxSpan          int
	scrubPkt              proto.FramePacket
	scrubScene            scene.GPUScene
	overlay               *Overlay
	overlayTex            gpu.TextureHandle
	lastOverlayDesc       gpu.ExternalTextureDesc
	overlayPixBuf         []byte
	compositeScene        scene.GPUScene
	compItems             []scene.Item
	compBounds            []scene.CullBounds
	compTransforms        []scene.TransformGPU
	compSpans             []scene.SpanDesc
	compDirtyRects          []geom.RectF
	compDirtyItemRange      []scene.PoolRange
	compDirtyTransformRange []scene.PoolRange
	lastCompAppItems        int
	lastCompAppTransforms   int
	lastCompOverlayID       uint16
	lastCompScale           float32
	compFullPoolFrames      int
	lastRenderedPoolEpoch   uint64
	lastRenderedComposite   bool
	lastSurfaceBG           driver.Color
	hasSurfaceBG            bool
	curPktClientBufAge      uint32
	ovBoundsRing            [3][]geom.RectF
	pendingOvBounds         []geom.RectF
	forceFullAfterScrub     bool

	menuMu   sync.RWMutex
	appMenu  *driver.Menu
	winMenus map[uint32]*driver.Menu
	ovBoundsCursor        int
	overlayRenderQ        atomic.Bool
	overlayAnimTimer      *time.Timer
	mount                 *mountManager
	picker                *HostPicker

	// Leaf-only lock for .etch-snap ring buffer.
	snapMu       sync.Mutex
	snapRing     [][]byte
	snapBytes    int64
	snapMax      int
	snapMaxBytes int64

	// Pipelining / reload / diagnostic atomics.
	diffEnabled          atomic.Bool
	hotPatching          atomic.Bool
	needReset            atomic.Bool
	hasAppFrame             atomic.Bool
	clientReqFrame          atomic.Bool
	pendingFrames           atomic.Int32
	frameNowPosted          atomic.Bool
	deferredFrameRetry      atomic.Bool
	primaryFrameForwardedNS atomic.Int64
	deferredRetryMu         sync.Mutex
	deferredRetryTimer      *time.Timer
	deferredRetryGen        uint64
	lastBufferAge           atomic.Uint32
	lastPresentNS        atomic.Int64
	lastCullMode         atomic.Uint32
	lastRDGMode          atomic.Uint32
	lastScratchBytes     atomic.Uint32
	lastSeenJankSeq      atomic.Uint64
	lastSeenJankTotal    atomic.Uint64
	unrenderedOverwrites atomic.Uint64
	drawableDeferrals    atomic.Uint64
	renderErrors         atomic.Uint64

	statusMu     sync.Mutex
	statusState  string
	statusDetail string
	lastSyncDur  time.Duration

	timingMu    sync.RWMutex
	timingRing  [hostTimingRingCap]ctl.HostFrameTiming
	timingHead  int
	timingCount int

	diffMu           sync.Mutex
	hotPatchPrevSigs []scenePrimSig
	diffBoxes        []DiffBox
	diffShownUntil   time.Time

	postMu          sync.Mutex
	postQ           []func()
	postWake        chan struct{}
	syncWaitDepth   atomic.Int32
	activeModalRPCs atomic.Int32

	// Headless main-thread pump when cfg.Backend == nil.
	headlessMainGID atomic.Uint64
	headlessWake    chan struct{}
	headlessDone    chan struct{}

	stagePool sync.Pool
}

type childRendState struct {
	r         gpu.Renderer
	res       gpu.Resources
	genOffset uint64
	hasFrame  bool
	w, h      int
	scale     float32
	lastBG    driver.Color
	hasBG     bool
}

func newHostResources() gpu.Resources {
	return gpu.Resources{
		Images:     gpu.NewImageCache(0),
		Textures:   gpu.NewTextureRegistry(),
		MaskAtlas:  atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 256, MaxPageSize: atlas.MaxAtlasSize, MaxPages: atlas.MaxPages, LazyFirstPage: true}),
		ShapeAtlas: atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 256, MaxPageSize: atlas.MaxAtlasSize, MaxPages: atlas.MaxPages, LazyFirstPage: true}),
		ColorAtlas: atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 256, MaxPageSize: atlas.MaxAtlasSize, MaxPages: atlas.MaxPages, LazyFirstPage: true}),
	}
}

type clientConn struct {
	gen            uint64
	conn           net.Conn
	fw             *proto.FrameWriter
	done           chan struct{}
	sendMu         sync.Mutex
	closed         atomic.Bool
	reusedStartup  atomic.Bool
	hadFrame       atomic.Bool
	clockOffsetNS  atomic.Int64
	hasClockOffset atomic.Bool

	winMu sync.Mutex
	wins  map[uint32]bool
}

func (c *clientConn) doneChan() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.done
}

// isClientActive reports whether cc is currently the active client connection.
// A nil cc (used by direct in-process unit-test helpers) is treated as active.
func (h *Host) isClientActive(cc *clientConn) bool {
	if cc == nil {
		return true
	}
	active := h.activeClient()
	return active != nil && active == cc && active.gen == cc.gen
}

func (c *clientConn) ownsWin(id uint32) bool {
	if c == nil || id == 0 {
		return false
	}
	c.winMu.Lock()
	ok := c.wins[id]
	c.winMu.Unlock()
	return ok
}

func (c *clientConn) claimWin(id uint32) {
	if c == nil || id == 0 {
		return
	}
	c.winMu.Lock()
	if c.wins == nil {
		c.wins = make(map[uint32]bool, 4)
	}
	c.wins[id] = true
	c.winMu.Unlock()
}

func (c *clientConn) releaseWin(id uint32) {
	if c == nil || id == 0 {
		return
	}
	c.winMu.Lock()
	delete(c.wins, id)
	c.winMu.Unlock()
}

var hostSHMSeq atomic.Uint64

// New constructs and binds a persistent Scene Host listener, SHM ring, and optional ctl server.
func New(cfg Config) (*Host, error) {
	if cfg.AppName == "" {
		cfg.AppName = "Etch"
	}
	if cfg.MaxSnapFrames <= 0 {
		cfg.MaxSnapFrames = defaultMaxSnapFrames
	}
	if cfg.MaxSnapBytes <= 0 {
		cfg.MaxSnapBytes = defaultMaxSnapBytes
	}
	ln, addr, err := proto.Listen(cfg.Addr)
	if err != nil {
		return nil, err
	}

	shmDir := cfg.SHMDir
	if shmDir == "" {
		shmDir = os.TempDir()
	}
	_ = os.MkdirAll(shmDir, 0o755)
	shmPath := filepath.Join(shmDir, fmt.Sprintf("etchfrm2-%d-%d.shm", os.Getpid(), hostSHMSeq.Add(1)))
	shm, err := proto.CreateSHM(shmPath, proto.DefaultSHMSlotBytes)
	if err != nil {
		// Non-fatal fallback: inline MsgFrame still works if mmap is unavailable.
		shm = nil
	}

	rec := probe.NewRecorderMask(probe.MaskAll)
	h := &Host{
		cfg:          cfg,
		ln:           ln,
		addr:         addr,
		shm:          shm,
		vault:        NewStateVault(0, 0),
		rec:          rec,
		xray:         newXrayStore(),
		nowFn:        time.Now,
		backendReady: make(chan struct{}),
		quitCh:       make(chan struct{}),
		runDone:      make(chan struct{}),
		snapMax:      cfg.MaxSnapFrames,
		snapMaxBytes: cfg.MaxSnapBytes,
		pendingSync:       make(map[uint64]chan proto.SyncReply),
		wins:              make(map[uint32]driver.Window),
		winMetrics:        make(map[uint32]proto.WindowMetrics),
		childRenderers:    make(map[uint32]*childRendState),
		activeShouldClose: make(map[uint32]bool),
		postWake:          make(chan struct{}, 1),
		nextWinID:         1,
		scrubMaxItem: -1,
		scrubMaxSpan: -1,
		res:          newHostResources(),
	}
	h.mount = newMountManager(h)
	h.picker = NewHostPicker(
		func(wx, wy float32) (uint64, string, bool) {
			hit, ok := h.PickAt(wx, wy)
			if !ok || hit.NodeID == 0 {
				return 0, "", false
			}
			return hit.NodeID, "", true
		},
		func(nodeID uint64) {
			if h.mount != nil && h.mount.Store() != nil {
				h.mount.Store().HoverNode(nodeID)
			}
		},
		func(nodeID uint64) {
			if h.mount != nil && h.mount.Store() != nil {
				st := h.mount.Store()
				st.SelectNode(nodeID)
				h.mount.OpenTab(devtools.TabElements)
			}
		},
		func(active bool) {
			if h.overlay != nil {
				h.overlay.SetPickerActive(active)
			}
			if h.mount != nil && h.mount.Store() != nil {
				h.mount.Store().PickerActive.Set(active)
			}
			cur := driver.CursorDefault
			if active {
				cur = driver.CursorCrosshair
			}
			h.postMain(func() {
				if win := h.primaryWindowOnMain(); win != nil {
					if surf := win.Surface(); surf != nil {
						surf.SetCursor(cur)
					}
				}
			})
		},
	)
	h.overlay = NewOverlay(h.nowFn)
	h.overlay.SetStore(h.mount.Store())
	h.overlay.SetAlwaysShowPill(cfg.AlwaysShowPill)
	h.overlay.SetDiffEnabled(cfg.ShowDiff)
	h.overlay.SetCallbacks(OverlayCallbacks{
		OnCopy: func(txt string) { h.copyToClipboard(txt) },
		OnToggleDevTools: func() {
			if h.mount != nil {
				h.mount.Toggle()
			}
		},
		OnTogglePicker: func() {
			if h.picker != nil {
				h.picker.SetActive(!h.picker.Active())
			}
		},
		OnToggleDiff: func() { h.SetDiffEnabled(!h.DiffEnabled()) },
		OnOpenOverride: func() {
			if h.mount != nil {
				h.mount.OpenTab(devtools.TabControls)
			}
		},
		OnOpenWarn: func() {
			if h.mount != nil {
				h.mount.OpenTab(devtools.TabPerf)
			}
		},
		OnExitScrub: func() { h.ExitScrub() },
		OnDirty:     func() { h.scheduleOverlayComposite() },
	})
	h.diffEnabled.Store(cfg.ShowDiff)

	if cfg.Backend == nil {
		h.headlessWake = make(chan struct{}, 1)
		h.headlessDone = make(chan struct{})
		started := make(chan struct{})
		go h.runHeadlessMainLoop(started)
		<-started
		h.markBackendReady()
	}

	if cfg.CtlAddr != "" {
		br, err := newCtlBridge(h, cfg.CtlAddr, cfg.UpstreamCtlAddr, rec)
		if err != nil {
			h.quitOnce.Do(func() { close(h.quitCh) })
			h.cleanupTransport()
			h.stopHeadlessMainLoop()
			h.teardownOnce.Do(h.teardownOnMain)
			return nil, err
		}
		br.mountMu.Lock()
		br.onMount = h.mount.SetConfig
		br.getMount = h.mount.Config
		br.mount = h.mount.Config()
		br.mountMu.Unlock()
		h.bridge = br
		h.ctlSrv = br.Server()
		h.ctlAddr = br.Addr()
		if h.ctlAddr != "" && ctl.ShouldAutoRegisterSession() {
			wd, _ := os.Getwd()
			_ = ctl.RegisterSession(ctl.SessionRecord{
				PID:       os.Getpid(),
				Addr:      h.ctlAddr,
				CWD:       wd,
				App:       cfg.AppName,
				Mode:      "live",
				StartedAt: time.Now().UnixNano(),
			})
		}
	}

	h.wg.Add(1)
	go h.acceptLoop()
	return h, nil
}

func (h *Host) runHeadlessMainLoop(started chan struct{}) {
	h.headlessMainGID.Store(goroutineID())
	close(started)
	defer close(h.headlessDone)
	for {
		h.Dispatch()
		select {
		case <-h.quitCh:
			h.Dispatch()
			return
		case <-h.headlessWake:
		}
	}
}

func (h *Host) stopHeadlessMainLoop() {
	if h == nil || h.headlessDone == nil {
		return
	}
	<-h.headlessDone
}

func (h *Host) isMainThread() bool {
	if h == nil {
		return false
	}
	if h.cfg.Backend != nil {
		select {
		case <-h.backendReady:
			return h.cfg.Backend.IsMainThread()
		default:
			return false
		}
	}
	gid := h.headlessMainGID.Load()
	return gid != 0 && gid == goroutineID()
}

func gpuBackendLabel(b gpu.BackendKind) string {
	switch b {
	case gpu.BackendMetal:
		return "metal"
	case gpu.BackendVulkan:
		return "vulkan"
	case gpu.BackendD3D12:
		return "d3d12"
	case gpu.BackendSoftware:
		return "software"
	default:
		return ""
	}
}

func (h *Host) resolvedBackendNameOnMain() string {
	if h == nil {
		return "auto"
	}
	if h.renderer != nil {
		if name := gpuBackendLabel(h.renderer.Caps().Backend); name != "" {
			return name
		}
	}
	if h.hasCachedCaps {
		if name := gpuBackendLabel(h.cachedCaps.Backend); name != "" {
			return name
		}
	}
	if pref := strings.ToLower(strings.TrimSpace(h.cfg.GPUPref)); pref != "" && pref != "auto" {
		if pref == "sw" {
			return "software"
		}
		if pref == "vk" {
			return "vulkan"
		}
		return pref
	}
	return "auto"
}

func (h *Host) ctlHooks() ctl.Hooks {
	return ctl.Hooks{
		Info: func() ctl.RuntimeInfo {
			type infoRes struct {
				backend string
				wins    int
			}
			res, ok := runOnMainResult(h, func() infoRes {
				return infoRes{
					backend: h.resolvedBackendNameOnMain(),
					wins:    len(h.wins),
				}
			})
			if !ok {
				backendName := strings.ToLower(strings.TrimSpace(h.cfg.GPUPref))
				if backendName == "" {
					backendName = "auto"
				}
				return ctl.RuntimeInfo{Backend: backendName}
			}
			return ctl.RuntimeInfo{
				Backend:  res.backend,
				Surfaces: res.wins,
			}
		},
	}
}

func (h *Host) Addr() string              { return h.addr }
func (h *Host) CtlAddr() string           { return h.ctlAddr }
func (h *Host) Recorder() *probe.Recorder { return h.rec }

func (h *Host) activeClient() *clientConn {
	if h == nil {
		return nil
	}
	h.clientMu.Lock()
	c := h.client
	h.clientMu.Unlock()
	return c
}

func (h *Host) ActiveClientConnected() bool {
	c := h.activeClient()
	return c != nil && !c.closed.Load()
}

func (h *Host) primaryWindowOnMain() driver.Window {
	return h.wins[1]
}

func (h *Host) setPrimaryWindowOnMain(w driver.Window) {
	if w == nil {
		delete(h.wins, 1)
		h.winCreated = len(h.wins) > 0
		return
	}
	h.wins[1] = w
	h.winCreated = true
}

func (h *Host) SetBuilding(reason string) {
	h.statusMu.Lock()
	h.statusState = "building"
	h.statusDetail = reason
	h.statusMu.Unlock()
	if h.overlay != nil {
		h.overlay.SetBuilding(reason)
	}
}

func (h *Host) SetError(title, errText string) {
	h.statusMu.Lock()
	h.statusState = "error"
	if title != "" {
		h.statusDetail = title + ": " + errText
	} else {
		h.statusDetail = errText
	}
	h.statusMu.Unlock()
	if h.overlay != nil {
		h.overlay.SetError(title, errText)
	}
	// Open a standby host window pre-Frame-1 if an early compile/launch error occurs.
	if h.cfg.Backend != nil {
		h.postMain(func() {
			if h.closedOrQuitting() {
				return
			}
			if h.primaryWindowOnMain() == nil {
				h.ensureStandbyErrorWindowOnMain()
			}
			if w := h.primaryWindowOnMain(); w != nil {
				lw, lh, sc := standbyWindowMetrics(w)
				dummy := scene.GPUScene{
					LayoutWidth:  float32(lw),
					LayoutHeight: float32(lh),
					Scale:        sc,
					ClearColor:   [4]float32{0.08, 0.08, 0.10, 1},
				}
				_, _, _, _, _, _ = h.renderSceneOnMain(&dummy, uint8(scene.CullCPU))
			}
		})
	}
}

func (h *Host) closedOrQuitting() bool {
	select {
	case <-h.quitCh:
		return true
	default:
		return false
	}
}

func standbyWindowMetrics(w driver.Window) (int, int, float32) {
	lw, lh, sc := 900, 600, float32(1)
	if w == nil {
		return lw, lh, sc
	}
	if surf := w.Surface(); surf != nil {
		sw, sh, ssc := surf.Size()
		if sw > 0 && sh > 0 {
			lw, lh = max(int(sw+0.5), 1), max(int(sh+0.5), 1)
		}
		if ssc > 0 {
			sc = float32(ssc)
		}
	}
	return lw, lh, sc
}

func (h *Host) ensureStandbyErrorWindowOnMain() {
	if h.cfg.Backend == nil || h.primaryWindowOnMain() != nil {
		return
	}
	opts := &driver.WindowOptions{
		Title:       h.cfg.AppName + " — Error",
		Width:       900,
		Height:      600,
		Center:      true,
		Resizable:   true,
		Movable:     true,
		Closable:    true,
		Focusable:   true,
		Minimizable: true,
		Maximizable: true,
		HasShadow:   true,
		Opacity:     1,
		Surface:     true,
	}
	w, err := h.cfg.Backend.NewWindow(opts, &hostWindowHandler{h: h, winID: 1})
	if err != nil || w == nil {
		return
	}
	h.setPrimaryWindowOnMain(w)
	h.standbyCreated = true
	h.winMetrics[1] = snapshotMetrics(w, opts)
	w.Show()
}

func (h *Host) SetSynced(dur time.Duration) {
	h.statusMu.Lock()
	h.statusState = "synced"
	h.lastSyncDur = dur
	h.statusMu.Unlock()
	if h.overlay != nil {
		h.overlay.SetSynced(dur)
	}
}

func (h *Host) DiffEnabled() bool { return h.diffEnabled.Load() }
func (h *Host) SetDiffEnabled(on bool) {
	h.diffEnabled.Store(on)
	if h.overlay != nil {
		h.overlay.SetDiffEnabled(on)
	}
}

func (h *Host) BeginHotPatch() {
	if h == nil {
		return
	}
	prevSigs, ok := runOnMainResult(h, func() []scenePrimSig {
		if h.hasPkt {
			return snapshotSceneSigs(&h.curPkt.Scene)
		}
		return nil
	})
	if !ok {
		prevSigs = nil
	}
	h.diffMu.Lock()
	h.hotPatchPrevSigs = prevSigs
	h.diffMu.Unlock()
	h.hotPatching.Store(true)
}

func (h *Host) CancelHotPatch() { h.hotPatching.Store(false) }

func (h *Host) ClearStateVault() {
	if h.vault != nil {
		h.vault.Clear()
	}
}

func (h *Host) StateVaultStats() (keys, totalBytes int) {
	if h.vault == nil {
		return 0, 0
	}
	return h.vault.Stats()
}

// LastPixels returns a defensive copy of the most recently presented frame pixels.
func (h *Host) LastPixels() (pix []byte, stride, w, ht int, ok bool) {
	type pixRes struct {
		pix    []byte
		stride int
		w, ht  int
		ok     bool
	}
	res, ran := runOnMainResult(h, func() pixRes {
		if len(h.lastPix) == 0 || h.lastW <= 0 || h.lastH <= 0 {
			return pixRes{}
		}
		return pixRes{
			pix:    append([]byte(nil), h.lastPix...),
			stride: h.lastStride,
			w:      h.lastW,
			ht:     h.lastH,
			ok:     true,
		}
	})
	if !ran || !res.ok {
		return nil, 0, 0, 0, false
	}
	return res.pix, res.stride, res.w, res.ht, true
}

// LastTelemetry returns the latest decoded ETCHFRM2 telemetry payload.
func (h *Host) LastTelemetry() (proto.FrameTelemetry, bool) {
	type telRes struct {
		tel proto.FrameTelemetry
		ok  bool
	}
	res, ran := runOnMainResult(h, func() telRes {
		if !h.hasPkt {
			return telRes{}
		}
		out := h.curPkt.Telemetry
		if len(h.curPkt.Telemetry.Channels) > 0 {
			out.Channels = append([]proto.ChannelSample(nil), h.curPkt.Telemetry.Channels...)
		}
		return telRes{tel: out, ok: true}
	})
	if !ran || !res.ok {
		return proto.FrameTelemetry{}, false
	}
	return res.tel, true
}

// PickAt picks the topmost scene primitive/node at surface DIP coordinates (wx, wy).
func (h *Host) PickAt(wx, wy float32) (proto.PickHit, bool) {
	res, ran := runOnMainResult(h, func() proto.PickHit {
		if !h.hasPkt {
			return proto.PickHit{}
		}
		return proto.PickSceneNode(&h.curPkt.Scene, h.curPkt.DevItemToNode, wx, wy)
	})
	if !ran || !res.Hit {
		return proto.PickHit{}, false
	}
	return res, true
}

// RecordedFrames returns the number of ETCHFRM2 frames retained in the live scrubber ring.
func (h *Host) RecordedFrames() int {
	h.snapMu.Lock()
	defer h.snapMu.Unlock()
	return len(h.snapRing)
}

// ScrubFrame decodes retained ETCHFRM2 frame idx into dst with 0-alloc reuse.
func (h *Host) ScrubFrame(idx int, dst *proto.FramePacket) error {
	h.snapMu.Lock()
	if idx < 0 || idx >= len(h.snapRing) {
		h.snapMu.Unlock()
		return proto.ErrBadSnapIndex
	}
	raw := append([]byte(nil), h.snapRing[idx]...)
	h.snapMu.Unlock()
	return proto.DecodeETCHFRM2Into(raw, dst)
}

// WriteSnapBundle writes all retained ETCHFRM2 frames into an .etch-snap bundle file.
func (h *Host) WriteSnapBundle(path string) error {
	h.snapMu.Lock()
	blobs := make([][]byte, len(h.snapRing))
	for i, b := range h.snapRing {
		blobs[i] = append([]byte(nil), b...)
	}
	h.snapMu.Unlock()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	sw, err := proto.NewSnapWriter(f)
	if err != nil {
		_ = f.Close()
		return err
	}
	for _, raw := range blobs {
		if err := sw.AppendFrameBytes(raw); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := sw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

const (
	hostRunIdle    uint32 = 0
	hostRunActive  uint32 = 1
	hostRunAborted uint32 = 2
)

// Run runs the host driver backend event loop strictly on the OS main thread until Quit is called.
func (h *Host) Run() error {
	if !h.runState.CompareAndSwap(hostRunIdle, hostRunActive) {
		return nil
	}
	defer h.runDoneOnce.Do(func() { close(h.runDone) })
	defer h.cleanupTransport()

	if h.cfg.Backend == nil {
		h.markBackendReady()
		<-h.quitCh
		h.wg.Wait()
		h.stopHeadlessMainLoop()
		h.teardownOnce.Do(h.teardownOnMain)
		return nil
	}

	if err := h.cfg.Backend.Init(h, driver.AppOptions{Name: h.cfg.AppName}); err != nil {
		h.markBackendReady()
		h.quitOnce.Do(func() { close(h.quitCh) })
		h.cleanupTransport()
		h.wg.Wait()
		h.teardownOnce.Do(h.teardownOnMain)
		return err
	}
	_ = h.probeHostCapsOnMain()
	h.markBackendReady()
	h.Dispatch()

	var err error
	if !h.closedOrQuitting() {
		err = h.cfg.Backend.Run()
	}

	h.quitOnce.Do(func() { close(h.quitCh) })
	h.cleanupTransport()
	h.wg.Wait()
	h.Dispatch()
	h.teardownOnce.Do(h.teardownOnMain)
	return err
}

func (h *Host) teardownOnMain() {
	if h == nil {
		return
	}
	h.cancelDeferredRetryTimer()
	h.stopOverlayAnimTimerOnMain()
	if h.mount != nil {
		h.mount.destroyOnMain()
	}
	if h.overlay != nil {
		h.overlay.Destroy()
	}
	if h.res.Textures != nil {
		h.res.Textures.Close()
	}
	if h.renderer != nil {
		h.renderer.Destroy()
		h.renderer = nil
	}
	h.closeTransientWindowsOnMain()
	for id, w := range h.wins {
		if w != nil {
			w.Close()
		}
		delete(h.wins, id)
	}
	h.winCreated = false

	h.shmMu.Lock()
	shm := h.shm
	h.shm = nil
	h.shmMu.Unlock()
	if shm != nil {
		shm.Close()
	}
}

func (h *Host) destroyChildRendererOnMain(winID uint32) {
	if cr := h.childRenderers[winID]; cr != nil {
		if cr.r != nil {
			cr.r.Destroy()
		}
		if cr.res.Textures != nil {
			cr.res.Textures.Close()
		}
		delete(h.childRenderers, winID)
	}
}

func (h *Host) closeTransientWindowsOnMain() {
	for id := range h.childRenderers {
		h.destroyChildRendererOnMain(id)
	}
	for id, w := range h.wins {
		if id <= 1 {
			continue
		}
		delete(h.wins, id)
		delete(h.winMetrics, id)
		h.setWinTextInput(id, false)
		if w != nil {
			w.Close()
		}
	}
}

func (h *Host) markBackendReady() {
	h.backendOnce.Do(func() {
		close(h.backendReady)
	})
}

// Quit stops the host event loop cleanly on the OS main thread and tears down resources.
func (h *Host) Quit() {
	if h == nil {
		return
	}
	h.quitOnce.Do(func() {
		close(h.quitCh)
	})
	h.cleanupTransport()

	preRun := h.runState.CompareAndSwap(hostRunIdle, hostRunAborted)
	if h.cfg.Backend == nil {
		if preRun {
			h.wg.Wait()
			h.stopHeadlessMainLoop()
			h.teardownOnce.Do(h.teardownOnMain)
			h.runDoneOnce.Do(func() { close(h.runDone) })
		} else {
			<-h.runDone
			h.stopHeadlessMainLoop()
		}
		return
	}

	if preRun {
		h.wg.Wait()
		h.teardownOnce.Do(h.teardownOnMain)
		h.runDoneOnce.Do(func() { close(h.runDone) })
		return
	}

	if h.isMainThread() {
		h.cfg.Backend.Quit()
		return
	}

	h.postMain(func() {
		h.cfg.Backend.Quit()
	})
	select {
	case <-h.runDone:
	case <-time.After(3 * time.Second):
		h.wg.Wait()
	}
}

func (h *Host) cleanupTransport() {
	h.cleanupOnce.Do(func() {
		if h.ctlAddr != "" && ctl.ShouldAutoRegisterSession() {
			_ = ctl.UnregisterSession(os.Getpid(), h.ctlAddr)
		}
		if h.bridge != nil {
			_ = h.bridge.Close()
		} else if h.ctlSrv != nil {
			_ = h.ctlSrv.Close()
		}
		if h.ln != nil {
			_ = h.ln.Close()
		}
		h.clientMu.Lock()
		c := h.client
		h.client = nil
		h.clientMu.Unlock()
		if c != nil {
			c.close()
		}
		h.failAllSyncWaiters()
	})
}

func (h *Host) cloneResourcesOnMain() gpu.Resources {
	out := gpu.Resources{
		Images:     h.res.Images.Clone(),
		Textures:   h.res.Textures.CloneCPU(),
		MaskAtlas:  h.res.MaskAtlas.CloneSnapshots(),
		ShapeAtlas: h.res.ShapeAtlas.CloneSnapshots(),
		ColorAtlas: h.res.ColorAtlas.CloneSnapshots(),
	}
	return out
}

func (h *Host) snapshotAtlasStatsOnMain() *ctl.AtlasStats {
	if h == nil {
		return nil
	}
	type tier struct {
		name string
		pa   *atlas.PagedAtlas
	}
	tiers := [3]tier{
		{name: "mask", pa: h.res.MaskAtlas},
		{name: "shape", pa: h.res.ShapeAtlas},
		{name: "color", pa: h.res.ColorAtlas},
	}
	out := &ctl.AtlasStats{
		Kinds: make([]ctl.AtlasKindStats, 0, len(tiers)),
	}
	for _, t := range tiers {
		if t.pa == nil {
			continue
		}
		st := t.pa.Stats()
		out.Kinds = append(out.Kinds, ctl.AtlasKindStats{
			Kind:         t.name,
			Pages:        st.Pages,
			ActivePages:  st.ActivePages,
			PinnedPages:  st.PinnedPages,
			UsedArea:     st.UsedArea,
			TotalArea:    st.TotalArea,
			BackingBytes: st.BackingBytes,
		})
		if st.BackingBytes > 0 {
			out.TotalBytes += uint64(st.BackingBytes)
		}
	}
	if h.res.Images != nil {
		out.ImageCount = h.res.Images.Len()
		out.ImageBytes = h.res.Images.UsedBytes()
		out.TotalBytes += out.ImageBytes
	}
	return out
}

func (h *Host) syncOverlayAnimTimerOnMain() {
	if h == nil || h.closedOrQuitting() || h.overlay == nil || !h.hasAppFrame.Load() || h.primaryWindowOnMain() == nil {
		h.stopOverlayAnimTimerOnMain()
		return
	}
	if h.overlay.NeedsAnimation(h.nowFn()) {
		if h.overlayAnimTimer == nil {
			h.overlayAnimTimer = time.AfterFunc(16*time.Millisecond, h.scheduleOverlayComposite)
		}
		return
	}
	h.stopOverlayAnimTimerOnMain()
}

func (h *Host) stopOverlayAnimTimerOnMain() {
	if h != nil && h.overlayAnimTimer != nil {
		h.overlayAnimTimer.Stop()
		h.overlayAnimTimer = nil
	}
}

func (h *Host) scheduleOverlayComposite() {
	if h == nil || !h.hasAppFrame.Load() || h.closedOrQuitting() || !h.overlayRenderQ.CompareAndSwap(false, true) {
		return
	}
	h.postMain(func() {
		h.overlayRenderQ.Store(false)
		h.stopOverlayAnimTimerOnMain()
		if (!h.hasPkt && !h.standbyCreated) || h.primaryWindowOnMain() == nil {
			return
		}
		// If an App frame is already queued, it will composite the updated overlay directly.
		if h.pendingFrames.Load() >= 1 {
			return
		}
		// Never submit an unpaced Present() that steals a DXGI/Vulkan/Metal swapchain token.
		if h.renderer != nil {
			if fw, ok := h.renderer.(gpu.FrameWaiter); ok && !fw.Ready(h.scheduleOverlayComposite) {
				return
			}
		}
		sc := &h.curPkt.Scene
		cull := h.curPkt.Telemetry.CullMode
		if h.scrubActive {
			sc = &h.scrubScene
			cull = h.scrubPkt.Telemetry.CullMode
		}
		_, _, _, _, nextBufAge, rerr := h.renderSceneOnMain(sc, cull)
		if rerr == nil {
			h.lastBufferAge.Store(nextBufAge)
		}
	})
}

func (h *Host) sliceSceneForScrub(dst, src *scene.GPUScene, maxItems, maxSpans int) {
	if dst == nil || src == nil {
		return
	}
	*dst = *src
	if maxItems >= 0 && maxItems < len(src.Items) {
		dst.Items = src.Items[:maxItems]
		if maxItems < len(src.Bounds) {
			dst.Bounds = src.Bounds[:maxItems]
		}
		n := uint32(maxItems)
		clipped := make([]scene.SpanDesc, 0, len(src.Spans))
		for i, sp := range src.Spans {
			if maxSpans >= 0 && i >= maxSpans {
				break
			}
			if sp.FirstItem >= n {
				break
			}
			if sp.FirstItem+sp.ItemCount > n {
				sp.ItemCount = n - sp.FirstItem
			}
			clipped = append(clipped, sp)
		}
		dst.Spans = clipped
	} else if maxSpans >= 0 && maxSpans < len(src.Spans) {
		dst.Spans = src.Spans[:maxSpans]
		if maxSpans == 0 {
			dst.Items = src.Items[:0]
			dst.Bounds = src.Bounds[:0]
		} else {
			last := src.Spans[maxSpans-1]
			end := min(int(last.FirstItem+last.ItemCount), len(src.Items))
			dst.Items = src.Items[:end]
			if end < len(src.Bounds) {
				dst.Bounds = src.Bounds[:end]
			}
		}
	}
	dst.DirtyRects = nil
	dst.FullPoolDirty = true
}

// SetScrubState freezes presentation on captured frame captureID sliced to maxItems/maxSpans (-1 for all).
func (h *Host) SetScrubState(captureID uint64, maxItems, maxSpan int) error {
	if h == nil || h.xray == nil {
		return errors.New("scrub: host unavailable")
	}
	var pkt proto.FramePacket
	actualID, ok := h.xray.packetByID(captureID, &pkt)
	if !ok {
		return fmt.Errorf("scrub: capture %d not found", captureID)
	}
	ran := h.runOnMainSafe(func() {
		h.scrubActive = true
		h.scrubCaptureID = actualID
		h.scrubMaxItem = maxItems
		h.scrubMaxSpan = maxSpan
		deepCopyFramePacket(&h.scrubPkt, &pkt)
		h.sliceSceneForScrub(&h.scrubScene, &h.scrubPkt.Scene, maxItems, maxSpan)
		if h.primaryWindowOnMain() != nil {
			_, _, _, _, _, _ = h.renderSceneOnMain(&h.scrubScene, h.scrubPkt.Telemetry.CullMode)
		}
	})
	if !ran {
		return errors.New("scrub: main thread unavailable")
	}
	if h.overlay != nil {
		h.overlay.SetScrubActive(true)
	}
	return nil
}

// ExitScrub restores normal live Process B frame presentation.
func (h *Host) ExitScrub() {
	if h == nil {
		return
	}
	_ = h.runOnMainSafe(func() {
		h.scrubActive = false
		h.scrubCaptureID = 0
		h.scrubMaxItem = -1
		h.scrubMaxSpan = -1
		if h.hasPkt && h.primaryWindowOnMain() != nil {
			h.forceFullAfterScrub = false
			h.curPkt.Scene.FullPoolDirty = true
			h.curPkt.Scene.DirtyRects = nil
			_, _, _, _, _, _ = h.renderSceneOnMain(&h.curPkt.Scene, h.curPkt.Telemetry.CullMode)
		} else {
			h.forceFullAfterScrub = true
		}
	})
	if h.overlay != nil {
		h.overlay.SetScrubActive(false)
	}
}

func (h *Host) DiffBoxes() []DiffBox {
	if h == nil {
		return nil
	}
	h.diffMu.Lock()
	defer h.diffMu.Unlock()
	if len(h.diffBoxes) == 0 || (!h.diffShownUntil.IsZero() && h.nowFn().After(h.diffShownUntil)) {
		h.diffBoxes = nil
		return nil
	}
	return append([]DiffBox(nil), h.diffBoxes...)
}

func (h *Host) recordHostTimingLocked(seq uint64, queueNS, decodeNS, renderNS, presentNS int64, bufAge uint32, stats gpu.FrameStats) {
	if seq == 0 {
		return
	}
	ht := ctl.HostFrameTiming{
		FrameSeq:        seq,
		HostQueueWaitNS: queueNS,
		HostDecodeNS:    decodeNS,
		HostRenderAppNS: renderNS,
		HostPresentNS:   presentNS,
		HostDraws:       stats.Draws,
		HostInstances:   stats.Instances,
	}
	h.timingMu.Lock()
	h.timingRing[h.timingHead] = ht
	h.timingHead = (h.timingHead + 1) % hostTimingRingCap
	if h.timingCount < hostTimingRingCap {
		h.timingCount++
	}
	h.timingMu.Unlock()
}

func (h *Host) lookupHostTiming(seq uint64) (ctl.HostFrameTiming, bool) {
	if h == nil || seq == 0 {
		return ctl.HostFrameTiming{}, false
	}
	h.timingMu.RLock()
	defer h.timingMu.RUnlock()
	for i := 0; i < h.timingCount; i++ {
		idx := (h.timingHead - 1 - i + hostTimingRingCap) % hostTimingRingCap
		if h.timingRing[idx].FrameSeq == seq {
			return h.timingRing[idx], true
		}
	}
	return ctl.HostFrameTiming{}, false
}

func (h *Host) recentHostTimings(limit int) []ctl.HostFrameTiming {
	if h == nil {
		return nil
	}
	h.timingMu.RLock()
	defer h.timingMu.RUnlock()
	if h.timingCount == 0 {
		return nil
	}
	n := h.timingCount
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]ctl.HostFrameTiming, n)
	start := (h.timingHead - n + hostTimingRingCap) % hostTimingRingCap
	for i := 0; i < n; i++ {
		out[i] = h.timingRing[(start+i)%hostTimingRingCap]
	}
	return out
}

func (h *Host) isReloadTransition() bool {
	if h == nil {
		return false
	}
	if h.hotPatching.Load() {
		return true
	}
	h.statusMu.Lock()
	building := h.statusState == "building"
	h.statusMu.Unlock()
	return building
}

func (h *Host) teardownPrimaryWindowOnMain() {
	if h.mount != nil {
		h.mount.OnParentClosed()
	}
	if h.renderer != nil {
		h.renderer.Destroy()
		h.renderer = nil
	}
	h.lastW = 0
	h.lastH = 0
	h.lastScale = 0
	h.firstSent = false
	h.lastOverlayDesc = gpu.ExternalTextureDesc{}
	h.lastCompAppItems = 0
	h.lastCompAppTransforms = 0
	h.lastCompOverlayID = 0
	h.lastRenderedComposite = false
	h.hasSurfaceBG = false
	h.lastSurfaceBG = driver.Color{}
	if h.hasAppFrame.Load() {
		h.needReset.Store(true)
	}
}

func (h *Host) postMain(fn func()) {
	if h == nil || fn == nil {
		return
	}
	h.postMu.Lock()
	h.postQ = append(h.postQ, fn)
	h.postMu.Unlock()
	if h.postWake != nil {
		select {
		case h.postWake <- struct{}{}:
		default:
		}
	}
	if h.cfg.Backend == nil {
		select {
		case h.headlessWake <- struct{}{}:
		default:
		}
		return
	}
	select {
	case <-h.backendReady:
		h.cfg.Backend.Signal()
	default:
	}
}

func (h *Host) runOnMainSafe(fn func()) bool {
	_, ok := runOnMainResult(h, func() struct{} {
		fn()
		return struct{}{}
	})
	return ok
}

// runOnMainResult runs fn strictly on the host main thread and returns its result safely
// via a buffered channel so callers never suffer stack-local data races on timeout.
func runOnMainResult[T any](h *Host, fn func() T) (T, bool) {
	var zero T
	if h == nil || fn == nil {
		return zero, false
	}
	if h.isMainThread() {
		return fn(), true
	}
	if h.cfg.Backend != nil && h.runState.Load() != hostRunActive {
		return zero, false
	}
	resCh := make(chan T, 1)
	h.postMain(func() {
		resCh <- fn()
	})
	select {
	case v := <-resCh:
		return v, true
	case <-h.runDone:
		return zero, false
	case <-h.headlessDone:
		return zero, false
	case <-time.After(1500 * time.Millisecond):
		return zero, false
	}
}

// --- driver.AppHandler ---

func (h *Host) Ready() { h.Dispatch() }
func (h *Host) Dispatch() {
	for {
		h.postMu.Lock()
		if len(h.postQ) == 0 {
			h.postMu.Unlock()
			return
		}
		batch := append(([]func())(nil), h.postQ...)
		h.postQ = h.postQ[:0]
		h.postMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}
func (h *Host) Post(fn func()) bool {
	if fn != nil {
		h.postMain(fn)
	}
	return true
}

func (h *Host) forwardAppEvent(ae proto.AppEventMsg) {
	if c := h.activeClient(); c != nil {
		_ = c.sendJSON(proto.MsgAppEvent, ae)
	}
}

func (h *Host) Terminating() {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "terminating"})
}
func (h *Host) Activated(hasVisible bool) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "activated", Bool: hasVisible})
}
func (h *Host) DidBecomeActive() {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "become_active"})
}
func (h *Host) DidResignActive() {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "resign_active"})
}
func (h *Host) OpenURLs(urls []string) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "open_urls", Strings: append([]string(nil), urls...)})
}
func (h *Host) OpenFiles(paths []string) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "open_files", Strings: append([]string(nil), paths...)})
}
func (h *Host) MenuItemClicked(id int) {
	if c := h.activeClient(); c != nil {
		_ = c.sendJSON(proto.MsgMenuClick, proto.MenuClickMsg{ItemID: id})
	}
}
func (h *Host) ThemeChanged() {
	var ae proto.AppEventMsg
	ae.Kind = "theme_changed"
	if h.cfg.Backend != nil {
		dark := h.cfg.Backend.Theme().IsDark()
		prefs := h.cfg.Backend.Theme().Preferences()
		uiFont := h.cfg.Backend.Theme().UIFont()
		fr := h.cfg.Backend.Theme().FontRendering()
		ae.Dark = &dark
		ae.Prefs = &prefs
		ae.UIFont = &uiFont
		ae.FontRendering = &fr
	}
	h.forwardAppEvent(ae)
}
func (h *Host) DisplaysChanged() {
	var ae proto.AppEventMsg
	ae.Kind = "displays_changed"
	if h.cfg.Backend != nil {
		disps := h.cfg.Backend.Screen().Displays()
		ae.Displays = disps
		if len(disps) > 0 && disps[0].ScaleFactor > 0 {
			ae.Scale = disps[0].ScaleFactor
		}
	}
	h.forwardAppEvent(ae)
}
func (h *Host) LocaleChanged() {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "locale_changed"})
}
func (h *Host) PowerEvent(ev string) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "power", Text: ev})
}
func (h *Host) NetworkChanged(st driver.NetworkStatus) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "network", Network: st})
}
func (h *Host) HotkeyPressed(id int) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "hotkey_pressed", Int: id})
}
func (h *Host) HotkeyBound(id int, keys string) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "hotkey_bound", Int: id, Text: keys})
}
func (h *Host) NotificationClicked(id string) {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "notification_clicked", Text: id})
}
func (h *Host) MemoryWarning() {
	h.forwardAppEvent(proto.AppEventMsg{Kind: "memory_warning"})
}

func (h *Host) QuitRequested() bool {
	if h.cfg.OnQuit != nil {
		h.cfg.OnQuit()
	}
	return true
}

func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	var id uint64
	for i := len("goroutine "); i < n; i++ {
		c := buf[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}
