package ui_test

import (
	"math"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestNativeViewHolePunchInnerRadiiAndOverlayChild(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Bg(ui.RGBA(1, 0, 0, 1)).Body(func() {
			ui.NativeView(c, nv).
				Pos(20, 20).
				Size(ui.Px(120), ui.Px(100)).
				Bg(ui.RGBA(0, 1, 0, 1)).
				Border(ui.Border{Width: 4, Color: ui.RGBA(1, 1, 0, 1)}).
				PadAll(6).
				Radius(18).
				Body(func() {
					// Pointer-taking child over the hole (paints blue and enters Covers).
					ui.Box(c).Pos(10, 10).Size(ui.Px(30), ui.Px(20)).Bg(ui.RGBA(0, 0, 1, 1)).OnClick(func(*ui.InputEvent) {})
					// Non-interactive caption does not enter Covers.
					ui.Text(c, "Caption").Pos(50, 10).Fg(ui.RGBA(1, 1, 1, 1))
				})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 160, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	// Placement geometry: outer [20,20,120,100], border(4)+pad(6)=10 inset -> content [30,30,100,80], inner radius = 18-10 = 8.
	placed := host.Placed()
	if len(placed) != 1 {
		t.Fatalf("Placed len = %d, want 1", len(placed))
	}
	p := placed[0]
	if p.View != nv {
		t.Fatalf("Placed view mismatch")
	}
	wantFrame := geom.RectF{X: 30, Y: 30, W: 100, H: 80}
	if p.Frame != wantFrame || p.Clip != wantFrame {
		t.Fatalf("Frame=%+v Clip=%+v, want %+v", p.Frame, p.Clip, wantFrame)
	}
	wantRadii := [4]float64{8, 8, 8, 8}
	if p.Radii != wantRadii {
		t.Fatalf("Radii = %v, want %v", p.Radii, wantRadii)
	}
	if host.Opaque() {
		t.Fatalf("expected Opaque() == false while NativeView is visible")
	}
	if len(p.Covers) != 1 || p.Covers[0] != (geom.RectF{X: 30, Y: 30, W: 30, H: 20}) {
		t.Fatalf("Covers = %+v, want single child button cover {30,30,30,20}", p.Covers)
	}

	// Pixel readback: center of punched hole is transparent (alpha == 0),
	// blue child button over hole is opaque blue, outer red background is untouched.
	w, h, rgba := tv.Harness().Readback()
	if w != 200 || h != 160 {
		t.Fatalf("readback size = %dx%d", w, h)
	}
	pixAt := func(x, y int) [4]byte {
		off := (y*w + x) * 4
		return [4]byte{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
	}
	if hole := pixAt(90, 80); hole[3] != 0 {
		t.Fatalf("expected transparent punched hole at (90,80), got rgba=%v", hole)
	}
	if child := pixAt(45, 40); child[2] < 240 || child[3] != 255 {
		t.Fatalf("expected opaque blue overlay child at (45,40), got rgba=%v", child)
	}
	if outside := pixAt(5, 5); outside[0] < 240 || outside[3] != 255 {
		t.Fatalf("expected untouched red background at (5,5), got rgba=%v", outside)
	}
	// Padding ring inside outer box (26, 60) should be green (not punched!).
	if padPix := pixAt(26, 60); padPix[1] < 240 || padPix[3] != 255 {
		t.Fatalf("expected green padding around hole at (26,60), got rgba=%v", padPix)
	}
}

func TestNativeViewL1ScrollZeroRebuildsAndClippedHole(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView
	var scroll ui.ScrollState
	builds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		builds++
		ui.Col(c).Fill().Bg(ui.RGBA(0.2, 0.2, 0.2, 1)).Body(func() {
			// Solid green header [0..60] above scroll viewport.
			ui.Box(c).Size(ui.Fill, ui.Px(60)).Bg(ui.RGBA(0, 1, 0, 1))
			ui.Col(c).Size(ui.Px(200), ui.Px(140)).Scroll(ui.ScrollOpts{State: &scroll}).Body(func() {
				ui.Box(c).Size(ui.Px(200), ui.Px(20))
				ui.NativeView(c, nv).Size(ui.Px(160), ui.Px(100))
				ui.Box(c).Size(ui.Px(200), ui.Px(400))
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 200, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	// Initially: header 60 + spacer 20 => NativeView at y=80..180 inside scroll clip y=60..200.
	if placed := host.Placed(); len(placed) != 1 || placed[0].Frame.Y != 80 || placed[0].Clip.Y != 80 {
		t.Fatalf("initial placement = %+v, want Frame.Y=80 Clip.Y=80", placed)
	}

	// Scroll purely in L1 by +50 -> NativeView Frame moves to y=30..130, clipped to y=60..130!
	buildsBefore := builds
	scroll.ScrollTo(0, 50)
	tv.StepFrame(16 * time.Millisecond)
	if builds != buildsBefore {
		t.Fatalf("expected 0 L2 rebuilds on L1 scroll, got +%d", builds-buildsBefore)
	}
	placed := host.Placed()
	if len(placed) != 1 {
		t.Fatalf("expected 1 clipped placement after scroll, got %d", len(placed))
	}
	if placed[0].Frame != (geom.RectF{X: 0, Y: 30, W: 160, H: 100}) {
		t.Fatalf("scrolled Frame = %+v, want {0,30,160,100}", placed[0].Frame)
	}
	if placed[0].Clip != (geom.RectF{X: 0, Y: 60, W: 160, H: 70}) {
		t.Fatalf("scrolled Clip = %+v, want {0,60,160,70}", placed[0].Clip)
	}

	// Verify clipped PunchHole NEVER erases the green header above y=60!
	w, _, rgba := tv.Harness().Readback()
	headerOff := (45*w + 80) * 4
	if rgba[headerOff+1] < 240 || rgba[headerOff+3] != 255 {
		t.Fatalf("clipped PunchHole bled into green header at (80,45): rgba=%v", rgba[headerOff:headerOff+4])
	}
	// Visible half of NativeView below y=60 MUST still be punched transparent.
	holeOff := (95*w + 80) * 4
	if rgba[holeOff+3] != 0 {
		t.Fatalf("expected transparent hole below scroll clip at (80,95), got rgba=%v", rgba[holeOff:holeOff+4])
	}

	// Scroll completely off-screen in L1 -> 0 placements, Opaque restored to true, 0 L2 rebuilds!
	scroll.ScrollTo(0, 260)
	tv.StepFrame(16 * time.Millisecond)
	if builds != buildsBefore {
		t.Fatalf("expected 0 L2 rebuilds scrolling off-screen, got +%d", builds-buildsBefore)
	}
	if got := host.Placed(); len(got) != 0 {
		t.Fatalf("expected 0 placements when scrolled out of clip, got %+v", got)
	}
	if !host.Opaque() {
		t.Fatal("expected Opaque() == true when NativeView scrolled wholly out of clip")
	}
	tv.AssertNoDevWarnings(t)
}

func TestNativeViewL1OpacityChannelZeroRebuilds(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView
	var target ui.State[float32]
	target.Set(1.0)
	builds := 0

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		builds++
		opCh := ui.Spring(c, target.Get(c), ui.SpringGentle())
		ui.Box(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			ui.NativeView(c, nv).Pos(10, 10).Size(ui.Px(100), ui.Px(80)).Bind().Opacity(opCh)
		})
	}, uitest.TestRootOpts{Width: 200, Height: 160, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	if placed := host.Placed(); len(placed) != 1 || math.Abs(placed[0].Opacity-1) > 1e-3 {
		t.Fatalf("initial opacity = %+v", placed)
	}

	// Trigger L1 spring to 0.35 (1 build to set new target), then advance multiple L1 frames with 0 rebuilds!
	target.Set(0.35)
	tv.StepFrame(16 * time.Millisecond)
	buildsAfterTarget := builds
	for range 20 {
		tv.StepFrame(16 * time.Millisecond)
	}
	if builds != buildsAfterTarget {
		t.Fatalf("expected 0 L2 rebuilds during L1 opacity spring, got +%d", builds-buildsAfterTarget)
	}
	if placed := host.Placed(); len(placed) != 1 || placed[0].Opacity > 0.6 || placed[0].Opacity < 0.3 {
		t.Fatalf("animated opacity = %+v, want near 0.35", placed)
	}
}

func TestNativeViewCoversUnderPopoversModalsAndPassThrough(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView
	var showPopover, showModal ui.State[bool]

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			ui.NativeView(c, nv).Pos(20, 20).Size(ui.Px(300), ui.Px(200))
			// PassThrough overlay over NativeView must NOT enter Covers.
			ui.Box(c).Pos(20, 20).Size(ui.Px(300), ui.Px(200)).PassThrough()
			if showPopover.Get(c) {
				ui.Box(c).Pos(100, 60).Size(ui.Px(120), ui.Px(80)).Portal(ui.PortalOpts{
					DismissOnOutside: true,
					OnDismiss:        func(ui.DismissReason) { showPopover.Set(false) },
				}).Bg(ui.RGBA(1, 1, 1, 1))
			}
			if showModal.Get(c) {
				ui.Box(c).Fill().Portal(ui.PortalOpts{
					Modal:            true,
					DismissOnOutside: true,
					OnDismiss:        func(ui.DismissReason) { showModal.Set(false) },
				}).Opaque().Body(func() {
					ui.Box(c).Pos(110, 70).Size(ui.Px(80), ui.Px(40)).OnClick(func(*ui.InputEvent) {})
				})
			}
		})
	}, uitest.TestRootOpts{Width: 400, Height: 300, Scale: 1, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	// PassThrough overlay excluded -> 0 covers.
	if placed := host.Placed(); len(placed) != 1 || len(placed[0].Covers) != 0 {
		t.Fatalf("expected 0 covers with PassThrough only, got %+v", placed)
	}

	// Open popover -> popover rect appears in Covers.
	showPopover.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	placed := host.Placed()
	if len(placed) != 1 || len(placed[0].Covers) != 1 || placed[0].Covers[0] != (geom.RectF{X: 100, Y: 60, W: 120, H: 80}) {
		t.Fatalf("popover Covers = %+v, want [{100,60,120,80}]", placed)
	}

	// Open full-screen modal -> entire clip covered (subsumed child button deduplicated).
	showModal.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	placed = host.Placed()
	wantFullClip := geom.RectF{X: 20, Y: 20, W: 300, H: 200}
	if len(placed) != 1 || !slices.Contains(placed[0].Covers, wantFullClip) {
		t.Fatalf("modal Covers = %+v, want full clip %+v", placed, wantFullClip)
	}
}

func TestNativeViewFocusTabLoopViewPressViewKeyAndBlur(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView
	var btn1Ref, nvRef, btn2Ref ui.Ref
	var popoverOpen ui.State[bool]
	popoverOpen.Set(true)

	outsidePresses := 0
	btn1Clicks := 0
	var bubbledKeys []input.Key
	var shortcutHits int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.OnWindowShortcut(c, input.KeyK, input.ModSuper, func() {
			shortcutHits++
			// Shortcut moves focus from NativeView to Etch Button1 -> MUST Blur() native view!
			btn1Ref.Focus()
		})
		ui.Col(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			ui.Box(c).Ref(&btn1Ref).Size(ui.Px(100), ui.Px(30)).Focusable().OnClick(func(*ui.InputEvent) {
				btn1Clicks++
			})
			ui.Box(c).OnKeyDown(func(ev *ui.InputEvent) {
				if ev.Key == input.KeyB {
					bubbledKeys = append(bubbledKeys, ev.Key)
					ev.StopPropagation()
				}
			}).Body(func() {
				ui.NativeView(c, nv).Ref(&nvRef).Size(ui.Px(200), ui.Px(100))
			})
			ui.Box(c).Ref(&btn2Ref).Size(ui.Px(100), ui.Px(30)).Focusable()
			if popoverOpen.Get(c) {
				ui.Box(c).Pos(260, 10).Size(ui.Px(100), ui.Px(60)).
					Portal(ui.PortalOpts{
						DismissOnOutside: true,
						OnDismiss:        func(ui.DismissReason) { popoverOpen.Set(false) },
					}).
					OnOutsidePress(func(*ui.InputEvent) { outsidePresses++ })
			}
		})
	}, uitest.TestRootOpts{Width: 400, Height: 240, Scale: 1, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	// 1. ViewPress on NativeView dismisses outside popover, fires OnOutsidePress,
	// syncs L2 focus to NativeView passively (FocusCalls stays 0), and clicks no Etch buttons.
	host.Press(nv, 50, 60, input.ButtonPrimary, 0)
	tv.StepFrame(16 * time.Millisecond)
	if popoverOpen.Peek() {
		t.Fatal("ViewPress did not dismiss outside popover")
	}
	if outsidePresses != 1 {
		t.Fatalf("outsidePresses = %d, want 1", outsidePresses)
	}
	if btn1Clicks != 0 {
		t.Fatalf("ViewPress unexpectedly clicked Etch button (%d)", btn1Clicks)
	}
	if nv.FocusCalls() != 0 {
		t.Fatalf("ViewPress must sync focus passively without calling Focus() (got %d)", nv.FocusCalls())
	}
	if fk, ok := tv.Root().FocusedKey(); !ok || fk != nvRef.Key() {
		t.Fatalf("FocusedKey after ViewPress = (%v,%v), want nvRef (%v)", fk, ok, nvRef.Key())
	}

	// 2. ViewKey bubbles unhandled key through parent OnKeyDown.
	host.Key(nv, input.KeyB, input.KeyB, 0, 0, false)
	if !slices.Equal(bubbledKeys, []input.Key{input.KeyB}) {
		t.Fatalf("ViewKey bubbledKeys = %v, want [KeyB]", bubbledKeys)
	}

	// 3. ViewKey bubbles unhandled Cmd+K to window Shortcut, which calls btn1Ref.Focus() -> calls nv.Blur()!
	blursBefore := nv.BlurCalls()
	host.Key(nv, input.KeyK, input.KeyK, 0, input.ModSuper, false)
	if shortcutHits != 1 {
		t.Fatalf("shortcutHits = %d, want 1", shortcutHits)
	}
	if nv.BlurCalls() != blursBefore+1 || nv.Focused() {
		t.Fatalf("moving focus from NativeView to Etch button must call Blur(): calls=%d focused=%v", nv.BlurCalls(), nv.Focused())
	}
	if fk, _ := tv.Root().FocusedKey(); fk != btn1Ref.Key() {
		t.Fatalf("FocusedKey = %v, want btn1Ref %v", fk, btn1Ref.Key())
	}

	// 4. Tab forward from btn1 -> NativeView calls TabInto(false).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab})
	if calls := nv.TabIntoCalls(); !slices.Equal(calls, []bool{false}) {
		t.Fatalf("Tab forward TabIntoCalls = %v, want [false]", calls)
	}

	// 5. ViewTabOut(false) advances focus to btn2.
	host.TabOut(nv, false)
	if fk, _ := tv.Root().FocusedKey(); fk != btn2Ref.Key() {
		t.Fatalf("after TabOut(false), FocusedKey = %v, want btn2Ref %v", fk, btn2Ref.Key())
	}

	// 6. Shift+Tab backward from btn2 -> NativeView calls TabInto(true).
	tv.SendEvent(uitest.Event{Kind: uitest.KeyPressed, Key: input.KeyTab, Mods: input.ModShift})
	if calls := nv.TabIntoCalls(); !slices.Equal(calls, []bool{false, true}) {
		t.Fatalf("Shift+Tab TabIntoCalls = %v, want [false true]", calls)
	}

	// 7. ViewTabOut(true) moves focus back to btn1.
	host.TabOut(nv, true)
	if fk, _ := tv.Root().FocusedKey(); fk != btn1Ref.Key() {
		t.Fatalf("after TabOut(true), FocusedKey = %v, want btn1Ref %v", fk, btn1Ref.Key())
	}

	// 8. Programmatic nvRef.Focus() calls nv.Focus(), and tv.Root().Blur() calls nv.Blur().
	nvRef.Focus()
	if nv.FocusCalls() != 1 || !nv.Focused() {
		t.Fatalf("nvRef.Focus() calls=%d focused=%v, want 1/true", nv.FocusCalls(), nv.Focused())
	}
	blursBefore = nv.BlurCalls()
	tv.Root().Blur()
	if nv.BlurCalls() != blursBefore+1 || nv.Focused() {
		t.Fatalf("Root.Blur() calls=%d focused=%v", nv.BlurCalls(), nv.Focused())
	}
	tv.AssertNoDevWarnings(t)
}

type ownedViewBox struct {
	v *uitest.MockNativeView
}

func (b *ownedViewBox) Close() error {
	if b.v != nil {
		return b.v.Close()
	}
	return nil
}

func TestNativeViewUnmountNilDestroyedAndUseCleanup(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var sharedNV *uitest.MockNativeView
	var ownedNV *uitest.MockNativeView
	var mode ui.State[int] // 0=nil, 1=mounted, 2=collapsed, 3=unmounted, 4=destroyed

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			switch mode.Get(c) {
			case 0:
				ui.NativeView(c, nil).Fill()
			case 1:
				// Owned via ui.Use -> Close() runs automatically when this scope unmounts.
				ui.Scope(c, func(c *ui.Ctx) {
					owned := ui.Use[ownedViewBox](c, func(b *ownedViewBox) {
						ownedNV = host.NewView()
						b.v = ownedNV
					})
					ui.Col(c).Fill().Body(func() {
						ui.NativeView(c, sharedNV).Size(ui.Px(100), ui.Px(60))
						ui.NativeView(c, owned.v).Size(ui.Px(100), ui.Px(60))
					})
				})
			case 2:
				ui.NativeView(c, sharedNV).Size(ui.Px(100), ui.Px(60)).Collapsed()
			case 3:
				// Unmounted completely.
				ui.Box(c).Fill()
			case 4:
				ui.NativeView(c, sharedNV).Size(ui.Px(100), ui.Px(60))
			}
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	sharedNV = host.NewView()

	// Mode 0: nil degrades to plain opaque box, 0 placed views.
	tv.StepFrame(0)
	if len(host.Placed()) != 0 || !host.Opaque() {
		t.Fatalf("mode 0 (nil): placed=%d opaque=%v", len(host.Placed()), host.Opaque())
	}

	// Mode 1: mount 2 views -> Opaque flips false, both placed in paint order.
	mode.Set(1)
	tv.StepFrame(16 * time.Millisecond)
	if placed := host.Placed(); len(placed) != 2 || placed[0].View != sharedNV || placed[1].View != ownedNV {
		t.Fatalf("mode 1: placed=%+v", placed)
	}
	if host.Opaque() {
		t.Fatal("mode 1: expected Opaque() == false")
	}

	// Mode 2: Hidden() hides sharedNV (without destroying it!) and unmounts ownedNV scope (calling Close!).
	mode.Set(2)
	tv.StepFrame(16 * time.Millisecond)
	if len(host.Placed()) != 0 || !host.Opaque() {
		t.Fatalf("mode 2 (hidden): placed=%d opaque=%v", len(host.Placed()), host.Opaque())
	}
	if sharedNV.IsDestroyed() {
		t.Fatal("hiding/unmounting ui.NativeView must NOT destroy external handle")
	}
	if !ownedNV.IsDestroyed() {
		t.Fatal("ui.Use-owned NativeView was not Closed on unmount")
	}

	// Mode 4 with destroyed view degrades gracefully to plain box.
	_ = sharedNV.Close()
	mode.Set(4)
	tv.StepFrame(16 * time.Millisecond)
	if len(host.Placed()) != 0 || !host.Opaque() {
		t.Fatalf("mode 4 (destroyed): placed=%d opaque=%v", len(host.Placed()), host.Opaque())
	}

	wantOpaqueSeq := []bool{true, false, true}
	if !slices.Equal(host.OpaqueCalls(), wantOpaqueSeq) {
		t.Fatalf("OpaqueCalls = %v, want %v", host.OpaqueCalls(), wantOpaqueSeq)
	}
	tv.AssertNoDevWarnings(t)
}

func TestNativeViewAccessibilityAndSingleTabWrap(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			ui.NativeView(c, nv).Size(ui.Px(200), ui.Px(120)).Access(ui.Access{
				Label: "Embedded Document",
			})
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	tree, ok := tv.Harness().AccessTree()
	if !ok || tree == nil {
		t.Fatal("expected AccessTree when AccessibilityOn")
	}
	found := false
	for _, n := range tree.Nodes {
		if n.Label == "Embedded Document" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected NativeView accessibility node, got %+v", tree.Nodes)
	}

	// Single focusable NativeView: TabOut wraps right back into TabInto.
	host.Press(nv, 50, 50, input.ButtonPrimary, 0)
	host.TabOut(nv, false)
	if calls := nv.TabIntoCalls(); !slices.Equal(calls, []bool{false}) {
		t.Fatalf("single-view TabOut wrap TabIntoCalls = %v, want [false]", calls)
	}
}

func TestNativeViewSiblingInPlaceUpdateShowsMaterialAndFocusedUnmount(t *testing.T) {
	var host *uitest.MockNativeViewHost
	var nv *uitest.MockNativeView
	var nvRef ui.Ref
	var counter ui.State[int]
	var mounted ui.State[bool]
	mounted.Set(true)

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Bg(ui.RGBA(0.1, 0.1, 0.1, 1)).Body(func() {
			// Isolated sibling scope triggers inPlaceOnly partial emit when counter changes.
			ui.Scope(c, func(c *ui.Ctx) {
				ui.Textf(c, "count=%d", counter.Get(c)).Fg(ui.RGBA(1, 1, 1, 1))
			})
			if mounted.Get(c) {
				ui.NativeView(c, nv).Ref(&nvRef).Size(ui.Px(200), ui.Px(120))
			}
		})
	}, uitest.TestRootOpts{Width: 300, Height: 200, Scale: 1, Backend: uitest.BackendNoop})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	host = tv.EnableNativeViews()
	nv = host.NewView()
	tv.StepFrame(0)
	tv.AssertNoDevWarnings(t)

	if len(host.Placed()) != 1 || host.PlaceCalls() != 1 {
		t.Fatalf("initial placed=%d calls=%d, want 1/1", len(host.Placed()), host.PlaceCalls())
	}

	// Sibling scope update (inPlaceOnly path) preserves NativeView placement with 0 extra PlaceViews calls.
	counter.Set(1)
	tv.StepFrame(16 * time.Millisecond)
	if len(host.Placed()) != 1 || host.PlaceCalls() != 1 {
		t.Fatalf("after sibling scope update: placed=%d calls=%d, want 1/1", len(host.Placed()), host.PlaceCalls())
	}

	// Focus NativeView, then unmount it -> MUST call Blur() to return OS keyboard focus.
	nvRef.Focus()
	blursBefore := nv.BlurCalls()
	mounted.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	if nv.BlurCalls() != blursBefore+1 || nv.Focused() {
		t.Fatalf("unmounting focused NativeView must Blur(): calls=%d focused=%v", nv.BlurCalls(), nv.Focused())
	}
	if len(host.Placed()) != 0 || !host.Opaque() {
		t.Fatalf("after unmount: placed=%d opaque=%v, want 0/true", len(host.Placed()), host.Opaque())
	}

	// With ShowsMaterial == true, mounting & unmounting never restores Opaque to true.
	showsMat := true
	tv.OverrideEnv(uitest.EnvOverride{ShowsMaterial: &showsMat})
	mounted.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	mounted.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	if host.Opaque() {
		t.Fatalf("ShowsMaterial window must remain non-opaque after NativeView unmount: calls=%v", host.OpaqueCalls())
	}
	tv.AssertNoDevWarnings(t)
}
