package uitest_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/internal/uibridge"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func TestUITestQueriesInputWaitTasksAndGolden(t *testing.T) {
	clicks := ui.NewState(0)
	status := ui.NewState("idle")
	hovered := false
	var keys []input.Key

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		if clicks.Get(c) > 0 {
			ui.Task(c, "bg-finish", func(ctx context.Context) {
				time.Sleep(5 * time.Millisecond)
				status.Set("done")
			})
		}
		ui.Col(c).Size(ui.Fill, ui.Fill).Pad(ui.EdgeAll(8)).Gap(8).Body(func() {
			ui.Box(c).Size(ui.Px(120), ui.Px(32)).Bg(ui.Hex(0x2563eb)).
				Focusable().
				Cursor(input.CursorPointer).
				TestID("inc-btn").
				Access(ui.Access{
					Role:   input.RoleButton,
					Label:  "Increment",
					TestID: "inc-btn",
				}).
				OnHover(func(h bool) { hovered = h }).
				OnClick(func(*ui.InputEvent) {
					clicks.Set(clicks.Peek() + 1)
				}).
				Input(ui.Input{
					OnKeyDown: func(ev *ui.InputEvent) {
						keys = append(keys, ev.Key)
					},
				}).
				Body(func() {
					ui.Text(c, "Increment", text.Style{Size: 14})
				})

			ui.Box(c).Size(ui.Px(160), ui.Px(24)).TestID("status-lbl").Access(ui.Access{
				Role:   input.RoleStatus,
				Label:  "Status: " + status.Get(c),
				TestID: "status-lbl",
			}).Body(func() {
				ui.Text(c, "Status: "+status.Get(c), text.Style{Size: 13})
			})
		})
	}, uitest.TestRootOpts{Width: 280, Height: 160, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// 1. Queries (FindByTestID, QueryByTestID, FindByText, QueryByLabel).
	btn := tv.MustFindByTestID(t, "inc-btn")
	if btn.Bounds.W != 120 || btn.Bounds.H != 32 {
		t.Fatalf("FindByTestID(inc-btn) = %+v", btn)
	}
	if _, ok := tv.FindByTestID("status-lbl"); !ok {
		t.Fatal("QueryByTestID(status-lbl) failed")
	}
	if _, ok := tv.FindByText("Status: idle"); !ok {
		t.Fatal("FindByText failed")
	}
	if _, ok := tv.FindByText("Increment"); !ok {
		t.Fatal("QueryByLabel failed")
	}

	// 2. Hover + Cursor + Click triggers OnClick + ui.Task + WaitTasks.
	tv.Hover(btn)
	if !hovered || tv.Cursor() != input.CursorPointer {
		t.Fatalf("Hover mismatch: hovered=%v cursor=%v", hovered, tv.Cursor())
	}
	tv.Click(btn)
	if clicks.Peek() != 1 {
		t.Fatalf("clicks after Click = %d, want 1", clicks.Peek())
	}
	tv.WaitTasks(t, 2*time.Second)
	if status.Peek() != "done" {
		t.Fatalf("status after WaitTasks = %q, want done", status.Peek())
	}
	if _, ok := tv.FindByText("Status: done"); !ok {
		t.Fatal("expected updated text Status: done after WaitTasks")
	}

	// 3. Key press, scroll & drag.
	tv.Focus(btn.Key)
	tv.PressKey(input.KeyEnter)
	if len(keys) == 0 || keys[0] != input.KeyEnter {
		t.Fatalf("PressKey captured keys = %v, want KeyEnter", keys)
	}
	cx, cy := btn.Center()
	tv.Scroll(cx, cy, 0, 12)
	tv.Drag(cx, cy, cx+20, cy)

	// 4. Snapshot / Screenshot + AssertGolden round-trip.
	snap := tv.Screenshot()
	if snap == nil || snap.Bounds().Dx() != 280 || snap.Bounds().Dy() != 160 {
		t.Fatalf("unexpected Snapshot: %+v", snap)
	}
	goldenPath := filepath.Join(t.TempDir(), "goldens", "card.png")
	t.Setenv("ETCH_UPDATE_GOLDENS", "1")
	tv.AssertGolden(t, goldenPath)
	t.Setenv("ETCH_UPDATE_GOLDENS", "")
	tv.AssertGolden(t, goldenPath)
	tv.AssertNoDevWarnings(t)
}

func TestUITestHardenedSnapshotQueriesActionsAndDiffDir(t *testing.T) {
	dark := ui.NewState(false)
	rightClicks := 0
	dblClicks := 0
	var keyTexts []string

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		bg := ui.RGBA(0.8, 0.4, 0.2, 0.5) // translucent red-orange over transparent canvas
		if dark.Get(c) {
			bg = ui.Hex(0x112233)
		}
		ui.Col(c).Size(ui.Fill, ui.Fill).Body(func() {
			ui.Box(c).Size(ui.Px(80), ui.Px(30)).Bg(bg).
				Focusable().
				TestID("dup").
				Access(ui.Access{Role: input.RoleButton, TestID: "dup", Label: "DupOne"}).
				Input(ui.Input{
					OnPointerDown: func(ev *ui.InputEvent) {
						if ev.Button == input.ButtonSecondary {
							rightClicks++
						} else if ev.Clicks == 2 {
							dblClicks++
						}
					},
					OnKeyDown: func(ev *ui.InputEvent) {
						keyTexts = append(keyTexts, ev.Text)
					},
				}).
				Body(func() { ui.Text(c, "Item alpha", text.Style{Size: 12}) })
			ui.Box(c).Size(ui.Px(80), ui.Px(30)).
				TestID("dup").
				Access(ui.Access{Role: input.RoleButton, TestID: "dup", Label: "DupTwo"}).
				Body(func() { ui.Text(c, "Item beta", text.Style{Size: 12}) })
		})
	}, uitest.TestRootOpts{Width: 160, Height: 100, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatalf("NewTestView: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// FindByTestID / FindByText must NOT silently enable Surface.AccessibilityOn().
	allDup := tv.FindAllByTestID("dup")
	if len(allDup) != 2 {
		t.Fatalf("FindAllByTestID(dup) len = %d, want 2", len(allDup))
	}
	if uibridge.Surface(tv.Root()).AccessibilityOn() {
		t.Fatal("FindByTestID/FindAllByTestID must not silently enable AccessibilityOn()")
	}
	items := tv.FindAllByText("Item ")
	if len(items) < 2 || items[0].Text != "Item alpha" || items[1].Text != "Item beta" {
		t.Fatalf("FindAllByText(Item ) = %+v, want [Item alpha, Item beta] in deterministic DFS order", items)
	}
	if got := tv.MustFindByText(t, "Item alpha"); got.Text != "Item alpha" {
		t.Fatalf("MustFindByText = %+v", got)
	}

	// Snapshot unpremultiplies translucent pixels instead of keeping darkened premultiplied RGB.
	snap := tv.Screenshot()
	if snap == nil {
		t.Fatal("nil Snapshot")
	}
	c := snap.NRGBAAt(10, 10)
	if c.A == 0 || c.R < 150 {
		t.Fatalf("expected unpremultiplied translucent pixel (R>=150, A>0), got %+v", c)
	}

	// FocusTestID + FocusedNode + RightClick + DoubleClick + KeyDown/KeyUp + PressKey ASCII Text + AuditParity.
	tv.FocusTestID(t, "dup")
	focused, ok := tv.FocusedNode()
	if !ok || !focused.IsFocused() || focused.TestID != "dup" {
		t.Fatalf("FocusedNode = (%+v, %v), want focused dup", focused, ok)
	}
	tv.RightClick(focused)
	if rightClicks != 1 {
		t.Fatalf("RightClick count = %d, want 1", rightClicks)
	}
	tv.DoubleClick(focused)
	if dblClicks != 1 {
		t.Fatalf("DoubleClick count = %d, want 1", dblClicks)
	}
	tv.KeyDown(input.KeyA, input.ModShift)
	tv.KeyUp(input.KeyA, input.ModShift)
	tv.PressKey(input.Key0)
	if len(keyTexts) != 2 || keyTexts[0] != "A" || keyTexts[1] != "0" {
		t.Fatalf("PressKey ASCII Text = %v, want [A 0]", keyTexts)
	}
	tv.AssertAuditRebuildParity(t)

	// CompareGolden & reactive state pixel change.
	imgA := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	imgB := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	imgB.SetNRGBA(3, 4, imgB.NRGBAAt(0, 0))
	imgB.Pix[4*imgB.Stride+3*4+0] = 200
	imgB.Pix[4*imgB.Stride+3*4+3] = 255
	diffs, maxD, fx, fy := uitest.CompareGolden(imgA, imgB, uitest.GoldenOptions{})
	if diffs != 1 || maxD != 255 || fx != 3 || fy != 4 {
		t.Fatalf("CompareGolden = (%d, %d, %d, %d), want (1, 255, 3, 4)", diffs, maxD, fx, fy)
	}
	lightGolden := filepath.Join(t.TempDir(), "light.png")
	t.Setenv("ETCH_UPDATE_GOLDENS", "1")
	tv.AssertGolden(t, lightGolden)
	t.Setenv("ETCH_UPDATE_GOLDENS", "")
	dark.Set(true)
	tv.WaitFor(t, time.Second, func() bool { return dark.Peek() })
	snapDark := tv.Screenshot()
	if dCnt, _, _, _ := uitest.CompareGolden(snapDark, snap, uitest.GoldenOptions{}); dCnt == 0 {
		t.Fatal("expected Snapshot to differ after dark.Set(true)")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "sample.png"))
	if err != nil {
		t.Fatal(err)
	}
	_ = png.Encode(f, imgA)
	_ = f.Close()
}

func TestUITestShowDefinition(t *testing.T) {
	trigger := ui.NewState(false)
	canDef := false
	shown := false

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		canDef = c.CanShowDefinition()
		if trigger.Get(c) && !shown {
			shown = true
			ok := c.ShowDefinition("serendipity", 42.5, 84.25, text.Style{
				Family: "Georgia",
				Size:   16,
				Weight: 600,
				Italic: true,
			})
			if !ok {
				t.Errorf("ShowDefinition returned false")
			}
		}
		ui.Box(c).Size(ui.Px(100), ui.Px(100))
	}, uitest.TestRootOpts{Width: 200, Height: 200, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	if !canDef {
		t.Fatal("CanShowDefinition() = false in uitest, want true")
	}
	trigger.Set(true)
	tv.StepFrame(16 * time.Millisecond)

	defs := tv.Definitions()
	if len(defs) != 1 {
		t.Fatalf("len(Definitions()) = %d, want 1", len(defs))
	}
	got := defs[0]
	if got.Text != "serendipity" || got.X != 42.5 || got.Y != 84.25 {
		t.Fatalf("definition = %+v, want text=serendipity at (42.5, 84.25)", got)
	}
	if got.Font.Family != "Georgia" || got.Font.Size != 16 || got.Font.Weight != 600 || !got.Font.Italic {
		t.Fatalf("definition font = %+v, want Georgia 16pt weight 600 italic", got.Font)
	}
}

func TestUITestDefaultEnvAndNoopLazyReadback(t *testing.T) {
	var env ui.Env
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		env = c.Env()
		ui.Box(c).Size(ui.Px(32), ui.Px(32)).Bg(ui.RGBA(1, 0, 0, 1))
	}, uitest.TestRootOpts{Width: 64, Height: 64, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	if !env.Focused || !env.Active {
		t.Fatalf("default NewTestView Env = {Focused:%v Active:%v}, want both true", env.Focused, env.Active)
	}
	w, h, px := tv.Readback()
	if w != 64 || h != 64 || len(px) != 64*64*4 {
		t.Fatalf("lazy noop Readback = (%d, %d, len=%d), want (64, 64, %d)", w, h, len(px), 64*64*4)
	}
	if px[0] < 200 || px[1] > 10 || px[2] > 10 || px[3] < 250 {
		t.Fatalf("lazy noop Readback pixel (0,0) = %v, want opaque red", px[:4])
	}
}

func TestTranslateYWorldBoundsAndHoverLeaseChain(t *testing.T) {
	clicked := false
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Pos(0, 0).Size(ui.Px(300), ui.Px(300)).Body(func() {
			ui.Box(c).Absolute().Pos(0, 0).TranslateY(200).Size(ui.Px(160), ui.Px(40)).Body(func() {
				ui.Row(c).Size(ui.Px(160), ui.Px(40)).
					Bg(ui.RGBA(0, 0, 1, 1)).
					Interactive(ui.Interactive{Hover: ui.Visual{}.Bg(ui.RGBA(0, 1, 0, 1)), Spring: ui.SpringSpec{Instant: true}}).
					OnClick(func(*ui.InputEvent) { clicked = true }).
					Access(ui.Access{Role: input.RoleButton, Label: "Translated"}).
					Body(func() {
						ui.Text(c, "Translated", text.Style{Size: 13}).Access(ui.Access{Role: input.RoleText, Label: "Translated"})
					})
			})
		})
	}, uitest.TestRootOpts{Width: 300, Height: 300, Scale: 1, Backend: "software"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	btn, ok := tv.FindByRole(input.RoleButton, "Translated")
	if !ok || btn.Bounds.Y < 200 {
		t.Fatalf("FindByRole button bounds = %+v (ok=%v), want Y >= 200", btn.Bounds, ok)
	}
	txt, okTxt := tv.FindByText("Translated")
	if !okTxt || txt.Bounds.Y < 200 {
		t.Fatalf("FindByText child bounds = %+v (ok=%v), want Y >= 200", txt.Bounds, okTxt)
	}
	tree, _ := tv.Harness().AccessTree()
	if tree == nil {
		t.Fatal("nil AccessTree")
	}
	var axTxt *uitest.AccessNode
	for i := range tree.Nodes {
		if tree.Nodes[i].Role == input.RoleText && tree.Nodes[i].Label == "Translated" {
			axTxt = &tree.Nodes[i]
			break
		}
	}
	if axTxt == nil || axTxt.Bounds.Y < 200 {
		t.Fatalf("AccessTree text bounds = %+v, want Y >= 200", axTxt)
	}

	tv.Hover(txt)
	tv.StepFrame(16 * time.Millisecond)
	_, _, px := tv.Readback()
	off := (int(btn.Bounds.Y+btn.Bounds.H-2)*300 + int(btn.Bounds.X+btn.Bounds.W-4)) * 4
	if px[off+1] < 200 || px[off+2] > 20 {
		t.Fatalf("parent hover lease over child text failed to paint green, got rgba=%v", px[off:off+4])
	}

	tv.Click(txt)
	if !clicked {
		t.Fatal("clicking translated child text did not trigger parent OnClick")
	}
}

func TestReusedNodeFacetResetAndInputFlags(t *testing.T) {
	mode := ui.NewState(true)
	bgClicks, fgClicks := 0, 0
	var fgKey ui.NodeKey

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		m := mode.Get(c)
		ui.Box(c).Pos(0, 0).Size(ui.Px(200), ui.Px(200)).Body(func() {
			ui.Box(c).Absolute().Pos(0, 0).Size(ui.Px(200), ui.Px(200)).
				Focusable().
				OnClick(func(*ui.InputEvent) { bgClicks++ }).
				Access(ui.Access{Role: input.RoleButton, Label: "BG"})
			fg := ui.Box(c).Absolute().Pos(20, 20)
			fgKey = fg.Key()
			if m {
				fg.Size(ui.Px(80), ui.Px(40)).TransformOrigin(0, 0).Scale(1.5).Translate(10, 10).ZOrder(5).
					Input(ui.Input{Opaque: true, PreserveFocus: true}).
					OnClick(func(*ui.InputEvent) { fgClicks++ }).
					Access(ui.Access{Role: input.RoleButton, Label: "FG"})
			} else {
				fg.Size(ui.Px(60), ui.Px(30)).PassThrough().Access(ui.Access{Role: input.RoleButton, Label: "FG"})
			}
		})
	}, uitest.TestRootOpts{Width: 200, Height: 200, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.Harness().SetAccessibility(true)
	tv.StepFrame(0)

	// Focus BG first, then click FG (PreserveFocus + Opaque): BG stays focused, fgClicks=1, bgClicks=0.
	bgNode, _ := tv.FindByRole(input.RoleButton, "BG")
	tv.Focus(bgNode.Key)
	tv.ClickAt(45, 45)
	if fgClicks != 1 || bgClicks != 0 {
		t.Fatalf("mode=true opaque click: fg=%d bg=%d, want fg=1 bg=0", fgClicks, bgClicks)
	}
	if gotBG, ok := tv.FindByRole(input.RoleButton, "BG"); !ok || !gotBG.IsFocused() {
		t.Fatal("PreserveFocus on FG cleared BG focus")
	}

	// Switch to mode=false: reused node resets Size/Scale/Translate/ZOrder/OnClick and PassThrough allows BG click through.
	mode.Set(false)
	tv.StepFrame(16 * time.Millisecond)
	fg, ok := tv.FindByRole(input.RoleButton, "FG")
	if !ok || fg.Bounds.W != 60 || fg.Bounds.H != 30 {
		t.Fatalf("reused FG bounds = %+v (ok=%v), want 60x30 after reset (key=%v)", fg.Bounds, ok, fgKey)
	}
	tv.ClickAt(40, 30)
	if fgClicks != 1 || bgClicks != 1 {
		t.Fatalf("mode=false passThrough click: fg=%d bg=%d, want fg=1 bg=1", fgClicks, bgClicks)
	}
}

func TestScrollStateOffsetClampOnShrink(t *testing.T) {
	items := ui.NewState(40)
	var ss *ui.ScrollState
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ss = ui.Use[ui.ScrollState](c)
		ui.Col(c).Size(ui.Px(120), ui.Px(100)).Scroll(ui.ScrollOpts{Axes: ui.ScrollVertical, State: ss}).Body(func() {
			n := items.Get(c)
			for i := 0; i < n; i++ {
				ui.Box(c).Size(ui.Px(120), ui.Px(30))
			}
		})
	}, uitest.TestRootOpts{Width: 120, Height: 100, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	ss.ScrollTo(0, 600)
	tv.StepFrame(16 * time.Millisecond)
	if _, sy := ss.Offset(); sy < 500 {
		t.Fatalf("initial scrolled offset = %v, want >= 500", sy)
	}

	items.Set(5)
	tv.StepFrame(16 * time.Millisecond)
	if _, off := ss.Offset(); off > 50.5 {
		t.Fatalf("shrunk content ScrollState.Offset().Y = %v, want <= 50 (clamped to 150-100)", off)
	}
}

func TestOnLayoutMultiPassAndRelayoutBoundarySelfResize(t *testing.T) {
	targetH := ui.NewState[float32](60)
	var measuredH float32
	var boundBounds geom.RectF
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		h := targetH.Get(c)
		ui.Box(c).Pos(0, 0).Size(ui.Px(100), ui.Px(h)).Clip(ui.ClipRect).
			OnLayout(func(b, _ geom.RectF) {
				boundBounds = b
				if measuredH != float32(b.H) {
					measuredH = float32(b.H)
					if h < 120 {
						targetH.Set(120)
					}
				}
			}).
			Body(func() {
				ui.Box(c).Fill().Access(ui.Access{Role: input.RoleGroup, Label: "Inner"})
			})
	}, uitest.TestRootOpts{Width: 200, Height: 200, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if boundBounds.H != 120 || measuredH != 120 {
		t.Fatalf("multi-pass OnLayout + RelayoutBoundary self-resize: boundH=%v measuredH=%v, want 120", boundBounds.H, measuredH)
	}
}

func TestSameFrameInstantSetChannelPreservedAcrossRelayoutPass(t *testing.T) {
	phase := ui.NewState(0)
	var hold bool
	var samples []float32
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		p := phase.Get(c)
		box := ui.Box(c).Pos(0, 0).Size(ui.Px(80), ui.Px(float32(40+p*20))).OnLayout(func(_, _ geom.RectF) {
			if hold {
				hold = false
				phase.Set(2)
			}
		})
		if p == 0 {
			ui.Spring(c, 1, ui.SpringSpec{Stiffness: 200, Damping: 20, Instant: true}).Observe(c)
		} else if hold {
			ui.Spring(c, 0, ui.SpringSpec{Instant: true}).Observe(c)
		} else {
			v := ui.Spring(c, 1, ui.SpringSpec{Stiffness: 200, Damping: 20}).Observe(c)
			samples = append(samples, v)
		}
		_ = box
	}, uitest.TestRootOpts{Width: 200, Height: 200, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	hold = true
	phase.Set(1)
	tv.StepFrame(16 * time.Millisecond)
	if len(samples) == 0 || samples[0] > 0.5 {
		t.Fatalf("same-frame instant SetChannel(0) before relayout pass was lost: samples=%v", samples)
	}
}

func TestUITestNoopReadbackRendersTextGlyphs(t *testing.T) {
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(160), ui.Px(48)).Bg(ui.RGBA(0, 0, 0, 1)).Body(func() {
			ui.Text(c, "MMMM", text.Style{Size: 20}).Fg(ui.RGBA(1, 1, 1, 1))
		})
	}, uitest.TestRootOpts{Width: 160, Height: 48, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	w, h, px := tv.Readback()
	lit := 0
	for i := 0; i+3 < len(px); i += 4 {
		if px[i] > 60 || px[i+1] > 60 || px[i+2] > 60 {
			lit++
		}
	}
	if w != 160 || h != 48 || lit == 0 {
		t.Fatalf("noop Readback rendered %d lit glyph pixels (w=%d h=%d), want > 0", lit, w, h)
	}
}

func TestUITestFindTextInsideScrolledTransformedColumn(t *testing.T) {
	ss := &ui.ScrollState{}
	hovered := false
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Px(200), ui.Px(100)).Scroll(ui.ScrollOpts{Axes: ui.ScrollHorizontal, State: ss}).Body(func() {
			ui.Row(c).Size(ui.Px(400), ui.Px(100)).Body(func() {
				ui.Box(c).Size(ui.Px(200), ui.Px(100))
				col := ui.Col(c).Size(ui.Px(200), ui.Px(100)).
					OnHover(func(on bool) { hovered = on })
				col.Bind().TranslateX(ui.ConstChannel(-20))
				col.Body(func() {
					ui.Text(c, "Target", text.Style{Size: 16})
				})
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 100, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	ss.ScrollTo(100, 0)
	tv.StepFrame(16 * time.Millisecond)

	// Layout X=200, scrolled -100, BindTranslateX -20 -> screen X=80.
	n, ok := tv.FindByText("Target")
	if !ok {
		t.Fatal("expected Target text node")
	}
	if n.Bounds.X < 75 || n.Bounds.X > 85 {
		t.Fatalf("FindByText(Target).Bounds.X = %v, want ~80", n.Bounds.X)
	}
	tv.MoveTo(n.Bounds.X+4, n.Bounds.Y+4)
	if !hovered {
		t.Fatal("expected MoveTo(Target) to hover column under scroll + transform")
	}
}

func TestUITestAutoFlushesInitialFrameOnFirstQueryOrInput(t *testing.T) {
	clicked := false
	keyed := false
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.OnWindowShortcut(c, input.KeyK, input.ModPrimary, func() { keyed = true })
		ui.Box(c).Size(ui.Px(100), ui.Px(40)).
			Access(ui.Access{Role: input.RoleButton, Label: "Go", TestID: "go-btn"}).
			OnClick(func(*ui.InputEvent) { clicked = true })
	}, uitest.TestRootOpts{Width: 200, Height: 100, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()

	// No manual StepFrame(0): first query & input auto-build the initial frame.
	btn := tv.MustFindByTestID(t, "go-btn")
	tv.Click(btn)
	tv.PressKey(input.KeyK, input.ModPrimary)
	if !clicked || !keyed {
		t.Fatalf("clicked=%v keyed=%v, want true, true", clicked, keyed)
	}
}

func TestUITestInputButtonsPressKeyTypeTextAndMockFlyoutFidelity(t *testing.T) {
	t.Parallel()
	var downBtns, moveBtns uint8
	var gotKeys []input.Key
	var gotTexts []string
	var flyoutNow []time.Duration
	var flyoutFocusedEvents int

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Size(ui.Fill, ui.Fill).Focusable().TestID("area").Input(ui.Input{
			OnPointerDown: func(ev *ui.InputEvent) { downBtns = ev.Buttons },
			OnPointerMove: func(ev *ui.InputEvent) {
				if ev.Buttons != 0 {
					moveBtns = ev.Buttons
				}
			},
			OnKeyDown: func(ev *ui.InputEvent) {
				gotKeys = append(gotKeys, ev.Key)
			},
			OnTextInput: func(ev *ui.InputEvent) {
				gotTexts = append(gotTexts, ev.Text)
			},
		}).Body(func() {
			ui.Box(c).Pos(10, 10).Size(ui.Px(40), ui.Px(20)).TestID("open-flyout").OnClick(func(*ui.InputEvent) {
				f := c.OpenFlyout(ui.FlyoutSpec{
					Anchor: geom.RectF{X: 10, Y: 10, W: 40, H: 20},
				}, func(fc *ui.Ctx) {
					flyoutNow = append(flyoutNow, fc.Now())
					ui.Box(fc).Size(ui.Px(80), ui.Px(40)).OnFocus(func(bool) {
						flyoutFocusedEvents++
					})
				})
				if f != nil {
					f.Show(true)
				}
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 120, Scale: 1, Backend: "software", CornerStyle: ui.CornerCircular})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	host := tv.EnableFlyouts()
	tv.StepFrame(0)

	// ClickAt and Drag set Buttons: 1<<btn.
	tv.ClickAt(150, 80)
	if downBtns != 1 {
		t.Fatalf("ClickAt PointerDown Buttons = %d, want 1", downBtns)
	}
	tv.Drag(120, 60, 170, 90)
	if downBtns != 1 || moveBtns != 1 {
		t.Fatalf("Drag Buttons: down=%d move=%d, want 1, 1", downBtns, moveBtns)
	}

	// PressKey fires TextInput and handles shifted digits + punctuation.
	tv.FocusTestID(t, "area")
	gotKeys, gotTexts = nil, nil
	tv.PressKey(input.Key1, input.ModShift)     // "!"
	tv.PressKey(input.KeySlash, input.ModShift) // "?"
	if len(gotTexts) != 2 || gotTexts[0] != "!" || gotTexts[1] != "?" {
		t.Fatalf("PressKey shifted punctuation texts = %v, want [! ?]", gotTexts)
	}

	// TypeText fires KeyPressed + TextInput for ASCII and TextInput for non-ASCII.
	gotKeys, gotTexts = nil, nil
	tv.TypeText("a!日")
	if len(gotKeys) != 2 || gotKeys[0] != input.KeyA || gotKeys[1] != input.Key1 {
		t.Fatalf("TypeText keys = %v, want [KeyA Key1]", gotKeys)
	}
	if len(gotTexts) != 3 || gotTexts[0] != "a" || gotTexts[1] != "!" || gotTexts[2] != "日" {
		t.Fatalf("TypeText texts = %v, want [a ! 日]", gotTexts)
	}

	// AuditRebuildParity preserves CornerStyle without pixel mismatch.
	tv.AssertAuditRebuildParity(t, 0)

	// MockFlyout.StepFrame advances c.Now() and MockFlyout.Focus updates Focused.
	tv.ClickTestID(t, "open-flyout")
	if len(host.Opened) != 1 {
		t.Fatalf("expected 1 mock flyout, got %d", len(host.Opened))
	}
	f := host.Opened[0]
	if !f.Focused {
		t.Fatal("expected MockFlyout.Show(true) to set Focused=true")
	}
	before := flyoutNow[len(flyoutNow)-1]
	f.StepFrame(50 * time.Millisecond)
	f.Invalidate()
	after := flyoutNow[len(flyoutNow)-1]
	if after-before < 50*time.Millisecond {
		t.Fatalf("expected MockFlyout.StepFrame to advance c.Now() by >=50ms, got before=%v after=%v", before, after)
	}
	// Simulate slow -race CI wall pause between Invalidate and a second StepFrame(50ms).
	time.Sleep(25 * time.Millisecond)
	f.Invalidate()
	before2 := flyoutNow[len(flyoutNow)-1]
	f.StepFrame(50 * time.Millisecond)
	f.Invalidate()
	after2 := flyoutNow[len(flyoutNow)-1]
	if after2-before2 < 50*time.Millisecond {
		t.Fatalf("expected MockFlyout.StepFrame after wall delay to advance c.Now() by >=50ms, got before=%v after=%v", before2, after2)
	}
	_ = flyoutFocusedEvents
}

func TestUITestModifiersChangedDispatch(t *testing.T) {
	t.Parallel()
	type modRecord struct {
		where string
		kind  ui.EventKind
		phase ui.EventPhase
		mods  input.Modifiers
	}
	var got []modRecord
	stopCapture := false
	stopChild := false
	preventParent := false

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Box(c).Fill().Input(ui.Input{
			OnCapture: func(ev *ui.InputEvent) {
				if ev.Kind == ui.EventModifiersChanged {
					got = append(got, modRecord{"root:capture", ev.Kind, ev.Phase, ev.Mods})
					if stopCapture {
						ev.StopPropagation()
					}
				}
			},
			OnModifiersChanged: func(ev *ui.InputEvent) {
				got = append(got, modRecord{"root:bubble1", ev.Kind, ev.Phase, ev.Mods})
				if preventParent {
					ev.PreventDefault()
				}
			},
		}).Input(ui.Input{
			OnModifiersChanged: func(ev *ui.InputEvent) {
				got = append(got, modRecord{"root:bubble2", ev.Kind, ev.Phase, ev.Mods})
			},
		}).Body(func() {
			ui.Box(c).Size(ui.Px(100), ui.Px(40)).Focusable().TestID("editor").Input(ui.Input{
				OnModifiersChanged: func(ev *ui.InputEvent) {
					got = append(got, modRecord{"child:target", ev.Kind, ev.Phase, ev.Mods})
					if stopChild {
						ev.StopPropagation()
					}
				},
			})
		})
	}, uitest.TestRootOpts{Width: 200, Height: 120, Scale: 1, Backend: "noop"})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	// 1. Nothing focused -> defaultKeyTarget routes to root child, capture + bubble fire.
	out := tv.SendEvent(uitest.Event{Kind: uitest.ModifiersChanged, Mods: input.ModCtrl})
	if out != uitest.OutcomeIgnored {
		t.Fatalf("unhandled ModifiersChanged outcome = %v, want OutcomeIgnored", out)
	}
	if len(got) != 3 ||
		got[0] != (modRecord{"root:capture", ui.EventModifiersChanged, ui.PhaseCapture, input.ModCtrl}) ||
		got[1] != (modRecord{"root:bubble1", ui.EventModifiersChanged, ui.PhaseTarget, input.ModCtrl}) ||
		got[2] != (modRecord{"root:bubble2", ui.EventModifiersChanged, ui.PhaseTarget, input.ModCtrl}) {
		t.Fatalf("unfocused ModifiersChanged records = %+v", got)
	}

	// 2. Child focused -> capture on root, target on child, bubble to root (chained).
	got = nil
	tv.FocusTestID(t, "editor")
	preventParent = true
	out = tv.SendEvent(uitest.Event{Kind: uitest.ModifiersChanged, Mods: input.ModSuper | input.ModAlt})
	if out != uitest.OutcomeHandled {
		t.Fatalf("handled ModifiersChanged outcome = %v, want OutcomeHandled", out)
	}
	if len(got) != 4 ||
		got[0] != (modRecord{"root:capture", ui.EventModifiersChanged, ui.PhaseCapture, input.ModSuper | input.ModAlt}) ||
		got[1] != (modRecord{"child:target", ui.EventModifiersChanged, ui.PhaseTarget, input.ModSuper | input.ModAlt}) ||
		got[2] != (modRecord{"root:bubble1", ui.EventModifiersChanged, ui.PhaseBubble, input.ModSuper | input.ModAlt}) ||
		got[3] != (modRecord{"root:bubble2", ui.EventModifiersChanged, ui.PhaseBubble, input.ModSuper | input.ModAlt}) {
		t.Fatalf("focused ModifiersChanged records = %+v", got)
	}

	// 3. StopPropagation on child stops bubbling to root.
	got = nil
	preventParent = false
	stopChild = true
	out = tv.SendEvent(uitest.Event{Kind: uitest.ModifiersChanged, Mods: 0})
	if out != uitest.OutcomeHandled {
		t.Fatalf("child-stopped ModifiersChanged outcome = %v, want OutcomeHandled", out)
	}
	if len(got) != 2 || got[0].where != "root:capture" || got[1].where != "child:target" || got[1].mods != 0 {
		t.Fatalf("child-stopped ModifiersChanged records = %+v", got)
	}

	// 4. StopPropagation in root OnCapture halts before child target.
	got = nil
	stopChild = false
	stopCapture = true
	out = tv.SendEvent(uitest.Event{Kind: uitest.ModifiersChanged, Mods: input.ModShift})
	if out != uitest.OutcomeHandled {
		t.Fatalf("capture-stopped ModifiersChanged outcome = %v, want OutcomeHandled", out)
	}
	if len(got) != 1 || got[0] != (modRecord{"root:capture", ui.EventModifiersChanged, ui.PhaseCapture, input.ModShift}) {
		t.Fatalf("capture-stopped ModifiersChanged records = %+v", got)
	}
}

func TestAutoWidthTextAlignStaysWithinNodeBounds(t *testing.T) {
	t.Parallel()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Size(ui.Px(404), ui.Px(240)).Bg(ui.RGBA(0, 0, 0, 1)).Cross(ui.AlignCenter).Gap(12).Pad(ui.Edge{Top: 12}).Body(func() {
			ui.Text(c, "See", text.Style{Size: 28}).
				TextAlign(ui.TextAlignCenter).
				Fg(ui.RGBA(1, 1, 1, 1)).
				TestID("center-txt")
			ui.Text(c, "End", text.Style{Size: 24}).
				TextAlign(ui.TextAlignEnd).
				Fg(ui.RGBA(1, 1, 1, 1)).
				TestID("end-txt")
			ui.Text(c, "Welcome to\nSee", text.Style{Size: 18}).
				TextAlign(ui.TextAlignCenter).
				Fg(ui.RGBA(1, 1, 1, 1)).
				TestID("multi-txt")
		})
	}, uitest.TestRootOpts{Width: 404, Height: 240, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	w, h, px := tv.Readback()
	if w != 404 || h != 240 {
		t.Fatalf("Readback size = %dx%d, want 404x240", w, h)
	}
	checkBand := func(testID string) {
		t.Helper()
		n := tv.MustFindByTestID(t, testID)
		if n.Bounds.W <= 0 || n.Bounds.W >= 300 {
			t.Fatalf("%s bounds = %+v, want auto-width strictly narrower than 404", testID, n.Bounds)
		}
		y0 := max(int(n.Bounds.Y), 0)
		y1 := min(int(n.Bounds.Y+n.Bounds.H), h)
		minLitX, maxLitX := w, -1
		for y := y0; y < y1; y++ {
			for x := 0; x < w; x++ {
				off := (y*w + x) * 4
				if px[off] > 40 || px[off+1] > 40 || px[off+2] > 40 {
					if x < minLitX {
						minLitX = x
					}
					if x > maxLitX {
						maxLitX = x
					}
				}
			}
		}
		if maxLitX < 0 {
			t.Fatalf("%s rendered zero lit glyph pixels in y=[%d..%d)", testID, y0, y1)
		}
		if float64(minLitX) < n.Bounds.X-3 || float64(maxLitX) > n.Bounds.X+n.Bounds.W+3 {
			t.Fatalf("%s glyphs painted at x=[%d..%d], outside node bounds [%.1f..%.1f]",
				testID, minLitX, maxLitX, n.Bounds.X, n.Bounds.X+n.Bounds.W)
		}
	}
	checkBand("center-txt")
	checkBand("end-txt")
	checkBand("multi-txt")
}

func TestAutoWidthFlexContainerWithMaxWShrinksChild(t *testing.T) {
	t.Parallel()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Size(ui.Px(600), ui.Px(40)).Bg(ui.Hex(0x111111)).Body(func() {
			ui.Row(c).MinW(ui.Px(90)).MaxW(ui.Px(260)).H(ui.Px(34)).PadXY(8, 0).Gap(6).Cross(ui.AlignCenter).TestID("tab-long").Body(func() {
				ui.Box(c).Size(ui.Px(16), ui.Px(16)).TestID("tab-close")
				ui.Box(c).Size(ui.Px(13), ui.Px(13)).TestID("tab-icon")
				ui.Text(c, "a-very-long-filename-that-must-shrink-and-truncate-cleanly-inside-tab.go", text.Style{Size: 13}).
					NoWrap().MinW(ui.Px(0)).Shrink(1).Truncate(ui.TruncateMiddle).Fg(ui.RGBA(1, 1, 1, 1)).TestID("tab-title")
				ui.Box(c).Size(ui.Px(16), ui.Px(16)).TestID("tab-spacer")
			})
			ui.Row(c).MinW(ui.Px(90)).MaxW(ui.Px(260)).H(ui.Px(34)).PadXY(8, 0).Gap(6).Cross(ui.AlignCenter).TestID("tab-short").Body(func() {
				ui.Box(c).Size(ui.Px(16), ui.Px(16))
				ui.Text(c, "short.go", text.Style{Size: 13}).NoWrap().MinW(ui.Px(0)).Shrink(1).Truncate(ui.TruncateMiddle).TestID("tab-short-title")
			})
		})
	}, uitest.TestRootOpts{Width: 600, Height: 40, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	tabLong := tv.MustFindByTestID(t, "tab-long")
	tabTitle := tv.MustFindByTestID(t, "tab-title")
	tabSpacer := tv.MustFindByTestID(t, "tab-spacer")
	tabShort := tv.MustFindByTestID(t, "tab-short")

	if tabLong.Bounds.W > 260.5 {
		t.Fatalf("tab-long width = %.1f, want <= 260", tabLong.Bounds.W)
	}
	if tabTitle.Bounds.X+tabTitle.Bounds.W > tabLong.Bounds.X+tabLong.Bounds.W-8+0.5 {
		t.Fatalf("tab-title overflows tab-long: title=%+v tab=%+v", tabTitle.Bounds, tabLong.Bounds)
	}
	if tabSpacer.Bounds.X+tabSpacer.Bounds.W > tabLong.Bounds.X+tabLong.Bounds.W-8+0.5 {
		t.Fatalf("tab-spacer overflows tab-long: spacer=%+v tab=%+v", tabSpacer.Bounds, tabLong.Bounds)
	}
	// Short tab must still hug its content (not stretch to 260).
	if tabShort.Bounds.W >= 200 || tabShort.Bounds.W < 90 {
		t.Fatalf("tab-short width = %.1f, want hugged in [90, 200)", tabShort.Bounds.W)
	}
	// Verify zero parent_overflow across every node in the tree snapshot.
	snap := tv.Root().Dev().TreeSnapshot()
	byID := make(map[ui.NodeID]ui.DevNodeInfo, len(snap))
	for _, n := range snap {
		byID[n.ID] = n
	}
	for _, n := range snap {
		if p, ok := byID[n.Parent]; ok && n.Visible && p.Bounds.W > 0 {
			if n.Bounds.X+n.Bounds.W > p.Bounds.X+p.Bounds.W+0.5 || n.Bounds.X < p.Bounds.X-0.5 {
				t.Fatalf("parent_overflow: node %q (%+v) overflows parent %q (%+v)", n.TestID, n.Bounds, p.TestID, p.Bounds)
			}
		}
	}
}

func TestHugCrossScopeWithFillRowAndShrinkLabelPreservesIntrinsicWidth(t *testing.T) {
	t.Parallel()
	labels := []string{"General", "Appearance", "Notifications", "Source Control"}
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Gap(12).Body(func() {
			// Reference un-shrunk text widths for exact font-independent comparison.
			ui.Col(c).Cross(ui.AlignStart).Body(func() {
				for _, label := range labels {
					ui.Text(c, label).NoWrap().TestID("ref-" + label)
				}
			})

			// Settings sidebar pattern: Col(W(204), AlignStart) -> Scope (hugW) -> Row(W(Fill)) -> [icon, Text.MinW(0).Shrink(1)].
			// In Pass 1, Scope passes pass1CrossAvail=0 to SizeFill rows; layoutLinearHugMain MUST NOT shrink to 0.
			ui.Col(c).W(ui.Px(204)).PadXY(8, 0).Cross(ui.AlignStart).Gap(2).Body(func() {
				ui.Scope(c, func(lc *ui.Ctx) {
					for _, label := range labels {
						ui.Row(lc).W(ui.Fill).H(ui.Px(28)).PadXY(10, 0).Gap(8).Cross(ui.AlignCenter).TestID("row-" + label).Body(func() {
							ui.Box(lc).Size(ui.Px(20), ui.Px(20))
							ui.Text(lc, label).NoWrap().MinW(0).Shrink(1).Truncate(ui.TruncateEnd).TestID("lbl-" + label)
						})
					}
				})
			})

			// Narrow stretched sidebar (96px): once Pass 2 gives a real fixed width, Shrink(1) must still clamp without overflow.
			ui.Col(c).W(ui.Px(96)).PadXY(8, 0).Cross(ui.AlignStretch).TestID("narrow-col").Body(func() {
				ui.Row(c).W(ui.Fill).H(ui.Px(28)).PadXY(8, 0).Gap(6).Cross(ui.AlignCenter).TestID("narrow-row").Body(func() {
					ui.Box(c).Size(ui.Px(20), ui.Px(20))
					ui.Text(c, "Source Control Settings").NoWrap().MinW(0).Shrink(1).Truncate(ui.TruncateEnd).TestID("narrow-lbl")
				})
			})
		})
	}, uitest.TestRootOpts{Width: 320, Height: 400, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	for _, label := range labels {
		ref := tv.MustFindByTestID(t, "ref-"+label)
		lbl := tv.MustFindByTestID(t, "lbl-"+label)
		if lbl.Bounds.W < ref.Bounds.W-0.5 {
			t.Fatalf("hug-scope sidebar label %q shrunk in Pass 1: got width %.2f, want >= intrinsic %.2f", label, lbl.Bounds.W, ref.Bounds.W)
		}
	}

	narrowRow := tv.MustFindByTestID(t, "narrow-row")
	narrowLbl := tv.MustFindByTestID(t, "narrow-lbl")
	if narrowLbl.Bounds.X+narrowLbl.Bounds.W > narrowRow.Bounds.X+narrowRow.Bounds.W-8+0.5 {
		t.Fatalf("narrow-lbl overflows narrow-row: lbl=%+v row=%+v", narrowLbl.Bounds, narrowRow.Bounds)
	}
}

func TestAutoHeightColShrinksOnlyAtOwnMaxH(t *testing.T) {
	t.Parallel()
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Row(c).Fill().Gap(16).Body(func() {
			// Case 1: Absolute bottom-anchored auto-height Col with MaxH(260) inside
			// a shorter clipping parent (H=60, e.g., an animating shelf). Its Shrink(1)
			// child (120px) must NOT shrink to the parent's 44px transient height.
			ui.Box(c).Size(ui.Px(140), ui.Px(60)).Clip(ui.ClipRect).Body(func() {
				ui.Col(c).Absolute().InsetLeft(0).InsetRight(0).InsetBottom(16).MaxH(ui.Px(260)).TestID("anim-col").Body(func() {
					ui.Box(c).W(ui.Pct(1)).H(ui.Px(120)).Shrink(1).TestID("anim-child")
				})
			})

			// Case 2: Same Col when its content exceeds its own MaxH(260): the Shrink(1)
			// child must shrink to leave room for the 24px footer inside MaxH(260).
			ui.Box(c).Size(ui.Px(140), ui.Px(60)).Clip(ui.ClipRect).Body(func() {
				ui.Col(c).Absolute().InsetLeft(0).InsetRight(0).InsetBottom(16).MaxH(ui.Px(260)).TestID("capped-col").Body(func() {
					ui.Box(c).W(ui.Pct(1)).H(ui.Px(300)).Shrink(1).TestID("capped-child")
					ui.Box(c).W(ui.Pct(1)).H(ui.Px(24)).Shrink(0).TestID("capped-foot")
				})
			})

			// Case 3: Auto-height Col without MaxH inside a shorter parent must hug its
			// children without shrinking to the parent's height.
			ui.Box(c).Size(ui.Px(140), ui.Px(60)).Body(func() {
				ui.Col(c).W(ui.Pct(1)).TestID("unbounded-col").Body(func() {
					ui.Box(c).W(ui.Pct(1)).H(ui.Px(100)).Shrink(1).TestID("unbounded-child")
				})
			})
		})
	}, uitest.TestRootOpts{Width: 500, Height: 400, Scale: 1, Backend: uitest.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	tv.StepFrame(0)

	if got := tv.MustFindByTestID(t, "anim-col").Bounds.H; got < 119.5 || got > 120.5 {
		t.Fatalf("anim-col height = %.2f, want 120 (must not shrink to clipping parent)", got)
	}
	if got := tv.MustFindByTestID(t, "anim-child").Bounds.H; got < 119.5 || got > 120.5 {
		t.Fatalf("anim-child height = %.2f, want 120", got)
	}

	if got := tv.MustFindByTestID(t, "capped-col").Bounds.H; got < 259.5 || got > 260.5 {
		t.Fatalf("capped-col height = %.2f, want 260 (clamped at own MaxH)", got)
	}
	if got := tv.MustFindByTestID(t, "capped-child").Bounds.H; got < 235.5 || got > 236.5 {
		t.Fatalf("capped-child height = %.2f, want 236 (260 - 24 foot)", got)
	}
	if got := tv.MustFindByTestID(t, "capped-foot").Bounds.H; got < 23.5 || got > 24.5 {
		t.Fatalf("capped-foot height = %.2f, want 24", got)
	}

	if got := tv.MustFindByTestID(t, "unbounded-col").Bounds.H; got < 99.5 || got > 100.5 {
		t.Fatalf("unbounded-col height = %.2f, want 100", got)
	}
	if got := tv.MustFindByTestID(t, "unbounded-child").Bounds.H; got < 99.5 || got > 100.5 {
		t.Fatalf("unbounded-child height = %.2f, want 100", got)
	}
}

func TestNestedCanvasPushClipClipsMultiChunkGlyphRun(t *testing.T) {
	t.Parallel()
	longLine := strings.Repeat("0123456789abcdef_amples_of_one_", 4) // >120 glyphs -> multiple KindGlyphRun chunks

	renderWith := func(be uitest.Backend) (int, int, []byte) {
		t.Helper()
		ts := text.New()
		lay := ts.Layout(text.Params{
			Text:   longLine,
			Style:  text.Style{Size: 14},
			NoWrap: true,
		})
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Px(400), ui.Px(80)).Bg(ui.RGBA(0, 0, 0, 1)).Draw(func(cv *ui.Canvas, b geom.RectF) {
				// Outer half-pane clip [0..200] + inner code clip [40..200] mirroring side-by-side diff.
				cv.PushClip(geom.RectF{X: 0, Y: 0, W: 200, H: 80})
				cv.PushClip(geom.RectF{X: 40, Y: 0, W: 160, H: 80})
				cv.DrawText(40, 20, lay, ui.RGBA(1, 1, 1, 1))
				cv.PopClip()
				cv.PopClip()
			})
		}, uitest.TestRootOpts{Width: 400, Height: 80, Scale: 1, Backend: be})
		if err != nil {
			t.Fatal(err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		w, h, px := tv.Readback()
		cp := make([]byte, len(px))
		copy(cp, px)
		return w, h, cp
	}

	w, h, swPx := renderWith(uitest.BackendSoftware)
	leftLit, rightLeak := 0, 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			if swPx[off] > 20 || swPx[off+1] > 20 || swPx[off+2] > 20 {
				if x >= 40 && x < 200 {
					leftLit++
				} else if x >= 201 {
					rightLeak++
				}
			}
		}
	}
	if leftLit == 0 {
		t.Fatal("expected visible glyph pixels inside clipped left pane [40..200)")
	}
	if rightLeak != 0 {
		t.Fatalf("software renderer leaked %d glyph pixels past nested PushClip right edge x=200", rightLeak)
	}

	// On macOS, verify Metal vs Software pixel parity on the exact same nested PushClip multi-chunk glyph run.
	if runtime.GOOS == "darwin" {
		_, _, mtlPx := renderWith(uitest.BackendMetal)
		if len(mtlPx) != len(swPx) {
			t.Fatalf("Metal readback len=%d != Software len=%d", len(mtlPx), len(swPx))
		}
		maxDelta := 0
		for i := range swPx {
			d := int(swPx[i]) - int(mtlPx[i])
			if d < 0 {
				d = -d
			}
			if d > maxDelta {
				maxDelta = d
			}
		}
		if maxDelta > 3 {
			t.Fatalf("Metal vs Software nested PushClip multi-chunk glyph parity maxDelta=%d, want <= 3", maxDelta)
		}
	}
}

func TestTextOriginSnapsAcrossFractionalTranslateAndCanvasDrawText(t *testing.T) {
	t.Parallel()
	ts := text.New()
	lay := ts.Layout(text.Params{Text: "Hello", Style: text.Style{Size: 14}, NoWrap: true})

	render := func(tx, ty float32) []byte {
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Fill().Bg(ui.RGBA(1, 1, 1, 1)).Body(func() {
				// UI text under fractional Translate must snap to whole device pixels in screen space.
				ui.Box(c).Absolute().Pos(0, 0).TranslateX(tx).TranslateY(ty).Body(func() {
					ui.Text(c, "Hello", text.Style{Size: 14}).NoWrap().Fg(ui.RGBA(0, 0, 0, 1))
				})
				// Canvas.DrawText at fractional origin must also snap to whole device pixels.
				ui.Box(c).Absolute().Pos(0, 30).Size(ui.Px(120), ui.Px(30)).Draw(func(cv *ui.Canvas, _ geom.RectF) {
					cv.DrawText(tx, ty, lay, ui.RGBA(0, 0, 0, 1))
				})
			})
		}, uitest.TestRootOpts{Width: 160, Height: 80, Scale: 1, Backend: uitest.BackendSoftware})
		if err != nil {
			t.Fatal(err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		_, _, px := tv.Readback()
		cp := make([]byte, len(px))
		copy(cp, px)
		return cp
	}

	// Fractional origin (10.3, 4.2) and integer origin (10.0, 4.0) must produce identical pixels at 1x scale.
	ref := render(10.0, 4.0)
	frac := render(10.3, 4.2)
	if !bytes.Equal(ref, frac) {
		t.Fatal("text under fractional Translate / Canvas.DrawText did not snap to identical device-pixel rasterization")
	}
}

func TestLowDPITeXLikeThinCurveMetalSoftwareParity(t *testing.T) {
	t.Parallel()
	var pb svg.PathBuilder
	// Thin 0.65px horizontal shaft + diagonal legs (mimics 16px NewCMMath at 1x DPI).
	pb.MoveTo(10, 16.1)
	pb.LineTo(34, 16.1)
	pb.LineTo(34, 16.75)
	pb.LineTo(10, 16.75)
	pb.Close()
	pb.MoveTo(44, 6)
	pb.LineTo(44.7, 6)
	pb.LineTo(52.7, 22)
	pb.LineTo(52.0, 22)
	pb.Close()
	path := svg.WrapPath(pb.Commands())

	renderWith := func(be uitest.Backend) []byte {
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			ui.Box(c).Size(ui.Px(80), ui.Px(32)).Bg(ui.RGBA(1, 1, 1, 1)).Draw(func(cv *ui.Canvas, _ geom.RectF) {
				cv.FillPath(path, svg.FillNonZero, ui.RGBA(0, 0, 0, 1))
			})
		}, uitest.TestRootOpts{Width: 80, Height: 32, Scale: 1, Backend: be})
		if err != nil {
			t.Fatal(err)
		}
		defer tv.Close()
		tv.StepFrame(0)
		_, _, px := tv.Readback()
		cp := make([]byte, len(px))
		copy(cp, px)
		return cp
	}

	sw := renderWith(uitest.BackendSoftware)
	lit := 0
	for i := 0; i < len(sw); i += 4 {
		if sw[i] < 180 {
			lit++
		}
	}
	if lit < 20 {
		t.Fatalf("expected visible thin 1x DPI curve pixels, got only %d dark pixels", lit)
	}
	if runtime.GOOS == "darwin" {
		mtl := renderWith(uitest.BackendMetal)
		maxDelta := 0
		for i := range sw {
			d := int(sw[i]) - int(mtl[i])
			if d < 0 {
				d = -d
			}
			if d > maxDelta {
				maxDelta = d
			}
		}
		if maxDelta > 3 {
			t.Fatalf("Metal vs Software 1x DPI RGSS thin curve parity maxDelta=%d, want <= 3", maxDelta)
		}
	}
}
