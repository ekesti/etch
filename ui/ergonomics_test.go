package ui_test

import (
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/ui"
	"ekesti.dev/etch/ui/uitest"
)

func cardSurfaceStyle(h ui.Node) ui.Node {
	return h.Bg(ui.Hex(0x1E293B)).Radius(12).PadAll(16)
}

func cardSizeStyle(h ui.Node) ui.Node {
	return h.W(ui.Px(200)).H(ui.Px(80))
}

func primaryBtnBase(h ui.Node) ui.Node {
	return h.H(ui.Px(36)).PadXY(16, 0).Radius(8).Center()
}

func primaryBtnAccent(h ui.Node) ui.Node {
	return h.Bg(ui.Hex(0x4F46E5))
}

func TestNodeApplyOrderAndNilSafety(t *testing.T) {
	t.Parallel()

	// Invalid zero Node must be safe with empty, nil, and non-nil modifiers.
	if got := (ui.Node{}).Apply(); got.Valid() {
		t.Fatal("zero Node.Apply() returned valid node")
	}
	if got := (ui.Node{}).Apply(nil, cardSurfaceStyle, nil); got.Valid() {
		t.Fatal("zero Node.Apply(...) returned valid node")
	}

	var order []string
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		order = order[:0]
		ui.Col(c).Fill().Body(func() {
			ui.Box(c).
				Apply(
					func(h ui.Node) ui.Node {
						order = append(order, "first")
						return h.W(ui.Px(100)).H(ui.Px(40))
					},
					nil,
					func(h ui.Node) ui.Node {
						order = append(order, "second")
						return h.W(ui.Px(180))
					},
					nil,
					func(h ui.Node) ui.Node {
						order = append(order, "third")
						return h.H(ui.Px(64))
					},
				).
				TestID("applied-box")

			ui.Box(c).Size(ui.Px(50), ui.Px(25)).Apply().Apply(nil).TestID("noop-box")
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendNoop,
		Width:        320,
		Height:       200,
		DisableTasks: true,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	wantOrder := []string{"first", "second", "third"}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("Apply execution order = %v, want %v", order, wantOrder)
	}

	box := tv.MustFindByTestID(t, "applied-box")
	if box.Bounds.W != 180 || box.Bounds.H != 64 {
		t.Fatalf("applied-box bounds = %vx%v, want 180x64", box.Bounds.W, box.Bounds.H)
	}
	noop := tv.MustFindByTestID(t, "noop-box")
	if noop.Bounds.W != 50 || noop.Bounds.H != 25 {
		t.Fatalf("noop-box bounds = %vx%v, want 50x25", noop.Bounds.W, noop.Bounds.H)
	}
	tv.AssertNoDevWarnings(t)
}

func TestNodeApplyWithControlButton(t *testing.T) {
	t.Parallel()

	clicks := ui.NewState(0)
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Center().Gap(8).Body(func() {
			ui.Scope(c, func(sc *ui.Ctx) {
				ui.Textf(sc, "Clicks: %d", clicks.Get(sc)).TestID("btn-count")
			})
			control.Button(c, func() {
				clicks.Update(func(n int) int { return n + 1 })
			}, control.ButtonOpts{
				Label:  "Save",
				TestID: "save-btn",
			}).
				Apply(primaryBtnBase, primaryBtnAccent).
				Body(func() {
					ui.Text(c, "Save").FontSize(14).Weight(600).Fg(ui.Hex(0xFFFFFF)).TestID("save-label")
				})
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendSoftware,
		Width:        320,
		Height:       180,
		DisableTasks: true,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	btn := tv.MustFindByTestID(t, "save-btn")
	if btn.Bounds.H != 36 {
		t.Fatalf("save-btn height = %v, want 36", btn.Bounds.H)
	}
	if got := tv.MustFindByTestID(t, "save-label").Text; got != "Save" {
		t.Fatalf("save-label = %q, want %q", got, "Save")
	}
	tv.AssertAuditRebuildParity(t, 0)

	tv.ClickTestID(t, "save-btn")
	tv.ClickTestID(t, "save-btn")
	tv.Settle()
	if got := tv.MustFindByTestID(t, "btn-count").Text; got != "Clicks: 2" {
		t.Fatalf("btn-count = %q, want %q", got, "Clicks: 2")
	}
	tv.AssertNoDevWarnings(t)
}

func TestNodeBindingsBodyPreservesL1ChannelsAndChildren(t *testing.T) {
	t.Parallel()

	active := ui.NewState(false)
	builds := 0
	var returnedValid bool

	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		builds++
		target := float32(0)
		if active.Get(c) {
			target = 1
		}
		prog := ui.Spring(c, target, ui.SpringSnappy())
		tx := prog.Mul(c, 80)
		op := ui.Lerp(c, 0.25, 1.0, prog)
		sc := ui.Lerp(c, 0.9, 1.05, prog)

		ui.Col(c).Fill().Bg(ui.Hex(0x0F172A)).PadAll(20).Body(func() {
			n := ui.Col(c).
				Size(ui.Px(140), ui.Px(64)).
				Center().
				Gap(4).
				Bg(ui.Hex(0x4F46E5)).
				Radius(10).
				Bind().
				TranslateX(tx).
				Opacity(op).
				Scale(sc).
				Body(func() {
					ui.Text(c, "Bound Title").FontSize(13).Fg(ui.Hex(0xFFFFFF)).TestID("bound-child-1")
					ui.Text(c, "Bound Subtitle").FontSize(11).Fg(ui.Hex(0xE2E8F0)).TestID("bound-child-2")
				}).
				TestID("bound-card")
			returnedValid = n.Valid()
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendSoftware,
		Width:        320,
		Height:       160,
		DisableTasks: true,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(16 * time.Millisecond)
	if !returnedValid {
		t.Fatal("Bind().Body(...) did not return a valid ui.Node")
	}
	if builds != 1 {
		t.Fatalf("initial builds = %d, want 1", builds)
	}
	if got := tv.MustFindByTestID(t, "bound-child-1").Text; got != "Bound Title" {
		t.Fatalf("bound-child-1 = %q, want %q", got, "Bound Title")
	}
	if got := tv.MustFindByTestID(t, "bound-child-2").Text; got != "Bound Subtitle" {
		t.Fatalf("bound-child-2 = %q, want %q", got, "Bound Subtitle")
	}
	card := tv.MustFindByTestID(t, "bound-card")
	// Initial spring at 0 has Scale(0.9): 140*0.9 = 126, 64*0.9 = 57.6.
	if card.Bounds.W < 125 || card.Bounds.W > 127 || card.Bounds.H < 57 || card.Bounds.H > 58.2 {
		t.Fatalf("initial scaled bound-card bounds = %vx%v, want ~126x57.6", card.Bounds.W, card.Bounds.H)
	}
	initX := card.Bounds.X

	_, _, pixBefore := tv.Readback()
	pixBefore = slices.Clone(pixBefore)

	// Retarget L1 spring: 1 rebuild to retarget, then 0 L2 rebuilds during animation.
	active.Set(true)
	tv.StepFrame(16 * time.Millisecond)
	buildsAfterRetarget := builds

	sawFrameDiff := false
	for range 60 {
		tv.StepFrame(16 * time.Millisecond)
		_, _, pixNow := tv.Readback()
		if !slices.Equal(pixBefore, pixNow) {
			sawFrameDiff = true
		}
	}
	if builds != buildsAfterRetarget {
		t.Fatalf("Bind()...Body() triggered L2 rebuilds during L1 animation: before=%d after=%d", buildsAfterRetarget, builds)
	}
	if !sawFrameDiff {
		t.Fatal("expected L1 channel animation on Bind()...Body() container to update rendered framebuffer")
	}
	// Settled spring at 1 has TranslateX(+80) and Scale(1.05): 140*1.05 = 147, 64*1.05 = 67.2.
	settled := tv.MustFindByTestID(t, "bound-card")
	if settled.Bounds.W < 146 || settled.Bounds.W > 148 || settled.Bounds.H < 66.5 || settled.Bounds.H > 68 {
		t.Fatalf("settled bound-card bounds = %vx%v, want ~147x67.2", settled.Bounds.W, settled.Bounds.H)
	}
	if settled.Bounds.X-initX < 65 {
		t.Fatalf("expected bound-card to translate right via L1 TranslateX: initX=%v settledX=%v", initX, settled.Bounds.X)
	}
	tv.AssertNoDevWarnings(t)
}

func TestNodeBindingsBodyMatchesNodeDotBody(t *testing.T) {
	t.Parallel()

	render := func(directBody bool) []byte {
		active := ui.NewState(true)
		tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
			target := float32(0)
			if active.Get(c) {
				target = 1
			}
			prog := ui.Spring(c, target, ui.SpringSnappy())
			ui.Col(c).Fill().Bg(ui.Hex(0x0F172A)).PadAll(16).Body(func() {
				b := ui.Col(c).Size(ui.Px(120), ui.Px(48)).Bg(ui.Hex(0x6366F1)).Radius(8).Center().
					Bind().TranslateX(prog.Mul(c, 40)).Opacity(ui.Lerp(c, 0.3, 1.0, prog))
				children := func() {
					ui.Text(c, "Parity").FontSize(13).Fg(ui.Hex(0xFFFFFF))
				}
				if directBody {
					b.Body(children)
				} else {
					b.Node().Body(children)
				}
			})
		}, uitest.TestRootOpts{
			Backend:      uitest.BackendSoftware,
			Width:        240,
			Height:       100,
			DisableTasks: true,
		})
		if err != nil {
			t.Fatalf("NewTestRoot: %v", err)
		}
		defer tv.Close()
		tv.StepFrame(16 * time.Millisecond)
		tv.StepFrame(16 * time.Millisecond)
		_, _, pix := tv.Readback()
		return slices.Clone(pix)
	}

	if !slices.Equal(render(true), render(false)) {
		t.Fatal("Bind().Body(...) rendered differently from Bind().Node().Body(...)")
	}
}

func TestNodeApplyZeroAllocs(t *testing.T) {
	var allocs float64
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Body(func() {
			h := ui.Box(c).Apply(cardSurfaceStyle, cardSizeStyle)
			allocs = testing.AllocsPerRun(200, func() {
				h = h.Apply(cardSurfaceStyle, cardSizeStyle)
			})
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendNoop,
		Width:        240,
		Height:       120,
		DisableTasks: true,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	if allocs != 0 {
		t.Fatalf("Node.Apply(package-level funcs) allocs = %v, want 0", allocs)
	}
}

func TestNodeBindingsBodyZeroAllocs(t *testing.T) {
	var allocs float64
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ch := ui.Spring(c, 1, ui.SpringSnappy())
		ui.Col(c).Fill().Body(func() {
			h := ui.Col(c).Size(ui.Px(100), ui.Px(40))
			// Warm up transform sparse entry and buildFrames capacity.
			h.Bind().Opacity(ch).Body(func() {})
			allocs = testing.AllocsPerRun(200, func() {
				h = h.Bind().Opacity(ch).Body(func() {})
			})
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendNoop,
		Width:        240,
		Height:       120,
		DisableTasks: true,
	})
	if err != nil {
		t.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()

	tv.StepFrame(0)
	if allocs != 0 {
		t.Fatalf("NodeBindings.Body allocs = %v, want 0", allocs)
	}
}

func BenchmarkNodeApply(b *testing.B) {
	var h ui.Node
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ui.Col(c).Fill().Body(func() {
			h = ui.Box(c).Apply(cardSurfaceStyle, cardSizeStyle)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				h = h.Apply(cardSurfaceStyle, cardSizeStyle)
			}
			b.StopTimer()
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendNoop,
		Width:        240,
		Height:       120,
		DisableTasks: true,
	})
	if err != nil {
		b.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	_ = h
}

func BenchmarkNodeBindingsBody(b *testing.B) {
	var h ui.Node
	tv, err := uitest.NewTestRoot(func(c *ui.Ctx) {
		ch := ui.Spring(c, 1, ui.SpringSnappy())
		ui.Col(c).Fill().Body(func() {
			h = ui.Col(c).Size(ui.Px(100), ui.Px(40))
			h.Bind().Opacity(ch).Body(func() {})
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				h = h.Bind().Opacity(ch).Body(func() {})
			}
			b.StopTimer()
		})
	}, uitest.TestRootOpts{
		Backend:      uitest.BackendNoop,
		Width:        240,
		Height:       120,
		DisableTasks: true,
	})
	if err != nil {
		b.Fatalf("NewTestRoot: %v", err)
	}
	defer tv.Close()
	tv.StepFrame(0)
	_ = h
}
