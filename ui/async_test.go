package ui

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newAsyncTestRoot(t *testing.T, fn func(*Ctx), opts ...RootOpts) (*Root, func()) {
	t.Helper()
	var o RootOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	v := newHeadlessView(nil, 240, 120, 1, fn, o)
	t.Cleanup(v.Detach)
	var now time.Duration
	step := func() {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	return v, step
}

func TestUseAsyncInitialLoadNonComparableSliceAndReload(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var last AsyncResult[[]string]
	release := make(chan struct{})

	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		last = UseAsync(c, "docs", func(ctx context.Context) ([]string, error) {
			n := calls.Add(1)
			if n == 1 {
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return []string{"alpha", "beta"}, nil
		})
		Box(c).Fill()
	})

	step()
	if !last.Loading || last.Ready || last.Err != nil || len(last.Data) != 0 {
		t.Fatalf("during initial load got %+v, want Loading=true Ready=false", last)
	}
	if v.ActiveTasks() != 1 {
		t.Fatalf("ActiveTasks = %d, want 1", v.ActiveTasks())
	}

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks: %v", err)
	}
	step()

	if last.Loading || !last.Ready || last.Err != nil {
		t.Fatalf("after settle got %+v, want Ready=true Loading=false", last)
	}
	if !slices.Equal(last.Data, []string{"alpha", "beta"}) {
		t.Fatalf("Data = %v, want [alpha beta]", last.Data)
	}

	// Reload triggers a fresh execution even though key is unchanged.
	last.Reload()
	step()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks after Reload: %v", err)
	}
	step()
	if calls.Load() != 2 {
		t.Fatalf("calls after Reload = %d, want 2", calls.Load())
	}
	if last.Loading || !last.Ready || !slices.Equal(last.Data, []string{"alpha", "beta"}) {
		t.Fatalf("after Reload settle got %+v", last)
	}
}

func TestUseAsyncKeyChangeCancelsPreviousAndIgnoresStaleCompletion(t *testing.T) {
	t.Parallel()
	keyState := NewState("old")
	var last AsyncResult[string]

	oldStarted := make(chan struct{})
	oldCanceled := make(chan struct{})
	allowOldReturn := make(chan struct{})

	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		k := keyState.Get(c)
		last = UseAsync(c, k, func(ctx context.Context) (string, error) {
			if k == "old" {
				close(oldStarted)
				<-ctx.Done()
				close(oldCanceled)
				<-allowOldReturn
				// Deliberately return non-error stale data ignoring ctx.Err() to verify
				// UseAsync's sequence + ctx guard drops stale results.
				return "STALE-OLD", nil
			}
			return "FRESH-NEW", nil
		})
		Box(c).Fill()
	})

	step()
	<-oldStarted

	keyState.Set("new")
	step()
	<-oldCanceled

	// Wait briefly for "new" to settle while "old" is still blocked.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		step()
		if last.Ready && !last.Loading {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if last.Data != "FRESH-NEW" || !last.Ready || last.Loading {
		t.Fatalf("after new key settled got %+v, want FRESH-NEW", last)
	}

	// Now let the canceled stale goroutine return its value; it must NOT overwrite FRESH-NEW.
	close(allowOldReturn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks: %v", err)
	}
	step()
	if last.Data != "FRESH-NEW" || !last.Ready || last.Loading {
		t.Fatalf("stale completion overwrote state: got %+v, want FRESH-NEW", last)
	}
}

func TestUseAsyncDebounceCancelsIntermediateKeys(t *testing.T) {
	t.Parallel()
	query := NewState("a")
	var mu sync.Mutex
	var executed []string
	var last AsyncResult[string]

	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		q := query.Get(c)
		last = UseAsync(c, q, func(ctx context.Context) (string, error) {
			mu.Lock()
			executed = append(executed, q)
			mu.Unlock()
			return "res:" + q, nil
		}, AsyncOpts{Debounce: 35 * time.Millisecond})
		Box(c).Fill()
	})

	step()
	time.Sleep(5 * time.Millisecond)
	query.Set("ab")
	step()
	time.Sleep(5 * time.Millisecond)
	query.Set("abc")
	step()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks: %v", err)
	}
	step()

	mu.Lock()
	gotExec := append([]string(nil), executed...)
	mu.Unlock()

	if !slices.Equal(gotExec, []string{"abc"}) {
		t.Fatalf("debounced executions = %v, want only [abc]", gotExec)
	}
	if last.Data != "res:abc" || !last.Ready || last.Loading {
		t.Fatalf("final result = %+v, want res:abc Ready=true", last)
	}
}

func TestUseAsyncKeepPreviousDataAndErrorRecovery(t *testing.T) {
	t.Parallel()
	keyState := NewState("first")
	failNext := atomic.Bool{}
	gate := make(chan struct{})
	var last AsyncResult[string]
	boom := errors.New("network offline")

	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		k := keyState.Get(c)
		last = UseAsync(c, k, func(ctx context.Context) (string, error) {
			if k == "second" {
				select {
				case <-gate:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				if failNext.Load() {
					return "", boom
				}
			}
			return "val:" + k, nil
		}, AsyncOpts{KeepPreviousData: true})
		Box(c).Fill()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	step()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks first: %v", err)
	}
	step()
	if last.Data != "val:first" || !last.Ready || last.Loading {
		t.Fatalf("first settled = %+v", last)
	}

	// Switch to "second" while gated and failing: KeepPreviousData retains "val:first" while loading and on error.
	failNext.Store(true)
	keyState.Set("second")
	step()
	if !last.Loading || !last.Ready || last.Data != "val:first" || last.Err != nil {
		t.Fatalf("during KeepPreviousData load got %+v, want Data=val:first Loading=true Ready=true", last)
	}

	close(gate)
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks second error: %v", err)
	}
	step()
	if last.Loading || !last.Ready || last.Data != "val:first" || !errors.Is(last.Err, boom) {
		t.Fatalf("after error with KeepPreviousData got %+v, want Err=boom Data=val:first Ready=true", last)
	}

	// Now succeed on Reload().
	failNext.Store(false)
	last.Reload()
	step()
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks reload: %v", err)
	}
	step()
	if last.Loading || !last.Ready || last.Err != nil || last.Data != "val:second" {
		t.Fatalf("after reload recovery got %+v, want Data=val:second Err=nil", last)
	}
}

func TestUseAsyncNilFnAndUnmountCancellation(t *testing.T) {
	t.Parallel()
	mounted := NewState(true)
	enabled := NewState(true)
	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)
	var last AsyncResult[int]

	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		if mounted.Get(c) {
			Scope(c, func(c *Ctx) {
				var fn func(context.Context) (int, error)
				if enabled.Get(c) {
					fn = func(ctx context.Context) (int, error) {
						started <- struct{}{}
						<-ctx.Done()
						canceled <- struct{}{}
						return 0, ctx.Err()
					}
				}
				last = UseAsync(c, 1, fn)
				Box(c).Fill()
			})
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	step()
	<-started
	if !last.Loading {
		t.Fatalf("expected Loading=true while running")
	}

	// Switching fn to nil cancels in-flight work and clears Loading.
	enabled.Set(false)
	step()
	<-canceled
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks after fn=nil: %v", err)
	}
	if last.Loading {
		t.Fatalf("expected Loading=false after fn=nil, got %+v", last)
	}

	// Re-enabling starts fresh task, then unmounting scope cancels it cleanly.
	enabled.Set(true)
	step()
	<-started
	mounted.Set(false)
	step()
	<-canceled
	if err := v.WaitTasks(ctx); err != nil {
		t.Fatalf("WaitTasks after unmount: %v", err)
	}
}

func TestUseAsyncDisableTasksDoesNotStickLoading(t *testing.T) {
	t.Parallel()
	var last AsyncResult[int]
	v, step := newAsyncTestRoot(t, func(c *Ctx) {
		last = UseAsync(c, "k", func(ctx context.Context) (int, error) {
			return 42, nil
		})
		Box(c).Fill()
	}, RootOpts{DisableTasks: true})

	step()
	if last.Loading || last.Ready || last.Err != nil || last.Data != 0 {
		t.Fatalf("DisableTasks should not stick Loading=true, got %+v", last)
	}
	if v.ActiveTasks() != 0 {
		t.Fatalf("ActiveTasks = %d, want 0", v.ActiveTasks())
	}
}
