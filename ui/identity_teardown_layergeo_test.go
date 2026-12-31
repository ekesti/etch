package ui

import (
	"math"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/transfer"
)

type testRecycledIMEClient struct {
	text string
	sel  input.TextSelection
	mark input.TextRange
	hasM bool
}

func (c *testRecycledIMEClient) Selection() input.TextSelection       { return c.sel }
func (c *testRecycledIMEClient) MarkedRange() (input.TextRange, bool) { return c.mark, c.hasM }
func (c *testRecycledIMEClient) TextForRange(r input.TextRange) (string, input.TextRange) {
	return c.text, input.TextRange{Start: 0, End: len(c.text)}
}
func (c *testRecycledIMEClient) ReplaceText(r *input.TextRange, s string) { c.text += s }
func (c *testRecycledIMEClient) SetMarkedText(r *input.TextRange, s string, sel input.TextRange) {
	c.mark, c.hasM = sel, true
}
func (c *testRecycledIMEClient) UnmarkText() { c.hasM = false }
func (c *testRecycledIMEClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	return geom.RectF{X: 4, Y: 6, W: 8, H: 16}, r, true
}
func (c *testRecycledIMEClient) IndexForPoint(x, y float64) (int, bool) { return 0, true }

// UIEMIT-01 + MT-23: same-build LIFO NodeID recycling must not hijack focus,
// fire OnBlur on the recycled node, leave L1/IME/shortcut capture desynced, or
// misroute capture/pressedChain/IME/DnD handles.
func TestSameBuildLIFORecyclingFocusCaptureIMEDnD(t *testing.T) {
	t.Parallel()

	t.Run("FocusIMEShortcutAndMT23", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		var idA, idB NodeID
		var genA, genB uint32
		blurA, blurB := 0, 0
		imeA := &testRecycledIMEClient{text: "a"}
		imeB := &testRecycledIMEClient{text: "b"}

		v := New(func(c *Ctx) {
			if !swapped.Get(c) {
				h := Box(c).Size(Px(100), Px(30)).
					Focus(FocusNode{CaptureShortcuts: true, OnBlur: func() { blurA++ }}).
					TextInput(TextInputOpts{Client: imeA})
				idA, genA = h.id, c.v.hdr(h.id).Gen
			} else {
				// Kind swap Box -> Row frees idA and LIFO-recycles the exact same NodeID.
				h := Row(c).Size(Px(100), Px(30)).
					Focus(FocusNode{OnBlur: func() { blurB++ }}).
					TextInput(TextInputOpts{Client: imeB})
				idB, genB = h.id, c.v.hdr(h.id).Gen
			}
		})
		defer v.Detach()
		v.rebuildFrame()
		v.setFocusedNode(idA, FocusOpts{}, true)
		if v.focusedID() != idA || !v.imeActive || v.surf.Router().Focused() != uint64(idA) {
			t.Fatalf("setup failed: focused=%d ime=%v router=%d", v.focusedID(), v.imeActive, v.surf.Router().Focused())
		}
		if !v.lastShortcutCaptureActive {
			t.Fatalf("expected shortcut capture active before swap")
		}
		oldIMEClient := v.imeClient
		if oldIMEClient == nil {
			t.Fatalf("expected imeClient initialized")
		}

		// Swap Box -> Row in one build pass so idB == idA with genB != genA.
		swapped.Set(true)
		v.rebuildFrame()

		if idB != idA || genB == genA {
			t.Fatalf("test setup did not recycle NodeID: A=(%d,%d) B=(%d,%d)", idA, genA, idB, genB)
		}
		if v.focusedID() != 0 || v.focused.valid() {
			t.Fatalf("recycled node hijacked focus: focused=%+v", v.focused)
		}
		if blurA != 0 || blurB != 0 {
			t.Fatalf("OnBlur should not fire on unmounted/recycled node: blurA=%d blurB=%d", blurA, blurB)
		}
		if v.surf.Router().Focused() != 0 {
			t.Fatalf("L1 router focus stale after recycled unmount: got %d, want 0", v.surf.Router().Focused())
		}
		if v.imeActive {
			t.Fatalf("IME remained active after focused node recycled")
		}
		if v.lastShortcutCaptureActive {
			t.Fatalf("shortcut capture remained active after focused node recycled")
		}
		if _, _, ok := oldIMEClient.BoundsForRange(input.TextRange{}); ok {
			t.Fatalf("stale viewTextInputClient.BoundsForRange succeeded on recycled node")
		}
		if _, ok := oldIMEClient.IndexForPoint(5, 5); ok {
			t.Fatalf("stale viewTextInputClient.IndexForPoint succeeded on recycled node")
		}

		// Focusing recycled B must allocate fresh IME client with B's generation.
		v.setFocusedNode(idB, FocusOpts{}, true)
		if v.focusedID() != idB || v.imeClient == nil || v.imeClient.node != (liveNode{id: idB, gen: genB}) {
			t.Fatalf("focusing recycled B failed to sync IME client: focused=%+v imeClient=%+v", v.focused, v.imeClient)
		}
	})

	t.Run("CaptureAndPressedChain", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		var idA, idB NodeID
		var genA, genB uint32
		movesB, cancelsB, clicksB := 0, 0, 0

		v := New(func(c *Ctx) {
			if !swapped.Get(c) {
				h := Box(c).Size(Px(100), Px(40)).Input(Input{
					OnPointerDown: func(ev *InputEvent) { ev.SetCapture() },
				})
				idA, genA = h.id, c.v.hdr(h.id).Gen
			} else {
				h := Row(c).Size(Px(100), Px(40)).Input(Input{
					OnPointerMove:   func(*InputEvent) { movesB++ },
					OnPointerCancel: func(*InputEvent) { cancelsB++ },
					OnClick:         func(*InputEvent) { clicksB++ },
				})
				idB, genB = h.id, c.v.hdr(h.id).Gen
			}
		})
		defer v.Detach()
		v.rebuildFrame()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
		if v.capturedNodeID() != idA || len(v.pressedChain) == 0 || v.pressedChain[0].id != idA {
			t.Fatalf("expected capture and pressedChain on A=%d, got cap=%d pressed=%+v", idA, v.capturedNodeID(), v.pressedChain)
		}

		swapped.Set(true)
		v.rebuildFrame()
		if idB != idA || genB == genA {
			t.Fatalf("did not recycle slot: A=(%d,%d) B=(%d,%d)", idA, genA, idB, genB)
		}
		if v.capturedNodeID() != 0 {
			t.Fatalf("capturedNodeID aliased recycled node: got %d, want 0", v.capturedNodeID())
		}

		// Move far away and release; B must NOT receive captured move, cancel, or click.
		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 400, Y: 400, Buttons: 1})
		v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 400, Y: 400, Button: 0, Buttons: 0})
		if movesB != 0 || cancelsB != 0 || clicksB != 0 {
			t.Fatalf("recycled B received stale events: moves=%d cancels=%d clicks=%d", movesB, cancelsB, clicksB)
		}
	})

	t.Run("DnDPendingActiveAndOSDropTarget", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		var srcA, srcB, dstA, dstB NodeID
		var srcGenA, srcGenB, dstGenA, dstGenB uint32
		startsB, entersB, leavesB := 0, 0, 0

		v := New(func(c *Ctx) {
			Col(c).Size(Px(200), Px(200)).Body(func() {
				if !swapped.Get(c) {
					s := Box(c).Size(Px(100), Px(40)).DragSource(DragSource{
						OnDragStart: func(*InputEvent) (DragPayload, bool) {
							return DragPayload{Local: "payload"}, true
						},
					})
					srcA, srcGenA = s.id, c.v.hdr(s.id).Gen
					d := Box(c).Size(Px(100), Px(40)).DropTarget(DropTarget{
						OnDragOver: func(*DragEvent) transfer.Operation { return transfer.Copy },
					})
					dstA, dstGenA = d.id, c.v.hdr(d.id).Gen
				} else {
					s := Row(c).Size(Px(100), Px(40)).DragSource(DragSource{
						OnDragStart: func(*InputEvent) (DragPayload, bool) {
							startsB++
							return DragPayload{Local: "b"}, true
						},
					})
					srcB, srcGenB = s.id, c.v.hdr(s.id).Gen
					d := Row(c).Size(Px(100), Px(40)).DropTarget(DropTarget{
						OnDragEnter: func(*DragEvent) { entersB++ },
						OnDragOver:  func(*DragEvent) transfer.Operation { return transfer.Copy },
						OnDragLeave: func() { leavesB++ },
					})
					dstB, dstGenB = d.id, c.v.hdr(d.id).Gen
				}
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		// Arm pending drag on srcA, hover osDropTarget on dstA, and simulate activeDrag hover on dstA.
		v.armPendingDrag(srcA, osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 10, Y: 10, Button: 0})
		v.osDropTarget = v.liveHandle(dstA)
		v.activeDrag = activeDragSession{
			state: DragState{Active: true, Payload: DragPayload{Local: "payload", Operations: transfer.Copy}},
			hover: v.liveHandle(dstA),
		}

		// Swap both nodes to recycle their slots.
		swapped.Set(true)
		v.rebuildFrame()
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

		if (srcB != srcA && srcB != dstA) || srcGenB == srcGenA || dstGenB == dstGenA {
			// At least verify generations changed when IDs match.
			if srcB == srcA && srcGenB == srcGenA {
				t.Fatalf("expected gen bump on recycled src %d", srcB)
			}
			if dstB == dstA && dstGenB == dstGenA {
				t.Fatalf("expected gen bump on recycled dst %d", dstB)
			}
		}

		// Pending drag must NOT start on recycled B.
		savedActive := v.activeDrag
		v.activeDrag = activeDragSession{}
		if v.maybeStartDragOnMove(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 80, Y: 80}, nil) || startsB != 0 {
			t.Fatalf("pendingDrag started on recycled source B: startsB=%d", startsB)
		}

		// OS drag leave must NOT call OnDragLeave on recycled B.
		v.handleExternalDragEvent(osinput.SurfaceEvent{Kind: osinput.DataDragLeave}, nil)
		if leavesB != 0 {
			t.Fatalf("osDropTarget fired OnDragLeave on recycled B: %d", leavesB)
		}

		// Active drag moving onto recycled B must NOT call OnDragLeave on B and MUST call OnDragEnter on B.
		v.activeDrag = savedActive
		de := DragEvent{Allowed: transfer.Copy}
		_, _ = v.negotiateDrop(&v.activeDrag.hover, dstB, &de, false)
		if leavesB != 0 || entersB != 1 {
			t.Fatalf("negotiateDrop on recycled B: leavesB=%d entersB=%d, want 0/1", leavesB, entersB)
		}
	})
}

// UIEMIT-02: recycled scopeID (empty scope and multi-scope grandchild LIFO recycling)
// must never retain stale focusOrderIndex state, detach live grandchildren, or panic OOB.
func TestMultiScopeLIFORecyclingFocusOrderIndex(t *testing.T) {
	t.Parallel()

	t.Run("EmptyRecycledScopeDropsStaleFocusables", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		var scID1, scID2 scopeID
		var scGen1, scGen2 uint32
		var tailID NodeID

		v := New(func(c *Ctx) {
			Col(c).Body(func() {
				// Inner Scope pops before the sibling below so scID1 is freed and
				// immediately LIFO-recycled by the empty Scope in the same build pass.
				Scope(c, func(c *Ctx) {
					if phase.Get(c) == 0 {
						Scope(c, func(sc *Ctx) {
							scID1 = sc.curScope
							scGen1 = sc.v.scopes[sc.curScope].gen
							Box(sc).Focusable()
							Box(sc).Focusable()
						})
					}
				})
				if phase.Get(c) == 1 {
					Scope(c, func(sc *Ctx) {
						scID2 = sc.curScope
						scGen2 = sc.v.scopes[sc.curScope].gen
						// Intentionally 0 children!
					})
				}
				tail := Box(c).Focusable()
				tailID = tail.id
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		if !v.handleTabNavigation(false) {
			t.Fatalf("initial Tab failed")
		}

		phase.Set(1)
		v.rebuildFrame()
		if scID2 != scID1 || scGen2 == scGen1 {
			t.Fatalf("expected recycled scopeID with bumped gen: (%d,%d) -> (%d,%d)", scID1, scGen1, scID2, scGen2)
		}
		v.Blur()
		if !v.handleTabNavigation(false) || v.focusedID() != tailID {
			t.Fatalf("Tab after empty recycled scope focused %d, want live tail %d", v.focusedID(), tailID)
		}
	})

	t.Run("MultiScopeGrandchildRecycleNoDetachOrOOB", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		innerDirty := NewState(0)
		var oldOuterSc, oldInnerSc, newChildSc, newSibSc scopeID
		var liveBtnA, liveBtnB NodeID

		v := New(func(c *Ctx) {
			Col(c).Body(func() {
				// Pop inner Scope first so oldOuterSc and oldInnerSc land on v.freeScopes
				// before the replacement scopes allocate in the exact same build pass.
				Scope(c, func(c *Ctx) {
					if phase.Get(c) == 0 {
						Scope(c, func(osc *Ctx) {
							oldOuterSc = osc.curScope
							for range 70 {
								Box(osc).Focusable()
							}
							Scope(osc, func(isc *Ctx) {
								oldInnerSc = isc.curScope
								_ = innerDirty.Get(isc)
								Box(isc).Focusable().TabIndex(2)
								Box(isc).Focusable()
							})
						})
					}
				})
				if phase.Get(c) == 1 {
					// Recycle freed scopeIDs under a different parent topology in the same build pass.
					Scope(c, func(osc *Ctx) {
						Scope(osc, func(isc *Ctx) {
							newChildSc = isc.curScope
							liveBtnA = Box(isc).Focusable().id
						})
					})
					Scope(c, func(osc *Ctx) {
						newSibSc = osc.curScope
						liveBtnB = Box(osc).Focusable().id
					})
				}
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		// Initialize focusOrderIndex across the deep multi-block scope tree.
		if !v.handleTabNavigation(false) {
			t.Fatalf("initial Tab failed")
		}
		// Dirty oldInnerSc before phase swap so its scopeID enters dirtyScopes first.
		innerDirty.Set(1)
		phase.Set(1)
		v.rebuildFrame()
		if newChildSc != oldInnerSc && newSibSc != oldInnerSc && newChildSc != oldOuterSc {
			t.Fatalf("expected same-build scope recycling: old=(%d,%d) new=(%d,%d)", oldOuterSc, oldInnerSc, newChildSc, newSibSc)
		}

		// Must not panic OOB on ps.blocks and must traverse liveBtnA -> liveBtnB cleanly!
		v.Blur()
		if !v.handleTabNavigation(false) || v.focusedID() != liveBtnA {
			t.Fatalf("first Tab focused %d, want liveBtnA=%d", v.focusedID(), liveBtnA)
		}
		if !v.handleTabNavigation(false) || v.focusedID() != liveBtnB {
			t.Fatalf("second Tab focused %d, want liveBtnB=%d", v.focusedID(), liveBtnB)
		}
		if !v.handleTabNavigation(false) || v.focusedID() != liveBtnA {
			t.Fatalf("wrap Tab focused %d, want liveBtnA=%d", v.focusedID(), liveBtnA)
		}
	})
}

// UISTATE-05: focusReaders must survive same-build NodeID recycling, mid-build Ref rebind,
// and unmount of an unfocused node observed by a clean sibling Memo.
func TestFocusReadersRecycledNodeIDAndMidBuildRefRebind(t *testing.T) {
	t.Parallel()

	t.Run("SameBuildRecycledNodeID", func(t *testing.T) {
		t.Parallel()
		swapKind := NewState(false)
		targetRef := &Ref{}
		var observedFocused bool
		var idA, idB NodeID

		v := New(func(c *Ctx) {
			observedFocused = targetRef.IsFocused(c)
			if !swapKind.Get(c) {
				h := Box(c).Ref(targetRef).Focusable()
				idA = h.id
			} else {
				h := Row(c).Ref(targetRef).Focusable()
				idB = h.id
			}
		})
		defer v.Detach()
		v.rebuildFrame()

		swapKind.Set(true)
		v.rebuildFrame()
		if idB != idA {
			t.Fatalf("expected recycled NodeID: idA=%d idB=%d", idA, idB)
		}

		targetRef.Focus()
		v.rebuildFrame()
		if !observedFocused {
			t.Fatalf("focus listener permanently unsubscribed after recycled NodeID")
		}
	})

	t.Run("MidBuildRefRebindToDifferentNode", func(t *testing.T) {
		t.Parallel()
		useSecond := NewState(false)
		targetRef := &Ref{}
		var observedFocused bool

		v := New(func(c *Ctx) {
			observedFocused = targetRef.IsFocused(c)
			if !useSecond.Get(c) {
				Key(c, "a", func() { Box(c).Ref(targetRef).Focusable() })
			} else {
				Key(c, "filler", func() { Box(c) })
				Key(c, "b", func() { Row(c).Ref(targetRef).Focusable() })
			}
		})
		defer v.Detach()
		v.rebuildFrame()

		useSecond.Set(true)
		v.rebuildFrame()

		targetRef.Focus()
		v.rebuildFrame()
		if !observedFocused {
			t.Fatalf("focus listener lost after mid-build Ref rebind to new NodeID")
		}
	})

	t.Run("CleanSiblingMemoResubscribesOnTargetUnmount", func(t *testing.T) {
		t.Parallel()
		swapTarget := NewState(false)
		targetRef := &Ref{}
		var memoObserved bool

		v := New(func(c *Ctx) {
			Col(c).Body(func() {
				Scope(c, func(sc *Ctx) {
					if !swapTarget.Get(sc) {
						Box(sc).Ref(targetRef).Focusable()
					} else {
						Row(sc).Ref(targetRef).Focusable()
					}
				})
				Memo(c, 1, func(mc *Ctx, _ int) {
					memoObserved = targetRef.IsFocused(mc)
					Box(mc)
				})
			})
		})
		defer v.Detach()
		v.rebuildFrame()

		// Swap unfocused target inside sibling Scope while Memo stays clean on its own key.
		swapTarget.Set(true)
		v.rebuildFrame()

		// Focusing the replaced target must wake the sibling Memo!
		targetRef.Focus()
		v.rebuildFrame()
		if !memoObserved {
			t.Fatalf("clean sibling Memo did not re-subscribe after target node unmounted")
		}
	})
}

// UISTATE-12: dev_override must be mutex-synced, generation-checked, cleaned on unmount,
// and must not clobber reactive updates to non-overridden fields or corrupt orig* on double-apply.
func TestDevOverrideGenNonClobberAndUnmountCleanup(t *testing.T) {
	t.Parallel()
	widthSt := NewState(float32(100))
	bgSt := NewState(Hex(0x112233))
	swapped := NewState(false)
	var idA, idB NodeID

	v := New(func(c *Ctx) {
		if !swapped.Get(c) {
			h := Box(c).W(Px(widthSt.Get(c))).H(Px(40)).Bg(bgSt.Get(c))
			idA = h.id
		} else {
			h := Row(c).W(Px(80)).H(Px(40)).Bg(Hex(0x445566))
			idB = h.id
		}
	})
	defer v.Detach()
	v.rebuildFrame()

	red := "#FF0000"
	if err := v.Dev().setNodeOverride(idA, ctl.NodeOverridePatch{Bg: &red}); err != nil {
		t.Fatalf("setNodeOverride: %v", err)
	}

	// Reactive update to non-overridden W AND overridden Bg must work cleanly across double-apply (layout + emit).
	widthSt.Set(220)
	bgSt.Set(Hex(0x00FF00))
	v.rebuildFrame()
	if gotW := v.box(idA).Rect[2]; gotW != 220 {
		t.Fatalf("reactive W clobbered by dev_override: got %v, want 220", gotW)
	}
	wantRed := Hex(0xFF0000).Premul()
	if v.vis(idA).BgRGBA != wantRed {
		t.Fatalf("Bg override lost after reactive rebuild: got %v, want %v", v.vis(idA).BgRGBA, wantRed)
	}

	// Clearing override must restore latest reactive app Bg (#00FF00), NOT stale #112233 or overridden #FF0000,
	// and must keep reactive W=220!
	v.Dev().ClearNodeOverride(idA)
	wantGreen := Hex(0x00FF00).Premul()
	if v.vis(idA).BgRGBA != wantGreen {
		t.Fatalf("ClearNodeOverride restored wrong Bg: got %v, want %v", v.vis(idA).BgRGBA, wantGreen)
	}
	if gotW := v.box(idA).Rect[2]; gotW != 220 {
		t.Fatalf("ClearNodeOverride clobbered W: got %v, want 220", gotW)
	}

	// Re-apply override, then unmount and LIFO-recycle idA into idB: override must be cleaned up.
	if err := v.Dev().setNodeOverride(idA, ctl.NodeOverridePatch{Bg: &red}); err != nil {
		t.Fatalf("re-apply setNodeOverride: %v", err)
	}
	swapped.Set(true)
	v.rebuildFrame()
	if idB != idA {
		t.Fatalf("expected recycled NodeID: A=%d B=%d", idA, idB)
	}
	if v.dev.hasOverrides.Load() {
		t.Fatalf("override not cleaned on unmount")
	}
	wantB := Hex(0x445566).Premul()
	if v.vis(idB).BgRGBA != wantB {
		t.Fatalf("recycled node B inherited stale override Bg: got %v, want %v", v.vis(idB).BgRGBA, wantB)
	}
}

// UISTATE-13p3, UISTATE-14, UISTATE-17, UIEMIT-29: centralized unmount teardown,
// Presence KeepMounted true->false unmount, motion kind-swap release, and h.ok() guards.
func TestCentralizedTeardownDevScopePresenceMotionAndNodeOK(t *testing.T) {
	t.Parallel()

	t.Run("AuxMapsDevScopeAndKeepMountedUnmount", func(t *testing.T) {
		t.Parallel()
		mounted := NewState(true)
		keepMounted := NewState(true)
		var childSc scopeID
		var childNode NodeID
		var presScopeNode NodeID
		presMounted := 0

		v := New(func(c *Ctx) {
			Col(c).Body(func() {
				if mounted.Get(c) {
					Key(c, "child-scope", func() {
						Scope(c, func(sc *Ctx) {
							childSc = sc.curScope
							h := Box(sc).Size(Px(40), Px(40)).
								OnOutsidePress(func(*InputEvent) {}).
								Interactive(Interactive{Hover: Visual{}.Opacity(0.5)}).
								OnLayout(func(geom.RectF, geom.RectF) {})
							childNode = h.id
						})
					})
				}
				Key(c, "pres-scope", func() {
					presScopeNode = Presence(c, false, PresenceSpec{KeepMounted: keepMounted.Get(c)}, func(pc *Ctx, _ PresenceState) {
						presMounted++
						Box(pc).Size(Px(20), Px(20))
					}).id
				})
			})
		})
		defer v.Detach()
		v.Dev().SetDiagnostics(true)
		v.rebuildFrame()

		if len(v.outsidePress) == 0 || v.hdr(childNode).InteractIdx == 0 || len(v.onLayoutMemos) == 0 {
			t.Fatalf("expected aux maps populated before unmount: outside=%d interIdx=%d layout=%d",
				len(v.outsidePress), v.hdr(childNode).InteractIdx, len(v.onLayoutMemos))
		}
		if _, ok := v.dev.scopeRebuildsMap[childSc]; !ok {
			t.Fatalf("expected childSc=%d in scopeRebuildsMap", childSc)
		}
		if presMounted != 1 {
			t.Fatalf("expected KeepMounted Presence rendered once while closed, got %d", presMounted)
		}

		// Unmount childSc and flip Presence KeepMounted true -> false while visible==false.
		mounted.Set(false)
		keepMounted.Set(false)
		v.rebuildFrame()

		if _, ok := v.outsidePress[childNode]; ok {
			t.Fatalf("outsidePress leaked node %d on unmount", childNode)
		}
		if v.hdr(childNode).InteractIdx != 0 {
			t.Fatalf("interact slot leaked on node %d after unmount", childNode)
		}
		if _, ok := v.onLayoutMemos[childNode]; ok {
			t.Fatalf("onLayoutMemos leaked node %d on unmount", childNode)
		}
		v.dev.mu.Lock()
		_, hasReb := v.dev.scopeRebuildsMap[childSc]
		_, hasTrig := v.dev.scopeTriggers[childSc]
		_, hasStreak := v.dev.drivenStreaks[childSc]
		v.dev.mu.Unlock()
		v.dev.scopeMetaMu.RLock()
		_, hasMeta := v.dev.scopeMeta[childSc]
		v.dev.scopeMetaMu.RUnlock()
		if hasReb || hasTrig || hasStreak || hasMeta {
			t.Fatalf("devClearScope leaked scope %d maps: reb=%v trig=%v streak=%v meta=%v",
				childSc, hasReb, hasTrig, hasStreak, hasMeta)
		}
		// Verify Presence unmounted its kept-mounted child when KeepMounted flipped false.
		if presScopeNode == 0 || v.hdr(presScopeNode).FirstChild != 0 {
			t.Fatalf("Presence child remained mounted after KeepMounted true->false")
		}
	})

	t.Run("MotionSlotKindSwapReleasesChanExpr", func(t *testing.T) {
		t.Parallel()
		useSpring := NewState(false)
		targetSt := NewState(float32(0))
		var gotCh Channel

		v := New(func(c *Ctx) {
			if !useSpring.Get(c) {
				base := Spring(c, 1, SpringSpec{Instant: true})
				gotCh = Lerp(c, 0, 10, base)
			} else {
				_ = Spring(c, 1, SpringSpec{Instant: true})
				gotCh = Spring(c, targetSt.Get(c), SpringSpec{Stiffness: 300, Damping: 30})
			}
			Box(c).Bind().TranslateX(gotCh)
		})
		defer v.Detach()
		v.rebuildFrame()
		exprCh := gotCh.ch
		if !exprCh.Valid() {
			t.Fatalf("expected valid ChanExpr channel")
		}

		// Swap slot 1 from ChanExpr -> ChanSpring with target=0, then animate to 100.
		useSpring.Set(true)
		v.rebuildFrame()
		if gotCh.ch == exprCh {
			t.Fatalf("expected ChanExpr->ChanSpring swap to release & allocate fresh channel, still %v", gotCh.ch)
		}
		if v.surf.ChannelBank().Valid(exprCh) {
			t.Fatalf("old ChanExpr channel %v was not released on kind swap", exprCh)
		}
		if v.scopes[1].motions[1].kind != rt.ChanSpring {
			t.Fatalf("motionSlot.kind = %v, want ChanSpring", v.scopes[1].motions[1].kind)
		}

		targetSt.Set(100)
		v.rebuildFrame()
		for i := 1; i <= 60; i++ {
			_, _ = v.stepFrame(16*time.Millisecond, time.Duration(i)*16*time.Millisecond)
		}
		val, ok := v.surf.ChannelBank().Value(gotCh.ch)
		if !ok || math.Abs(float64(val-100)) > 1 {
			t.Fatalf("swapped spring did not animate to 100: val=%v ok=%v", val, ok)
		}
	})

	t.Run("UIEMIT29StaleHandleMethodsNoOp", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		var staleBox, staleText, liveRecycledBox, liveRecycledText Node

		v := New(func(c *Ctx) {
			Col(c).Body(func() {
				Scope(c, func(c *Ctx) {
					if !swapped.Get(c) {
						staleBox = Box(c).Size(Px(40), Px(40))
						staleText = Text(c, "old", TextStyle{Size: 12})
					}
				})
				if swapped.Get(c) {
					liveRecycledText = Text(c, "new", TextStyle{Size: 14})
					liveRecycledBox = Row(c).Size(Px(40), Px(40))
				}
			})
		})
		defer v.Detach()
		v.rebuildFrame()
		swapped.Set(true)
		v.rebuildFrame()
		if liveRecycledText.id != staleText.id || liveRecycledText.gen == staleText.gen {
			t.Fatalf("expected staleText slot recycled: old=(%d,%d) new=(%d,%d)", staleText.id, staleText.gen, liveRecycledText.id, liveRecycledText.gen)
		}
		if liveRecycledBox.id != staleBox.id || liveRecycledBox.gen == staleBox.gen {
			t.Fatalf("expected staleBox slot recycled: old=(%d,%d) new=(%d,%d)", staleBox.id, staleBox.gen, liveRecycledBox.id, liveRecycledBox.gen)
		}

		// Stale handles must be rejected by h.ok() and never mutate live recycled slots.
		staleRef := &Ref{}
		staleBox.Ref(staleRef)
		staleBox.exportLayer(7, true)
		staleBox.Animate(Anim{Key: 99})
		staleBox.Interactive(Interactive{Hover: Visual{}.Opacity(0.2)})
		staleBox.Draw(func(*Canvas, geom.RectF) {})
		staleBox.DrawOver(func(*Canvas, geom.RectF) {})
		staleBox.Selectable()
		staleText.FontSize(99)

		if staleRef.nodeID() != 0 {
			t.Fatalf("stale Ref() bound to recycled node %d", staleRef.nodeID())
		}

		if v.vis(liveRecycledBox.id).HasExport || v.vis(liveRecycledBox.id).HasAnim {
			t.Fatalf("stale exportLayer/Animate mutated recycled node")
		}
		if v.nodeInteractIf(liveRecycledBox.id) != nil {
			t.Fatalf("stale Interactive/Selectable mutated recycled node")
		}
		if v.draws[liveRecycledBox.id] != nil {
			t.Fatalf("stale Draw/DrawOver mutated recycled node")
		}
		if tx := v.nodeText(liveRecycledText.id); tx == nil || tx.style.Size != 14 {
			t.Fatalf("stale updateTextStyle mutated recycled text node: got %v", tx)
		}
	})
}

// UIEMIT-06: brush borders, Canvas.FillPathBrush, Canvas.PunchHole (rect & rounded),
// and Canvas.PushLayer must project local bounds and register AddLayerGeo so L1 scroll
// ticks reproject LayerOp.Bounds accurately with zero L2 rebuilds.
func TestAddLayerGeoBrushBorderAndCanvasLayersProjection(t *testing.T) {
	t.Parallel()

	sr := software.NewRenderer(300, 300, 1)
	defer sr.Destroy()

	scroll := &ScrollState{}
	grad := LinearGradient(0, ColorStop(0, RGBA(1, 0, 0, 1)), ColorStop(1, RGBA(0, 0, 1, 1)))
	var builds int

	v := newHeadlessView(sr, 300, 300, 1, func(c *Ctx) {
		builds++
		Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: scroll}).Body(func() {
			// 1. Brush border inside scroll container (at y=40..90).
			Box(c).Size(Px(120), Px(40))
			Box(c).Size(Px(100), Px(50)).Border(Border{Width: 4, Brush: grad})
			// 2. Canvas layers: FillPathBrush, rectangular PunchHole, rounded PunchHole, PushLayer.
			Box(c).Size(Px(100), Px(400)).Draw(func(cv *Canvas, r geom.RectF) {
				var pb svg.PathBuilder
				pb.MoveTo(float32(r.X)+10, float32(r.Y)+10)
				pb.LineTo(float32(r.X)+60, float32(r.Y)+10)
				pb.LineTo(float32(r.X)+60, float32(r.Y)+40)
				pb.Close()
				cv.FillPathBrush(pb.Build(), svg.FillNonZero, grad)

				// Rectangular PunchHole (0 items emitted inside layer!).
				cv.PunchHole(geom.RectF{X: r.X + 5, Y: r.Y + 60, W: 30, H: 20}, [4]float32{})

				// Rounded PunchHole.
				cv.PunchHole(geom.RectF{X: r.X + 5, Y: r.Y + 90, W: 30, H: 20}, [4]float32{4, 4, 4, 4})

				// Canvas.PushLayer with nested PushTranslate.
				cv.PushLayer(0.5, BlendNormal)
				cv.PushTranslate(10, 15)
				cv.FillRect(geom.RectF{X: r.X, Y: r.Y + 120, W: 40, H: 25}, RGBA(0, 1, 0, 1))
				cv.PopTransform()
				cv.PopLayer()
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	// Pre-scroll to y=20 before first emit so curXF has non-zero translation on frame 0 too!
	scroll.ScrollTo(0, 20)
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}
	ws := v.surf.WorkScene()
	if len(ws.LayerOps) < 8 {
		t.Fatalf("expected >= 8 LayerOps (brush border + FillPathBrush + 2 PunchHoles + PushLayer), got %d", len(ws.LayerOps))
	}

	// Snapshot all non-pop LayerOp bounds at scrollY=20, verifying frame 0 already projected by -20!
	type opSnap struct {
		idx    int
		kind   scene.LayerOpKind
		bounds geom.RectF
	}
	var snaps []opSnap
	for i, op := range ws.LayerOps {
		if op.Kind == scene.LayerOpPop || op.Kind == scene.LayerOpMaskEnd {
			continue
		}
		if op.Bounds.W <= 0 || op.Bounds.H <= 0 {
			t.Fatalf("LayerOp[%d] kind=%v has empty bounds %+v", i, op.Kind, op.Bounds)
		}
		snaps = append(snaps, opSnap{idx: i, kind: op.Kind, bounds: op.Bounds})
	}
	// Verify rectangular PunchHole (BlendDstIn, single op without mask) projected at y = 90 + 60 - 20 = 130 (NOT local 150!).
	foundRectHole := false
	for _, op := range ws.LayerOps {
		if op.Kind == scene.LayerOpPush && op.Blend == scene.BlendDstIn && math.Abs(op.Bounds.Y-130) < 1e-2 && math.Abs(op.Bounds.H-20) < 1e-2 {
			foundRectHole = true
			break
		}
	}
	if !foundRectHole {
		t.Fatalf("rectangular Canvas.PunchHole did not project local bounds on frame 0: LayerOps=%+v", ws.LayerOps)
	}

	// Scroll purely in L1 from y=20 -> y=70 (delta +50) without L2 rebuild!
	buildsBefore := builds
	scroll.ScrollTo(0, 70)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("scroll StepFrame: %v", err)
	}
	if builds != buildsBefore {
		t.Fatalf("expected 0 L2 rebuilds during L1 scroll tick, got +%d", builds-buildsBefore)
	}
	ws2 := v.surf.WorkScene()
	for _, sn := range snaps {
		got := ws2.LayerOps[sn.idx].Bounds
		wantY := sn.bounds.Y - 50
		if math.Abs(got.Y-wantY) > 1e-2 || math.Abs(got.X-sn.bounds.X) > 1e-2 || math.Abs(got.W-sn.bounds.W) > 1e-2 || math.Abs(got.H-sn.bounds.H) > 1e-2 {
			t.Fatalf("LayerOp[%d] kind=%v did not reproject via AddLayerGeo on L1 scroll: before=%+v after=%+v wantY=%v",
				sn.idx, sn.kind, sn.bounds, got, wantY)
		}
	}
}

// UIEMIT-06 regression: text-only Canvas.PushLayer (KindGlyphRun) at glyphStart==0
// and glyphStart>=500 must register accurate AddLayerGeo (neither dropped when
// glyphStart==0 nor bloated to glyphStart DIPs when glyphStart>0) and reproject on L1 scroll.
func TestCanvasPushLayerDrawTextGlyphRunAddLayerGeo(t *testing.T) {
	t.Parallel()

	sr := software.NewRenderer(300, 300, 1)
	defer sr.Destroy()

	scroll := &ScrollState{}
	var builds int
	var shortLayout, fillerLayout *text.Layout

	v := newHeadlessView(sr, 300, 300, 1, func(c *Ctx) {
		builds++
		if shortLayout == nil {
			shortLayout = c.v.textSys.Layout(text.Params{
				Text:  "Hi",
				Style: text.Style{Size: 14},
			})
			fillerLayout = c.v.textSys.Layout(text.Params{
				Text:  strings.Repeat("abcdefghij", 60), // 600 glyphs -> pushes second run's glyphStart >= 600
				Style: text.Style{Size: 12},
				Width: 280,
			})
		}
		Col(c).Size(Px(300), Px(200)).Scroll(ScrollOpts{State: scroll}).Body(func() {
			Box(c).Size(Px(280), Px(450)).Draw(func(cv *Canvas, r geom.RectF) {
				// 1. Text-only PushLayer at glyphStart == 0 (first glyph run in segment!).
				cv.PushLayer(0.6, BlendNormal)
				cv.DrawText(float32(r.X)+10, float32(r.Y)+20, shortLayout, RGBA(1, 1, 1, 1))
				cv.PopLayer()

				// Emit >= 600 glyphs outside any PushLayer so the next run has glyphStart >= 600.
				cv.DrawText(float32(r.X)+10, float32(r.Y)+50, fillerLayout, RGBA(0.8, 0.8, 0.8, 1))

				// 2. Text-only PushLayer with DrawTextColored at glyphStart >= 600.
				cv.PushLayer(0.6, BlendNormal)
				cv.DrawTextColored(float32(r.X)+10, float32(r.Y)+160, shortLayout, RGBA(1, 1, 1, 1), []TextColorSpan{
					{Start: 0, End: 1, Color: RGBA(1, 0, 0, 1)},
					{Start: 1, End: 2, Color: RGBA(0, 1, 0, 1)},
				})
				cv.PopLayer()
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	scroll.ScrollTo(0, 10)
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial stepFrame: %v", err)
	}
	ws := v.surf.WorkScene()
	var pushOps []int
	for i, op := range ws.LayerOps {
		if op.Kind == scene.LayerOpPush {
			pushOps = append(pushOps, i)
		}
	}
	if len(pushOps) != 2 {
		t.Fatalf("expected 2 text-only LayerOpPush ops, got %d (%+v)", len(pushOps), ws.LayerOps)
	}
	b0Before := ws.LayerOps[pushOps[0]].Bounds
	b1Before := ws.LayerOps[pushOps[1]].Bounds

	// Scroll purely in L1 by +40 DIPs with zero L2 rebuilds!
	buildsBefore := builds
	scroll.ScrollTo(0, 50)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("scroll stepFrame: %v", err)
	}
	if builds != buildsBefore {
		t.Fatalf("expected 0 L2 rebuilds during L1 scroll, got +%d", builds-buildsBefore)
	}
	ws2 := v.surf.WorkScene()
	b0After := ws2.LayerOps[pushOps[0]].Bounds
	b1After := ws2.LayerOps[pushOps[1]].Bounds

	// Both text-only layers must have reprojected downward by -40 DIPs (Y moved from ~10 to ~-30 and ~150 to ~110).
	if math.Abs(b0After.Y-(float64(20-50))) > 6 || b0After.Y >= b0Before.Y-30 {
		t.Fatalf("glyphStart==0 text PushLayer did not reproject on L1 scroll: before=%+v after=%+v", b0Before, b0After)
	}
	if math.Abs(b1After.Y-(float64(160-50))) > 6 || b1After.Y >= b1Before.Y-30 {
		t.Fatalf("glyphStart>=600 text PushLayer did not reproject on L1 scroll: before=%+v after=%+v", b1Before, b1After)
	}
	// Neither layer may bloat to glyphStart (>= 600 DIPs)!
	if b0After.W <= 0 || b0After.W > 120 || b1After.W <= 0 || b1After.W > 120 {
		t.Fatalf("text PushLayer LayerGeo bloated width (glyphStart leak?): b0=%+v b1=%+v", b0After, b1After)
	}
}
