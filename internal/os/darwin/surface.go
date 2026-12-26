//go:build darwin && !ios

package darwin

import (
	"bytes"
	"image"
	pngenc "image/png"
	"strings"
	"structs"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/sys/transfer"
)

// The surface of a window that shows content Etch draws itself is a
// layer-backed view in place of the web view, inside the same content view,
// so that vibrancy, the traffic lights and a hidden title bar behave as
// with a page. It turns AppKit's events into surface events, is the text
// input client of input methods, and paces frames with a display link.

// nsRange is NSRange, for the text input methods.
type nsRange struct {
	_                structs.HostLayout
	Location, Length uint
}

// cgRect is an NSRect returned by a method implemented in Go.
type cgRect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}

const nsNotFound = uint(1<<63 - 1)

var (
	surfaceOnce       sync.Once
	cgColorSpaceSRGB  uintptr
	cgImageCreate     uintptr
	cgImageRelease    uintptr
	cgProviderCreate  uintptr
	cgProviderRelease uintptr
	cfDataCreate      uintptr
	// Read the keyboard type from each event, so an external ISO keyboard
	// does not inherit the built-in keyboard's ANSI mapping.
	cgEventGetIntegerValueField func(event uintptr, field uint32) int64
	kbGetLayoutType             func(keyboardType int16) uint32
	lmGetKbdType                func() uint8
)

func loadSurface() {
	surfaceOnce.Do(func() {
		cgImageCreate = mustDlsym(libCG, "CGImageCreate")
		cgImageRelease = mustDlsym(libCG, "CGImageRelease")
		cgProviderCreate = mustDlsym(libCG, "CGDataProviderCreateWithCFData")
		cgProviderRelease = mustDlsym(libCG, "CGDataProviderRelease")
		cfDataCreate = mustDlsym(libCF, "CFDataCreate")
		purego.RegisterLibFunc(&cgEventGetIntegerValueField, libCG, "CGEventGetIntegerValueField")
		purego.RegisterLibFunc(&kbGetLayoutType, libCarbon, "KBGetLayoutType")
		purego.RegisterLibFunc(&lmGetKbdType, libCarbon, "LMGetKbdType")
		p := mustDlsym(libCG, "kCGColorSpaceSRGB")
		name := **(**uintptr)(unsafe.Pointer(&p))
		cgColorSpaceSRGB, _, _ = purego.SyscallN(mustDlsym(libCG, "CGColorSpaceCreateWithName"), name)
		// An observer after Core Animation's counts the transactions it
		// committed (armPass).
		purego.RegisterLibFunc(&observerCreate, libCF, "CFRunLoopObserverCreate")
		purego.RegisterLibFunc(&addObserver, libCF, "CFRunLoopAddObserver")
		caPassCallout = purego.NewCallback(func(observer, activity, info uintptr) {
			caPass++
			caPassArmed = false
		})
	})
}

type surface struct {
	w        *window
	view     id
	metal    id
	tracking id
	link     id // CADisplayLink (macOS 14), nil before
	// The display link runs while frames follow each other (linkRunning),
	// and due is whether its next tick draws one. Without a display link,
	// a timer paces frames at the display's rate: timing is true while
	// one is due. lastFrame is when the last frame began, and framePass
	// the pass of the run loop that drew it (caPass); resized tells that
	// the view changed size or scale since.
	linkRunning bool
	due         bool
	idleTicks   uint8
	customFPS   float64
	// deferred tells that the content left the last paced frame to draw
	// later (FrameNow): the link keeps running meanwhile. soon tells that
	// a frame waits for the backend's queue (drawSoon), asked for while
	// frameSeq == soonSeq, and drawn that the content's first frame
	// reached the surface (FirstFrame).
	deferred     bool
	timing       bool
	soon         bool
	inFrame      bool
	drawn        bool
	resized      bool
	liveResizing bool
	bg           driver.Color
	hasBg        bool
	lastFrame    time.Time
	frameSeq     uint64
	soonSeq      uint64
	framePass    uint64
	cursor       driver.Cursor
	inside       bool
	swipe        swipeTrack
	// secondaryClick is set while the primary button is down for a secondary
	// click: a Control-click, or a press of the secondary button that an event
	// tap posted again as a primary one.
	secondaryClick bool
	buttons        uint8

	// input is the state of the text input with the keyboard; blurred keeps
	// the last active state while the window lost key status (for example
	// when the macOS Character Viewer panel opens) but this view is still
	// first responder, so NSTextInputClient queries and insertText: still
	// reach the focused text element. marked is the input method's
	// composition and markedSel its selection in it.
	input     driver.TextInputState
	blurred   driver.TextInputState
	marked    string
	markedSel nsRange
	keyDown   bool // in interpretKeyEvents: text typed with the key
	// forced is whether the press now deepened to a force click has looked
	// up what it is on, so the Look Up AppKit may send with it does not
	// look it up again.
	forced bool
	// withheld is the key keyDown: kept from the content while the input
	// method composed, or Backspace, during interpretKeyEvents:
	// doCommandBySelector: sends it if the input method ends the
	// composition and passes the key on.
	withheld    driver.SurfaceEvent
	hasWithheld bool
	// refused: the content left the composition set in
	// interpretKeyEvents, given up once it returns.
	refused bool

	// Accessibility: whether the content describes its frames, the last
	// tree, the elements of its nodes and those at the top (an NSArray).
	accessOn        bool
	accessLastQuery atomic.Int64
	accessTimer     *time.Timer
	access          driver.AccessTree
	elements        map[uint64]*accessElement
	topLevel        id
	topIDs          []uint64
	updating        bool
	accessPending   *driver.AccessTree
	accessDead      bool
	accessNow       func() time.Time
	accessVoiceOver func() bool
	accessScratch   accessScratch
	dataDrag        *macDataSource
	dragOperation   transfer.Operation
	// Host presentation, opacity, residency, and compositor state (surface_host.go).
	wantOpaque   bool
	opaque       bool
	opaqueSet    bool
	metalOwned   bool
	residency    driver.ResidencyTier
	compState    driver.CompositorState
	compAccepted bool
	overlayRoot  id
	overlays     map[uint64]*darwinOverlay
	// placed are where the content shows the window's embedded views under
	// it (embed.go). placedCovers is the flat scratch backing cloned Covers.
	// hasPointer/pointerX/pointerY track the last observed pointer position in
	// surface DIPs so PlaceViews can un-hover views covered while stationary.
	placed       []driver.ViewPlacement
	placedCovers []driver.RectF
	placedHeight float64
	placedInit   bool
	hasPointer   bool
	pointerX     float64
	pointerY     float64

	idleTimer   id
	idleTimerFn func()
}

func (w *window) createSurface(content NSRect) {
	loadSurface()
	s := &surface{w: w}
	s.view = msgInitRect(send(class("EtchSurfaceView"), "alloc"), sel("initWithFrame:"), NSRect{Size: content.Size})
	const nsViewLayerContentsPlacementTopLeft = 11
	send(s.view, "setWantsLayer:", 1)
	send(s.view, "setLayerContentsRedrawPolicy:", 2) // on setNeedsDisplay
	send(s.view, "setLayerContentsPlacement:", nsViewLayerContentsPlacementTopLeft)
	send(s.view, "setAutoresizingMask:", nsViewWidthHeightSizable)
	// Tracking for hover, inside the visible part of the view.
	options := uint(0x01 | 0x02 | 0x04 | 0x40 | 0x200) // entered/exited, moved, cursor update, active app, visible rect
	if w.opts.Panel || w.opts.Flyout != nil {
		options = options&^0x40 | 0x80 // active always: panels and flyouts never make the app active
	}
	s.tracking = msgInitMenuTrack(send(class("NSTrackingArea"), "alloc"), sel("initWithRect:options:owner:userInfo:"), NSRect{}, options, s.view, 0)
	send(s.view, "addTrackingArea:", uintptr(s.tracking))
	if respondsTo(s.view, "displayLinkWithTarget:selector:") {
		s.link = retain(send(s.view, "displayLinkWithTarget:selector:", uintptr(s.view), uintptr(sel("etchTick:"))))
		send(s.link, "setPaused:", 1)
		send(s.link, "addToRunLoop:forMode:", uintptr(send(class("NSRunLoop"), "mainRunLoop")), kCFRunLoopCommonModes)
	}
	// Files dragged from other apps.
	send(s.view, "registerForDraggedTypes:", uintptr(nsArray(nsString("public.file-url"))))
	w.surface = s
	w.b.bySurface[s.view] = s
	w.b.watchCommandKeyUps()
}

// commandKeyUps is the monitor of the app's events that gives a surface
// the keys let go of while Command is held, which NSApplication's
// sendEvent: keeps from the key window, as it takes them for key
// equivalents: the content would hold them on (Context.KeyDown). It is
// made once, with the first surface.
var commandKeyUps id

func (b *Backend) watchCommandKeyUps() {
	if commandKeyUps != 0 {
		return
	}
	const mask = 1 << 11 // NSEventMaskKeyUp
	blk := newBlock(func(_ objc.Block, ev id) id {
		mods := eventMods(ev)
		if mods&driver.ModSuper == 0 {
			return ev
		}
		s := b.bySurface[send(send(ev, "window"), "firstResponder")]
		if s == nil {
			return ev
		}
		s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: eventKey(ev), PhysicalKey: physicalKey(ev), Code: eventKeyCode(ev), Mods: mods})
		return 0
	})
	commandKeyUps = retain(send(class("NSEvent"), "addLocalMonitorForEventsMatchingMask:handler:", mask, uintptr(blk)))
}

func (s *surface) destroy() {
	s.CancelIdleTimer()
	s.CancelDataDrag()
	if s.link != 0 {
		send(s.link, "invalidate")
		release(s.link)
		s.link = 0
		s.linkRunning = false
	}
	if s.metal != 0 {
		if s.metalOwned {
			send(s.metal, "removeFromSuperlayer")
		}
		release(s.metal)
		s.metal = 0
		s.metalOwned = false
	}
	s.compState.Reset()
	s.compAccepted = false
	s.destroyOverlays()
	s.destroyAccess()
	send(s.view, "removeTrackingArea:", uintptr(s.tracking))
	release(s.tracking)
	delete(s.w.b.bySurface, s.view)
	release(s.view)
}

// Surface returns the surface of a window created with
// WindowOptions.Surface.
func (w *window) Surface() driver.Surface {
	if w.surface == nil {
		return nil
	}
	return w.surface
}

var cursorSelectors = map[driver.Cursor]string{
	driver.CursorDefault:    "arrowCursor",
	driver.CursorPointer:    "pointingHandCursor",
	driver.CursorText:       "IBeamCursor",
	driver.CursorMove:       "openHandCursor",
	driver.CursorResizeEW:   "resizeLeftRightCursor",
	driver.CursorResizeNS:   "resizeUpDownCursor",
	driver.CursorNotAllowed: "operationNotAllowedCursor",
	driver.CursorCrosshair:  "crosshairCursor",
	driver.CursorGrab:       "openHandCursor",
	driver.CursorGrabbing:   "closedHandCursor",
	driver.CursorResizeN:    "resizeUpCursor",
	driver.CursorResizeE:    "resizeRightCursor",
	driver.CursorResizeS:    "resizeDownCursor",
	driver.CursorResizeW:    "resizeLeftCursor",
	// macOS 15 has cursors for columns and rows.
	driver.CursorResizeColumn: "columnResizeCursor",
	driver.CursorResizeRow:    "rowResizeCursor",
	driver.CursorVerticalText: "IBeamCursorForVerticalLayout",
	driver.CursorCopy:         "dragCopyCursor",
	driver.CursorAlias:        "dragLinkCursor",
	driver.CursorContextMenu:  "contextualMenuCursor",
	driver.CursorNoDrop:       "operationNotAllowedCursor",
	// AppKit's _moveCursor raises an exception on macOS 27, though NSCursor
	// implements it: the open hand is the nearest of AppKit's.
	driver.CursorAllScroll: "openHandCursor",
	// AppKit's own, which it keeps private, as WebKit uses them.
	driver.CursorProgress: "busyButClickableCursor",
	driver.CursorWait:     "_waitCursor",
	driver.CursorHelp:     "_helpCursor",
	driver.CursorZoomIn:   "_zoomInCursor",
	driver.CursorZoomOut:  "_zoomOutCursor",
	driver.CursorCell:     "_cellCursor",
}

// cursorFallbacks are the cursors of older macOS for those it lacks, and
// the nearest public ones for the private ones that may go away.
var cursorFallbacks = map[driver.Cursor]string{
	driver.CursorResizeColumn: "resizeLeftRightCursor",
	driver.CursorResizeRow:    "resizeUpDownCursor",
	driver.CursorWait:         "busyButClickableCursor",
	driver.CursorCell:         "crosshairCursor",
}

var contextSelectors = map[string]string{
	"cut:": "cut", "copy:": "copy", "paste:": "paste", "pasteAsPlainText:": "pasteAndMatchStyle",
	"delete:": "delete", "selectAll:": "selectAll", "undo:": "undo", "redo:": "redo",
}

// applyCursor sets the content's cursor, unless the pointer is over an
// embedded view.
func (s *surface) applyCursor() {
	if len(s.placed) > 0 && s.w != nil && s.w.win != 0 && s.view != 0 {
		p := msgPoint(class("NSEvent"), sel("mouseLocation"))
		inWindow := msgRectToRect(s.w.win, sel("convertRectFromScreen:"), NSRect{Origin: p})
		local := msgPointFromView(s.view, sel("convertPoint:fromView:"), inWindow.Origin, 0)
		if s.viewAt(local.X, local.Y) != nil {
			return
		}
	}
	send(nsCursor(s.cursor), "set")
}

// nsCursor returns the NSCursor of c. The diagonal resize cursors are the
// frame resize cursors of macOS 15, else AppKit's own older ones.
func nsCursor(c driver.Cursor) id {
	cls := class("NSCursor")
	if c == driver.CursorResizeNWSE || c == driver.CursorResizeNESW {
		corner, older := uintptr(1|2), "_windowResizeNorthWestSouthEastCursor" // top left
		if c == driver.CursorResizeNESW {
			corner, older = 1|8, "_windowResizeNorthEastSouthWestCursor" // top right
		}
		if respondsTo(cls, "frameResizeCursorFromPosition:inDirections:") {
			if cur := send(cls, "frameResizeCursorFromPosition:inDirections:", corner, 1|2); cur != 0 { // inward and outward
				return cur
			}
		}
		if respondsTo(cls, older) {
			if cur := send(cls, older); cur != 0 {
				return cur
			}
		}
	}
	if c == driver.CursorNone {
		return noCursor()
	}
	name, ok := cursorSelectors[c]
	if !ok {
		name = "arrowCursor"
	}
	if !hasCursor(cls, name) {
		if name, ok = cursorFallbacks[c]; !ok || !hasCursor(cls, name) {
			name = "arrowCursor"
		}
	}
	return send(cls, name)
}

// hasCursor reports whether NSCursor has the class method name. AppKit's
// private cursors (named with a leading underscore) must be among the
// methods NSCursor itself implements, which macOS 27 lacks _waitCursor
// and _cellCursor of: sending a selector it lacks raises an exception
// that ends the app.
func hasCursor(cls id, name string) bool {
	if !strings.HasPrefix(name, "_") {
		return respondsTo(cls, name)
	}
	ownCursorsOnce.Do(func() {
		var copyMethods func(cls uintptr, n *uint32) unsafe.Pointer
		var methodName func(m uintptr) objc.SEL
		var getClass func(obj id) uintptr
		var free func(p unsafe.Pointer)
		purego.RegisterLibFunc(&copyMethods, libObjC, "class_copyMethodList")
		purego.RegisterLibFunc(&methodName, libObjC, "method_getName")
		purego.RegisterLibFunc(&getClass, libObjC, "object_getClass")
		purego.RegisterLibFunc(&free, purego.RTLD_DEFAULT, "free")
		var n uint32
		list := copyMethods(getClass(cls), &n)
		if list == nil {
			return
		}
		ownCursors = map[objc.SEL]bool{}
		for _, m := range unsafe.Slice((*uintptr)(list), n) {
			ownCursors[methodName(m)] = true
		}
		free(list)
	})
	return ownCursors[sel(name)]
}

// ownCursors are the class methods NSCursor implements itself (hasCursor).
var (
	ownCursorsOnce sync.Once
	ownCursors     map[objc.SEL]bool
)

var hiddenCursor id

// noCursor returns a cursor of a transparent image, which hides the
// pointer while it is over the view, unlike NSCursor's hide, which hides
// it everywhere until unhidden.
func noCursor() id {
	if hiddenCursor == 0 {
		// A PNG of one transparent pixel.
		var png bytes.Buffer
		if err := pngenc.Encode(&png, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
			return send(class("NSCursor"), "arrowCursor")
		}
		b := png.Bytes()
		withPool(func() {
			data := send(class("NSData"), "dataWithBytes:length:", uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
			img := send(send(class("NSImage"), "alloc"), "initWithData:", uintptr(data))
			hiddenCursor = msgInitIDPoint(send(class("NSCursor"), "alloc"), sel("initWithImage:hotSpot:"), img, NSPoint{})
			send(img, "release")
		})
	}
	return hiddenCursor
}

func (s *surface) SetCursor(c driver.Cursor) {
	s.cursor = c
	if s.inside {
		s.applyCursor()
	}
}

func (s *surface) SetTextInput(t driver.TextInputState) {
	if t.Active {
		s.blurred = driver.TextInputState{}
	}
	if s.input.Client != t.Client && s.input.Active {
		s.discardComposition()
	}
	if s.input.Active && t.Active && t.NoInputMethod && !s.input.NoInputMethod {
		// Input methods turned off give up what they composed.
		s.discardComposition()
	}
	if s.input.Active && !t.Active && s.marked != "" {
		s.discardComposition()
	}
	moved := t.Active != s.input.Active || t.Caret != s.input.Caret
	s.input = t
	if t.Active && moved {
		send(send(s.view, "inputContext"), "invalidateCharacterCoordinates")
	}
}

// surfaceKeyChanged tells the content of a window that became or ceased
// to be the key window that its surface gained or lost the keyboard, as
// focus events do on the other platforms: AppKit tells views only when
// the first responder changes.
func (w *window) surfaceKeyChanged(key bool) {
	s := w.surface
	if s == nil || send(w.win, "firstResponder") != s.view {
		return
	}
	if key {
		s.blurred = driver.TextInputState{}
		s.send(driver.SurfaceEvent{Kind: driver.SurfaceFocus})
		return
	}
	prev := s.input
	s.send(driver.SurfaceEvent{Kind: driver.SurfaceBlur})
	if prev.Active && !s.input.Active {
		s.blurred = prev
	}
}

func (s *surface) send(ev driver.SurfaceEvent) driver.EventOutcome {
	if s.w.closed || s.w.h == nil {
		return driver.OutcomeIgnored
	}
	if ev.Timestamp == 0 {
		ev.Timestamp = driver.MonotonicNow()
	}
	return s.w.h.SurfaceEvent(ev)
}

func darwinScrollPhase(phase int) driver.ScrollPhase {
	switch {
	case phase&0x20 != 0: // NSEventPhaseMayBegin
		return driver.ScrollPhaseMayBegin
	case phase&0x01 != 0: // NSEventPhaseBegan
		return driver.ScrollPhaseBegan
	case phase&0x08 != 0: // NSEventPhaseEnded
		return driver.ScrollPhaseEnded
	case phase&0x10 != 0: // NSEventPhaseCancelled
		return driver.ScrollPhaseCancelled
	case phase&0x06 != 0: // NSEventPhaseStationary | NSEventPhaseChanged
		return driver.ScrollPhaseChanged
	default:
		return driver.ScrollPhaseNone
	}
}

func scrollWheel(s *surface, ev id) {
	x, y := s.location(ev)
	dx, dy := msgFloat(ev, sel("scrollingDeltaX")), msgFloat(ev, sel("scrollingDeltaY"))
	precise := sendBool(ev, "hasPreciseScrollingDeltas")
	momPhase := sendInt(ev, "momentumPhase")
	momentum := momPhase != 0
	if !precise {
		// A mouse wheel scrolls by lines: 40 DIPs, as in browsers.
		dx, dy = dx*40, dy*40
	}
	phase := 0
	if precise && !momentum {
		phase = sendInt(ev, "phase")
	}
	scrollPhase := darwinScrollPhase(phase)
	if momentum {
		scrollPhase = darwinScrollPhase(momPhase)
	}
	swipe := s.swipe.swiping(phase)
	mods := eventMods(ev)
	taken := s.send(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		X:           x,
		Y:           y,
		DX:          -dx,
		DY:          -dy,
		Precise:     precise,
		Momentum:    momentum,
		Swipe:       swipe,
		ScrollPhase: scrollPhase,
		Buttons:     s.buttons,
		Mods:        mods,
	}).Consumed()
	if !swipe {
		return
	}
	// A two-finger swipe nothing scrolled sideways goes back or forward,
	// as the side buttons do.
	if back, ok := s.swipe.scroll(phase, dx, dy, taken); ok {
		s.sideButton(driver.PointerDown, back, mods)
		s.sideButton(driver.PointerUp, back, mods)
	}
}

func eventMods(ev id) driver.Modifiers {
	flags := uint(send(ev, "modifierFlags"))
	var m driver.Modifiers
	if flags&(1<<17) != 0 {
		m |= driver.ModShift
	}
	if flags&(1<<18) != 0 {
		m |= driver.ModCtrl
	}
	if flags&(1<<19) != 0 {
		m |= driver.ModAlt
	}
	if flags&(1<<20) != 0 {
		m |= driver.ModSuper
	}
	return m
}

// location returns where a mouse event happened, in the view's flipped
// coordinates.
func (s *surface) location(ev id) (float64, float64) {
	p := msgPointFromView(s.view, sel("convertPoint:fromView:"), msgPoint(ev, sel("locationInWindow")), 0)
	return p.X, p.Y
}

// sideButton sends a mouse's back or forward button pressed or released
// as KeyBack or KeyForward.
func (s *surface) sideButton(kind driver.SurfaceEventKind, back bool, mods driver.Modifiers) {
	k := driver.KeyForward
	if back {
		k = driver.KeyBack
	}
	switch kind {
	case driver.PointerDown:
		s.send(driver.SurfaceEvent{Kind: driver.KeyPressed, Key: k, Mods: mods})
	case driver.PointerUp:
		s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: k, Mods: mods})
	}
}

// swipeBack reports whether a swipe of deltaX goes back, as Safari and
// WebKit read swipeWithEvent:'s deltaX: positive, a swipe to the left,
// goes back, negative forward; ok is false for a vertical swipe.
func swipeBack(deltaX float64) (back, ok bool) {
	switch {
	case deltaX > 0:
		return true, true
	case deltaX < 0:
		return false, true
	}
	return false, false
}

func (s *surface) mouse(kind driver.SurfaceEventKind, ev id, button int) {
	x, y := s.location(ev)
	s.mouseAt(kind, ev, button, x, y)
}

func (s *surface) mouseAt(kind driver.SurfaceEventKind, ev id, button int, x, y float64) {
	pointer, pressure := mouseDevice(ev)
	if kind == driver.PointerDown {
		s.buttons |= 1 << uint(min(max(button, 0), 7))
	} else if kind == driver.PointerUp {
		s.buttons &^= 1 << uint(min(max(button, 0), 7))
	}
	var clicks int
	if kind == driver.PointerDown || kind == driver.PointerUp {
		clicks = sendInt(ev, "clickCount")
	}
	s.send(driver.SurfaceEvent{
		Kind:     kind,
		X:        x,
		Y:        y,
		Button:   button,
		Buttons:  s.buttons,
		Clicks:   clicks,
		Mods:     eventMods(ev),
		Pointer:  pointer,
		Pressure: pressure,
	})
}

// mouseDevice returns the device of a mouse event, by its subtype, and its
// pressure: a tablet's pen (NSEventSubtypeTabletPoint, or
// TabletProximity as it comes near), whose pressure AppKit tells, or a
// touch (NSEventSubtypeTouch). A mouse's pressure, 1 while a button is
// down, and a Force Touch trackpad's, are left out: the content gives
// devices without pressure Pointer Events' 0.5.
func mouseDevice(ev id) (driver.PointerKind, float64) {
	switch int16(sendInt(ev, "subtype")) {
	case 1: // NSEventSubtypeTabletPoint
		return driver.PointerPen, float64(msgFloat32(ev, sel("pressure")))
	case 2: // NSEventSubtypeTabletProximity
		return driver.PointerPen, 0
	case 3: // NSEventSubtypeTouch
		return driver.PointerTouch, 0
	}
	return driver.PointerMouse, 0
}

// tabletPoint sends a tablet's pen pressing harder or softer between its
// moves, which AppKit sends as tablet events of their own (tabletPoint:),
// as a move where the pointer is.
func (s *surface) tabletPoint(ev id) {
	p := msgPoint(class("NSEvent"), sel("mouseLocation"))
	inWindow := msgRectToRect(s.w.win, sel("convertRectFromScreen:"), NSRect{Origin: p})
	local := msgPointFromView(s.view, sel("convertPoint:fromView:"), inWindow.Origin, 0)
	pressure := float64(msgFloat32(ev, sel("pressure")))
	s.send(driver.SurfaceEvent{Kind: driver.PointerMove, X: local.X, Y: local.Y, Buttons: s.buttons, Mods: eventMods(ev), Pointer: driver.PointerPen, Pressure: pressure})
}

// macKeys maps virtual key codes that do not type a character.
var macKeys = map[uint16]driver.Key{
	0x24: driver.KeyEnter, 0x4C: driver.KeyEnter, 0x30: driver.KeyTab, 0x31: driver.KeySpace,
	0x33: driver.KeyBackspace, 0x35: driver.KeyEscape, 0x75: driver.KeyDelete, 0x72: driver.KeyInsert,
	0x73: driver.KeyHome, 0x77: driver.KeyEnd, 0x74: driver.KeyPageUp, 0x79: driver.KeyPageDown,
	0x7B: driver.KeyLeft, 0x7C: driver.KeyRight, 0x7D: driver.KeyDown, 0x7E: driver.KeyUp,
	0x7A: driver.KeyF1, 0x78: driver.KeyF2, 0x63: driver.KeyF3, 0x76: driver.KeyF4,
	0x60: driver.KeyF5, 0x61: driver.KeyF6, 0x62: driver.KeyF7, 0x64: driver.KeyF8,
	0x65: driver.KeyF9, 0x6D: driver.KeyF10, 0x67: driver.KeyF11, 0x6F: driver.KeyF12,
	0x6E: driver.KeyContextMenu,
}

func eventKey(ev id) driver.Key {
	code := uint16(send(ev, "keyCode"))
	if k, ok := macKeys[code]; ok {
		return k
	}
	chars := goString(send(ev, "charactersIgnoringModifiers"))
	for _, r := range chars {
		return driver.KeyForRune(r)
	}
	return driver.KeyUnknown
}

// ansiKeys maps virtual key codes (Carbon's kVK_ANSI_*) to the key at that
// position of an ANSI US keyboard.
var ansiKeys = map[uint16]driver.Key{
	0x00: driver.KeyA, 0x01: driver.KeyS, 0x02: driver.KeyD, 0x03: driver.KeyF,
	0x04: driver.KeyH, 0x05: driver.KeyG, 0x06: driver.KeyZ, 0x07: driver.KeyX,
	0x08: driver.KeyC, 0x09: driver.KeyV, 0x0B: driver.KeyB, 0x0C: driver.KeyQ,
	0x0D: driver.KeyW, 0x0E: driver.KeyE, 0x0F: driver.KeyR, 0x10: driver.KeyY,
	0x11: driver.KeyT, 0x1F: driver.KeyO, 0x20: driver.KeyU, 0x22: driver.KeyI,
	0x23: driver.KeyP, 0x25: driver.KeyL, 0x26: driver.KeyJ, 0x28: driver.KeyK,
	0x2D: driver.KeyN, 0x2E: driver.KeyM,
	0x12: driver.Key1, 0x13: driver.Key2, 0x14: driver.Key3, 0x15: driver.Key4,
	0x16: driver.Key6, 0x17: driver.Key5, 0x19: driver.Key9, 0x1A: driver.Key7,
	0x1C: driver.Key8, 0x1D: driver.Key0,
	0x18: driver.KeyEqual, 0x1B: driver.KeyMinus, 0x1E: driver.KeyBracketRight,
	0x21: driver.KeyBracketLeft, 0x27: driver.KeyQuote, 0x29: driver.KeySemicolon,
	0x2A: driver.KeyBackslash, 0x2B: driver.KeyComma, 0x2C: driver.KeySlash,
	0x2F: driver.KeyPeriod, 0x32: driver.KeyBackquote,
}

// keyAtCode returns the key a virtual key code stands for by position:
// the non-text keys of macKeys, then the ANSI US letter, digit and
// punctuation keys.
func keyAtCode(code uint16) driver.Key {
	if k, ok := macKeys[code]; ok {
		return k
	}
	return ansiKeys[code]
}

const (
	macISOSectionCode = 0x0A
	macANSIGraveCode  = 0x32
	macISOLayoutType  = 0x49534F20 // Carbon's kKeyboardISO ('ISO ')
)

func keyAtCodeForLayout(code uint16, layoutType uint32) driver.Key {
	if layoutType == macISOLayoutType {
		// On ISO keyboards the key left of 1 is kVK_ISO_Section, while
		// kVK_ANSI_Grave is the extra key beside the left Shift.
		switch code {
		case macISOSectionCode:
			return driver.KeyBackquote
		case macANSIGraveCode:
			return driver.KeyUnknown // No key for ISO's extra key in platform.Key.
		}
	}
	return keyAtCode(code)
}

// physicalKey returns the ANSI US key at the event's physical position,
// independent of the current input source. Only the grave key differs on ISO.
func physicalKey(ev id) driver.Key {
	code := uint16(send(ev, "keyCode"))
	if code != macISOSectionCode && code != macANSIGraveCode {
		return keyAtCode(code)
	}
	return keyAtCodeForLayout(code, eventLayoutType(ev))
}

// eventLayoutType returns the layout type of the keyboard of a key event.
func eventLayoutType(ev id) uint32 {
	var keyboardType int16
	if cgEvent := send(ev, "CGEvent"); cgEvent != 0 {
		keyboardType = int16(cgEventGetIntegerValueField(uintptr(cgEvent), 10)) // kCGKeyboardEventKeyboardType
	}
	if keyboardType == 0 { // Synthetic NSEvents can lack a keyboard type.
		keyboardType = int16(lmGetKbdType())
	}
	return kbGetLayoutType(keyboardType)
}

// keyCodeForLayout returns the key by position of a virtual key code: an ISO
// keyboard swaps the codes of the key left of 1 and the extra key beside the
// left Shift, as keyAtCodeForLayout tells.
func keyCodeForLayout(code uint16, layoutType uint32) driver.KeyCode {
	if layoutType == macISOLayoutType {
		switch code {
		case macISOSectionCode:
			return driver.CodeBackquote
		case macANSIGraveCode:
			return driver.CodeIntlBackslash
		}
	}
	return driver.KeyCodeForMac(code)
}

// eventKeyCode returns the key by position of a key event.
func eventKeyCode(ev id) driver.KeyCode {
	code := uint16(send(ev, "keyCode"))
	if code != macISOSectionCode && code != macANSIGraveCode {
		return driver.KeyCodeForMac(code)
	}
	return keyCodeForLayout(code, eventLayoutType(ev))
}

// flagsChanged sends the key of a flagsChanged: event, which tells of a
// modifier or Caps Lock going down or up, by position.
func (s *surface) flagsChanged(ev id) {
	code, down := driver.MacFlagsChanged(uint16(send(ev, "keyCode")), uint(send(ev, "modifierFlags")))
	if code == driver.CodeUnknown {
		return
	}
	mods := eventMods(ev)
	if code == driver.CodeCapsLock {
		// Told of once for each change of the lock, not as the key moves.
		s.send(driver.SurfaceEvent{Kind: driver.RawKeyPressed, Code: code, Mods: mods})
		s.send(driver.SurfaceEvent{Kind: driver.RawKeyReleased, Code: code, Mods: mods})
		return
	}
	kind := driver.RawKeyReleased
	if down {
		kind = driver.RawKeyPressed
	}
	s.send(driver.SurfaceEvent{Kind: kind, Code: code, Mods: mods})
}

// stringOf returns the text of an NSString or NSAttributedString. Other
// objects with a stringValue (an NSNumber set as an AXValue) give that text,
// and anything else gives "".
func stringOf(obj id) string {
	if obj == 0 {
		return ""
	}
	if respondsTo(obj, "string") {
		obj = send(obj, "string")
	} else if !respondsTo(obj, "UTF8String") && respondsTo(obj, "stringValue") {
		obj = send(obj, "stringValue")
	}
	if !respondsTo(obj, "UTF8String") {
		return ""
	}
	return goString(obj)
}

// runesBefore converts a UTF-16 offset in s into a rune offset.
func runesBefore(s string, units int) int {
	u := utf16.Encode([]rune(s))
	units = max(0, min(units, len(u)))
	return len(utf16.Decode(u[:units]))
}

func (b *Backend) surfaceOf(view id) *surface {
	s := b.bySurface[view]
	if s == nil || s.w.closed {
		return nil
	}
	return s
}

func registerSurfaceClass() {
	if hasClass("EtchSurfaceView") {
		return
	}
	registerDataDragClasses()
	b := func() *Backend { return theBackend }
	mouse := func(kind driver.SurfaceEventKind, button int) func(id, objc.SEL, id) {
		return func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			btn := button
			switch {
			case button == 2:
				n := sendInt(ev, "buttonNumber")
				if n == 3 || n == 4 {
					// The side buttons go back and forward, as keys do.
					s.sideButton(kind, n == 3, eventMods(ev))
					return
				}
				btn = min(n, 2)
			case button == 0 && kind == driver.PointerDown:
				// A Control-click is a secondary click, until its release, as
				// is a press that keeps the secondary button's number: data loss
				// prevention agents tap the secondary button's events and post
				// them again as the primary button's.
				s.secondaryClick = eventMods(ev)&driver.ModCtrl != 0 || sendInt(ev, "buttonNumber") == 1
			}
			if button == 0 && s.secondaryClick {
				btn = 1
			}
			if kind == driver.PointerDown {
				if btn == 0 {
					// Native UI's drag regions drag the window
					// (StartDrag), and its data drags start with the
					// press.
					s.w.pressedLeft(ev)
				}
				send(s.w.win, "makeFirstResponder:", uintptr(self))
			}
			s.mouse(kind, ev, btn)
			if kind == driver.PointerUp && button == 0 {
				s.secondaryClick = false
			}
		}
	}
	command := func(name string) objc.MethodDef {
		return method(name+":", func(self id, _ objc.SEL, sender id) {
			if s := b().surfaceOf(self); s != nil {
				// The Edit menu's key, as Command+V, repeats while held:
				// shortcuts that take the command tell (ShortcutRepeated).
				ev := send(s.w.b.app, "currentEvent")
				repeat := ev != 0 && sendInt(ev, "type") == 10 && sendBool(ev, "isARepeat") // NSEventTypeKeyDown
				s.send(driver.SurfaceEvent{Kind: driver.SurfaceCommand, Text: name, Repeat: repeat})
			}
		})
	}
	dragged := func(self id, _ objc.SEL, info id) uint {
		s := b().surfaceOf(self)
		if s == nil {
			return 0
		}
		return s.nativeDataOperation(info)
	}
	methods := []objc.MethodDef{
		// Files dragged from other apps.
		method("draggingEntered:", dragged),
		method("draggingUpdated:", dragged),
		method("draggingExited:", func(self id, _ objc.SEL, info id) {
			if s := b().surfaceOf(self); s != nil {
				s.dragExited(info)
			}
		}),
		method("prepareForDragOperation:", func(self id, _ objc.SEL, info id) bool { return true }),
		method("performDragOperation:", func(self id, _ objc.SEL, info id) bool {
			s := b().surfaceOf(self)
			if s == nil {
				return false
			}
			return s.nativeDataEvent(info, driver.DataDrop)
		}),
		method("concludeDragOperation:", func(self id, _ objc.SEL, info id) {}),
	}
	classDef("EtchSurfaceView", "NSView", []string{"NSTextInputClient"}, append(append(methods, accessViewMethods()...), []objc.MethodDef{
		method("isFlipped", func(self id, _ objc.SEL) bool { return true }),
		// The pointer goes through to the embedded views under the surface
		// where the content shows them (embed.go).
		method("hitTest:", func(self id, cmd objc.SEL, p NSPoint) id {
			if s := b().surfaceOf(self); s != nil && len(s.placed) > 0 {
				local := msgPointFromView(self, sel("convertPoint:fromView:"), p, send(self, "superview"))
				if s.viewAt(local.X, local.Y) != nil {
					return 0
				}
			}
			return sendSuperPoint(self, "EtchSurfaceView", cmd, p)
		}),
		method("acceptsFirstResponder", func(self id, _ objc.SEL) bool { return true }),
		method("acceptsFirstMouse:", func(self id, _ objc.SEL, ev id) bool {
			s := b().surfaceOf(self)
			return s == nil || !s.w.opts.ConsumeActivationClick
		}),
		method("mouseDownCanMoveWindow", func(self id, _ objc.SEL) bool { return false }),
		method("wantsUpdateLayer", func(self id, _ objc.SEL) bool { return true }),
		method("updateLayer", func(self id, _ objc.SEL) {
			if s := b().surfaceOf(self); s != nil {
				s.handleUpdateLayer()
			}
		}),
		method("etchTick:", func(self id, _ objc.SEL, link id) {
			s := b().surfaceOf(self)
			if s == nil {
				send(link, "setPaused:", 1)
				return
			}
			s.handleDisplayLinkTick(link)
		}),
		method("etchTimer:", func(self id, _ objc.SEL, timer id) {
			// A closed window's view lives until its timer fires.
			if s := b().surfaceOf(self); s != nil {
				s.handleTimerTick()
			}
		}),
		method("etchIdleTimer:", func(self id, _ objc.SEL, timer id) {
			if s := b().surfaceOf(self); s != nil {
				s.handleIdleTimerTick(timer)
			}
		}),
		method("setFrameSize:", func(self id, cmd objc.SEL, size NSSize) {
			sendSuperSize(self, "EtchSurfaceView", cmd, size)
			if s := b().surfaceOf(self); s != nil {
				s.handleResize()
			}
		}),
		method("viewWillStartLiveResize", func(self id, cmd objc.SEL) {
			sendSuper(self, "EtchSurfaceView", cmd)
			if s := b().surfaceOf(self); s != nil {
				s.handleWillStartLiveResize()
			}
		}),
		method("viewDidEndLiveResize", func(self id, cmd objc.SEL) {
			sendSuper(self, "EtchSurfaceView", cmd)
			if s := b().surfaceOf(self); s != nil {
				s.handleDidEndLiveResize()
			}
		}),
		method("viewDidChangeBackingProperties", func(self id, cmd objc.SEL) {
			sendSuper(self, "EtchSurfaceView", cmd)
			if s := b().surfaceOf(self); s != nil {
				s.handleResize()
			}
		}),
		method("becomeFirstResponder", func(self id, _ objc.SEL) bool {
			if s := b().surfaceOf(self); s != nil {
				s.send(driver.SurfaceEvent{Kind: driver.SurfaceFocus})
			}
			return true
		}),
		method("resignFirstResponder", func(self id, _ objc.SEL) bool {
			if s := b().surfaceOf(self); s != nil {
				s.buttons = 0
				s.secondaryClick = false
				s.blurred = driver.TextInputState{}
				s.send(driver.SurfaceEvent{Kind: driver.SurfaceBlur})
			}
			return true
		}),
		method("mouseDown:", mouse(driver.PointerDown, 0)),
		method("mouseUp:", mouse(driver.PointerUp, 0)),
		method("mouseDragged:", mouse(driver.PointerMove, 0)),
		method("rightMouseDown:", mouse(driver.PointerDown, 1)),
		method("rightMouseUp:", mouse(driver.PointerUp, 1)),
		method("rightMouseDragged:", mouse(driver.PointerMove, 1)),
		method("otherMouseDown:", mouse(driver.PointerDown, 2)),
		method("otherMouseUp:", mouse(driver.PointerUp, 2)),
		method("otherMouseDragged:", mouse(driver.PointerMove, 2)),
		method("mouseMoved:", mouse(driver.PointerMove, 0)),
		method("tabletPoint:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.tabletPoint(ev)
			}
		}),
		method("mouseEntered:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.inside = true
				s.applyCursor()
			}
		}),
		method("mouseExited:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.inside = false
				s.hasPointer = false
				s.send(driver.SurfaceEvent{Kind: driver.PointerLeave})
			}
		}),
		method("cursorUpdate:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.applyCursor()
			}
		}),
		method("scrollWheel:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			scrollWheel(s, ev)

		}),
		method("magnifyWithEvent:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			// magnification is how much the pinch grew the content since
			// its last event, as a fraction of its size then.
			x, y := s.location(ev)
			s.send(driver.SurfaceEvent{Kind: driver.PointerZoom, X: x, Y: y, Scale: 1 + msgFloat(ev, sel("magnification")), Mods: eventMods(ev)})
		}),
		// A tap of three fingers looks up what is under the pointer: the
		// content shows it (ShowDefinition), or AppKit goes on with it.
		method("quickLookWithEvent:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil || s.forced {
				return
			}
			x, y := s.location(ev)
			if !s.send(driver.SurfaceEvent{Kind: driver.PointerLookUp, X: x, Y: y, Mods: eventMods(ev)}).Consumed() {
				sendSuper(self, "EtchSurfaceView", sel("quickLookWithEvent:"), uintptr(ev))
			}
		}),
		// A force click looks up what it is on too, where the user has it
		// look up (the trackpad's Force Click setting): AppKit leaves that
		// to the view, as a press deepens to its second stage.
		method("pressureChangeWithEvent:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			stage := sendInt(ev, "stage")
			if stage < 2 {
				s.forced = false
				return
			}
			if msgFloat(ev, sel("stageTransition")) <= 0 || s.forced || !forceClickLooksUp() {
				return
			}
			s.forced = true
			x, y := s.location(ev)
			s.send(driver.SurfaceEvent{Kind: driver.PointerLookUp, X: x, Y: y, Mods: eventMods(ev)})
		}),
		method("swipeWithEvent:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			// A swipe goes back and forward, as the side buttons do: the
			// buttons of mice whose makers' software sends swipes for
			// them, as Logi Options+ does, and touchpads set to swipe
			// between pages.
			if back, ok := swipeBack(msgFloat(ev, sel("deltaX"))); ok {
				mods := eventMods(ev)
				s.sideButton(driver.PointerDown, back, mods)
				s.sideButton(driver.PointerUp, back, mods)
			}
		}),
		method("keyDown:", func(self id, _ objc.SEL, ev id) {
			s := b().surfaceOf(self)
			if s == nil {
				return
			}
			mods := eventMods(ev)
			text := s.input.Active && mods&(driver.ModSuper|driver.ModCtrl) == 0
			ime := text && !s.input.NoInputMethod
			// A key typed while the input method composes is the input
			// method's, as Enter choosing a candidate or Escape giving the
			// composition up, as GTK's and IMM32's filtering keeps them on
			// Linux and Windows, unless the input method passes it on
			// (doCommandBySelector:). So is Backspace while an input
			// method is on: the Korean one composes without marked text,
			// replacing the syllable before the caret, and takes a jamo
			// back with Backspace the same way (한 → 하).
			key := driver.SurfaceEvent{Kind: driver.KeyPressed, Key: eventKey(ev), PhysicalKey: physicalKey(ev), Code: eventKeyCode(ev), Mods: mods, Repeat: sendBool(ev, "isARepeat")}
			withheld := ime && (s.hasMarkedText() || key.Key == driver.KeyBackspace)
			if !withheld {
				if s.send(key) == driver.OutcomeHandled {
					return
				}
			}
			// Input methods see the key while a text input has the focus;
			// they answer with insertText: or setMarkedText:.
			// A held key's repeats type it again where there is no text
			// for press and hold's accents to replace, as a terminal's
			// input, which takes text itself (no Client): the accents
			// menu, holding the repeats back, would type nothing there.
			if ime && s.input.Client == nil && sendBool(ev, "isARepeat") && !withheld {
				if t := typedChars(stringOf(send(ev, "characters"))); t != "" {
					s.insertText(t, nsRange{Location: nsNotFound})
				}
			} else if ime {
				s.keyDown = true
				if withheld {
					s.withheld, s.hasWithheld = key, true
				}
				interpretKeys(self, ev)
				s.keyDown, s.hasWithheld = false, false
				if s.refused {
					s.refused = false
					s.discardComposition()
				}
			} else if text {
				// Input methods off: the key types the characters of the
				// layout, as winit's keys do without them.
				if t := typedChars(stringOf(send(ev, "characters"))); t != "" {
					s.insertText(t, nsRange{Location: nsNotFound})
				}
			}
		}),
		method("keyUp:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.send(driver.SurfaceEvent{Kind: driver.KeyReleased, Key: eventKey(ev), PhysicalKey: physicalKey(ev), Code: eventKeyCode(ev), Mods: eventMods(ev)})
			}
		}),
		method("flagsChanged:", func(self id, _ objc.SEL, ev id) {
			if s := b().surfaceOf(self); s != nil {
				s.send(driver.SurfaceEvent{Kind: driver.ModifiersChanged, Mods: eventMods(ev)})
				s.flagsChanged(ev)
			}
		}),
		command("copy"), command("cut"), command("paste"), command("selectAll"), command("undo"), command("redo"), command("delete"),
		method("pasteAsPlainText:", func(self id, _ objc.SEL, sender id) {
			if s := b().surfaceOf(self); s != nil {
				s.send(driver.SurfaceEvent{Kind: driver.SurfaceCommand, Text: "pasteAndMatchStyle"})
			}
		}),
		method("validateMenuItem:", func(self id, _ objc.SEL, item id) bool {
			s := b().surfaceOf(self)
			action := objc.SEL(send(item, "action"))
			for selector, name := range contextSelectors {
				if action == sel(selector) {
					return s != nil && s.send(driver.SurfaceEvent{Kind: driver.SurfaceCommandEnabled, Text: name}).Consumed()
				}
			}
			return true
		}),

		// NSTextInputClient
		method("hasMarkedText", func(self id, _ objc.SEL) bool {
			s := b().surfaceOf(self)
			return s != nil && s.hasMarkedText()
		}),
		method("markedRange", func(self id, _ objc.SEL) nsRange {
			if s := b().surfaceOf(self); s != nil {
				return s.markedRange()
			}
			return nsRange{Location: nsNotFound}
		}),
		method("selectedRange", func(self id, _ objc.SEL) nsRange {
			if s := b().surfaceOf(self); s != nil {
				return s.selectedRange()
			}
			return nsRange{Location: nsNotFound}
		}),
		method("setMarkedText:selectedRange:replacementRange:", func(self id, _ objc.SEL, text id, selected, replacement nsRange) {
			if s := b().surfaceOf(self); s != nil {
				s.setMarkedText(stringOf(text), selected, replacement)
			}
		}),
		method("unmarkText", func(self id, _ objc.SEL) {
			if s := b().surfaceOf(self); s != nil {
				s.unmarkText()
			}
		}),
		method("validAttributesForMarkedText", func(self id, _ objc.SEL) id { return nsArray() }),
		method("attributedSubstringForProposedRange:actualRange:", func(self id, _ objc.SEL, r nsRange, actual *nsRange) id {
			if s := b().surfaceOf(self); s != nil {
				return s.substring(r, actual)
			}
			return 0
		}),
		method("insertText:replacementRange:", func(self id, _ objc.SEL, text id, replacement nsRange) {
			if s := b().surfaceOf(self); s != nil {
				s.insertText(stringOf(text), replacement)
			}
		}),
		method("characterIndexForPoint:", func(self id, _ objc.SEL, p NSPoint) uint {
			s := b().surfaceOf(self)
			if s != nil {
				if client := s.textInput().Client; client != nil {
					window := msgRectToRect(s.w.win, sel("convertRectFromScreen:"), NSRect{Origin: p})
					local := msgConvertRectView(self, sel("convertRect:fromView:"), window, 0)
					if index, ok := client.IndexForPoint(local.Origin.X, local.Origin.Y); ok {
						return uint(index)
					}
				}
			}
			return nsNotFound
		}),
		method("firstRectForCharacterRange:actualRange:", func(self id, _ objc.SEL, r nsRange, actual *nsRange) cgRect {
			s := b().surfaceOf(self)
			if s == nil {
				return cgRect{}
			}
			in := s.textInput()
			c := in.Caret
			if client := in.Client; client != nil {
				rangeWanted := clientRange(r)
				if rangeWanted == nil {
					return cgRect{}
				}
				bounds, used, ok := client.BoundsForRange(*rangeWanted)
				if !ok {
					return cgRect{}
				}
				c = bounds
				if actual != nil {
					*actual = nsRange{Location: uint(used.Start), Length: uint(max(0, used.End-used.Start))}
				}
			}
			inWindow := msgConvertRectView(self, sel("convertRect:toView:"), NSRect{Origin: NSPoint{c.X, c.Y}, Size: NSSize{max(c.W, 1), c.H}}, 0)
			screen := msgRectToRect(s.w.win, sel("convertRectToScreen:"), inWindow)
			return cgRect{X: screen.Origin.X, Y: screen.Origin.Y, W: screen.Size.Width, H: screen.Size.Height}
		}),
		// The input method passes on the key it was given (insertNewline:
		// for Return, moveLeft: for the left arrow…), as the Korean one
		// does once Return or an arrow committed the syllable it composed,
		// and Backspace (deleteBackward:) once it has no jamo to take back:
		// the content gets the key it held back, as a text view acts on
		// the command. Input methods that keep the key, as Return choosing
		// a candidate in Japanese or Chinese, do not ask for its command,
		// or still compose; a key the content got already, or a command
		// outside keyDown:, sends nothing.
		method("doCommandBySelector:", func(self id, _ objc.SEL, cmd objc.SEL) {
			s := b().surfaceOf(self)
			if s == nil || !s.hasWithheld || s.hasMarkedText() {
				return
			}
			key := s.withheld
			s.hasWithheld = false
			s.send(key)
		}),
	}...))
}

// dragPoint returns where a drag is, in the view's coordinates.
func (s *surface) dragPoint(info id) (float64, float64) {
	p := msgPointFromView(s.view, sel("convertPoint:fromView:"), msgPoint(info, sel("draggingLocation")), 0)
	return p.X, p.Y
}
