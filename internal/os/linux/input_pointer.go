//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"math"

	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wp"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	wlseat "ekesti.dev/wlx/seat"
	wlshm "ekesti.dev/wlx/shm"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	// Linux evdev mouse button codes (linux/input-event-codes.h).
	btnLeft    = 0x110
	btnRight   = 0x111
	btnMiddle  = 0x112
	btnSide    = 0x113
	btnExtra   = 0x114
	btnForward = 0x115
	btnBack    = 0x116

	// Etch mouse button indices (matching driver.SurfaceEvent.Button).
	etchMouseLeft   = 0
	etchMouseRight  = 1
	etchMouseMiddle = 2

	// Scroll wheel detent scaling constants.
	scrollDetentUnits      = 120.0 // wl_pointer.axis_value120 units per detent
	scrollWheelDIPPerTick  = 50.0  // DIPs per wheel detent for normal windows
	scrollChromeDIPPerTick = 30.0  // DIPs per wheel detent for popup menus
)

var cursorShapes = [...]uint32{
	driver.CursorDefault:      wp.CursorShapeDeviceV1ShapeDefault,
	driver.CursorContextMenu:  wp.CursorShapeDeviceV1ShapeContextMenu,
	driver.CursorHelp:         wp.CursorShapeDeviceV1ShapeHelp,
	driver.CursorPointer:      wp.CursorShapeDeviceV1ShapePointer,
	driver.CursorProgress:     wp.CursorShapeDeviceV1ShapeProgress,
	driver.CursorWait:         wp.CursorShapeDeviceV1ShapeWait,
	driver.CursorCell:         wp.CursorShapeDeviceV1ShapeCell,
	driver.CursorCrosshair:    wp.CursorShapeDeviceV1ShapeCrosshair,
	driver.CursorText:         wp.CursorShapeDeviceV1ShapeText,
	driver.CursorVerticalText: wp.CursorShapeDeviceV1ShapeVerticalText,
	driver.CursorAlias:        wp.CursorShapeDeviceV1ShapeAlias,
	driver.CursorCopy:         wp.CursorShapeDeviceV1ShapeCopy,
	driver.CursorMove:         wp.CursorShapeDeviceV1ShapeMove,
	driver.CursorNoDrop:       wp.CursorShapeDeviceV1ShapeNoDrop,
	driver.CursorNotAllowed:   wp.CursorShapeDeviceV1ShapeNotAllowed,
	driver.CursorGrab:         wp.CursorShapeDeviceV1ShapeGrab,
	driver.CursorGrabbing:     wp.CursorShapeDeviceV1ShapeGrabbing,
	driver.CursorResizeE:      wp.CursorShapeDeviceV1ShapeEResize,
	driver.CursorResizeN:      wp.CursorShapeDeviceV1ShapeNResize,
	driver.CursorResizeS:      wp.CursorShapeDeviceV1ShapeSResize,
	driver.CursorResizeW:      wp.CursorShapeDeviceV1ShapeWResize,
	driver.CursorResizeEW:     wp.CursorShapeDeviceV1ShapeEwResize,
	driver.CursorResizeNS:     wp.CursorShapeDeviceV1ShapeNsResize,
	driver.CursorResizeNESW:   wp.CursorShapeDeviceV1ShapeNeswResize,
	driver.CursorResizeNWSE:   wp.CursorShapeDeviceV1ShapeNwseResize,
	driver.CursorResizeColumn: wp.CursorShapeDeviceV1ShapeColResize,
	driver.CursorResizeRow:    wp.CursorShapeDeviceV1ShapeRowResize,
	driver.CursorAllScroll:    wp.CursorShapeDeviceV1ShapeAllScroll,
	driver.CursorZoomIn:       wp.CursorShapeDeviceV1ShapeZoomIn,
	driver.CursorZoomOut:      wp.CursorShapeDeviceV1ShapeZoomOut,
}

// cursorToShape maps driver.Cursor to wp_cursor_shape_device_v1::shape.
func cursorToShape(c driver.Cursor) uint32 {
	if int(c) >= 0 && int(c) < len(cursorShapes) {
		if shape := cursorShapes[c]; shape != 0 {
			return shape
		}
	}
	return wp.CursorShapeDeviceV1ShapeDefault
}

const (
	cursorFallbackArrow uint8 = iota + 1
	cursorFallbackText
	cursorFallbackCrosshair
	cursorFallbackResizeEW
	cursorFallbackResizeNS
)

type fallbackCursorSpec struct {
	hotX, hotY int32
	rows       []string
}

var fallbackCursorSpecs = [...]fallbackCursorSpec{
	cursorFallbackArrow: {
		hotX: 1, hotY: 1,
		rows: []string{
			"oo..............",
			"o#o.............",
			"o##o............",
			"o###o...........",
			"o####o..........",
			"o#####o.........",
			"o######o........",
			"o#######o.......",
			"o########o......",
			"o#########o.....",
			"o##########o....",
			"o#####oooooo....",
			"o##o##o.........",
			"o#o.o##o........",
			"oo..o##o........",
			".....o##o.......",
			".....o##o.......",
			"......oo........",
		},
	},
	cursorFallbackText: {
		hotX: 4, hotY: 8,
		rows: []string{
			"ooooooooo",
			"o###o###o",
			"ooo#o#ooo",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"ooo#o#ooo",
			"o###o###o",
			"ooooooooo",
		},
	},
	cursorFallbackCrosshair: {
		hotX: 8, hotY: 8,
		rows: []string{
			".......ooo.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			"oooooooo#oooooooo",
			"o###############o",
			"oooooooo#oooooooo",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......o#o.......",
			".......ooo.......",
		},
	},
	cursorFallbackResizeEW: {
		hotX: 9, hotY: 5,
		rows: []string{
			"....o.........o....",
			"...oo.........oo...",
			"..o#o.........o#o..",
			".o##ooooooooooo##o.",
			"o#################o",
			".o##ooooooooooo##o.",
			"..o#o.........o#o..",
			"...oo.........oo...",
			"....o.........o....",
		},
	},
	cursorFallbackResizeNS: {
		hotX: 4, hotY: 9,
		rows: []string{
			"....o....",
			"...o#o...",
			"..o###o..",
			".o#####o.",
			"ooo###ooo",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"...o#o...",
			"ooo###ooo",
			".o#####o.",
			"..o###o..",
			"...o#o...",
			"....o....",
		},
	},
}

func fallbackCursorKind(c driver.Cursor) uint8 {
	switch c {
	case driver.CursorText, driver.CursorVerticalText:
		return cursorFallbackText
	case driver.CursorCrosshair, driver.CursorCell:
		return cursorFallbackCrosshair
	case driver.CursorResizeE, driver.CursorResizeW, driver.CursorResizeEW, driver.CursorResizeColumn:
		return cursorFallbackResizeEW
	case driver.CursorResizeN, driver.CursorResizeS, driver.CursorResizeNS, driver.CursorResizeRow:
		return cursorFallbackResizeNS
	default:
		return cursorFallbackArrow
	}
}

func renderFallbackCursor(kind uint8, scale int32) (pix []byte, pw, ph int, hotX, hotY int32) {
	if int(kind) <= 0 || int(kind) >= len(fallbackCursorSpecs) {
		kind = cursorFallbackArrow
	}
	spec := fallbackCursorSpecs[kind]
	s := max(int(scale), 1)
	lw := len(spec.rows[0])
	lh := len(spec.rows)
	pw, ph = lw*s, lh*s
	pix = make([]byte, pw*ph*4)
	for ly, row := range spec.rows {
		for lx := 0; lx < lw; lx++ {
			var b, g, r, a byte
			switch row[lx] {
			case '#':
				b, g, r, a = 18, 18, 22, 255
			case 'o':
				b, g, r, a = 255, 255, 255, 255
			default:
				continue
			}
			for dy := range s {
				py := ly*s + dy
				for dx := range s {
					off := (py*pw + lx*s + dx) * 4
					pix[off], pix[off+1], pix[off+2], pix[off+3] = b, g, r, a
				}
			}
		}
	}
	return pix, pw, ph, spec.hotX, spec.hotY
}

func (b *Backend) fallbackCursorScale() int32 {
	if !b.cursorSurf.IsZero() && b.cursorSurf.Version() < 3 {
		return 1
	}
	scale := int32(1)
	if b.pointerFocus != nil && b.pointerFocus.scale > 1.0 {
		scale = int32(math.Ceil(b.pointerFocus.scale))
	} else if b.outputs != nil {
		if ms := b.outputs.MaxScale(nil); ms > 1 {
			scale = ms
		}
	}
	return max(1, min(scale, 3))
}

func (b *Backend) applyFallbackCursor(c driver.Cursor) {
	if b.wl == nil || b.wl.Compositor.IsZero() || b.wl.Shm.IsZero() {
		return
	}
	if b.cursorSurf.IsZero() {
		surf, err := b.wl.Compositor.CreateSurface()
		if err != nil {
			return
		}
		b.cursorSurf = surf
		b.cursorShm = wlshm.NewRing(b.wl.Shm, 4)
		b.cursorCommitted = false
	}
	if b.cursorShm == nil {
		b.cursorShm = wlshm.NewRing(b.wl.Shm, 4)
	}
	kind := fallbackCursorKind(c)
	scale := b.fallbackCursorScale()
	spec := fallbackCursorSpecs[kind]
	if !b.cursorCommitted || b.cursorRenderedKind != kind || b.cursorRenderedScale != scale {
		pix, pw, ph, _, _ := renderFallbackCursor(kind, scale)
		buf, err := b.cursorShm.Acquire(int32(pw), int32(ph), core.ShmFormatArgb8888)
		if err != nil || buf == nil {
			return
		}
		copyShmFull(buf.Pixels(), int(buf.Stride), pix, pw*4, pw*4, ph)
		if b.cursorSurf.Version() >= 3 {
			_ = b.cursorSurf.SetBufferScale(scale)
		}
		_ = b.cursorSurf.Attach(buf.WL, 0, 0)
		if b.cursorSurf.Version() >= 4 {
			_ = b.cursorSurf.DamageBuffer(0, 0, int32(pw), int32(ph))
		} else {
			_ = b.cursorSurf.Damage(0, 0, math.MaxInt32, math.MaxInt32)
		}
		b.cursorShm.MarkCommitted(buf)
		if err := b.cursorSurf.Commit(); err != nil {
			return
		}
		b.cursorRenderedKind = kind
		b.cursorRenderedScale = scale
		b.cursorCommitted = true
	}
	_ = b.seatMgr.SetCursorSurface(b.lastEnterSerial, b.cursorSurf, spec.hotX, spec.hotY)
}

func (b *Backend) destroyCursorSurface() {
	if b.cursorShm != nil {
		b.cursorShm.Close()
		b.cursorShm = nil
	}
	destroyProtocolObject(&b.cursorSurf)
	b.cursorRenderedKind = 0
	b.cursorRenderedScale = 0
	b.cursorCommitted = false
}

func (b *Backend) applyCursor(c driver.Cursor) {
	if b.seatMgr == nil || b.lastEnterSerial == 0 {
		return
	}
	if c == driver.CursorNone {
		_ = b.seatMgr.HideCursor(b.lastEnterSerial)
		return
	}
	if b.seatMgr.HasCursorShape() {
		_ = b.seatMgr.SetCursorShape(b.lastEnterSerial, cursorToShape(c))
		return
	}
	b.applyFallbackCursor(c)
}

// evdevButtonToEtch maps primary/secondary/middle evdev mouse buttons to
// Etch's button indices and Buttons bitmask (0=left, 1=right, 2=middle).
func evdevButtonToEtch(btn uint32) (int, uint8) {
	switch btn {
	case btnLeft:
		return etchMouseLeft, 1 << etchMouseLeft
	case btnRight:
		return etchMouseRight, 1 << etchMouseRight
	case btnMiddle:
		return etchMouseMiddle, 1 << etchMouseMiddle
	default:
		return -1, 0
	}
}

func evdevSideButtonKey(btn uint32) (driver.Key, bool) {
	switch btn {
	case btnSide, btnBack:
		return driver.KeyBack, true
	case btnExtra, btnForward:
		return driver.KeyForward, true
	default:
		return driver.KeyUnknown, false
	}
}

func (b *Backend) syncResizeCursor(w *window, force bool) {
	edge := w.resizeEdgeAt(b.pointerX, b.pointerY)
	if !force && edge == w.resizeEdge {
		return
	}
	w.resizeEdge = edge
	if edge != wlxdg.ToplevelResizeEdgeNone {
		b.applyCursor(resizeEdgeCursor(edge))
	} else {
		b.applyCursor(w.cursor)
	}
}

func (b *Backend) sendPointerMove(w *window) {
	w.send(driver.SurfaceEvent{
		Kind:      driver.PointerMove,
		X:         b.pointerX,
		Y:         b.pointerY,
		Buttons:   b.pointerButtons,
		Mods:      b.mods,
		Pointer:   driver.PointerMouse,
		Timestamp: driver.MonotonicNow(),
	})
}

func (b *Backend) onPointerEnter(serial uint32, surf core.Surface, x, y float64) {
	b.lastEnterSerial = serial
	b.pointerX = x
	b.pointerY = y
	surfID := surf.ID()
	if cs := b.chromeSurfaces[surfID]; cs != nil {
		b.chromePointer = cs
		b.pointerFocus = nil
		b.applyCursor(driver.CursorDefault)
		if !b.modalBlocksChrome(cs) {
			cs.onPointerMove(b.pointerX, b.pointerY)
		}
		return
	}
	b.chromePointer = nil
	w := b.windows[surfID]
	b.pointerFocus = w
	if w == nil {
		return
	}
	if b.modalBlocksWindow(w) {
		w.resizeEdge = wlxdg.ToplevelResizeEdgeNone
		b.applyCursor(driver.CursorDefault)
		return
	}
	b.syncResizeCursor(w, true)
	b.sendPointerMove(w)
}

func (b *Backend) onPointerLeave(_ uint32, surf core.Surface) {
	if surfID := surf.ID(); surfID != 0 {
		if b.chromePointer != nil {
			if b.chromeSurfaces[surfID] != b.chromePointer {
				return
			}
		} else if b.pointerFocus != nil && !b.pointerFocus.surface.IsZero() && b.pointerFocus.surface.ID() != surfID {
			return
		}
	}
	b.clearPointerFocus(false)
}

func (b *Backend) resetPointerState() {
	b.clearPointerFocus(true)
	b.lastEnterSerial = 0
	b.lastButtonSerial = 0
	if b.lastPressButtonMask != 0 {
		b.lastPressButtonMask = 0
		b.lastPressSerial = 0
	}
	if b.lastUserEventKind == userEventPointer {
		b.lastUserEventSerial = 0
		b.lastUserEventKind = userEventNone
	}
}

func (b *Backend) clearPointerFocus(releaseButtons bool) {
	pressed := b.pointerButtons &^ b.swallowedButtons
	b.pointerButtons = 0
	b.swallowedButtons = 0
	if cs := b.chromePointer; cs != nil {
		b.chromePointer = nil
		cs.onPointerLeave()
		return
	}
	w := b.pointerFocus
	b.pointerFocus = nil
	if w == nil {
		return
	}
	if releaseButtons && pressed != 0 && b.canDeliverInput(w) {
		rem := pressed
		for _, btn := range [...]int{etchMouseLeft, etchMouseRight, etchMouseMiddle} {
			mask := uint8(1 << btn)
			if rem&mask == 0 {
				continue
			}
			rem &^= mask
			w.send(driver.SurfaceEvent{
				Kind:      driver.PointerUp,
				X:         b.pointerX,
				Y:         b.pointerY,
				Button:    btn,
				Buttons:   rem,
				Mods:      b.mods,
				Pointer:   driver.PointerMouse,
				Timestamp: driver.MonotonicNow(),
			})
		}
	}
	w.resetScroll()
	w.resizeEdge = wlxdg.ToplevelResizeEdgeNone
	w.send(driver.SurfaceEvent{
		Kind:      driver.PointerLeave,
		Mods:      b.mods,
		Pointer:   driver.PointerMouse,
		Timestamp: driver.MonotonicNow(),
	})
}

func (b *Backend) onPointerMotion(_ uint32, x, y float64) {
	b.pointerX = x
	b.pointerY = y
	if cs := b.chromePointer; cs != nil {
		if !b.modalBlocksChrome(cs) {
			cs.onPointerMove(b.pointerX, b.pointerY)
		}
		return
	}
	if w := b.pointerFocus; w != nil && !b.modalBlocksWindow(w) {
		b.syncResizeCursor(w, false)
		b.sendPointerMove(w)
	}
}

func (b *Backend) onPointerButton(serial, ms, evBtn uint32, pressed bool) {
	b.lastButtonSerial = serial
	b.noteInputSerial(serial)
	if pressed {
		b.lastPressSerial = serial
		b.recordUserEventSerial(serial, userEventPointer)
	}

	if key, ok := evdevSideButtonKey(evBtn); ok {
		if b.dismissOutsidePopup(b.chromePointer, pressed) || !b.canDeliverInput(b.pointerFocus) {
			return
		}
		kind := driver.KeyReleased
		if pressed {
			kind = driver.KeyPressed
		}
		b.pointerFocus.send(driver.SurfaceEvent{
			Kind:      kind,
			Key:       key,
			Mods:      b.mods,
			Timestamp: driver.MonotonicNow(),
		})
		return
	}

	btn, mask := evdevButtonToEtch(evBtn)
	if btn < 0 {
		return
	}
	if pressed {
		b.pointerButtons |= mask
		b.lastPressButtonMask = mask
	} else {
		b.pointerButtons &^= mask
	}

	cs := b.chromePointer
	if cs != nil && b.modalBlocksChrome(cs) {
		if pressed {
			b.swallowedButtons |= mask
		} else {
			b.swallowedButtons &^= mask
		}
		return
	}
	if b.dismissOutsidePopup(cs, pressed) {
		if pressed {
			b.swallowedButtons |= mask
		} else {
			b.swallowedButtons &^= mask
		}
		return
	}
	if cs != nil {
		cs.onPointerButton(btn, pressed, b.pointerX, b.pointerY, serial)
		return
	}

	w := b.pointerFocus
	if !b.canDeliverInput(w) {
		if pressed {
			b.swallowedButtons |= mask
		} else {
			b.swallowedButtons &^= mask
		}
		return
	}
	kind := driver.PointerUp
	clicks := 0
	if pressed {
		if btn == etchMouseLeft && w.resizeEdge != wlxdg.ToplevelResizeEdgeNone {
			b.swallowedButtons |= mask
			w.startResize(w.resizeEdge, serial)
			return
		}
		clicks = w.clicks.Press(btn, b.pointerX, b.pointerY, ms, b.doubleClick())
		if btn == etchMouseLeft && w.send(driver.SurfaceEvent{
			Kind: driver.DragRegionAt,
			X:    b.pointerX,
			Y:    b.pointerY,
		}) == driver.OutcomeHandled {
			b.swallowedButtons |= mask
			if clicks == 2 {
				w.TitleBarDoubleClicked()
			} else {
				w.StartDrag()
			}
			return
		}
		kind = driver.PointerDown
	} else if b.swallowedButtons&mask != 0 {
		b.swallowedButtons &^= mask
		return
	}
	w.send(driver.SurfaceEvent{
		Kind:      kind,
		X:         b.pointerX,
		Y:         b.pointerY,
		Button:    btn,
		Buttons:   b.pointerButtons,
		Clicks:    clicks,
		Mods:      b.mods,
		Pointer:   driver.PointerMouse,
		Timestamp: driver.MonotonicNow(),
	})
}

func (w *window) resetScroll() {
	w.scrolling = false
	w.scrollActiveX = false
	w.scrollActiveY = false
}

// advanceScrollPhase updates per-axis precise scroll state for af and reports
// the ScrollPhase to emit, whether the frame should be emitted, and whether a
// trailing ScrollPhaseEnded must follow (when axis delta and axis_stop arrive
// in the same wl_pointer.frame and end all active axes).
func (w *window) advanceScrollPhase(af wlseat.AxisFrame, precise bool) (phase driver.ScrollPhase, ok bool, ended bool) {
	if !precise {
		w.resetScroll()
		return driver.ScrollPhaseNone, af.HasAxis, false
	}
	if af.DX != 0 {
		w.scrollActiveX = true
	}
	if af.DY != 0 {
		w.scrollActiveY = true
	}
	if af.StopX {
		w.scrollActiveX = false
	}
	if af.StopY {
		w.scrollActiveY = false
	}
	if !af.HasAxis {
		if af.AnyStop() && w.scrolling && !w.scrollActiveX && !w.scrollActiveY {
			w.scrolling = false
			return driver.ScrollPhaseEnded, true, false
		}
		return driver.ScrollPhaseNone, false, false
	}
	phase = driver.ScrollPhaseChanged
	if !w.scrolling {
		phase = driver.ScrollPhaseBegan
	}
	if af.AnyStop() && !w.scrollActiveX && !w.scrollActiveY {
		w.scrolling = false
		return phase, true, true
	}
	w.scrolling = true
	return phase, true, false
}

func scrollDeltas(af wlseat.AxisFrame, precise bool, dipPerDetent float64) (dx, dy float64) {
	if precise {
		return af.DX, af.DY
	}
	if af.Value120X != 0 || af.Value120Y != 0 {
		scale := dipPerDetent / scrollDetentUnits
		return float64(af.Value120X) * scale, float64(af.Value120Y) * scale
	}
	if af.DiscreteX != 0 || af.DiscreteY != 0 {
		return float64(af.DiscreteX) * dipPerDetent, float64(af.DiscreteY) * dipPerDetent
	}
	return af.DX, af.DY
}

func (b *Backend) onPointerAxis(af wlseat.AxisFrame) {
	anyStop := af.AnyStop()
	if !af.HasAxis && !anyStop {
		return
	}
	if cs := b.chromePointer; cs != nil {
		if !b.modalBlocksChrome(cs) && af.HasAxis {
			if sc, ok := cs.(interface{ onPointerScroll(float64) }); ok {
				dy := af.DY
				if dy == 0 {
					_, dy = scrollDeltas(af, false, scrollChromeDIPPerTick)
				}
				sc.onPointerScroll(dy)
			}
		}
		return
	}
	w := b.pointerFocus
	if !b.canDeliverInput(w) {
		return
	}
	// Compositors (e.g. Mutter, wlroots) often emit axis_stop in a standalone
	// wl_pointer.frame without repeating axis_source; keep precise=true so an
	// active touchpad scroll ends with ScrollPhaseEnded.
	precise := af.IsPrecise() || (!af.HasSource && anyStop && w.scrolling)
	phase, ok, ended := w.advanceScrollPhase(af, precise)
	if !ok {
		return
	}
	dx, dy := scrollDeltas(af, precise, scrollWheelDIPPerTick)
	now := driver.MonotonicNow()
	// Wayland wl_pointer.axis uses positive values for scroll down/right,
	// matching Etch's PointerScroll convention directly.
	w.send(driver.SurfaceEvent{
		Kind:        driver.PointerScroll,
		X:           b.pointerX,
		Y:           b.pointerY,
		DX:          dx,
		DY:          dy,
		Precise:     precise,
		ScrollPhase: phase,
		Mods:        b.mods,
		Pointer:     driver.PointerMouse,
		Timestamp:   now,
	})
	if ended {
		w.send(driver.SurfaceEvent{
			Kind:        driver.PointerScroll,
			X:           b.pointerX,
			Y:           b.pointerY,
			Precise:     precise,
			ScrollPhase: driver.ScrollPhaseEnded,
			Mods:        b.mods,
			Pointer:     driver.PointerMouse,
			Timestamp:   now,
		})
	}
}
