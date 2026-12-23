package ui

import (
	"cmp"
	"math"
	"time"

	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/sys/input"
)

type PanPhase uint8

const (
	PanStart PanPhase = iota + 1
	PanMove
	PanEnd
	PanCancel
)

type PanEvent struct {
	Phase                            PanPhase
	WindowX, WindowY, StartX, StartY float32
	DX, DY, StepX, StepY, VelX, VelY float32
	Button                           int
	Mods                             input.Modifiers
	Timestamp                        time.Duration
}

type PanOpts struct {
	Button             int
	Slop               float32
	Disabled           bool
	Cursor, DragCursor input.Cursor
	OnPan              func(*PanEvent)
	OnClick            func(*InputEvent)
	OnHover            func(bool)
}

type panGestureState struct {
	opts                         PanOpts
	down, dragging               bool
	startX, startY, lastX, lastY float32
	lastTS                       time.Duration
	velX, velY                   float32
	idleCur, dragCur             input.Cursor
}

func (st *panGestureState) emit(phase PanPhase, ev *InputEvent, stepX, stepY float32) {
	if st.opts.OnPan == nil {
		return
	}
	pe := PanEvent{
		Phase:   phase,
		WindowX: st.lastX, WindowY: st.lastY,
		StartX: st.startX, StartY: st.startY,
		DX: st.lastX - st.startX, DY: st.lastY - st.startY,
		StepX: stepX, StepY: stepY, VelX: st.velX, VelY: st.velY,
	}
	if ev != nil {
		pe.WindowX, pe.WindowY, pe.DX, pe.DY, pe.Button, pe.Mods, pe.Timestamp = ev.WindowX, ev.WindowY, ev.WindowX-st.startX, ev.WindowY-st.startY, ev.Button, ev.Mods, ev.Timestamp
	}
	st.opts.OnPan(&pe)
}

func (v *Root) setPanCursor(id NodeID, cur input.Cursor) {
	if v == nil {
		return
	}
	if v.nodeAlive(id) {
		v.hdr(id).Cursor = cur
	}
	if v.surf != nil {
		v.surf.SetCursor(cur)
	}
}

func (h Node) OnPan(opts PanOpts) Node {
	if !h.ok() {
		return h
	}
	if !opts.Disabled && h.c.effectiveEnvDisabled(true) {
		opts.Disabled = true
	}
	var st *panGestureState
	Key(h.c, h.Key(), func() { st = Use[panGestureState](h.c) })
	st.opts, st.idleCur, st.dragCur = opts, cmp.Or(opts.Cursor, input.CursorGrab), cmp.Or(opts.DragCursor, input.CursorGrabbing)
	cur := st.idleCur
	if opts.Disabled {
		wasDown, wasDrag := st.down, st.dragging
		st.down, st.dragging = false, false
		if wasDown || wasDrag {
			v := h.c.v
			if v.capturedNodeID() == h.id {
				v.setCapturedNode(0)
			} else if v.surf != nil && v.surf.Router() != nil && v.surf.Router().Captured() == uint64(h.id) {
				v.surf.Router().ClearCapture()
			}
			v.setPanCursor(h.id, st.idleCur)
			if wasDrag && opts.OnPan != nil {
				pe := PanEvent{
					Phase:   PanCancel,
					WindowX: st.lastX, WindowY: st.lastY,
					StartX:  st.startX, StartY: st.startY,
					DX:      st.lastX - st.startX, DY: st.lastY - st.startY,
					Button:  opts.Button,
				}
				fn := opts.OnPan
				v.Post(func() { fn(&pe) })
			}
		}
	} else if st.dragging {
		cur = st.dragCur
	}
	h = h.Cursor(cur)
	if !opts.Disabled {
		if h.c.v.isExtTarget(h.id) {
			h.c.v.recordExtOp(h.id, extOp{kind: extOpHitFlag, u: uint32(hit.FlagCapturable)})
		}
		h.c.v.hdr(h.id).HitFlags |= uint16(hit.FlagCapturable)
	}

	end := func(ev *InputEvent, phase PanPhase, stepX, stepY float32) {
		ev.ReleaseCapture()
		wasDrag := st.dragging
		st.down, st.dragging = false, false
		if ev != nil && ev.v != nil {
			ev.v.setPanCursor(ev.currentID, st.idleCur)
		}
		if wasDrag {
			st.emit(phase, ev, stepX, stepY)
		} else if phase == PanEnd && !st.opts.Disabled && st.opts.OnClick != nil {
			st.opts.OnClick(ev)
		}
	}
	return h.Input(Input{
		Opaque: true,
		OnPointerDown: func(ev *InputEvent) {
			if !st.opts.Disabled && ev != nil && ev.Button == st.opts.Button {
				ev.SetCapture()
				st.down, st.dragging, st.velX, st.velY = true, false, 0, 0
				st.startX, st.startY, st.lastX, st.lastY, st.lastTS = ev.WindowX, ev.WindowY, ev.WindowX, ev.WindowY, ev.Timestamp
				ev.StopPropagation()
			}
		},
		OnPointerHover: func(entered bool, _ *InputEvent) {
			if !st.opts.Disabled && st.opts.OnHover != nil {
				st.opts.OnHover(entered)
			}
		},
		OnPointerMove: func(ev *InputEvent) {
			if !st.down || ev == nil {
				return
			}
			if st.opts.Disabled {
				end(ev, PanCancel, 0, 0)
				return
			}
			dx, dy, stepX, stepY := ev.WindowX-st.startX, ev.WindowY-st.startY, ev.WindowX-st.lastX, ev.WindowY-st.lastY
			if dt := ev.Timestamp - st.lastTS; dt >= 250*time.Millisecond {
				st.velX, st.velY = 0, 0
			} else if dt > 0 && float32(dt.Seconds()) > 0.0005 {
				ivx, ivy := stepX/float32(dt.Seconds()), stepY/float32(dt.Seconds())
				if st.velX == 0 && st.velY == 0 {
					st.velX, st.velY = ivx, ivy
				} else {
					st.velX, st.velY = st.velX*0.55+ivx*0.45, st.velY*0.55+ivy*0.45
				}
			}
			st.lastX, st.lastY, st.lastTS = ev.WindowX, ev.WindowY, ev.Timestamp
			if !st.dragging {
				if slop := cmp.Or(st.opts.Slop, 4); slop >= 0 && float32(math.Hypot(float64(dx), float64(dy))) < slop {
					ev.StopPropagation()
					return
				}
				st.dragging = true
				if ev.v != nil {
					ev.v.setPanCursor(ev.currentID, st.dragCur)
				}
				st.emit(PanStart, ev, 0, 0)
				st.emit(PanMove, ev, dx, dy)
				ev.StopPropagation()
				return
			}
			st.emit(PanMove, ev, stepX, stepY)
			ev.StopPropagation()
		},
		OnPointerUp: func(ev *InputEvent) {
			if st.down && ev != nil && ev.Button == st.opts.Button {
				if ev.Timestamp-st.lastTS >= 250*time.Millisecond {
					st.velX, st.velY = 0, 0
				}
				end(ev, PanEnd, ev.WindowX-st.lastX, ev.WindowY-st.lastY)
				ev.StopPropagation()
			}
		},
		OnPointerCancel: func(ev *InputEvent) {
			if st.down {
				end(ev, PanCancel, 0, 0)
			}
		},
	})
}
