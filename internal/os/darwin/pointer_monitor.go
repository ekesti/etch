//go:build darwin && !ios

package darwin

import "github.com/ebitengine/purego/objc"

const (
	nsEventMaskLeftMouseUp  uint64 = 1 << 2
	nsEventMaskRightMouseUp uint64 = 1 << 4
	nsEventMaskMouseMoved   uint64 = 1 << 5
	nsEventMaskOtherMouseUp uint64 = 1 << 26
)

// pointerMonitor manages the shared global + local NSEvent monitor pair used
// to observe pointer events across the desktop while active. Monitors are
// installed only while mask != 0 because a global move monitor wakes the app
// on every pointer movement over other applications.
type pointerMonitor struct {
	global, local           id
	mask                    uint64
	onEvent                 func()
	globalBlock, localBlock objc.Block
	blocksMade              bool
}

var (
	thePointerMonitor  pointerMonitor
	pointerMonitorStop func()
)

func pointerMonitorTransition(curMask, wantMask uint64) (remove, install bool) {
	if curMask == wantMask {
		return false, false
	}
	return curMask != 0, wantMask != 0
}

func (m *pointerMonitor) sync(wantMask uint64, onEvent func()) {
	m.onEvent = onEvent
	remove, install := pointerMonitorTransition(m.mask, wantMask)
	if !remove && !install {
		return
	}
	if remove {
		m.remove()
	}
	if !install {
		m.onEvent = nil
		return
	}
	if !m.blocksMade {
		m.blocksMade = true
		m.globalBlock = newBlock(func(_ objc.Block, _ id) {
			if m.onEvent != nil {
				m.onEvent()
			}
		})
		m.localBlock = newBlock(func(_ objc.Block, ev id) id {
			if m.onEvent != nil {
				m.onEvent()
			}
			return ev
		})
	}
	m.global = retain(send(class("NSEvent"), "addGlobalMonitorForEventsMatchingMask:handler:", uintptr(wantMask), uintptr(m.globalBlock)))
	m.local = retain(send(class("NSEvent"), "addLocalMonitorForEventsMatchingMask:handler:", uintptr(wantMask), uintptr(m.localBlock)))
	m.mask = wantMask
	pointerMonitorStop = m.remove
}

func (m *pointerMonitor) remove() {
	if m.mask == 0 {
		return
	}
	if m.global != 0 {
		send(class("NSEvent"), "removeMonitor:", uintptr(m.global))
		release(m.global)
		m.global = 0
	}
	if m.local != 0 {
		send(class("NSEvent"), "removeMonitor:", uintptr(m.local))
		release(m.local)
		m.local = 0
	}
	m.mask = 0
	m.onEvent = nil
}
