//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"sync"
	"unsafe"
)

const acquirePollTimeoutNS uint64 = 8_000_000

type vkAcquireReq struct {
	sc  vkSwapchainKHR
	sem vkSemaphore
	gen uint64
}

type swapchainAcquirer struct {
	dev                                             *Device
	mu                                              sync.Mutex
	cond                                            sync.Cond
	fetchCh                                         chan vkAcquireReq
	doneCh                                          chan struct{}
	gen                                             uint64
	fetching, hasResult, dirtySem, started, stopped bool
	imgIdx                                          uint32
	sem                                             vkSemaphore
	res                                             vkResult
	wake                                            func()
	acquireFn                                       func(sc vkSwapchainKHR, sem vkSemaphore, timeoutNS uint64) (uint32, vkResult)
}

func (f *swapchainAcquirer) lockInit() {
	f.mu.Lock()
	if f.cond.L == nil {
		f.cond.L = &f.mu
	}
}

func (f *swapchainAcquirer) acquire(sc vkSwapchainKHR, sem vkSemaphore, timeoutNS uint64) (uint32, vkResult) {
	if f.acquireFn != nil {
		return f.acquireFn(sc, sem, timeoutNS)
	}
	if f.dev == nil || f.dev.dev == 0 || sc == 0 || sem == 0 {
		return 0, vkErrorOutOfDateKHR
	}
	var imgIdx uint32
	return imgIdx, vkCall6(f.dev.dp.acquireNextImageKHR, f.dev.dev, uintptr(sc), uintptr(timeoutNS), uintptr(sem), 0, uintptr(unsafe.Pointer(&imgIdx)))
}

func (f *swapchainAcquirer) ready(sc vkSwapchainKHR, wake func()) bool {
	if sc == 0 {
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

func (f *swapchainAcquirer) start(sc vkSwapchainKHR, sem vkSemaphore) bool {
	if sc == 0 || sem == 0 {
		return false
	}
	f.lockInit()
	if f.stopped || f.fetching || f.hasResult {
		f.mu.Unlock()
		return false
	}
	if !f.started {
		f.started, f.fetchCh, f.doneCh = true, make(chan vkAcquireReq, 1), make(chan struct{})
		go f.run(f.fetchCh, f.doneCh)
	}
	f.fetching, f.sem = true, sem
	ch, req := f.fetchCh, vkAcquireReq{sc, sem, f.gen}
	f.mu.Unlock()
	ch <- req
	return true
}

func (f *swapchainAcquirer) run(ch <-chan vkAcquireReq, done chan<- struct{}) {
	defer close(done)
	for req := range ch {
		var imgIdx uint32
		var res vkResult
		stale := false
		for {
			imgIdx, res = f.acquire(req.sc, req.sem, acquirePollTimeoutNS)
			f.mu.Lock()
			if f.gen != req.gen || f.stopped {
				if res == vkSuccess || res == vkSuboptimalKHR {
					f.dirtySem = true
					f.sem = req.sem
				} else {
					f.sem = 0
				}
				stale = true
				break
			}
			if res != vkTimeout && res != vkNotReady {
				break
			}
			f.mu.Unlock()
		}
		if stale {
			f.fetching, f.wake = false, nil
			f.cond.Broadcast()
			f.mu.Unlock()
			continue
		}
		f.imgIdx, f.sem, f.res, f.hasResult, f.fetching = imgIdx, req.sem, res, true, false
		cb := f.wake
		f.wake = nil
		f.cond.Broadcast()
		f.mu.Unlock()
		if cb != nil {
			cb()
		}
	}
}

func (f *swapchainAcquirer) peek(sc vkSwapchainKHR) (uint32, bool) {
	if sc == 0 {
		return 0, false
	}
	f.lockInit()
	ok, imgIdx := !f.stopped && !f.fetching && f.hasResult && (f.res == vkSuccess || f.res == vkSuboptimalKHR), f.imgIdx
	f.mu.Unlock()
	return imgIdx, ok
}

func (f *swapchainAcquirer) waitIdleLocked() {
	f.wake = nil
	for f.fetching {
		f.cond.Wait()
	}
}

func (f *swapchainAcquirer) take(sc vkSwapchainKHR) (uint32, vkSemaphore, vkResult, bool) {
	f.lockInit()
	f.waitIdleLocked()
	if !f.hasResult || sc == 0 || f.stopped {
		f.mu.Unlock()
		return 0, 0, 0, false
	}
	imgIdx, sem, res := f.imgIdx, f.sem, f.res
	f.hasResult, f.imgIdx, f.sem, f.res = false, 0, 0, 0
	f.mu.Unlock()
	return imgIdx, sem, res, true
}

// invalidate cancels any in-flight or cached acquire and returns (discardedSem, true)
// iff an acquire completed with vkSuccess/vkSuboptimalKHR and left discardedSem signaled
// with an unpresented swapchain image.
func (f *swapchainAcquirer) invalidate() (vkSemaphore, bool) {
	f.lockInit()
	f.gen++
	f.waitIdleLocked()
	discarded := (f.hasResult && (f.res == vkSuccess || f.res == vkSuboptimalKHR)) || f.dirtySem
	var sem vkSemaphore
	if discarded {
		sem = f.sem
	}
	f.dirtySem, f.hasResult, f.imgIdx, f.sem, f.res = false, false, 0, 0, 0
	f.mu.Unlock()
	return sem, discarded
}

func (f *swapchainAcquirer) stop() {
	f.lockInit()
	f.gen++
	if f.stopped {
		done := f.doneCh
		f.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	f.stopped = true
	f.waitIdleLocked()
	f.hasResult, f.imgIdx, f.sem, f.res, f.dirtySem = false, 0, 0, 0, false
	var ch chan vkAcquireReq
	var done chan struct{}
	if f.started {
		ch, done = f.fetchCh, f.doneCh
	}
	f.mu.Unlock()
	if ch != nil {
		close(ch)
		<-done
	}
}
