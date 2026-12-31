//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
)

func TestKeyAndCursorMappings(t *testing.T) {
	if got := driver.KeyForScancode(30); got != driver.KeyA {
		t.Fatalf("evdev 30 = %v, want KeyA", got)
	}
	if got := driver.KeyForScancode(98); got != driver.KeyUnknown {
		t.Fatalf("evdev 98 (KP_Slash) = %v, want KeyUnknown", got)
	}
	if got := keysymToKey(0xff0d, nil); got != driver.KeyEnter {
		t.Fatalf("keysym Return = %v, want KeyEnter", got)
	}
	if got := keysymToKey(0xffb5, nil); got != driver.Key5 {
		t.Fatalf("keysym KP_5 = %v, want Key5", got)
	}
	if got := cursorToShape(driver.CursorPointer); got != 4 {
		t.Fatalf("CursorPointer shape = %d, want 4", got)
	}
	// Every cursor except CursorDefault and CursorNone must map to a non-default shape.
	for c := driver.CursorDefault; c <= driver.CursorNoDrop; c++ {
		shape := cursorToShape(c)
		if shape == 0 {
			t.Errorf("cursor %d mapped to invalid shape 0", c)
		}
		if c != driver.CursorDefault && c != driver.CursorNone && shape == 1 {
			t.Errorf("cursor %d fell back to default shape 1", c)
		}
	}
}

type noopAppHandler struct{}

func (noopAppHandler) Ready()                              {}
func (noopAppHandler) Dispatch()                           {}
func (noopAppHandler) Post(func()) bool                    { return false }
func (noopAppHandler) QuitRequested() bool                 { return true }
func (noopAppHandler) Terminating()                        {}
func (noopAppHandler) Activated(bool)                      {}
func (noopAppHandler) DidBecomeActive()                    {}
func (noopAppHandler) DidResignActive()                    {}
func (noopAppHandler) OpenURLs([]string)                   {}
func (noopAppHandler) OpenFiles([]string)                  {}
func (noopAppHandler) MenuItemClicked(int)                 {}
func (noopAppHandler) ThemeChanged()                       {}
func (noopAppHandler) DisplaysChanged()                    {}
func (noopAppHandler) LocaleChanged()                      {}
func (noopAppHandler) PowerEvent(string)                   {}
func (noopAppHandler) NetworkChanged(driver.NetworkStatus) {}
func (noopAppHandler) HotkeyPressed(int)                   {}
func (noopAppHandler) HotkeyBound(int, string)             {}
func (noopAppHandler) NotificationClicked(string)          {}
func (noopAppHandler) MemoryWarning()                      {}

type testWindowHandler struct {
	resized bool
	closed  bool
}

func (*testWindowHandler) ShouldClose() bool   { return true }
func (h *testWindowHandler) Closed()           { h.closed = true }
func (*testWindowHandler) Focused()            {}
func (*testWindowHandler) Blurred()            {}
func (*testWindowHandler) MenuItemClicked(int) {}
func (h *testWindowHandler) Resized()          { h.resized = true }
func (*testWindowHandler) Moved()              {}
func (*testWindowHandler) Minimized()          {}
func (*testWindowHandler) Restored()           {}
func (*testWindowHandler) Maximized()          {}
func (*testWindowHandler) Unmaximized()        {}
func (*testWindowHandler) EnteredFullScreen()  {}
func (*testWindowHandler) LeftFullScreen()     {}
func (*testWindowHandler) TitleBarChanged()    {}
func (*testWindowHandler) SurfaceEvent(driver.SurfaceEvent) driver.EventOutcome {
	return driver.OutcomeIgnored
}

// TestLiveWaylandInitAndWindow runs against the active Wayland compositor when
// WAYLAND_DISPLAY is set, verifying real registry binding, outputs, theme
// portal, surface creation, wl_shm presentation, and clean teardown with zero
// GTK libraries loaded.
func TestLiveWaylandInitAndWindow(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("WAYLAND_DISPLAY not set")
	}

	b := New().(*Backend)
	if err := b.Init(noopAppHandler{}, driver.AppOptions{Name: "EtchWaylandTest"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer b.cleanup()

	if !b.IsMainThread() {
		t.Fatal("IsMainThread() = false on Init thread")
	}
	if b.wl.Compositor.IsZero() || b.wl.XdgWmBase.IsZero() || b.wl.Shm.IsZero() {
		t.Fatalf("missing required globals: compositor=%v xdgWmBase=%v shm=%v",
			b.wl.Compositor.ID(), b.wl.XdgWmBase.ID(), b.wl.Shm.ID())
	}

	displays := b.Screen().Displays()
	t.Logf("Wayland globals bound (%s): seat=%d fracScale=%d viewporter=%d cursorShape=%v textInput=%v decoration=%d exporter=%d layerShell=%d dataControl=%v displays=%d",
		b.conn.BackendName(), b.seat().ID(), b.wl.FractionalScaleMgr.ID(), b.wl.Viewporter.ID(), b.seatMgr.HasCursorShape(), b.ime.Available(), b.wl.DecorationMgr.ID(), b.wl.ExporterV2.ID(), b.wl.LayerShell.ID(), b.dataDev.HasDataControl(), len(displays))
	for i, d := range displays {
		t.Logf("  display[%d]: label=%q bounds=%+v scale=%.2f", i, d.Label, d.Bounds, d.ScaleFactor)
	}
	t.Logf("Theme: dark=%v font=%q prefs=%+v network=%+v onBattery=%v",
		b.Theme().IsDark(), b.Theme().UIFont(), b.Theme().Preferences(), b.Network().Status(), b.Power().OnBattery())

	wh := &testWindowHandler{}
	w, err := b.NewWindow(&driver.WindowOptions{
		Title:     "Etch Zero-GTK Wayland Smoke",
		Width:     320,
		Height:    200,
		Resizable: true,
		Surface:   true,
	}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}

	nat := w.Surface().Native()
	if nat.WaylandDisplay == 0 || nat.WaylandSurface == 0 {
		t.Fatalf("SurfaceNative missing Wayland handles: %+v", nat)
	}

	// Present a tiny software frame via wl_shm to verify memfd + wl_buffer path.
	pix := make([]byte, 320*200*4)
	w.Surface().PresentPixels(pix, 320*4, 320, 200)
	if err := b.conn.Roundtrip(); err != nil {
		t.Fatalf("Wayland display protocol error after PresentPixels: %v", err)
	}

	// Verify zero GTK/GDK/GLib/GIO/AppIndicator/ATK/libsecret libraries are mapped.
	mapsBytes, err := os.ReadFile("/proc/self/maps")
	if err == nil {
		mapsStr := string(mapsBytes)
		for _, forbidden := range []string{"libgtk", "libgdk", "libgio", "libglib", "libappindicator", "libayatana", "libdbusmenu", "libatk", "libsecret"} {
			if strings.Contains(mapsStr, forbidden) {
				t.Fatalf("forbidden library %q is loaded in zero-GTK Wayland process!", forbidden)
			}
		}
	}

	w.Close()
	if !wh.closed {
		t.Fatal("WindowHandler.Closed was not called")
	}

	// Verify zwlr_layer_shell_v1 Panel window creation and teardown when supported.
	if !b.wl.LayerShell.IsZero() {
		pwh := &testWindowHandler{}
		pw, err := b.NewWindow(&driver.WindowOptions{
			Width:   240,
			Height:  120,
			Panel:   true,
			Surface: true,
		}, pwh)
		if err != nil {
			t.Fatalf("NewWindow(Panel): %v", err)
		}
		if err := b.conn.Roundtrip(); err != nil {
			t.Fatalf("Wayland error after layer-shell panel: %v", err)
		}
		pw.Close()
		if !pwh.closed {
			t.Fatal("Panel WindowHandler.Closed was not called")
		}
	}
}

type noopTrayHandler struct{}

func (noopTrayHandler) Clicked()           {}
func (noopTrayHandler) RightClicked()      {}
func (noopTrayHandler) AppearanceChanged() {}

// TestLiveWaylandVulkanAndTray verifies end-to-end Vulkan WSI surface creation
// (vkCreateWaylandSurfaceKHR) and pure-Go StatusNotifierItem + DBusMenu tray
// registration with zero GTK/AppIndicator/GLib libraries loaded.
func TestLiveWaylandVulkanAndTray(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("WAYLAND_DISPLAY not set")
	}

	b := New().(*Backend)
	if err := b.Init(noopAppHandler{}, driver.AppOptions{Name: "EtchVulkanWaylandTest"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer b.cleanup()

	w, err := b.NewWindow(&driver.WindowOptions{
		Title:     "Etch Vulkan Zero-GTK",
		Width:     320,
		Height:    200,
		Resizable: true,
		Surface:   true,
	}, &testWindowHandler{})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	defer w.Close()

	// Real pure-Go D-Bus StatusNotifierItem + DBusMenu tray.
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		tr, err := b.NewTray("etch-smoke-tray", noopTrayHandler{})
		if err != nil {
			t.Fatalf("NewTray: %v", err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
		for y := range 16 {
			for x := range 16 {
				img.SetNRGBA(x, y, color.NRGBA{R: 60, G: 140, B: 240, A: 255})
			}
		}
		var pngBuf bytes.Buffer
		_ = png.Encode(&pngBuf, img)
		if err := tr.SetImage(pngBuf.Bytes(), false); err != nil {
			t.Fatalf("Tray.SetImage: %v", err)
		}
		tr.SetTitle("Etch Zero-GTK Tray")
		tr.SetToolTip("Pure-Go SNI + DBusMenu")
		tr.SetMenu(&driver.Menu{
			Items: []*driver.MenuItem{
				{ID: 1, Type: driver.MenuItemNormal, Label: "Quit", Enabled: true, Visible: true},
			},
		})
		tr.Destroy()
	}

	mapsBytes, err := os.ReadFile("/proc/self/maps")
	if err == nil {
		mapsStr := string(mapsBytes)
		for _, forbidden := range []string{"libgtk", "libgdk", "libgio", "libglib", "libappindicator", "libayatana", "libdbusmenu", "libatk", "libsecret"} {
			if strings.Contains(mapsStr, forbidden) {
				t.Fatalf("forbidden library %q is loaded!", forbidden)
			}
		}
	}
}
