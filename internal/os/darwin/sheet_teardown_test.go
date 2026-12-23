//go:build darwin && !ios

package darwin

import (
	"runtime"
	"slices"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"github.com/ebitengine/purego/objc"
)

var (
	testSheetWinOnce sync.Once
	testSheetWinMu   sync.Mutex
	testSheetWinRec  = map[id]*testSheetWinState{}
)

type testSheetWinState struct {
	events     []string
	onEndSheet func(sheet id)
	visible    bool
}

func registerTestSheetWindowClass() {
	testSheetWinOnce.Do(func() {
		load()
		classDef("EtchTestSheetWindow", "NSObject", nil, []objc.MethodDef{
			method("setDelegate:", func(self id, _ objc.SEL, del id) {
				testSheetWinMu.Lock()
				if st := testSheetWinRec[self]; st != nil && del == 0 {
					st.events = append(st.events, "setDelegate:0")
				}
				testSheetWinMu.Unlock()
			}),
			method("beginSheet:completionHandler:", func(self id, _ objc.SEL, sheet, handler id) {
				testSheetWinMu.Lock()
				if st := testSheetWinRec[self]; st != nil {
					st.events = append(st.events, "beginSheet:")
				}
				testSheetWinMu.Unlock()
			}),
			method("endSheet:", func(self id, _ objc.SEL, sheet id) {
				testSheetWinMu.Lock()
				st := testSheetWinRec[self]
				var cb func(id)
				if st != nil {
					st.events = append(st.events, "endSheet:")
					cb = st.onEndSheet
				}
				testSheetWinMu.Unlock()
				if cb != nil {
					cb(sheet)
				}
			}),
			method("isVisible", func(self id, _ objc.SEL) bool {
				testSheetWinMu.Lock()
				st := testSheetWinRec[self]
				vis := st != nil && st.visible
				testSheetWinMu.Unlock()
				return vis
			}),
			method("isMiniaturized", func(self id, _ objc.SEL) bool {
				return false
			}),
			method("orderOut:", func(self id, _ objc.SEL, sender id) {
				testSheetWinMu.Lock()
				if st := testSheetWinRec[self]; st != nil {
					st.visible = false
					st.events = append(st.events, "orderOut:")
				}
				testSheetWinMu.Unlock()
			}),
			method("removeChildWindow:", func(self id, _ objc.SEL, child id) {
				testSheetWinMu.Lock()
				if st := testSheetWinRec[self]; st != nil {
					st.events = append(st.events, "removeChildWindow:")
				}
				testSheetWinMu.Unlock()
			}),
			method("close", func(self id, _ objc.SEL) {
				testSheetWinMu.Lock()
				if st := testSheetWinRec[self]; st != nil {
					st.events = append(st.events, "close")
				}
				testSheetWinMu.Unlock()
			}),
			method("level", func(self id, _ objc.SEL) int {
				return nsNormalWindowLevel
			}),
			method("setLevel:", func(self id, _ objc.SEL, level int) {}),
		})
	})
}

func newTestSheetWinObj(t *testing.T, visible bool) (id, *testSheetWinState) {
	t.Helper()
	registerTestSheetWindowClass()
	obj := send(send(class("EtchTestSheetWindow"), "alloc"), "init")
	// Hold an extra retain so the test can inspect events even after cleanup()
	// autoreleases the window's reference.
	retain(obj)
	st := &testSheetWinState{visible: visible}
	testSheetWinMu.Lock()
	testSheetWinRec[obj] = st
	testSheetWinMu.Unlock()
	t.Cleanup(func() {
		testSheetWinMu.Lock()
		delete(testSheetWinRec, obj)
		testSheetWinMu.Unlock()
		release(obj)
	})
	return obj, st
}

// TestParentCleanupEndsAttachedSheetsBeforeOrderOut verifies DARWIN-01:
// closing a parent window with an active modal sheet ends attached sheets
// after clearing the parent delegate and before ordering out the parent,
// zeroes parent.win at the end of cleanup, and prevents late sheet
// Close/Hide/Show calls from messaging the closed parent.
func TestParentCleanupEndsAttachedSheetsBeforeOrderOut(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	withPool(func() {
		parentObj, parentSt := newTestSheetWinObj(t, true)
		sheetObj, sheetSt := newTestSheetWinObj(t, true)
		nestedObj, nestedSt := newTestSheetWinObj(t, true)

		b := &Backend{
			byDelegate: map[id]*window{},
			byNSWindow: map[id]*window{},
		}
		parent := &window{b: b, win: parentObj, opts: &driver.WindowOptions{}}
		sheet := &window{b: b, win: sheetObj, parent: parent, opts: &driver.WindowOptions{Modal: true}, sheet: true}
		nested := &window{b: b, win: nestedObj, parent: sheet, opts: &driver.WindowOptions{Modal: true}, sheet: true}
		b.byNSWindow[parentObj] = parent
		b.byNSWindow[sheetObj] = sheet
		b.byNSWindow[nestedObj] = nested

		sheetClearedBeforeEnd := false
		parentSt.onEndSheet = func(s id) {
			if s == sheetObj {
				sheetClearedBeforeEnd = !sheet.sheet
			}
		}
		nestedClearedBeforeEnd := false
		sheetSt.onEndSheet = func(s id) {
			if s == nestedObj {
				nestedClearedBeforeEnd = !nested.sheet
			}
		}

		parent.cleanup()

		wantParentEvents := []string{"setDelegate:0", "endSheet:", "orderOut:"}
		if !slices.Equal(parentSt.events, wantParentEvents) {
			t.Fatalf("parent teardown order = %v, want %v", parentSt.events, wantParentEvents)
		}
		if !sheetClearedBeforeEnd {
			t.Fatal("child sheet flag was not cleared before endSheet:")
		}
		if !nestedClearedBeforeEnd || !slices.Equal(sheetSt.events, []string{"endSheet:"}) {
			t.Fatalf("nested sheet was not ended cleanly before parent sheet: cleared=%v sheetEvents=%v", nestedClearedBeforeEnd, sheetSt.events)
		}
		if !parent.closed || parent.win != 0 {
			t.Fatalf("parent post-cleanup state: closed=%v win=%v, want closed=true win=0", parent.closed, parent.win)
		}

		// Subsequent child Show/Hide/Close must never message the closed parent.
		parentEventsBefore := len(parentSt.events)
		sheet.Show()
		if sheet.sheet {
			t.Fatal("Show() on a modal sheet with a closed parent set sheet=true")
		}
		sheet.Hide()
		sheet.Close()
		nested.Close()
		if len(parentSt.events) != parentEventsBefore {
			t.Fatalf("closed parent received extra messages from child sheet lifecycle: %v", parentSt.events[parentEventsBefore:])
		}
		if !slices.Contains(sheetSt.events, "close") || !slices.Contains(nestedSt.events, "close") {
			t.Fatalf("child sheets did not close cleanly: sheet=%v nested=%v", sheetSt.events, nestedSt.events)
		}

		// Post-close queries on parent must safely return zero values without
		// touching the zeroed NSWindow pointer.
		if parent.Handle() != 0 || parent.IsVisible() || parent.IsFocused() || parent.IsMinimized() || parent.IsMaximized() || parent.Title() != "" || parent.Bounds() != (driver.Rect{}) || parent.ContentBounds() != (driver.Rect{}) {
			t.Fatal("post-close parent queries did not return zero values")
		}
	})
}
