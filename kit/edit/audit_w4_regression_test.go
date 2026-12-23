package edit_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestKITEDIT06InheritEnvTextStyleDirAndKeepSpaces(t *testing.T) {
	t.Parallel()
	valBig := ui.NewState("abc")
	valSpace := ui.NewState("abc   ")
	var bufBig, bufSpace *edit.TextBuffer
	var rtlInputKey ui.NodeKey
	var rtlBuf *edit.TextBuffer

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(300), ui.Px(220)).Body(func() {
			// Inherit EnvTextStyle (size 24) when opts.Style is zero.
			ui.WithTextStyle(c, text.Style{Size: 24}, func() {
				edit.TextInput(c, valBig, edit.TextInputOpts{
					RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						bufBig = st.Buffer
						return ui.Node{}
					},
				}).Size(ui.Px(260), ui.Px(40))
			})
			// Trailing spaces must advance caret strictly beyond non-space prefix (KeepSpaces: true).
			edit.TextInput(c, valSpace, edit.TextInputOpts{
				Style: text.Style{Size: 14},
				RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
					bufSpace = st.Buffer
					return ui.Node{}
				},
			}).Size(ui.Px(260), ui.Px(30))
			// Ancestor Dir(ui.DirRTL) propagates to TextInput via EffectiveDir().
			ui.Box(c).Dir(ui.DirRTL).Size(ui.Px(260), ui.Px(30)).Body(func() {
				rtlInputKey = edit.TextInput(c, ui.NewState("مرحبا"), edit.TextInputOpts{
					Style: text.Style{Size: 14},
					RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
						rtlBuf = st.Buffer
						return ui.Node{}
					},
				}).Size(ui.Px(260), ui.Px(30)).Key()
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 240, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if bufBig == nil || bufSpace == nil || rtlBuf == nil {
		t.Fatal("expected all TextBuffers initialized")
	}
	// Inherited Size=24 must produce a noticeably taller caret than Size=14.
	crBig := bufBig.CaretRect()
	crSpace := bufSpace.CaretRect()
	if crBig.H <= crSpace.H+4 {
		t.Fatalf("expected WithTextStyle(Size:24) caret height > Size:14 + 4: got big=%.2f normal=%.2f", crBig.H, crSpace.H)
	}

	// Trailing spaces must advance caret beyond "abc".
	bufSpace.SetSelectionRunes(3, 3)
	xBeforeSpaces := bufSpace.CaretRect().X
	bufSpace.SetSelectionRunes(6, 6)
	xAfterSpaces := bufSpace.CaretRect().X
	if xAfterSpaces <= xBeforeSpaces+2 {
		t.Fatalf("expected trailing spaces to advance CaretRect().X: before=%.2f after=%.2f", xBeforeSpaces, xAfterSpaces)
	}

	// RTL ancestor direction: Caret at offset 0 in RTL paragraph sits to the RIGHT of Caret at end.
	tv.Focus(rtlInputKey)
	tv.StepFrame(16 * time.Millisecond)
	rtlBuf.SetSelectionRunes(0, 0)
	xStart := rtlBuf.CaretRect().X
	rtlBuf.SetSelectionRunes(rtlBuf.RuneCount(), rtlBuf.RuneCount())
	xEnd := rtlBuf.CaretRect().X
	if xStart <= xEnd {
		t.Fatalf("expected ancestor DirRTL to lay out Arabic right-to-left (startX %.2f > endX %.2f)", xStart, xEnd)
	}
	tv.AssertNoDevWarnings(t)
}

func TestKITEDIT08BareModifierAndUnhandledKeySkipMemoRebuild(t *testing.T) {
	t.Parallel()
	val := ui.NewState("hello")
	var inputKey ui.NodeKey
	var memoBuilds int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(260), ui.Px(60)).Body(func() {
			inputKey = edit.TextInput(c, val, edit.TextInputOpts{
				Style: text.Style{Size: 14},
				RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
					memoBuilds++
					return ui.Node{}
				},
			}).Size(ui.Px(220), ui.Px(30)).Key()
		})
	}, uitest.TestRootOpts{Width: 280, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.Focus(inputKey)
	tv.StepFrame(16 * time.Millisecond)
	baseBuilds := memoBuilds

	// Bare modifier keys and unhandled function keys must NOT trigger Memo rebuilds.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUnknown, Code: input.CodeShiftLeft, Mods: input.ModShift})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyUnknown, Code: input.CodeControlLeft, Mods: input.ModCtrl})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyF2})
	tv.StepFrame(16 * time.Millisecond)

	if memoBuilds != baseBuilds {
		t.Fatalf("bare modifier / unhandled key triggered TextInput Memo rebuild: %d -> %d", baseBuilds, memoBuilds)
	}

	// Real handled navigation key (KeyLeft) still updates caret cleanly.
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyLeft})
	tv.StepFrame(16 * time.Millisecond)
	if memoBuilds == baseBuilds {
		t.Fatal("expected handled KeyLeft to update TextInput Memo")
	}
	tv.AssertNoDevWarnings(t)
}

func TestKITEDIT09LargeDocViewportClippedSelectionAndLocalGraphemeBackspace(t *testing.T) {
	t.Parallel()
	var sb strings.Builder
	for i := range 300 {
		fmt.Fprintf(&sb, "Paragraph %03d: alpha beta gamma delta epsilon zeta eta theta\n", i)
	}
	// Append complex graphemes at the end to verify local grapheme window accuracy:
	// combining mark, ZWJ family emoji, and two consecutive regional indicator flag pairs.
	sb.WriteString("tail e\u0301 👨‍👩‍👧‍👦 🇺🇸🇫🇷")
	buf := edit.NewTextBuffer(sb.String())
	buf.Multiline = true
	var scroll ui.ScrollState
	var areaKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(320), ui.Px(140)).Body(func() {
			areaKey = edit.TextArea(c, nil, edit.TextAreaOpts{
				Buffer: buf,
				Scroll: &scroll,
				Style:  text.Style{Size: 14},
			}).Size(ui.Px(300), ui.Px(120)).Key()
		})
	}, uitest.TestRootOpts{Width: 340, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	tv.Focus(areaKey)
	tv.StepFrame(16 * time.Millisecond)

	// SelectAll on a 300-paragraph doc (~20KB) must viewport-clip SelectionRects
	// and keep BoundsForRange bounded without shaping all 300 paragraphs.
	buf.SelectAll()
	tv.StepFrame(16 * time.Millisecond)
	rects := buf.SelectionRects()
	if len(rects) == 0 {
		t.Fatal("expected non-empty visible SelectionRects after SelectAll")
	}
	if len(rects) >= 60 {
		t.Fatalf("expected SelectionRects viewport-clipped (<< 300 paragraphs), got %d rects", len(rects))
	}
	br, _, ok := buf.BoundsForRange(input.TextRange{Start: 0, End: buf.Len()})
	if !ok || br.W <= 0 || br.H <= 0 {
		t.Fatalf("expected valid viewport-bounded BoundsForRange, got (%+v, ok=%v)", br, ok)
	}

	// Verify local grapheme Backspace on large doc handles RI flag pairs, ZWJ family, and combining marks.
	end := buf.RuneCount()
	buf.SetSelectionRunes(end, end)
	buf.Backspace() // deletes 🇫🇷
	if !strings.HasSuffix(buf.Text(), "🇺🇸") {
		t.Fatalf("after 1st Backspace expected suffix 🇺🇸, got tail %q", buf.Text()[len(buf.Text())-20:])
	}
	buf.Backspace() // deletes 🇺🇸
	if !strings.HasSuffix(buf.Text(), "👨‍👩‍👧‍👦 ") {
		t.Fatalf("after 2nd Backspace expected suffix family+space, got tail %q", buf.Text()[len(buf.Text())-30:])
	}
	buf.Backspace() // space
	buf.Backspace() // deletes entire ZWJ family 👨‍👩‍👧‍👦
	if !strings.HasSuffix(buf.Text(), "e\u0301 ") {
		t.Fatalf("after ZWJ Backspace expected suffix e+comb+space, got tail %q", buf.Text()[len(buf.Text())-20:])
	}
	buf.Backspace() // space
	buf.Backspace() // deletes combining e\u0301 cleanly
	if !strings.HasSuffix(buf.Text(), "tail ") {
		t.Fatalf("after combining-mark Backspace expected suffix 'tail ', got tail %q", buf.Text()[len(buf.Text())-20:])
	}
	tv.StepFrame(16 * time.Millisecond)
	tv.AssertNoDevWarnings(t)
}

func TestKITEDIT10RebindStateAndBufferAndLiveTextAreaLineBoxesOnScroll(t *testing.T) {
	t.Parallel()
	stateA := ui.NewState("from-A")
	stateB := ui.NewState("from-B")
	useB := ui.NewState(false)
	var seenText string

	// 1. Rebinding TextInput value state must invalidate ui.Memo immediately.
	tv1, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		st := stateA
		if useB.Get(c) {
			st = stateB
		}
		edit.TextInput(c, st, edit.TextInputOpts{
			Style: text.Style{Size: 14},
			RenderText: func(c *ui.Ctx, rs edit.TextInputRenderState) ui.Node {
				seenText = rs.Text
				return ui.Node{}
			},
		}).Size(ui.Px(200), ui.Px(30))
	}, uitest.TestRootOpts{Width: 240, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tv1: %v", err)
	}
	defer tv1.Close()
	tv1.StepFrame(0)
	if seenText != "from-A" {
		t.Fatalf("initial seenText = %q, want from-A", seenText)
	}
	useB.Set(true)
	tv1.StepFrame(16 * time.Millisecond)
	if seenText != "from-B" {
		t.Fatalf("after rebind seenText = %q, want from-B", seenText)
	}
	stateB.Set("updated-B")
	tv1.StepFrame(16 * time.Millisecond)
	if seenText != "updated-B" {
		t.Fatalf("after mutating rebound stateB seenText = %q, want updated-B", seenText)
	}
	tv1.AssertNoDevWarnings(t)

	// 1b. Rebinding TextInput Buffer (bufA -> bufB -> nil internalBuf restore).
	bufA := edit.NewTextBuffer("buf-A")
	bufB := edit.NewTextBuffer("buf-B")
	bufMode := ui.NewState(0) // 0=bufA, 1=bufB, 2=nil(internal)
	fallbackVal := ui.NewState("internal-val")
	var seenBufText string
	tvBuf, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		var b *edit.TextBuffer
		var v *ui.State[string]
		switch bufMode.Get(c) {
		case 0:
			b = bufA
		case 1:
			b = bufB
		default:
			v = fallbackVal
		}
		edit.TextInput(c, v, edit.TextInputOpts{
			Buffer: b,
			Style:  text.Style{Size: 14},
			RenderText: func(c *ui.Ctx, rs edit.TextInputRenderState) ui.Node {
				seenBufText = rs.Text
				return ui.Node{}
			},
		}).Size(ui.Px(200), ui.Px(30))
	}, uitest.TestRootOpts{Width: 240, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tvBuf: %v", err)
	}
	defer tvBuf.Close()
	tvBuf.StepFrame(0)
	if seenBufText != "buf-A" {
		t.Fatalf("bufMode 0 seenBufText = %q, want buf-A", seenBufText)
	}
	bufMode.Set(1)
	tvBuf.StepFrame(16 * time.Millisecond)
	if seenBufText != "buf-B" {
		t.Fatalf("bufMode 1 seenBufText = %q, want buf-B", seenBufText)
	}
	bufMode.Set(2)
	tvBuf.StepFrame(16 * time.Millisecond)
	if seenBufText != "internal-val" {
		t.Fatalf("bufMode 2 (nil Buffer -> internalBuf) seenBufText = %q, want internal-val", seenBufText)
	}
	if bufB.Text() != "buf-B" {
		t.Fatalf("switching Buffer to nil mutated old external bufB: got %q", bufB.Text())
	}
	tvBuf.AssertNoDevWarnings(t)

	// 2. TextArea LineBoxes in AccessTree must update live on L1 scroll when accessibility is enabled.
	var sb strings.Builder
	for i := range 20 {
		fmt.Fprintf(&sb, "Line %02d\n", i)
	}
	val := ui.NewState(sb.String())
	var scroll ui.ScrollState
	tv2, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(260), ui.Px(100)).Body(func() {
			edit.TextArea(c, val, edit.TextAreaOpts{
				Scroll: &scroll,
				Style:  text.Style{Size: 14},
				Label:  "ScrollEditor",
			}).Size(ui.Px(240), ui.Px(80))
		})
	}, uitest.TestRootOpts{Width: 280, Height: 120, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot tv2: %v", err)
	}
	defer tv2.Close()
	tv2.SetAccessibility(true)
	tv2.StepFrame(0)

	findLine0Y := func() float64 {
		tree := tv2.AccessTree()
		for _, n := range tree.Nodes {
			if n.Role == input.RoleTextField && n.Label == "ScrollEditor" && len(n.LineBoxes) > 0 {
				return n.LineBoxes[0].Bounds.Y
			}
		}
		return -9999
	}
	yBefore := findLine0Y()
	if yBefore == -9999 {
		t.Fatal("expected ScrollEditor LineBoxes before scroll")
	}
	scroll.ScrollTo(0, 50)
	tv2.Settle(5)
	yAfter := findLine0Y()
	if yAfter >= yBefore-40 {
		t.Fatalf("expected LineBoxes[0].Y to shift up by ~50 on L1 scroll: before=%.2f after=%.2f", yBefore, yAfter)
	}
	tv2.AssertNoDevWarnings(t)
}

func TestKITEDIT16NumberInputShiftHomeEndAndTooltipExtAttach(t *testing.T) {
	t.Parallel()
	val := ui.NewState(12345.0)
	var inpKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(260), ui.Px(120)).Body(func() {
			nh := edit.NumberInput(c, val, func(c *ui.Ctx, p edit.NumberInputParts) {
				p.Input().Size(ui.Px(140), ui.Px(28))
			}, edit.NumberInputOpts{
				HasMin: true,
				Min:    0,
				HasMax: true,
				Max:    99999,
				Step:   10,
				Style:  text.Style{Size: 14},
				Label:  "Amount",
			}).Pos(20, 20).Size(ui.Px(160), ui.Px(30))
			overlay.AttachTooltip(c, nh, func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
				h.Size(ui.Px(100), ui.Px(24)).Body(func() {
					ui.Text(c, "Enter amount", text.Style{Size: 12})
				})
			}, overlay.TooltipOpts{Label: "Enter amount", OpenDelay: 10 * time.Millisecond})
			inpKey = nh.Key()
		})
	}, uitest.TestRootOpts{Width: 280, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// Focus the inner TextInput by clicking inside NumberInput.
	tv.ClickAt(60, 35)
	tv.StepFrame(16 * time.Millisecond)
	st := tv.Harness().TextInputState()
	if !st.Active {
		t.Fatal("expected NumberInput inner TextInput active on click")
	}

	// Shift+Home must select text inside TextInput, NOT clamp value to Min (0)!
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome, Mods: input.ModShift})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != 12345 {
		t.Fatalf("Shift+Home overwrote NumberInput value to %v, want 12345", val.Peek())
	}
	sel := st.Client.Selection()
	if sel.Range.Start == sel.Range.End {
		t.Fatalf("expected Shift+Home to create non-empty text selection, got %+v", sel)
	}

	// Bare Home still clamps to Min (0) and bare End clamps to Max (99999).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyHome})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != 0 {
		t.Fatalf("bare Home value = %v, want Min 0", val.Peek())
	}
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyEnd})
	tv.StepFrame(16 * time.Millisecond)
	if val.Peek() != 99999 {
		t.Fatalf("bare End value = %v, want Max 99999", val.Peek())
	}

	// KIT-01: AttachTooltip attached across NumberInput's scope survives internal value rebuilds via extAttach!
	if inpKey == 0 {
		t.Fatal("expected non-zero NumberInput key")
	}
	tv.SetAccessibility(true)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 250, Y: 120})
	tv.StepFrame(16 * time.Millisecond)
	tv.SendEvent(uitest.Event{Kind: uitest.PointerMove, X: 60, Y: 35})
	tv.StepFrame(20 * time.Millisecond)
	tv.StepFrame(20 * time.Millisecond)
	foundTip := false
	for _, n := range tv.AccessTree().Nodes {
		if n.Role == input.RoleTooltip && n.Label == "Enter amount" {
			foundTip = true
			break
		}
	}
	if !foundTip {
		t.Fatal("expected AttachTooltip on NumberInput to open via extAttach")
	}
	tv.AssertNoDevWarnings(t)
}

func TestVerifierFixesLineBoxesScrolledAncestorPostReturnDirRTLAndGB9b(t *testing.T) {
	t.Parallel()

	// 1. LineBoxes inside scrolled ancestor must use live fieldRef.Bounds() even across keystrokes.
	ancScroll := &ui.ScrollState{}
	taVal := ui.NewState("line0\nline1")
	var taKey ui.NodeKey
	tvAnc, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(260), ui.Px(120)).Clip(ui.ClipRect).Scroll(ui.ScrollOpts{
			State: ancScroll,
			Axes:  ui.ScrollVertical,
		}).Body(func() {
			ui.Box(c).Size(ui.Fill, ui.Px(100))
			taKey = edit.TextArea(c, taVal, edit.TextAreaOpts{
				Style: text.Style{Size: 14},
				Label: "AncEditor",
			}).Size(ui.Px(220), ui.Px(80)).Key()
			ui.Box(c).Size(ui.Fill, ui.Px(200))
		})
	}, uitest.TestRootOpts{Width: 280, Height: 140, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot anc: %v", err)
	}
	defer tvAnc.Close()
	tvAnc.SetAccessibility(true)
	tvAnc.StepFrame(0)

	ancLine0Y := func() float64 {
		for _, n := range tvAnc.AccessTree().Nodes {
			if n.Role == input.RoleTextField && n.Label == "AncEditor" && len(n.LineBoxes) > 0 {
				return n.LineBoxes[0].Bounds.Y
			}
		}
		return -9999
	}
	yInit := ancLine0Y()
	ancScroll.ScrollTo(0, 80)
	tvAnc.Settle(5)
	// Trigger a keystroke rebuild after ancestor scroll; LineBoxes must remain at scrolled Y (~yInit-80), NOT snap back!
	tvAnc.Focus(taKey)
	tvAnc.SendEvent(uitest.Event{Kind: uitest.TextInput, Text: "x"})
	tvAnc.Settle(5)
	yAfterKey := ancLine0Y()
	if yAfterKey > yInit-60 {
		t.Fatalf("LineBoxes snapped back to unscrolled rootBounds after keystroke in scrolled ancestor: init=%.2f after=%.2f", yInit, yAfterKey)
	}
	tvAnc.AssertNoDevWarnings(t)

	// 2. Post-return .Dir(ui.DirRTL) chained under LTR parent must survive unrelated parent rebuilds.
	tick := ui.NewState(0)
	var rtlBuf *edit.TextBuffer
	tvDir, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		_ = tick.Get(c)
		ui.Box(c).Dir(ui.DirLTR).Size(ui.Px(260), ui.Px(60)).Body(func() {
			edit.TextInput(c, ui.NewState("مرحبا"), edit.TextInputOpts{
				Style: text.Style{Size: 14},
				RenderText: func(c *ui.Ctx, st edit.TextInputRenderState) ui.Node {
					rtlBuf = st.Buffer
					return ui.Node{}
				},
			}).Size(ui.Px(240), ui.Px(30)).Dir(ui.DirRTL)
		})
	}, uitest.TestRootOpts{Width: 280, Height: 80, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestRoot dir: %v", err)
	}
	defer tvDir.Close()
	tvDir.StepFrame(0)
	// Trigger an unrelated parent rebuild under LTR parent.
	tick.Set(1)
	tvDir.StepFrame(16 * time.Millisecond)
	rtlBuf.SetSelectionRunes(0, 0)
	x0 := rtlBuf.CaretRect().X
	rtlBuf.SetSelectionRunes(rtlBuf.RuneCount(), rtlBuf.RuneCount())
	xEnd := rtlBuf.CaretRect().X
	if x0 <= xEnd {
		t.Fatalf("post-return .Dir(ui.DirRTL) reverted to LTR after parent rebuild: startX=%.2f endX=%.2f", x0, xEnd)
	}
	tvDir.AssertNoDevWarnings(t)

	// 3. UAX #29 GB9b (Prepend x Any): prevGraphemeRune must agree with nextGraphemeRune on "\u0600a".
	gbBuf := edit.NewTextBuffer("\u0600a")
	gbBuf.SetSelectionRunes(0, 0)
	gbBuf.MoveRight(false)
	if sel := gbBuf.RuneSelection(); sel != [2]int{2, 2} {
		t.Fatalf("MoveRight over GB9b Prepend+ASCII landed at %v, want [2 2]", sel)
	}
	gbBuf.MoveLeft(false)
	if sel := gbBuf.RuneSelection(); sel != [2]int{0, 0} {
		t.Fatalf("MoveLeft over GB9b Prepend+ASCII split cluster at %v, want [0 0]", sel)
	}
	gbBuf.SetSelectionRunes(2, 2)
	gbBuf.Backspace()
	if gbBuf.Text() != "" {
		t.Fatalf("Backspace over GB9b Prepend+ASCII left %q, want empty", gbBuf.Text())
	}
}
