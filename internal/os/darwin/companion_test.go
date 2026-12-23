//go:build darwin && !ios

package darwin

import (
	"slices"
	"sync"
	"testing"

	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

func TestAttachedPanelEligibilityAndStyleMask(t *testing.T) {
	parent := &window{opts: &driver.WindowOptions{Title: "Parent"}}
	closedParent := &window{opts: &driver.WindowOptions{Title: "Closed"}, closed: true}

	if (*window)(nil).isAttachedPanel() {
		t.Fatal("nil window must not report isAttachedPanel")
	}
	if (&window{opts: &driver.WindowOptions{Panel: true, AttachedPanel: true}, parent: closedParent}).isAttachedPanel() {
		t.Fatal("panel with closed parent must not report isAttachedPanel")
	}
	if (&window{opts: &driver.WindowOptions{Panel: true, AttachedPanel: false}, parent: parent}).isAttachedPanel() {
		t.Fatal("floating panel without AttachedPanel must not report isAttachedPanel")
	}
	if (&window{opts: &driver.WindowOptions{Panel: true, AttachedPanel: true}, parent: parent, closed: true}).isAttachedPanel() {
		t.Fatal("closed panel must not report isAttachedPanel")
	}

	panel := &window{
		opts: &driver.WindowOptions{
			Panel:         true,
			AttachedPanel: true,
			Frameless:     true,
			Resizable:     true,
			Parent:        parent,
		},
		parent: parent,
	}
	if !panel.isAttachedPanel() {
		t.Fatal("valid attached panel must report isAttachedPanel")
	}
	if !panel.shouldAttach() {
		t.Fatal("attached panel must be eligible to attach outside parent full screen")
	}

	panel.attached = true
	if panel.shouldAttach() {
		t.Fatal("already-attached panel must not re-attach")
	}

	ordinaryChild := &window{
		opts:   &driver.WindowOptions{Parent: parent},
		parent: parent,
	}
	if ordinaryChild.shouldAttach() {
		t.Fatal("ordinary child window must not attach outside full screen")
	}
	parent.childrenAttached = true
	if !ordinaryChild.shouldAttach() {
		t.Fatal("ordinary child window must attach when parent enters full screen")
	}

	gotMask := windowStyleMask(panel.opts)
	wantMask := uint(styleNonactivatingPanel | styleTitled | styleFullSizeContentView | styleResizable)
	if gotMask != wantMask {
		t.Fatalf("windowStyleMask = %#x, want %#x", gotMask, wantMask)
	}
	if gotMask&(styleClosable|styleMiniaturizable) != 0 {
		t.Fatalf("frameless non-closable attached panel must not include closable/miniaturizable bits: %#x", gotMask)
	}
}

var testChildWinOnce sync.Once

type fakeChildWinState struct {
	name     string
	visible  bool
	parent   id
	children []id
	log      *[]string
}

var (
	fakeChildWinsMu sync.Mutex
	fakeChildWins   = map[id]*fakeChildWinState{}
	fakeAppWindows  []id
)

func registerTestChildWinClasses() {
	testChildWinOnce.Do(func() {
		classDef("EtchTestChildWin", "NSObject", nil, []objc.MethodDef{
			method("isVisible", func(self id, _ objc.SEL) bool {
				fakeChildWinsMu.Lock()
				defer fakeChildWinsMu.Unlock()
				if st := fakeChildWins[self]; st != nil {
					return st.visible
				}
				return false
			}),
			method("isMiniaturized", func(self id, _ objc.SEL) bool { return false }),
			method("parentWindow", func(self id, _ objc.SEL) id {
				fakeChildWinsMu.Lock()
				defer fakeChildWinsMu.Unlock()
				if st := fakeChildWins[self]; st != nil {
					return st.parent
				}
				return 0
			}),
			method("removeChildWindow:", func(self id, _ objc.SEL, child id) {
				fakeChildWinsMu.Lock()
				defer fakeChildWinsMu.Unlock()
				if st := fakeChildWins[self]; st != nil {
					st.children = slices.DeleteFunc(st.children, func(c id) bool { return c == child })
				}
				if cst := fakeChildWins[child]; cst != nil {
					cst.parent = 0
					*cst.log = append(*cst.log, "detach:"+cst.name)
				}
			}),
			method("orderOut:", func(self id, _ objc.SEL, _ id) {
				fakeChildWinsMu.Lock()
				defer fakeChildWinsMu.Unlock()
				if st := fakeChildWins[self]; st != nil {
					st.visible = false
					*st.log = append(*st.log, "orderOut:"+st.name)
					// Mirror AppKit: ordering out a window with attached childWindows
					// hides those children immediately (and ordering out an attached
					// child detaches it from its parentWindow).
					for _, cid := range st.children {
						if cst := fakeChildWins[cid]; cst != nil {
							cst.visible = false
						}
					}
					if st.parent != 0 {
						if pst := fakeChildWins[st.parent]; pst != nil {
							pst.children = slices.DeleteFunc(pst.children, func(c id) bool { return c == self })
						}
						st.parent = 0
					}
				}
			}),
			method("level", func(self id, _ objc.SEL) int { return nsNormalWindowLevel }),
			method("setLevel:", func(self id, _ objc.SEL, _ int) {}),
		})
		classDef("EtchTestChildApp", "NSObject", nil, []objc.MethodDef{
			method("orderedWindows", func(self id, _ objc.SEL) id {
				fakeChildWinsMu.Lock()
				wins := slices.Clone(fakeAppWindows)
				fakeChildWinsMu.Unlock()
				return nsArray(wins...)
			}),
		})
	})
}

// TestDARWIN07HideChildrenDetachesAndPreservesGrandchildren verifies DARWIN-07:
// hiding/miniaturizing a parent detaches attached companion panels before
// ordering them out so shouldAttach() re-attaches them on restore, and
// Hide() hides children (and unattached grandchildren) BEFORE ordering out parent.
func TestDARWIN07HideChildrenDetachesAndPreservesGrandchildren(t *testing.T) {
	load()
	registerTestChildWinClasses()
	withPool(func() {
		var ops []string
		makeFake := func(name string) id {
			obj := send(send(class("EtchTestChildWin"), "alloc"), "init")
			fakeChildWinsMu.Lock()
			fakeChildWins[obj] = &fakeChildWinState{name: name, visible: true, log: &ops}
			fakeChildWinsMu.Unlock()
			return obj
		}
		fakeApp := send(send(class("EtchTestChildApp"), "alloc"), "init")
		parentObj := makeFake("parent")
		childObj := makeFake("child")
		grandObj := makeFake("grand")
		defer func() {
			fakeChildWinsMu.Lock()
			delete(fakeChildWins, parentObj)
			delete(fakeChildWins, childObj)
			delete(fakeChildWins, grandObj)
			fakeAppWindows = nil
			fakeChildWinsMu.Unlock()
			release(grandObj)
			release(childObj)
			release(parentObj)
			release(fakeApp)
		}()

		fakeChildWinsMu.Lock()
		fakeAppWindows = []id{grandObj, childObj, parentObj}
		// Attach child to parent (simulating AttachedPanel), leave grand unattached.
		fakeChildWins[parentObj].children = []id{childObj}
		fakeChildWins[childObj].parent = parentObj
		fakeChildWinsMu.Unlock()

		origFrontToBack := windowsFrontToBackFunc
		windowsFrontToBackFunc = func(*Backend) []id {
			fakeChildWinsMu.Lock()
			defer fakeChildWinsMu.Unlock()
			return slices.Clone(fakeAppWindows)
		}
		t.Cleanup(func() { windowsFrontToBackFunc = origFrontToBack })

		b := &Backend{app: fakeApp, byNSWindow: map[id]*window{}}
		parent := &window{b: b, win: parentObj, opts: &driver.WindowOptions{Title: "Parent"}}
		child := &window{
			b:        b,
			win:      childObj,
			parent:   parent,
			attached: true,
			opts:     &driver.WindowOptions{Panel: true, AttachedPanel: true, Parent: parent},
		}
		grand := &window{
			b:      b,
			win:    grandObj,
			parent: child,
			opts:   &driver.WindowOptions{Parent: child},
		}
		b.byNSWindow[parentObj] = parent
		b.byNSWindow[childObj] = child
		b.byNSWindow[grandObj] = grand

		// Parent Hide() must hide grandchildren, detach child before orderOut,
		// and order out children BEFORE parent orders out.
		parent.Hide()

		if child.attached {
			t.Fatal("child.attached stayed true after parent.Hide()")
		}
		if !child.hiddenWithParent {
			t.Fatal("child.hiddenWithParent = false after parent.Hide()")
		}
		if !grand.hiddenWithParent {
			t.Fatal("unattached grandchild was stranded (hiddenWithParent = false) on parent.Hide()")
		}
		if !child.shouldAttach() {
			t.Fatal("detached companion panel must be eligible to re-attach on restore")
		}
		wantOps := []string{"orderOut:grand", "detach:child", "orderOut:child", "orderOut:parent"}
		if !slices.Equal(ops, wantOps) {
			t.Fatalf("Hide() operation order = %v, want %v", ops, wantOps)
		}

		// Defense-in-depth: if AppKit detached child behind our back while
		// child.attached is still stale true, shouldAttach() must reconcile it.
		child.attached = true
		if !child.shouldAttach() || child.attached {
			t.Fatalf("shouldAttach() failed to reconcile stale attached flag: attached=%v", child.attached)
		}
	})
}

// TestDARWIN08EmbedRoundPaneZeroWidthAndPopoverHostWin verifies DARWIN-08:
// roundPane handles zero-width/height bounds without 0/0 NaN CALayer exceptions,
// and embedded views read their host NSWindow dynamically so hidden popovers
// never retain a dangling NSWindow pointer.
func TestDARWIN08EmbedRoundPaneZeroWidthAndPopoverHostWin(t *testing.T) {
	load()
	registerClipViewClass()
	withPool(func() {
		// 1. Dynamic hostWin() follows popover window adopt/forget lifecycle.
		host := &window{win: id(0x1111)}
		embedded := &window{host: host, embeddedView: id(0x2222)}
		if got := embedded.hostWin(); got != id(0x1111) {
			t.Fatalf("hostWin() while popover shown = %#x, want 0x1111", got)
		}
		if got := embedded.Handle(); got != 0x1111 {
			t.Fatalf("Handle() while popover shown = %#x, want 0x1111", got)
		}
		// Simulate forgetPopoverWindow clearing host.win to 0.
		host.win = 0
		if got := embedded.hostWin(); got != 0 {
			t.Fatalf("hostWin() after popover hide = %#x, want 0", got)
		}
		if got := embedded.Handle(); got != 0 {
			t.Fatalf("Handle() after popover hide = %#x, want 0", got)
		}
		if embedded.hasKeyboard() {
			t.Fatal("hasKeyboard() with zero host.win returned true, want false")
		}
		// Focus/TabInto/tabOut must be safe no-ops when host.win == 0.
		embedded.Focus()
		embedded.TabInto(false)

		// 2. roundPane with zero width or zero height must clear radius/mask without NaN.
		pane := msgInitRect(send(class("EtchClipView"), "alloc"), sel("initWithFrame:"), NSRect{})
		defer release(pane)
		send(pane, "setWantsLayer:", 1)
		v := &window{pane: pane}
		v.roundPane([4]float64{8, 8, 8, 8}, 0, 100)
		v.roundPane([4]float64{8, 4, 8, 4}, 100, 0)
		v.roundPane([4]float64{8, 4, 2, 1}, 0, 0)
		layer := send(pane, "layer")
		if got := msgFloat(layer, sel("cornerRadius")); got != 0 {
			t.Fatalf("cornerRadius after zero-dimension roundPane = %v, want 0", got)
		}
		if v.mask != 0 {
			t.Fatalf("mask after zero-dimension roundPane = %#x, want 0", v.mask)
		}
	})
}
