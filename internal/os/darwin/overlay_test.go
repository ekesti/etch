//go:build darwin && !ios

package darwin

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
)

func TestSyncOverlaysCoreAnimationHelpers(t *testing.T) {
	load()
	loadSurface()

	r, g, b, a := unpremulRGBA([4]float32{0.5, 0.25, 0.125, 0.5})
	if r < 0.99 || g < 0.49 || b < 0.24 || a != 0.5 {
		t.Fatalf("unpremulRGBA = (%v, %v, %v, %v)", r, g, b, a)
	}

	ca := buildCABasicAnimation("opacity", driver.OverlayAnim{
		Prop:     driver.OverlayPropOpacity,
		Curve:    driver.OverlayCurveCosine,
		From:     1,
		To:       0,
		Duration: 1200 * time.Millisecond,
		Elapsed:  150 * time.Millisecond,
		Repeat:   -1,
	}, caCurrentMediaTime())
	if ca == 0 {
		t.Fatal("buildCABasicAnimation returned nil")
	}
	if got := msgFloat(ca, sel("duration")); got < 0.59 || got > 0.61 {
		t.Fatalf("cosine CA duration = %v, want 0.6s", got)
	}
	if !sendBool(ca, "autoreverses") {
		t.Fatal("expected cosine CA animation autoreverses=YES")
	}

	// Nil/unattached surface handles clear and empty overlay lists safely.
	var emptySurf surface
	if !emptySurf.SyncOverlays(nil) {
		t.Fatal("SyncOverlays(nil) should return true")
	}
	if emptySurf.SyncOverlays([]driver.OverlayLayer{{ID: 1, Rect: geom.RectF{W: 2, H: 18}}}) {
		t.Fatal("SyncOverlays on detached surface should return false")
	}
}

// TestDARWIN18SyncOverlaysDuplicateIDDoesNotLeak verifies DARWIN-18:
// duplicate OverlayLayer.IDs reject cleanly and leave zero orphaned CALayers
// attached to overlayRoot.
func TestDARWIN18SyncOverlaysDuplicateIDDoesNotLeak(t *testing.T) {
	load()
	loadSurface()
	withPool(func() {
		view := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{Width: 200, Height: 100}})
		defer release(view)
		send(view, "setWantsLayer:", 1)
		s := &surface{view: view}
		defer s.destroyOverlays()

		dupLayers := []driver.OverlayLayer{
			{ID: 7, Rect: geom.RectF{X: 1, Y: 2, W: 20, H: 20}, Opacity: 1, Color: [4]float32{1, 0, 0, 1}},
			{ID: 7, Rect: geom.RectF{X: 10, Y: 20, W: 30, H: 30}, Opacity: 1, Color: [4]float32{0, 1, 0, 1}},
		}
		if s.SyncOverlays(dupLayers) {
			t.Fatal("SyncOverlays accepted duplicate overlay IDs, want false")
		}
		if len(s.overlays) != 0 {
			t.Fatalf("s.overlays retained %d entries after duplicate rollback, want 0", len(s.overlays))
		}
		if s.overlayRoot != 0 {
			subs := send(s.overlayRoot, "sublayers")
			if subs != 0 && sendInt(subs, "count") != 0 {
				t.Fatalf("overlayRoot leaked %d orphaned CALayer sublayers on duplicate ID", sendInt(subs, "count"))
			}
		}
	})
}

// TestDARWIN12SoftwareSurfaceSyncsOverlayRootScale verifies DARWIN-12:
// software surfaces (s.metal == 0) still sync s.overlayRoot frame and scale.
func TestDARWIN12SoftwareSurfaceSyncsOverlayRootScale(t *testing.T) {
	load()
	loadSurface()
	withPool(func() {
		view := msgInitRect(send(class("NSView"), "alloc"), sel("initWithFrame:"), NSRect{Size: NSSize{Width: 320, Height: 240}})
		defer release(view)
		send(view, "setWantsLayer:", 1)
		s := &surface{view: view, metal: 0}
		defer s.destroyOverlays()

		if !s.SyncOverlays([]driver.OverlayLayer{{ID: 1, Rect: geom.RectF{W: 10, H: 10}, Opacity: 1}}) {
			t.Fatal("SyncOverlays on software surface failed")
		}
		msgSetRect(view, sel("setFrame:"), NSRect{Size: NSSize{Width: 640, Height: 480}})
		s.syncMetalGeometry()
		frame := msgRect(s.overlayRoot, sel("frame"))
		if frame.Size.Width != 640 || frame.Size.Height != 480 {
			t.Fatalf("software surface overlayRoot frame = %+v, want 640x480", frame)
		}
	})
}
