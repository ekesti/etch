package ui

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
)

// AsyncOpts configures UseAsync behavior.
type AsyncOpts struct {
	// Debounce delays invoking fn after key changes or Reload. If key changes
	// again or the scope unmounts before Debounce elapses, the pending timer is
	// canceled without invoking fn. Negative values are treated as zero.
	Debounce time.Duration
	// KeepPreviousData retains the previous Data and Ready state while a new key
	// or Reload is loading (or if it errors) instead of clearing Data back to
	// the zero value.
	KeepPreviousData bool
}

// AsyncResult is the reactive snapshot returned by UseAsync on each build pass.
type AsyncResult[T any] struct {
	Data    T
	Err     error
	Loading bool
	Ready   bool
	// Reload cancels any in-flight work for this slot and re-runs fn with the
	// current key. Safe to call from any goroutine or UI event handler.
	Reload func()
}

type asyncTaskKey[K comparable] struct {
	key       K
	reloadGen uint64
}

func (k asyncTaskKey[K]) String() string {
	if k.reloadGen == 0 {
		return fmt.Sprint(k.key)
	}
	return fmt.Sprintf("%v#%d", k.key, k.reloadGen)
}

type asyncSnapshot[T any] struct {
	data    T
	err     error
	loading bool
	ready   bool
	seq     uint64
}

type asyncSlot[K comparable, T any] struct {
	task          taskSlot[asyncTaskKey[K]]
	state         State[asyncSnapshot[T]]
	reloadGen     State[uint64]
	reloadCounter atomic.Uint64
	seq           atomic.Uint64
	reloadFn      func()
}

func initAsyncSlot[K comparable, T any](s *asyncSlot[K, T]) {
	s.reloadFn = func() {
		s.reloadGen.Set(s.reloadCounter.Add(1))
	}
}

func (s *asyncSlot[K, T]) Dispose() {
	s.seq.Add(1)
	s.task.Dispose()
}

func noopReload() {}

// UseAsync runs an asynchronous fetch or compute function fn bound to the active
// UI scope and comparable key, returning a reactive Data/Err/Loading/Ready snapshot.
//
// Built on the same scope-bound task lifecycle as ui.Task, UseAsync automatically:
//   - cancels the previous in-flight context whenever key changes, Reload() is
//     called, fn becomes nil, or the scope unmounts / Root detaches;
//   - guards against stale out-of-order completions using a monotonic sequence
//     token so a slow earlier request never overwrites a newer key's data;
//   - applies optional Debounce and KeepPreviousData semantics;
//   - wakes only the subscribing scope with one atomic snapshot update on settle;
//   - integrates with Root.ActiveTasks() and Root.WaitTasks() for deterministic tests.
//
// Never retain *Ctx inside fn; pass all inputs via closure values or key.
func UseAsync[K comparable, T any](
	c *Ctx,
	key K,
	fn func(ctx context.Context) (T, error),
	opts ...AsyncOpts,
) AsyncResult[T] {
	if c == nil || c.v == nil || c.curScope == 0 {
		return AsyncResult[T]{Reload: noopReload}
	}
	var o AsyncOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Debounce < 0 {
		o.Debounce = 0
	}

	slot := Use(c, initAsyncSlot[K, T])
	// Subscribe the active scope to both Reload() and async completion BEFORE
	// launching any goroutine so fast completions can never race ahead of
	// scope attachment.
	rgen := slot.reloadGen.Get(c)
	snap := slot.state.Get(c)

	if fn == nil {
		if slot.task.started || snap.loading || (!o.KeepPreviousData && (snap.ready || snap.err != nil)) {
			seq := slot.seq.Add(1)
			slot.task.cancelActive("disabled")
			slot.state.mu.Lock()
			prev := slot.state.val
			next := asyncSnapshot[T]{seq: seq}
			if o.KeepPreviousData && prev.ready {
				next.data = prev.data
				next.ready = true
			}
			slot.state.val = next
			slot.state.gen++
			slot.state.mu.Unlock()
			snap = next
		}
		return AsyncResult[T]{
			Data:    snap.data,
			Err:     snap.err,
			Loading: snap.loading,
			Ready:   snap.ready,
			Reload:  slot.reloadFn,
		}
	}

	tk := asyncTaskKey[K]{key: key, reloadGen: rgen}
	if !slot.task.started || slot.task.key != tk {
		seq := slot.seq.Add(1)
		canLaunch := !c.v.detached.Load() && !c.v.opts.DisableTasks
		if canLaunch {
			slot.state.mu.Lock()
			prev := slot.state.val
			next := asyncSnapshot[T]{
				loading: true,
				seq:     seq,
			}
			if o.KeepPreviousData && prev.ready {
				next.data = prev.data
				next.ready = true
			}
			slot.state.val = next
			slot.state.gen++
			slot.state.mu.Unlock()
		}

		debounce := o.Debounce
		keepPrev := o.KeepPreviousData
		launched := slot.task.sync(c, tk, func(ctx context.Context) {
			if debounce > 0 {
				timer := time.NewTimer(debounce)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			data, err := fn(ctx)
			if ctx.Err() != nil || slot.seq.Load() != seq {
				return
			}
			slot.state.mu.Lock()
			if ctx.Err() != nil || slot.seq.Load() != seq {
				slot.state.mu.Unlock()
				return
			}
			prev := slot.state.val
			next := asyncSnapshot[T]{
				loading: false,
				seq:     seq,
			}
			if err != nil {
				next.err = err
				if keepPrev && prev.ready {
					next.data = prev.data
					next.ready = true
				}
			} else {
				next.data = data
				next.ready = true
			}
			slot.state.val = next
			slot.state.gen++
			slot.state.notifyLocked()
		})
		if canLaunch && !launched {
			slot.state.mu.Lock()
			if slot.state.val.seq == seq {
				slot.state.val.loading = false
				slot.state.gen++
			}
			slot.state.mu.Unlock()
		}
		snap = slot.state.Peek()
	}

	return AsyncResult[T]{
		Data:    snap.data,
		Err:     snap.err,
		Loading: snap.loading,
		Ready:   snap.ready,
		Reload:  slot.reloadFn,
	}
}
