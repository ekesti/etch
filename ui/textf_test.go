package ui

import (
	"fmt"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
)

func TestTextfFormattingAndPercentEscaping(t *testing.T) {
	t.Parallel()
	var fmtID, pctOnlyID, pctArgID NodeID
	var nilNode Node

	surf := rt.NewSurface(nil, 320, 160, 1)
	v := newView(surf, func(c *Ctx) {
		nilNode = Textf(nil, "ignored %d", 1)
		Col(c).Fill().Body(func() {
			fmtID = Textf(c, "Items: %d (%s, %.1fms)", 3, "ok", 1.5).id
			pctOnlyID = Textf(c, "100%% ready").id
			pctArgID = Textf(c, "%d%% complete", 75).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if nilNode.Valid() {
		t.Fatalf("Textf(nil, ...) = valid:%v, want invalid", nilNode.Valid())
	}
	if got := v.nodeText(fmtID).str; got != "Items: 3 (ok, 1.5ms)" {
		t.Fatalf("formatted text = %q, want %q", got, "Items: 3 (ok, 1.5ms)")
	}
	if got := v.nodeText(pctOnlyID).str; got != "100% ready" {
		t.Fatalf("percent-escaped text = %q, want %q", got, "100% ready")
	}
	if got := v.nodeText(pctArgID).str; got != "75% complete" {
		t.Fatalf("percent-escaped arg text = %q, want %q", got, "75% complete")
	}
}

func TestTextfInheritsWithTextStyleAndWithFgAndFluentChaining(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(320, 200, 1)
	defer sr.Destroy()

	outerFg := Hex(0x112233)
	innerFg := Hex(0xAA4411)
	overrideFg := Hex(0x22AA44)

	var plainTextID, textfInheritedID, textfNestedID, textfFluentID, textfStyleID NodeID

	v := newHeadlessView(sr, 320, 200, 1, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			WithTextStyle(c, TextStyle{Family: "Inter", Size: 15, Weight: 500}, func() {
				WithFg(c, outerFg, func() {
					plainTextID = Text(c, "ref 1").id
					textfInheritedID = Textf(c, "ref %d", 1).id

					WithTextStyle(c, TextStyle{Weight: 700, Italic: true}, func() {
						WithFg(c, innerFg, func() {
							textfNestedID = Textf(c, "nested %s", "ok").id
						})
					})

					textfFluentID = Textf(c, "fluent %d", 2).
						FontSize(22).
						Weight(600).
						Fg(overrideFg).
						NoWrap().
						MaxLines(1).
						TestID("fluent-textf").id

					textfStyleID = Textf(c, "styled %d", 3).
						TextStyle(TextStyle{Size: 19, LineHeight: 26}).id
				})
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)

	// Inherited Textf must match Text identically.
	if got, want := v.nodeText(textfInheritedID).style, v.nodeText(plainTextID).style; got != want {
		t.Fatalf("Textf inherited TextStyle = %+v, want %+v", got, want)
	}
	if got, want := v.vis(textfInheritedID).FgRGBA, v.vis(plainTextID).FgRGBA; got != want {
		t.Fatalf("Textf inherited FgRGBA = %v, want %v", got, want)
	}

	// Nested WithTextStyle + WithFg overrides.
	nestedStyle := v.nodeText(textfNestedID).style
	if nestedStyle.Family != "Inter" || nestedStyle.Size != 15 || nestedStyle.Weight != 700 || !nestedStyle.Italic {
		t.Fatalf("nested Textf style = %+v, want Family=Inter Size=15 Weight=700 Italic=true", nestedStyle)
	}
	if got := v.vis(textfNestedID).FgRGBA; got != innerFg.Premul() {
		t.Fatalf("nested Textf FgRGBA = %v, want %v", got, innerFg.Premul())
	}

	// Fluent overrides on Textf.
	fluentTx := v.nodeText(textfFluentID)
	if fluentTx.style.Family != "Inter" || fluentTx.style.Size != 22 || fluentTx.style.Weight != 600 {
		t.Fatalf("fluent Textf style = %+v, want Family=Inter Size=22 Weight=600", fluentTx.style)
	}
	if !fluentTx.opts.NoWrap || fluentTx.opts.MaxLines != 1 {
		t.Fatalf("fluent Textf opts = %+v, want NoWrap=true MaxLines=1", fluentTx.opts)
	}
	if got := v.vis(textfFluentID).FgRGBA; got != overrideFg.Premul() {
		t.Fatalf("fluent Textf FgRGBA = %v, want %v", got, overrideFg.Premul())
	}

	// Chained .TextStyle(...) merges over ambient EnvTextStyle just like Text.
	styled := v.nodeText(textfStyleID).style
	if styled.Family != "Inter" || styled.Size != 19 || styled.Weight != 500 || styled.LineHeight != 26 {
		t.Fatalf("Textf.TextStyle merged style = %+v, want Family=Inter Size=19 Weight=500 LineHeight=26", styled)
	}
}

func TestTextfUnchangedStringReusesLayoutWithoutInvalidation(t *testing.T) {
	t.Parallel()
	sr := software.NewRenderer(320, 160, 1)
	defer sr.Destroy()

	tick := NewState(0)
	count := NewState(7)
	var id1, id2 NodeID

	v := newHeadlessView(sr, 320, 160, 1, func(c *Ctx) {
		_ = tick.Get(c)
		n := count.Get(c)
		Col(c).Fill().Body(func() {
			id1 = Textf(c, "Clicks: %d", n).FontSize(16).Weight(600).id
			id2 = Textf(c, "100%% static").FontSize(14).id
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	lay1 := v.nodeText(id1).layout
	lay2 := v.nodeText(id2).layout
	if lay1 == nil || lay2 == nil {
		t.Fatal("expected non-nil text layouts after initial frame")
	}

	// Unrelated parent rebuild producing identical formatted strings must NOT clear tx.layout or mark nodeDirtyLayout.
	tick.Set(1)
	v.buildDirty()
	if v.nodeText(id1).layout != lay1 {
		t.Fatal("unchanged Textf cleared tx.layout")
	}
	if v.nodeText(id2).layout != lay2 {
		t.Fatal("unchanged percent-escaped Textf cleared tx.layout")
	}
	if v.hdr(id1).Dirty&nodeDirtyLayout != 0 {
		t.Fatal("unchanged Textf marked nodeDirtyLayout")
	}
	if v.hdr(id2).Dirty&nodeDirtyLayout != 0 {
		t.Fatal("unchanged percent-escaped Textf marked nodeDirtyLayout")
	}
	v.layoutPass()
	v.emitSnapshot()

	// Changing formatted value MUST mark nodeDirtyLayout and update text.
	count.Set(8)
	v.buildDirty()
	if v.hdr(id1).Dirty&nodeDirtyLayout == 0 {
		t.Fatal("changed Textf did not mark nodeDirtyLayout")
	}
	if got := v.nodeText(id1).str; got != "Clicks: 8" {
		t.Fatalf("changed Textf str = %q, want %q", got, "Clicks: 8")
	}
	if v.hdr(id2).Dirty&nodeDirtyLayout != 0 {
		t.Fatal("unchanged sibling Textf marked nodeDirtyLayout")
	}
}

func TestTextfDoesNotImplicitlyUnwrapState(t *testing.T) {
	t.Parallel()
	count := NewState(9)
	var builds int
	var rawID NodeID

	surf := rt.NewSurface(nil, 240, 100, 1)
	v := newView(surf, func(c *Ctx) {
		builds++
		// Intentionally passing *State[int] without .Get(c) must NOT unwrap or subscribe.
		rawID = Textf(c, "raw=%v", count).id
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	wantRaw := fmt.Sprintf("raw=%v", count)
	if got := v.nodeText(rawID).str; got != wantRaw {
		t.Fatalf("raw *State Textf = %q, want %q (no hidden unwrapping)", got, wantRaw)
	}
	count.Set(10)
	if v.needsBuild.Load() {
		t.Fatal("passing *State directly to Textf must not implicitly subscribe scope")
	}
	if builds != 1 {
		t.Fatalf("builds = %d, want 1", builds)
	}
}

func BenchmarkTextfSteadyStateUnchanged(b *testing.B) {
	tick := NewState(0)
	n := 42
	surf := rt.NewSurface(nil, 320, 120, 1)
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		Col(c).Fill().Body(func() {
			Textf(c, "Count: %d", n).FontSize(14)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		tick.Set(i + 1)
		v.buildDirty()
	}
}

func BenchmarkTextfChanged(b *testing.B) {
	count := NewState(0)
	surf := rt.NewSurface(nil, 320, 120, 1)
	v := newView(surf, func(c *Ctx) {
		n := count.Get(c)
		Col(c).Fill().Body(func() {
			Textf(c, "Count: %d", n).FontSize(14)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		count.Set(i + 1)
		v.buildDirty()
	}
}
