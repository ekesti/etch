//go:build darwin && !ios

package darwin

import (
	"sync"

	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

// An input region (SetInputRegion) lets the mouse through a window but
// where its rectangles are, as a desktop pet's window lets clicks through
// to the apps under it but on its character. AppKit has no such region:
// the window server hands a press to the window under it, and a window
// takes the mouse everywhere or nowhere (ignoresMouseEvents). Hit testing
// in the window (hitTest:) cannot help, since the window server already
// gave the press to the app: it never goes on to another app's window.
//
// So the window lets the mouse through while the pointer is outside the
// region, and takes it while the pointer is in it, switched as the
// pointer moves, before the press comes: a press then goes where the
// pointer is as it would through a region. The moves come from two
// monitors of the app's events, which only observe: the global one sees
// those the window server sends other apps, as while the window lets the
// mouse through, and the local one those this app gets, as while it takes
// it, which a tracking area of the content view, active always, asks for
// over the window when the app is not active. The pointer is read as it
// is now (mouseLocation), not where the event says it was, a move behind
// it. A button held keeps the window as it is, so that a drag that
// started on the character ends there, as one that started under the
// window ends there, and its release settles it
// (platform.LetsMouseThrough). A window moving or resizing under a still
// pointer, as a pet walking, follows it too (windowDidMove:,
// windowDidResize:), and so does a new region.
//
// The monitors exist while a window has a region: a global monitor of
// moves wakes the app at every move of the mouse over other apps.

const inputRegionPointerMask = nsEventMaskMouseMoved | nsEventMaskLeftMouseUp | nsEventMaskRightMouseUp | nsEventMaskOtherMouseUp

var (
	// inputRegionMoved is (*window).followPointer and inputRegionClosed
	// (*window).closeInputRegion once the app set an input region, for
	// what every app has, the window's delegate, cleanup and
	// SetIgnoreMouseEvents, to call.
	inputRegionMoved, inputRegionClosed func(w *window)

	regionSelOnce            sync.Once
	clsNSEvent               id
	selMouseLocation         objc.SEL
	selFrame                 objc.SEL
	selContentRectForFrame   objc.SEL
	selPressedMouseButtons   objc.SEL
	selSetIgnoresMouseEvents objc.SEL
)

func initRegionSelectors() {
	regionSelOnce.Do(func() {
		clsNSEvent = class("NSEvent")
		selMouseLocation = sel("mouseLocation")
		selFrame = sel("frame")
		selContentRectForFrame = sel("contentRectForFrameRect:")
		selPressedMouseButtons = sel("pressedMouseButtons")
		selSetIgnoresMouseEvents = sel("setIgnoresMouseEvents:")
	})
}

// regionTracking is the options of the tracking area that asks for the
// pointer's moves over a window with an input region: moves, active
// always, in the visible rect.
const regionTracking = 0x02 | 0x80 | 0x200

func (w *window) IgnoresMouseEvents() bool { return w.ignoreMouse }

func (w *window) SetIgnoreMouseEvents(v bool) {
	w.ignoreMouse = v
	w.ignoring = v
	send(w.win, "setIgnoresMouseEvents:", boolArg(v))
	if inputRegionMoved != nil {
		inputRegionMoved(w) // false gives the region back the mouse
	}
}

func (w *window) SetInputRegion(region []driver.Rect) {
	inputRegionMoved, inputRegionClosed = (*window).followPointer, (*window).closeInputRegion
	had := w.inputRegion != nil
	w.inputRegion = region
	switch {
	case region != nil && !had:
		w.regionTracking = msgInitMenuTrack(send(class("NSTrackingArea"), "alloc"), sel("initWithRect:options:owner:userInfo:"), NSRect{}, regionTracking, w.view, 0)
		send(w.view, "addTrackingArea:", uintptr(w.regionTracking))
	case region == nil && had:
		w.forgetInputRegion()
		if !w.ignoreMouse && w.ignoring {
			w.ignoring = false
			send(w.win, "setIgnoresMouseEvents:", boolArg(false))
		}
	}
	w.b.watchInputRegions()
	w.followPointer()
}

// forgetInputRegion removes the tracking area of the window's region.
func (w *window) forgetInputRegion() {
	if w.regionTracking != 0 {
		send(w.view, "removeTrackingArea:", uintptr(w.regionTracking))
		release(w.regionTracking)
		w.regionTracking = 0
	}
}

// closeInputRegion forgets the region of a window closing, which cleanup
// took out of the backend's windows, and the monitors once no window has
// one.
func (w *window) closeInputRegion() {
	if w.inputRegion != nil {
		w.forgetInputRegion()
		w.b.watchInputRegions()
	}
}

// followPointer lets the mouse through a window with an input region, or
// has it take the mouse, as the pointer is outside the region or in it.
func (w *window) followPointer() {
	if w.closed || w.ignoreMouse || w.inputRegion == nil {
		return
	}
	initRegionSelectors()
	p := msgPoint(clsNSEvent, selMouseLocation)
	c := msgRectToRect(w.win, selContentRectForFrame, msgRect(w.win, selFrame))
	held := sendSel0(clsNSEvent, selPressedMouseButtons) != 0
	// AppKit's y goes up from the bottom of the content.
	through := driver.LetsMouseThrough(w.inputRegion, p.X-c.Origin.X, c.Origin.Y+c.Size.Height-p.Y, held, w.ignoring)
	if through != w.ignoring {
		w.ignoring = through
		sendSel1(w.win, selSetIgnoresMouseEvents, boolArg(through))
	}
}

// watchInputRegions has the shared pointer monitor watch the pointer while a
// window has an input region, and removes it once none has.
func (b *Backend) watchInputRegions() {
	var wantMask uint64
	for _, w := range b.byNSWindow {
		if w.inputRegion != nil && !w.closed {
			wantMask = inputRegionPointerMask
			break
		}
	}
	thePointerMonitor.sync(wantMask, b.pointerMoved)
}

// pointerMoved has each window with an input region follow the pointer.
func (b *Backend) pointerMoved() {
	for _, w := range b.byNSWindow {
		if w.inputRegion != nil {
			w.followPointer()
		}
	}
}
