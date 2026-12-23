//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/wlx"
	wlglobals "ekesti.dev/wlx/globals"
	"ekesti.dev/wlx/proto/core"
	"ekesti.dev/wlx/proto/wlr"
	"ekesti.dev/wlx/proto/wp"
	wlxdg "ekesti.dev/wlx/proto/xdg"
	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/linux/xdg"
	"ekesti.dev/etch/sys/transfer"
)

func countReqs(fc *fakeCompositor, iface, name string, objID uint32) []fakeReq {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	var out []fakeReq
	for _, r := range fc.reqs {
		if (iface == "" || r.Iface == iface) && (name == "" || r.Name == name) && (objID == 0 || r.ObjID == objID) {
			out = append(out, r)
		}
	}
	return out
}

// --- Findings #2 & #10: Nested focusable flyouts preserve parent, deepest-first teardown, parent-grab check ---

func TestWindowAuditNestedFocusableFlyoutsPreserveParentAndOrder(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	topH := &stateWindowHandler{shouldClose: true}
	topIface, err := b.NewWindow(&driver.WindowOptions{Title: "Top", Width: 600, Height: 400, Surface: true}, topH)
	if err != nil {
		t.Fatalf("NewWindow top: %v", err)
	}
	top := topIface.(*window)
	roundtripOrFail(t, b)

	// Record a real interaction serial so focusable popups obtain explicit grabs.
	b.lastPressSerial = fc.nextSerial()

	aH := &stateWindowHandler{shouldClose: true}
	aIface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  top,
		Width:   220,
		Height:  180,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 10, Y: 10, Width: 40, Height: 24}, Focusable: true},
		Surface: true,
	}, aH)
	if err != nil {
		t.Fatalf("NewWindow flyout A: %v", err)
	}
	winA := aIface.(*window)
	roundtripOrFail(t, b)

	if !winA.hasGrab || winA.popupParent != top || winA.popupDepth() != 1 {
		t.Fatalf("flyout A state: hasGrab=%v parent=%v depth=%d, want (true, top, 1)", winA.hasGrab, winA.popupParent, winA.popupDepth())
	}

	// Open nested focusable flyout B parented to A: A MUST survive and B must grab.
	bH := &stateWindowHandler{shouldClose: true}
	bIface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  winA,
		Width:   180,
		Height:  140,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 200, Y: 10, Width: 20, Height: 24}, Focusable: true},
		Surface: true,
	}, bH)
	if err != nil {
		t.Fatalf("NewWindow nested flyout B: %v", err)
	}
	winB := bIface.(*window)
	roundtripOrFail(t, b)

	if winA.closed || winA.xdgPopup.IsZero() {
		t.Fatal("opening nested focusable flyout B destroyed its own parent flyout A")
	}
	if !winB.hasGrab || winB.popupParent != winA || winB.popupDepth() != 2 {
		t.Fatalf("flyout B state: hasGrab=%v parent=%v depth=%d, want (true, A, 2)", winB.hasGrab, winB.popupParent, winB.popupDepth())
	}
	if grabs := countReqs(fc, wlxdg.PopupInterface.Name, "grab", winB.xdgPopup.ID()); len(grabs) != 1 {
		t.Fatalf("flyout B grab count = %d, want 1", len(grabs))
	}

	// Open sibling focusable flyout C parented to A: B closes, A stays open, C sits on top of A.
	cH := &stateWindowHandler{shouldClose: true}
	cIface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  winA,
		Width:   160,
		Height:  120,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 200, Y: 40, Width: 20, Height: 24}, Focusable: true},
		Surface: true,
	}, cH)
	if err != nil {
		t.Fatalf("NewWindow sibling flyout C: %v", err)
	}
	winC := cIface.(*window)
	roundtripOrFail(t, b)

	if !winB.closed {
		t.Fatal("opening sibling flyout C did not close conflicting flyout B")
	}
	if winA.closed || winA.xdgPopup.IsZero() {
		t.Fatal("opening sibling flyout C destroyed parent flyout A")
	}
	if winC.popupParent != winA || !winC.hasGrab {
		t.Fatalf("flyout C state: parent=%v hasGrab=%v, want (A, true)", winC.popupParent, winC.hasGrab)
	}

	// Open unrelated focusable flyout D parented to top: must close C BEFORE A (deepest-first LIFO).
	dH := &stateWindowHandler{shouldClose: true}
	dIface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  top,
		Width:   190,
		Height:  130,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 120, Y: 10, Width: 40, Height: 24}, Focusable: true},
		Surface: true,
	}, dH)
	if err != nil {
		t.Fatalf("NewWindow unrelated flyout D: %v", err)
	}
	winD := dIface.(*window)
	roundtripOrFail(t, b)

	if !winC.closed || !winA.closed {
		t.Fatalf("expected C and A closed when opening unrelated D: C=%v A=%v", winC.closed, winA.closed)
	}
	if winD.closed || winD.xdgPopup.IsZero() {
		t.Fatal("flyout D did not stay alive")
	}
	fc.mu.Lock()
	stackLen := len(fc.popupStack)
	fc.mu.Unlock()
	if stackLen != 1 {
		t.Fatalf("popupStack len = %d, want 1", stackLen)
	}

	winD.Close()
	top.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

func TestWindowAuditPopupGrabRequiresGrabbingParent(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	topIface, err := b.NewWindow(&driver.WindowOptions{Title: "Top", Width: 600, Height: 400, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow top: %v", err)
	}
	top := topIface.(*window)
	roundtripOrFail(t, b)

	// Open a non-focusable (non-grabbing) popup P1.
	p1Iface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  top,
		Width:   220,
		Height:  160,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 20, Y: 20, Width: 40, Height: 20}, Focusable: false},
		Surface: true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow P1: %v", err)
	}
	p1 := p1Iface.(*window)
	roundtripOrFail(t, b)

	if p1.hasGrab {
		t.Fatal("non-focusable popup P1 unexpectedly recorded hasGrab=true")
	}

	// Even with a fresh press serial, a child popup under non-grabbing P1 MUST NOT call xdg_popup.grab.
	b.lastPressSerial = fc.nextSerial()

	p2Iface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  p1,
		Width:   160,
		Height:  120,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 10, Y: 10, Width: 20, Height: 20}, Focusable: true},
		Surface: true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow P2: %v", err)
	}
	p2 := p2Iface.(*window)
	roundtripOrFail(t, b)

	if p2.hasGrab {
		t.Fatal("focusable child P2 under non-grabbing parent P1 recorded hasGrab=true")
	}
	if grabs := countReqs(fc, wlxdg.PopupInterface.Name, "grab", p2.xdgPopup.ID()); len(grabs) != 0 {
		t.Fatalf("P2 issued %d xdg_popup.grab requests under non-grabbing parent, want 0", len(grabs))
	}

	// Close P2, then open a chrome popupMenu (and nested submenu) anchored to non-grabbing P1:
	// neither root menu nor submenu may issue xdg_popup.grab.
	p2.Close()
	roundtripOrFail(t, b)

	items := []*driver.MenuItem{
		{
			ID: 1, Type: driver.MenuItemSubmenu, Label: "More", Enabled: true, Visible: true,
			Submenu: &driver.Menu{
				Items: []*driver.MenuItem{
					{ID: 2, Type: driver.MenuItemNormal, Label: "Leaf", Enabled: true, Visible: true},
				},
			},
		},
	}
	pm := b.createPopupMenu(items, false, p1, nil, driver.Rect{X: 10, Y: 10, Width: 1, Height: 1})
	if pm == nil {
		t.Fatal("createPopupMenu returned nil")
	}
	roundtripOrFail(t, b)
	if pm.hasGrab {
		t.Fatal("chrome popupMenu under non-grabbing popup parent recorded hasGrab=true")
	}
	if grabs := countReqs(fc, wlxdg.PopupInterface.Name, "grab", pm.xdgPop.ID()); len(grabs) != 0 {
		t.Fatalf("chrome popupMenu issued %d xdg_popup.grab requests under non-grabbing parent, want 0", len(grabs))
	}

	pm.openSubmenu(0, false)
	roundtripOrFail(t, b)
	if pm.child == nil {
		t.Fatal("submenu did not open")
	}
	if pm.child.hasGrab {
		t.Fatal("chrome submenu under non-grabbing parent menu recorded hasGrab=true")
	}
	if grabs := countReqs(fc, wlxdg.PopupInterface.Name, "grab", pm.child.xdgPop.ID()); len(grabs) != 0 {
		t.Fatalf("chrome submenu issued %d xdg_popup.grab requests under non-grabbing parent, want 0", len(grabs))
	}

	pm.destroy()
	p1.Close()
	top.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Findings #3 & #4: Popup Hide -> Show recreates xdg_surface + xdg_popup; tray flyout keeps single toplevel ---

func TestWindowAuditPopupHideShowRecreatesXdgSurfaceAndPopup(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	topIface, err := b.NewWindow(&driver.WindowOptions{Title: "Top", Width: 600, Height: 400, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow top: %v", err)
	}
	top := topIface.(*window)
	roundtripOrFail(t, b)

	popH := &stateWindowHandler{shouldClose: false}
	popIface, err := b.NewWindow(&driver.WindowOptions{
		Parent:  top,
		Width:   200,
		Height:  150,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 30, Y: 30, Width: 40, Height: 20}},
		Surface: true,
	}, popH)
	if err != nil {
		t.Fatalf("NewWindow popup: %v", err)
	}
	pop := popIface.(*window)
	pop.Show()
	pix := make([]byte, 200*150*4)
	pop.PresentPixels(pix, 200*4, 200, 150)
	roundtripOrFail(t, b)

	origXdgID := pop.xdgSurface.ID()
	origPopID := pop.xdgPopup.ID()
	if origXdgID == 0 || origPopID == 0 {
		t.Fatalf("expected non-zero initial xdg_surface=%d and xdg_popup=%d", origXdgID, origPopID)
	}

	// Hide must destroy BOTH xdg_popup and xdg_surface (in reverse order) and unmap wl_surface.
	pop.Hide()
	roundtripOrFail(t, b)

	if !pop.xdgPopup.IsZero() || !pop.xdgSurface.IsZero() {
		t.Fatalf("after Hide(): xdgPopupZero=%v xdgSurfaceZero=%v, want both true", pop.xdgPopup.IsZero(), pop.xdgSurface.IsZero())
	}

	var popDestroyIdx, xdgDestroyIdx = -1, -1
	fc.mu.Lock()
	for i, r := range fc.reqs {
		if r.Iface == wlxdg.PopupInterface.Name && r.Name == "destroy" && r.ObjID == origPopID {
			popDestroyIdx = i
		}
		if r.Iface == wlxdg.SurfaceInterface.Name && r.Name == "destroy" && r.ObjID == origXdgID {
			xdgDestroyIdx = i
		}
	}
	fc.mu.Unlock()
	if popDestroyIdx < 0 || xdgDestroyIdx < 0 || popDestroyIdx >= xdgDestroyIdx {
		t.Fatalf("destroy order invalid: xdg_popup.destroy@%d, xdg_surface.destroy@%d", popDestroyIdx, xdgDestroyIdx)
	}

	// Show must construct a brand-new xdg_surface + xdg_popup pair and complete configure cleanly.
	pop.Show()
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if !pop.IsVisible() || !pop.configured {
		t.Fatalf("after Show(): visible=%v configured=%v, want (true, true)", pop.IsVisible(), pop.configured)
	}
	newXdgID := pop.xdgSurface.ID()
	newPopID := pop.xdgPopup.ID()
	if newXdgID == 0 || newXdgID == origXdgID {
		t.Fatalf("remap reused old xdg_surface ID %d (new=%d)", origXdgID, newXdgID)
	}
	if newPopID == 0 || newPopID == origPopID {
		t.Fatalf("remap did not create fresh xdg_popup ID (old=%d, new=%d)", origPopID, newPopID)
	}
	if calls := countReqs(fc, wlxdg.SurfaceInterface.Name, "get_popup", origXdgID); len(calls) != 1 {
		t.Fatalf("orig xdg_surface#%d get_popup count = %d, want 1", origXdgID, len(calls))
	}

	// Presenting after remap must work without any protocol violations.
	pop.PresentPixels(pix, 200*4, 200, 150)
	roundtripOrFail(t, b)

	pop.Close()
	top.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

func TestWindowAuditTrayFlyoutRemapPreservesSingleToplevel(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	// Tray-anchored flyout (Flyout != nil, Parent == nil) falls back to xdg_toplevel.
	trayIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "TrayFlyout",
		Width:   240,
		Height:  300,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 0, Y: 0, Width: 24, Height: 24}, Focusable: true},
		Surface: true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow tray flyout: %v", err)
	}
	w := trayIface.(*window)
	roundtripOrFail(t, b)

	if w.role != roleToplevel || w.xdgToplevel.IsZero() || !w.xdgPopup.IsZero() {
		t.Fatalf("tray flyout role=%v toplevelZero=%v popupZero=%v", w.role, w.xdgToplevel.IsZero(), w.xdgPopup.IsZero())
	}
	origXdgID := w.xdgSurface.ID()
	origTopID := w.xdgToplevel.ID()

	w.Show()
	pix := make([]byte, 240*300*4)
	w.PresentPixels(pix, 240*4, 240, 300)
	roundtripOrFail(t, b)

	w.Hide()
	roundtripOrFail(t, b)

	w.Show()
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	if w.xdgToplevel.ID() != origTopID {
		t.Fatalf("tray flyout remap replaced xdg_toplevel %d with %d", origTopID, w.xdgToplevel.ID())
	}
	if calls := countReqs(fc, wlxdg.SurfaceInterface.Name, "get_toplevel", origXdgID); len(calls) != 1 {
		t.Fatalf("xdg_surface#%d get_toplevel count = %d, want 1", origXdgID, len(calls))
	}

	w.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Finding #6: Hidden windows never attach/commit a non-null buffer before Show ---

func TestWindowAuditHiddenWindowNeverMapsBeforeShow(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wh := &stateWindowHandler{shouldClose: true}
	wIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "HiddenWindow",
		Width:   320,
		Height:  240,
		Surface: true,
	}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	surfID := w.surface.ID()
	roundtripOrFail(t, b)

	if !w.configured || w.visible {
		t.Fatalf("initial state: configured=%v visible=%v, want (true, false)", w.configured, w.visible)
	}

	// RequestFrame while hidden must NOT arm immediate timers or wl_surface.frame callbacks.
	w.RequestFrame(driver.FrameImmediate)
	w.RequestFrame(driver.FramePaced)
	w.WillPresent()
	roundtripOrFail(t, b)

	if w.frameImmediate || !w.frameCallback.IsZero() {
		t.Fatalf("hidden window armed frame pacing: immediate=%v cbZero=%v", w.frameImmediate, w.frameCallback.IsZero())
	}

	// Direct PresentPixels while hidden must queue in pendingShm and NEVER attach a non-null buffer.
	pix := make([]byte, 320*240*4)
	w.PresentPixels(pix, 320*4, 320, 240)
	w.FirstFrame()
	roundtripOrFail(t, b)

	if !w.hasPendingShm || w.firstFrameDone {
		t.Fatalf("hidden PresentPixels state: hasPendingShm=%v firstFrameDone=%v, want (true, false)", w.hasPendingShm, w.firstFrameDone)
	}
	for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
		if bufID := r.Args[0].(uint32); bufID != 0 {
			t.Fatalf("hidden window attached non-null buffer %d before Show()", bufID)
		}
	}

	// Calling Show() must flush the retained frame and map the surface cleanly.
	w.Show()
	roundtripOrFail(t, b)

	if !w.IsVisible() || w.hasPendingShm || !w.firstFrameDone {
		t.Fatalf("after Show(): visible=%v hasPendingShm=%v firstFrameDone=%v, want (true, false, true)",
			w.IsVisible(), w.hasPendingShm, w.firstFrameDone)
	}
	var nonNullAttaches int
	for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
		if bufID := r.Args[0].(uint32); bufID != 0 {
			nonNullAttaches++
		}
	}
	if nonNullAttaches == 0 {
		t.Fatal("Show() did not flush pending SHM buffer onto wl_surface")
	}

	w.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Finding #11: Role creation errors propagate from NewWindow and unwind partial resources ---

type failingMarshalTransport struct {
	coreBenchTransport
	failIface string
	failReq   string
	destroyed []string
}

func (t *failingMarshalTransport) Marshal(obj wlx.Object, opcode uint16, newIface *wlx.InterfaceDesc, newVersion uint32, args []wlx.Arg) (wlx.Object, error) {
	iface := obj.Interface()
	if iface != nil && int(opcode) < len(iface.Requests) {
		req := &iface.Requests[opcode]
		if iface.Name == t.failIface && req.Name == t.failReq {
			return wlx.Object{}, errors.New("injected protocol constructor error")
		}
		if req.IsDestructor {
			t.destroyed = append(t.destroyed, iface.Name)
		}
	}
	t.wireOps++
	var created wlx.Object
	if newIface != nil {
		t.nextID++
		created = wlx.NewObject(t, newIface, t.nextID, newVersion, 0, uint64(t.nextID))
	}
	return created, nil
}

func TestWindowAuditRoleCreationFailurePropagatesAndUnwinds(t *testing.T) {
	cases := []struct {
		name      string
		failIface string
		failReq   string
		makeOpts  func(parent *window) *driver.WindowOptions
		wantXdg   bool
	}{
		{
			name:      "GetToplevelFails",
			failIface: wlxdg.SurfaceInterface.Name,
			failReq:   "get_toplevel",
			makeOpts: func(*window) *driver.WindowOptions {
				return &driver.WindowOptions{Title: "FailTop", Width: 200, Height: 100}
			},
			wantXdg: true,
		},
		{
			name:      "GetLayerSurfaceFails",
			failIface: wlr.LayerShellV1Interface.Name,
			failReq:   "get_layer_surface",
			makeOpts: func(*window) *driver.WindowOptions {
				return &driver.WindowOptions{Panel: true, Width: 200, Height: 100}
			},
		},
		{
			name:      "CreatePositionerFails",
			failIface: wlxdg.WmBaseInterface.Name,
			failReq:   "create_positioner",
			makeOpts: func(p *window) *driver.WindowOptions {
				return &driver.WindowOptions{Parent: p, Width: 150, Height: 100, Flyout: &driver.Flyout{}}
			},
			wantXdg: true,
		},
		{
			name:      "GetPopupFails",
			failIface: wlxdg.SurfaceInterface.Name,
			failReq:   "get_popup",
			makeOpts: func(p *window) *driver.WindowOptions {
				return &driver.WindowOptions{Parent: p, Width: 150, Height: 100, Flyout: &driver.Flyout{}}
			},
			wantXdg: true,
		},
		{
			name:      "LayerGetPopupFails",
			failIface: wlr.LayerSurfaceV1Interface.Name,
			failReq:   "get_popup",
			makeOpts: func(p *window) *driver.WindowOptions {
				return &driver.WindowOptions{Parent: p, Width: 150, Height: 100, Flyout: &driver.Flyout{}}
			},
			wantXdg: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &failingMarshalTransport{
				coreBenchTransport: *newCoreBenchTransport(),
			}
			b := New().(*Backend)
			b.conn = tr
			b.wl = &wlglobals.Globals{
				Compositor:         core.CompositorFromObject(wlx.NewObject(tr, &core.CompositorInterface, 2, 6, 0, 2)),
				Shm:                core.ShmFromObject(wlx.NewObject(tr, &core.ShmInterface, 3, 1, 0, 3)),
				Viewporter:         wp.ViewporterFromObject(wlx.NewObject(tr, &wp.ViewporterInterface, 4, 1, 0, 4)),
				FractionalScaleMgr: wp.FractionalScaleManagerV1FromObject(wlx.NewObject(tr, &wp.FractionalScaleManagerV1Interface, 5, 1, 0, 5)),
				XdgWmBase:          wlxdg.WmBaseFromObject(wlx.NewObject(tr, &wlxdg.WmBaseInterface, 6, 6, 0, 6)),
				LayerShell:         wlr.LayerShellV1FromObject(wlx.NewObject(tr, &wlr.LayerShellV1Interface, 7, 4, 0, 7)),
			}

			var parent *window
			if tc.name == "LayerGetPopupFails" {
				pIface, err := b.NewWindow(&driver.WindowOptions{Panel: true, Width: 300, Height: 200}, &stateWindowHandler{})
				if err != nil {
					t.Fatalf("create layer parent: %v", err)
				}
				parent = pIface.(*window)
			} else if tc.name == "CreatePositionerFails" || tc.name == "GetPopupFails" {
				pIface, err := b.NewWindow(&driver.WindowOptions{Title: "Parent", Width: 300, Height: 200}, &stateWindowHandler{})
				if err != nil {
					t.Fatalf("create toplevel parent: %v", err)
				}
				parent = pIface.(*window)
			}
			baseWinCount := len(b.windows)
			tr.destroyed = nil
			tr.failIface = tc.failIface
			tr.failReq = tc.failReq

			wh := &stateWindowHandler{shouldClose: true}
			win, err := b.NewWindow(tc.makeOpts(parent), wh)
			if err == nil || win != nil {
				t.Fatalf("NewWindow = (%v, %v), want (nil, non-nil error)", win, err)
			}
			if len(b.windows) != baseWinCount {
				t.Fatalf("b.windows leaked failed window: got %d, want %d", len(b.windows), baseWinCount)
			}
			if wh.closed {
				t.Fatal("failed NewWindow emitted spurious Closed() callback")
			}
			if !slices.Contains(tr.destroyed, core.SurfaceInterface.Name) {
				t.Fatalf("failed NewWindow did not destroy wl_surface; destroyed=%v", tr.destroyed)
			}
			if tc.wantXdg && !slices.Contains(tr.destroyed, wlxdg.SurfaceInterface.Name) {
				t.Fatalf("failed NewWindow did not destroy xdg_surface; destroyed=%v", tr.destroyed)
			}
		})
	}
}

// --- Finding #18: Fractional scale disabled without usable viewport & clamped on wl_surface < v3 ---

func TestWindowAuditScalingWithoutViewportAndOldSurfaceVersion(t *testing.T) {
	t.Run("NoViewportUsesConsistentIntegerScale", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)
		// Simulate compositor advertising fractional_scale without wp_viewporter.
		b.wl.Viewporter = wp.Viewporter{}

		wIface, err := b.NewWindow(&driver.WindowOptions{Title: "NoVP", Width: 102, Height: 80, Surface: true}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		roundtripOrFail(t, b)

		if !w.viewport.IsZero() || !w.fractionalScale.IsZero() {
			t.Fatalf("without viewporter: vpZero=%v fsZero=%v, want both true", w.viewport.IsZero(), w.fractionalScale.IsZero())
		}
		fc.mu.Lock()
		fsID := fc.fracScaleBySurf[w.surface.ID()]
		fc.mu.Unlock()
		if fsID != 0 {
			t.Fatalf("window requested wp_fractional_scale_v1 (%d) despite missing wp_viewport", fsID)
		}

		w.updateScale(1.5)
		roundtripOrFail(t, b)
		if _, _, sc := w.Size(); sc != 2.0 {
			t.Fatalf("scale without viewport after 1.5 = %v, want integer 2.0", sc)
		}
		// LINUX-01: set_buffer_scale must be deferred until a matching buffer attaches.
		if bsReqs := countReqs(fc, core.SurfaceInterface.Name, "set_buffer_scale", w.surface.ID()); len(bsReqs) != 0 {
			t.Fatalf("set_buffer_scale emitted prematurely before buffer attach: %+v", bsReqs)
		}

		// Presenting a matching scale-2 buffer (204x160) emits set_buffer_scale(2) atomically.
		w.Show()
		pix := make([]byte, 204*160*4)
		w.PresentPixels(pix, 204*4, 204, 160)
		roundtripOrFail(t, b)
		bsReqs := countReqs(fc, core.SurfaceInterface.Name, "set_buffer_scale", w.surface.ID())
		if len(bsReqs) == 0 || bsReqs[len(bsReqs)-1].Args[0].(int32) != 2 {
			t.Fatalf("expected wl_surface.set_buffer_scale(2) with matching buffer attach, got %+v", bsReqs)
		}

		// Chrome layer without viewport must also clamp scale to integer so canvas pixels match buffer_scale.
		var cl chromeLayer
		cl.surface = w.surface
		c := cl.acquireCanvas(102, 40, 1.5, true)
		if c.scale != 2.0 || c.pw != 204 || c.ph != 80 {
			t.Fatalf("chrome canvas without viewport: scale=%v size=%dx%d, want (2, 204x80)", c.scale, c.pw, c.ph)
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("SurfaceV2ClampsScaleToOne", func(t *testing.T) {
		tr := newCoreBenchTransport()
		b := New().(*Backend)
		b.conn = tr
		b.wl = &wlglobals.Globals{
			Compositor: core.CompositorFromObject(wlx.NewObject(tr, &core.CompositorInterface, 2, 2, 0, 2)),
		}
		surfV2 := core.SurfaceFromObject(wlx.NewObject(tr, &core.SurfaceInterface, 20, 2, 0, 20))
		w := &window{
			b:          b,
			surface:    surfV2,
			width:      300,
			height:     200,
			scale:      1.0,
			configured: true,
			visible:    true,
			outputs:    map[uint32]bool{},
		}
		opsBefore := tr.wireOps
		w.updateScale(2.0)
		if _, _, sc := w.Size(); sc != 1.0 {
			t.Fatalf("wl_surface v2 scale = %v, want 1.0", sc)
		}
		if tr.wireOps != opsBefore {
			t.Fatalf("wl_surface v2 emitted %d wire ops on scale change, want 0", tr.wireOps-opsBefore)
		}
		if sc := chromeScaleFor(b, w); sc != 1.0 {
			t.Fatalf("chromeScaleFor(compositor v2) = %v, want 1.0", sc)
		}
		var cl chromeLayer
		cl.surface = surfV2
		c := cl.acquireCanvas(100, 30, 2.0, true)
		if c.scale != 1.0 || c.pw != 100 || c.ph != 30 {
			t.Fatalf("chrome canvas on wl_surface v2: scale=%v size=%dx%d, want (1, 100x30)", c.scale, c.pw, c.ph)
		}
	})
}

// --- Finding #19: Configure axes resolved independently + constrained popup menu width honored ---

func TestWindowAuditConfigureAxesIndependentAndPopupConstrainedWidth(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	// 1. Toplevel configure with (800, 0) then (0, 600).
	topIface, err := b.NewWindow(&driver.WindowOptions{Title: "AxesTop", Width: 400, Height: 300, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow top: %v", err)
	}
	top := topIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	xs := fc.surfXdg[top.surface.ID()]
	fc.mu.Unlock()

	_ = fc.sendEvent(xs.toplevelID, &wlxdg.ToplevelInterface, "configure", int32(800), int32(0), []uint32{wlxdg.ToplevelStateActivated})
	_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
	roundtripOrFail(t, b)
	if gw, gh, _ := top.Size(); gw != 800 || gh != 300 {
		t.Fatalf("toplevel configure(800, 0) -> %.0fx%.0f, want 800x300", gw, gh)
	}

	_ = fc.sendEvent(xs.toplevelID, &wlxdg.ToplevelInterface, "configure", int32(0), int32(600), []uint32{wlxdg.ToplevelStateActivated})
	_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
	roundtripOrFail(t, b)
	if gw, gh, _ := top.Size(); gw != 800 || gh != 600 {
		t.Fatalf("toplevel configure(0, 600) -> %.0fx%.0f, want 800x600", gw, gh)
	}

	// 2. Layer-shell configure with (500, 0) then (0, 250).
	panelIface, err := b.NewWindow(&driver.WindowOptions{Panel: true, Width: 320, Height: 200, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow panel: %v", err)
	}
	panel := panelIface.(*window)
	roundtripOrFail(t, b)

	fc.mu.Lock()
	lsID := fc.surfLayer[panel.surface.ID()]
	fc.mu.Unlock()
	_ = fc.sendEvent(lsID, &wlr.LayerSurfaceV1Interface, "configure", fc.nextSerial(), uint32(500), uint32(0))
	roundtripOrFail(t, b)
	if gw, gh, _ := panel.Size(); gw != 500 || gh != 200 {
		t.Fatalf("layer configure(500, 0) -> %.0fx%.0f, want 500x200", gw, gh)
	}
	_ = fc.sendEvent(lsID, &wlr.LayerSurfaceV1Interface, "configure", fc.nextSerial(), uint32(0), uint32(250))
	roundtripOrFail(t, b)
	if gw, gh, _ := panel.Size(); gw != 500 || gh != 250 {
		t.Fatalf("layer configure(0, 250) -> %.0fx%.0f, want 500x250", gw, gh)
	}

	// 3. Chrome popupMenu constrained narrower than its desired width.
	items := []*driver.MenuItem{
		{ID: 1, Type: driver.MenuItemNormal, Label: "A Very Long Menu Item Label That Exceeds Narrow Constraints", Accelerator: "Ctrl+Shift+P", Enabled: true, Visible: true},
		{ID: 2, Type: driver.MenuItemSeparator, Visible: true},
		{ID: 3, Type: driver.MenuItemSubmenu, Label: "Nested Submenu Entry", Enabled: true, Visible: true, Submenu: &driver.Menu{Items: []*driver.MenuItem{{ID: 4, Label: "X", Enabled: true, Visible: true}}}},
	}
	pm := b.createPopupMenu(items, false, top, nil, driver.Rect{X: 10, Y: 10, Width: 1, Height: 1})
	if pm == nil {
		t.Fatal("createPopupMenu returned nil")
	}
	roundtripOrFail(t, b)

	origW := pm.width
	if origW <= 120 {
		t.Fatalf("expected wide natural popup width > 120, got %d", origW)
	}
	_ = fc.sendEvent(pm.xdgPop.ID(), &wlxdg.PopupInterface, "configure", int32(0), int32(0), int32(96), int32(80))
	_ = fc.sendEvent(pm.layer.xdgSurf.ID(), &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
	roundtripOrFail(t, b)

	if pm.width != 96 || pm.height != 80 {
		t.Fatalf("constrained popupMenu size = %dx%d, want 96x80", pm.width, pm.height)
	}
	if pm.layer.canvas == nil || pm.layer.canvas.w != 96 || pm.layer.canvas.h != 80 {
		t.Fatalf("constrained popupMenu canvas = %+v, want 96x80", pm.layer.canvas)
	}

	pm.destroy()
	panel.Close()
	top.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Finding #21 & #22: Chrome destroy clears touch routing + Touch move/resize passes touch serial ---

func TestWindowAuditChromeDestroyClearsTouchAndTouchSerialMoveResize(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)
	// Force fallback CSD titlebar (as on GNOME/Mutter without decoration manager).
	b.wl.DecorationMgr = wlxdg.DecorationManagerV1{}

	wIface, err := b.NewWindow(&driver.WindowOptions{
		Title:     "CSDTouch",
		Width:     480,
		Height:    320,
		Resizable: true,
		Movable:   true,
		Surface:   true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow CSD: %v", err)
	}
	w := wIface.(*window)
	w.Show()
	roundtripOrFail(t, b)

	if w.csdBar == nil || w.csdBar.layer.surface.IsZero() {
		t.Fatal("expected fallback csdTitleBar to be created and visible")
	}

	// Finding #22: set a stale mouse serial, then touch-down on CSD titlebar center and resize corner.
	b.lastButtonSerial = 111
	fc.mu.Lock()
	touchID := fc.touchID
	fc.mu.Unlock()
	if touchID == 0 {
		t.Fatal("Backend did not bind wl_touch")
	}

	const touchMoveSerial uint32 = 777
	_ = fc.sendEvent(touchID, &core.TouchInterface, "down", touchMoveSerial, uint32(10), w.csdBar.layer.surface.ID(), int32(1), 240.0, 18.0)
	_ = fc.sendEvent(touchID, &core.TouchInterface, "frame")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	moveReqs := countReqs(fc, wlxdg.ToplevelInterface.Name, "move", w.xdgToplevel.ID())
	if len(moveReqs) != 1 || moveReqs[0].Args[1].(uint32) != touchMoveSerial {
		t.Fatalf("touch CSD move requests = %+v, want 1 move with serial %d", moveReqs, touchMoveSerial)
	}
	_ = fc.sendEvent(touchID, &core.TouchInterface, "up", fc.nextSerial(), uint32(12), int32(1))
	_ = fc.sendEvent(touchID, &core.TouchInterface, "frame")
	roundtripOrFail(t, b)

	const touchResizeSerial uint32 = 888
	_ = fc.sendEvent(touchID, &core.TouchInterface, "down", touchResizeSerial, uint32(20), w.csdBar.layer.surface.ID(), int32(2), 1.0, 1.0)
	_ = fc.sendEvent(touchID, &core.TouchInterface, "frame")
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)

	resizeReqs := countReqs(fc, wlxdg.ToplevelInterface.Name, "resize", w.xdgToplevel.ID())
	if len(resizeReqs) != 1 || resizeReqs[0].Args[1].(uint32) != touchResizeSerial {
		t.Fatalf("touch CSD resize requests = %+v, want 1 resize with serial %d", resizeReqs, touchResizeSerial)
	}

	// Finding #21: while slot 2 touch is STILL active on w.csdBar, destroy w.csdBar and verify touch state clears.
	if !b.hasChromeTouch || b.chromeTouchSurf != w.csdBar {
		t.Fatalf("expected active chrome touch on csdBar, got has=%v surf=%v", b.hasChromeTouch, b.chromeTouchSurf)
	}
	bar := w.csdBar
	w.csdBar = nil
	bar.destroy()

	if b.hasChromeTouch || b.chromeTouchSurf != nil || b.chromeTouchSlot != 0 {
		t.Fatalf("chromeLayer.destroy left stale touch routing: has=%v surf=%v slot=%d",
			b.hasChromeTouch, b.chromeTouchSurf, b.chromeTouchSlot)
	}

	// Subsequent motion/up for the orphaned touch slot must be ignored safely.
	_ = fc.sendEvent(touchID, &core.TouchInterface, "motion", uint32(25), int32(2), 30.0, 10.0)
	_ = fc.sendEvent(touchID, &core.TouchInterface, "up", fc.nextSerial(), uint32(30), int32(2))
	_ = fc.sendEvent(touchID, &core.TouchInterface, "frame")
	roundtripOrFail(t, b)

	w.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Findings #27 & #7: SetTextInput client switch cancels marked text & bumps generation; SetDropFormats ---

type auditTextClient struct {
	marked     string
	hasMark    bool
	unmarkCnt  int
	clearCalls int
}

func (c *auditTextClient) Selection() driver.TextSelection { return driver.TextSelection{} }
func (c *auditTextClient) MarkedRange() (driver.TextRange, bool) {
	if !c.hasMark {
		return driver.TextRange{}, false
	}
	return driver.TextRange{Start: 0, End: len(c.marked)}, true
}
func (c *auditTextClient) TextForRange(driver.TextRange) (string, driver.TextRange) {
	return c.marked, driver.TextRange{Start: 0, End: len(c.marked)}
}
func (c *auditTextClient) ReplaceText(_ *driver.TextRange, text string) {
	c.marked = text
	c.hasMark = false
}
func (c *auditTextClient) SetMarkedText(_ *driver.TextRange, text string, _ driver.TextRange) {
	c.marked = text
	c.hasMark = text != ""
	if text == "" {
		c.clearCalls++
	}
}
func (c *auditTextClient) UnmarkText() {
	c.hasMark = false
	c.unmarkCnt++
}
func (c *auditTextClient) BoundsForRange(driver.TextRange) (geom.RectF, driver.TextRange, bool) {
	return geom.RectF{}, driver.TextRange{}, false
}
func (c *auditTextClient) IndexForPoint(float64, float64) (int, bool) { return 0, false }

func TestWindowAuditSetTextInputSwitchAndSetDropFormats(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	wIface, err := b.NewWindow(&driver.WindowOptions{Title: "IMEAndDrop", Width: 400, Height: 300, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	roundtripOrFail(t, b)

	clientA := &auditTextClient{marked: "nihao", hasMark: true}
	clientB := &auditTextClient{}

	w.SetTextInput(driver.TextInputState{Active: true, Client: clientA})
	gen1 := w.textInputGen
	if gen1 == 0 {
		t.Fatal("expected textInputGen to increment on activation")
	}
	b.textInputFocus = w
	b.imeComposing = true

	// Switching from clientA to clientB must cancel marked text on clientA, bump textInputGen, and clear imeComposing.
	w.SetTextInput(driver.TextInputState{Active: true, Client: clientB})
	if clientA.hasMark || clientA.clearCalls != 1 || clientA.unmarkCnt != 1 {
		t.Fatalf("previous clientA marked text not cancelled on switch: hasMark=%v clearCalls=%d unmarkCnt=%d",
			clientA.hasMark, clientA.clearCalls, clientA.unmarkCnt)
	}
	if w.textInputGen <= gen1 {
		t.Fatalf("textInputGen did not advance on client switch: before=%d after=%d", gen1, w.textInputGen)
	}
	if b.imeComposing {
		t.Fatal("imeComposing remained true after switching text client")
	}

	// SetDropFormats must store an isolated copy and clear on empty slice.
	in := []transfer.Format{transfer.Text, transfer.FileList}
	w.SetDropFormats(in)
	in[0] = transfer.HTML
	if !slices.Equal(w.dropFormats, []transfer.Format{transfer.Text, transfer.FileList}) {
		t.Fatalf("SetDropFormats stored %v, want [text filelist]", w.dropFormats)
	}
	w.SetDropFormats(nil)
	if w.dropFormats != nil {
		t.Fatalf("SetDropFormats(nil) left %v", w.dropFormats)
	}

	w.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- Finding #55: Window controls created and updated when portal button-layout arrives after startup ---

func startAuditPrivateBus(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not in PATH")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "bus")
	cfgPath := filepath.Join(dir, "session.conf")
	cfg := fmt.Sprintf(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`, sock)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("write dbus config: %v", err)
	}
	cmd := exec.Command(bin, "--config-file="+cfgPath, "--nofork", "--nopidfile", "--print-address=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("dbus-daemon stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	addrCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		addrCh <- strings.TrimSpace(line)
	}()
	select {
	case addr := <-addrCh:
		return addr
	case err := <-errCh:
		t.Fatalf("read dbus-daemon address: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for dbus-daemon address")
	}
	return ""
}

type titleBarSpyHandler struct {
	stateWindowHandler
	tbMu      sync.Mutex
	tbChanges int
}

func (h *titleBarSpyHandler) TitleBarChanged() {
	h.tbMu.Lock()
	h.tbChanges++
	h.tbMu.Unlock()
}

func (h *titleBarSpyHandler) titleBarChanges() int {
	h.tbMu.Lock()
	defer h.tbMu.Unlock()
	return h.tbChanges
}

func TestWindowAuditTitleBarControlsCreatedWhenPortalLayoutArrivesLate(t *testing.T) {
	t.Setenv("XDG_CURRENT_DESKTOP", "GNOME")
	t.Setenv("XDG_SESSION_DESKTOP", "gnome")

	busAddr := startAuditPrivateBus(t)
	portalConn, err := dbus.Dial(busAddr)
	if err != nil {
		t.Fatalf("dbus.Dial: %v", err)
	}
	t.Cleanup(func() { _ = portalConn.Close() })
	if err := portalConn.Auth(nil); err != nil {
		t.Fatalf("dbus Auth: %v", err)
	}
	if err := portalConn.Hello(); err != nil {
		t.Fatalf("dbus Hello: %v", err)
	}

	readAllEntered := make(chan struct{}, 1)
	readAllRelease := make(chan struct{})
	if err := portalConn.ExportMethodTable(map[string]any{
		"ReadAll": func([]string) (map[string]map[string]dbus.Variant, *dbus.Error) {
			select {
			case readAllEntered <- struct{}{}:
			default:
			}
			<-readAllRelease
			return map[string]map[string]dbus.Variant{
				xdg.AppearanceSettingsNS: {"color-scheme": dbus.MakeVariant(uint32(1))},
				xdg.GnomeWMSettingsNS:    {"button-layout": dbus.MakeVariant(":minimize,maximize,close")},
			}, nil
		},
	}, xdg.PortalPath, xdg.SettingsPortalIface); err != nil {
		t.Fatalf("ExportMethodTable: %v", err)
	}
	reply, err := portalConn.RequestName(xdg.PortalDest, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName(%s) = (%v, %v)", xdg.PortalDest, reply, err)
	}

	fc := startFakeCompositor(t)
	// Point Backend at our isolated fake portal D-Bus after startFakeCompositor cleared it.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", busAddr)
	b := withFakeBackend(t, fc, nil)

	select {
	case <-readAllEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for portal Settings.ReadAll warmup")
	}

	wh := &titleBarSpyHandler{stateWindowHandler: stateWindowHandler{shouldClose: true}}
	wIface, err := b.NewWindow(&driver.WindowOptions{
		Title:         "LateButtons",
		Width:         600,
		Height:        400,
		TitleBarStyle: "hidden",
		Surface:       true,
	}, wh)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	w := wIface.(*window)
	w.Show()
	roundtripOrFail(t, b)

	// During portal warmup, button-layout is empty so w.controls starts nil.
	if w.controls != nil {
		t.Fatalf("expected w.controls == nil during portal warmup, got %+v", w.controls)
	}
	w.SetWindowButtonsTheme("dark")

	// Release portal warmup and step main loop so onPortalSettingChanged runs.
	close(readAllRelease)
	deadline := time.Now().Add(3 * time.Second)
	for w.controls == nil && time.Now().Before(deadline) {
		if err := b.stepLoop(); err != nil {
			t.Fatalf("stepLoop: %v", err)
		}
	}
	roundtripOrFail(t, b)

	if w.controls == nil {
		t.Fatal("w.controls remained nil after portal button-layout arrived")
	}
	if !slices.Equal(w.controls.buttons, []string{winBtnMinimize, winBtnMaximize, winBtnClose}) {
		t.Fatalf("w.controls.buttons = %v, want [minimize maximize close]", w.controls.buttons)
	}
	if w.controls.themeSource != "dark" {
		t.Fatalf("w.controls.themeSource = %q, want dark (preserved across late init)", w.controls.themeSource)
	}
	if tb := w.TitleBar(); tb.Right <= 0 || tb.Height <= 0 {
		t.Fatalf("w.TitleBar() = %+v, want positive Right and Height", tb)
	}
	if wh.titleBarChanges() < 1 {
		t.Fatalf("TitleBarChanged count = %d, want >= 1", wh.titleBarChanges())
	}

	// Clearing button-layout via live SettingChanged must destroy w.controls and notify TitleBarChanged.
	prevChanges := wh.titleBarChanges()
	if err := portalConn.Emit(xdg.PortalPath, xdg.SettingsPortalIface+".SettingChanged",
		xdg.GnomeWMSettingsNS, "button-layout", dbus.MakeVariant(":")); err != nil {
		t.Fatalf("Emit SettingChanged: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for w.controls != nil && time.Now().Before(deadline) {
		if err := b.stepLoop(); err != nil {
			t.Fatalf("stepLoop after clear: %v", err)
		}
	}
	roundtripOrFail(t, b)

	if w.controls != nil {
		t.Fatal("w.controls was not destroyed when portal button-layout became empty")
	}
	if tb := w.TitleBar(); tb != (driver.TitleBar{}) {
		t.Fatalf("w.TitleBar() after empty layout = %+v, want zero", tb)
	}
	if wh.titleBarChanges() <= prevChanges {
		t.Fatalf("TitleBarChanged did not fire when controls were removed: before=%d after=%d", prevChanges, wh.titleBarChanges())
	}

	w.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// --- LINUX-01 & LINUX-13 Pt 4: Atomic buffer-coupled commit gate & safe syncCSD ---

func TestWindowAuditDeferredBufferScaleAndGeometryCommitGate(t *testing.T) {
	t.Run("NoScaleCommitBeforeResizedBufferAttach", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)
		// Force core set_buffer_scale path (no wp_viewporter), where committing
		// set_buffer_scale(2) against an odd-sized 101x81 buffer triggers
		// fatal wl_surface::invalid_size (error 2).
		b.wl.Viewporter = wp.Viewporter{}

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:     "OddScale",
			Width:     101,
			Height:    81,
			Resizable: false,
			Surface:   true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		surfID := w.surface.ID()
		w.Show()

		// Map initial odd-sized buffer at scale 1.
		pix1x := make([]byte, 101*81*4)
		w.PresentPixels(pix1x, 101*4, 101, 81)
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)

		commitsBeforeScale := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		scalesBefore := len(countReqs(fc, core.SurfaceInterface.Name, "set_buffer_scale", surfID))

		// Transition to scale 2 while the 101x81 buffer is still attached on compositor.
		w.updateScale(2.0)

		// Exercise every operation that previously issued bare wl_surface.commit:
		// none may emit set_buffer_scale(2) or commit wl_surface before a 202x162 buffer attaches.
		w.RequestFrame(driver.FramePaced)
		w.SetInputRegion([]driver.Rect{{X: 0, Y: 0, Width: 50, Height: 50}})
		w.SetIgnoreMouseEvents(true)
		w.SetIgnoreMouseEvents(false)
		w.SetContentBounds(driver.Rect{Width: 101, Height: 81})
		w.SetMinimumSize(driver.Size{Width: 100, Height: 80})
		w.syncCSD()
		roundtripOrFail(t, b)

		if got := len(countReqs(fc, core.SurfaceInterface.Name, "set_buffer_scale", surfID)); got != scalesBefore {
			t.Fatalf("set_buffer_scale emitted before resized buffer attach: before=%d after=%d", scalesBefore, got)
		}
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got != commitsBeforeScale {
			t.Fatalf("bare wl_surface.commit emitted while scale change pending: before=%d after=%d", commitsBeforeScale, got)
		}
		fc.assertNoViolations(t)

		// Even if a stale odd-sized 1x frame arrives before the 2x frame, we must
		// NOT emit set_buffer_scale(2) against the odd buffer.
		w.PresentPixels(pix1x, 101*4, 101, 81)
		roundtripOrFail(t, b)
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "set_buffer_scale", surfID)); got != scalesBefore {
			t.Fatalf("set_buffer_scale(2) emitted against odd 101x81 buffer: before=%d after=%d", scalesBefore, got)
		}
		fc.assertNoViolations(t)

		// Presenting the matching 202x162 buffer emits set_buffer_scale(2) atomically
		// immediately before attach + commit.
		pix2x := make([]byte, 202*162*4)
		w.PresentPixels(pix2x, 202*4, 202, 162)
		roundtripOrFail(t, b)

		fc.mu.Lock()
		scaleIdx, attachIdx, commitIdx := -1, -1, -1
		for i, r := range fc.reqs {
			if r.Iface != core.SurfaceInterface.Name || r.ObjID != surfID {
				continue
			}
			switch r.Name {
			case "set_buffer_scale":
				if r.Args[0].(int32) == 2 {
					scaleIdx = i
				}
			case "attach":
				if scaleIdx >= 0 && r.Args[0].(uint32) != 0 {
					attachIdx = i
				}
			case "commit":
				if attachIdx >= 0 && commitIdx < 0 {
					commitIdx = i
				}
			}
		}
		fc.mu.Unlock()
		if scaleIdx < 0 || attachIdx < 0 || commitIdx < 0 || !(scaleIdx < attachIdx && attachIdx < commitIdx) {
			t.Fatalf("expected atomic set_buffer_scale(2) -> attach -> commit, got indices scale=%d attach=%d commit=%d",
				scaleIdx, attachIdx, commitIdx)
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("SyncCSDParentCommitSafeWithAndWithoutPendingResize", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:     "CSDRuntimeToggle",
			Width:     400,
			Height:    300,
			Resizable: true,
			Surface:   true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		surfID := w.surface.ID()
		xdgID := w.xdgSurface.ID()
		w.Show()
		pix := make([]byte, 400*300*4)
		w.PresentPixels(pix, 400*4, 400, 300)
		roundtripOrFail(t, b)

		fc.mu.Lock()
		xs := fc.surfXdg[surfID]
		fc.mu.Unlock()

		// 1. Runtime SSD -> CSD toggle with NO content resize (total height = 300 + csdTitleBarHeight):
		//    syncCSD must apply window geometry and commit parent so subsurface position takes effect.
		commitsBefore := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		geomsBefore := len(countReqs(fc, wlxdg.SurfaceInterface.Name, "set_window_geometry", xdgID))
		_ = fc.sendEvent(w.decoration.ID(), &wlxdg.ToplevelDecorationV1Interface, "configure", uint32(wlxdg.ToplevelDecorationV1ModeClientSide))
		_ = fc.sendEvent(xs.toplevelID, &wlxdg.ToplevelInterface, "configure", int32(400), int32(300+csdTitleBarHeight), []uint32{wlxdg.ToplevelStateActivated})
		_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)

		geomsAfter := countReqs(fc, wlxdg.SurfaceInterface.Name, "set_window_geometry", xdgID)
		if len(geomsAfter) <= geomsBefore {
			t.Fatalf("runtime CSD toggle without resize did not emit set_window_geometry: before=%d after=%d", geomsBefore, len(geomsAfter))
		}
		lastGeom := geomsAfter[len(geomsAfter)-1]
		if lastGeom.Args[1].(int32) != -int32(csdTitleBarHeight) || lastGeom.Args[3].(int32) != int32(300+csdTitleBarHeight) {
			t.Fatalf("CSD set_window_geometry = %+v, want y=%d h=%d", lastGeom.Args, -csdTitleBarHeight, 300+csdTitleBarHeight)
		}
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got <= commitsBefore {
			t.Fatalf("runtime CSD toggle without resize did not commit parent surface: before=%d after=%d", commitsBefore, got)
		}

		// 2. Runtime CSD -> SSD toggle WITH a content resize (400x300 -> 500x350):
		//    must NOT emit set_window_geometry or bare parent commit until resized buffer attaches.
		commitsBefore = len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		geomsBefore = len(countReqs(fc, wlxdg.SurfaceInterface.Name, "set_window_geometry", xdgID))
		_ = fc.sendEvent(w.decoration.ID(), &wlxdg.ToplevelDecorationV1Interface, "configure", uint32(wlxdg.ToplevelDecorationV1ModeServerSide))
		_ = fc.sendEvent(xs.toplevelID, &wlxdg.ToplevelInterface, "configure", int32(500), int32(350), []uint32{wlxdg.ToplevelStateActivated})
		_ = fc.sendEvent(xs.xdgSurfID, &wlxdg.SurfaceInterface, "configure", fc.nextSerial())
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)

		if got := len(countReqs(fc, wlxdg.SurfaceInterface.Name, "set_window_geometry", xdgID)); got != geomsBefore {
			t.Fatalf("resized CSD toggle emitted set_window_geometry before buffer attach: before=%d after=%d", geomsBefore, got)
		}
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got != commitsBefore {
			t.Fatalf("resized CSD toggle emitted bare parent commit before buffer attach: before=%d after=%d", commitsBefore, got)
		}

		// Presenting the resized 500x350 buffer commits geometry + buffer atomically.
		pix2 := make([]byte, 500*350*4)
		w.PresentPixels(pix2, 500*4, 500, 350)
		roundtripOrFail(t, b)
		geomsAfter = countReqs(fc, wlxdg.SurfaceInterface.Name, "set_window_geometry", xdgID)
		if len(geomsAfter) <= geomsBefore {
			t.Fatal("resized buffer attach did not emit deferred set_window_geometry")
		}
		lastGeom = geomsAfter[len(geomsAfter)-1]
		if lastGeom.Args[1].(int32) != 0 || lastGeom.Args[2].(int32) != 500 || lastGeom.Args[3].(int32) != 350 {
			t.Fatalf("post-resize set_window_geometry = %+v, want (0, 0, 500, 350)", lastGeom.Args)
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("LayerSurfaceBareCommitsGuardedWhenUnconfiguredOrPendingScale", func(t *testing.T) {
		fc := startFakeCompositor(t, func(fc *fakeCompositor) {
			fc.autoConfigure = false
		})
		b := withFakeBackend(t, fc, nil)
		b.wl.Viewporter = wp.Viewporter{}

		pIface, err := b.NewWindow(&driver.WindowOptions{
			Panel:   true,
			Width:   101,
			Height:  81,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow panel: %v", err)
		}
		p := pIface.(*window)
		surfID := p.surface.ID()
		roundtripOrFail(t, b)

		// Unconfigured layer surface: SetBounds/Center must not issue bare commits.
		commitsUnconf := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		p.SetBounds(driver.Rect{X: 10, Y: 20, Width: 101, Height: 81})
		p.Center()
		roundtripOrFail(t, b)
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got != commitsUnconf {
			t.Fatalf("unconfigured layer surface emitted bare commit: before=%d after=%d", commitsUnconf, got)
		}

		// Configure and present a 101x81 buffer at scale 1.
		fc.mu.Lock()
		lsID := fc.surfLayer[surfID]
		fc.mu.Unlock()
		_ = fc.sendEvent(lsID, &wlr.LayerSurfaceV1Interface, "configure", fc.nextSerial(), uint32(101), uint32(81))
		roundtripOrFail(t, b)
		p.Show()
		pix1x := make([]byte, 101*81*4)
		p.PresentPixels(pix1x, 101*4, 101, 81)
		roundtripOrFail(t, b)

		// Pure move without pending scale/size change commits cleanly.
		commitsBeforeMove := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		p.SetBounds(driver.Rect{X: 30, Y: 40, Width: 101, Height: 81})
		roundtripOrFail(t, b)
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got <= commitsBeforeMove {
			t.Fatalf("layer surface pure move did not commit: before=%d after=%d", commitsBeforeMove, got)
		}

		// While scale 2 is pending, SetBounds/Center/Show must NOT bare-commit.
		p.updateScale(2.0)
		commitsPending := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))
		p.SetBounds(driver.Rect{X: 50, Y: 60, Width: 101, Height: 81})
		p.Center()
		p.Show()
		roundtripOrFail(t, b)
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got != commitsPending {
			t.Fatalf("layer surface emitted bare commit while scale change pending: before=%d after=%d", commitsPending, got)
		}

		// Resized 202x162 buffer commits scale + layer state cleanly.
		pix2x := make([]byte, 202*162*4)
		p.PresentPixels(pix2x, 202*4, 202, 162)
		roundtripOrFail(t, b)

		p.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("SetOpaqueDefersRegionWithoutBlockingBareCommits", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "OpaqueBareCommit",
			Width:   400,
			Height:  300,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		surfID := w.surface.ID()
		w.Show()
		pix := make([]byte, 400*300*4)
		w.PresentPixels(pix, 400*4, 400, 300)
		roundtripOrFail(t, b)

		opaqueBefore := len(countReqs(fc, core.SurfaceInterface.Name, "set_opaque_region", surfID))
		commitsBefore := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID))

		// SetOpaque defers set_opaque_region to the next buffer-attach commit,
		// and must NOT block unrelated bare commits (like SetInputRegion) on an idle window.
		w.SetOpaque(false)
		w.SetInputRegion([]driver.Rect{{X: 4, Y: 4, Width: 100, Height: 80}})
		roundtripOrFail(t, b)

		if got := len(countReqs(fc, core.SurfaceInterface.Name, "set_opaque_region", surfID)); got != opaqueBefore {
			t.Fatalf("SetOpaque emitted set_opaque_region before buffer attach: before=%d after=%d", opaqueBefore, got)
		}
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "commit", surfID)); got <= commitsBefore {
			t.Fatalf("SetOpaque stalled unrelated bare commit (SetInputRegion): before=%d after=%d", commitsBefore, got)
		}

		// Presenting the next buffer flushes the deferred set_opaque_region atomically.
		w.PresentPixels(pix, 400*4, 400, 300)
		roundtripOrFail(t, b)
		if got := len(countReqs(fc, core.SurfaceInterface.Name, "set_opaque_region", surfID)); got <= opaqueBefore {
			t.Fatalf("next buffer attach did not flush deferred set_opaque_region: before=%d after=%d", opaqueBefore, got)
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})
}

// --- LINUX-13 Pt 3: Hide() before firstFrameDone must not desync xdg_surface configured state ---

func TestWindowAuditHideBeforeFirstFrameDoesNotDesyncConfigure(t *testing.T) {
	t.Run("ToplevelRapidShowHideShowBeforeFirstFrame", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "PreFirstFrameHide",
			Width:   320,
			Height:  240,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		surfID := w.surface.ID()
		roundtripOrFail(t, b)

		if !w.configured || w.firstFrameDone {
			t.Fatalf("initial state: configured=%v firstFrameDone=%v, want (true, false)", w.configured, w.firstFrameDone)
		}

		// Rapid Show -> Hide -> Show -> Hide -> Show BEFORE any buffer is ever attached.
		w.Show()
		w.Hide()
		roundtripOrFail(t, b)
		if !w.configured {
			t.Fatal("Hide() before firstFrameDone unexpectedly cleared w.configured")
		}
		for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
			if r.Args[0].(uint32) == 0 {
				t.Fatal("Hide() before firstFrameDone sent null-buffer attach(0), risking xdg_surface configure reset")
			}
		}

		w.Show()
		w.Hide()
		roundtripOrFail(t, b)
		w.Show()

		// Presenting the first buffer must succeed with zero xdg_surface error 3 (unconfigured_buffer).
		pix := make([]byte, 320*240*4)
		w.PresentPixels(pix, 320*4, 320, 240)
		roundtripOrFail(t, b)
		if !w.firstFrameDone || !w.bufferCommitted {
			t.Fatalf("after first PresentPixels: firstFrameDone=%v bufferCommitted=%v", w.firstFrameDone, w.bufferCommitted)
		}
		fc.assertNoViolations(t)

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("FailedVulkanPresentBeforeFirstFrameStillUnmapsCleanly", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "FailedVkHide",
			Width:   320,
			Height:  240,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		roundtripOrFail(t, b)

		w.Show()
		w.WillPresent()
		w.DidPresent(false)
		w.Hide()
		roundtripOrFail(t, b)
		if w.configured {
			t.Fatal("Hide() after failed WillPresent did not reset w.configured")
		}

		w.Show()
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)
		if !w.configured {
			t.Fatal("Show() after failed-present Hide() did not complete remap configure")
		}
		pix := make([]byte, 320*240*4)
		w.PresentPixels(pix, 320*4, 320, 240)
		roundtripOrFail(t, b)
		if !w.bufferCommitted {
			t.Fatal("PresentPixels after remap did not commit buffer")
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("LayerSurfaceRapidShowHideShowBeforeFirstFrame", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		pIface, err := b.NewWindow(&driver.WindowOptions{
			Panel:   true,
			Width:   320,
			Height:  200,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow panel: %v", err)
		}
		p := pIface.(*window)
		surfID := p.surface.ID()
		roundtripOrFail(t, b)

		p.Show()
		p.Hide()
		roundtripOrFail(t, b)
		if !p.configured {
			t.Fatal("layer Hide() before firstFrameDone unexpectedly cleared p.configured")
		}
		for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
			if r.Args[0].(uint32) == 0 {
				t.Fatal("layer Hide() before firstFrameDone sent null-buffer attach(0)")
			}
		}

		p.Show()
		pix := make([]byte, 320*200*4)
		p.PresentPixels(pix, 320*4, 320, 200)
		roundtripOrFail(t, b)
		if !p.firstFrameDone || !p.bufferCommitted {
			t.Fatalf("layer after first PresentPixels: firstFrameDone=%v bufferCommitted=%v", p.firstFrameDone, p.bufferCommitted)
		}

		p.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("PostRemapHideBeforeBufferAttachDoesNotUnmapOrWedge", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		wIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "PostRemapHide",
			Width:   320,
			Height:  240,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		w := wIface.(*window)
		surfID := w.surface.ID()
		pix := make([]byte, 320*240*4)

		// 1. Initial Show -> Present (firstFrameDone=true, bufferCommitted=true) -> Hide.
		w.Show()
		w.PresentPixels(pix, 320*4, 320, 240)
		roundtripOrFail(t, b)
		w.Hide()
		roundtripOrFail(t, b)

		// 2. Show completes remap configure (configured=true, bufferCommitted=false, firstFrameDone=true).
		w.Show()
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)
		if !w.configured || w.bufferCommitted {
			t.Fatalf("after remap Show: configured=%v bufferCommitted=%v, want (true, false)", w.configured, w.bufferCommitted)
		}

		// 3. Hide BEFORE attaching any new buffer must NOT emit attach(0) or clear w.configured.
		nullAttachesBefore := 0
		for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
			if r.Args[0].(uint32) == 0 {
				nullAttachesBefore++
			}
		}
		w.Hide()
		roundtripOrFail(t, b)
		if !w.configured {
			t.Fatal("post-remap Hide() before buffer attach unexpectedly cleared w.configured")
		}
		nullAttachesAfter := 0
		for _, r := range countReqs(fc, core.SurfaceInterface.Name, "attach", surfID) {
			if r.Args[0].(uint32) == 0 {
				nullAttachesAfter++
			}
		}
		if nullAttachesAfter != nullAttachesBefore {
			t.Fatalf("post-remap Hide() before buffer attach sent spurious attach(0): before=%d after=%d",
				nullAttachesBefore, nullAttachesAfter)
		}

		// 4. Subsequent Show -> Present must succeed without wedging or error 3.
		w.Show()
		w.PresentPixels(pix, 320*4, 320, 240)
		roundtripOrFail(t, b)
		if !w.bufferCommitted {
			t.Fatal("PresentPixels after post-remap Hide->Show did not commit buffer")
		}

		// 5. Hide -> Show (queued during unmapSync) -> Hide -> sync -> Show -> Present.
		w.Hide()
		if w.unmapSync.IsZero() {
			t.Fatal("expected unmapSync armed after Hide() of mapped surface")
		}
		w.Show()
		if !w.pendingShow {
			t.Fatal("expected pendingShow=true during unmapSync")
		}
		w.Hide()
		roundtripOrFail(t, b)
		if w.configured || w.pendingShow {
			t.Fatalf("after Hide during unmapSync: configured=%v pendingShow=%v, want (false, false)",
				w.configured, w.pendingShow)
		}
		w.Show()
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)
		w.PresentPixels(pix, 320*4, 320, 240)
		roundtripOrFail(t, b)
		if !w.configured || !w.bufferCommitted {
			t.Fatalf("after unmapSync cancel Show->Present: configured=%v bufferCommitted=%v",
				w.configured, w.bufferCommitted)
		}

		w.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})
}

// TestLINUX02FocusedPopupRetainsFocusOnReconfigure verifies LINUX-02:
// xdg_popup.configure (e.g. from PlaceFlyout reposition) must not call
// setFocused(false) via applyPendingConfigure since popups lack xdg_toplevel
// activated states.
func TestLINUX02FocusedPopupRetainsFocusOnReconfigure(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	parentH := &stateWindowHandler{shouldClose: true}
	parentIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "Parent",
		Width:   400,
		Height:  300,
		Surface: true,
	}, parentH)
	if err != nil {
		t.Fatalf("NewWindow(parent): %v", err)
	}
	parent := parentIface.(*window)
	parent.Show()
	roundtripOrFail(t, b)

	popH := &stateWindowHandler{shouldClose: true}
	popIface, err := b.NewWindow(&driver.WindowOptions{
		Width:   160,
		Height:  120,
		Surface: true,
		Parent:  parent,
		Flyout: &driver.Flyout{
			Anchor:    driver.Rect{X: 10, Y: 20, Width: 40, Height: 24},
			Side:      driver.SideBottom,
			Align:     driver.AlignStart,
			Focusable: true,
		},
	}, popH)
	if err != nil {
		t.Fatalf("NewWindow(popup): %v", err)
	}
	pop := popIface.(*window)
	pop.Show()
	roundtripOrFail(t, b)

	if pop.xdgPopup.IsZero() || !pop.xdgToplevel.IsZero() {
		t.Fatalf("expected xdg_popup role: popupZero=%v toplevelZero=%v", pop.xdgPopup.IsZero(), pop.xdgToplevel.IsZero())
	}

	// Simulate wl_keyboard.enter on the focusable popup.
	b.onKeyboardEnter(10, pop.surface, nil)
	if !pop.IsFocused() {
		t.Fatal("expected popup to be focused after wl_keyboard.enter")
	}

	// Trigger a compositor xdg_popup.configure + xdg_surface.configure (as happens on reposition).
	_ = fc.sendEvent(pop.xdgPopup.ID(), &wlxdg.PopupInterface, "configure", int32(24), int32(48), int32(200), int32(140))
	_ = fc.sendEvent(pop.xdgSurface.ID(), &wlxdg.SurfaceInterface, "configure", uint32(99))
	roundtripOrFail(t, b)

	if !pop.IsFocused() {
		t.Fatal("focused xdg_popup was spuriously blurred by xdg_popup.configure")
	}
	if popH.blurred != 0 {
		t.Fatalf("expected 0 Blurred callbacks on popup reconfigure, got %d", popH.blurred)
	}
	if pop.width != 200 || pop.height != 140 {
		t.Fatalf("popup size after reconfigure = %dx%d, want 200x140", pop.width, pop.height)
	}

	// wl_keyboard.leave must still blur the popup cleanly.
	b.onKeyboardLeave(11, pop.surface)
	if pop.IsFocused() || popH.blurred != 1 {
		t.Fatalf("after wl_keyboard.leave: focused=%v blurred=%d, want (false, 1)", pop.IsFocused(), popH.blurred)
	}

	pop.Close()
	parent.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// TestLINUX06HiddenPlaceFlyoutPersistsSizeAndAnchorAcrossRemap verifies LINUX-06:
// PlaceFlyout while hidden/unmapped persists updated size and anchor into the
// remapped xdg_popup, does not drift anchor Y with CSD parents, and resizes
// roleToplevel tray flyouts.
func TestLINUX06HiddenPlaceFlyoutPersistsSizeAndAnchorAcrossRemap(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	parentIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "Parent",
		Width:   400,
		Height:  300,
		Surface: true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(parent): %v", err)
	}
	parent := parentIface.(*window)
	parent.Show()
	roundtripOrFail(t, b)

	popIface, err := b.NewWindow(&driver.WindowOptions{
		Width:   160,
		Height:  120,
		Surface: true,
		Parent:  parent,
		Flyout: &driver.Flyout{
			Anchor: driver.Rect{X: 10, Y: 20, Width: 40, Height: 24},
			Side:   driver.SideBottom,
			Align:  driver.AlignStart,
		},
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(popup): %v", err)
	}
	pop := popIface.(*window)
	pop.Show()
	roundtripOrFail(t, b)

	// Hide tears down xdg_popup; calling PlaceFlyout with a new size and anchor
	// while hidden must persist both into the subsequent Show() remap.
	pop.Hide()
	roundtripOrFail(t, b)
	if !pop.xdgPopup.IsZero() {
		t.Fatal("expected xdg_popup destroyed on Hide")
	}

	newSpec := driver.Flyout{
		Anchor: driver.Rect{X: 50, Y: 70, Width: 80, Height: 30},
		Side:   driver.SideRight,
		Align:  driver.AlignEnd,
	}
	pop.PlaceFlyout(newSpec, driver.Size{Width: 240, Height: 180})
	if pop.width != 240 || pop.height != 180 || pop.flyoutSpec.Anchor != newSpec.Anchor {
		t.Fatalf("hidden PlaceFlyout did not persist state: %dx%d spec=%+v", pop.width, pop.height, pop.flyoutSpec)
	}

	pop.Show()
	roundtripOrFail(t, b)
	roundtripOrFail(t, b)
	if pop.xdgPopup.IsZero() {
		t.Fatal("expected xdg_popup remapped on Show")
	}
	if pop.width != 240 || pop.height != 180 {
		t.Fatalf("remapped popup size = %dx%d, want 240x180", pop.width, pop.height)
	}
	// Stored flyoutSpec anchor Y must remain un-shifted (not mutated by CSD offset).
	if pop.flyoutSpec.Anchor.Y != 70 {
		t.Fatalf("flyoutSpec.Anchor.Y mutated to %d, want 70", pop.flyoutSpec.Anchor.Y)
	}

	// Tray flyout (roleToplevel) must update dimensions on PlaceFlyout.
	trayIface, err := b.NewWindow(&driver.WindowOptions{
		Width:   150,
		Height:  100,
		Surface: true,
		Flyout:  &driver.Flyout{Side: driver.SideBottom, Align: driver.AlignStart},
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(tray flyout): %v", err)
	}
	trayWin := trayIface.(*window)
	roundtripOrFail(t, b)
	trayWin.PlaceFlyout(driver.Flyout{Side: driver.SideTop}, driver.Size{Width: 280, Height: 210})
	if trayWin.width != 280 || trayWin.height != 210 {
		t.Fatalf("toplevel flyout PlaceFlyout size = %dx%d, want 280x210", trayWin.width, trayWin.height)
	}

	trayWin.Close()
	pop.Close()
	parent.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}

// TestLINUX06MappedPopupPlaceFlyoutResizeEmitsConfigureResize verifies LINUX-06
// on live mapped xdg_popups:
//  1. On v3+ compositors, PlaceFlyout sends xdg_popup.reposition with the new
//     size WITHOUT prematurely mutating live w.width/w.height, so the
//     compositor's xdg_popup.configure triggers Resized() + SurfaceResize.
//  2. On v1/v2 compositors (no xdg_popup.reposition), PlaceFlyout leaves live
//     w.width/w.height aligned with the committed buffer while persisting
//     flyoutSize for the next Hide()->Show() completeRemap.
func TestLINUX06MappedPopupPlaceFlyoutResizeEmitsConfigureResize(t *testing.T) {
	t.Run("v3_reposition", func(t *testing.T) {
		fc := startFakeCompositor(t)
		b := withFakeBackend(t, fc, nil)

		parentIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "Parent",
			Width:   400,
			Height:  300,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow(parent): %v", err)
		}
		parent := parentIface.(*window)
		parent.Show()
		roundtripOrFail(t, b)

		popH := &stateWindowHandler{shouldClose: true}
		popIface, err := b.NewWindow(&driver.WindowOptions{
			Width:   160,
			Height:  120,
			Surface: true,
			Parent:  parent,
			Flyout: &driver.Flyout{
				Anchor: driver.Rect{X: 10, Y: 20, Width: 40, Height: 24},
				Side:   driver.SideBottom,
				Align:  driver.AlignStart,
			},
		}, popH)
		if err != nil {
			t.Fatalf("NewWindow(popup): %v", err)
		}
		pop := popIface.(*window)
		pop.Show()
		pix1 := make([]byte, 160*120*4)
		pop.PresentPixels(pix1, 160*4, 160, 120)
		roundtripOrFail(t, b)

		if !pop.CanRepositionFlyout() {
			t.Fatal("expected CanRepositionFlyout() == true on xdg_wm_base v6")
		}
		if pop.hasPendingGeometryOrScale() {
			t.Fatal("expected no pending geometry/scale mismatch after initial present")
		}

		popH.recordingWindowHandler.mu.Lock()
		beforeResized := popH.resized
		popH.recordingWindowHandler.mu.Unlock()
		beforeEvents := len(popH.snapshot())

		newSpec := driver.Flyout{
			Anchor: driver.Rect{X: 30, Y: 40, Width: 60, Height: 24},
			Side:   driver.SideRight,
			Align:  driver.AlignEnd,
		}
		pop.PlaceFlyout(newSpec, driver.Size{Width: 220, Height: 160})
		roundtripOrFail(t, b)

		// Live mapped popup dimensions must NOT be mutated before compositor configure.
		if pop.width != 160 || pop.height != 120 {
			t.Fatalf("PlaceFlyout mutated live popup size prematurely: %dx%d, want 160x120", pop.width, pop.height)
		}
		if pop.hasPendingGeometryOrScale() {
			t.Fatal("PlaceFlyout dirtied geometry/scale mismatch before compositor configure")
		}
		if pop.flyoutSize != (driver.Size{Width: 220, Height: 160}) {
			t.Fatalf("flyoutSize = %+v, want {220 160}", pop.flyoutSize)
		}

		repos := countReqs(fc, wlxdg.PopupInterface.Name, "reposition", pop.xdgPopup.ID())
		if len(repos) != 1 {
			t.Fatalf("xdg_popup.reposition count = %d, want 1", len(repos))
		}
		posID := repos[0].Args[0].(uint32)
		token := repos[0].Args[1].(uint32)
		fc.mu.Lock()
		reqSz := fc.posSizes[posID]
		fc.mu.Unlock()
		if reqSz != [2]int32{220, 160} {
			t.Fatalf("reposition positioner size = %v, want [220 160]", reqSz)
		}

		// Compositor responds to reposition with repositioned + configure + xdg_surface.configure.
		if err := fc.sendEvent(pop.xdgPopup.ID(), &wlxdg.PopupInterface, "repositioned", token); err != nil {
			t.Fatalf("sendEvent(repositioned): %v", err)
		}
		if err := fc.sendEvent(pop.xdgPopup.ID(), &wlxdg.PopupInterface, "configure", int32(30), int32(40), int32(220), int32(160)); err != nil {
			t.Fatalf("sendEvent(popup.configure): %v", err)
		}
		if err := fc.sendEvent(pop.xdgSurface.ID(), &wlxdg.SurfaceInterface, "configure", fc.nextSerial()); err != nil {
			t.Fatalf("sendEvent(xdg_surface.configure): %v", err)
		}
		roundtripOrFail(t, b)

		if pop.width != 220 || pop.height != 160 {
			t.Fatalf("popup size after reposition configure = %dx%d, want 220x160", pop.width, pop.height)
		}
		popH.recordingWindowHandler.mu.Lock()
		afterResized := popH.resized
		popH.recordingWindowHandler.mu.Unlock()
		if afterResized != beforeResized+1 {
			t.Fatalf("Resized() count after reposition configure = %d, want %d", afterResized, beforeResized+1)
		}
		var sawResize bool
		for _, ev := range popH.snapshot()[beforeEvents:] {
			if ev.Kind == driver.SurfaceResize && ev.Width == 220 && ev.Height == 160 {
				sawResize = true
			}
		}
		if !sawResize {
			t.Fatalf("expected SurfaceResize(220x160) after reposition configure, got %+v", popH.snapshot()[beforeEvents:])
		}

		// Presenting the resized buffer clears the pending geometry mismatch.
		pix2 := make([]byte, 220*160*4)
		pop.PresentPixels(pix2, 220*4, 220, 160)
		roundtripOrFail(t, b)
		if pop.hasPendingGeometryOrScale() {
			t.Fatal("expected pending geometry mismatch cleared after presenting 220x160 buffer")
		}

		pop.Close()
		parent.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})

	t.Run("v2_no_reposition", func(t *testing.T) {
		fc := startFakeCompositor(t, func(fc *fakeCompositor) {
			fc.xdgWmBaseVersion = 2
		})
		b := withFakeBackend(t, fc, nil)

		parentIface, err := b.NewWindow(&driver.WindowOptions{
			Title:   "Parent",
			Width:   400,
			Height:  300,
			Surface: true,
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow(parent): %v", err)
		}
		parent := parentIface.(*window)
		parent.Show()
		roundtripOrFail(t, b)

		popIface, err := b.NewWindow(&driver.WindowOptions{
			Width:   160,
			Height:  120,
			Surface: true,
			Parent:  parent,
			Flyout: &driver.Flyout{
				Anchor: driver.Rect{X: 10, Y: 20, Width: 40, Height: 24},
				Side:   driver.SideBottom,
				Align:  driver.AlignStart,
			},
		}, &stateWindowHandler{shouldClose: true})
		if err != nil {
			t.Fatalf("NewWindow(popup): %v", err)
		}
		pop := popIface.(*window)
		pop.Show()
		pix1 := make([]byte, 160*120*4)
		pop.PresentPixels(pix1, 160*4, 160, 120)
		roundtripOrFail(t, b)

		if pop.CanRepositionFlyout() {
			t.Fatal("expected CanRepositionFlyout() == false on xdg_wm_base v2")
		}

		newSpec := driver.Flyout{
			Anchor: driver.Rect{X: 45, Y: 55, Width: 70, Height: 24},
			Side:   driver.SideTop,
			Align:  driver.AlignCenter,
		}
		pop.PlaceFlyout(newSpec, driver.Size{Width: 220, Height: 160})
		roundtripOrFail(t, b)

		if repos := countReqs(fc, wlxdg.PopupInterface.Name, "reposition", pop.xdgPopup.ID()); len(repos) != 0 {
			t.Fatalf("v2 popup issued %d xdg_popup.reposition requests, want 0", len(repos))
		}
		if pop.width != 160 || pop.height != 120 {
			t.Fatalf("v2 PlaceFlyout mutated live popup size: %dx%d, want 160x120", pop.width, pop.height)
		}
		if pop.hasPendingGeometryOrScale() {
			t.Fatal("v2 PlaceFlyout caused pending geometry mismatch on live popup")
		}
		if pop.flyoutSize != (driver.Size{Width: 220, Height: 160}) {
			t.Fatalf("v2 PlaceFlyout flyoutSize = %+v, want {220 160}", pop.flyoutSize)
		}

		// Hide -> Show remaps the popup using the persisted flyoutSpec and flyoutSize.
		pop.Hide()
		roundtripOrFail(t, b)
		pop.Show()
		roundtripOrFail(t, b)
		roundtripOrFail(t, b)

		if pop.width != 220 || pop.height != 160 {
			t.Fatalf("v2 remapped popup size = %dx%d, want 220x160", pop.width, pop.height)
		}
		if pop.flyoutSpec.Anchor != newSpec.Anchor {
			t.Fatalf("v2 remapped popup anchor = %+v, want %+v", pop.flyoutSpec.Anchor, newSpec.Anchor)
		}

		pop.Close()
		parent.Close()
		roundtripOrFail(t, b)
		fc.assertNoViolations(t)
	})
}

// TestLINUX07PopupMenuOnLayerParentAndDismissesConflictingFlyout verifies LINUX-07:
// software popup menus support zwlr_layer_shell_v1 Panel parents via
// layerSurface.GetPopup and dismiss conflicting grabbed flyouts before creation.
func TestLINUX07PopupMenuOnLayerParentAndDismissesConflictingFlyout(t *testing.T) {
	fc := startFakeCompositor(t)
	b := withFakeBackend(t, fc, nil)

	panelIface, err := b.NewWindow(&driver.WindowOptions{
		Title:   "Panel",
		Width:   300,
		Height:  200,
		Panel:   true,
		Surface: true,
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(panel): %v", err)
	}
	panel := panelIface.(*window)
	panel.Show()
	roundtripOrFail(t, b)
	if panel.layerSurface.IsZero() || !panel.xdgSurface.IsZero() {
		t.Fatalf("expected layer-shell panel: layerZero=%v xdgZero=%v", panel.layerSurface.IsZero(), panel.xdgSurface.IsZero())
	}

	if got := b.resolvePopupParent(panel); got != panel {
		t.Fatalf("resolvePopupParent(layer panel) = %v, want panel", got)
	}

	// Open a conflicting grabbed flyout on a sibling toplevel window.
	topIface, err := b.NewWindow(&driver.WindowOptions{Title: "Sibling", Width: 400, Height: 300, Surface: true}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(sibling): %v", err)
	}
	top := topIface.(*window)
	top.Show()
	roundtripOrFail(t, b)

	b.lastPressSerial = 42
	flyIface, err := b.NewWindow(&driver.WindowOptions{
		Width:   120,
		Height:  80,
		Parent:  top,
		Surface: true,
		Flyout:  &driver.Flyout{Anchor: driver.Rect{X: 10, Y: 10, Width: 20, Height: 20}, Focusable: true},
	}, &stateWindowHandler{shouldClose: true})
	if err != nil {
		t.Fatalf("NewWindow(flyout): %v", err)
	}
	fly := flyIface.(*window)
	roundtripOrFail(t, b)
	if fly.closed || fly.xdgPopup.IsZero() {
		t.Fatal("expected sibling flyout open before popup menu creation")
	}

	items := []*driver.MenuItem{{ID: 1, Type: driver.MenuItemNormal, Label: "Action", Enabled: true, Visible: true}}
	pm := b.createPopupMenu(items, false, panel, nil, driver.Rect{X: 10, Y: 10, Width: 1, Height: 1})
	if pm == nil {
		t.Fatal("createPopupMenu on layer-shell panel returned nil")
	}
	roundtripOrFail(t, b)

	if !fly.closed {
		t.Fatal("createPopupMenu did not dismiss conflicting sibling flyout")
	}
	layerPopups := countReqs(fc, wlr.LayerSurfaceV1Interface.Name, "get_popup", panel.layerSurface.ID())
	if len(layerPopups) == 0 {
		t.Fatal("expected zwlr_layer_surface_v1.get_popup request for layer-shell popup menu")
	}

	pm.destroy()
	top.Close()
	panel.Close()
	roundtripOrFail(t, b)
	fc.assertNoViolations(t)
}
