//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"slices"
	"time"

	"ekesti.dev/wlx/proto/core"

	"ekesti.dev/etch/internal/os/driver"
)

// touchPoints is the single source of truth for active touch contacts,
// assigning monotonically increasing IDs (starting at 1) to compositor slots
// so reused slots never alias distinct touches.
type touchPoints struct {
	down []touchPoint
	last uint64
}

type touchPoint struct {
	slot int32
	id   uint64
	win  *window
	x    float64
	y    float64
}

func (p *touchPoints) index(slot int32) int {
	return slices.IndexFunc(p.down, func(t touchPoint) bool { return t.slot == slot })
}

func (p *touchPoints) begin(slot int32, win *window, x, y float64) (uint64, bool) {
	if p.index(slot) >= 0 {
		return 0, false
	}
	p.last++
	p.down = append(p.down, touchPoint{slot: slot, id: p.last, win: win, x: x, y: y})
	return p.last, true
}

func (p *touchPoints) move(slot int32, x, y float64) (touchPoint, bool) {
	i := p.index(slot)
	if i < 0 {
		return touchPoint{}, false
	}
	p.down[i].x, p.down[i].y = x, y
	return p.down[i], true
}

func (p *touchPoints) end(slot int32) (touchPoint, bool) {
	i := p.index(slot)
	if i < 0 {
		return touchPoint{}, false
	}
	pt := p.down[i]
	p.down = slices.Delete(p.down, i, i+1)
	return pt, true
}

func (p *touchPoints) reset() []touchPoint {
	out := append([]touchPoint(nil), p.down...)
	p.down = p.down[:0]
	return out
}

func (p *touchPoints) removeWindow(w *window) {
	if w == nil || len(p.down) == 0 {
		return
	}
	p.down = slices.DeleteFunc(p.down, func(t touchPoint) bool { return t.win == w })
}

func (b *Backend) clearChromeTouch() (chromeSurface, float64, float64) {
	cs, x, y := b.chromeTouchSurf, b.chromeTouchX, b.chromeTouchY
	b.hasChromeTouch = false
	b.chromeTouchSurf = nil
	return cs, x, y
}

func (b *Backend) sendTouchEvent(w *window, kind driver.SurfaceEventKind, id uint64, x, y float64, ts time.Duration) {
	w.send(driver.SurfaceEvent{
		Kind:      kind,
		ID:        id,
		X:         x,
		Y:         y,
		Mods:      b.mods,
		Pointer:   driver.PointerTouch,
		Timestamp: ts,
	})
}

func (b *Backend) emitTouchGestureEvents(w *window, ms uint32, ts time.Duration, evs []driver.SurfaceEvent) {
	if w == nil || w.h == nil || w.closed || len(evs) == 0 {
		return
	}
	for _, ev := range evs {
		ev.Mods = b.mods
		ev.Pointer = driver.PointerTouch
		ev.Buttons = b.pointerButtons
		ev.Timestamp = ts
		if ev.Kind == driver.PointerDown {
			dc := b.doubleClick()
			dc.DX, dc.DY = max(dc.DX, driver.TouchSlop), max(dc.DY, driver.TouchSlop)
			ev.Clicks = w.clicks.Press(ev.Button, ev.X, ev.Y, ms, dc)
		}
		w.send(ev)
	}
}

func (b *Backend) onTouchDown(serial, ms uint32, surf core.Surface, slot int32, x, y float64) {
	b.noteInputSerial(serial)
	b.lastPressSerial = serial
	b.lastPressButtonMask = 0
	b.recordUserEventSerial(serial, userEventTouch)
	surfID := surf.ID()
	cs := b.chromeSurfaces[surfID]
	if cs != nil && b.modalBlocksChrome(cs) {
		return
	}
	if b.dismissOutsidePopup(cs, true) {
		return
	}
	if cs != nil {
		if !b.hasChromeTouch {
			b.hasChromeTouch = true
			b.chromeTouchSlot = slot
			b.chromeTouchSurf = cs
			b.chromeTouchX = x
			b.chromeTouchY = y
			cs.onPointerMove(x, y)
			cs.onPointerButton(etchMouseLeft, true, x, y, serial)
		}
		return
	}
	w := b.windows[surfID]
	if w == nil || b.modalBlocksWindow(w) {
		return
	}
	fingerID, ok := b.touchPts.begin(slot, w, x, y)
	if !ok {
		return
	}
	ts := driver.MonotonicNow()
	b.sendTouchEvent(w, driver.TouchDown, fingerID, x, y, ts)
	b.emitTouchGestureEvents(w, ms, ts, w.touch.Begin(uintptr(fingerID), x, y, ms))
}

func (b *Backend) onTouchUp(serial, ms uint32, slot int32) {
	b.noteInputSerial(serial)
	if b.hasChromeTouch && slot == b.chromeTouchSlot {
		if cs, x, y := b.clearChromeTouch(); cs != nil {
			cs.onPointerButton(etchMouseLeft, false, x, y, serial)
			cs.onPointerLeave()
		}
		return
	}
	pt, ok := b.touchPts.end(slot)
	if !ok || pt.win == nil {
		return
	}
	ts := driver.MonotonicNow()
	b.sendTouchEvent(pt.win, driver.TouchUp, pt.id, pt.x, pt.y, ts)
	b.emitTouchGestureEvents(pt.win, ms, ts, pt.win.touch.End(uintptr(pt.id), pt.x, pt.y, ms, false))
}

func (b *Backend) onTouchMotion(ms uint32, slot int32, x, y float64) {
	if b.hasChromeTouch && slot == b.chromeTouchSlot {
		b.chromeTouchX = x
		b.chromeTouchY = y
		if b.chromeTouchSurf != nil {
			b.chromeTouchSurf.onPointerMove(x, y)
		}
		return
	}
	pt, ok := b.touchPts.move(slot, x, y)
	if !ok || pt.win == nil {
		return
	}
	ts := driver.MonotonicNow()
	b.sendTouchEvent(pt.win, driver.TouchMove, pt.id, pt.x, pt.y, ts)
	b.emitTouchGestureEvents(pt.win, ms, ts, pt.win.touch.Move(uintptr(pt.id), pt.x, pt.y))
}

func (b *Backend) onTouchCancel() {
	if b.hasChromeTouch {
		if cs, _, _ := b.clearChromeTouch(); cs != nil {
			cs.onPointerLeave()
		}
	}
	ts := driver.MonotonicNow()
	for _, pt := range b.touchPts.reset() {
		if pt.win == nil {
			continue
		}
		b.sendTouchEvent(pt.win, driver.TouchCancel, pt.id, 0, 0, ts)
		b.emitTouchGestureEvents(pt.win, 0, ts, pt.win.touch.End(uintptr(pt.id), pt.x, pt.y, 0, true))
	}
}

func (b *Backend) resetTouchState() {
	b.onTouchCancel()
	if b.lastPressButtonMask == 0 {
		b.lastPressSerial = 0
	}
	if b.lastUserEventKind == userEventTouch {
		b.lastUserEventSerial = 0
		b.lastUserEventKind = userEventNone
	}
}
