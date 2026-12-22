package ui

import (
	"slices"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/rt"
)

func TestStateUpdateAtomicConcurrent(t *testing.T) {
	s := NewState(0)
	const goroutines = 16
	const iters = 500

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			for range iters {
				s.Update(func(n int) int { return n + 1 })
			}
		}()
	}
	wg.Wait()

	const want = goroutines * iters
	if got := s.Peek(); got != want {
		t.Fatalf("concurrent State.Update result = %d, want %d", got, want)
	}
	if s.gen != want {
		t.Fatalf("concurrent State.Update gen = %d, want %d", s.gen, want)
	}
}

func TestStateUpdateEqualityDedup(t *testing.T) {
	count := NewState(42)
	type pair struct {
		A int
		B string
	}
	meta := NewState(pair{A: 1, B: "ok"})

	var rootBuilds, countBuilds, siblingBuilds int
	surf := rt.NewSurface(nil, 200, 120, 1)
	v := newView(surf, func(c *Ctx) {
		rootBuilds++
		Col(c).Fill().Body(func() {
			Scope(c, func(sc *Ctx) {
				countBuilds++
				_ = count.Get(sc)
				_ = meta.Get(sc)
				Box(sc).Size(Px(20), Px(20))
			})
			Scope(c, func(sc *Ctx) {
				siblingBuilds++
				Box(sc).Size(Px(20), Px(20))
			})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if rootBuilds != 1 || countBuilds != 1 || siblingBuilds != 1 {
		t.Fatalf("initial builds = (root=%d, count=%d, sibling=%d), want (1, 1, 1)", rootBuilds, countBuilds, siblingBuilds)
	}

	genBeforeCount := count.gen
	genBeforeMeta := meta.gen

	// Returning an equal value must be a no-op: no gen bump, no dirty view, 0 rebuilds.
	count.Update(func(n int) int { return n })
	meta.Update(func(p pair) pair { return pair{A: p.A, B: p.B} })
	if count.gen != genBeforeCount || meta.gen != genBeforeMeta {
		t.Fatalf("no-op Update bumped gen: count=%d (want %d), meta=%d (want %d)", count.gen, genBeforeCount, meta.gen, genBeforeMeta)
	}
	if v.needsBuild.Load() {
		t.Fatal("no-op State.Update dirtied view")
	}
	v.buildDirty()
	if rootBuilds != 1 || countBuilds != 1 || siblingBuilds != 1 {
		t.Fatalf("no-op Update triggered rebuild: (root=%d, count=%d, sibling=%d), want (1, 1, 1)", rootBuilds, countBuilds, siblingBuilds)
	}

	// Returning a different value must update s.val, bump gen, and rebuild only the subscribed scope.
	count.Update(func(n int) int { return n + 1 })
	if got := count.Peek(); got != 43 {
		t.Fatalf("count = %d, want 43", got)
	}
	if count.gen != genBeforeCount+1 {
		t.Fatalf("count.gen = %d, want %d", count.gen, genBeforeCount+1)
	}
	if !v.needsBuild.Load() {
		t.Fatal("changed State.Update did not dirty view")
	}
	v.buildDirty()
	if rootBuilds != 1 || countBuilds != 2 || siblingBuilds != 1 {
		t.Fatalf("changed Update builds = (root=%d, count=%d, sibling=%d), want (1, 2, 1)", rootBuilds, countBuilds, siblingBuilds)
	}
}

func TestStateUpdateNonComparableSlice(t *testing.T) {
	items := NewState([]int{1, 2})
	var scopeBuilds int
	var seen []int

	surf := rt.NewSurface(nil, 200, 120, 1)
	v := newView(surf, func(c *Ctx) {
		Scope(c, func(sc *Ctx) {
			scopeBuilds++
			seen = slices.Clone(items.Get(sc))
			Box(sc).Size(Px(20), Px(20))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	if scopeBuilds != 1 || !slices.Equal(seen, []int{1, 2}) {
		t.Fatalf("initial builds=%d seen=%v", scopeBuilds, seen)
	}

	items.Update(func(cur []int) []int {
		return append(slices.Clone(cur), 3)
	})
	if !slices.Equal(items.Peek(), []int{1, 2, 3}) {
		t.Fatalf("items = %v, want [1 2 3]", items.Peek())
	}
	if !v.needsBuild.Load() {
		t.Fatal("slice State.Update did not dirty view")
	}
	v.buildDirty()
	if scopeBuilds != 2 || !slices.Equal(seen, []int{1, 2, 3}) {
		t.Fatalf("after slice Update: builds=%d seen=%v", scopeBuilds, seen)
	}
}

func TestStateUpdateNilSafety(t *testing.T) {
	var nilState *State[int]
	nilState.Update(func(n int) int { return n + 1 })
	nilState.Update(nil)

	s := NewState(7)
	genBefore := s.gen
	s.Update(nil)
	if got := s.Peek(); got != 7 {
		t.Fatalf("value after Update(nil) = %d, want 7", got)
	}
	if s.gen != genBefore {
		t.Fatalf("gen after Update(nil) = %d, want %d", s.gen, genBefore)
	}
}

func TestStateUpdatePanicUnlocks(t *testing.T) {
	s := NewState(10)
	var scopeBuilds int

	surf := rt.NewSurface(nil, 200, 120, 1)
	v := newView(surf, func(c *Ctx) {
		Scope(c, func(sc *Ctx) {
			scopeBuilds++
			_ = s.Get(sc)
			Box(sc).Size(Px(20), Px(20))
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()

	v.rebuildFrame()
	genBefore := s.gen

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		s.Update(func(n int) int {
			panic("boom")
		})
	}()
	if recovered != "boom" {
		t.Fatalf("recovered panic = %v, want %q", recovered, "boom")
	}

	// Lock must be released, state value/gen untouched, and no dirty wakeup queued.
	if got := s.Peek(); got != 10 {
		t.Fatalf("value after panic = %d, want 10", got)
	}
	if s.gen != genBefore {
		t.Fatalf("gen after panic = %d, want %d", s.gen, genBefore)
	}
	if v.needsBuild.Load() {
		t.Fatal("panicking State.Update dirtied view")
	}
	if scopeBuilds != 1 {
		t.Fatalf("scopeBuilds after panic = %d, want 1", scopeBuilds)
	}

	// Subsequent Update and Set must succeed without deadlocking.
	s.Update(func(n int) int { return n + 5 })
	if got := s.Peek(); got != 15 {
		t.Fatalf("value after recovery Update = %d, want 15", got)
	}
	s.Set(20)
	if got := s.Peek(); got != 20 {
		t.Fatalf("value after recovery Set = %d, want 20", got)
	}
}

func TestStateUpdateZeroAllocs(t *testing.T) {
	s := NewState(0)
	noopAllocs := testing.AllocsPerRun(200, func() {
		s.Update(func(n int) int { return n })
	})
	if noopAllocs != 0 {
		t.Fatalf("State[int].Update(no-op) allocs = %v, want 0", noopAllocs)
	}
	changedAllocs := testing.AllocsPerRun(200, func() {
		s.Update(func(n int) int { return n + 1 })
	})
	if changedAllocs != 0 {
		t.Fatalf("State[int].Update(changed) allocs = %v, want 0", changedAllocs)
	}
}

func BenchmarkStateUpdateNoop(b *testing.B) {
	s := NewState(42)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s.Update(func(n int) int { return n })
	}
}

func BenchmarkStateUpdateChanged(b *testing.B) {
	s := NewState(0)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s.Update(func(n int) int { return n + 1 })
	}
}
