//go:build darwin && !ios

package darwin

import (
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

// TestDARWIN11KeepOpenHelpersRespectSwatchRows verifies DARWIN-11:
// highlightMenuItem, keepOpenPress, UpdateMenuItem, and retabKeepOpenMenu do
// not corrupt EtchMenuSwatchRow's rings[0], fire MenuItemClicked(0), or shrink
// the menu below the swatch row's minimum width.
func TestDARWIN11KeepOpenHelpersRespectSwatchRows(t *testing.T) {
	load()
	registerMenuTarget()
	withPool(func() {
		var clicked []int
		oldBackend := theBackend
		b := &Backend{h: &darwinMenuClickCapture{onClick: func(id int) { clicked = append(clicked, id) }}}
		theBackend = b
		defer func() { theBackend = oldBackend }()

		keep := &driver.MenuItem{
			ID: 10, Label: "Pin", Type: driver.MenuItemCheckbox,
			Visible: true, Enabled: true, KeepOpen: true,
		}
		pal := paletteItem()
		m := &driver.Menu{Items: []*driver.MenuItem{keep, pal}}
		owner := newOwner()
		defer dropOwner(owner)

		menu := b.buildMenu(m, "", owner)
		swatchItem := send(menu, "itemAtIndex:", 1)
		swatchView := send(swatchItem, "view")
		r := swatchRows[swatchView]
		if r == nil || len(r.rings) == 0 {
			t.Fatal("missing swatch row")
		}
		ring0BG := send(r.rings[0], "backgroundColor")

		// Moving highlight across the menu must ring the checked swatch (index 1),
		// not overwrite rings[0]'s backgroundColor as a KeepOpen backdrop.
		highlightMenuItem(menu, 1)
		highlightMenuItem(menu, 1)
		if gotBG := send(r.rings[0], "backgroundColor"); gotBG != ring0BG {
			t.Fatalf("highlightMenuItem mutated rings[0].backgroundColor: got %#x, want %#x", gotBG, ring0BG)
		}

		// UpdateMenuItem on the swatch-row parent item must NOT mutate it as a KeepOpen view.
		b.UpdateMenuItem(pal)
		if gotBG := send(r.rings[0], "backgroundColor"); gotBG != ring0BG {
			t.Fatalf("UpdateMenuItem mutated rings[0].backgroundColor: got %#x, want %#x", gotBG, ring0BG)
		}

		// Updating the KeepOpen item to a short label must still preserve the swatch row width.
		keep.Label = "X"
		b.UpdateMenuItem(keep)
		wantMinW := float64(2*swatchLead + 3*swatchSize + 2*swatchGap)
		if got := msgFloat(menu, sel("minimumWidth")); got < wantMinW {
			t.Fatalf("retabKeepOpenMenu shrank minimumWidth to %v, want >= %v", got, wantMinW)
		}

		// Highlight the swatch row and invoke keepOpenPress with hovered=-1:
		// must NOT fire MenuItemClicked(0).
		send(menu, "highlightItem:", uintptr(swatchItem))
		r.hovered = -1
		keepOpenPress(menu)
		if len(clicked) != 0 {
			t.Fatalf("keepOpenPress on unhovered swatch row fired clicks %v, want none", clicked)
		}
	})
}

type darwinMenuClickCapture struct {
	driver.AppHandler
	onClick func(int)
}

func (c *darwinMenuClickCapture) MenuItemClicked(id int) {
	if c.onClick != nil {
		c.onClick(id)
	}
}

// TestDARWIN16PreviewDataSourceRetainAutorelease verifies DARWIN-16:
// previewDataSource does not double-retain its singleton, and
// previewPanel:previewItemAtIndex: returns an autoreleased retained NSURL that
// remains valid after previewURL is replaced and released.
func TestDARWIN16PreviewDataSourceRetainAutorelease(t *testing.T) {
	load()
	if err := loadQuickLook(); err != nil {
		t.Skipf("QuickLook unavailable: %v", err)
	}
	withPool(func() {
		src := previewDataSource()
		if src == 0 {
			t.Fatal("previewDataSource returned 0")
		}

		u1 := retain(fileURL("/tmp/etch-ql-one.txt"))
		u2 := retain(fileURL("/tmp/etch-ql-two.txt"))
		previewURLMu.Lock()
		prev := previewURL
		previewURL = u1
		previewURLMu.Unlock()
		defer func() {
			previewURLMu.Lock()
			cur := previewURL
			previewURL = prev
			previewURLMu.Unlock()
			release(cur)
		}()

		// Query previewItemAtIndex: inside an active autorelease pool.
		got := send(src, "previewPanel:previewItemAtIndex:", 0, 0)
		if got != u1 {
			t.Fatalf("previewItemAtIndex: = %#x, want %#x", got, u1)
		}

		// Replace and release u1 while got is still held by the autorelease pool.
		previewURLMu.Lock()
		previewURL = u2
		previewURLMu.Unlock()
		release(u1)

		// got must still be alive in this pool and respond to -path safely.
		if p := goString(send(got, "path")); p != "/tmp/etch-ql-one.txt" {
			t.Fatalf("retained preview item path = %q, want /tmp/etch-ql-one.txt", p)
		}
	})
}

// TestDARWIN17ManualDragClampingDoesNotEnterDragServer verifies DARWIN-17:
// a direct manual drag (startManual) must never transition to dragServer when
// AppKit clamps setFrameOrigin: away from the requested origin.
func TestDARWIN17ManualDragClampingDoesNotEnterDragServer(t *testing.T) {
	var d windowDrag
	d.down(1, NSPoint{X: 100, Y: 100})
	// Pointer moved past dragStill before StartDrag -> direct startManual.
	d.dragged(NSPoint{X: 105, Y: 100}, NSPoint{X: 50, Y: 50})
	if got := d.start(1, NSPoint{X: 50, Y: 50}); got != startManual {
		t.Fatalf("start = %v, want startManual", got)
	}
	d.placed(NSPoint{X: 55, Y: 50})

	// AppKit clamps origin by 20pt (e.g. menu bar / notch): manual drag must continue.
	eat, move := d.dragged(NSPoint{X: 110, Y: 80}, NSPoint{X: 55, Y: 30})
	if !eat || !move || d.phase != dragManual {
		t.Fatalf("clamped manual drag: eat=%v move=%v phase=%v, want true/true/dragManual", eat, move, d.phase)
	}

	// Contrast: startNative -> fallback to dragManual -> window server moves window
	// MUST still transition to dragServer.
	d.down(2, NSPoint{X: 100, Y: 100})
	if got := d.start(2, NSPoint{X: 50, Y: 50}); got != startNative {
		t.Fatalf("start = %v, want startNative", got)
	}
	for i := 1; i <= dragWait; i++ {
		d.dragged(NSPoint{X: 100 + float64(i)*dragSlop, Y: 100}, NSPoint{X: 50, Y: 50})
	}
	if d.phase != dragManual {
		t.Fatalf("phase after fallback = %v, want dragManual", d.phase)
	}
	d.placed(NSPoint{X: 60, Y: 50})
	eat, move = d.dragged(NSPoint{X: 120, Y: 100}, NSPoint{X: 90, Y: 50})
	if !eat || move || d.phase != dragServer {
		t.Fatalf("late server takeover: eat=%v move=%v phase=%v, want true/false/dragServer", eat, move, d.phase)
	}
}

// TestDARWIN19FlyoutWithTrafficLightPositionCleanup verifies DARWIN-19:
// a flyout created with TrafficLightPosition never registered an
// effectiveAppearance KVO observer and must not attempt removeObserver on cleanup.
func TestDARWIN19FlyoutWithTrafficLightPositionCleanup(t *testing.T) {
	w := &window{
		b:             &Backend{byDelegate: map[id]*window{}, byNSWindow: map[id]*window{}},
		opts:          &driver.WindowOptions{Flyout: &driver.Flyout{}, TrafficLightPosition: &driver.Point{X: 12, Y: 12}},
		trafficLights: &driver.Point{X: 12, Y: 12},
	}
	if w.observingAppearance {
		t.Fatal("observingAppearance must be false when addObserver was never called")
	}
	// cleanup with win==0 and observingAppearance==false must return cleanly.
	w.cleanup()
	if !w.closed {
		t.Fatal("window not marked closed after cleanup")
	}
}
