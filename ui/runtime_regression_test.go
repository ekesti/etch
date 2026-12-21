package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

// Switching a scheduledTimerSlot to a different *View must not unlock an unlocked mutex.
func TestTimerSyncSwitchViewNoUnlockCrash(t *testing.T) {
	t.Parallel()
	v1 := New(func(*Ctx) {})
	v2 := New(func(*Ctx) {})
	defer v1.Detach()
	defer v2.Detach()

	firedV1 := 0
	firedV2 := 0
	slot := &scheduledTimerSlot{heapIdx: -1}
	slot.sync(true, v1, 0, 50*time.Millisecond, 0, true, func() { firedV1++ })
	// Switching to v2 previously unlocked v1.timersMu without locking it (fatal runtime error).
	slot.sync(true, v2, 1, 50*time.Millisecond, 0, true, func() { firedV2++ })

	v1.advanceTimers(100 * time.Millisecond)
	v2.advanceTimers(100 * time.Millisecond)
	if firedV1 != 0 || firedV2 != 1 {
		t.Fatalf("firedV1=%d firedV2=%d, want 0 and 1", firedV1, firedV2)
	}
	slot.Dispose()
}

// syncTrapStack must not panic on re-entrant shrink when multiple traps close,
// and must not hijack focus onto a recycled NodeID with a different generation.
func TestFocusTrapReentrantSyncAndRecycledRestoreID(t *testing.T) {
	t.Parallel()
	showOuter := NewState(true)
	showInner := NewState(true)
	var trigKey NodeKey
	var innerBtnKey NodeKey

	v := New(func(c *Ctx) {
		Key(c, "trigger", func() {
			trig := Box(c).Focusable()
			trigKey = trig.Key()
		})
		if showOuter.Get(c) {
			Key(c, "trap-outer", func() {
				Box(c).Focus(FocusNode{Trap: true, RestoreFocus: true}).Body(func() {
					Key(c, "outer-btn", func() { Box(c).Focusable() })
					if showInner.Get(c) {
						Key(c, "trap-inner", func() {
							Box(c).Focus(FocusNode{Trap: true, RestoreFocus: true}).Body(func() {
								Key(c, "inner-btn", func() {
									b := Box(c).Focusable()
									innerBtnKey = b.Key()
								})
							})
						})
					}
				})
			})
		}
	})
	defer v.Detach()
	v.rebuildFrame()

	v.focusKey(trigKey)
	// Rebuild while traps are open; focus inside inner trap.
	v.focusKey(innerBtnKey)
	// Force trapStack to hold both outer (restore->trigger) and inner (restore->outer-btn).
	v.trapStack = v.trapStack[:0]
	outerID := v.hdr(v.resolveNodeKey(innerBtnKey)).Parent
	outerTrapID := v.hdr(outerID).Parent
	trigID := v.resolveNodeKey(trigKey)
	v.trapStack = append(v.trapStack,
		focusTrapEntry{trapID: outerTrapID, restoreID: trigID, restoreGen: v.hdr(trigID).Gen, restoreKey: trigKey, restoreVis: true, restoreFocus: true},
		focusTrapEntry{trapID: outerID, restoreID: outerTrapID, restoreGen: v.hdr(outerTrapID).Gen, restoreVis: true, restoreFocus: true},
	)

	// Close BOTH traps simultaneously: previously popped inner, called setFocusedNode -> re-entrant
	// syncTrapStack shrank v.trapStack -> OOB panic on next loop iteration!
	showInner.Set(false)
	showOuter.Set(false)
	v.rebuildFrame()
	v.reconcileFocusState()

	gotKey, ok := v.FocusedKey()
	if !ok || gotKey != trigKey {
		t.Fatalf("expected focus restored to trigger (%d), got (%d, ok=%v)", trigKey, gotKey, ok)
	}

	// Part B: recycled restoreID with mismatched generation must NOT hijack focus.
	showRecycled := NewState(false)
	showTrap2 := NewState(false)
	var origID, recycledID NodeID
	var origGen uint32

	var v2 *Root
	v2 = New(func(c *Ctx) {
		if !showRecycled.Get(c) {
			h := Box(c).Focusable()
			origID = h.id
			origGen = c.v.hdr(h.id).Gen
		} else {
			h := Box(c).Focusable()
			recycledID = h.id
		}
		if showTrap2.Get(c) {
			Key(c, "trap2", func() {
				Box(c).Focus(FocusNode{Trap: true, RestoreFocus: true}).Body(func() {
					Key(c, "t2-btn", func() { Box(c).Focusable() })
				})
			})
		}
	})
	defer v2.Detach()
	v2.rebuildFrame()
	v2.setFocusedNode(origID, FocusOpts{}, true)

	// Open trap2: records origID + origGen (with no restoreKey to test ID/gen check directly).
	showTrap2.Set(true)
	v2.rebuildFrame()
	v2.reconcileFocusState()
	if len(v2.trapStack) != 1 {
		t.Fatalf("expected 1 trap on stack, got %d", len(v2.trapStack))
	}
	v2.trapStack[0].restoreKey = 0

	// Replace orig node so its NodeID slot is recycled with a new Gen, then close trap2.
	showRecycled.Set(true)
	showTrap2.Set(false)
	v2.rebuildFrame()
	v2.reconcileFocusState()
	if recycledID == origID && v2.hdr(recycledID).Gen != origGen && v2.focusedNode == recycledID {
		t.Fatalf("recycled node %d (gen %d != %d) hijacked restored focus", recycledID, v2.hdr(recycledID).Gen, origGen)
	}
}

// State[T] with interface-containing struct must not panic on Set.
func TestStateStrictComparable(t *testing.T) {
	t.Parallel()
	type box struct{ V any }
	st := NewState(box{V: []int{1, 2}})
	// Must not panic comparing uncomparable dynamic slice inside interface field.
	st.Set(box{V: []int{1, 2}})
	st.Set(box{V: map[string]int{"a": 1}})

	stAny := NewState[any]([]string{"x"})
	stAny.Set([]string{"x"})
	stAny.Set(func() {})

	stNum := NewState(10)
	stNum.Set(30)
	if got := stNum.Peek(); got != 30 {
		t.Fatalf("Peek after Set = %d, want 30", got)
	}
}

type trackedDisposer struct {
	id       int
	disposed *int
}

func (d *trackedDisposer) Dispose() { *d.disposed++ }

// Use init that reallocates v.scopes and ss.uses must not write into a dead backing array.
func TestUseInitReallocatesScopesAndUses(t *testing.T) {
	t.Parallel()
	tick := NewState(0)
	show := NewState(true)
	initCalls := 0
	disposed := 0
	var lastGot *trackedDisposer

	v := New(func(c *Ctx) {
		_ = tick.Get(c)
		if !show.Get(c) {
			return
		}
		lastGot = Use(c, func(d *trackedDisposer) {
			initCalls++
			// Force c.v.scopes and ss.uses reallocation during init().
			for i := range 32 {
				Key(c, i, func() {
					_ = Use(c, func(v *int) { *v = i })
					Scope(c, func(c *Ctx) {
						Box(c)
					})
				})
			}
			d.id = 777
			d.disposed = &disposed
		})
	})
	defer v.Detach()
	v.rebuildFrame()
	if initCalls != 1 || lastGot == nil || lastGot.id != 777 {
		t.Fatalf("initial Use failed: initCalls=%d got=%v", initCalls, lastGot)
	}

	// Rebuild must find the stored slot (init must NOT run again).
	tick.Set(1)
	v.rebuildFrame()
	if initCalls != 1 {
		t.Fatalf("Use slot was lost after reallocation: initCalls=%d, want 1", initCalls)
	}

	// Unmount must dispose the stored value.
	show.Set(false)
	v.rebuildFrame()
	if disposed != 1 {
		t.Fatalf("Use disposer was lost after reallocation: disposed=%d, want 1", disposed)
	}
}

// StopPropagation between same-node .OnKeyDown/.OnPointerDown/.OnClick and Input.* handlers.
func TestSameNodeStopPropagation(t *testing.T) {
	t.Parallel()
	var keyOuter, keyInner int
	var downInner, downOuter int
	var clickOuter, clickInner int
	var targetKey NodeKey

	v := New(func(c *Ctx) {
		Key(c, "target", func() {
			h := Box(c).Pos(0, 0).Size(Px(100), Px(100)).Focusable().
				Input(Input{
					Opaque: true,
					OnKeyDown: func(*InputEvent) {
						keyInner++
					},
					OnPointerDown: func(ev *InputEvent) {
						downInner++
						ev.StopPropagation()
					},
					OnClick: func(*InputEvent) {
						clickInner++
					},
				}).
				OnKeyDown(func(ev *InputEvent) {
					keyOuter++
					ev.StopPropagation()
				}).
				OnPointerDown(func(*InputEvent) {
					downOuter++
				}).
				OnClick(func(ev *InputEvent) {
					clickOuter++
					ev.StopPropagation()
				})
			targetKey = h.Key()
		})
	})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	v.focusKey(targetKey)

	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyUp})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 20, Button: 0})

	if keyOuter != 1 || keyInner != 0 {
		t.Fatalf("KeyDown StopPropagation leaked: outer=%d inner=%d, want 1/0", keyOuter, keyInner)
	}
	if downInner != 1 || downOuter != 0 {
		t.Fatalf("PointerDown StopPropagation leaked: inner=%d outer=%d, want 1/0", downInner, downOuter)
	}
	if clickOuter != 1 || clickInner != 0 {
		t.Fatalf("Click StopPropagation leaked: outer=%d inner=%d, want 1/0", clickOuter, clickInner)
	}
}

// WakeAfter re-arms cleanly when triggered again on subsequent rebuilds.
func TestWakeAfterRearmsSameDelay(t *testing.T) {
	t.Parallel()
	epoch := NewState(uint64(1))
	builds := 0
	v := New(func(c *Ctx) {
		builds++
		_ = epoch.Get(c)
		if builds == 1 || builds == 3 {
			c.WakeAfter(50 * time.Millisecond)
		}
	})
	defer v.Detach()
	v.stepFrame(0, 0)
	v.stepFrame(60*time.Millisecond, 60*time.Millisecond)
	if builds != 2 {
		t.Fatalf("first wake builds = %d, want 2", builds)
	}
	// Same delay, bumped epoch -> re-arms and wakes again!
	epoch.Set(2)
	v.stepFrame(10*time.Millisecond, 70*time.Millisecond)
	v.stepFrame(60*time.Millisecond, 130*time.Millisecond)
	if builds != 4 {
		t.Fatalf("second wake builds = %d, want 4", builds)
	}
}

// ScrollBoth diagonal scroll must apply BOTH DX and DY without short-circuiting.
func TestScrollBothDiagonalAppliesBothAxes(t *testing.T) {
	t.Parallel()
	st := &ScrollState{}
	v := New(func(c *Ctx) {
		Box(c).Pos(0, 0).Size(Px(100), Px(100)).Scroll(ScrollOpts{State: st, Axes: ScrollBoth}).Body(func() {
			Box(c).Size(Px(400), Px(400))
		})
	})
	defer v.Detach()
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// 1. Direct ScrollState.ApplyScroll with both dx and dy.
	st.ApplyScroll(20, 30, input.ScrollPhaseChanged, true)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	x1, y1 := st.Offset()
	if x1 <= 0 || y1 <= 0 {
		t.Fatalf("ApplyScroll diagonal dropped axis: offset=(%v, %v), want both > 0", x1, y1)
	}

	// 2. Fallback PointerScroll event with both DX and DY.
	v.dispatchEvent(input.SurfaceEvent{
		Kind:        input.PointerScroll,
		X:           50,
		Y:           50,
		DX:          15,
		DY:          25,
		Precise:     true,
		ScrollPhase: input.ScrollPhaseChanged,
		Timestamp:   48 * time.Millisecond,
	})
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	x2, y2 := st.Offset()
	if x2 <= x1 || y2 <= y1 {
		t.Fatalf("PointerScroll diagonal dropped axis: before=(%v,%v) after=(%v,%v)", x1, y1, x2, y2)
	}
}

// Stale Handle must check node liveness & generation and never mutate a recycled node.
func TestStaleHandleGenGuard(t *testing.T) {
	t.Parallel()
	phase := NewState(0)
	var staleH, freshH Node

	v := New(func(c *Ctx) {
		if phase.Get(c) == 0 {
			Key(c, "a", func() { staleH = Box(c).Bg(Hex(0x112233)) })
		} else {
			Key(c, "b", func() { freshH = Box(c).Bg(Hex(0x445566)) })
		}
	})
	defer v.Detach()
	v.rebuildFrame()
	if !staleH.Valid() {
		t.Fatal("expected initial handle Valid")
	}

	phase.Set(1)
	v.rebuildFrame()
	if staleH.Valid() {
		t.Fatal("expected unmounted/recycled handle Valid() == false")
	}
	wantBg := v.vis(freshH.id).BgRGBA
	staleH.Bg(Hex(0xFF0000)).Disabled(true)
	if v.vis(freshH.id).BgRGBA != wantBg || v.isNodeDisabled(freshH.id) {
		t.Fatalf("stale Handle mutated recycled node %d", freshH.id)
	}
}

// Wide-gamut PremulRGBA, IsZero consistency, and scoped scratch gen/scope safety.
func TestColorWideGamutIsZeroAndScopedScratchSafety(t *testing.T) {
	t.Parallel()
	wg := PremulRGBA(1.25, -0.15, 0.5, 1.5)
	p := wg.Premul()
	if p[0] != 1.25 || p[1] != -0.15 || p[2] != 0.5 || p[3] != 1.0 {
		t.Fatalf("PremulRGBA clamped wide-gamut RGB or failed to clamp A: %v", p)
	}
	if !(Color{}).IsZero() {
		t.Fatal("expected unset Color{} to report IsZero()==true")
	}
	if DisplayP3(0, 0, 0, 0).IsZero() || Oklch(0, 0, 0, 0).IsZero() || Transparent().IsZero() || RGBA(0, 0, 0, 0).IsZero() {
		t.Fatal("expected explicit zero-alpha DisplayP3/Oklch/Transparent/RGBA to report IsZero()==false")
	}
	if RGBA(0, 0, 0, 0) != Transparent() || HexA(0x00000000) != Transparent() || Hex(0xFF0000).WithAlpha(0) != Transparent() || Hex(0xFF0000).ScaleAlpha(0) != Transparent() {
		t.Fatal("expected zero-alpha sRGB constructors to equal Transparent()")
	}

	colSt := NewState(Transparent())
	valSt := NewState(float32(0.25))
	tickA := NewState(0)
	mountA := NewState(true)
	var savedCol Color
	var savedFloat Channel
	var reactiveTransparentIsZero bool

	v := New(func(c *Ctx) {
		if mountA.Get(c) {
			Scope(c, func(c *Ctx) {
				_ = tickA.Get(c)
				rf := Spring(c, valSt.Get(c), SpringSpec{Instant: true})
				rc := Mix(c, colSt.Get(c), Transparent(), rf)
				reactiveTransparentIsZero = rc.IsZero()
				if tickA.Peek() == 0 {
					savedCol = rc
					savedFloat = rf
				}
			})
		}
	})
	defer v.Detach()
	v.rebuildFrame()

	if reactiveTransparentIsZero {
		t.Fatal("reactive transparent Mix color must not report IsZero()==true")
	}

	// Rebuilding scope A while its channel stays mounted must preserve live handles (Memo-safe).
	tickA.Set(1)
	v.rebuildFrame()
	if _, ok := v.ctx.colorExprAt(savedCol.exprHandle()); !ok {
		t.Fatal("live Mix Color handle was dropped after owning scope rebuilt")
	}
	if ch, _, ok := v.resolveFloatChannel(savedFloat, &v.ctx); !ok || !ch.Valid() {
		t.Fatal("live persistent Channel was dropped after owning scope rebuilt")
	}

	// Unmounting scope A releases its channel -> stale handles must now be rejected and fall back statically.
	mountA.Set(false)
	v.rebuildFrame()
	if _, ok := v.ctx.colorExprAt(savedCol.exprHandle()); ok {
		t.Fatal("stale Color handle from unmounted scope was accepted")
	}
	if _, _, ok := v.resolveFloatChannel(savedFloat, &v.ctx); ok {
		t.Fatal("stale Float handle from unmounted scope was accepted")
	}
	ch, fb, ok := v.resolveFloatChannel(savedFloat, &v.ctx)
	if ok || ch != (rt.ChannelID(0)) || fb != 0.25 {
		t.Fatalf("stale Float fallback = (ch=%v, val=%v, ok=%v), want (0, 0.25, false)", ch, fb, ok)
	}
}
