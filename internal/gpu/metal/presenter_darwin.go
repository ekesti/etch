//go:build darwin

package metal

import (
	"runtime"
	"sync"
)

const qosUserInteractive = 0x21

type (
	fetchReq struct {
		layer id
		gen   uint64
	}
	drawableFetcher struct {
		mu                         sync.Mutex
		cond                       sync.Cond
		fetchCh                    chan fetchReq
		doneCh                     chan struct{}
		drawable                   id
		gen                        uint64
		fetching, started, stopped bool
		wake                       func()
		nextFn                     func(id) id
		releaseFn                  func(id)
	}
)

func (f *drawableFetcher) lockInit() {
	f.mu.Lock()
	if f.cond.L == nil {
		f.cond.L = &f.mu
	}
}
func (f *drawableFetcher) fetchRetained(layer id) id {
	if f.nextFn != nil {
		return f.nextFn(layer)
	}
	runtime.LockOSThread()
	pool := poolPush()
	d := msg0(layer, selNextDrawable)
	if d != 0 {
		msg0(d, selRetain)
	}
	poolPop(pool)
	runtime.UnlockOSThread()
	return d
}
func (f *drawableFetcher) releaseDrawable(d id) {
	if d != 0 && f.releaseFn != nil {
		f.releaseFn(d)
	} else {
		releaseObj(d)
	}
}
func (f *drawableFetcher) ready(layer id, wake func()) bool {
	if layer == 0 {
		return true
	}
	f.lockInit()
	defer f.mu.Unlock()
	if f.stopped || !f.fetching {
		f.wake = nil
		return true
	}
	if wake != nil {
		f.wake = wake
	}
	return false
}
func (f *drawableFetcher) start(layer id) {
	if layer == 0 {
		return
	}
	f.lockInit()
	if f.stopped || f.fetching || f.drawable != 0 {
		f.mu.Unlock()
		return
	}
	if !f.started {
		f.started, f.fetchCh, f.doneCh = true, make(chan fetchReq, 1), make(chan struct{})
		go f.run(f.fetchCh, f.doneCh)
	}
	f.fetching = true
	// Keep f.mu held across the cap-1 send so stop() cannot close fetchCh concurrently (METAL-10).
	// Deadlock-free because start() only sends when !f.fetching, so fetchCh is guaranteed empty.
	f.fetchCh <- fetchReq{layer, f.gen}
	f.mu.Unlock()
}
func (f *drawableFetcher) run(ch <-chan fetchReq, done chan<- struct{}) {
	runtime.LockOSThread()
	defer func() { close(done); runtime.UnlockOSThread() }()
	pthreadSetQoS(qosUserInteractive, 0)
	for req := range ch {
		d := f.fetchRetained(req.layer)
		f.lockInit()
		if f.gen != req.gen || f.stopped {
			// Fire any wake callback registered AFTER discardAsync() while fetching
			// was still in flight (discardAsync cleared pre-discard wakes; METAL-10).
			var cb func()
			if !f.stopped {
				cb = f.wake
			}
			f.fetching, f.wake = false, nil
			f.cond.Broadcast()
			f.mu.Unlock()
			f.releaseDrawable(d)
			if cb != nil {
				cb()
			}
			continue
		}
		cb := f.wake
		f.drawable, f.fetching, f.wake = d, false, nil
		f.cond.Broadcast()
		f.mu.Unlock()
		if cb != nil {
			cb()
		}
	}
}
func (f *drawableFetcher) acquire(layer id) id {
	if layer == 0 {
		return 0
	}
	f.lockInit()
	if f.stopped || f.fetching {
		f.mu.Unlock()
		return 0
	}
	if f.drawable != 0 {
		d := f.drawable
		f.mu.Unlock()
		return d
	}
	gen := f.gen
	f.mu.Unlock()
	d := f.fetchRetained(layer)
	if d == 0 {
		return 0
	}
	f.lockInit()
	if f.stopped || f.fetching || f.drawable != 0 || f.gen != gen {
		existing := f.drawable
		f.mu.Unlock()
		f.releaseDrawable(d)
		return existing
	}
	f.drawable = d
	f.mu.Unlock()
	return d
}
func (f *drawableFetcher) peekOrAcquireTexture(layer id) (tex id, fetching bool) {
	if layer == 0 {
		return 0, false
	}
	if f.acquire(layer) == 0 {
		f.lockInit()
		fetching = !f.stopped && f.fetching
		f.mu.Unlock()
		return 0, fetching
	}
	f.lockInit()
	defer f.mu.Unlock()
	if f.stopped || f.fetching {
		return 0, !f.stopped && f.fetching
	}
	if f.drawable == 0 {
		return 0, false
	}
	return msg0(f.drawable, selTexture), false
}
func (f *drawableFetcher) peekTexture(layer id) id {
	if layer == 0 {
		return 0
	}
	f.lockInit()
	defer f.mu.Unlock()
	if f.stopped || f.fetching || f.drawable == 0 {
		return 0
	}
	return msg0(f.drawable, selTexture)
}
func (f *drawableFetcher) take(layer id) id {
	f.lockInit()
	f.wake = nil
	for f.fetching {
		f.cond.Wait()
	}
	d, stopped := f.drawable, f.stopped
	f.drawable = 0
	f.mu.Unlock()
	if d != 0 || layer == 0 || stopped {
		return d
	}
	return f.fetchRetained(layer)
}
func (f *drawableFetcher) drain() { f.releaseDrawable(f.take(0)) }
func (f *drawableFetcher) discardAsync() {
	f.lockInit()
	f.gen++
	d := f.drawable
	f.drawable, f.wake = 0, nil
	f.cond.Broadcast()
	f.mu.Unlock()
	f.releaseDrawable(d)
}
func (f *drawableFetcher) stop() {
	f.lockInit()
	if f.stopped {
		done := f.doneCh
		f.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	f.stopped = true
	f.wake = nil
	for f.fetching {
		f.cond.Wait()
	}
	d := f.drawable
	f.drawable = 0
	ch, done, started := f.fetchCh, f.doneCh, f.started
	f.mu.Unlock()
	f.releaseDrawable(d)
	if started && ch != nil {
		close(ch)
		<-done
	}
}
