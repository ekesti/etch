//go:build darwin && !ios

package darwin

import (
	"encoding/base64"
	"runtime"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

// TestPopupMenuRTLViewDirectionRestoresWhenLive verifies that an RTL popup menu
// temporarily switches the host view to RTL and restores its original direction
// once tracking finishes while the surface is still live.
func TestPopupMenuRTLViewDirectionRestoresWhenLive(t *testing.T) {
	load()
	withPool(func() {
		view := alloc("NSView")
		defer release(view)
		send(view, "setUserInterfaceLayoutDirection:", 0)

		b := &Backend{bySurface: make(map[id]*surface)}
		w := &window{b: b}
		s := &surface{w: w, view: view}
		b.bySurface[view] = s

		restore := b.withRTLViewDirection(s, view)
		if got := sendInt(view, "userInterfaceLayoutDirection"); got != 1 {
			t.Fatalf("layout direction during RTL popup = %d, want 1", got)
		}
		restore()
		if got := sendInt(view, "userInterfaceLayoutDirection"); got != 0 {
			t.Fatalf("layout direction after RTL popup = %d, want 0", got)
		}
	})
}

// TestPopupMenuRTLViewDirectionRetainsAcrossWindowClose verifies DARWIN-02:
// closing the window and releasing its surface view inside an inner autorelease
// pool during RTL PopupMenu tracking must not cause a use-after-free when the
// deferred cleanup unwinds.
func TestPopupMenuRTLViewDirectionRetainsAcrossWindowClose(t *testing.T) {
	load()
	withPool(func() {
		view := alloc("NSView")
		send(view, "setUserInterfaceLayoutDirection:", 0)

		b := &Backend{bySurface: make(map[id]*surface)}
		w := &window{b: b}
		s := &surface{w: w, view: view}
		b.bySurface[view] = s

		restore := b.withRTLViewDirection(s, view)

		// Simulate window close + surface.destroy() inside a nested tracking run-loop pool.
		withPool(func() {
			w.closed = true
			delete(b.bySurface, view)
			release(view)
		})

		// view must remain alive until restore releases its temporary retain.
		if got := sendInt(view, "userInterfaceLayoutDirection"); got != 1 {
			t.Fatalf("layout direction while retained = %d, want 1", got)
		}
		restore()
	})
}

// TestPopupMenuRTLViewDirectionSkipsRestoreAfterDestroy verifies that when a
// surface is destroyed during RTL popup tracking, cleanup does not mutate the
// view's layout direction before releasing the temporary retain.
func TestPopupMenuRTLViewDirectionSkipsRestoreAfterDestroy(t *testing.T) {
	load()
	withPool(func() {
		view := alloc("NSView")
		defer release(view)
		send(view, "setUserInterfaceLayoutDirection:", 0)

		b := &Backend{bySurface: make(map[id]*surface)}
		w := &window{b: b}
		s := &surface{w: w, view: view}
		b.bySurface[view] = s

		restore := b.withRTLViewDirection(s, view)

		// Destroy registration while keeping the test's own retain so we can inspect view.
		w.closed = true
		delete(b.bySurface, view)

		restore()
		if got := sendInt(view, "userInterfaceLayoutDirection"); got != 1 {
			t.Fatalf("layout direction mutated on closed surface: got %d, want 1", got)
		}
	})
}

// TestMenuIconImageCleanupPool exercises iconImage allocation and GC cleanup
// with an active autorelease pool on the cleanup goroutine (DARWIN-20 Pt 2).
func TestMenuIconImageCleanupPool(t *testing.T) {
	load()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	withPool(func() {
		ic := &driver.MenuIcon{PNG: png, Template: true}
		if img := iconImage(ic); img == 0 {
			t.Fatal("iconImage returned 0 for valid 1x1 PNG")
		}
	})
	runtime.GC()
	runtime.GC()
}
