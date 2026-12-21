package ui

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/transfer"
)

func TestInputMergeStopPropagationAndUnifiedHandlerOrder(t *testing.T) {
	var downOrder, clickOrder, keyOrder []string
	secondDown, secondClick, secondKey, secondHover := 0, 0, 0, 0
	var boxRef Ref

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Ref(&boxRef).Size(Px(100), Px(50)).Focusable().
			OnPointerDown(func(ev *InputEvent) { downOrder = append(downOrder, "short") }).
			OnClick(func(ev *InputEvent) { clickOrder = append(clickOrder, "short") }).
			OnKeyDown(func(ev *InputEvent) { keyOrder = append(keyOrder, "short") }).
			Input(Input{
				OnPointerDown: func(ev *InputEvent) {
					downOrder = append(downOrder, "input1")
					ev.StopPropagation()
				},
				OnClick: func(ev *InputEvent) {
					clickOrder = append(clickOrder, "input1")
					ev.StopPropagation()
				},
				OnKeyDown: func(ev *InputEvent) {
					keyOrder = append(keyOrder, "input1")
					ev.StopPropagation()
				},
				OnPointerHover: func(entered bool, ev *InputEvent) {
					if entered {
						ev.StopPropagation()
					}
				},
			}).
			Input(Input{
				OnPointerDown:  func(ev *InputEvent) { secondDown++ },
				OnClick:        func(ev *InputEvent) { secondClick++ },
				OnKeyDown:      func(ev *InputEvent) { secondKey++ },
				OnPointerHover: func(entered bool, ev *InputEvent) { secondHover++ },
			})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// PointerMove triggers OnPointerHover: first merged handler StopPropagation stops second.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerMove, X: 20, Y: 20})
	if secondHover != 0 {
		t.Fatalf("merged OnPointerHover ran after StopPropagation: %d", secondHover)
	}

	// PointerDown + Up: shorthand runs BEFORE Input{} on both OnPointerDown and OnClick, and StopPropagation stops second merged handler.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 20, Y: 20, Button: 0, Buttons: 0, Clicks: 1})
	if !slices.Equal(downOrder, []string{"short", "input1"}) || secondDown != 0 {
		t.Fatalf("OnPointerDown order=%v second=%d, want [short input1] second=0", downOrder, secondDown)
	}
	if !slices.Equal(clickOrder, []string{"short", "input1"}) || secondClick != 0 {
		t.Fatalf("OnClick order=%v second=%d, want [short input1] second=0", clickOrder, secondClick)
	}

	// KeyPressed: shorthand runs BEFORE Input{}, and StopPropagation stops second merged handler.
	boxRef.Focus()
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyA})
	if !slices.Equal(keyOrder, []string{"short", "input1"}) || secondKey != 0 {
		t.Fatalf("OnKeyDown order=%v second=%d, want [short input1] second=0", keyOrder, secondKey)
	}
}

func TestWindowBlurRefocusRestoresL1FocusWithoutUnpairedOnFocus(t *testing.T) {
	var focusRef Ref
	var focusCalls, blurCalls int

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Ref(&focusRef).Size(Px(100), Px(40)).Focusable().
			OnFocus(func(bool) { focusCalls++ }).
			OnBlur(func() { blurCalls++ })
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	focusRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if focusCalls != 1 || blurCalls != 0 {
		t.Fatalf("initial focusCalls=%d blurCalls=%d, want 1/0", focusCalls, blurCalls)
	}
	wantID := uint64(focusRef.nodeID())

	// Blur window: L2 preserves focusedNode without firing OnBlur, and L1 clears focus-visible ring.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceBlur})
	if v.WindowFocused() || v.focusedNode != focusRef.nodeID() || blurCalls != 0 {
		t.Fatalf("after blur: WindowFocused=%v focusedNode=%d blurCalls=%d", v.WindowFocused(), v.focusedNode, blurCalls)
	}
	// Simulate L1 focus cleared (e.g. router without NoAutoFocusClear or commit while blurred) and verify refocus restores L1 focus.
	v.surf.SetFocusState(0, 0, false)
	v.markEmitDirty()
	_, _ = v.stepFrame(16*time.Millisecond, 48*time.Millisecond)

	// Refocus window: L1 focus must be restored without firing an unpaired OnFocus.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.SurfaceFocus})
	if v.surf.Router().Focused() != wantID {
		t.Fatalf("expected L1 router focus restored to %d on refocus, got %d", wantID, v.surf.Router().Focused())
	}
	if !v.WindowFocused() || focusCalls != 1 || blurCalls != 0 {
		t.Fatalf("after blur/refocus: WindowFocused=%v focusCalls=%d blurCalls=%d, want true/1/0 (no unpaired OnFocus)", v.WindowFocused(), focusCalls, blurCalls)
	}
}

type fakeDropFormatHost struct {
	driver.Surface
	calls int
	last  []transfer.Format
}

func (f *fakeDropFormatHost) Size() (float64, float64, float64) { return 200, 100, 1 }
func (f *fakeDropFormatHost) RequestFrame(driver.FrameUrgency) {}
func (f *fakeDropFormatHost) SetDropFormats(fmts []transfer.Format) {
	f.calls++
	f.last = append(f.last[:0], fmts...)
}

func TestSyncDropFormatsSortedNoThrash(t *testing.T) {
	tick := NewState(0)
	host := &fakeDropFormatHost{}

	surf := rt.NewSurface(software.NewRenderer(200, 100, 1), 200, 100, 1)
	surf.AttachContent(&content.Conn{Surface: host, Env: content.Env{Scale: 1}})
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		Col(c).Size(Px(200), Px(100)).Body(func() {
			Box(c).Size(Px(50), Px(20)).DropTarget(DropTarget{AcceptFormats: []transfer.Format{transfer.Format("text/uri-list")}})
			Box(c).Size(Px(50), Px(20)).DropTarget(DropTarget{AcceptFormats: []transfer.Format{transfer.Format("text/plain")}})
			Box(c).Size(Px(50), Px(20)).DropTarget(DropTarget{AcceptFormats: []transfer.Format{transfer.FileList}})
			Box(c).Size(Px(50), Px(20)).DropTarget(DropTarget{AcceptFormats: []transfer.Format{transfer.Format("text/html")}})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if host.calls != 1 {
		t.Fatalf("initial SetDropFormats calls = %d, want 1", host.calls)
	}
	if !slices.IsSorted(host.last) {
		t.Fatalf("expected sorted drop formats, got %v", host.last)
	}

	// Repeated rebuilds with 4 distinct drop targets must NEVER spuriously re-call SetDropFormats.
	for i := 1; i <= 25; i++ {
		tick.Set(i)
		_, _ = v.stepFrame(16*time.Millisecond, time.Duration(16*(i+1))*time.Millisecond)
	}
	if host.calls != 1 {
		t.Fatalf("SetDropFormats thrashed across 25 rebuilds: calls = %d, want 1", host.calls)
	}
}

func TestSelectableKeyedUseModPrimaryAndPreventScroll(t *testing.T) {
	enableSel := NewState(false)
	var scroll ScrollState
	var textRef Ref
	var copied string
	var afterStateVal int

	surf := rt.NewSurface(nil, 200, 80, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(200), Px(80)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Box(c).Size(Px(200), Px(20))
			h := Text(c, "Hello World", text.Style{Size: 14}).Ref(&textRef).Size(Px(160), Px(100))
			if enableSel.Get(c) {
				h.Selectable(SelectableOpts{
					WriteClipboard: func(s string) { copied = s },
				})
			}
			// Positional Use after conditional Selectable must NOT shift slots!
			st := Use(c, func(p *int) { *p = 42 })
			afterStateVal = *st
			Box(c).Size(Px(200), Px(200))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if afterStateVal != 42 {
		t.Fatalf("initial afterStateVal = %d, want 42", afterStateVal)
	}

	enableSel.Set(true)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if afterStateVal != 42 {
		t.Fatalf("conditional Selectable shifted sibling Use slot: got %d, want 42", afterStateVal)
	}

	// Clicking partially clipped Selectable text must NOT jump scroll offset (PreventScroll: true).
	_, syBefore := scroll.Offset()
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 10, Y: 30, Button: 0, Buttons: 1, Clicks: 1})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 10, Y: 30, Button: 0, Buttons: 0, Clicks: 1})
	_, syAfter := scroll.Offset()
	if syAfter != syBefore {
		t.Fatalf("clicking Selectable jumped scroll from %.1f to %.1f (missing PreventScroll)", syBefore, syAfter)
	}

	// Non-primary modifier (Ctrl on macOS, Super elsewhere) must NOT trigger Select All.
	nonPrimary := input.ModCtrl
	if input.ModPrimary == input.ModCtrl {
		nonPrimary = input.ModSuper
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyA, Mods: nonPrimary})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyC, Mods: input.ModPrimary})
	if copied != "" {
		t.Fatalf("non-primary Mod+A should not select text, copied=%q", copied)
	}

	// ModPrimary+A then ModPrimary+C must select all and copy.
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyA, Mods: input.ModPrimary})
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.KeyPressed, Key: osinput.KeyC, Mods: input.ModPrimary})
	if copied != "Hello World" {
		t.Fatalf("ModPrimary+A/C copied = %q, want %q", copied, "Hello World")
	}
}

type imeInterceptTextClient struct {
	text string
}

func (c *imeInterceptTextClient) DocumentLength() int { return len(c.text) }
func (c *imeInterceptTextClient) TextForRange(r input.TextRange) (string, input.TextRange) {
	return c.text, input.TextRange{End: len(c.text)}
}
func (c *imeInterceptTextClient) Selection() input.TextSelection {
	return input.TextSelection{Range: input.TextRange{Start: len(c.text), End: len(c.text)}}
}
func (c *imeInterceptTextClient) MarkedRange() (input.TextRange, bool)        { return input.TextRange{}, false }
func (c *imeInterceptTextClient) ReplaceText(_ *input.TextRange, text string) { c.text += text }
func (c *imeInterceptTextClient) SetMarkedText(_ *input.TextRange, _ string, _ input.TextRange) {
}
func (c *imeInterceptTextClient) UnmarkText() {}
func (c *imeInterceptTextClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	return geom.RectF{W: 1, H: 14}, r, true
}
func (c *imeInterceptTextClient) IndexForPoint(x, y float64) (int, bool) { return 0, false }

func TestViewTextInputClientRespectsOnCaptureAndOnTextInput(t *testing.T) {
	client := &imeInterceptTextClient{}
	var fieldRef Ref
	var captured, received []string

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Box(c).Size(Px(200), Px(100)).Input(Input{
			OnCapture: func(ev *InputEvent) {
				if ev.Kind == EventTextInput {
					captured = append(captured, ev.Text)
				}
			},
		}).Body(func() {
			Box(c).Ref(&fieldRef).Size(Px(150), Px(32)).Focusable().
				TextInput(TextInputOpts{Client: client}).
				Input(Input{
					OnTextInput: func(ev *InputEvent) {
						received = append(received, ev.Text)
						if ev.Text == "X" {
							ev.PreventDefault()
						}
					},
				})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	fieldRef.Focus()
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)

	osClient := v.surf.TextInputState().Client
	if osClient == nil {
		t.Fatal("expected viewTextInputClient attached to surface TextInputState")
	}

	// Allowed text passes through OnCapture -> OnTextInput -> underlying Client.
	osClient.ReplaceText(nil, "a")
	// Prevented text triggers OnCapture & OnTextInput, then blocks mutation of underlying Client.
	osClient.ReplaceText(nil, "X")

	if !slices.Equal(captured, []string{"a", "X"}) || !slices.Equal(received, []string{"a", "X"}) {
		t.Fatalf("captured=%v received=%v, want [a X] / [a X]", captured, received)
	}
	if client.text != "a" {
		t.Fatalf("client.text = %q, want %q (PreventDefault must block X)", client.text, "a")
	}
}

func TestDragRegionAtAndNonPrimaryCaptureRelease(t *testing.T) {
	var btnRef Ref
	var capMoves int

	surf := rt.NewSurface(nil, 300, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Row(c).Size(Px(300), Px(40)).DragWindow().Body(func() {
			Box(c).Ref(&btnRef).Size(Px(60), Px(40)).Input(Input{
				OnPointerDown: func(ev *InputEvent) {
					if ev.Button == 1 {
						ev.SetCapture()
					}
				},
				OnPointerMove: func(ev *InputEvent) { capMoves++ },
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// DragRegionAt over empty drag bar returns OutcomeHandled; over interactive button returns OutcomeIgnored.
	if out := v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.DragRegionAt, X: 150, Y: 20}); out != osinput.OutcomeHandled {
		t.Fatalf("DragRegionAt on drag bar = %v, want OutcomeHandled", out)
	}
	if out := v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.DragRegionAt, X: 20, Y: 20}); out != osinput.OutcomeIgnored {
		t.Fatalf("DragRegionAt on button = %v, want OutcomeIgnored", out)
	}

	// Middle-button SetCapture must be released when middle button is released (Buttons == 0).
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerDown, X: 20, Y: 20, Button: 1, Buttons: 2})
	if v.capturedNodeID() != btnRef.nodeID() {
		t.Fatalf("expected middle-button capture active")
	}
	v.dispatchEvent(osinput.SurfaceEvent{Kind: osinput.PointerUp, X: 20, Y: 20, Button: 1, Buttons: 0})
	if v.capturedNodeID() != 0 {
		t.Fatalf("expected middle-button capture cleared on PointerUp (Buttons=0), still %d", v.capturedNodeID())
	}
	_ = capMoves
}
