//go:build darwin && !ios

package darwin

import (
	"slices"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"github.com/ebitengine/purego/objc"
)

var (
	bgStubOnce sync.Once
	bgStubMu   sync.Mutex
	bgAppRec   = map[id]*bgAppStubState{}
	bgWinRec   = map[id]*bgWinStubState{}
)

type bgAppStubState struct {
	active bool
	events []string
}

type bgWinStubState struct {
	visible bool
	events  []string
}

func registerBackgroundStubClasses() {
	bgStubOnce.Do(func() {
		load()
		classDef("EtchTestBgApp", "NSObject", nil, []objc.MethodDef{
			method("isActive", func(self id, _ objc.SEL) bool {
				bgStubMu.Lock()
				st := bgAppRec[self]
				v := st != nil && st.active
				bgStubMu.Unlock()
				return v
			}),
			method("activateIgnoringOtherApps:", func(self id, _ objc.SEL, flag bool) {
				bgStubMu.Lock()
				if st := bgAppRec[self]; st != nil {
					st.events = append(st.events, "activateIgnoringOtherApps:")
				}
				bgStubMu.Unlock()
			}),
			method("setActivationPolicy:", func(self id, _ objc.SEL, policy uintptr) {
				bgStubMu.Lock()
				if st := bgAppRec[self]; st != nil {
					st.events = append(st.events, "setActivationPolicy:")
				}
				bgStubMu.Unlock()
			}),
			method("effectiveAppearance", func(self id, _ objc.SEL) id { return 0 }),
		})
		classDef("EtchTestBgWindow", "NSObject", nil, []objc.MethodDef{
			method("isVisible", func(self id, _ objc.SEL) bool {
				bgStubMu.Lock()
				st := bgWinRec[self]
				v := st != nil && st.visible
				bgStubMu.Unlock()
				return v
			}),
			method("isMiniaturized", func(self id, _ objc.SEL) bool { return false }),
			method("isKeyWindow", func(self id, _ objc.SEL) bool { return false }),
			method("level", func(self id, _ objc.SEL) int { return nsNormalWindowLevel }),
			method("setLevel:", func(self id, _ objc.SEL, _ int) {}),
			method("parentWindow", func(self id, _ objc.SEL) id { return 0 }),
			method("windowNumber", func(self id, _ objc.SEL) int { return 1 }),
			method("orderBack:", func(self id, _ objc.SEL, _ id) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.visible = true
					st.events = append(st.events, "orderBack:")
				}
				bgStubMu.Unlock()
			}),
			method("orderFront:", func(self id, _ objc.SEL, _ id) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.visible = true
					st.events = append(st.events, "orderFront:")
				}
				bgStubMu.Unlock()
			}),
			method("orderFrontRegardless", func(self id, _ objc.SEL) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.visible = true
					st.events = append(st.events, "orderFrontRegardless")
				}
				bgStubMu.Unlock()
			}),
			method("makeKeyAndOrderFront:", func(self id, _ objc.SEL, _ id) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.visible = true
					st.events = append(st.events, "makeKeyAndOrderFront:")
				}
				bgStubMu.Unlock()
			}),
			method("makeKeyWindow", func(self id, _ objc.SEL) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.events = append(st.events, "makeKeyWindow")
				}
				bgStubMu.Unlock()
			}),
			method("orderWindow:relativeTo:", func(self id, _ objc.SEL, _ int, _ uintptr) {
				bgStubMu.Lock()
				if st := bgWinRec[self]; st != nil {
					st.visible = true
					st.events = append(st.events, "orderWindow:relativeTo:")
				}
				bgStubMu.Unlock()
			}),
			method("addChildWindow:ordered:", func(self id, _ objc.SEL, _ uintptr, _ uintptr) {}),
		})
	})
}

func newTestBgApp(t *testing.T, active bool) (id, *bgAppStubState) {
	t.Helper()
	registerBackgroundStubClasses()
	obj := send(send(class("EtchTestBgApp"), "alloc"), "init")
	st := &bgAppStubState{active: active}
	bgStubMu.Lock()
	bgAppRec[obj] = st
	bgStubMu.Unlock()
	t.Cleanup(func() {
		bgStubMu.Lock()
		delete(bgAppRec, obj)
		bgStubMu.Unlock()
		release(obj)
	})
	return obj, st
}

func newTestBgWin(t *testing.T, visible bool) (id, *bgWinStubState) {
	t.Helper()
	registerBackgroundStubClasses()
	obj := send(send(class("EtchTestBgWindow"), "alloc"), "init")
	st := &bgWinStubState{visible: visible}
	bgStubMu.Lock()
	bgWinRec[obj] = st
	bgStubMu.Unlock()
	t.Cleanup(func() {
		bgStubMu.Lock()
		delete(bgWinRec, obj)
		bgStubMu.Unlock()
		release(obj)
	})
	return obj, st
}

func TestDarwinBackgroundSuppressesActivationAndFocusSteal(t *testing.T) {
	appID, appSt := newTestBgApp(t, false)
	winID, winSt := newTestBgWin(t, false)

	b := &Backend{
		app:        appID,
		background: true,
		byNSWindow: map[id]*window{},
	}
	w := &window{
		b:    b,
		win:  winID,
		opts: &driver.WindowOptions{},
	}
	b.byNSWindow[winID] = w

	// 1. Background + inactive: Show(), Focus(), ShowInactive(), showFlyout(), SetActivationPolicy()
	// MUST NEVER call activateIgnoringOtherApps:, makeKeyAndOrderFront:, or orderFrontRegardless.
	w.Show()
	w.Focus()
	w.ShowInactive()
	w.flyout = driver.Flyout{Focusable: true}
	w.showFlyout(true)
	(appController{b}).SetActivationPolicy("regular")

	for _, forbidden := range []string{"activateIgnoringOtherApps:"} {
		if slices.Contains(appSt.events, forbidden) {
			t.Fatalf("background+inactive called forbidden app selector %q: %v", forbidden, appSt.events)
		}
	}
	for _, forbidden := range []string{"makeKeyAndOrderFront:", "orderFrontRegardless", "makeKeyWindow"} {
		if slices.Contains(winSt.events, forbidden) {
			t.Fatalf("background+inactive called forbidden window selector %q: %v", forbidden, winSt.events)
		}
	}
	if !slices.Contains(winSt.events, "orderBack:") {
		t.Fatalf("expected orderBack: in background+inactive mode, got %v", winSt.events)
	}

	// 2. Background + active (user physically clicked app): normal focus/activation works!
	appSt.active = true
	appSt.events = nil
	winSt.events = nil
	w.Show()
	if !slices.Contains(winSt.events, "makeKeyAndOrderFront:") || !slices.Contains(appSt.events, "activateIgnoringOtherApps:") {
		t.Fatalf("background+active Show() did not activate normally: win=%v app=%v", winSt.events, appSt.events)
	}

	// 3. Normal production mode (background == false, inactive): normal focus/activation works!
	b.background = false
	appSt.active = false
	appSt.events = nil
	winSt.events = nil
	w.Focus()
	if !slices.Contains(winSt.events, "makeKeyAndOrderFront:") || !slices.Contains(appSt.events, "activateIgnoringOtherApps:") {
		t.Fatalf("production Focus() did not activate normally: win=%v app=%v", winSt.events, appSt.events)
	}
}
