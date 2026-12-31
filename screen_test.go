package etch

import (
	"errors"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
)

// setDisplays gives the app the displays d until the test is over.
func setDisplays(t *testing.T, d ...driver.Display) {
	t.Helper()
	onMain(func() {
		mock.Displays = d
		fb.DisplaysChanged()
	})
	t.Cleanup(func() {
		onMain(func() {
			mock.Displays = nil
			fb.DisplaysChanged()
		})
	})
}

func testDisplay(id int64, label string, x, y, w, h int, primary bool) driver.Display {
	return driver.Display{
		ID: id, Label: label, Primary: primary, ScaleFactor: 2,
		Bounds:   driver.Rect{X: x, Y: y, Width: w, Height: h},
		WorkArea: driver.Rect{X: x, Y: y + 25, Width: w, Height: h - 25},
	}
}

// Screen tells of the displays as the backend lists them and of the mouse
// where it is.
func TestScreenDisplays(t *testing.T) {
	setDisplays(t,
		testDisplay(1, "Left", 0, 0, 1440, 900, true),
		testDisplay(2, "Right", 1440, 0, 1280, 800, false),
	)
	ds := Screen.Displays()
	if len(ds) != 2 || ds[0].ID != 1 || ds[1].ID != 2 {
		t.Fatalf("displays = %+v", ds)
	}
	ds[0].Label = "mutated"
	if got := Screen.PrimaryDisplay(); got.ID != 1 || got.Label != "Left" {
		t.Fatalf("primary = %+v", got)
	}
	if got := ds[0]; got.Bounds != (Rectangle{Width: 1440, Height: 900}) ||
		got.WorkArea != (Rectangle{Y: 25, Width: 1440, Height: 875}) ||
		got.ScaleFactor != 2 || !got.Primary {
		t.Fatalf("the primary display = %+v", got)
	}

	// Without a primary one the first is it.
	setDisplays(t, testDisplay(7, "Solo", 0, 0, 800, 600, false))
	if got := Screen.PrimaryDisplay(); got.ID != 7 {
		t.Fatalf("primary without one marked = %+v", got)
	}

	// SafeArea and Cutout preserve sub-point float64 geometry and Display comparability.
	notched := testDisplay(9, "Built-in", 0, 0, 1512, 982, true)
	notched.SafeArea = geom.Insets{Top: 32}
	notched.Cutout = geom.RectF{X: 663.5, Y: 0, W: 185, H: 32}
	setDisplays(t, notched)
	d1 := Screen.PrimaryDisplay()
	d2 := Screen.PrimaryDisplay()
	if d1 != d2 {
		t.Fatalf("Display snapshots not equal: %+v vs %+v", d1, d2)
	}
	if d1.SafeArea != (geom.Insets{Top: 32}) || d1.Cutout != (geom.RectF{X: 663.5, Y: 0, W: 185, H: 32}) {
		t.Fatalf("SafeArea/Cutout mismatch: safe=%+v cutout=%+v", d1.SafeArea, d1.Cutout)
	}

	if got := Screen.CursorScreenPoint(); got != (Point{X: 10, Y: 20}) {
		t.Fatalf("the mouse is at %+v", got)
	}
}

// DisplayNearestPoint is the display closest to a point: the one it is
// on, and otherwise the one whose edge it is nearest.
func TestScreenDisplayNearestPoint(t *testing.T) {
	setDisplays(t,
		testDisplay(1, "Left", 0, 0, 1000, 800, true),
		testDisplay(2, "Right", 1000, 0, 1000, 800, false),
	)
	for _, tc := range []struct {
		p    Point
		want int64
	}{
		{Point{X: -50, Y: 400}, 1},  // left of the left one
		{Point{X: 1500, Y: 400}, 2}, // right of the right one
		{Point{X: 999, Y: 400}, 1},  // on the left one
		{Point{X: 1001, Y: 400}, 2}, // on the right one
		{Point{X: 1100, Y: -10}, 2}, // above the right one
		{Point{X: 1000, Y: 400}, 1}, // on both edges: the first of them
	} {
		if got := Screen.DisplayNearestPoint(tc.p); got.ID != tc.want {
			t.Errorf("the display nearest %+v is %d, want %d", tc.p, got.ID, tc.want)
		}
	}
	// A point in the gap between two stacked displays is nearest the one
	// it is closer to, by the distance to its edge.
	setDisplays(t,
		testDisplay(1, "Top", 0, 0, 1000, 500, true),
		testDisplay(2, "Bottom", 0, 900, 1000, 500, false),
	)
	if got := Screen.DisplayNearestPoint(Point{X: 500, Y: 750}); got.ID != 2 {
		t.Errorf("a point 150 above the bottom display is nearest %d", got.ID)
	}
	if got := Screen.DisplayNearestPoint(Point{X: 500, Y: 300}); got.ID != 1 {
		t.Errorf("a point on the top display is nearest %d", got.ID)
	}
}

// DisplayMatching is the display a rectangle overlaps the most, and the
// first when it overlaps none of them.
func TestScreenDisplayMatching(t *testing.T) {
	setDisplays(t,
		testDisplay(1, "Left", 0, 0, 1000, 800, true),
		testDisplay(2, "Right", 1000, 0, 1000, 800, false),
	)
	for _, tc := range []struct {
		r    Rectangle
		want int64
	}{
		{Rectangle{X: 900, Width: 200, Height: 100}, 1},  // equal overlap: the first of them
		{Rectangle{X: 1100, Width: 200, Height: 100}, 2}, // on the right
		{Rectangle{X: 600, Width: 1000, Height: 800}, 2}, // overlaps both, more of the right
		{Rectangle{X: -900, Width: 100, Height: 100}, 1}, // overlaps neither: the first of them
	} {
		if got := Screen.DisplayMatching(tc.r); got.ID != tc.want {
			t.Errorf("the display matching %+v is %d, want %d", tc.r, got.ID, tc.want)
		}
	}
}

// OnDisplaysChanged tells the listeners as displays change, until they
// are turned off.
func TestScreenDisplaysChanged(t *testing.T) {
	changed := 0
	off := Screen.OnDisplaysChanged(func() { changed++ })
	onMain(func() { fb.DisplaysChanged() })
	if changed != 1 {
		t.Fatalf("told of a change %d times", changed)
	}
	off()
	onMain(func() { fb.DisplaysChanged() })
	if changed != 1 {
		t.Fatalf("told of a change after off: %d times", changed)
	}
}

func TestScreenOnCursorMoved(t *testing.T) {
	onMain(func() {
		fb.CursorMonitorUnsupported = false
		fb.CursorMonitorStartCalls = 0
		fb.CursorMonitorStopCalls = 0
	})

	var got1, got2 []Point
	off1, err := Screen.OnCursorMoved(func(p Point) { got1 = append(got1, p) })
	if err != nil {
		t.Fatalf("OnCursorMoved #1: %v", err)
	}
	off2, err := Screen.OnCursorMoved(func(p Point) { got2 = append(got2, p) })
	if err != nil {
		t.Fatalf("OnCursorMoved #2: %v", err)
	}
	onMain(func() {
		if !fb.CursorMonitorActive || fb.CursorMonitorStartCalls != 1 || fb.CursorMonitorStopCalls != 0 {
			t.Fatalf("monitor state after 2 listeners: active=%v starts=%d stops=%d",
				fb.CursorMonitorActive, fb.CursorMonitorStartCalls, fb.CursorMonitorStopCalls)
		}
		fb.MoveCursor(driver.Point{X: 670, Y: 12})
	})
	if len(got1) != 1 || got1[0] != (Point{X: 670, Y: 12}) || len(got2) != 1 || got2[0] != (Point{X: 670, Y: 12}) {
		t.Fatalf("cursor callbacks = %v / %v, want [{670 12}]", got1, got2)
	}

	// Removing one listener keeps the OS monitor running; removing the last stops it.
	off1()
	off1() // idempotent
	onMain(func() {
		if !fb.CursorMonitorActive || fb.CursorMonitorStopCalls != 0 {
			t.Fatalf("monitor stopped early: active=%v stops=%d", fb.CursorMonitorActive, fb.CursorMonitorStopCalls)
		}
		fb.MoveCursor(driver.Point{X: 680, Y: 14})
	})
	if len(got1) != 1 || len(got2) != 2 || got2[1] != (Point{X: 680, Y: 14}) {
		t.Fatalf("after off1: got1=%v got2=%v", got1, got2)
	}

	off2()
	off2() // idempotent
	onMain(func() {
		if fb.CursorMonitorActive || fb.CursorMonitorStopCalls != 1 {
			t.Fatalf("monitor did not stop cleanly: active=%v stops=%d", fb.CursorMonitorActive, fb.CursorMonitorStopCalls)
		}
		fb.CursorMonitorUnsupported = true
	})
	t.Cleanup(func() {
		onMain(func() { fb.CursorMonitorUnsupported = false })
	})

	if _, err := Screen.OnCursorMoved(func(Point) {}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported OnCursorMoved err = %v, want ErrUnsupported", err)
	}
}
