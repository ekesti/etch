package ui

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
)

type modelCTestDisposer struct {
	label string
	order *[]string
}

func (d *modelCTestDisposer) Dispose() {
	*d.order = append(*d.order, "dispose:"+d.label)
}

type modelCTestCloser struct {
	label string
	order *[]string
}

func (c *modelCTestCloser) Close() error {
	*c.order = append(*c.order, "close:"+c.label)
	return nil
}

type embeddedWidgetState struct {
	Count  State[int]
	Input  Ref
	Scroll ScrollState
}

func TestZeroValueEmbeddablePrimitivesAndUseT(t *testing.T) {
	show := NewState(true)
	var disposeOrder []string
	var stPtr *embeddedWidgetState
	var standaloneRef *Ref
	var seenCount int

	surf := rt.NewSurface(nil, 300, 200, 1)
	v := newView(surf, func(c *Ctx) {
		if show.Get(c) {
			Scope(c, func(sc *Ctx) {
				stPtr = Use(sc, func(s *embeddedWidgetState) {
					s.Count.Set(7)
				})
				standaloneRef = Use[Ref](sc)
				Use(sc, func(d *modelCTestDisposer) { d.label = "first"; d.order = &disposeOrder })
				Use(sc, func(cl *modelCTestCloser) { cl.label = "second"; cl.order = &disposeOrder })
				Use(sc, func(d *modelCTestDisposer) { d.label = "third"; d.order = &disposeOrder })

				seenCount = stPtr.Count.Get(sc)
				Col(sc).Size(Px(200), Px(100)).Scroll(ScrollOpts{State: &stPtr.Scroll, Axes: ScrollVertical}).Body(func() {
					Box(sc).Ref(&stPtr.Input).Size(Px(150), Px(40)).Focusable()
					Box(sc).Size(Px(150), Px(300))
				})
			})
		}
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	if seenCount != 7 || stPtr.Count.Peek() != 7 {
		t.Fatalf("embedded State[int] = (%d, peek=%d), want 7", seenCount, stPtr.Count.Peek())
	}
	// standaloneRef was never passed to Handle.Ref, yet Use[Ref](sc) auto-bound its View via bindView.
	if standaloneRef.v.Load() != v {
		t.Fatalf("Use[Ref](c) did not auto-bind *View")
	}

	// Mutating embedded State[int] triggers reactive rebuild.
	stPtr.Count.Set(42)
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	if seenCount != 42 {
		t.Fatalf("embedded State[int] reactive update = %d, want 42", seenCount)
	}

	// Embedded Ref & ScrollState work at zero value.
	stPtr.Input.Focus()
	stPtr.Scroll.ScrollTo(0, 60)
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 3: %v", err)
	}
	if !stPtr.Input.IsFocused(nil) {
		t.Fatal("embedded Ref.Focus() did not focus input")
	}
	if _, offY := stPtr.Scroll.Offset(); offY < 55 {
		t.Fatalf("embedded ScrollState.ScrollTo(0, 60) offsetY = %v, want ~60", offY)
	}

	// Unmounting scope runs disposers strictly in LIFO order.
	show.Set(false)
	if _, err := v.stepFrame(16*time.Millisecond, 64*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 4: %v", err)
	}
	wantOrder := []string{"dispose:third", "close:second", "dispose:first"}
	if len(disposeOrder) != len(wantOrder) {
		t.Fatalf("LIFO disposeOrder = %v, want %v", disposeOrder, wantOrder)
	}
	for i := range wantOrder {
		if disposeOrder[i] != wantOrder[i] {
			t.Fatalf("LIFO disposeOrder[%d] = %q, want %q (full=%v)", i, disposeOrder[i], wantOrder[i], disposeOrder)
		}
	}
}

func TestForComparableAutoDiffAndZeroAlloc(t *testing.T) {
	type rowItem struct {
		ID    int
		Label string
		Score float32
	}

	items := NewState([]rowItem{
		{ID: 1, Label: "Alpha", Score: 1.0},
		{ID: 2, Label: "Beta", Score: 2.0},
		{ID: 3, Label: "Gamma", Score: 3.0},
	})
	parentTick := NewState(0)

	var rowBuilds [4]int
	var seenLabel [4]string

	keyFn := func(it rowItem) int { return it.ID }
	renderRow := func(ic *Ctx, it rowItem) {
		rowBuilds[it.ID]++
		seenLabel[it.ID] = it.Label
		Box(ic).Size(Fill, Px(24))
	}

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		_ = parentTick.Get(c)
		list := items.Get(c)
		Col(c).Fill().Body(func() {
			For(c, list, keyFn, renderRow)
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()
	if rowBuilds[1] != 1 || rowBuilds[2] != 1 || rowBuilds[3] != 1 {
		t.Fatalf("initial rowBuilds = %v, want [0 1 1 1]", rowBuilds)
	}

	// 1. Parent rebuild with unchanged items: 0 row rebuilds!
	parentTick.Set(1)
	v.rebuildFrame()
	if rowBuilds[1] != 1 || rowBuilds[2] != 1 || rowBuilds[3] != 1 {
		t.Fatalf("unchanged parent rebuild rebuilt rows: %v", rowBuilds)
	}

	// 2. Mutating row 2's value field (same key!) must auto-diff and rebuild ONLY row 2!
	items.Set([]rowItem{
		{ID: 1, Label: "Alpha", Score: 1.0},
		{ID: 2, Label: "Beta-Updated", Score: 2.5},
		{ID: 3, Label: "Gamma", Score: 3.0},
	})
	v.rebuildFrame()
	if rowBuilds[1] != 1 || rowBuilds[2] != 2 || rowBuilds[3] != 1 || seenLabel[2] != "Beta-Updated" {
		t.Fatalf("comparable item auto-diff failed: builds=%v label2=%q", rowBuilds, seenLabel[2])
	}

	// 3. Steady-state unchanged parent rebuild with comparable struct items has 0 allocs!
	var step int
	allocs := testing.AllocsPerRun(50, func() {
		step++
		parentTick.Set(step + 10)
		v.rebuildFrame()
	})
	if allocs != 0 {
		t.Fatalf("steady-state For comparable unchanged rebuild allocs = %v, want 0", allocs)
	}

	// 4. Non-comparable struct items (contains slice) rebuild safely on parent update instead of freezing.
	type nonCompItem struct {
		ID   int
		Tags []string
	}
	ncList := NewState([]nonCompItem{{ID: 1, Tags: []string{"a"}}})
	var ncBuilds int
	var seenTags1 []string
	vNC := newView(rt.NewSurface(nil, 200, 100, 1), func(c *Ctx) {
		Col(c).Fill().Body(func() {
			For(c, ncList.Get(c), func(it nonCompItem) int { return it.ID }, func(ic *Ctx, it nonCompItem) {
				ncBuilds++
				if it.ID == 1 {
					seenTags1 = it.Tags
				}
				Box(ic).Size(Fill, Px(20))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer vNC.Detach()
	vNC.rebuildFrame()
	ncList.Set([]nonCompItem{{ID: 1, Tags: []string{"a", "b"}}, {ID: 2, Tags: []string{"c"}}})
	vNC.rebuildFrame()
	if ncBuilds != 3 || len(seenTags1) != 2 || seenTags1[1] != "b" {
		t.Fatalf("non-comparable item builds = %d, tags1=%v, want 3 builds and [a b]", ncBuilds, seenTags1)
	}
}

func TestRefCommandsGoroutineSafe(t *testing.T) {
	var targetRef Ref
	var scroll ScrollState
	var drawCount atomic.Int32

	surf := rt.NewSurface(nil, 200, 100, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(200), Px(100)).Scroll(ScrollOpts{State: &scroll, Axes: ScrollVertical}).Body(func() {
			Box(c).Size(Px(150), Px(250))
			Box(c).Ref(&targetRef).Size(Px(150), Px(40)).Focusable().Draw(func(_ *Canvas, _ geom.RectF) {
				drawCount.Add(1)
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	drawsBefore := drawCount.Load()

	// Call Focus, ScrollIntoView, RequestDraw from a background goroutine.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		targetRef.Focus()
		targetRef.ScrollIntoView()
		targetRef.RequestDraw()
	}()
	wg.Wait()

	// Next UI frame drains posted commands cleanly.
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	if !targetRef.IsFocused(nil) {
		t.Fatal("off-thread Ref.Focus() did not take effect after frame drain")
	}
	if _, offY := scroll.Offset(); offY <= 0 {
		t.Fatalf("off-thread Ref.ScrollIntoView() did not scroll, offsetY=%v", offY)
	}
	if drawCount.Load() <= drawsBefore {
		t.Fatalf("off-thread Ref.RequestDraw() did not trigger draw (%d -> %d)", drawsBefore, drawCount.Load())
	}

	// Off-thread Blur clears focus cleanly.
	wg.Add(1)
	go func() {
		defer wg.Done()
		targetRef.Blur()
	}()
	wg.Wait()
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 3: %v", err)
	}
	if targetRef.IsFocused(nil) {
		t.Fatal("off-thread Ref.Blur() did not clear focus")
	}
}

func TestTargetedFocusReadsO1AndMountOrder(t *testing.T) {
	const n = 50
	refs := make([]Ref, n)
	var builds [n]int
	var groupRef Ref
	var groupBuilds int
	var groupWithin bool
	var nonSubBuilds int
	showFirst := NewState(true)

	surf := rt.NewSurface(nil, 400, 600, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Fill().Body(func() {
			// Scope reading IsFocused(nil) must NOT subscribe.
			Scope(c, func(sc *Ctx) {
				nonSubBuilds++
				_ = refs[3].IsFocused(nil)
				Box(sc).Size(Px(10), Px(10))
			})
			// Group reading FocusWithin(c) BEFORE Box(c).Ref(&groupRef) on mount frame 1.
			Scope(c, func(sc *Ctx) {
				groupBuilds++
				groupWithin = groupRef.FocusWithin(sc)
				Col(sc).Ref(&groupRef).Body(func() {
					if showFirst.Get(sc) {
						Scope(sc, func(ic *Ctx) {
							builds[0]++
							// Read IsFocused(ic) BEFORE h.Ref(&refs[0]) on mount!
							_ = refs[0].IsFocused(ic)
							Box(ic).Ref(&refs[0]).Size(Px(40), Px(10)).Focusable()
						})
					}
				})
			})
			for i := 1; i < n; i++ {
				idx := i
				Scope(c, func(sc *Ctx) {
					builds[idx]++
					_ = refs[idx].IsFocused(sc)
					Box(sc).Ref(&refs[idx]).Size(Px(40), Px(10)).Focusable()
				})
			}
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	// Focus control 3: ONLY control 3 rebuilds (O(1)), not all 50!
	refs[3].Focus()
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	if builds[3] != 2 {
		t.Fatalf("focused control 3 builds = %d, want 2", builds[3])
	}
	for i := 0; i < n; i++ {
		if i != 3 && builds[i] != 1 {
			t.Fatalf("unrelated control %d rebuilt on focus to 3 (builds=%d)", i, builds[i])
		}
	}
	if nonSubBuilds != 1 {
		t.Fatalf("IsFocused(nil) scope unexpectedly rebuilt (%d)", nonSubBuilds)
	}

	// Move focus from 3 -> 17: ONLY controls 3 and 17 rebuild!
	refs[17].Focus()
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 3: %v", err)
	}
	if builds[3] != 3 || builds[17] != 2 {
		t.Fatalf("focus 3->17: builds[3]=%d builds[17]=%d, want 3, 2", builds[3], builds[17])
	}
	for i := 0; i < n; i++ {
		if i != 3 && i != 17 && builds[i] != 1 {
			t.Fatalf("unrelated control %d rebuilt on focus 3->17 (builds=%d)", i, builds[i])
		}
	}

	// Focus control 0 (inside groupRef): control 0 AND groupRef (FocusWithin) rebuild!
	refs[0].Focus()
	if _, err := v.stepFrame(16*time.Millisecond, 64*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 4: %v", err)
	}
	if builds[0] != 2 || !groupWithin {
		t.Fatalf("focus inside groupRef: builds[0]=%d groupWithin=%v, want 2, true", builds[0], groupWithin)
	}

	// Unmounting focused control 0 clears focus and notifies groupRef FocusWithin -> false!
	showFirst.Set(false)
	if _, err := v.stepFrame(16*time.Millisecond, 80*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 5: %v", err)
	}
	if groupWithin {
		t.Fatalf("expected groupWithin=false after focused child unmounted")
	}
}

func TestHandleBindingsZeroAlloc(t *testing.T) {
	tick := NewState(0)
	spec := SpringSnappy()
	surf := rt.NewSurface(nil, 200, 200, 1)
	v := newView(surf, func(c *Ctx) {
		_ = tick.Get(c)
		f := Spring(c, 1, spec)
		h := Box(c).Size(Px(60), Px(40)).Border(Border{Width: 1, Color: Hex(0xffffff)})
		h.Bind().
			Opacity(f).
			Radius(f).
			BorderWidth(f).
			BorderOpacity(f).
			TranslateX(f).
			TranslateY(f).
			Scale(f).
			Rotate(f).
			Width(f).
			Height(f)
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	v.rebuildFrame()

	var step int
	allocs := testing.AllocsPerRun(50, func() {
		step++
		tick.Set(step)
		v.rebuildFrame()
	})
	if allocs != 0 {
		t.Fatalf("steady-state Handle.Bind() allocs = %v, want 0", allocs)
	}
}
