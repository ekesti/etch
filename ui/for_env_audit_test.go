package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/svg"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

func TestForAndForNContextPropagation(t *testing.T) {
	themeKey := NewEnvKey("light")
	theme := NewState("light")
	envFg := NewState(Hex(0x112233))
	items := []int{1, 2}

	var forThemes [2]string
	var forTextNodes [2]NodeID
	var forNThemes [2]string
	var forNTextNodes [2]NodeID
	var forBuilds int

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Provide(c, themeKey, theme.Get(c), func() {
			Provide(c, EnvFg(), envFg.Get(c), func() {
				Col(c).Fill().Body(func() {
					For(c, items, func(i int) int { return i }, func(rc *Ctx, i int) {
						if i == 1 {
							forBuilds++
						}
						forThemes[i-1] = themeKey.Get(rc)
						forTextNodes[i-1] = Text(rc, "row").id
					})
					ForN(c, 2, func(rc *Ctx, i int) {
						forNThemes[i] = themeKey.Get(rc)
						forNTextNodes[i] = Text(rc, "rowN").id
					})
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if forThemes[0] != "light" || forNThemes[0] != "light" || forBuilds != 1 {
		t.Fatalf("initial: for=%v forN=%v builds=%d", forThemes, forNThemes, forBuilds)
	}
	wantFg1 := Hex(0x112233).Premul()
	if got := v.vis(forTextNodes[0]).FgRGBA; got != wantFg1 {
		t.Fatalf("initial For fg = %v, want %v", got, wantFg1)
	}

	// Updating Provide above For/ForN must rebuild mounted rows.
	theme.Set("dark")
	envFg.Set(Hex(0xAABBCC))
	v.rebuildFrame()
	if forThemes[0] != "dark" || forThemes[1] != "dark" || forBuilds != 2 {
		t.Fatalf("For missed context update: themes=%v builds=%d", forThemes, forBuilds)
	}
	if forNThemes[0] != "dark" || forNThemes[1] != "dark" {
		t.Fatalf("ForN missed context update: themes=%v", forNThemes)
	}
	wantFg2 := Hex(0xAABBCC).Premul()
	if got := v.vis(forTextNodes[0]).FgRGBA; got != wantFg2 {
		t.Fatalf("For fg after EnvFg update = %v, want %v", got, wantFg2)
	}
	if got := v.vis(forNTextNodes[0]).FgRGBA; got != wantFg2 {
		t.Fatalf("ForN fg after EnvFg update = %v, want %v", got, wantFg2)
	}
}

func TestForNVariableParentRebuildUpdatesExistingRows(t *testing.T) {
	labels := NewState([]string{"Alpha", "Beta"})
	var seen [2]string
	var textNodes [2]NodeID

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		cur := labels.Get(c)
		Col(c).Fill().Body(func() {
			// Outside scroll container -> uses forNVariableImpl.
			ForN(c, len(cur), func(rc *Ctx, i int) {
				seen[i] = cur[i]
				textNodes[i] = Text(rc, cur[i]).id
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if seen[0] != "Alpha" || seen[1] != "Beta" {
		t.Fatalf("initial seen = %v", seen)
	}

	// Same count, updated backing slice -> existing rows must update (matching forNUniformWindow).
	labels.Set([]string{"Gamma", "Delta"})
	v.rebuildFrame()
	if seen[0] != "Gamma" || seen[1] != "Delta" {
		t.Fatalf("after backing slice update: seen = %v, want [Gamma Delta]", seen)
	}
	if tx := v.nodeText(textNodes[0]); tx == nil || tx.str != "Gamma" {
		t.Fatalf("row 0 text = %v, want Gamma", tx)
	}
}

func TestEnvCascadeAbsentToPresentInMemoAndDisabledInput(t *testing.T) {
	useProviders := NewState(false)
	var textID, svgID, btnID, explicitEnabledID NodeID
	var btnClicks, overrideClicks int

	doc, err := svg.Parse([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="16" height="16" fill="currentColor"/></svg>`))
	if err != nil {
		t.Fatalf("svg.Parse: %v", err)
	}

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		renderMemo := func() {
			Memo(c, struct{}{}, func(mc *Ctx, _ struct{}) {
				Col(mc).Fill().Body(func() {
					textID = Text(mc, "Hello").id
					svgID = SVG(mc, doc, SVGOpts{Width: 16, Height: 16}).id
					// Emulates kit widgets that chain .Focusable().Disabled(false).
					btnID = Box(mc).Size(Px(80), Px(30)).Focusable().Disabled(false).OnClick(func(*InputEvent) {
						btnClicks++
					}).id
					Provide(mc, EnvDisabled(), false, func() {
						explicitEnabledID = Box(mc).Size(Px(80), Px(30)).Focusable().Disabled(false).OnClick(func(*InputEvent) {
							overrideClicks++
						}).id
					})
				})
			})
		}

		if useProviders.Get(c) {
			Provide(c, EnvDisabled(), true, func() {
				Provide(c, EnvFg(), Hex(0x22CC44), func() {
					WithTextStyle(c, TextStyle{Size: 22, Weight: 700}, renderMemo)
				})
			})
		} else {
			renderMemo()
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if v.isNodeDisabled(btnID) {
		t.Fatalf("button should initially be enabled")
	}
	if tx := v.nodeText(textID); tx == nil || tx.style.Size == 22 {
		t.Fatalf("initial text style unexpectedly has Size 22: %+v", tx)
	}

	// Click button while enabled.
	clickAt := func(id NodeID, ts time.Duration) {
		b := v.box(id)
		cx, cy := b.AbsX+b.Rect[2]*0.5, b.AbsY+b.Rect[3]*0.5
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerDown, X: float64(cx), Y: float64(cy), Button: 0, Buttons: 1}, ts)
		surf.HandleEvent(input.SurfaceEvent{Kind: input.PointerUp, X: float64(cx), Y: float64(cy), Button: 0}, ts+8*time.Millisecond)
	}
	clickAt(btnID, 32*time.Millisecond)
	if btnClicks != 1 {
		t.Fatalf("enabled button clicks = %d, want 1", btnClicks)
	}

	// Transition from ABSENT -> PRESENT providers above Memo!
	useProviders.Set(true)
	v.stepFrame(16*time.Millisecond, 64*time.Millisecond)

	if !v.isNodeDisabled(btnID) {
		t.Fatalf("button inside Memo should be disabled after EnvDisabled absent->present transition")
	}
	if v.isNodeDisabled(explicitEnabledID) {
		t.Fatalf("nested Provide(EnvDisabled(), false) should re-enable child")
	}
	if tx := v.nodeText(textID); tx == nil || tx.style.Size != 22 || tx.style.Weight != 700 {
		t.Fatalf("Memo Text missed WithTextStyle absent->present: %+v", tx)
	}
	wantFg := Hex(0x22CC44).Premul()
	if got := v.vis(textID).FgRGBA; got != wantFg {
		t.Fatalf("Memo Text missed EnvFg absent->present: got %v, want %v", got, wantFg)
	}
	if got := v.vis(svgID).FgRGBA; got != wantFg {
		t.Fatalf("Memo SVG missed EnvFg absent->present: got %v, want %v", got, wantFg)
	}

	// Clicking disabled button must NOT fire OnClick, while nested re-enabled button must fire.
	clickAt(btnID, 80*time.Millisecond)
	clickAt(explicitEnabledID, 96*time.Millisecond)
	if btnClicks != 1 {
		t.Fatalf("disabled button received click: count=%d, want 1", btnClicks)
	}
	if overrideClicks != 1 {
		t.Fatalf("re-enabled button clicks = %d, want 1", overrideClicks)
	}

	// Transition back PRESENT -> ABSENT must re-enable button cleanly.
	useProviders.Set(false)
	v.stepFrame(16*time.Millisecond, 128*time.Millisecond)
	if v.isNodeDisabled(btnID) {
		t.Fatalf("button should be re-enabled after EnvDisabled removed")
	}
	clickAt(btnID, 144*time.Millisecond)
	if btnClicks != 2 {
		t.Fatalf("re-enabled button clicks = %d, want 2", btnClicks)
	}
}
