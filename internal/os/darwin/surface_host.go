//go:build darwin && !ios

package darwin

import (
	"time"
	"unsafe"

	"github.com/ebitengine/purego"

	"ekesti.dev/etch/internal/os/driver"
)

var (
	_ driver.RenderHost        = (*surface)(nil)
	_ driver.CompositorHost    = (*surface)(nil)
	_ driver.OverlayHost       = (*surface)(nil)
	_ driver.IdleTimerHost     = (*surface)(nil)
	_ driver.Surface           = (*surface)(nil)
	_ driver.DefinitionSurface = (*surface)(nil)
)

const (
	cfRunLoopBeforeWaiting = 1 << 5
	cfRunLoopExit          = 1 << 7
	// caCommitOrder is the order of Core Animation's observer committing
	// the transaction of each pass of the run loop.
	caCommitOrder = 2000000
	// caLayerWidthHeightSizable is kCALayerWidthSizable | kCALayerHeightSizable.
	caLayerWidthHeightSizable = (1 << 1) | (1 << 4)
	// displayLinkIdleCoastTicks keeps CADisplayLink and ProMotion's high-refresh
	// band warm (~125ms at 120Hz) across consecutive animation frames and slow
	// trackpad momentum tail gaps before pausing the link and releasing ProMotion.
	displayLinkIdleCoastTicks = 15
)

var (
	// caPass counts the passes of the main run loop, past Core Animation's
	// commit of each: frames drawn in the same pass go into the same
	// transaction. Only the passes after a frame are counted (armPass):
	// a frame's pass is all updateLayer compares.
	caPass uint64 = 1
	// caPassArmed tells that an observer will count the end of this pass.
	caPassArmed bool
	// caPassCallout is the observer's callback, made once (purego callbacks
	// are never freed), and observerCreate and addObserver what arms it.
	caPassCallout  uintptr
	observerCreate func(alloc uintptr, activities uint, repeats bool, order int, callout, ctx uintptr) uintptr
	addObserver    func(rl, observer, mode uintptr)
)

// armPass has the end of this pass of the main run loop counted (caPass),
// once: a frame drawn in it calls it.
//
// 🔴 The observer is not left on the run loop, and that is what keeps an idle
// window idle. Its callout is Go, so every pass it sees enters Go from the
// run loop: the main thread takes a P and wakes another thread, and sysmon
// stays awake polling. AppKit's launch measurement wakes the main run loop
// some 70 times a second for as long as an app runs, so a repeating
// observer turned an idle window into 2,000 context switches a second, four
// times a web view's, where a one-shot one armed by frames costs nothing
// once they stop.
func armPass() {
	if caPassArmed || caPassCallout == 0 {
		return
	}
	o := observerCreate(0, cfRunLoopBeforeWaiting|cfRunLoopExit, false, caCommitOrder+1, caPassCallout, 0)
	if o == 0 {
		return
	}
	addObserver(cfRunLoopGetMain(), o, kCFRunLoopCommonModes)
	// The run loop holds it until it fires, and lets it go then.
	cfRelease(o)
	caPassArmed = true
}

func (s *surface) Native() driver.SurfaceNative {
	var layer id
	if s.view != 0 {
		layer = send(s.view, "layer")
		if s.metal == 0 {
			s.ensureMetalLayer()
		}
	}
	return driver.SurfaceNative{
		View:       uintptr(s.view),
		Layer:      uintptr(layer),
		MetalLayer: uintptr(s.metal),
	}
}

// ShowsMaterial reports whether the window has a material, whose effect
// view, behind the surface, shows where its frames are transparent.
func (s *surface) ShowsMaterial() bool {
	return s.w != nil && (s.w.effect != 0 || s.w.popover != 0)
}

// needsAlpha reports whether the backing CALayer/CAMetalLayer must preserve
// alpha transparency (material backdrop, transparent window, or flyout).
func (s *surface) needsAlpha() bool {
	return s.ShowsMaterial() || (s.w != nil && s.w.opts != nil && (s.w.opts.Transparent || s.w.opts.Flyout != nil))
}

// layerOpaque reports whether the root CALayer and dedicated CAMetalLayer
// should be opaque and carry an opaque fallback backgroundColor. Returning
// false clears both layers so vibrancy/glass, window transparency, or
// under-surface embedded views show through punched holes.
func (s *surface) layerOpaque() bool {
	if s.needsAlpha() {
		return false
	}
	if s.opaqueSet {
		return s.opaque
	}
	return true
}

func (s *surface) scale() float64 {
	if s.w != nil && s.w.win != 0 {
		if f := msgFloat(s.w.win, sel("backingScaleFactor")); f > 0 {
			return f
		}
	}
	return 1
}

func (s *surface) Size() (float64, float64, float64) {
	if s.view == 0 {
		return 0, 0, s.scale()
	}
	b := msgRect(s.view, sel("bounds"))
	return b.Size.Width, b.Size.Height, s.scale()
}

func (s *surface) Caps() driver.HostCaps {
	caps := driver.CapEmbeddedViews | driver.CapMetalLayer | driver.CapImmediateFrames
	if s.link != 0 {
		caps |= driver.CapDisplayLink | driver.CapFrameRateControl
	}
	if s.WideGamut() {
		caps |= driver.CapWideGamut
	}
	if s.ShowsMaterial() {
		caps |= driver.CapVibrancy
	}
	return caps
}

// topLeftContentsGravity returns the Core Animation contentsGravity string
// that anchors layer contents to visual top-left without stretching.
// Core Animation defines "bottom" as Minimum Y and "top" as Maximum Y, so
// layers whose contents coordinate system is flipped (contentsAreFlipped == true,
// as under our flipped EtchSurfaceView) use "bottomLeft" for visual top-left.
func topLeftContentsGravity(flipped bool) string {
	if flipped {
		return "bottomLeft"
	}
	return "topLeft"
}

// ensureMetalLayer lazily creates and attaches a dedicated CAMetalLayer
// sublayer under the root CALayer and returns its handle. Software rendering
// (PresentPixels) continues to set CGImage contents on the root CALayer when
// no Metal layer is requested.
func (s *surface) ensureMetalLayer() uintptr {
	if s.metal != 0 {
		return uintptr(s.metal)
	}
	if s.view == 0 {
		return 0
	}
	withPool(func() {
		root := send(s.view, "layer")
		if root == 0 {
			return
		}
		ml := send(class("CAMetalLayer"), "layer")
		if ml == 0 {
			return
		}
		opaque := s.layerOpaque()
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		msgSetRect(ml, sel("setFrame:"), msgRect(s.view, sel("bounds")))
		msgSetFloat(ml, sel("setContentsScale:"), s.scale())
		send(ml, "setOpaque:", boolArg(opaque))
		send(ml, "setAutoresizingMask:", caLayerWidthHeightSizable)
		send(root, "addSublayer:", uintptr(ml))
		send(ml, "setContentsGravity:", uintptr(nsString(topLeftContentsGravity(sendBool(ml, "contentsAreFlipped")))))
		if opaque {
			if bg, ok := s.effectiveBg(); ok {
				send(ml, "setBackgroundColor:", uintptr(send(nsColor(bg), "CGColor")))
			}
		}
		send(class("CATransaction"), "commit")
		s.metal = retain(ml)
		s.metalOwned = true
	})
	return uintptr(s.metal)
}

// syncMetalGeometry updates the dedicated CAMetalLayer and/or overlay root
// layer's frame and backing scale synchronously inside a non-animated Core
// Animation transaction (including software surfaces where s.metal == 0).
func (s *surface) syncMetalGeometry() {
	if s.view == 0 || (s.metal == 0 && s.overlayRoot == 0) {
		return
	}
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", 1)
	if s.metal != 0 {
		msgSetRect(s.metal, sel("setFrame:"), msgRect(s.view, sel("bounds")))
		msgSetFloat(s.metal, sel("setContentsScale:"), s.scale())
	}
	s.syncOverlayRootGeometry()
	send(class("CATransaction"), "commit")
}

func (s *surface) handleWillStartLiveResize() {
	s.liveResizing = true
}

func (s *surface) handleDidEndLiveResize() {
	s.liveResizing = false
	if s.resized || s.due || s.deferred {
		s.RequestFrame(driver.FrameImmediate)
	}
}

// InLiveResize reports whether the surface's view is currently in an AppKit
// live-resize session (between viewWillStartLiveResize and viewDidEndLiveResize,
// or while NSView.inLiveResize is true).
func (s *surface) InLiveResize() bool {
	return s != nil && s.inLiveResize()
}

func (s *surface) inLiveResize() bool {
	return s.liveResizing || (s.view != 0 && sendBool(s.view, "inLiveResize"))
}

func (s *surface) presentsWithTransaction() bool {
	return s.metal != 0 && sendBool(s.metal, "presentsWithTransaction")
}

func (s *surface) RequestFrame(urgency driver.FrameUrgency) {
	if s.w == nil || s.w.closed {
		return
	}
	if s.resized && s.inLiveResize() {
		// AppKit displays the view synchronously inside updateLayer during live
		// resize; avoid scheduling an out-of-band frame that steals it.
		return
	}
	if driver.PacingUncapped {
		s.frameSoon()
		return
	}
	if s.link != 0 && s.w.win != 0 && sendBool(s.w.win, "isVisible") {
		if !s.visible() && s.w.b != nil && s.w.b.background && !sendBool(s.w.win, "isMiniaturized") {
			// In background dev/QA mode, the window intentionally stays behind
			// the user's active apps and may be fully occluded by them. Pump
			// frames via the run-loop drawSoon/timer path instead of relying on
			// an occluded CADisplayLink so ctl input and screenshots stay live.
		} else {
			s.requestFrameDisplayLink(urgency, s.visible())
			return
		}
	}
	if urgency == driver.FrameImmediate {
		s.drawSoon()
		return
	}
	if s.timing {
		return
	}
	delay := s.refresh() - time.Since(s.lastFrame)
	if delay <= 0 {
		s.drawSoon()
		return
	}
	s.timing = true
	if s.view != 0 && msgTimer != nil {
		withPool(func() {
			t := msgTimer(class("NSTimer"), sel("timerWithTimeInterval:target:selector:userInfo:repeats:"), delay.Seconds(), s.view, sel("etchTimer:"), 0, false)
			send(send(class("NSRunLoop"), "mainRunLoop"), "addTimer:forMode:", uintptr(t), kCFRunLoopCommonModes)
		})
	}
}

func (s *surface) requestFrameDisplayLink(urgency driver.FrameUrgency, visible bool) {
	if !visible && s.drawn {
		// Window is occluded and has already presented its initial frame: record pending
		// work without waking CADisplayLink or ramping ProMotion to 120Hz. Occlusion
		// restore (SurfaceShown) flushes s.due. Never gate on ResidencyLowMemory (MT-02).
		s.due = true
		if s.linkRunning {
			s.pauseLink(s.link)
		}
		return
	}
	cold := !s.inFrame && time.Since(s.lastFrame) > 2*s.refresh()
	switch {
	case s.linkRunning && !s.due && !s.deferred && urgency == driver.FrameImmediate:
		s.drawSoon()
	case s.linkRunning:
		s.due = true
		s.idleTicks = 0
	case urgency == driver.FrameImmediate:
		// Isolated wakes draw in the current run-loop pass without unpausing CADisplayLink,
		// preventing 120Hz mouseMoved coalescing and unnecessary idle coast wakeups.
		s.drawSoon()
	case cold:
		// Cold FramePaced (e.g. first tick of a scroll gesture or slow scroll with
		// >2*refresh gaps): draw immediately for zero cold-start latency AND arm
		// CADisplayLink so ProMotion locks to 120Hz for subsequent paced ticks.
		s.linkRunning = true
		s.idleTicks = 0
		s.applyDisplayRate(true)
		if s.link != 0 {
			send(s.link, "setPaused:", 0)
		}
		s.drawSoon()
	default:
		s.due, s.linkRunning = true, true
		s.idleTicks = 0
		s.applyDisplayRate(true)
		if s.link != 0 {
			send(s.link, "setPaused:", 0)
		}
	}
}

// frameSoon draws a frame in the run loop's next pass, from a timer that
// fires at once, for frames uncapped (ETCH_UNCAPPED): the next frame
// starts as soon as the last was drawn, rather than at the display link's
// next tick, and only while frames are asked for. The pass handles the
// input that came meanwhile first. The backend's queue (drawSoon) would
// draw it in this pass instead, and the next in it too, as the queue runs
// until it is empty: input would wait for the frames to stop. The frame
// is paced, so that the content leaves it to draw while the renderer
// fetches the drawable of the next (FrameNow), rather than wait for it on
// the main thread, which keeps each a frame of its own.
func (s *surface) frameSoon() {
	if s.timing {
		return
	}
	s.timing = true
	if s.view != 0 && msgTimer != nil {
		withPool(func() {
			t := msgTimer(class("NSTimer"), sel("timerWithTimeInterval:target:selector:userInfo:repeats:"), 0, s.view, sel("etchTimer:"), 0, false)
			send(send(class("NSRunLoop"), "mainRunLoop"), "addTimer:forMode:", uintptr(t), kCFRunLoopCommonModes)
		})
	}
}

// FirstFrame tells that the content's first frame reached the surface.
func (s *surface) FirstFrame() { s.drawn = true }

// SetResidency records the current residency tier and pauses the display link
// when the surface is hidden, under memory pressure, or deeply idle with no
// pending or deferred frames.
func (s *surface) SetResidency(tier driver.ResidencyTier) {
	s.residency = tier
	if !s.linkRunning {
		return
	}
	switch tier {
	case driver.ResidencyHidden, driver.ResidencyLowMemory:
		s.pauseLink(s.link)
	case driver.ResidencyTier1B:
		if !s.due && !s.deferred {
			s.pauseLink(s.link)
		}
	}
}

func (s *surface) effectiveBg() (driver.Color, bool) {
	if s.hasBg {
		return s.bg, s.bg.A == 255
	}
	if s.w != nil {
		if s.w.bg != nil {
			return *s.w.bg, s.w.bg.A == 255
		}
		if s.w.opts != nil && s.w.opts.BackgroundColor != nil {
			c := *s.w.opts.BackgroundColor
			return c, c.A == 255
		}
	}
	return driver.Color{}, false
}

func (s *surface) syncLayerBackground() {
	if s.view == 0 && s.metal == 0 {
		return
	}
	withPool(func() {
		var cg uintptr
		if s.layerOpaque() {
			if bg, ok := s.effectiveBg(); ok {
				cg = uintptr(send(nsColor(bg), "CGColor"))
			}
		}
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		if s.view != 0 {
			if layer := send(s.view, "layer"); layer != 0 {
				send(layer, "setBackgroundColor:", cg)
			}
		}
		if s.metal != 0 {
			send(s.metal, "setBackgroundColor:", cg)
		}
		send(class("CATransaction"), "commit")
	})
}

func (s *surface) SetBackground(c driver.Color) {
	if s.hasBg && c == s.bg {
		return
	}
	s.bg = c
	s.hasBg = true
	if c.A == 255 && !s.needsAlpha() && s.w != nil && s.w.win != 0 {
		s.w.SetBackgroundColor(c)
	}
	s.syncLayerBackground()
}

// SetOpaque updates layer opacity dynamically when effective opacity changes.
// Vibrancy (ShowsMaterial) forces non-opaque presentation so the backdrop
// material shows through transparent pixels.
func (s *surface) SetOpaque(opaque bool) {
	s.wantOpaque = opaque
	s.syncOpacity()
}

// syncOpacity reapplies effective layer opacity after SetOpaque or window
// vibrancy toggles (SetVibrancy/removeEffect).
func (s *surface) syncOpacity() {
	if !s.opaqueSet && !s.wantOpaque && s.needsAlpha() {
		if s.view != 0 || s.metal != 0 {
			s.applyLayerOpacity(false)
		}
		return
	}
	effective := s.wantOpaque && !s.needsAlpha()
	if s.opaqueSet && effective == s.opaque {
		return
	}
	s.opaque = effective
	s.opaqueSet = true
	if s.view == 0 && s.metal == 0 {
		return
	}
	s.applyLayerOpacity(effective)
}

func (s *surface) applyLayerOpacity(effective bool) {
	withPool(func() {
		var cg uintptr
		if effective {
			if bg, ok := s.effectiveBg(); ok {
				cg = uintptr(send(nsColor(bg), "CGColor"))
			}
		}
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		if s.view != 0 {
			if layer := send(s.view, "layer"); layer != 0 {
				send(layer, "setOpaque:", boolArg(effective))
				send(layer, "setBackgroundColor:", cg)
			}
		}
		if s.metal != 0 {
			send(s.metal, "setOpaque:", boolArg(effective))
			send(s.metal, "setBackgroundColor:", cg)
		}
		send(class("CATransaction"), "commit")
	})
}

func (s *surface) pauseLink(link id) {
	if link != 0 {
		send(link, "setPaused:", 1)
	}
	s.linkRunning = false
	s.idleTicks = 0
	s.applyDisplayRate(false)
}

// drawSoon draws a frame in this pass of the run loop, from the backend's
// queue, before Core Animation commits the pass's transaction, rather than
// when AppKit displays the view: AppKit displays views in a run loop
// observer, committing the transaction, and a frame drawn there runs the
// app's code, as a button's Clicked, inside it. CFRunLoop runs no observer
// again while it is in it, so a modal panel or sheet the code shows, and
// waits for (Dialog.Open), runs a run loop of its own in which AppKit
// displays nothing and Core Animation commits nothing: the panel never
// shows, and runModal gives up, or the sheet never ends (#883). Only
// frames AppKit asks for, as a resize's, which must draw with the
// window's change, draw there (updateLayer).
//
// A frame drawn while one waits, as AppKit's display of the view draws
// the first frame of a window ordered in, drew what that one would, which
// then draws nothing; one asked for after it, as once the window shows
// (SurfaceShown), still draws: the frame waiting draws it, rather than
// none, which would stop what moves for good.
func (s *surface) drawSoon() {
	s.soonSeq = s.frameSeq
	if s.soon {
		return
	}
	s.soon = true
	s.w.b.post(func() {
		s.soon = false
		// A frame drawn since the last ask, as a resize's, drew what
		// this one would.
		if s.w.b.surfaceOf(s.view) != s || s.frameSeq != s.soonSeq {
			return
		}
		if s.resized && s.inLiveResize() {
			return
		}
		if s.link != 0 && s.resized && s.presentsWithTransaction() {
			s.lastFrame = time.Now()
			s.RequestFrame(driver.FramePaced)
			return
		}
		s.frameNow(false)
	})
}

func proMotionFrameRateRange(customFPS, maxFPS float64, active bool) (caFrameRateRange, bool) {
	if customFPS > 0 {
		f := float32(customFPS)
		return caFrameRateRange{Minimum: f, Maximum: f, Preferred: f}, true
	}
	if !active || maxFPS < 90 {
		return caFrameRateRange{}, true
	}
	f := float32(maxFPS)
	return caFrameRateRange{Minimum: f, Maximum: f, Preferred: f}, true
}

func (s *surface) applyDisplayRate(active bool) {
	if s.link == 0 || s.customFPS > 0 || msgSetRateRange == nil {
		return
	}
	maxFPS := float64(0)
	if active {
		maxFPS = s.RefreshRate()
	}
	if r, ok := proMotionFrameRateRange(0, maxFPS, active); ok {
		msgSetRateRange(s.link, sel("setPreferredFrameRateRange:"), r)
	}
}

// SetFrameRate has the display link tick fps times a second, or at the
// display's rate for 0: on a ProMotion display, active animations lock to the
// high-refresh band and restore CAFrameRateRangeDefault when paused/idle.
func (s *surface) SetFrameRate(fps float64) {
	s.customFPS = fps
	if s.link == 0 || msgSetRateRange == nil {
		return
	}
	if fps > 0 {
		r, _ := proMotionFrameRateRange(fps, fps, true)
		msgSetRateRange(s.link, sel("setPreferredFrameRateRange:"), r)
		return
	}
	s.applyDisplayRate(s.linkRunning)
}

// FrameNow draws a frame at once, for one the display link's tick left to
// draw until the renderer had a drawable.
func (s *surface) FrameNow() {
	if s.w != nil && !s.w.closed {
		s.frameNow(false)
	}
}

// frameNow draws a frame now, rather than when AppKit displays the view
// (or as it does), which would cost a pass of its display cycle and a
// commit of Core Animation's transaction for each frame: the renderer
// presents frames that change nothing else as soon as drawn. The display
// link's frames are paced by it.
//
// The content draws a paced frame it leaves to draw later once the
// display can take it (FrameNow), and the link keeps running meanwhile
// (deferred). Any frame it draws instead, paced or not, as a resize's,
// draws what the one left would have, and the content draws that one no
// more: deferred holds only while the last frame sent was left.
func (s *surface) frameNow(paced bool) {
	now := driver.MonotonicNow()
	refresh := s.refresh()
	s.frameWithTiming(paced, now, now+refresh, refresh)
}

func (s *surface) frameWithTiming(paced bool, ts, targetPresent, refreshPeriod time.Duration) {
	s.due = false
	s.resized = false
	s.idleTicks = 0
	s.framePass = caPass
	armPass()
	s.frameSeq++
	s.lastFrame = time.Now()
	if refreshPeriod > 0 && targetPresent <= ts {
		targetPresent = ts + refreshPeriod
	}
	s.inFrame = true
	outcome := s.send(driver.SurfaceEvent{
		Kind:          driver.SurfaceFrame,
		Paced:         paced,
		Timestamp:     ts,
		TargetPresent: targetPresent,
		RefreshPeriod: refreshPeriod,
	})
	s.inFrame = false
	s.lastFrame = time.Now()
	s.deferred = paced && outcome == driver.OutcomeDeferred
}

func displayLinkTiming(now time.Duration, ts, targetTS float64, hasTarget bool, dur float64, fallbackRefresh time.Duration) (targetPresent, refreshPeriod time.Duration) {
	refreshPeriod = fallbackRefresh
	if dur > 0 {
		refreshPeriod = time.Duration(dur * float64(time.Second))
	}
	var delta time.Duration
	if hasTarget {
		delta = time.Duration((targetTS - ts) * float64(time.Second))
	}
	if delta <= 0 {
		delta = refreshPeriod
	}
	if delta > 0 {
		targetPresent = now + delta
	}
	return targetPresent, refreshPeriod
}

func (s *surface) handleUpdateLayer() {
	// AppKit displays the view again before Core Animation commits
	// the frame drawn in this pass, as while the trackpad scrolls.
	// The next refresh draws it: as one just drew, not at once.
	//
	// A frame for a new size, after one presented with the
	// transaction, waits for the next refresh too, in whatever
	// pass. In this pass, it would wait a second for a drawable,
	// the layer's two being taken until the commit. In a later
	// one, as AppKit displays the view once the window server
	// resized the window, it is presented with the transaction
	// too, and does not show, even tens of milliseconds after the
	// last: the window keeps that one, stretched to its new size,
	// and later frames, the same as the lost one, draw nothing
	// (#1044). A window resized from its view hits it, as
	// the frame that resizes it presents its old size with the
	// transaction, and so does one resized right after a frame
	// that changed the layer, as the first after an idle while.
	// Drawn from the display link's tick, it shows.
	//
	// A frame for a new size after one presented at once, as
	// those of the display link's ticks are, draws at once, or the
	// layer would stretch the last one meanwhile. A window in a
	// live resize, as zooming animates it, displays the view for
	// each of its sizes within one pass of the run loop,
	// committing each: those frames draw at once too.
	if !s.inLiveResize() && (s.resized && s.presentsWithTransaction() || !s.resized && s.framePass == caPass) {
		s.frameSeq++
		s.lastFrame = time.Now()
		s.RequestFrame(driver.FramePaced)
		return
	}
	s.frameNow(false)
}

func (s *surface) handleDisplayLinkTick(link id) {
	if s.drawn && s.w != nil && s.w.win != 0 && !s.frameVisible() {
		// Window became occluded while CADisplayLink was running: pause without
		// rendering invisible frames, preserving s.due/s.deferred for SurfaceShown.
		s.pauseLink(link)
		return
	}
	if !s.due && !s.deferred {
		coast := int(displayLinkIdleCoastTicks)
		if s.customFPS > 0 {
			coast = max(int(s.customFPS/8), 2)
		}
		if int(s.idleTicks) < coast {
			s.idleTicks++
			return
		}
		// No frame was asked for across the coast window, nor
		// does the content wait to draw the last one.
		s.pauseLink(link)
		return
	}
	s.idleTicks = 0
	if (s.view != 0 && sendBool(send(s.view, "layer"), "needsDisplay")) || (s.resized && s.inLiveResize()) {
		// AppKit displays the view in this pass, as after a
		// resize (the view's needsDisplay tells nothing): the
		// frame shows with the window's changes then.
		return
	}
	s.due = false
	now := driver.MonotonicNow()
	var targetPresent time.Duration
	refreshPeriod := s.refresh()
	if link != 0 {
		var ts, targetTS, dur float64
		if respondsTo(link, "duration") {
			dur = msgFloat(link, sel("duration"))
		}
		hasTarget := respondsTo(link, "targetTimestamp") && respondsTo(link, "timestamp")
		if hasTarget {
			ts = msgFloat(link, sel("timestamp"))
			targetTS = msgFloat(link, sel("targetTimestamp"))
		}
		targetPresent, refreshPeriod = displayLinkTiming(now, ts, targetTS, hasTarget, dur, refreshPeriod)
	}
	s.frameWithTiming(true, now, targetPresent, refreshPeriod)
}

func (s *surface) handleTimerTick() {
	s.timing = false
	// Uncapped, the content may leave the frame to draw
	// once the renderer can (frameSoon).
	s.frameNow(driver.PacingUncapped)
}

// CancelIdleTimer invalidates any pending run-loop idle residency timer.
func (s *surface) CancelIdleTimer() {
	if old := s.idleTimer; old != 0 {
		s.idleTimer = 0
		s.idleTimerFn = nil
		withPool(func() {
			send(old, "invalidate")
			release(old)
		})
	} else {
		s.idleTimerFn = nil
	}
}

// ScheduleIdleTimer schedules fn once on the main CFRunLoop without arming a Go runtime timer.
func (s *surface) ScheduleIdleTimer(delay time.Duration, fn func()) {
	if s.w == nil || s.w.closed || s.view == 0 || fn == nil {
		s.CancelIdleTimer()
		return
	}
	s.CancelIdleTimer()
	if delay <= 0 {
		delay = time.Millisecond
	}
	s.idleTimerFn = fn
	if msgTimer != nil {
		withPool(func() {
			t := retain(msgTimer(class("NSTimer"), sel("timerWithTimeInterval:target:selector:userInfo:repeats:"), delay.Seconds(), s.view, sel("etchIdleTimer:"), 0, false))
			tol := delay.Seconds() * 0.1
			if tol > 0.01 && respondsTo(t, "setTolerance:") {
				msgSetFloat(t, sel("setTolerance:"), tol)
			}
			s.idleTimer = t
			send(send(class("NSRunLoop"), "mainRunLoop"), "addTimer:forMode:", uintptr(t), kCFRunLoopCommonModes)
		})
	}
}

func (s *surface) handleIdleTimerTick(timer id) {
	if s.idleTimer == 0 || (timer != 0 && timer != s.idleTimer) {
		return
	}
	fn := s.idleTimerFn
	if s.idleTimer != 0 {
		release(s.idleTimer)
		s.idleTimer = 0
	}
	s.idleTimerFn = nil
	if fn != nil {
		fn()
	}
}

func (s *surface) handleResize() {
	s.resized = true
	s.syncMetalGeometry()
	s.syncEmbeddedScale()
	if s.view != 0 {
		send(s.view, "setNeedsDisplay:", 1)
	}
	s.send(driver.SurfaceEvent{Kind: driver.SurfaceResize})
}

// Occluded reports whether nothing of the window shows on screen: hidden,
// minimized, on another space or covered by other windows, which still
// get display link ticks.
func (s *surface) Occluded() bool { return !s.visible() }

// frameVisible reports whether the surface should continue pumping frames.
// Normal apps strictly follow macOS occlusionState; background mode keeps
// shown non-minimized windows rendering even while covered by other apps.
func (s *surface) frameVisible() bool {
	if s.visible() {
		return true
	}
	return s.w != nil && s.w.b != nil && s.w.b.background &&
		s.w.win != 0 && sendBool(s.w.win, "isVisible") && !sendBool(s.w.win, "isMiniaturized")
}

// visible reports whether some of the window shows on screen.
func (s *surface) visible() bool {
	if s.w == nil || s.w.win == 0 {
		return false
	}
	const occlusionStateVisible = 1 << 1
	return sendInt(s.w.win, "occlusionState")&occlusionStateVisible != 0
}

// refresh returns the time between two refreshes of the window's display.
func (s *surface) refresh() time.Duration {
	fps := 60
	if r := int(s.RefreshRate()); r > 0 {
		fps = max(r, 30)
	}
	return time.Second / time.Duration(fps)
}

// RefreshRate returns the most frames a second the window's screen shows,
// as ProMotion displays vary it.
func (s *surface) RefreshRate() float64 {
	if s.w != nil && s.w.win != 0 {
		if screen := send(s.w.win, "screen"); screen != 0 && respondsTo(screen, "maximumFramesPerSecond") {
			return float64(sendInt(screen, "maximumFramesPerSecond"))
		}
	}
	return 0
}

// WideGamut reports whether the window's screen shows Display P3's colors,
// outside the sRGB gamut, as the screens of recent Macs do.
func (s *surface) WideGamut() bool {
	const displayGamutP3 = 2 // NSDisplayGamutP3
	if s.w == nil || s.w.win == 0 {
		return false
	}
	screen := send(s.w.win, "screen")
	return screen != 0 && respondsTo(screen, "canRepresentDisplayGamut:") && byte(send(screen, "canRepresentDisplayGamut:", displayGamutP3)) != 0
}

func (s *surface) PresentPixels(pix []byte, stride, width, height int) {
	if width <= 0 || height <= 0 || stride < width*4 || len(pix) < stride*(height-1)+width*4 {
		return
	}
	n := min(len(pix), stride*height)
	data, _, _ := purego.SyscallN(cfDataCreate, 0, uintptr(unsafe.Pointer(&pix[0])), uintptr(n))
	if data == 0 {
		return
	}
	defer cfRelease(data)
	provider, _, _ := purego.SyscallN(cgProviderCreate, data)
	if provider == 0 {
		return
	}
	defer purego.SyscallN(cgProviderRelease, provider)
	const bitmapInfo = 2 | 2<<12 // premultiplied alpha first, 32-bit little endian: BGRA
	img, _, _ := purego.SyscallN(cgImageCreate, uintptr(width), uintptr(height), 8, 32, uintptr(stride), cgColorSpaceSRGB, bitmapInfo, provider, 0, 0, 0)
	if img == 0 {
		return
	}
	defer purego.SyscallN(cgImageRelease, img)
	layer := send(s.view, "layer")
	msgSetFloat(layer, sel("setContentsScale:"), s.scale())
	send(layer, "setContents:", img)
}

// SyncCompositor diffs layer state cleanly with zero allocations and falls back
// to GPU rendering (returns false) for promoted layers until Darwin native
// NSVisualEffectView/CALayer promotion is implemented.
func (s *surface) SyncCompositor(layers []driver.CompositorLayer) bool {
	s.compState.Sync(layers)
	s.compAccepted = len(layers) == 0
	return s.compAccepted
}
