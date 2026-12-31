//go:build windows

package windows

import (
	"errors"
	"sync"
	"sync/atomic"
	"syscall"

	"ekesti.dev/etch/internal/os/driver"
)

const whMouseLL = 14

type msllHookStruct struct {
	pt          point
	mouseData   uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

var (
	cursorHookOnce    sync.Once
	cursorHookCB      uintptr
	cursorHookHwnd    atomic.Uintptr
	cursorHookPending atomic.Bool
	cursorHookX       atomic.Int32
	cursorHookY       atomic.Int32
	cursorMonitorStop func(*Backend)
)

func cursorHookCallback() uintptr {
	cursorHookOnce.Do(func() {
		cursorHookCB = syscall.NewCallback(func(code int, wp, lp uintptr) uintptr {
			if code >= 0 && wp == wmMouseMove && lp != 0 {
				pt := (*msllHookStruct)(native(lp)).pt
				cursorHookX.Store(pt.X)
				cursorHookY.Store(pt.Y)
				if hwnd := cursorHookHwnd.Load(); hwnd != 0 && cursorHookPending.CompareAndSwap(false, true) {
					postMessage(hwnd, wmAppCursorMoved, 0, 0)
				}
			}
			r, _, _ := procCallNextHookEx.Call(0, uintptr(code), wp, lp)
			return r
		})
	})
	return cursorHookCB
}

func (s screen) StartCursorMonitor(onMove func(driver.Point)) error {
	b := s.b
	if b == nil || b.exiting {
		return errors.New("etch: cursor monitor unavailable")
	}
	b.cursorMoveFn = onMove
	b.hasLastCursor = false
	if b.cursorHook != 0 {
		return nil
	}
	cursorHookHwnd.Store(b.appHwnd.Load())
	cursorHookPending.Store(false)
	h, _, _ := procSetWindowsHookExW.Call(whMouseLL, cursorHookCallback(), 0, 0)
	if h == 0 {
		b.cursorMoveFn = nil
		cursorHookHwnd.Store(0)
		return errors.New("etch: SetWindowsHookExW(WH_MOUSE_LL) failed")
	}
	b.cursorHook = h
	cursorMonitorStop = (*Backend).stopCursorMonitor
	return nil
}

func (s screen) StopCursorMonitor() {
	if s.b != nil {
		s.b.stopCursorMonitor()
	}
}

func (b *Backend) stopCursorMonitor() {
	b.cursorMoveFn = nil
	b.hasLastCursor = false
	cursorHookHwnd.Store(0)
	cursorHookPending.Store(false)
	if b.cursorHook != 0 {
		procUnhookWindowsHookEx.Call(b.cursorHook)
		b.cursorHook = 0
	}
}

func (b *Backend) dispatchCursorMoved() {
	cursorHookPending.Store(false)
	if b.cursorMoveFn == nil || b.exiting {
		return
	}
	pt := screenSpace().pointToDIP(int(cursorHookX.Load()), int(cursorHookY.Load()))
	if !b.hasLastCursor || pt != b.lastCursor {
		b.lastCursor = pt
		b.hasLastCursor = true
		b.cursorMoveFn(pt)
	}
}
