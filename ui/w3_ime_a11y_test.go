package ui

import (
	"math"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
)

type stubIMEClient struct {
	text       string
	marked     string
	hasMarked  bool
	unmarkCnt  int
	replaceCnt int
	lastText   string
}

func (c *stubIMEClient) Selection() input.TextSelection {
	n := len(c.text)
	return input.TextSelection{Range: input.TextRange{Start: n, End: n}}
}
func (c *stubIMEClient) MarkedRange() (input.TextRange, bool) {
	if !c.hasMarked {
		return input.TextRange{}, false
	}
	return input.TextRange{Start: len(c.text) - len(c.marked), End: len(c.text)}, true
}
func (c *stubIMEClient) TextForRange(r input.TextRange) (string, input.TextRange) {
	s := min(max(r.Start, 0), len(c.text))
	e := min(max(r.End, s), len(c.text))
	return c.text[s:e], input.TextRange{Start: s, End: e}
}
func (c *stubIMEClient) ReplaceText(r *input.TextRange, text string) {
	c.replaceCnt++
	c.lastText = text
	if c.hasMarked {
		base := len(c.text) - len(c.marked)
		c.text = c.text[:base] + text
		c.marked = ""
		c.hasMarked = false
		return
	}
	c.text += text
}
func (c *stubIMEClient) SetMarkedText(r *input.TextRange, text string, sel input.TextRange) {
	if c.hasMarked {
		base := len(c.text) - len(c.marked)
		c.text = c.text[:base]
	}
	c.text += text
	c.marked = text
	c.hasMarked = text != ""
}
func (c *stubIMEClient) UnmarkText() {
	c.unmarkCnt++
	c.marked = ""
	c.hasMarked = false
}
func (c *stubIMEClient) CancelNativePreedit() {
	if c.hasMarked {
		base := len(c.text) - len(c.marked)
		c.text = c.text[:base]
		c.marked = ""
		c.hasMarked = false
	}
}
func (c *stubIMEClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	return geom.RectF{X: 0, Y: 0, W: 1, H: 16}, r, true
}
func (c *stubIMEClient) IndexForPoint(x, y float64) (int, bool) { return 0, true }

type mockIMESurface struct {
	driver.Surface
	cancelOnBlur bool
	prevClient   input.TextInputClient
	setCalls     int
	accessDeltas []*driver.AccessDelta
	accessTrees  []*driver.AccessTree
}

func (m *mockIMESurface) RequestFrame(osinput.FrameUrgency) {}
func (m *mockIMESurface) FrameNow()                         {}
func (m *mockIMESurface) SetTextInput(st input.TextInputState) {
	m.setCalls++
	if m.cancelOnBlur && m.prevClient != nil && (!st.Active || st.Client != m.prevClient) {
		// Simulate Darwin/Linux/Windows native cancel-on-blur teardown!
		if vc, ok := m.prevClient.(*viewTextInputClient); ok {
			if sc, ok2 := vc.TextInputClient.(*stubIMEClient); ok2 {
				sc.CancelNativePreedit()
			}
		}
	}
	if st.Active {
		m.prevClient = st.Client
	} else {
		m.prevClient = nil
	}
}
func (m *mockIMESurface) UpdateAccessibility(t *driver.AccessTree) {
	m.accessTrees = append(m.accessTrees, t)
}
func (m *mockIMESurface) UpdateAccessibilityDelta(d *driver.AccessDelta) {
	m.accessDeltas = append(m.accessDeltas, d)
}

// UIEMIT-12 (Gate G-13 UI half): Native-first IME blur teardown honors OS cancel-on-blur
// parity (SetTextInput runs BEFORE any fallback), while stranded headless preedit is
// cleaned up via unwrapped UnmarkText without re-entering SyncTextInput.
func TestIMEBlurTeardownNativeFirstAndStrandedFallback(t *testing.T) {
	t.Run("NativeBackendCancelsFirstWithoutCommitOverride", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 120, 1)
		ms := &mockIMESurface{cancelOnBlur: true}
		surf.AttachConn(&content.Conn{Surface: ms})

		clientA := &stubIMEClient{}
		clientB := &stubIMEClient{}
		var refA, refB Ref
		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(300), Px(120)).Body(func() {
				Box(c).Ref(&refA).Size(Px(100), Px(40)).Focusable().TextInput(TextInputOpts{Client: clientA})
				Box(c).Ref(&refB).Size(Px(100), Px(40)).Focusable().TextInput(TextInputOpts{Client: clientB})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus}, 20*time.Millisecond)

		refA.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		// Start IME preedit on clientA.
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextComposition, Text: "nihao"}, 40*time.Millisecond)
		if _, marked := clientA.MarkedRange(); !marked || clientA.text != "nihao" {
			t.Fatalf("expected active preedit 'nihao', got text=%q marked=%v", clientA.text, marked)
		}

		// Switch focus to B: native backend runs SetTextInput FIRST and cancels preedit (deleting "nihao").
		refB.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if _, marked := clientA.MarkedRange(); marked {
			t.Fatalf("clientA remained marked after focus switch")
		}
		if clientA.text != "" {
			t.Fatalf("native cancel-on-blur was overridden by premature Commit/UnmarkText: text=%q, want \"\"", clientA.text)
		}
		if clientA.unmarkCnt != 0 {
			t.Fatalf("fallback UnmarkText should not fire when native backend already cleared preedit: unmarkCnt=%d", clientA.unmarkCnt)
		}
	})

	t.Run("HeadlessStrandedPreeditFallbackUnmarksWithoutReentry", func(t *testing.T) {
		surf := rt.NewSurface(nil, 300, 120, 1)
		clientA := &stubIMEClient{}
		mountA := NewState(true)
		var refA, refPlain Ref
		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(300), Px(120)).Body(func() {
				if mountA.Get(c) {
					Box(c).Ref(&refA).Size(Px(100), Px(40)).Focusable().TextInput(TextInputOpts{Client: clientA})
				}
				Box(c).Ref(&refPlain).Size(Px(100), Px(40)).Focusable()
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus}, 20*time.Millisecond)

		refA.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextComposition, Text: "kanji"}, 40*time.Millisecond)
		if _, marked := clientA.MarkedRange(); !marked {
			t.Fatalf("expected marked preedit before blur")
		}

		// Blur to non-text focusable on headless surface (no native driver): fallback UnmarkText must clear stranded mark.
		refPlain.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if _, marked := clientA.MarkedRange(); marked || clientA.unmarkCnt != 1 {
			t.Fatalf("stranded preedit not cleaned on blur: marked=%v unmarkCnt=%d", marked, clientA.unmarkCnt)
		}

		// Re-focus, compose again, then unmount while composing: fallback UnmarkText must clean up too.
		refA.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextComposition, Text: "hana"}, 72*time.Millisecond)
		mountA.Set(false)
		_, _ = v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
		if _, marked := clientA.MarkedRange(); marked || clientA.unmarkCnt != 2 {
			t.Fatalf("stranded preedit not cleaned on unmount: marked=%v unmarkCnt=%d", marked, clientA.unmarkCnt)
		}
	})

	t.Run("SameNodeClientToNoInputMethodUnmarksStrandedClient", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 100, 1)
		clientA := &stubIMEClient{}
		useNoIM := NewState(false)
		var refA Ref
		v := newView(surf, func(c *Ctx) {
			opts := TextInputOpts{Client: clientA}
			if useNoIM.Get(c) {
				opts = TextInputOpts{Client: nil, NoInputMethod: true}
			}
			Box(c).Ref(&refA).Size(Px(100), Px(40)).Focusable().TextInput(opts)
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus}, 20*time.Millisecond)
		refA.Focus()
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextComposition, Text: "kaze"}, 40*time.Millisecond)
		if _, marked := clientA.MarkedRange(); !marked {
			t.Fatalf("expected active preedit before transitioning same node to NoInputMethod")
		}
		useNoIM.Set(true)
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		if _, marked := clientA.MarkedRange(); marked || clientA.unmarkCnt != 1 {
			t.Fatalf("same-node Client->NoInputMethod transition left preedit stranded: marked=%v unmarkCnt=%d", marked, clientA.unmarkCnt)
		}
	})
}

// UIEMIT-25: suppressNextTextInput survives unrelated intermediate events (PointerMove, KeyReleased),
// preserves Replace=true exemption, expires after >50ms, and clears on focus change.
func TestSuppressNextTextInputSurvivesIntermediateEventsAndExpires(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 100, 1)
	client := &stubIMEClient{}
	var refA, refB Ref
	v := newView(surf, func(c *Ctx) {
		Row(c).Size(Px(200), Px(100)).Body(func() {
			Box(c).Ref(&refA).Size(Px(100), Px(40)).Focusable().TextInput(TextInputOpts{Client: client}).
				OnKeyDown(func(ev *InputEvent) {
					if ev.Key == input.KeyA {
						ev.StopPropagation()
					}
				})
			Box(c).Ref(&refB).Size(Px(100), Px(40)).Focusable()
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus}, 20*time.Millisecond)
	refA.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	// 1. Handled KeyA followed by intermediate PointerMove + KeyReleased, then TextInput within 50ms -> MUST suppress!
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyA, Timestamp: 100 * time.Millisecond}, 100*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 10, Y: 10, Timestamp: 105 * time.Millisecond}, 105*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.KeyReleased, Key: input.KeyA, Timestamp: 110 * time.Millisecond}, 110*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "a", Timestamp: 115 * time.Millisecond}, 115*time.Millisecond)
	if client.replaceCnt != 0 {
		t.Fatalf("intermediate PointerMove/KeyReleased wiped suppressNextTextInput: replaceCnt=%d", client.replaceCnt)
	}

	// 2. Replace=true TextInput must NOT be suppressed even right after handled KeyA.
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyA, Timestamp: 200 * time.Millisecond}, 200*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "X", Replace: true, Timestamp: 205 * time.Millisecond}, 205*time.Millisecond)
	if client.replaceCnt != 1 || client.lastText != "X" {
		t.Fatalf("Replace=true TextInput was wrongly suppressed: count=%d last=%q", client.replaceCnt, client.lastText)
	}

	// 3. Stale suppression >50ms later must expire so later unrelated TextInput is not dropped.
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: input.KeyA, Timestamp: 300 * time.Millisecond}, 300*time.Millisecond)
	surf.HandleEvent(osinput.SurfaceEvent{Kind: osinput.TextInput, Text: "Y", Timestamp: 400 * time.Millisecond}, 400*time.Millisecond)
	if client.replaceCnt != 2 || client.lastText != "Y" {
		t.Fatalf("expired suppression (>50ms) wrongly blocked TextInput: count=%d last=%q", client.replaceCnt, client.lastText)
	}
}

// UIEMIT-04: Implicit a11y inference activates strictly under AccessibilityOn (MT-26:
// nodeFlagAccess stays 0 when AT is off), excludes passive hover wrappers, and syncs
// AccessFocus immediately without L2 rebuild churn or idle wakeups.
func TestImplicitAccessInferenceAndFocusSyncWithoutChurn(t *testing.T) {
	surf := rt.NewSurface(nil, 400, 200, 1)
	ms := &mockIMESurface{}
	surf.AttachConn(&content.Conn{Surface: ms})

	var txtID, btnID, foc1ID, foc2ID, tiID, tidID, hoverWrapID NodeID
	var foc1Ref, foc2Ref Ref
	client := &stubIMEClient{}
	builds := 0

	v := newView(surf, func(c *Ctx) {
		builds++
		Col(c).Size(Px(400), Px(200)).Body(func() {
			hoverWrapID = Box(c).Size(Px(100), Px(20)).Interactive(Interactive{
				Hover: Visual{}.Opacity(0.8),
			}).id
			txtID = Text(c, "Plain Label", TextStyle{Size: 14}).id
			btnID = Box(c).Size(Px(80), Px(24)).OnClick(func(*InputEvent) {}).id
			foc1ID = Box(c).Ref(&foc1Ref).Size(Px(80), Px(24)).Focusable().id
			foc2ID = Box(c).Ref(&foc2Ref).Size(Px(80), Px(24)).Focusable().id
			tiID = Box(c).Size(Px(80), Px(24)).TextInput(TextInputOpts{Client: client}).id
			tidID = Box(c).Size(Px(80), Px(24)).TestID("only-testid").id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// MT-26: When AT is off, NONE of the implicit nodes may carry nodeFlagAccess!
	for _, id := range []NodeID{txtID, btnID, foc1ID, foc2ID, tiID, tidID, hoverWrapID} {
		if v.hdr(id).Flags&nodeFlagAccess != 0 {
			t.Fatalf("node %d unexpectedly has nodeFlagAccess set while AccessibilityOn=false", id)
		}
	}

	// Enable AccessibilityOn and emit.
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	tree := surf.AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree")
	}
	byID := make(map[uint64]osinput.AccessNode, len(tree.Nodes))
	for _, n := range tree.Nodes {
		byID[n.ID] = n
	}
	if n, ok := byID[uint64(txtID)]; !ok || n.Role != input.RoleText || n.Label != "Plain Label" {
		t.Fatalf("implicit Text a11y node = (%+v, %v), want RoleText 'Plain Label'", n, ok)
	}
	if n, ok := byID[uint64(btnID)]; !ok || n.Role != input.RoleButton {
		t.Fatalf("implicit OnClick a11y node = (%+v, %v), want RoleButton", n, ok)
	}
	if _, ok := byID[uint64(foc1ID)]; !ok {
		t.Fatalf("implicit Focusable node %d missing from AccessTree", foc1ID)
	}
	if n, ok := byID[uint64(tiID)]; !ok || n.Role != input.RoleTextField {
		t.Fatalf("implicit TextInput a11y node = (%+v, %v), want RoleTextField", n, ok)
	}
	if n, ok := byID[uint64(tidID)]; !ok || n.TestID != "only-testid" {
		t.Fatalf("implicit TestID a11y node = (%+v, %v), want TestID 'only-testid'", n, ok)
	}
	if _, ok := byID[uint64(hoverWrapID)]; ok {
		t.Fatalf("passive hover-only layout wrapper %d should not bloat AccessTree", hoverWrapID)
	}

	// Move focus between foc1 and foc2 with NO focus subscribers:
	// 1. ZERO L2 rebuilds!
	// 2. AccessTree().FocusID updates IMMEDIATELY!
	// 3. OS bridge receives UpdateAccessibilityDelta on next frame!
	// 4. Subsequent idle frame skips rendering cleanly (zero idle churn)!
	buildsBefore := builds
	deltasBefore := len(ms.accessDeltas) + len(ms.accessTrees)
	foc1Ref.Focus()
	if got := surf.AccessTree().Focus; got != uint64(foc1ID) {
		t.Fatalf("after foc1Ref.Focus(): AccessTree().Focus = %d, want %d", got, foc1ID)
	}
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if builds != buildsBefore {
		t.Fatalf("focus change with no focus subscribers triggered L2 rebuild: %d -> %d", buildsBefore, builds)
	}
	if len(ms.accessDeltas)+len(ms.accessTrees) <= deltasBefore {
		t.Fatalf("focus change did not push accessibility update to OS surface")
	}

	foc2Ref.Focus()
	if got := surf.AccessTree().Focus; got != uint64(foc2ID) {
		t.Fatalf("after foc2Ref.Focus(): AccessTree().Focus = %d, want %d", got, foc2ID)
	}
	_, _ = v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	// Next completely idle frame must skip cleanly (zero churn).
	idleBefore := surf.IdleSkips
	rendered, _ := v.stepFrame(16*time.Millisecond, 80*time.Millisecond)
	if rendered || surf.IdleSkips <= idleBefore {
		t.Fatalf("expected idle frame after focus sync to skip cleanly: rendered=%v IdleSkips=%d->%d", rendered, idleBefore, surf.IdleSkips)
	}
}

// UIEMIT-04 verifier regressions:
// 1. syncAccessFocusToSurface preserves ClearColor/Opaque and does not double-commit inside rebuildFrame.
// 2. Implicit-a11y Draw node with TestID emits into AccessTree when AT is on while staying a pure Draw leaf when AT is off.
// 3. TestID("") produces no dangling ParentID, and reused TestID changes dirty AT emit.
func TestAccessFocusPreservesClearDrawLeafAndTestIDEdgeCases(t *testing.T) {
	t.Run("FocusSyncPreservesClearColorAndOpaque", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 100, 1)
		surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)
		var r1, r2 Ref
		v := newView(surf, func(c *Ctx) {
			Row(c).Size(Px(200), Px(100)).Body(func() {
				Box(c).Ref(&r1).Size(Px(80), Px(40)).Focusable()
				Box(c).Ref(&r2).Size(Px(80), Px(40)).Focusable()
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
		// Set opaque background on allocated rootNode and re-emit to establish ClearColor/Opaque.
		v.vis(v.rootNode).HasBg = true
		v.vis(v.rootNode).BgRGBA = [4]float32{0.2, 0.3, 0.4, 1}
		v.markEmitDirty()
		_, _ = v.stepFrame(16*time.Millisecond, 24*time.Millisecond)
		if !surf.ActiveMeta().Opaque || surf.WorkScene().ClearColor != [4]float32{0.2, 0.3, 0.4, 1} {
			t.Fatalf("initial opaque clear state not set: opaque=%v clear=%v", surf.ActiveMeta().Opaque, surf.WorkScene().ClearColor)
		}

		r1.Focus()
		if !surf.ActiveMeta().Opaque || surf.WorkScene().ClearColor != [4]float32{0.2, 0.3, 0.4, 1} {
			t.Fatalf("syncAccessFocusToSurface clobbered ClearColor/Opaque: opaque=%v clear=%v", surf.ActiveMeta().Opaque, surf.WorkScene().ClearColor)
		}
		// Focus during rebuildFrame (flushPendingFocus) must not fire an extra CommitScene before emitSnapshot.
		snapBefore := v.snapGen
		v.pendingFocus = pendingFocusReq{pending: true, ref: &r2}
		v.markEmitDirty()
		v.rebuildFrame()
		if v.snapGen != snapBefore+1 {
			t.Fatalf("rebuildFrame double-committed focus sync before emitSnapshot: snapGen %d -> %d, want +1", snapBefore, v.snapGen)
		}
		if surf.AccessTree().Focus != uint64(r2.nodeID()) {
			t.Fatalf("rebuildFrame focus = %d, want %d", surf.AccessTree().Focus, r2.nodeID())
		}
	})

	t.Run("ImplicitAccessDrawLeafAndTestIDEmptyAndUpdate", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 120, 1)
		tid := NewState("canvas-a")
		var drawID, emptyParentID, childTxtID NodeID
		v := newView(surf, func(c *Ctx) {
			Col(c).Size(Px(200), Px(120)).Body(func() {
				drawID = Box(c).Size(Px(60), Px(40)).TestID(tid.Get(c)).Draw(func(cv *Canvas, rect geom.RectF) {
					cv.FillRect(rect, RGBA(0.1, 0.5, 0.9, 1))
				}).id
				emptyParentID = Box(c).TestID("").Body(func() {
					childTxtID = Text(c, "inside-empty-tid", TextStyle{Size: 12}).id
				}).id
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		// When AT is off, drawID uses pure retained draw-leaf fast path!
		if ds := v.draws[drawID]; ds == nil || !ds.seg.active() {
			t.Fatalf("expected Draw+TestID node to retain pure draw-leaf segment while AT is off")
		}

		// Turn AT on: drawID must bail out of draw-leaf fast path and appear in AccessTree,
		// and childTxtID under TestID("") parent must NOT have a dangling ParentID!
		surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)
		_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		foundDraw := false
		foundChild := false
		for _, n := range surf.AccessTree().Nodes {
			if n.ID == uint64(drawID) && n.TestID == "canvas-a" {
				foundDraw = true
			}
			if n.ID == uint64(emptyParentID) {
				t.Fatalf("empty TestID(\"\") parent %d should not emit into AccessTree", emptyParentID)
			}
			if n.ID == uint64(childTxtID) {
				foundChild = true
				if n.ParentID == uint64(emptyParentID) {
					t.Fatalf("child Text %d has dangling ParentID pointing to empty TestID(\"\") parent %d", childTxtID, emptyParentID)
				}
			}
		}
		if !foundDraw || !foundChild {
			t.Fatalf("missing expected AccessTree nodes: foundDraw=%v foundChild=%v", foundDraw, foundChild)
		}

		// Updating TestID on reused node under AT must dirty emit and update AccessTree!
		tid.Set("canvas-b")
		_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
		foundUpdated := false
		for _, n := range surf.AccessTree().Nodes {
			if n.ID == uint64(drawID) && n.TestID == "canvas-b" {
				foundUpdated = true
			}
		}
		if !foundUpdated {
			t.Fatalf("reused Node.TestID update 'canvas-a'->'canvas-b' did not propagate to AccessTree")
		}
	})
}

// UIEMIT-16: Clip culling uses exact expandVisualDamageBounds (large shadows/borders)
// and protects non-clipping wrappers with overflowing float/transform descendants without
// disabling 1000-row scroll overscan culling.
func TestCullUsesExactVisualDamageBoundsAndProtectsOverflowingSubtree(t *testing.T) {
	t.Run("LargeShadowAndTranslatedDescendantNotPrematurelyCulled", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 200, 1)
		v := newView(surf, func(c *Ctx) {
			Box(c).Size(Px(200), Px(200)).Clip(ClipRect).Body(func() {
				// Box at X=-90, W=20 (right edge at -70 -> > 64px outside clip!)
				// with large shadow Blur=32, OffsetX=60 reaching well inside [0..200].
				Box(c).Pos(-90, 20).Size(Px(20), Px(40)).
					Shadow(Shadow{OffsetX: 60, Blur: 32, Color: RGBA(0, 0, 0, 0.8)})
				// Non-clipping wrapper placed outside clip (-120, 80) containing a child translated +150 into viewport!
				Box(c).Pos(-120, 80).Size(Px(40), Px(40)).Body(func() {
					Box(c).Size(Px(40), Px(40)).TranslateX(150).Bg(RGBA(0.9, 0.1, 0.1, 1))
				})
			})
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		ws := surf.WorkScene()
		foundRed := false
		for _, it := range ws.Items {
			if it.Color0[0] > 0.85 && it.Color0[1] < 0.2 {
				foundRed = true
				break
			}
		}
		if !foundRed {
			t.Fatalf("non-clipping wrapper outside clip wrongly culled translated child entering viewport")
		}
		if len(ws.Items) < 2 {
			t.Fatalf("expected large-offset shadow item to emit instead of hitting 64px cull cap (items=%d)", len(ws.Items))
		}
	})

	t.Run("PlainScrollListPreservesOverscanCulling", func(t *testing.T) {
		surf := rt.NewSurface(nil, 200, 100, 1)
		var scrollID NodeID
		v := newView(surf, func(c *Ctx) {
			scrollID = Col(c).Size(Px(200), Px(100)).Scroll().Body(func() {
				for range 200 {
					Box(c).Size(Px(200), Px(30)).Bg(RGBA(0.3, 0.3, 0.3, 1))
				}
			}).id
		}, RootOpts{DisableTasks: true})
		defer v.Detach()
		_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

		if len(v.cullExemptAncestors) != 0 {
			t.Fatalf("plain scroll list populated cullExemptAncestors=%d, want 0", len(v.cullExemptAncestors))
		}
		if sn := v.scrolls[scrollID]; sn == nil || !sn.hasClipSkipped {
			t.Fatalf("plain 200-row scroll list lost clip-overscan culling")
		}
	})
}

type focusedStubAccessProvider struct {
	focusIdx int
	hasFocus bool
	hits     int
}

func (p *focusedStubAccessProvider) AccessChildCount() int { return 2 }
func (p *focusedStubAccessProvider) AccessChild(i int) AccessChild {
	return AccessChild{
		Access: Access{Role: input.RoleListItem, Label: "vchild"},
		Bounds: geom.RectF{X: 10, Y: float64(i * 20), W: 40, H: 18},
	}
}
func (p *focusedStubAccessProvider) AccessAction(int, input.AccessActionKind, input.AccessActionEvent) bool {
	p.hits++
	return true
}
func (p *focusedStubAccessProvider) AccessFocusedChild() (int, bool) {
	return p.focusIdx, p.hasFocus
}

// UIEMIT-17: Virtual children emit AFTER parent (topological order for applySmall),
// project initial bounds via host transform, wire AccessFocusedProvider, and guard
// handleAccessAction against stale recycled IDs.
func TestVirtualAccessParentBeforeChildProjectedBoundsFocusedProviderAndStaleAction(t *testing.T) {
	surf := rt.NewSurface(nil, 300, 200, 1)
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)

	prov := &focusedStubAccessProvider{focusIdx: 1, hasFocus: true}
	var hostRef Ref
	var hostID NodeID

	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(300), Px(200)).Body(func() {
			hostID = Box(c).Ref(&hostRef).Pos(10, 10).Size(Px(100), Px(60)).
				Scale(2).TransformOrigin(0, 0).
				Focusable().
				Access(Access{Role: input.RoleList, Label: "Grid"}).
				AccessVirtual(prov).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	hostRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	tree := surf.AccessTree()
	if tree == nil {
		t.Fatal("expected non-nil AccessTree")
	}
	parentIdx, child0Idx, child1Idx := -1, -1, -1
	var child0Bounds geom.RectF
	for i, n := range tree.Nodes {
		switch n.ID {
		case uint64(hostID):
			parentIdx = i
		case virtualAccessID(hostID, 0):
			child0Idx = i
			child0Bounds = n.Bounds
		case virtualAccessID(hostID, 1):
			child1Idx = i
		}
	}
	if parentIdx < 0 || child0Idx < 0 || child1Idx < 0 {
		t.Fatalf("missing host/virtual nodes: parent=%d c0=%d c1=%d", parentIdx, child0Idx, child1Idx)
	}
	if !(parentIdx < child0Idx && parentIdx < child1Idx) {
		t.Fatalf("virtual children emitted before parent (breaks AccessDelta.applySmall): parent=%d c0=%d c1=%d", parentIdx, child0Idx, child1Idx)
	}
	// Host is at (10,10) scaled 2x around (0,0) -> (10,10) stays (10,10); child0 local offset (10,0) -> +20px X, 80x36 size!
	if math.Abs(child0Bounds.X-30) > 1.0 || math.Abs(child0Bounds.W-80) > 1.0 || math.Abs(child0Bounds.H-36) > 1.0 {
		t.Fatalf("virtual child initial bounds not projected through host Scale(2): got %+v, want X=30 W=80 H=36", child0Bounds)
	}
	if want := virtualAccessID(hostID, 1); tree.Focus != want {
		t.Fatalf("AccessFocusedProvider Focus = %d, want virtual child 1 (%d)", tree.Focus, want)
	}

	// Changing AccessFocusedProvider virtual index + re-emitting updates Focus cleanly.
	prov.focusIdx = 0
	v.syncAccessFocusToSurface()
	if want := virtualAccessID(hostID, 0); surf.AccessTree().Focus != want {
		t.Fatalf("updated AccessFocusedProvider Focus = %d, want virtual child 0 (%d)", surf.AccessTree().Focus, want)
	}

	// Stale recycled node ID before next emit must be rejected by handleAccessAction when AT is active.
	swapped := NewState(false)
	var oldBtnID, newBtnID NodeID
	newHits := 0
	surf2 := rt.NewSurface(nil, 200, 100, 1)
	surf2.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)
	v2 := newView(surf2, func(c *Ctx) {
		Col(c).Body(func() {
			Scope(c, func(c *Ctx) {
				if !swapped.Get(c) {
					oldBtnID = Box(c).Size(Px(50), Px(30)).Access(Access{Role: input.RoleButton, Label: "Old"}).id
				}
			})
			if swapped.Get(c) {
				newBtnID = Box(c).Size(Px(50), Px(30)).Access(Access{
					Role:  input.RoleButton,
					Label: "New",
					OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool {
						newHits++
						return true
					},
				}).id
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v2.Detach()
	_, _ = v2.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Swap and rebuild WITHOUT emitting yet -> oldBtnID slot recycled to newBtnID (gen bumped), not yet emitted!
	swapped.Set(true)
	v2.buildDirty()
	if newBtnID != oldBtnID {
		t.Fatalf("expected recycled NodeID: old=%d new=%d", oldBtnID, newBtnID)
	}
	if v2.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: uint64(oldBtnID), Action: input.AccessPress}) {
		t.Fatalf("stale AccessAction fired on un-emitted recycled node %d (hits=%d)", newBtnID, newHits)
	}
	// After emitting new tree, action on newBtnID succeeds.
	_, _ = v2.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !v2.handleAccessAction(osinput.SurfaceEvent{Kind: osinput.AccessAction, ID: uint64(newBtnID), Action: input.AccessPress}) || newHits != 1 {
		t.Fatalf("emitted new node AccessAction failed: hits=%d", newHits)
	}
}

// UIEMIT-18: Rebuilt node with unchanged semantic Access (even with fresh OnAction closure)
// must NOT dirty subtree emit when AT is active, while changed Label MUST dirty emit.
func TestAccessUnchangedReusedBuildDoesNotDirtyEmit(t *testing.T) {
	surf := rt.NewSurface(nil, 200, 100, 1)
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)

	tick := NewState(0)
	label := NewState("Save")
	var btnID NodeID

	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		lbl := label.Get(c)
		btnID = Box(c).Size(Px(80), Px(30)).Access(Access{
			Role:    input.RoleButton,
			Label:   lbl,
			Actions: input.ActionPress,
			OnAction: func(input.AccessActionKind, input.AccessActionEvent) bool {
				return true
			},
		}).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Unchanged Access semantic fields on reused build -> must NOT mark nodeDirtySubtreeEmit!
	tick.Set(1)
	v.buildDirty()
	if v.hdr(btnID).Dirty&nodeDirtySubtreeEmit != 0 {
		t.Fatalf("unchanged reused Node.Access dirtied nodeDirtySubtreeEmit while AT active")
	}

	// Changed Label -> MUST dirty emit and update AccessTree!
	label.Set("Saved")
	v.buildDirty()
	if v.hdr(btnID).Dirty&nodeDirtySubtreeEmit == 0 {
		t.Fatalf("changed Node.Access Label failed to dirty nodeDirtySubtreeEmit")
	}
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	foundSaved := false
	for _, n := range surf.AccessTree().Nodes {
		if n.ID == uint64(btnID) && n.Label == "Saved" {
			foundSaved = true
		}
	}
	if !foundSaved {
		t.Fatalf("AccessTree did not reflect updated Label 'Saved'")
	}
}

// UIEMIT-29 Pt 2: Decorative SVG with only TestID (empty Alt) must not create an unlabeled
// RoleImage node, while SVG with Alt emits RoleImage properly.
func TestDecorativeSVGWithTestIDDoesNotEmitUnlabeledRoleImage(t *testing.T) {
	doc, err := svg.Parse([]byte(`<svg width="16" height="16" viewBox="0 0 16 16"><rect width="16" height="16" fill="#fff"/></svg>`))
	if err != nil {
		t.Fatalf("svg.Parse: %v", err)
	}
	surf := rt.NewSurface(nil, 200, 100, 1)
	surf.SetEnv(osinput.Env{Scale: 1, AccessibilityOn: true}, osinput.EnvAccessibility)
	var decoID, imgID NodeID

	v := newView(surf, func(c *Ctx) {
		Row(c).Body(func() {
			decoID = SVG(c, doc, SVGOpts{Width: 16, Height: 16, TestID: "deco-icon"}).id
			imgID = SVG(c, doc, SVGOpts{Width: 16, Height: 16, Alt: "Save icon", TestID: "save-icon"}).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	if v.testIDs[decoID] != "deco-icon" {
		t.Fatalf("decorative SVG lost TestID: got %q", v.testIDs[decoID])
	}
	for _, n := range surf.AccessTree().Nodes {
		if n.ID == uint64(decoID) && n.Role == input.RoleImage {
			t.Fatalf("decorative SVG with empty Alt emitted unlabeled RoleImage: %+v", n)
		}
		if n.ID == uint64(imgID) {
			if n.Role != input.RoleImage || n.Label != "Save icon" || n.TestID != "save-icon" {
				t.Fatalf("labeled SVG a11y node = %+v, want RoleImage 'Save icon' / 'save-icon'", n)
			}
		}
	}
}
