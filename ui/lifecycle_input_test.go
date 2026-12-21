package ui

import (
	"math"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

type stubTextClient struct {
	text  string
	sel   input.TextSelection
	caret geom.RectF
}

func (c *stubTextClient) Selection() input.TextSelection                             { return c.sel }
func (c *stubTextClient) MarkedRange() (input.TextRange, bool)                       { return input.TextRange{}, false }
func (c *stubTextClient) TextForRange(r input.TextRange) (string, input.TextRange)   { return c.text, r }
func (c *stubTextClient) ReplaceText(r *input.TextRange, text string)                { c.text = text }
func (c *stubTextClient) SetMarkedText(r *input.TextRange, text string, s input.TextRange) {
	c.text, c.sel = text, input.TextSelection{Range: s}
}
func (c *stubTextClient) UnmarkText() {}
func (c *stubTextClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	return c.caret, r, true
}
func (c *stubTextClient) IndexForPoint(x, y float64) (int, bool) { return 0, true }

func TestFocusBlurAndSyncTextInput(t *testing.T) {
	noIME := NewState(false)
	client := &stubTextClient{text: "hello", caret: geom.RectF{X: 10, Y: 4, W: 1, H: 16}}
	focusCount := 0
	dragCanceled := false
	var inputRef Ref

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Col(c).Fill().Body(func() {
			Box(c).Ref(&inputRef).Size(Px(200), Px(32)).
				Focusable().
				OnFocus(func(bool) { focusCount++ }).
				TextInput(TextInputOpts{Client: client, NoInputMethod: noIME.Get(c)}).
				DragSource(DragSource{
					Threshold:   4,
					OnDragStart: func(*InputEvent) (DragPayload, bool) { return DragPayload{Local: "x"}, true },
					OnDragEnd:   func(res transfer.Result) { dragCanceled = res.Canceled },
				})
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Handle.TextInput defaults cursor to CursorText.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 10})
	if v.surf.Cursor() != input.CursorText {
		t.Fatalf("TextInput default cursor = %v, want CursorText", v.surf.Cursor())
	}

	// Focus text input -> IME becomes active.
	inputRef.Focus(FocusOpts{Quiet: true})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !v.surf.TextInputState().Active || v.surf.TextInputState().NoInputMethod {
		t.Fatalf("initial TextInputState = %+v, want Active=true NoInputMethod=false", v.surf.TextInputState())
	}

	// Toggling NoInputMethod syncs automatically after frame commit.
	noIME.Set(true)
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if !v.surf.TextInputState().NoInputMethod {
		t.Fatalf("expected NoInputMethod=true after RebuildFrame commit")
	}

	// Start internal drag, then send SurfaceBlur -> cancels drag, clears IME, WindowFocused=false.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 10, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 40, Y: 10, Buttons: 1})
	if _, ok := v.ActiveDrag(); !ok {
		t.Fatalf("expected active internal drag")
	}
	prevFocus := focusCount
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.SurfaceBlur}); out != input.OutcomeHandled {
		t.Fatalf("SurfaceBlur outcome = %v, want OutcomeHandled", out)
	}
	if v.WindowFocused() || !dragCanceled || v.surf.TextInputState().Active {
		t.Fatalf("after blur: WindowFocused=%v dragCanceled=%v imeActive=%v", v.WindowFocused(), dragCanceled, v.surf.TextInputState().Active)
	}

	// SurfaceFocus restores WindowFocused, re-syncs IME and L1 focus, without firing an unpaired OnFocus.
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.SurfaceFocus}); out != input.OutcomeHandled {
		t.Fatalf("SurfaceFocus outcome = %v, want OutcomeHandled", out)
	}
	if !v.WindowFocused() || !v.surf.TextInputState().Active || focusCount != prevFocus || v.surf.Router().Focused() != uint64(inputRef.nodeID()) {
		t.Fatalf("after focus: WindowFocused=%v imeActive=%v focusCount=%d (prev %d) l1Focused=%d want=%d",
			v.WindowFocused(), v.surf.TextInputState().Active, focusCount, prevFocus, v.surf.Router().Focused(), inputRef.nodeID())
	}
}

func TestScaleAlpha(t *testing.T) {
	base := RGBA(1, 0.5, 0.25, 0.5) // premul: (0.5, 0.25, 0.125, 0.5)
	scaled := base.ScaleAlpha(0.5)
	if sp := scaled.Premul(); math.Abs(float64(sp[3]-0.25)) > 1e-5 || math.Abs(float64(sp[0]-0.25)) > 1e-5 || math.Abs(float64(sp[1]-0.125)) > 1e-5 {
		t.Fatalf("ScaleAlpha(0.5) = %+v, want premul (0.25, 0.125, 0.0625, 0.25)", scaled)
	}
	replaced := base.WithAlpha(0.5)
	if rp := replaced.Premul(); math.Abs(float64(rp[3]-0.5)) > 1e-5 {
		t.Fatalf("WithAlpha(0.5) must keep replace semantics, got A=%v", rp[3])
	}

	// Reactive Mix binds L1 channel from Transparent() to base premul color.
	v := newView(rt.NewSurface(nil, 200, 100, 1), func(c *Ctx) {
		f := Spring(c, 0.5, SpringSnappy())
		Box(c).Size(Px(100), Px(50)).Bg(Mix(c, Transparent(), base, f))
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	meta := v.surf.ActiveMeta()
	found := false
	for _, cb := range meta.ChannelBinds {
		if cb.TargetKind == rt.TargetParamColor && math.Abs(float64(cb.ToColor[3]-0.5)) < 1e-5 && cb.FromColor == ([4]float32{}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected reactive Mix ChannelBind with FromColor=0 ToColor=base.Premul, got %+v", meta.ChannelBinds)
	}
}

func TestStickyHoverRefreshL1ToL2(t *testing.T) {
	showPopup := NewState(true)
	var log []string

	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		ZStack(c).Fill().Body(func() {
			Box(c).Size(Px(200), Px(200)).OnHover(func(entered bool) {
				if entered {
					log = append(log, "under:in")
				} else {
					log = append(log, "under:out")
				}
			})
			if showPopup.Get(c) {
				Box(c).Absolute().Portal(PortalOpts{ZOrder: 500}).Size(Px(200), Px(200)).OnHover(func(entered bool) {
					if entered {
						log = append(log, "popup:in")
					} else {
						log = append(log, "popup:out")
					}
				})
			}
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Move pointer over popup.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 50, Y: 50})
	if !slices.Contains(log, "popup:in") {
		t.Fatalf("expected popup:in, got %v", log)
	}
	log = log[:0]

	// Close popup WITHOUT moving mouse -> RefreshHover notifies L2 -> under:in fires!
	showPopup.Set(false)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if !slices.Contains(log, "under:in") {
		t.Fatalf("expected under:in on popup close without mouse motion, got %v", log)
	}
}

func TestScrollL1NotifyAndTextInputCaretSync(t *testing.T) {
	client := &stubTextClient{text: "abc", caret: geom.RectF{X: 5, Y: 5, W: 1, H: 14}}
	var inputRef Ref
	var lastY float32
	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		Col(c).Fill().Scroll(ScrollOpts{
			Axes:     ScrollVertical,
			OnOffset: func(_, y float32) { lastY = y },
		}).Body(func() {
			Box(c).Ref(&inputRef).Size(Px(200), Px(40)).Focusable().TextInput(TextInputOpts{Client: client})
			Box(c).Size(Px(200), Px(600))
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	inputRef.Focus(FocusOpts{Quiet: true})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	y0 := v.surf.TextInputState().Caret.Y

	// Pure L1 scroll without L2 rebuild!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DY: 50, Precise: true, ScrollPhase: input.ScrollPhaseChanged})
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	if lastY <= 0 {
		t.Fatalf("expected L1 scroll to invoke OnOffset, got lastY=%v", lastY)
	}
	y1 := v.surf.TextInputState().Caret.Y
	if !(y1 < y0) {
		t.Fatalf("expected TextInputState.Caret.Y to shift upward on L1 scroll: before=%v after=%v", y0, y1)
	}
}

func TestDrivenChanSettleRebuild(t *testing.T) {
	builds := 0
	var lastVal float32
	target := NewState[float32](0)
	v := newView(rt.NewSurface(nil, 200, 100, 1), func(c *Ctx) {
		builds++
		// Underdamped spring that oscillates across target before settling.
		lastVal = Spring(c, target.Get(c), SpringSpec{Stiffness: 200, Damping: 12, Mass: 1}).Observe(c)
		Box(c).Size(Px(100), Px(50))
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	target.Set(100)
	now := 32 * time.Millisecond
	for range 200 {
		v.stepFrame(16*time.Millisecond, now)
		now += 16 * time.Millisecond
	}
	if math.Abs(float64(lastVal-100)) > 0.5 {
		t.Fatalf("expected observed spring to settle at 100, got %v (builds=%d)", lastVal, builds)
	}
	settledBuilds := builds
	for range 20 {
		if rendered, _ := v.stepFrame(16*time.Millisecond, now); rendered {
			t.Fatal("expected zero renders once observed spring settled")
		}
		now += 16 * time.Millisecond
	}
	if builds != settledBuilds {
		t.Fatalf("expected zero rebuilds once observed spring settled, got %d -> %d", settledBuilds, builds)
	}
	if v.hasPendingDrivenUpdates() {
		t.Fatal("expected zero pending driven updates once settled")
	}
}

func TestOutcomePassthroughAndEnvChanged(t *testing.T) {
	allowLookUp := false
	allowScroll := false
	builds := 0
	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		builds++
		_ = c.Env()
		Box(c).Fill().Input(Input{
			OnPointerLookUp: func(ev *InputEvent) {
				if allowLookUp {
					ev.PreventDefault()
				}
			},
			OnScroll: func(ev *InputEvent) {
				if allowScroll {
					ev.PreventDefault()
				}
			},
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Unhandled PointerLookUp & PointerScroll return OutcomeIgnored.
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerLookUp, X: 50, Y: 50}); out != input.OutcomeIgnored {
		t.Fatalf("unhandled PointerLookUp = %v, want OutcomeIgnored", out)
	}
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DX: 20, Swipe: true}); out != input.OutcomeIgnored {
		t.Fatalf("unhandled L2 PointerScroll = %v, want OutcomeIgnored", out)
	}
	// Handled -> OutcomeHandled.
	allowLookUp, allowScroll = true, true
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerLookUp, X: 50, Y: 50}); out != input.OutcomeHandled {
		t.Fatalf("handled PointerLookUp = %v, want OutcomeHandled", out)
	}
	if out := v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerScroll, X: 50, Y: 50, DX: 20}); out != input.OutcomeHandled {
		t.Fatalf("handled L2 PointerScroll = %v, want OutcomeHandled", out)
	}

	// All Env* flags trigger root invalidation.
	for _, m := range []input.EnvMask{input.EnvTitleBar, input.EnvRegion, input.EnvLocale, input.EnvFocused, input.EnvContentCorners, input.EnvWideGamut} {
		before := builds
		v.surf.SetEnv(v.surf.Env(), m)
		v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
		if builds <= before {
			t.Fatalf("EnvMask %v did not invalidate root scope", m)
		}
	}
}

func TestDrawTextColoredBiDiRTL(t *testing.T) {
	red := RGBA(1, 0, 0, 1)
	blue := RGBA(0, 0, 1, 1)
	green := RGBA(0, 1, 0, 1)
	defCol := RGBA(0.5, 0.5, 0.5, 1)

	// Mixed LTR + Arabic RTL + LTR: "hi " (0..3), "مرحبا" (3..8), " ok" (8..11).
	sample := "hi \u0645\u0631\u062d\u0628\u0627 ok"
	spans := []TextColorSpan{
		{Start: 0, End: 2, Color: red},
		{Start: 3, End: 8, Color: blue},
		{Start: 9, End: 11, Color: green},
	}

	// Verify every color run (including RTL Arabic/Hebrew glyphs whose visual clusters decrease!) is emitted.
	var sawNonMonotonic bool
	v := newView(rt.NewSurface(nil, 400, 100, 1), func(c *Ctx) {
		Box(c).Fill().Draw(func(cv *Canvas, b geom.RectF) {
			lay := c.TextSystem().LayoutFrom(nil, text.Params{
				Text:  sample,
				Style: text.Style{Size: 16},
			})
			if lay != nil && len(lay.Lines) > 0 {
				prev := -1
				for _, g := range lay.Lines[0].Glyphs {
					cl := lay.Lines[0].GlyphCluster(g)
					if cl < prev {
						sawNonMonotonic = true
					}
					prev = cl
				}
				cv.DrawTextColored(0, 0, lay, defCol, spans)
			}
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	ws := v.surf.WorkScene()
	sawRed, sawBlue, sawGreen := false, false, false
	for _, it := range ws.Items {
		if scene.ItemKind(it.Kind) != scene.KindGlyphRun && scene.ItemKind(it.Kind) != scene.KindGlyph && scene.ItemKind(it.Kind) != scene.KindCurve {
			continue
		}
		if it.Color0 == red.Premul() {
			sawRed = true
		}
		if it.Color0 == blue.Premul() {
			sawBlue = true
		}
		if it.Color0 == green.Premul() {
			sawGreen = true
		}
	}
	if !sawRed || !sawBlue || !sawGreen || !sawNonMonotonic {
		t.Fatalf("BiDi DrawTextColored failed: red=%v blue=%v green=%v nonMonotonic=%v", sawRed, sawBlue, sawGreen, sawNonMonotonic)
	}
	// Also verify colorForRuneClusterBinary with decreasing RTL cluster sequence directly.
	for _, tc := range []struct {
		cl   int
		want Color
	}{{10, green}, {9, green}, {7, blue}, {6, blue}, {5, blue}, {4, blue}, {3, blue}, {2, defCol}, {1, red}, {0, red}} {
		if got := colorForRuneClusterBinary(tc.cl, defCol, spans); got != tc.want {
			t.Fatalf("colorForRuneClusterBinary(%d) = %+v, want %+v", tc.cl, got, tc.want)
		}
	}
}

func TestChainableHandlersAndOnLayout(t *testing.T) {
	tick := NewState(0)
	var order []string
	var layoutOrder []string
	v := newView(rt.NewSurface(nil, 300, 200, 1), func(c *Ctx) {
		_ = tick.Get(c)
		Box(c).Size(Px(120), Px(60)).
			Focusable().
			OnLayout(func(_, _ geom.RectF) { layoutOrder = append(layoutOrder, "L1") }).
			OnLayout(func(_, _ geom.RectF) { layoutOrder = append(layoutOrder, "L2") }).
			Input(Input{
				OnPointerDown: func(*InputEvent) { order = append(order, "I1:down") },
				OnClick:       func(*InputEvent) { order = append(order, "I1:click") },
				PreserveFocus: true,
			}).
			Input(Input{
				OnPointerDown: func(*InputEvent) { order = append(order, "I2:down") },
				OnClick:       func(*InputEvent) { order = append(order, "I2:click") },
				Opaque:        true,
			}).
			OnHover(func(e bool) {
				if e {
					order = append(order, "H1")
				}
			}).
			OnHover(func(e bool) {
				if e {
					order = append(order, "H2")
				}
			}).
			OnClick(func(*InputEvent) { order = append(order, "C1") }).
			OnClick(func(*InputEvent) { order = append(order, "C2") }).
			OnPointerDown(func(*InputEvent) { order = append(order, "D1") }).
			OnPointerDown(func(*InputEvent) { order = append(order, "D2") }).
			OnKeyDown(func(*InputEvent) { order = append(order, "K1") }).
			OnKeyDown(func(*InputEvent) { order = append(order, "K2") })
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if !slices.Equal(layoutOrder, []string{"L1", "L2"}) {
		t.Fatalf("OnLayout order = %v, want [L1 L2]", layoutOrder)
	}

	// Rebuild frame 2 -> reused node must NOT duplicate-chain frame 1's handlers!
	tick.Set(1)
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 20, Y: 20})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 20, Button: 0})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyA})

	want := []string{"H1", "H2", "D1", "D2", "I1:down", "I2:down", "C1", "C2", "I1:click", "I2:click", "K1", "K2"}
	if !slices.Equal(order, want) {
		t.Fatalf("chained order = %v, want %v", order, want)
	}
}

func TestDnDPreviewAndEdgeAutoScroll(t *testing.T) {
	previewBuilt := 0
	dropped := false
	scrollSt := &ScrollState{}

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Col(c).Fill().Scroll(ScrollOpts{Axes: ScrollVertical, State: scrollSt}).Body(func() {
			Box(c).Size(Px(300), Px(60)).DragSource(DragSource{
				Threshold: 4,
				OnDragStart: func(*InputEvent) (DragPayload, bool) {
					return DragPayload{Local: "card", HotX: 10, HotY: 5}, true
				},
				Preview: func(c *Ctx) {
					previewBuilt++
					Box(c).Size(Px(80), Px(30)).Opaque()
				},
			})
			Box(c).Size(Px(300), Px(220)).DropTarget(DropTarget{
				OnDragOver: func(*DragEvent) transfer.Operation { return transfer.Move },
				OnDrop:     func(*DragEvent) bool { dropped = true; return true },
			})
			Box(c).Size(Px(300), Px(600))
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Start drag on card, move into bottom edge auto-scroll zone (y=290 of 300).
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 50, Y: 20, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 50, Y: 290, Buttons: 1})
	v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if previewBuilt == 0 {
		t.Fatalf("expected DragSource.Preview to render floating ghost portal")
	}
	if _, y := scrollSt.Offset(); y <= 0 {
		t.Fatalf("expected edge auto-scroll to advance scroll offset > 0, got %v", y)
	}

	// Step again then drop over DropTarget -> pass-through ghost must NOT block DropTarget!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerMove, X: 50, Y: 120, Buttons: 1})
	v.stepFrame(16*time.Millisecond, 48*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 50, Y: 120, Button: 0})
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)
	if !dropped {
		t.Fatalf("expected DropTarget to receive drop through pass-through drag preview")
	}
}

func TestOutsidePressShortcutAndMonotonicClock(t *testing.T) {
	outsideHits := 0
	var outsideTS time.Duration
	shortcutHits := 0
	cmdShortcutHits := 0
	showScope := NewState(true)
	captureOn := NewState(false)
	var inputRef Ref
	client := &stubTextClient{text: "abc"}

	v := newView(rt.NewSurface(nil, 400, 300, 1), func(c *Ctx) {
		Col(c).Fill().Body(func() {
			Box(c).Size(Px(100), Px(40)).OnOutsidePress(func(ev *InputEvent) {
				outsideHits++
				outsideTS = ev.Timestamp
			})
			Box(c).Size(Px(100), Px(40)).PreserveFocus()
			Box(c).Ref(&inputRef).Size(Px(100), Px(40)).
				Focus(FocusNode{CaptureShortcuts: captureOn.Get(c)}).
				TextInput(TextInputOpts{Client: client})
			if showScope.Get(c) {
				Scope(c, func(c *Ctx) {
					OnWindowShortcut(c, input.KeyK, 0, func() { shortcutHits++ })
					OnWindowShortcut(c, input.KeyS, input.ModSuper, func() { cmdShortcutHits++ }, ShortcutOpts{AllowInTextInput: true})
				})
			}
		})
	}, RootOpts{})
	v.stepFrame(16*time.Millisecond, 100*time.Millisecond)

	// 1. Clicking inside box does NOT fire OnOutsidePress.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
	if outsideHits != 0 {
		t.Fatalf("inside click fired OnOutsidePress (%d)", outsideHits)
	}
	// 2. Clicking PreserveFocus sibling DOES fire OnOutsidePress AND populates monotonic Timestamp == v.Now()!
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 60, Button: 0, Buttons: 1})
	if outsideHits != 1 {
		t.Fatalf("outside click on PreserveFocus got %d hits, want 1", outsideHits)
	}
	if outsideTS != v.Now() || outsideTS != 100*time.Millisecond {
		t.Fatalf("InputEvent.Timestamp = %v, want v.Now() = %v", outsideTS, v.Now())
	}

	// 3. OnShortcut fires without focus.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyK})
	if shortcutHits != 1 {
		t.Fatalf("unfocused KeyK shortcut hits = %d, want 1", shortcutHits)
	}

	// 4. When TextInput is focused: unmodified KeyK is blocked, Cmd+S still fires!
	inputRef.Focus(FocusOpts{Quiet: true})
	v.stepFrame(16*time.Millisecond, 116*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyK})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyS, Mods: input.ModSuper})
	if shortcutHits != 1 || cmdShortcutHits != 1 {
		t.Fatalf("focused TextInput: KeyK=%d (want 1) Cmd+S=%d (want 1)", shortcutHits, cmdShortcutHits)
	}

	// 5. When CaptureShortcuts is active: even Cmd+S is blocked!
	captureOn.Set(true)
	v.stepFrame(16*time.Millisecond, 132*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyS, Mods: input.ModSuper})
	if cmdShortcutHits != 1 {
		t.Fatalf("CaptureShortcuts active: Cmd+S=%d, want 1", cmdShortcutHits)
	}

	// 6. Unmounting scope cleans up shortcuts automatically!
	captureOn.Set(false)
	showScope.Set(false)
	v.Blur()
	v.stepFrame(16*time.Millisecond, 148*time.Millisecond)
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyK})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyS, Mods: input.ModSuper})
	if shortcutHits != 1 || cmdShortcutHits != 1 {
		t.Fatalf("unmounted scope shortcut still fired: K=%d S=%d", shortcutHits, cmdShortcutHits)
	}
}
