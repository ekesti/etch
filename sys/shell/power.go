package shell

import (
	"sync"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// PowerModule reports power and session changes and keeps the computer awake.
type PowerModule struct {
	mu       sync.Mutex
	watching bool

	onSuspend, onResume, onLockScreen, onUnlockScreen host.Listeners[func()]
}

// Power reports power and session changes and keeps the computer awake.
var Power = &PowerModule{}

// OnSuspend is called when the system is about to sleep.
func (p *PowerModule) OnSuspend(fn func()) (off func()) { return p.add(&p.onSuspend, fn) }

// OnResume is called when the system woke up.
func (p *PowerModule) OnResume(fn func()) (off func()) { return p.add(&p.onResume, fn) }

// OnLockScreen is called when the screen locks.
func (p *PowerModule) OnLockScreen(fn func()) (off func()) { return p.add(&p.onLockScreen, fn) }

// OnUnlockScreen is called when the screen unlocks.
func (p *PowerModule) OnUnlockScreen(fn func()) (off func()) { return p.add(&p.onUnlockScreen, fn) }

func (p *PowerModule) add(l *host.Listeners[func()], fn func()) func() {
	off := l.Add(fn, false)
	p.mu.Lock()
	start := !p.watching
	p.watching = true
	p.mu.Unlock()
	if start {
		host.WhenReady(func() { host.Backend().Power().Watch() })
	}
	return off
}

func (p *PowerModule) event(event string) {
	switch event {
	case "suspend":
		host.Fire(&p.onSuspend)
	case "resume":
		host.Fire(&p.onResume)
	case "lock-screen":
		host.Fire(&p.onLockScreen)
	case "unlock-screen":
		host.Fire(&p.onUnlockScreen)
	}
}

// KeepAwake keeps the computer from sleeping while idle (and display awake if display is true).
func (p *PowerModule) KeepAwake(reason string, display bool) (release func()) {
	host.NeedsApp("Power.KeepAwake")
	var r func()
	host.OnMain(func() { r = host.Backend().Power().KeepAwake(display, reason) })
	if r == nil {
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(func() { host.OnMain(r) }) }
}

// KeepRunning keeps the app at full speed while its windows are hidden/unseen.
func (p *PowerModule) KeepRunning(reason string) (release func()) {
	host.NeedsApp("Power.KeepRunning")
	var r func()
	host.OnMain(func() { r = host.Backend().Power().KeepRunning(reason) })
	if r == nil {
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(func() { host.OnMain(r) }) }
}

// IsOnBattery reports whether the computer runs on battery power.
func (p *PowerModule) IsOnBattery() bool {
	host.NeedsApp("Power.IsOnBattery")
	return host.OnMainValue(func() bool { return host.Backend().Power().OnBattery() })
}

// IdleTime returns how long the user has not used the keyboard or mouse.
func (p *PowerModule) IdleTime() time.Duration {
	host.NeedsApp("Power.IdleTime")
	return host.OnMainValue(func() time.Duration { return host.Backend().Power().IdleTime() })
}

var _ driver.Power
