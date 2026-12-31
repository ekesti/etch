//go:build windows && (amd64 || arm64)

package windows

import (
	"encoding/binary"
	"math"
	"math/bits"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"ekesti.dev/etch/internal/os/driver"
)

// The surface of a window that shows content Etch draws itself is a child
// window filling its client area, below the caption controls of a hidden
// title bar, as the webview's window is. Renderers draw into it with a
// swap chain, or the backend copies frames drawn in memory onto it.

const surfaceClass = "EtchSurface"

var (
	imm32 = systemDLL("imm32.dll")

	procSetCapture                   = user32.NewProc("SetCapture")
	procSetCursor                    = user32.NewProc("SetCursor")
	procBeginPaint                   = user32.NewProc("BeginPaint")
	procEndPaint                     = user32.NewProc("EndPaint")
	procRedrawWindow                 = user32.NewProc("RedrawWindow")
	procSystemParametersInfoW        = user32.NewProc("SystemParametersInfoW")
	procGetDoubleClickTime           = user32.NewProc("GetDoubleClickTime")
	procGetMessageTime               = user32.NewProc("GetMessageTime")
	procGetSystemMetrics             = user32.NewProc("GetSystemMetrics")
	procSetDIBitsToDevice            = gdi32.NewProc("SetDIBitsToDevice")
	procImmGetContext                = imm32.NewProc("ImmGetContext")
	procImmReleaseContext            = imm32.NewProc("ImmReleaseContext")
	procImmGetCompositionStrW        = imm32.NewProc("ImmGetCompositionStringW")
	procImmSetCompositionWnd         = imm32.NewProc("ImmSetCompositionWindow")
	procImmSetCompositionFontW       = imm32.NewProc("ImmSetCompositionFontW")
	procImmSetCandidateWindow        = imm32.NewProc("ImmSetCandidateWindow")
	procImmAssociateContextEx        = imm32.NewProc("ImmAssociateContextEx")
	procImmNotifyIME                 = imm32.NewProc("ImmNotifyIME")
	procImmGetVirtualKey             = imm32.NewProc("ImmGetVirtualKey")
	procGetCurrentInputMessageSource = user32.NewProc("GetCurrentInputMessageSource")
	procGetKeyboardLayout            = user32.NewProc("GetKeyboardLayout")
	procVkKeyScanExW                 = user32.NewProc("VkKeyScanExW")
	procMapVirtualKeyW               = user32.NewProc("MapVirtualKeyW")
	procToUnicode                    = user32.NewProc("ToUnicode")

	immGetContext = func(hwnd uintptr) uintptr {
		himc, _, _ := procImmGetContext.Call(hwnd)
		return himc
	}
	immReleaseContext = func(hwnd, himc uintptr) {
		procImmReleaseContext.Call(hwnd, himc)
	}
	immNotifyIME = func(himc, action, index, value uintptr) {
		procImmNotifyIME.Call(himc, action, index, value)
	}
	immAssociateContextEx = func(hwnd, himc, flags uintptr) {
		procImmAssociateContextEx.Call(hwnd, himc, flags)
	}
	immGetCompositionStr = func(himc, which uintptr, buf unsafe.Pointer, size uintptr) uintptr {
		r, _, _ := procImmGetCompositionStrW.Call(himc, which, uintptr(buf), size)
		return r
	}
	clearDeadKeyStateFn      = clearDeadKeyState
	surfaceClassRegistered   bool
	surfaceCursors           = map[driver.Cursor]uintptr{}
	surfaceWheelLines        = 0
	surfaceWheelLinesPage    = false
	surfaceWheelLinesQueried = false
	surfaceWheelChars        = 0
	surfaceWheelCharsPage    = false
	surfaceWheelCharsQueried = false
	altGrLayoutsMu           sync.Mutex
	altGrLayouts             = map[uintptr]bool{}
)

const (
	wmPaint                = 0x000F
	wmKillFocus            = 0x0008
	wmSetCursor            = 0x0020
	wmGetDlgCode           = 0x0087
	wmKeyDown              = 0x0100
	wmKeyUp                = 0x0101
	wmChar                 = 0x0102
	wmDeadChar             = 0x0103
	wmSysKeyDown           = 0x0104
	wmSysKeyUp             = 0x0105
	wmSysChar              = 0x0106
	wmSysDeadChar          = 0x0107
	wmImeStartComp         = 0x010D
	wmImeEndComp           = 0x010E
	wmImeComposition       = 0x010F
	wmMouseMove            = 0x0200
	wmLButtonDown          = 0x0201
	wmLButtonDblClk        = 0x0203
	wmRButtonDown          = 0x0204
	wmRButtonDblClk        = 0x0206
	wmMButtonDown          = 0x0207
	wmMButtonUp            = 0x0208
	wmMButtonDblClk        = 0x0209
	wmMouseWheel           = 0x020A
	wmMouseHWheel          = 0x020E
	wmXButtonDown          = 0x020B
	wmXButtonUp            = 0x020C
	wmXButtonDblClk        = 0x020D
	wmAppCommand           = 0x0319
	wmCaptureChanged       = 0x0215
	wmImeSetContext        = 0x0281
	wmImeChar              = 0x0286
	wmGetObject            = 0x003D
	dlgcWantAllKeys        = 0x0004
	dlgcWantChars          = 0x0080
	iscShowUICompWindow    = 0x80000000
	gcsCompStr             = 0x0008
	gcsCompAttr            = 0x0010
	gcsCursorPos           = 0x0080
	gcsResultStr           = 0x0800
	attrTargetConverted    = 0x01
	attrTargetNotConverted = 0x03
	cfsPoint               = 0x0002
	cfsForcePosition       = 0x0020
	cfsExclude             = 0x0080
	iaceDefault            = 0x0010
	niCompositionStr       = 0x0015
	cpsComplete            = 0x0001
	cpsCancel              = 0x0004
	rdwInvalidate          = 0x0001
	rdwUpdateNow           = 0x0100
	spiGetWheelScrollLns   = 0x0068
	spiGetWheelScrollChars = 0x006C
	wheelPageScroll        = 0xFFFFFFFF
	tmeLeaveFlag           = 0x0002
	vkLControl             = 0xA2
	vkRControl             = 0xA3
	vkLMenu                = 0xA4
	vkRMenu                = 0xA5
	mapvkVKToChar          = 2
	imdtMouse              = 0x00000002
	imdtTouchpad           = 0x00000010
)

type inputMessageSource struct {
	DeviceType uint32
	OriginID   uint32
}

type paintStruct struct {
	HDC       uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type compositionForm struct {
	Style uint32
	Pos   point
	Area  rect
}

type candidateForm struct {
	Index uint32
	Style uint32
	Pos   point
	Area  rect
}

type surface struct {
	clientComposition driver.InputComposition
	w                 *window
	hwnd              uintptr

	paintDC uintptr
	// now tells that a frame draws at once: one a resize draws, or one
	// FrameNow draws for a frame left to draw (platform.PacedSurface).
	now bool
	// resizing is true while WM_SIZE / WM_DPICHANGED is delivering SurfaceResize
	// immediately before drawNow(), suppressing redundant RequestFrame calls.
	resizing bool
	tracking bool
	buttons  int
	// pressure is the last WM_POINTER message's (mouseDevice).
	pressure         float64
	clicks           driver.ClickCounter
	pressClicks      [3]int // click count from PointerDown, echoed on matching PointerUp
	cursor           driver.Cursor
	high             uint16 // a high surrogate of WM_CHAR waiting for its pair
	ime              bool
	imePlaced        bool
	imeDPI           int
	imeCaret         driver.RectF
	caret            driver.RectF
	input            driver.TextInputState
	inSetTextInput   bool
	pendingTextInput *driver.TextInputState

	// pointerAt is where on the screen the last WM_POINTER message's
	// pointer was, in pixels (pointerMessage).
	pointerAt point
	// touch follows the fingers on the surface (fingerMessage).
	touch driver.TouchGesture
	// canceledUp tells that the system took the press of the pen or the
	// finger (cancelPress): the mouse button's release that follows is
	// its, and goes nowhere.
	canceledUp bool
	// ateUp is the mouse button release of an activation press
	// WM_MOUSEACTIVATE ate (MA_ACTIVATEANDEAT), which goes nowhere.
	ateUp uint32

	// keyTaken tells that the content took the key down, whose
	// WM_SYSCHAR then opens no menu. keyHandled tells that KeyPressed
	// returned OutcomeHandled so WM_CHAR suppresses TextInput.
	keyTaken   bool
	keyHandled bool
	// menuRan tells that the key down ran a menu item (menuShortcut): its
	// character goes nowhere.
	menuRan bool
	// altGr tracks a Windows AltGr chord (synthetic VK_LCONTROL paired with VK_RMENU).
	altGr bool
	// deadKey tracks an active dead-key preedit started by WM_DEADCHAR/WM_SYSDEADCHAR.
	deadKey bool
	// held are the keys the content got pressed and not yet released,
	// whose releases a menu's loop or an input method may take (liftKeys).
	held           driver.HeldKeys
	cachedMods     driver.Modifiers
	cachedModsInit bool

	reconvert       *[2]int // the runes a reconversion replaces
	dropTarget      uintptr // IDropTarget
	access          *uiaTree
	accessOn        bool
	accessDead      bool
	accessLastQuery atomic.Int64
	accessTimer     *time.Timer
	accessTimerGen  uint64
	accessNow       func() time.Time
	dragSource      *oleDragSource

	// comp shows the frames drawn in memory in a window without a
	// redirection bitmap, where GDI cannot (compositor.go); nil while none
	// shows.
	comp    *compositor
	overlay *winOverlayHost

	// Embedded under-surface native views hosted via a non-topmost
	// DirectComposition target (embed.go).
	embed             *embedLayer
	embeddedViews     []*embeddedView
	embedPlaced       []driver.ViewPlacement
	embedCoversBuf    []driver.RectF
	embedPlacedInit   bool
	embedPlacedDPI    int
	embedPlacedVis    bool
	embedStacked      []*embeddedView
	embedShownScratch []*embeddedView
	embedHover        *embeddedView
	embedCapture      *embeddedView
	embedNeedsRecover bool
	// gdiFailed tells that SetDIBitsToDevice refused a frame, which was
	// logged once.
	gdiFailed bool
	// pixels tells that the frames are drawn in memory and copied onto the
	// window's own pixels with GDI (PresentPixels), rather than presented
	// by a GPU renderer's swap chain.
	pixels           bool
	presentedInPaint bool
	lastPix          []byte
	lastStride       int
	lastW            int
	lastH            int
	// cachedDPI caches GetDpiForWindow across input events; 0 falls back
	// to dpiOf(s.w.hwnd). Atomic because UIA COM callbacks read it off-thread.
	cachedDPI atomic.Int32
	// cachedRefresh caches the monitor refresh rate in Hz so RefreshRate()
	// avoids calling EnumDisplaySettingsW on every frame. Invalidated when
	// the monitor handle, DPI, or display configuration changes.
	cachedRefresh      float64
	cachedRefreshMon   uintptr
	cachedRefreshDPI   int
	cachedRefreshGen   uint64
	cachedRefreshValid bool
	residency          driver.ResidencyTier
	wantOpaque         bool
	opaque, opaqueSet  bool
	immediateReq       bool
	// drawn tells that the content's first frame reached the surface
	// (FirstFrame), and cloaked that DWM keeps the window out of sight
	// until a frame shows in it (cloak). hiddenFrame tells that the first
	// frame of a window hidden, which no WM_PAINT asks for, is posted
	// (drawHidden). revealing tells that the window, cloaked, waits for
	// DWM to compose the first frame that showed in it (reveal).
	drawn, cloaked, hiddenFrame, revealing bool

	// bg is the content's background (SetBackground), and bgBrush a brush
	// of it while it is opaque, which fills what the window shows beyond
	// the surface as it grows (fillUncovered), and the window's own pixels
	// under the surface, which show as it shrinks (fillUnder).
	bg      driver.Color
	bgBrush uintptr

	scrolling     bool
	scrollLastX   float64
	scrollLastY   float64
	scrollButtons uint8
	scrollMods    driver.Modifiers

	idleTimerFn func()
}

var _ driver.IdleTimerHost = (*surface)(nil)

func registerSurfaceClass() {
	if surfaceClassRegistered {
		return
	}
	surfaceClassRegistered = true
	wc := wndClassEx{
		WndProc:   wndProcCallback,
		Instance:  instance(),
		ClassName: u16(surfaceClass),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
}

func newSurface(w *window) *surface {
	registerSurfaceClass()
	s := &surface{w: w}
	s.cachedDPI.Store(int32(dpiOf(w.hwnd)))
	s.hwnd = createWindow(0, surfaceClass, "", wsChild|wsVisible|wsClipSiblings, 0, 0, 0, 0, w.hwnd)
	if s.hwnd == 0 {
		return nil
	}
	w.b.surfaces[s.hwnd] = s
	s.cloak()
	// Input methods only come to text inputs.
	procImmAssociateContextEx.Call(s.hwnd, 0, 0)
	s.acceptFileDrops()
	s.fit()
	return s
}

// fit makes the surface fill the client area of its window.
func (s *surface) fit() {
	var r rect
	procGetClientRect.Call(s.w.hwnd, uintptr(unsafe.Pointer(&r)))
	procSetWindowPos.Call(s.hwnd, 0, 0, 0, uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoZOrder|swpNoActivate)
	s.syncOverlayGeometry()
}

func (s *surface) dpi() int {
	if dpi := int(s.cachedDPI.Load()); dpi > 0 {
		return dpi
	}
	if s.w == nil || s.w.hwnd == 0 {
		return 96
	}
	return dpiOf(s.w.hwnd)
}

func (s *surface) toDIP(v int32) float64 { return float64(v) * 96 / float64(s.dpi()) }

// Native returns the surface's window, which a GPU renderer is about to
// draw into: in a window without a redirection bitmap, it composes the
// window from then on, and the frames drawn in memory let go of it.
func (s *surface) Native() driver.SurfaceNative {
	s.freeComp()
	s.pixels = false
	s.lastPix = nil
	s.lastStride, s.lastW, s.lastH = 0, 0, 0
	return driver.SurfaceNative{HWND: s.hwnd, Composed: s.viaComposition()}
}

// viaComposition reports whether the frames show through DirectComposition,
// in a window without a redirection bitmap or one hosting embedded views.
func (s *surface) viaComposition() bool { return s.w != nil && (s.w.noRedirect || s.embed != nil) }

// ShowsMaterial reports whether the window shows its material behind the
// content: it has one, no redirection bitmap to cover it, and DWM draws
// materials. A flyout has no redirection bitmap before Windows 11 22H2 as
// well, to show what is behind it, but no material there.
func (s *surface) ShowsMaterial() bool {
	return s.w != nil && s.w.noRedirect && s.w.vibrancy != "" && systemBackdrops()
}

// InLiveResize reports whether the surface's window is actively resizing inside
// Windows's modal move/resize loop (WM_SIZING/WM_SIZE between WM_ENTERSIZEMOVE
// and WM_EXITSIZEMOVE), excluding pure titlebar moves.
func (s *surface) InLiveResize() bool {
	return s != nil && s.w != nil && s.w.liveResizing
}

func (s *surface) freeComp() {
	if s.comp != nil {
		s.comp.free()
		s.comp = nil
	}
}

func (s *surface) Size() (float64, float64, float64) {
	var r rect
	procGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&r)))
	return s.toDIP(r.Right - r.Left), s.toDIP(r.Bottom - r.Top), float64(s.dpi()) / 96
}

func (s *surface) Caps() driver.HostCaps {
	caps := driver.CapRefreshWait | driver.CapImmediateFrames
	if s.viaComposition() {
		caps |= driver.CapDirectComposition
	}
	if s.ShowsMaterial() {
		caps |= driver.CapVibrancy
	}
	if s.supportsEmbeddedViews() {
		caps |= driver.CapEmbeddedViews
	}
	return caps
}

func (s *surface) WideGamut() bool { return false }

func (s *surface) RequestFrame(urgency driver.FrameUrgency) {
	if s.resizing {
		return
	}
	if urgency == driver.FrameImmediate {
		s.immediateReq = true
	}
	procInvalidateRectW.Call(s.hwnd, 0, 0)
	if !s.hiddenFrame && s.unpainted() {
		s.hiddenFrame = true
		s.w.b.post(s.drawHidden)
	}
}

func (s *surface) SetFrameRate(float64) {}

func (s *surface) SetResidency(tier driver.ResidencyTier) {
	s.residency = tier
	switch tier {
	case driver.ResidencyTier1B, driver.ResidencyHidden, driver.ResidencyLowMemory:
		if s.comp != nil {
			s.freeComp()
		}
	}
}

func (s *surface) SetOpaque(opaque bool) {
	s.wantOpaque = opaque
	s.syncOpacity()
}

func (s *surface) syncOpacity() {
	if !s.opaqueSet && !s.wantOpaque && s.ShowsMaterial() {
		return
	}
	effective := s.wantOpaque && !s.ShowsMaterial()
	if s.opaqueSet && s.opaque == effective {
		return
	}
	s.opaque = effective
	s.opaqueSet = true
}

// dwmTimingInfo mirrors Windows DWM_TIMING_INFO (#pragma pack(1), 292 bytes).
type dwmTimingInfo [292]byte

var qpcFrequency = sync.OnceValue(func() uint64 {
	var freq uint64
	if r, _, _ := procQueryPerformanceFrequency.Call(uintptr(unsafe.Pointer(&freq))); r != 0 {
		return freq
	}
	return 0
})

func qpcToDuration(ticks, freq uint64) time.Duration {
	if ticks == 0 || freq == 0 {
		return 0
	}
	hi, lo := bits.Mul64(ticks, uint64(time.Second))
	q, _ := bits.Div64(hi, lo, freq)
	return time.Duration(q)
}

func computeDWMTargetPresent(nowTS time.Duration, nowQPC, qpcFreq, qpcCompose, qpcPeriod uint64) (targetPresent, refreshPeriod time.Duration) {
	if qpcFreq == 0 {
		return 0, 0
	}
	refreshPeriod = qpcToDuration(qpcPeriod, qpcFreq)
	var deltaTicks uint64
	switch {
	case qpcCompose > nowQPC:
		deltaTicks = qpcCompose - nowQPC
	case qpcPeriod > 0:
		steps := (nowQPC-qpcCompose)/qpcPeriod + 1
		nextQPC := qpcCompose + steps*qpcPeriod
		deltaTicks = nextQPC - nowQPC
	default:
		return 0, refreshPeriod
	}
	return nowTS + qpcToDuration(deltaTicks, qpcFreq), refreshPeriod
}

func queryDWMFrameTiming(nowTS time.Duration) (targetPresent, refreshPeriod time.Duration) {
	if !has(procDwmGetCompositionTimingInfo) {
		return 0, 0
	}
	freq := qpcFrequency()
	if freq == 0 {
		return 0, 0
	}
	var ti dwmTimingInfo
	binary.LittleEndian.PutUint32(ti[0:4], uint32(len(ti)))
	hr, _, _ := procDwmGetCompositionTimingInfo.Call(0, uintptr(unsafe.Pointer(&ti[0])))
	if failed(hr) {
		return 0, 0
	}
	var nowQPC uint64
	if r, _, _ := procQueryPerformanceCounter.Call(uintptr(unsafe.Pointer(&nowQPC))); r == 0 || nowQPC == 0 {
		return 0, 0
	}
	qpcPeriod := binary.LittleEndian.Uint64(ti[12:20])
	qpcCompose := binary.LittleEndian.Uint64(ti[48:56])
	return computeDWMTargetPresent(nowTS, nowQPC, freq, qpcCompose, qpcPeriod)
}

func (s *surface) frameEvent(paced bool) driver.SurfaceEvent {
	nowTS := driver.MonotonicNow()
	ev := driver.SurfaceEvent{
		Kind:      driver.SurfaceFrame,
		Paced:     paced,
		Timestamp: nowTS,
	}
	if hz := s.RefreshRate(); hz > 0 && !math.IsInf(hz, 0) {
		ev.RefreshPeriod = time.Duration(float64(time.Second) / hz)
	}
	if s.hwnd != 0 {
		if tp, rp := queryDWMFrameTiming(nowTS); tp > 0 {
			ev.TargetPresent = tp
			if ev.RefreshPeriod == 0 && rp > 0 {
				ev.RefreshPeriod = rp
			}
		}
	}
	return ev
}

// unpainted reports whether no WM_PAINT draws the window's next frame: a
// window minimized gets none, nor does one hidden before its first frame.
func (s *surface) unpainted() bool {
	return s.Occluded() || !s.drawn && !s.w.IsVisible()
}

// The window of native UI is cloaked, which keeps it out of sight though
// it is visible to Windows, from its creation until a frame of its content
// shows in it: shown before, it would show what it holds until then,
// white, for as long as the GPU renderer takes to start and the first
// frame to draw (#905). Windows sends a cloaked window WM_PAINT as any
// visible one, whose frame then shows it (reveal). A window made hidden
// gets no WM_PAINT: its first frame draws all the same (drawHidden), which
// makes it ready to show (OnReadyToShow) and shows as the window does,
// from the swap chain. Should no frame show in a window shown, it shows
// once timerUncloak fires, uncloakAfter later, which needs the main thread
// to be idle meanwhile: drawing a frame never lets it fire.
const (
	dwmwaCloak         = 13 // DWMWA_CLOAK
	timerUncloak       = 3  // the surface's timer that shows a window still cloaked
	timerScrollEnd     = 7  // ends a precision touchpad scroll gesture after idle
	timerIdleResidency = 9  // one-shot surface idle residency timer on the Win32 loop
	scrollEndDelay     = 120 * time.Millisecond
)

var uncloakAfter = time.Second

// cloak keeps the window out of sight until uncloak.
func (s *surface) cloak() {
	on := int32(1)
	hr, _, _ := procDwmSetWindowAttribute.Call(s.w.hwnd, dwmwaCloak, uintptr(unsafe.Pointer(&on)), unsafe.Sizeof(on))
	s.cloaked = hr == 0
}

// uncloak shows the window, as Windows shows it.
func (s *surface) uncloak() {
	if !s.cloaked {
		return
	}
	off := int32(0)
	hr, _, _ := procDwmSetWindowAttribute.Call(s.w.hwnd, dwmwaCloak, uintptr(unsafe.Pointer(&off)), unsafe.Sizeof(off))
	if !failed(hr) {
		s.cloaked = false
		procKillTimer.Call(s.hwnd, timerUncloak)
	}
}

// showing tells that Windows is about to show the window: while it is
// cloaked, the timer that shows it should no frame show in it starts.
func (s *surface) showing() {
	if s.cloaked {
		procSetTimer.Call(s.hwnd, timerUncloak, uintptr(uncloakAfter/time.Millisecond), 0)
	}
}

// reveal shows the window, cloaked until a frame of the content showed in
// it, after the WM_PAINT that drew one, or, for a window that drew its
// first frame while hidden, the first since it is visible. Should DWM show
// the window a refresh before the frame presented, it shows the window's
// own pixels under the surface, which hold the content's background
// (fillUnder): drawn nowhere while the window was hidden, they are drawn
// now. A window whose frames show through DirectComposition has no such
// pixels: there DWM would show nothing, black, for a refresh or more, as
// the frame reaches it after the window (#1591), so it stays cloaked until
// DWM composed what was presented (awaitComposition), waited for on
// another goroutine, as DwmFlush may wait on the main thread until
// something else on the screen changes.
func (s *surface) reveal() {
	if !s.viaComposition() {
		s.fillUnder()
		procGdiFlush.Call()
		s.uncloak()
		return
	}
	if s.revealing {
		return
	}
	s.revealing = true
	b, wait := s.w.b, awaitComposition
	go func() {
		wait()
		b.post(s.revealComposed)
	}()
}

// revealComposed shows the window once DWM composed its first frame
// (reveal), unless it closed meanwhile, or showed already (timerUncloak).
func (s *surface) revealComposed() {
	s.revealing = false
	if s.w.closed || s.w.b.surfaces[s.hwnd] != s {
		return
	}
	s.uncloak()
}

// revealLeast and revealMost bound awaitComposition's wait: DwmFlush may
// return at once when DWM has nothing to compose, and wait until something
// else on the screen changes when it composed the window's frame already.
// Four refreshes at 60 Hz leave a first frame heavy for the GPU the time
// to show.
const (
	revealLeast = time.Second / 120
	revealMost  = 4 * time.Second / 60
)

// awaitComposition returns once DWM composed what was presented until it
// was called (DwmFlush), within revealLeast and revealMost. It is called
// off the main thread; tests replace it.
var awaitComposition = func() {
	start := time.Now()
	done := make(chan struct{})
	go func() {
		procDwmFlush.Call()
		close(done)
	}()
	timer := time.NewTimer(revealMost)
	select {
	case <-done:
	case <-timer.C:
	}
	timer.Stop()
	if d := revealLeast - time.Since(start); d > 0 {
		time.Sleep(d)
	}
}

// FirstFrame tells that the content's first frame reached the surface.
func (s *surface) FirstFrame() { s.drawn = true }

var (
	_ driver.RenderHost = (*surface)(nil)
	_ driver.Surface    = (*surface)(nil)
)

// drawHidden draws a frame no WM_PAINT asks for. The content's first frame
// in a window hidden makes it ready to show, and shows from the swap chain
// as the window shows. A frame in a window minimized builds the content as
// it hides, so a view sees that it hides at once, not once it shows again.
// A window shown or restored since gets WM_PAINT.
func (s *surface) drawHidden() {
	s.hiddenFrame = false
	if s.w.closed || s.w.b.surfaces[s.hwnd] != s || !s.unpainted() {
		return
	}
	s.send(s.frameEvent(false))
}

// FrameNow draws a frame at once, for one the content left to draw until
// the swap chain had room for it.
func (s *surface) FrameNow() {
	if !s.w.closed {
		s.drawNow()
	}
}

// sendResizeAndDraw notifies content of a resize and draws the replacement
// frame synchronously without letting SurfaceResize schedule a redundant
// deferred WM_PAINT.
func (s *surface) sendResizeAndDraw() {
	prev := s.resizing
	s.resizing = true
	s.send(driver.SurfaceEvent{Kind: driver.SurfaceResize})
	s.resizing = prev
	s.drawNow()
}

// drawNow draws a frame at once, in WM_PAINT.
func (s *surface) drawNow() {
	now := s.now
	s.now = true
	procRedrawWindow.Call(s.hwnd, 0, 0, rdwInvalidate|rdwUpdateNow)
	s.now = now
}

// Occluded reports whether nothing of the window shows on screen: while it
// is minimized or hidden.
func (s *surface) Occluded() bool { return s.w.state == sizeMinimized || !s.w.IsVisible() }

// RefreshRate returns the refresh rate of the monitor showing the window,
// in its current display mode.
func (s *surface) RefreshRate() float64 {
	if s.w == nil || s.w.hwnd == 0 {
		return s.cachedRefresh
	}
	mon := s.w.monitor()
	dpi := s.dpi()
	gen := screenSpaceGen
	if s.cachedRefreshValid && s.cachedRefreshMon == mon && s.cachedRefreshDPI == dpi && s.cachedRefreshGen == gen {
		return s.cachedRefresh
	}
	mi := monitorInfo(mon)
	var dm devMode
	dm.Size = uint16(unsafe.Sizeof(dm))
	if ok, _, _ := procEnumDisplaySettingsW.Call(uintptr(unsafe.Pointer(&mi.Device[0])), enumCurrentSettings, uintptr(unsafe.Pointer(&dm))); ok == 0 {
		s.cachedRefresh = 0
		s.cachedRefreshMon = mon
		s.cachedRefreshDPI = dpi
		s.cachedRefreshGen = gen
		s.cachedRefreshValid = true
		return 0
	}
	if dm.DisplayFrequency <= 1 {
		s.cachedRefresh = 0
		s.cachedRefreshMon = mon
		s.cachedRefreshDPI = dpi
		s.cachedRefreshGen = gen
		s.cachedRefreshValid = true
		return 0 // the hardware's default rate, unknown
	}
	s.cachedRefresh = float64(dm.DisplayFrequency)
	s.cachedRefreshMon = mon
	s.cachedRefreshDPI = dpi
	s.cachedRefreshGen = gen
	s.cachedRefreshValid = true
	return s.cachedRefresh
}

// SetBackground keeps a brush of the content's background, for the window
// to show where it grew before the surface's frame of its new size shows.
func (s *surface) SetBackground(c driver.Color) {
	if c == s.bg {
		return
	}
	s.bg = c
	if s.bgBrush != 0 {
		procDeleteObject.Call(s.bgBrush)
		s.bgBrush = 0
	}
	if c.A == 255 {
		s.bgBrush, _, _ = procCreateSolidBrush.Call(uintptr(c.R) | uintptr(c.G)<<8 | uintptr(c.B)<<16)
		s.fillUnder()
	}
}

// effectiveBgBrush returns the surface's own opaque background brush, falling
// back to the parent window's background brush so resizing never reveals
// unpainted black bits before SetBackground is called.
func (s *surface) effectiveBgBrush() uintptr {
	if s == nil {
		return 0
	}
	if s.bgBrush != 0 {
		return s.bgBrush
	}
	if s.w != nil {
		return s.w.bgBrush
	}
	return 0
}

// fillUncovered paints the part of the window's client area that the
// surface does not cover yet, as the window has just grown, with the
// content's background. Windows resizes the window, and DWM may show it at
// its new size, before WM_SIZE fits the surface to it and the surface
// presents the frame of that size: until then, DWM would show what the
// window's redirection bitmap holds there, black, as the window paints no
// background of its own. Only that part is painted, before the frame of
// the new size: under the surface, the swap chain shows over what GDI
// draws, and the frame is not slowed (fillUnder paints there after it).
func (s *surface) fillUncovered() {
	brush := s.effectiveBgBrush()
	if brush == 0 || s.w == nil || s.w.noRedirect || s.w.vibrancy != "" {
		// A window without a redirection bitmap shows nothing GDI draws:
		// its material shows there, not black.
		return
	}
	var c, sr rect
	procGetClientRect.Call(s.w.hwnd, uintptr(unsafe.Pointer(&c)))
	procGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&sr))) // the surface is at the client area's origin
	if sr.Right >= c.Right && sr.Bottom >= c.Bottom {
		return // the window did not grow
	}
	dc, _, _ := procGetDC.Call(s.w.hwnd)
	if dc == 0 {
		return
	}
	procExcludeClipRect.Call(dc, 0, 0, uintptr(sr.Right), uintptr(sr.Bottom))
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&c)), brush)
	procReleaseDC.Call(s.w.hwnd, dc)
	procGdiFlush.Call()
}

// fillUnder paints the window's whole client area with the content's
// background, under the surface too, once the surface took the window's
// size, and when the background changes. As the window shrinks, WM_SIZE
// fits the surface to the new size, and the surface presents the frame of
// that size, within the window's SetWindowPos, before DWM takes the
// window's new size: for a refresh, DWM shows the window at its last size
// around the smaller surface, and there what the window's redirection
// bitmap holds where the surface was. Nothing painted it there, as the
// swap chain covered it, so it showed black, as an L along the surface's
// new right and bottom edges but where an earlier size had left the
// background. Painting it at each size keeps the background there for the
// next shrink; the swap chain shows over it meanwhile. Frames copied onto
// the window with GDI are in those pixels, which keep the last one where
// the window shrinks: they are left as they are, as in a window without a
// redirection bitmap, or one composing its frames, where GDI shows nothing.
func (s *surface) fillUnder() {
	brush := s.effectiveBgBrush()
	if brush == 0 || s.pixels || s.viaComposition() || (s.w != nil && s.w.vibrancy != "") {
		return
	}
	var c rect
	procGetClientRect.Call(s.w.hwnd, uintptr(unsafe.Pointer(&c)))
	// A DC of the window's client area that does not leave out its child
	// windows, as GetDC does for a window with WS_CLIPCHILDREN.
	const dcxCache = 0x2
	dc, _, _ := procGetDCEx.Call(s.w.hwnd, 0, dcxCache)
	if dc == 0 {
		return
	}
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&c)), brush)
	procReleaseDC.Call(s.w.hwnd, dc)
	procGdiFlush.Call()
}

func (s *surface) PresentPixels(pix []byte, stride, width, height int) {
	if width <= 0 || height <= 0 || stride < width*4 || len(pix) < stride*(height-1)+width*4 {
		return
	}
	if s.viaComposition() {
		// GDI draws nothing in a window without a redirection bitmap, and
		// would draw under the web views: the frame shows through
		// DirectComposition, with its alpha.
		if s.comp == nil {
			s.comp = newCompositor(s.w.b, s.hwnd)
		}
		s.comp.showBytes(pix, stride, int32(width), int32(height))
		return
	}
	s.pixels = true
	s.presentedInPaint = true
	need := stride * height
	if len(pix) >= need {
		if cap(s.lastPix) < need {
			s.lastPix = make([]byte, need)
		} else {
			s.lastPix = s.lastPix[:need]
		}
		copy(s.lastPix, pix[:need])
		s.lastStride, s.lastW, s.lastH = stride, width, height
	}
	s.blitGDI(pix, stride, width, height)
}

func (s *surface) blitGDI(pix []byte, stride, width, height int) {
	if width <= 0 || height <= 0 || stride < width*4 || len(pix) < stride*(height-1)+width*4 {
		return
	}
	dc := s.paintDC
	if dc == 0 {
		dc, _, _ = procGetDC.Call(s.hwnd)
		if dc == 0 {
			return
		}
		defer procReleaseDC.Call(s.hwnd, dc)
	}
	bi := bitmapInfoHeader{Width: int32(stride / 4), Height: -int32(height), Planes: 1, BitCount: 32}
	bi.Size = uint32(unsafe.Sizeof(bi))
	lines, _, _ := procSetDIBitsToDevice.Call(dc, 0, 0, uintptr(width), uintptr(height), 0, 0, 0, uintptr(height),
		uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi)), 0)
	if lines == 0 && !s.gdiFailed {
		s.gdiFailed = true
		log.Error("SetDIBitsToDevice drew no lines; the frame is blank", "width", width, "height", height)
	}
}

// cursorOwnedBySurface reports whether s should immediately apply SetCursor:
// true while s holds mouse capture, or while the cursor lies inside s's client
// rect and WindowFromPoint resolves to s.hwnd (or its DComp overlay child).
func cursorOwnedBySurface(hwnd, captured, overlayHwnd, underPoint uintptr, inClient bool) bool {
	if hwnd == 0 {
		return false
	}
	if captured == hwnd {
		return true
	}
	if !inClient {
		return false
	}
	return underPoint == hwnd || (overlayHwnd != 0 && underPoint == overlayHwnd)
}

func (s *surface) SetCursor(c driver.Cursor) {
	s.cursor = c
	captured, _, _ := procGetCapture.Call()
	var screenPt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&screenPt)))
	underPoint, _, _ := procWindowFromPoint.Call(uintptr(uint32(screenPt.X)) | uintptr(uint32(screenPt.Y))<<32)
	clientPt := screenPt
	procScreenToClient.Call(s.hwnd, uintptr(unsafe.Pointer(&clientPt)))
	var r rect
	procGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&r)))
	inClient := clientPt.X >= r.Left && clientPt.Y >= r.Top && clientPt.X < r.Right && clientPt.Y < r.Bottom
	var overlayHwnd uintptr
	if s.overlay != nil {
		overlayHwnd = s.overlay.hwnd
	}
	if cursorOwnedBySurface(s.hwnd, captured, overlayHwnd, underPoint, inClient) && !s.embedCursorActive() {
		procSetCursor.Call(cursorHandle(c))
	}
}

func cursorHandle(c driver.Cursor) uintptr {
	if h, ok := surfaceCursors[c]; ok {
		return h
	}
	if c == driver.CursorNone {
		surfaceCursors[c] = 0 // SetCursor(NULL) hides it
		return 0
	}
	if h := drawnCursor(c); h != 0 {
		surfaceCursors[c] = h
		return h
	}
	h, _, _ := procLoadCursorW.Call(0, cursorResourceID(c))
	surfaceCursors[c] = h
	return h
}

func cursorResourceID(c driver.Cursor) uintptr {
	switch c {
	case driver.CursorPointer, driver.CursorGrab:
		return 32649
	case driver.CursorText, driver.CursorVerticalText:
		return 32513
	case driver.CursorMove, driver.CursorGrabbing, driver.CursorAllScroll:
		return 32646 // IDC_SIZEALL
	case driver.CursorResizeEW, driver.CursorResizeE, driver.CursorResizeW, driver.CursorResizeColumn:
		return 32644
	case driver.CursorResizeNS, driver.CursorResizeN, driver.CursorResizeS, driver.CursorResizeRow:
		return 32645
	case driver.CursorResizeNWSE:
		return 32642
	case driver.CursorResizeNESW:
		return 32643
	case driver.CursorNotAllowed, driver.CursorNoDrop:
		return 32648 // IDC_NO
	case driver.CursorCrosshair:
		return 32515
	case driver.CursorProgress:
		return 32650 // IDC_APPSTARTING
	case driver.CursorWait:
		return 32514 // IDC_WAIT
	case driver.CursorHelp:
		return 32651 // IDC_HELP
	default:
		return 32512
	}
}

func (s *surface) SetTextInput(t driver.TextInputState) {
	// Without input methods, the window has no input context: keys type
	// the layout's characters, as WM_CHAR, as winit's do.
	if s.inSetTextInput {
		next := t
		s.pendingTextInput = &next
		return
	}
	s.inSetTextInput = true
	defer func() {
		s.inSetTextInput = false
		s.pendingTextInput = nil
	}()
	for {
		s.applyTextInput(t)
		if s.pendingTextInput == nil {
			return
		}
		t = *s.pendingTextInput
		s.pendingTextInput = nil
	}
}

func (s *surface) applyTextInput(t driver.TextInputState) {
	prev := s.input
	active, caret := t.Active && !t.NoInputMethod, t.Caret
	switching := prev.Active && (!t.Active || prev.Client != t.Client || prev.Purpose != t.Purpose || (t.NoInputMethod && !prev.NoInputMethod))
	if switching || (s.ime && !active) {
		s.imePlaced = false
		s.reconvert = nil
		// Cancel any active IMM composition BEFORE overwriting s.input so any
		// synchronous WM_IME_COMPOSITION / WM_IME_ENDCOMPOSITION targets prev,
		// matching Darwin/Linux cancel-on-blur parity.
		if s.ime && s.hwnd != 0 {
			if himc := immGetContext(s.hwnd); himc != 0 {
				immNotifyIME(himc, niCompositionStr, cpsCancel, 0)
				immReleaseContext(s.hwnd, himc)
			}
		}
		if s.deadKey {
			clearDeadKeyStateFn()
			s.clearDeadKeyPreedit()
		}
		if prev.Client != nil {
			s.clientComposition.Cancel(prev.Client)
		} else {
			s.clientComposition.Reset()
		}
	}
	s.input = t
	if active != s.ime {
		s.ime = active
		if s.hwnd != 0 {
			if active {
				immAssociateContextEx(s.hwnd, 0, iaceDefault)
			} else {
				s.imePlaced = false
				s.reconvert = nil
				immAssociateContextEx(s.hwnd, 0, 0)
			}
		}
	}
	s.caret = caret
	if active && s.hwnd != 0 {
		if dpi := s.dpi(); !s.imePlaced || s.imeCaret != caret || s.imeDPI != dpi {
			s.placeIME()
		}
	}
}

// placeIME puts the input method's composition and candidate windows at
// the caret.
func (s *surface) placeIME() {
	himc, _, _ := procImmGetContext.Call(s.hwnd)
	if himc == 0 {
		return
	}
	defer procImmReleaseContext.Call(s.hwnd, himc)
	dpi := s.dpi()
	scale := float64(dpi) / 96.0
	x := int32(math.Round(s.caret.X * scale))
	y := int32(math.Round(s.caret.Y * scale))
	w := max(int32(math.Round(s.caret.W*scale)), 1)
	h := max(int32(math.Round(s.caret.H*scale)), 1)
	cf := compositionForm{Style: cfsForcePosition, Pos: point{x, y}}
	procImmSetCompositionWnd.Call(himc, uintptr(unsafe.Pointer(&cf)))
	cand := candidateForm{Style: cfsExclude, Pos: point{x, y + h}, Area: rect{x, y, x + w, y + h}}
	procImmSetCandidateWindow.Call(himc, uintptr(unsafe.Pointer(&cand)))
	lf := logFont{Height: -h}
	procImmSetCompositionFontW.Call(himc, uintptr(unsafe.Pointer(&lf)))
	s.imePlaced, s.imeCaret, s.imeDPI = true, s.caret, dpi
}

func (s *surface) send(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.PointerDown || ev.Kind == driver.SurfaceBlur {
		s.clientComposition.Reset()
	}
	if !s.held.Track(ev) {
		return driver.OutcomeIgnored
	}
	if s.w.closed {
		return driver.OutcomeIgnored
	}
	if ev.Timestamp == 0 {
		ev.Timestamp = driver.MonotonicNow()
	}
	return s.w.h.SurfaceEvent(ev)
}

// liftKeys lets go of the keys held, as a menu's loop takes the keyboard,
// and their releases with it: Alt and a letter opening a menu of the bar,
// Alt and Space the window's menu, F10 or Alt the bar. The window keeps
// the focus meanwhile, so no WM_KILLFOCUS lets go of them.
func (s *surface) liftKeys() { s.held.LiftAll(s.refreshMods(), s.send) }

func (s *surface) refreshMods() driver.Modifiers {
	s.cachedMods = modsFor(s.altGr)
	s.cachedModsInit = true
	return s.cachedMods
}

func (s *surface) currentMods() driver.Modifiers {
	if !s.cachedModsInit {
		return s.refreshMods()
	}
	return s.cachedMods
}

func (s *surface) currentModsWithMK(wp uintptr) driver.Modifiers {
	if !s.cachedModsInit {
		return s.refreshMods()
	}
	mk := loword(wp)
	if (mk&0x0004 != 0) != (s.cachedMods&driver.ModShift != 0) ||
		(mk&0x0008 != 0) != (s.cachedMods&driver.ModCtrl != 0) {
		return s.refreshMods()
	}
	return s.cachedMods
}

// modifierKey is whether the virtual key vk is Shift, Ctrl, Alt or a Windows key.
func modifierKey(vk uintptr) bool {
	switch vk {
	case vkShift, vkControl, vkMenu, vkLWin, vkRWin, 0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5:
		return true
	}
	return false
}

// imeComposing reports whether the window's input method currently holds a
// non-empty composition string.
func (s *surface) imeComposing(hwnd uintptr) bool {
	himc, _, _ := procImmGetContext.Call(hwnd)
	if himc == 0 {
		return false
	}
	defer procImmReleaseContext.Call(hwnd, himc)
	n, _, _ := procImmGetCompositionStrW.Call(himc, gcsCompStr, 0, 0)
	return int32(n) > 0
}

// resolveShortcutVK recovers the original virtual key behind VK_PROCESSKEY
// when a multi-modifier shortcut chord (Ctrl+Alt or Super) is pressed outside
// an active IME composition, so CJK input methods do not mask app/editor
// shortcuts such as Ctrl+Alt+1..3 while single-modifier IME hotkeys
// (Ctrl+Space, Ctrl+., Alt+~) and all composition keys stay with the IME.
func resolveShortcutVK(vk uintptr, modifiers driver.Modifiers, composing bool, realVK func() uintptr) uintptr {
	const ctrlAlt = driver.ModCtrl | driver.ModAlt
	isChord := modifiers&ctrlAlt == ctrlAlt || modifiers&driver.ModSuper != 0
	if vk != vkProcessKey || composing || !isChord {
		return vk
	}
	if realVK == nil {
		return vk
	}
	r := realVK()
	if r == 0 || r == vkProcessKey || modifierKey(r) {
		return vk
	}
	return r
}

// layoutHasAltGr reports whether the active keyboard layout defines AltGr
// (Ctrl+Alt) character mappings, cached per HKL.
func layoutHasAltGr() bool {
	hkl, _, _ := procGetKeyboardLayout.Call(0)
	if hkl == 0 {
		return false
	}
	altGrLayoutsMu.Lock()
	has, ok := altGrLayouts[hkl]
	altGrLayoutsMu.Unlock()
	if ok {
		return has
	}
	const probe = "@€[]{}|\\~^`µ²³£¤§¡¿áéíóúñäöüßłćęńśźż"
	for _, r := range probe {
		res, _, _ := procVkKeyScanExW.Call(uintptr(r), hkl)
		if int16(res) != -1 && (res>>8)&6 == 6 {
			has = true
			break
		}
	}
	altGrLayoutsMu.Lock()
	altGrLayouts[hkl] = has
	altGrLayoutsMu.Unlock()
	return has
}

// isAltGrDown reports whether the current Ctrl+Alt state is an international
// AltGr chord rather than an explicit Ctrl+Alt shortcut.
func isAltGrDown(surfaceAltGr bool) bool {
	down := func(vk uintptr) bool {
		r, _, _ := procGetKeyState.Call(vk)
		return int16(r) < 0
	}
	return down(vkRMenu) && down(vkLControl) && !down(vkRControl) && !down(vkLMenu) && (surfaceAltGr || layoutHasAltGr())
}

func mods() driver.Modifiers {
	return modsFor(false)
}

func modsFor(surfaceAltGr bool) driver.Modifiers {
	var m driver.Modifiers
	down := func(vk uintptr) bool {
		r, _, _ := procGetKeyState.Call(vk)
		return r&0x8000 != 0
	}
	if down(vkShift) {
		m |= driver.ModShift
	}
	if !isAltGrDown(surfaceAltGr) {
		if down(vkControl) {
			m |= driver.ModCtrl
		}
		if down(vkMenu) {
			m |= driver.ModAlt
		}
	}
	if down(vkLWin) || down(vkRWin) {
		m |= driver.ModSuper
	}
	return m
}

// clearDeadKeyState flushes a pending Windows dead-key state from the kernel
// keyboard buffer when the dead key's keydown was consumed as a shortcut.
func clearDeadKeyState() {
	var state [256]byte
	var buf [4]uint16
	procToUnicode.Call(0x20, 0, uintptr(unsafe.Pointer(&state[0])), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
}

// systemMetric is GetSystemMetrics' metric for the DPI of the window hwnd.
func systemMetric(metric, hwnd uintptr) uintptr {
	if has(procGetSystemMetricsForDpi) {
		if n, _, _ := procGetSystemMetricsForDpi.Call(metric, uintptr(dpiOf(hwnd))); n != 0 {
			return n
		}
	}
	n, _, _ := procGetSystemMetrics.Call(metric)
	return n
}

func (s *surface) pointer(kind driver.SurfaceEventKind, lp uintptr, button int, modifiers driver.Modifiers) {
	x, y := int16(loword(lp)), int16(hiword(lp))
	clicks := 0
	if kind == driver.PointerDown {
		// A press carries no count: it follows the double-click time and
		// the rectangle centered on the last press, in the window's pixels,
		// as set.
		ms, _, _ := procGetDoubleClickTime.Call()
		at, _, _ := procGetMessageTime.Call()
		w, h := systemMetric(smCxDoubleClk, s.hwnd), systemMetric(smCyDoubleClk, s.hwnd)
		clicks = s.clicks.Press(button, float64(x), float64(y), uint32(at), driver.DoubleClick{Time: time.Duration(ms) * time.Millisecond, DX: float64(w) / 2, DY: float64(h) / 2})
		if button >= 0 && button < len(s.pressClicks) {
			s.pressClicks[button] = clicks
		}
	} else if kind == driver.PointerUp && button >= 0 && button < len(s.pressClicks) {
		clicks = s.pressClicks[button]
		s.pressClicks[button] = 0
	}
	pointer, pressure := s.mouseDevice()
	s.send(driver.SurfaceEvent{
		Kind:     kind,
		X:        s.toDIP(int32(x)),
		Y:        s.toDIP(int32(y)),
		Button:   button,
		Buttons:  uint8(s.buttons),
		Clicks:   clicks,
		Mods:     modifiers,
		Pointer:  pointer,
		Pressure: pressure,
	})
}

// takeKeyboard gives the surface the keyboard as a press lands on it,
// unless it shows a flyout that is not focusable: SetFocus would
// activate the flyout, WS_EX_NOACTIVATE or not, and take the keyboard
// from the parent, which keeps it while such a flyout shows (#2462).
func (s *surface) takeKeyboard() {
	if s.w.skipsActivationOnClick() {
		return
	}
	procSetFocus.Call(s.hwnd)
}

// eatActivationRelease remembers the release of an activation press
// WM_MOUSEACTIVATE ate (MA_ACTIVATEANDEAT), so the release that follows
// does not reach the content as half a click.
func (s *surface) eatActivationRelease(down uint16) {
	switch down {
	case wmLButtonDown:
		s.ateUp = wmLButtonUp
	case wmRButtonDown:
		s.ateUp = wmRButtonUp
	case wmMButtonDown:
		s.ateUp = wmMButtonUp
	case wmXButtonDown:
		s.ateUp = wmXButtonUp
	default:
		s.ateUp = 0
	}
}

func (s *surface) message(hwnd uintptr, m uint32, wp, lp uintptr) (uintptr, bool) {
	switch m {
	case wmLButtonDown, wmLButtonDblClk, wmRButtonDown, wmRButtonDblClk, wmMButtonDown, wmMButtonDblClk, wmXButtonDown, wmXButtonDblClk, wmKillFocus:
		s.ateUp = 0
	case wmCaptureChanged:
		if lp != hwnd {
			s.ateUp = 0
		}
	}
	if m != 0 && m == s.ateUp {
		s.ateUp = 0
		return 0, true
	}
	if s.forwardEmbedMouse(m, wp, lp) {
		if m == wmXButtonDown || m == wmXButtonDblClk || m == wmXButtonUp {
			return 1, true
		}
		return 0, true
	}
	if m == wmTimer && wp == timerUncloak {
		procKillTimer.Call(hwnd, timerUncloak)
		s.uncloak()
		return 0, true
	}
	if m == wmTimer && wp == timerIdleResidency {
		if hwnd != 0 {
			procKillTimer.Call(hwnd, timerIdleResidency)
		}
		fn := s.idleTimerFn
		s.idleTimerFn = nil
		if fn != nil {
			fn()
		}
		return 0, true
	}
	if m == wmTimer && wp == timerScrollEnd {
		if hwnd != 0 {
			procKillTimer.Call(hwnd, timerScrollEnd)
		}
		if s.scrolling {
			s.scrolling = false
			s.send(driver.SurfaceEvent{
				Kind:        driver.PointerScroll,
				X:           s.scrollLastX,
				Y:           s.scrollLastY,
				Buttons:     s.scrollButtons,
				Mods:        s.scrollMods,
				Precise:     true,
				ScrollPhase: driver.ScrollPhaseEnded,
			})
		}
		return 0, true
	}
	switch m {
	case wmPaint:
		var ps paintStruct
		dc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		s.paintDC = dc
		s.presentedInPaint = false
		// Frames that follow each other as the content asks for them may
		// wait until the swap chain has room for one, or, drawn in memory,
		// until the display's next refresh (AwaitRefresh).
		immediate := s.immediateReq
		s.immediateReq = false
		s.send(s.frameEvent(!s.now && !immediate))
		if s.pixels && !s.viaComposition() && !s.presentedInPaint && len(s.lastPix) > 0 {
			s.blitGDI(s.lastPix, s.lastStride, s.lastW, s.lastH)
		}
		s.paintDC = 0
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if s.cloaked && s.drawn {
			s.reveal()
		}
		return 0, true
	case wmEraseBkgnd:
		return 1, true
	case wmDisplayChange, wmDpiChanged:
		s.cachedRefresh = 0
		s.cachedRefreshValid = false
		return 0, false
	case wmSize:
		if s.w != nil && s.w.hwnd != 0 {
			if dpi := dpiOf(s.w.hwnd); dpi > 0 && dpi != int(s.cachedDPI.Load()) {
				s.cachedDPI.Store(int32(dpi))
				s.cachedRefresh = 0
				s.cachedRefreshValid = false
			}
		}
		// Draw at once, so the content follows the window while it is
		// resized.
		s.sendResizeAndDraw()
		return 0, true
	case wmPointerDown, wmPointerUpdate, wmPointerUp:
		if s.pointerMessage(m, wp) {
			// A finger the gesture follows, of which DefWindowProc makes
			// no mouse.
			return 0, true
		}
		// A pen, or a finger the gesture leaves, whose mouse messages
		// DefWindowProc makes.
		if m == wmPointerUp && pointerCanceled(wp) && s.buttons != 0 {
			// The system took the pen or the finger, as for an edge's
			// gesture: the press ends with no release, and the button
			// up DefWindowProc may make of it goes nowhere. The capture
			// goes after the buttons, so that losing it cancels no more.
			s.cancelPress()
			s.canceledUp = true
			procReleaseCapture.Call()
		}
		return 0, false
	case wmPointerCaptureChanged:
		// A finger another window took: its touch ends there, and the
		// gesture's with no tap.
		if s.touchCaptureLost(wp) {
			return 0, true
		}
		return 0, false
	case wmMouseMove:
		if !s.tracking {
			tme := trackMouseEvent{Flags: tmeLeaveFlag, Track: hwnd}
			tme.Size = uint32(unsafe.Sizeof(tme))
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			s.tracking = true
		}
		s.pointer(driver.PointerMove, lp, 0, s.currentModsWithMK(wp))
		return 0, true
	case wmMouseLeave:
		s.tracking = false
		s.embedMouseLeave()
		if c := s.w.caption; c != nil && c.snap != 0 && cursorOver(c.snap) {
			// Over the maximize button the content draws, whose window
			// gives the content the pointer's moves.
			return 0, true
		}
		s.send(driver.SurfaceEvent{Kind: driver.PointerLeave})
		return 0, true
	case wmLButtonDown, wmLButtonDblClk, wmRButtonDown, wmRButtonDblClk, wmMButtonDown, wmMButtonDblClk:
		button := 0
		switch m {
		case wmRButtonDown, wmRButtonDblClk:
			button = 1
		case wmMButtonDown, wmMButtonDblClk:
			button = 2
		}
		s.takeKeyboard()
		if s.buttons == 0 {
			procSetCapture.Call(hwnd)
		}
		s.buttons |= 1 << button
		s.canceledUp = false
		s.pointer(driver.PointerDown, lp, button, s.currentModsWithMK(wp))
		return 0, true
	case wmLButtonUp, wmRButtonUp, wmMButtonUp:
		button := 0
		switch m {
		case wmRButtonUp:
			button = 1
		case wmMButtonUp:
			button = 2
		}
		if s.canceledUp && s.buttons == 0 {
			// The release of a press the system took (cancelPress),
			// which opens no context menu either.
			s.canceledUp = false
			return 0, true
		}
		wasDown := s.buttons&(1<<button) != 0
		if !wasDown {
			// Unmatched button-up (press happened on another window or after
			// WM_CAPTURECHANGED): never steal another window's capture or emit
			// a spurious PointerUp.
			return 0, true
		}
		s.buttons &^= 1 << button
		releasedCapture := false
		if s.buttons == 0 {
			if cap, _, _ := procGetCapture.Call(); cap == hwnd {
				procReleaseCapture.Call()
				releasedCapture = true
			}
		}
		s.pointer(driver.PointerUp, lp, button, s.currentModsWithMK(wp))
		if releasedCapture && s.tracking {
			var cr rect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
			x, y := int32(int16(loword(lp))), int32(int16(hiword(lp)))
			if x < cr.Left || y < cr.Top || x >= cr.Right || y >= cr.Bottom {
				s.tracking = false
				s.send(driver.SurfaceEvent{Kind: driver.PointerLeave})
			}
		}
		if m == wmRButtonUp {
			return 0, false // WM_CONTEXTMENU
		}
		return 0, true
	case wmXButtonDown, wmXButtonDblClk, wmXButtonUp:
		// The side buttons go back and forward, as keys do, as they are
		// let go: Windows's apps go there then, as DefWindowProc sends
		// WM_APPCOMMAND, which taking them leaves out.
		if m == wmXButtonUp {
			k := driver.KeyBack
			if hiword(wp) == 2 { // XBUTTON2
				k = driver.KeyForward
			}
			modifiers := s.currentModsWithMK(wp)
			s.send(driver.SurfaceEvent{Kind: driver.KeyPressed, Key: k, Mods: modifiers})
			s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: k, Mods: modifiers})
		}
		return 1, true
	case wmAppCommand:
		// Devices that send commands rather than keys or buttons.
		k := driver.KeyUnknown
		switch hiword(lp) &^ 0xF000 {
		case 1: // APPCOMMAND_BROWSER_BACKWARD
			k = driver.KeyBack
		case 2: // APPCOMMAND_BROWSER_FORWARD
			k = driver.KeyForward
		}
		if k == driver.KeyUnknown {
			return 0, false
		}
		modifiers := s.currentMods()
		s.send(driver.SurfaceEvent{Kind: driver.KeyPressed, Key: k, Mods: modifiers})
		s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: k, Mods: modifiers})
		return 1, true
	case wmCaptureChanged:
		// Another window took the mouse while a button was down, as a
		// menu, or WM_CANCELMODE released it: the press ends with no
		// release. OLE's drag loop takes it too (StartDataDrag), and
		// the drag's end ends the press. The capture is gone already:
		// releasing it would take another window's.
		if lp != hwnd {
			s.embedCapture = nil
		}
		if s.buttons != 0 && lp != hwnd && s.dragSource == nil {
			s.cancelPress()
		}
		s.buttons = 0
		return 0, true
	case wmMouseWheel, wmMouseHWheel:
		pt := point{int32(int16(loword(lp))), int32(int16(hiword(lp)))}
		procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		rawDelta := int(int16(hiword(wp)))
		delta := float64(rawDelta)
		var src inputMessageSource
		fromTouchpad, fromMouse := false, false
		if has(procGetCurrentInputMessageSource) {
			if ok, _, _ := procGetCurrentInputMessageSource.Call(uintptr(unsafe.Pointer(&src))); ok != 0 {
				fromTouchpad = src.DeviceType == imdtTouchpad
				fromMouse = src.DeviceType == imdtMouse
			}
		}
		// A notched mouse wheel arriving while a touchpad scroll end-timer is
		// still pending ends the touchpad gesture cleanly rather than getting
		// misclassified as precise touchpad scrolling.
		if fromMouse && rawDelta%120 == 0 && s.scrolling {
			s.endPreciseScroll(hwnd)
		}
		// Keep precise sticky while s.scrolling is active so a fast touchpad
		// tick that happens to land on ±120 stays in the same smooth gesture.
		precise := fromTouchpad || s.scrolling || rawDelta%120 != 0
		modifiers := s.currentModsWithMK(wp)
		if m == wmMouseWheel && loword(wp)&0x0008 != 0 && (fromTouchpad || (!fromMouse && (s.scrolling || rawDelta%120 != 0))) { // MK_CONTROL
			if s.scrolling {
				s.endPreciseScroll(hwnd)
			}
			// A touchpad's pinch, which Windows sends as scrolling with
			// Ctrl held, as it does Ctrl and two fingers: three notches'
			// worth zoom twice as large. High-res mouse Ctrl+Scroll is not
			// misclassified as touchpad pinch when InputMessageSource reports Mouse.
			s.send(driver.SurfaceEvent{Kind: driver.PointerZoom, X: s.toDIP(pt.X), Y: s.toDIP(pt.Y), Scale: math.Exp(delta / 120 * math.Ln2 / 3), Mods: modifiers})
			return 0, true
		}
		var dist float64
		if m == wmMouseWheel {
			lines, pageScroll := wheelLines()
			if pageScroll {
				var cr rect
				procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
				pageDIP := max(s.toDIP(cr.Bottom-cr.Top)*0.9, 99)
				dist = delta / 120 * pageDIP
			} else {
				// A line of the system's "lines to scroll" is 33 DIPs, as
				// browsers scroll about 100 pixels a notch at the default 3;
				// the terminal plugin scrolls a row a line (wheelRows).
				dist = delta / 120 * float64(lines) * 33
			}
		} else {
			chars, pageScroll := wheelChars()
			if pageScroll {
				var cr rect
				procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
				pageDIP := max(s.toDIP(cr.Right-cr.Left)*0.9, 99)
				dist = delta / 120 * pageDIP
			} else {
				dist = delta / 120 * float64(chars) * 33
			}
		}
		ev := driver.SurfaceEvent{
			Kind:    driver.PointerScroll,
			X:       s.toDIP(pt.X),
			Y:       s.toDIP(pt.Y),
			Buttons: uint8(s.buttons),
			Mods:    modifiers,
			Precise: precise,
		}
		if precise {
			ev.ScrollPhase = s.nextPreciseScrollPhase(hwnd, ev)
		}
		if m == wmMouseWheel {
			ev.DY = -dist
		} else {
			ev.DX = dist
		}
		s.send(ev)
		return 0, true
	case wmSetCursor:
		if loword(lp) == htClient {
			if s.embedCursor() {
				return 1, true
			}
			procSetCursor.Call(cursorHandle(s.cursor))
			return 1, true
		}
	case wmGetDlgCode:
		return dlgcWantAllKeys | dlgcWantChars, true
	case wmSetFocus:
		s.refreshMods()
		s.send(driver.SurfaceEvent{Kind: driver.SurfaceFocus})
		return 0, true
	case wmKillFocus:
		s.cancelScroll(hwnd)
		s.high = 0
		s.reconvert = nil
		if s.deadKey {
			clearDeadKeyStateFn()
			s.clearDeadKeyPreedit()
		}
		s.altGr = false
		s.keyTaken, s.keyHandled, s.menuRan = false, false, false
		s.refreshMods()
		s.send(driver.SurfaceEvent{Kind: driver.SurfaceBlur})
		return 0, true
	case wmKeyDown, wmSysKeyDown:
		// Detect Windows AltGr: synthetic VK_LCONTROL immediately followed by
		// VK_RMENU with the identical message timestamp.
		if wp == vkControl && lp&(1<<24) == 0 {
			var next msg
			if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&next)), hwnd, wmKeyDown, wmSysKeyUp, pmNoRemove); r != 0 {
				msgTime, _, _ := procGetMessageTime.Call()
				if (next.Message == wmKeyDown || next.Message == wmSysKeyDown) &&
					next.WParam == vkMenu && next.LParam&(1<<24) != 0 && next.Time == uint32(msgTime) {
					s.altGr = true
					return 0, true
				}
			}
		}
		if wp != vkProcessKey {
			s.clientComposition.Reset()
		}
		if s.deadKey && isDeadKeyCancelVK(wp) {
			clearDeadKeyStateFn()
			s.clearDeadKeyPreedit()
		}
		s.keyTaken, s.keyHandled, s.menuRan = false, false, false
		modifiers := s.refreshMods()
		if modifierKey(wp) {
			s.send(driver.SurfaceEvent{Kind: driver.ModifiersChanged, Mods: modifiers})
		}
		vk := wp
		if wp == vkProcessKey {
			vk = resolveShortcutVK(wp, modifiers, s.imeComposing(hwnd), func() uintptr {
				r, _, _ := procImmGetVirtualKey.Call(hwnd)
				return r
			})
		}
		if s.menuShortcut(vk, false) {
			if s.deadKey {
				clearDeadKeyStateFn()
				s.clearDeadKeyPreedit()
			}
			return 0, true
		}
		rawTaken := false
		k, physical, ok := keyAndPosition(vk, lp, false, modifiers)
		if ok {
			outcome := s.send(driver.SurfaceEvent{Kind: driver.KeyPressed, Key: k, PhysicalKey: physical, Code: keyCode(vk, lp), Mods: modifiers, Repeat: lp&(1<<30) != 0})
			s.keyTaken = outcome.Consumed()
			s.keyHandled = outcome == driver.OutcomeHandled
		} else {
			outcome := s.rawKey(driver.RawKeyPressed, vk, lp, physical, modifiers)
			rawTaken = outcome.Consumed()
			s.keyTaken = rawTaken
			s.keyHandled = outcome == driver.OutcomeHandled
		}
		if !s.keyTaken && s.menuShortcut(vk, true) {
			if s.deadKey {
				clearDeadKeyStateFn()
				s.clearDeadKeyPreedit()
			}
			return 0, true
		}
		// Alt+F4, Alt+Space and F10 keep working, and Alt the menu bar, unless
		// the content took it as a key of its own.
		return 0, m == wmKeyDown || rawTaken
	case wmKeyUp, wmSysKeyUp:
		if s.altGr {
			if wp == vkControl && lp&(1<<24) == 0 {
				var next msg
				if r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&next)), hwnd, wmKeyDown, wmSysKeyUp, pmNoRemove); r != 0 {
					msgTime, _, _ := procGetMessageTime.Call()
					if (next.Message == wmKeyUp || next.Message == wmSysKeyUp) &&
						next.WParam == vkMenu && next.LParam&(1<<24) != 0 && next.Time == uint32(msgTime) {
						return 0, true
					}
				}
				s.altGr = false
			} else if wp == vkMenu && lp&(1<<24) != 0 {
				s.altGr = false
			}
		}
		// Clear keyHandled/menuRan on keyup so Alt+Numpad (which posts WM_CHAR
		// on WM_SYSKEYUP) and subsequent posted WM_CHARs are never suppressed.
		s.keyTaken, s.keyHandled, s.menuRan = false, false, false
		modifiers := s.refreshMods()
		if modifierKey(wp) {
			s.send(driver.SurfaceEvent{Kind: driver.ModifiersChanged, Mods: modifiers})
		}
		rawTaken := false
		k, physical, ok := keyAndPosition(wp, lp, true, modifiers)
		if ok {
			s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: k, PhysicalKey: physical, Code: keyCode(wp, lp), Mods: modifiers})
		} else if wp == vkProcessKey && lp&(1<<24) == 0 {
			// The input method took the release of a key the content got
			// pressed, as it began composing while the key was held: the
			// key goes up all the same, by its position.
			s.held.Lift(driver.KeyUnknown, driver.KeyForScancode(uint16(lp>>16&0xFF)), modifiers, s.send)
		} else {
			rawTaken = s.rawKey(driver.RawKeyReleased, wp, lp, physical, modifiers).Consumed()
		}
		return 0, m == wmKeyUp || rawTaken
	case wmDeadChar, wmSysDeadChar:
		if s.menuRan || s.keyHandled {
			// Clear kernel dead-key state so a consumed shortcut does not
			// compose with the next typed character.
			clearDeadKeyState()
			s.menuRan, s.keyHandled = false, false
			return 0, true
		}
		c := uint16(wp)
		if c >= 0x20 && c != 0x7F {
			s.deadKey = true
			s.composed(driver.SurfaceEvent{Kind: driver.TextComposition, Text: string(rune(c)), Caret: 1})
		}
		return 0, true
	case wmSysChar:
		menuRan, keyTaken := s.menuRan, s.keyTaken
		s.menuRan, s.keyTaken = false, false
		if menuRan {
			return 0, true
		}
		if keyTaken {
			// The content took Alt and the key, as a terminal does.
			return 0, true
		}
		// Alt and a letter go to the window, which opens the menu of the
		// letter: DefWindowProc would open the window's bar without it.
		if wp > ' ' {
			procSendMessageW.Call(s.w.hwnd, wmSysCommand, scKeyMenu, wp)
			return 0, true
		}
	case wmChar:
		if s.menuRan || s.keyHandled {
			if s.deadKey {
				clearDeadKeyStateFn()
				s.clearDeadKeyPreedit()
			}
			s.menuRan, s.keyHandled = false, false
			return 0, true
		}
		c := uint16(wp)
		switch {
		case utf16.IsSurrogate(rune(c)) && c < 0xDC00:
			s.high = c
			return 0, true
		case utf16.IsSurrogate(rune(c)):
			r := utf16.DecodeRune(rune(s.high), rune(c))
			s.high = 0
			s.commitChar(string(r))
			return 0, true
		case c < 0x20 || c == 0x7F:
			s.high = 0
			if s.deadKey {
				s.clearDeadKeyPreedit()
			}
			return 0, true // control characters come as keys
		}
		s.high = 0
		s.commitChar(string(rune(c)))
		return 0, true
	case wmImeSetContext:
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(m), wp, lp&^iscShowUICompWindow)
		return r, true
	case wmImeStartComp:
		s.placeIME()
		return 0, true
	case wmImeComposition:
		s.handleImeComposition(hwnd, lp)
		return 0, true
	case wmImeEndComp:
		s.reconvert = nil
		if c := s.input.Client; c != nil {
			s.clientComposition.End(c)
			return 0, true
		}
		s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
		return 0, true
	case wmImeChar:
		return 0, true
	case wmImeRequest:
		return s.imeRequest(wp, lp), true
	case wmGetObject:
		return s.getObject(wp, lp)
	case wmDestroy:
		s.CancelIdleTimer()
		s.cancelScroll(hwnd)
		s.CancelDataDrag()
		s.closeEmbeddedViews()
		s.destroyAccess()
		s.revokeFileDrops()
		s.destroyOverlays()
		s.freeComp()
		s.lastPix = nil
		s.SetBackground(driver.Color{})
		delete(s.w.b.surfaces, hwnd)
		return 0, true
	}
	return 0, false
}

func (s *surface) nextPreciseScrollPhase(hwnd uintptr, ev driver.SurfaceEvent) driver.ScrollPhase {
	phase := driver.ScrollPhaseChanged
	if !s.scrolling {
		s.scrolling = true
		phase = driver.ScrollPhaseBegan
	}
	s.scrollLastX = ev.X
	s.scrollLastY = ev.Y
	s.scrollButtons = ev.Buttons
	s.scrollMods = ev.Mods
	if hwnd != 0 {
		procSetTimer.Call(hwnd, timerScrollEnd, uintptr(scrollEndDelay/time.Millisecond), 0)
	}
	return phase
}

// ScheduleIdleTimer schedules fn once on the surface's Win32 message loop via SetTimer.
func (s *surface) ScheduleIdleTimer(delay time.Duration, fn func()) {
	if s == nil || s.w == nil || s.w.closed || fn == nil {
		s.CancelIdleTimer()
		return
	}
	s.idleTimerFn = fn
	if s.hwnd == 0 {
		return
	}
	ms := delay / time.Millisecond
	if ms < 1 {
		ms = 1
	}
	if ms > 0x7FFFFFFF {
		ms = 0x7FFFFFFF
	}
	procSetTimer.Call(s.hwnd, timerIdleResidency, uintptr(ms), 0)
}

// CancelIdleTimer cancels any pending Win32 idle residency timer on s.
func (s *surface) CancelIdleTimer() {
	if s == nil {
		return
	}
	s.idleTimerFn = nil
	if s.hwnd != 0 {
		procKillTimer.Call(s.hwnd, timerIdleResidency)
	}
}

func (s *surface) endPreciseScroll(hwnd uintptr) {
	if hwnd != 0 {
		procKillTimer.Call(hwnd, timerScrollEnd)
	}
	if !s.scrolling {
		return
	}
	s.scrolling = false
	s.send(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		X:           s.scrollLastX,
		Y:           s.scrollLastY,
		Buttons:     s.scrollButtons,
		Mods:        s.scrollMods,
		Precise:     true,
		ScrollPhase: driver.ScrollPhaseEnded,
	})
}

func (s *surface) cancelScroll(hwnd uintptr) {
	if hwnd != 0 {
		procKillTimer.Call(hwnd, timerScrollEnd)
	}
	if !s.scrolling {
		return
	}
	s.scrolling = false
	s.send(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		X:           s.scrollLastX,
		Y:           s.scrollLastY,
		Buttons:     s.scrollButtons,
		Mods:        s.scrollMods,
		Precise:     true,
		ScrollPhase: driver.ScrollPhaseCancelled,
	})
}

func (s *surface) commitChar(text string) {
	if s.deadKey {
		s.deadKey = false
		if s.input.Client != nil {
			s.composed(driver.SurfaceEvent{Kind: driver.TextInput, Text: text})
			return
		}
		s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
	}
	s.send(driver.SurfaceEvent{Kind: driver.TextInput, Text: text})
}

func (s *surface) clearDeadKeyPreedit() {
	s.deadKey = false
	if c := s.input.Client; c != nil {
		s.clientComposition.Cancel(c)
		return
	}
	s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
}

// isDeadKeyCancelVK reports whether vk is a non-modifier navigation, control,
// or function key that cancels an active dead-key preedit without emitting a
// printable WM_CHAR. Modifier keys (Shift/Ctrl/Alt/Win) and lock keys must
// return false so chords like dead-grave + Shift+A -> À continue to compose.
func isDeadKeyCancelVK(vk uintptr) bool {
	switch vk {
	case 0x09, // VK_TAB
		0x1B, // VK_ESCAPE
		0x21, // VK_PRIOR
		0x22, // VK_NEXT
		0x23, // VK_END
		0x24, // VK_HOME
		0x25, // VK_LEFT
		0x26, // VK_UP
		0x27, // VK_RIGHT
		0x28, // VK_DOWN
		0x2D, // VK_INSERT
		0x2E: // VK_DELETE
		return true
	}
	return vk >= 0x70 && vk <= 0x87 // VK_F1..VK_F24
}

// handleImeComposition snapshots all composition strings/attributes and
// releases HIMC BEFORE dispatching re-entrant SurfaceEvent/TextInputClient
// callbacks so a commit/blur that calls SetTextInput -> ImmAssociateContextEx
// can never detach an active HIMC mid-handler.
func (s *surface) handleImeComposition(hwnd, lp uintptr) {
	himc := immGetContext(hwnd)
	if himc == 0 {
		return
	}
	var (
		resultText  string
		hasResult   bool
		hasComp     bool
		compText    string
		caret       int
		selStart    int
		selEnd      int
		emptyCancel bool
	)
	if lp&gcsResultStr != 0 {
		if text := imeString(himc, gcsResultStr); text != "" {
			resultText = text
			hasResult = true
		}
	}
	if lp&gcsCompStr != 0 {
		hasComp = true
		compText = imeString(himc, gcsCompStr)
		pos := immGetCompositionStr(himc, gcsCursorPos, nil, 0)
		units := utf16.Encode([]rune(compText))
		if p := int32(pos); p > 0 {
			caret = len(utf16.Decode(units[:min(int(p), len(units))]))
		}
		selStart, selEnd = imeTargetClause(himc, units)
	}
	if lp&(gcsResultStr|gcsCompStr) == 0 && imeString(himc, gcsCompStr) == "" {
		// Microsoft's Japanese IME gives the composition up (Esc) with
		// neither, rather than with an empty GCS_COMPSTR, before
		// WM_IME_ENDCOMPOSITION, which would keep the marked text.
		emptyCancel = true
	}
	immReleaseContext(hwnd, himc)

	prevActive, prevClient := s.input.Active, s.input.Client
	if hasResult {
		s.composed(driver.SurfaceEvent{Kind: driver.TextInput, Text: resultText})
	}
	if hasComp {
		if !s.w.closed && (!hasResult || !prevActive || (s.input.Active && s.input.Client == prevClient)) {
			s.composed(driver.SurfaceEvent{
				Kind:                driver.TextComposition,
				Text:                compText,
				Caret:               caret,
				CompositionSelStart: selStart,
				CompositionSelEnd:   selEnd,
			})
		}
	}
	if emptyCancel && !s.w.closed {
		if c := s.input.Client; c != nil {
			s.clientComposition.Cancel(c)
		} else {
			s.send(driver.SurfaceEvent{Kind: driver.TextComposition})
		}
	}
	if !s.w.closed && s.ime && s.hwnd != 0 {
		s.placeIME()
	}
}

// imeTargetClause reads GCS_COMPATTR and returns the rune range [start, end)
// of the active target conversion clause, or (0, 0) if none is marked.
func imeTargetClause(himc uintptr, units []uint16) (int, int) {
	if len(units) == 0 {
		return 0, 0
	}
	n := int(int32(immGetCompositionStr(himc, gcsCompAttr, nil, 0)))
	if n <= 0 {
		return 0, 0
	}
	attrs := make([]byte, n)
	got := int(int32(immGetCompositionStr(himc, gcsCompAttr, unsafe.Pointer(&attrs[0]), uintptr(len(attrs)))))
	if got <= 0 {
		return 0, 0
	}
	attrs = attrs[:min(got, len(attrs), len(units))]
	start, end := -1, -1
	for i, a := range attrs {
		if a == attrTargetConverted || a == attrTargetNotConverted {
			if start < 0 {
				start = i
			}
			end = i + 1
		} else if start >= 0 {
			break
		}
	}
	if start < 0 {
		return 0, 0
	}
	return len(utf16.Decode(units[:start])), len(utf16.Decode(units[:end]))
}

// imeString reads a composition string of an input context.
func imeString(himc, which uintptr) string {
	nBytes := int(int32(immGetCompositionStr(himc, which, nil, 0)))
	if nBytes < 2 {
		return ""
	}
	buf := make([]uint16, nBytes/2)
	gotBytes := int(int32(immGetCompositionStr(himc, which, unsafe.Pointer(&buf[0]), uintptr(len(buf)*2))))
	if gotBytes < 2 {
		return ""
	}
	return string(utf16.Decode(buf[:min(gotBytes/2, len(buf))]))
}

func wheelLines() (int, bool) {
	if !surfaceWheelLinesQueried {
		surfaceWheelLinesQueried = true
		var n uint32
		if r, _, _ := procSystemParametersInfoW.Call(spiGetWheelScrollLns, 0, uintptr(unsafe.Pointer(&n)), 0); r != 0 {
			if n == wheelPageScroll {
				surfaceWheelLines = 0
				surfaceWheelLinesPage = true
			} else if n > 0 && n < 100 {
				surfaceWheelLines = int(n)
				surfaceWheelLinesPage = false
			} else {
				surfaceWheelLines = 3
				surfaceWheelLinesPage = false
			}
		} else {
			surfaceWheelLines = 3
			surfaceWheelLinesPage = false
		}
	}
	return surfaceWheelLines, surfaceWheelLinesPage
}

func wheelChars() (int, bool) {
	if !surfaceWheelCharsQueried {
		surfaceWheelCharsQueried = true
		var n uint32
		if r, _, _ := procSystemParametersInfoW.Call(spiGetWheelScrollChars, 0, uintptr(unsafe.Pointer(&n)), 0); r != 0 {
			if n == wheelPageScroll {
				surfaceWheelChars = 0
				surfaceWheelCharsPage = true
			} else if n > 0 && n < 100 {
				surfaceWheelChars = int(n)
				surfaceWheelCharsPage = false
			} else {
				surfaceWheelChars = 3
				surfaceWheelCharsPage = false
			}
		} else {
			surfaceWheelChars = 3
			surfaceWheelCharsPage = false
		}
	}
	return surfaceWheelChars, surfaceWheelCharsPage
}

// keyCode returns the key by position of a WM_KEYDOWN or WM_KEYUP, from its
// scancode: CodeUnknown for what an input method (VK_PROCESSKEY) or injected
// Unicode text (VK_PACKET) keeps from the application, and for a key the
// system made with no scancode.
func keyCode(vk, lp uintptr) driver.KeyCode {
	if vk == vkProcessKey || vk == vkPacket {
		return driver.CodeUnknown
	}
	if code := driver.KeyCodeForXT(uint8(lp>>16&0xFF), lp&(1<<24) != 0); code != driver.CodeUnknown {
		return code
	}
	if vk >= 0x7C && vk <= 0x87 { // VK_F13..VK_F24
		return driver.CodeF13 + driver.KeyCode(vk-0x7C)
	}
	return driver.CodeUnknown
}

// rawKey sends a key shortcuts have no name for, which keyAndPosition leaves
// out, by its position, and returns the content's EventOutcome. kind is
// RawKeyPressed or RawKeyReleased.
func (s *surface) rawKey(kind driver.SurfaceEventKind, wp, lp uintptr, physical driver.Key, modifiers driver.Modifiers) driver.EventOutcome {
	code := keyCode(wp, lp)
	if code == driver.CodeUnknown {
		return driver.OutcomeIgnored
	}
	return s.send(driver.SurfaceEvent{Kind: kind, PhysicalKey: physical, Code: code, Mods: modifiers, Repeat: kind == driver.RawKeyPressed && lp&(1<<30) != 0})
}

// keyAndPosition returns the key of a WM_KEYDOWN or WM_KEYUP by virtual
// key, and by position (the scancode in lp). ok is false for a key to leave
// out: one whose virtual key is unmapped, unless a shortcut modifier is
// held and its position is a US key. Known virtual keys keep their meaning
// (Russian letters already use VK_A through VK_Z). A release
// is sent whatever the modifiers held now, so that a press sent as a chord
// is let go of even after Ctrl was.
func keyAndPosition(vk, lp uintptr, release bool, modifiers driver.Modifiers) (k, physical driver.Key, ok bool) {
	k = vkKey(vk)
	// An input method (VK_PROCESSKEY) or injected Unicode text (VK_PACKET)
	// keeps the key from the application: the scancode is not a shortcut.
	if vk == vkProcessKey || vk == vkPacket {
		return k, driver.KeyUnknown, k != driver.KeyUnknown
	}
	// Bit 24 is the extended flag: the keypad's slash (0x6F) shares scan 53
	// with /, and media keys share main-block scancodes. For non-extended keys
	// map via XT Set 1 scancode; for extended nav/editing keys keep physical=k
	// (excluding keypad slash 0x6F).
	if lp&(1<<24) == 0 {
		physical = driver.KeyForScancode(uint16(lp >> 16 & 0xFF))
	} else if k != driver.KeyUnknown && vk != 0x6F {
		physical = k
	}
	if k == driver.KeyUnknown && (!release || physical == driver.KeyUnknown) && !driver.KeyByPosition(k, physical, modifiers) {
		return k, physical, false
	}
	return k, physical, true
}

// vkKey maps a virtual key code to the key it stands for.
func vkKey(vk uintptr) driver.Key {
	switch {
	case vk >= 'A' && vk <= 'Z':
		return driver.KeyA + driver.Key(vk-'A')
	case vk >= '0' && vk <= '9':
		return driver.Key0 + driver.Key(vk-'0')
	case vk >= 0x60 && vk <= 0x69: // the numeric keypad
		return driver.Key0 + driver.Key(vk-0x60)
	case vk >= 0x70 && vk <= 0x7B:
		return driver.KeyF1 + driver.Key(vk-0x70)
	}
	switch vk {
	case 0x0D:
		return driver.KeyEnter
	case 0x1B:
		return driver.KeyEscape
	case 0x08:
		return driver.KeyBackspace
	case 0x09:
		return driver.KeyTab
	case 0x20:
		return driver.KeySpace
	case 0x2E:
		return driver.KeyDelete
	case 0x2D:
		return driver.KeyInsert
	case 0x24:
		return driver.KeyHome
	case 0x23:
		return driver.KeyEnd
	case 0x21:
		return driver.KeyPageUp
	case 0x22:
		return driver.KeyPageDown
	case 0x25:
		return driver.KeyLeft
	case 0x26:
		return driver.KeyUp
	case 0x27:
		return driver.KeyRight
	case 0x28:
		return driver.KeyDown
	case 0x6D:
		return driver.KeyMinus
	case 0x6E:
		return driver.KeyPeriod
	case 0x6F:
		return driver.KeySlash
	case 0x5D:
		return driver.KeyContextMenu
	case 0xA6: // VK_BROWSER_BACK
		return driver.KeyBack
	case 0xA7: // VK_BROWSER_FORWARD
		return driver.KeyForward
	case 0xBA, 0xBB, 0xBC, 0xBD, 0xBE, 0xBF, 0xC0, 0xDB, 0xDC, 0xDD, 0xDE, 0xDF, 0xE2:
		// Map OEM keys through the active keyboard layout so international
		// layouts match macOS/Linux (dead keys have bit 31 set -> KeyUnknown).
		if ch, _, _ := procMapVirtualKeyW.Call(vk, mapvkVKToChar); ch != 0 && ch&0x80000000 == 0 {
			if k := driver.KeyForRune(rune(ch & 0xFFFF)); k != driver.KeyUnknown {
				return k
			}
		}
		return driver.KeyUnknown
	}
	return driver.KeyUnknown
}

// Surface returns the surface of a window created with
// WindowOptions.Surface.
func (w *window) Surface() driver.Surface {
	if w.surface == nil {
		return nil
	}
	return w.surface
}

// menuShortcut runs the window's menu item whose shortcut the key down vk
// is, as macOS's menus take their key equivalents, and reports whether it
// ran one. The app's own items take their keys before the content, which
// gets only what they leave; items with a role (roles), only those the
// content leaves: their keys are the content's own too, as Ctrl+C, which
// copies in a field, interrupts in a terminal and is Edit › Copy's.
func (s *surface) menuShortcut(vk uintptr, roles bool) bool {
	w := s.w
	cmds := w.accels[accelKey{vk: uint32(vk), mods: currentModifiersFor(s.altGr)}]
	for _, cmd := range cmds {
		e := w.b.menus.entries[cmd]
		if e == nil || (e.role != "") != roles {
			continue
		}
		if roles {
			// The items of edit roles are grayed as the content was when their
			// menu last opened, not as it is now.
			w.enableEditItems(e.menu)
		}
		if st, _, _ := procGetMenuState.Call(e.menu, uintptr(cmd), mfByCommand); uint32(st) != 0xFFFFFFFF && st&mfGrayed != 0 {
			continue
		}
		s.keyTaken, s.menuRan = true, true
		w.b.menuCommand(cmd, w)
		return true
	}
	return false
}
