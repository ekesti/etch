package shell

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// TestSYS11NotificationBoundedAndRepeatable verifies SYS-11:
// notifications.byID is capped at maxTrackedNotifications, stores lightweight
// click entries (not *Notification with Image/Avatar), preserves OnClick before
// and after Show(), and keeps Show() repeatable.
func TestSYS11NotificationBoundedAndRepeatable(t *testing.T) {
	ClearNotifications()
	defer ClearNotifications()

	img := []byte{1, 2, 3, 4}
	avatar := []byte{5, 6, 7, 8}
	first := NewNotification(NotificationOptions{
		ID:     "n-first",
		Title:  "First",
		Image:  img,
		Sender: &NotificationSender{ID: "u1", Name: "Alice", Avatar: avatar},
	})
	clicks := 0
	first.OnClick(func() { clicks++ })
	if err := first.Show(); err != nil {
		t.Fatalf("first.Show: %v", err)
	}
	// Repeating Show must still have its cloned image/avatar intact.
	if len(first.opts.Image) != 4 || len(first.opts.Sender.Avatar) != 4 {
		t.Fatalf("Show mutated Notification image/avatar buffers")
	}
	if err := first.Show(); err != nil {
		t.Fatalf("second first.Show: %v", err)
	}
	notificationClicked("n-first")
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}

	// Registering OnClick AFTER Show must still fire.
	afterClicks := 0
	first.OnClick(func() { afterClicks++ })
	notificationClicked("n-first")
	if clicks != 2 || afterClicks != 1 {
		t.Fatalf("post-Show clicks = (%d, %d), want (2, 1)", clicks, afterClicks)
	}

	// Exceeding maxTrackedNotifications must bound notifications.byID.
	for i := range maxTrackedNotifications + 64 {
		n := NewNotification(NotificationOptions{Title: "Flood"})
		_ = i
		if err := n.Show(); err != nil {
			t.Fatalf("flood Show: %v", err)
		}
	}
	notifications.Lock()
	count := len(notifications.byID)
	notifications.Unlock()
	if count > maxTrackedNotifications {
		t.Fatalf("notifications.byID grew to %d, want <= %d", count, maxTrackedNotifications)
	}
}

// TestSYS12ListenSecondInstancesReturnsErrorOnInvalidPath verifies SYS-12:
// listenSecondInstances returns an error when net.Listen fails instead of
// silently returning nil while leaving singleInstance.listener == nil.
func TestSYS12ListenSecondInstancesReturnsErrorOnInvalidPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket path length/nonexistent-dir test")
	}
	singleInstance.Lock()
	origPath, origLn, origSock := singleInstance.path, singleInstance.listener, singleInstance.socket
	singleInstance.path = filepath.Join(t.TempDir(), "nonexistent", "app.sock")
	singleInstance.listener = nil
	singleInstance.socket = nil
	err := listenSecondInstances()
	ln := singleInstance.listener
	singleInstance.path, singleInstance.listener, singleInstance.socket = origPath, origLn, origSock
	singleInstance.Unlock()

	if err == nil {
		t.Fatal("listenSecondInstances on nonexistent dir returned nil error")
	}
	if ln != nil {
		ln.Close()
		t.Fatal("listenSecondInstances left non-nil listener on error")
	}
}

type failingSchemeApp struct {
	driver.AppController
	regErr   error
	unregErr error
}

func (f failingSchemeApp) RegisterURLScheme(string, string, string) error   { return f.regErr }
func (f failingSchemeApp) UnregisterURLScheme(string, string, string) error { return f.unregErr }

type failingSchemeBackend struct {
	driver.Backend
	app driver.AppController
}

func (f failingSchemeBackend) App() driver.AppController { return f.app }

// TestSYS15RegisterURLSchemeRollsBackOnError verifies SYS-15:
// RegisterURLScheme and UnregisterURLScheme must not mutate registeredSchemes
// when the OS backend returns an error.
func TestSYS15RegisterURLSchemeErrorDoesNotMutateRegisteredSet(t *testing.T) {
	origBackend := host.Backend
	origInit := host.Initialized
	defer func() {
		host.Backend = origBackend
		host.Initialized = origInit
		registeredSchemes.Lock()
		delete(registeredSchemes.set, "w4test")
		registeredSchemes.Unlock()
	}()

	host.Initialized = func() bool { return false }
	app := &failingSchemeApp{regErr: errors.New("boom")}
	host.Backend = func() driver.Backend { return failingSchemeBackend{app: app} }

	if err := RegisterURLScheme("w4test"); err == nil {
		t.Fatal("expected error from RegisterURLScheme")
	}
	if handlesRegisteredScheme("w4test") {
		t.Fatal("failed RegisterURLScheme mutated registeredSchemes")
	}

	// Succeed registration, then fail unregistration: must stay registered.
	app.regErr = nil
	if err := RegisterURLScheme("w4test"); err != nil {
		t.Fatalf("RegisterURLScheme: %v", err)
	}
	if !handlesRegisteredScheme("w4test") {
		t.Fatal("expected w4test to be registered")
	}
	app.unregErr = driver.ErrUnsupported
	if err := UnregisterURLScheme("w4test"); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("UnregisterURLScheme err = %v, want ErrUnsupported", err)
	}
	if !handlesRegisteredScheme("w4test") {
		t.Fatal("failed UnregisterURLScheme removed w4test from registeredSchemes")
	}
}
