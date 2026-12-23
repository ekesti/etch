//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/os/driver"
)

// TestLinux04BusConnectReleasesBusMu verifies LINUX-04: a blocking D-Bus dial on
// one endpoint (e.g. system bus) does not hold Bus.mu, allowing AppName, post,
// session bus connects, and Close() to complete immediately without blocking.
func TestLinux04BusConnectReleasesBusMu(t *testing.T) {
	dialEntered := make(chan struct{})
	dialCanceled := make(chan struct{})

	b := NewBus(nil)
	b.connectSystemFn = func(ctx context.Context) (*dbus.Conn, error) {
		close(dialEntered)
		<-ctx.Done()
		close(dialCanceled)
		return nil, ctx.Err()
	}
	b.connectSessionFn = func(ctx context.Context) (*dbus.Conn, error) {
		return nil, errors.New("session dial attempted without blocking on system")
	}

	sysDone := make(chan error, 1)
	go func() {
		_, err := b.System()
		sysDone <- err
	}()

	select {
	case <-dialEntered:
	case <-time.After(time.Second):
		t.Fatal("system dial did not start")
	}

	// Operations touching Bus.mu and the session endpoint must not block while
	// system dial is in flight.
	opsDone := make(chan struct{})
	go func() {
		b.SetAppName("EtchAudit")
		if got := b.AppName(); got != "EtchAudit" {
			t.Errorf("AppName = %q, want EtchAudit", got)
		}
		var posted atomic.Bool
		b.post(func() { posted.Store(true) })
		if !posted.Load() {
			t.Error("Bus.post did not run while system dial was blocked")
		}
		if _, err := b.Session(); err == nil {
			t.Error("expected stub session error")
		}
		close(opsDone)
	}()
	select {
	case <-opsDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Bus operations blocked on Bus.mu during slow system dial")
	}

	// Bus.Close() must not block on the in-flight dial and must cancel its ctx.
	closeDone := make(chan struct{})
	go func() {
		b.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Bus.Close() stalled behind blocked system dial")
	}
	select {
	case <-dialCanceled:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Bus.Close() did not cancel dial context")
	}
	if err := <-sysDone; err == nil {
		t.Fatal("expected canceled system dial to return error")
	}
}

// TestLinux04PortalCloseCancelsBlockedSettingsReadAll verifies LINUX-04:
// Portal.Close() cancels in-flight contextualized Settings.ReadAll RPCs before
// bgWG.Wait() so a hung xdg-desktop-portal cannot stall shutdown for 25s.
func TestLinux04PortalCloseCancelsBlockedSettingsReadAll(t *testing.T) {
	addr := startPrivateSessionBus(t)

	portalConn := dialPrivateBus(t, addr)
	readAllEntered := make(chan struct{}, 1)
	releaseHandler := make(chan struct{})
	defer close(releaseHandler)

	if err := portalConn.ExportMethodTable(map[string]any{
		"ReadAll": func(namespaces []string) (map[string]map[string]dbus.Variant, *dbus.Error) {
			select {
			case readAllEntered <- struct{}{}:
			default:
			}
			<-releaseHandler
			return nil, nil
		},
	}, PortalPath, SettingsPortalIface); err != nil {
		t.Fatalf("export Settings: %v", err)
	}
	claimBusName(t, portalConn, PortalDest)

	bus := NewBus(nil)
	defer bus.Close()
	portal := NewPortal(bus)

	// Register a synthetic pending request to verify Portal.Close cancels it too.
	var reqCode atomic.Uint32
	portal.mu.Lock()
	portal.requests["/org/freedesktop/portal/desktop/request/test/req1"] = portalRequest{
		done: func(code uint32, _ map[string]dbus.Variant) {
			reqCode.Store(code)
		},
	}
	portal.mu.Unlock()

	portal.WatchSettings(func(string, string, dbus.Variant) {})
	select {
	case <-readAllEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Settings.ReadAll to start")
	}

	// Portal.Close() must abort ReadAll promptly via CallWithContext without
	// waiting for releaseHandler or the 25s D-Bus default timeout.
	start := time.Now()
	portal.Close()
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("Portal.Close() stalled %v behind blocked Settings.ReadAll", elapsed)
	}
	if got := reqCode.Load(); got != portalRespCanceled {
		t.Fatalf("pending request response code = %d, want %d (canceled)", got, portalRespCanceled)
	}
}

// TestLinux05ATSPICloseCancelsAndSuppressesBackgroundWork verifies LINUX-05:
// ATSPI offloaded background tasks are tracked by bgWG, canceled on Close(),
// and ignored after Close().
func TestLinux05ATSPICloseCancelsAndSuppressesBackgroundWork(t *testing.T) {
	bus := NewBus(nil)
	defer bus.Close()
	a := NewATSPI(bus, nil, nil)

	started := make(chan struct{})
	canceled := make(chan struct{})
	a.runBG(func() {
		close(started)
		<-a.context().Done()
		close(canceled)
	})
	<-started

	closeDone := make(chan struct{})
	go func() {
		a.Close()
		close(closeDone)
	}()
	select {
	case <-canceled:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ATSPI.Close() did not cancel context")
	}
	select {
	case <-closeDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ATSPI.Close() stalled waiting on bgWG")
	}

	var ranAfterClose atomic.Bool
	a.runBG(func() { ranAfterClose.Store(true) })
	if ranAfterClose.Load() {
		t.Fatal("ATSPI.runBG executed task after Close()")
	}
}

// TestLinux04PortalAndATSPICloseWhileSessionDialStalled verifies LINUX-04:
// Portal.Close() and ATSPI.Close() return promptly even when called BEFORE
// Bus.Close() (exact Backend.cleanup() order) while Bus.Session() dial is hung.
func TestLinux04PortalAndATSPICloseWhileSessionDialStalled(t *testing.T) {
	dialEntered := make(chan struct{})
	dialCanceled := make(chan struct{})

	bus := NewBus(nil)
	bus.connectSessionFn = func(ctx context.Context) (*dbus.Conn, error) {
		close(dialEntered)
		<-ctx.Done()
		close(dialCanceled)
		return nil, ctx.Err()
	}

	portal := NewPortal(bus)
	atspi := NewATSPI(bus, nil, nil)

	portal.WatchSettings(func(string, string, dbus.Variant) {})
	atspi.runBG(func() {
		atspi.Watch()
	})

	select {
	case <-dialEntered:
	case <-time.After(time.Second):
		t.Fatal("session dial did not start")
	}

	// Backend.cleanup() closes Portal and ATSPI BEFORE Bus.Close(); neither may deadlock.
	portalDone := make(chan struct{})
	go func() {
		portal.Close()
		close(portalDone)
	}()
	select {
	case <-portalDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Portal.Close() deadlocked while Bus.Session() dial was stalled")
	}

	atspiDone := make(chan struct{})
	go func() {
		atspi.Close()
		close(atspiDone)
	}()
	select {
	case <-atspiDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("ATSPI.Close() deadlocked while Bus.Session() dial was stalled")
	}

	bus.Close()
	select {
	case <-dialCanceled:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Bus.Close() did not cancel background session dial goroutine")
	}
}

// TestLinux05PortalVersionTimeoutDoesNotPoisonCache verifies LINUX-05:
// a timed-out Properties.Get call in Portal.Version() must not cache 0, so a
// subsequent responsive call returns the real portal version.
func TestLinux05PortalVersionTimeoutDoesNotPoisonCache(t *testing.T) {
	addr := startPrivateSessionBus(t)

	portalConn := dialPrivateBus(t, addr)
	var calls atomic.Int32
	unblockFirst := make(chan struct{})
	defer close(unblockFirst)

	if err := portalConn.ExportMethodTable(map[string]any{
		"Get": func(iface, prop string) (dbus.Variant, *dbus.Error) {
			if iface != GlobalShortcutsPortalIface || prop != "version" {
				return dbus.Variant{}, dbus.MakeFailedError(errors.New("unknown"))
			}
			if calls.Add(1) == 1 {
				<-unblockFirst
			}
			return dbus.MakeVariant(uint32(2)), nil
		},
	}, PortalPath, dbusPropsIface); err != nil {
		t.Fatalf("export Properties.Get: %v", err)
	}
	claimBusName(t, portalConn, PortalDest)

	bus := NewBus(nil)
	defer bus.Close()
	portal := NewPortal(bus)
	defer portal.Close()
	portal.versionTimeout = 40 * time.Millisecond

	// First call times out -> returns 0, MUST NOT poison cache.
	if got := portal.Version(GlobalShortcutsPortalIface); got != 0 {
		t.Fatalf("first timed-out Version = %d, want 0", got)
	}

	// Second call completes immediately -> must return 2 (and cache it).
	portal.versionTimeout = time.Second
	if got := portal.Version(GlobalShortcutsPortalIface); got != 2 {
		t.Fatalf("second Version after timeout = %d, want 2 (timeout poisoned cache)", got)
	}
	// Third call must hit the cache without issuing another D-Bus RPC.
	before := calls.Load()
	if got := portal.Version(GlobalShortcutsPortalIface); got != 2 {
		t.Fatalf("cached Version = %d, want 2", got)
	}
	if calls.Load() != before {
		t.Fatalf("cached Version issued unexpected D-Bus call: calls %d -> %d", before, calls.Load())
	}
}

// TestPortalRegisterHotkeyDoesNotDeadlockOnVersion verifies that
// ensureShortcutsAvailable / RegisterHotkey calling Portal.Version (which in
// turn ensures the portal owner watch) never self-deadlocks in subscribeOnce.
func TestPortalRegisterHotkeyDoesNotDeadlockOnVersion(t *testing.T) {
	addr := startPrivateSessionBus(t)

	portalConn := dialPrivateBus(t, addr)
	var version atomic.Uint32
	if err := portalConn.ExportMethodTable(map[string]any{
		"Get": func(iface, prop string) (dbus.Variant, *dbus.Error) {
			if iface == GlobalShortcutsPortalIface && prop == "version" {
				return dbus.MakeVariant(version.Load()), nil
			}
			return dbus.Variant{}, dbus.MakeFailedError(errors.New("unknown"))
		},
	}, PortalPath, dbusPropsIface); err != nil {
		t.Fatalf("export Properties.Get: %v", err)
	}
	const fakeSession = dbus.ObjectPath("/org/freedesktop/portal/desktop/session/s1/tok")
	if err := portalConn.ExportMethodTable(map[string]any{
		"CreateSession": func(msg dbus.Message, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			sender, _ := msg.Headers[dbus.FieldSender].Value().(string)
			tok, _ := toString(opts["handle_token"])
			s := strings.ReplaceAll(strings.TrimPrefix(sender, ":"), ".", "_")
			reqPath := dbus.ObjectPath(string(PortalPath) + "/request/" + s + "/" + tok)
			go func() {
				_ = portalConn.Emit(reqPath, PortalRequestIface+".Response", uint32(0), map[string]dbus.Variant{
					"session_handle": dbus.MakeVariant(string(fakeSession)),
				})
			}()
			return reqPath, nil
		},
		"BindShortcuts": func(msg dbus.Message, sess dbus.ObjectPath, shortcuts []portalShortcutSpec, parent string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			sender, _ := msg.Headers[dbus.FieldSender].Value().(string)
			tok, _ := toString(opts["handle_token"])
			s := strings.ReplaceAll(strings.TrimPrefix(sender, ":"), ".", "_")
			reqPath := dbus.ObjectPath(string(PortalPath) + "/request/" + s + "/" + tok)
			go func() {
				_ = portalConn.Emit(reqPath, PortalRequestIface+".Response", uint32(0), map[string]dbus.Variant{
					"shortcuts": dbus.MakeVariant([][]any{}),
				})
			}()
			return reqPath, nil
		},
	}, PortalPath, GlobalShortcutsPortalIface); err != nil {
		t.Fatalf("export GlobalShortcuts: %v", err)
	}
	claimBusName(t, portalConn, PortalDest)

	bus := NewBus(nil)
	defer bus.Close()

	// Case 1: GlobalShortcuts version == 0 -> returns ErrUnsupported without deadlocking.
	p0 := NewPortal(bus)
	defer p0.Close()
	done0 := make(chan error, 1)
	go func() {
		done0 <- p0.RegisterHotkey(1, "Ctrl+Shift+K", "Unsupported")
	}()
	select {
	case err := <-done0:
		if !errors.Is(err, driver.ErrUnsupported) {
			t.Fatalf("RegisterHotkey with version=0 err = %v, want driver.ErrUnsupported", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RegisterHotkey deadlocked when version == 0")
	}

	// Case 2: GlobalShortcuts version == 1 -> completes without deadlocking and caches version.
	version.Store(1)
	p1 := NewPortal(bus)
	defer p1.Close()
	bound := make(chan struct{}, 1)
	p1.SetHotkeyCallbacks(nil, func(int, string) {
		select {
		case bound <- struct{}{}:
		default:
		}
	})
	done1 := make(chan error, 1)
	go func() {
		done1 <- p1.RegisterHotkey(7, "Ctrl+Shift+K", "Supported")
	}()
	select {
	case err := <-done1:
		if err != nil {
			t.Fatalf("RegisterHotkey with version=1 err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RegisterHotkey deadlocked in ensureShortcutsAvailable -> Version -> ensurePortalOwnerWatch")
	}
	select {
	case <-bound:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for shortcut bind callback")
	}
	if got := p1.Version(GlobalShortcutsPortalIface); got != 1 {
		t.Fatalf("cached GlobalShortcuts version = %d, want 1", got)
	}
}
