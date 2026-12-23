//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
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
