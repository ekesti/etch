// Package etch is a desktop UI framework written in pure Go without cgo.
//
// Core package etch covers App, Window/Flyout, Screen, Content, and the main
// event loop. Unified cross-platform desktop capabilities live in
// ekesti.dev/etch/sys/* (theme, menu, dialog, clipboard, locale, paths,
// shell, input, transfer) and OS-specific escape hatches live in
// ekesti.dev/etch/native/{macos,windows,linux}.
//
// # Threading
//
// The platform windowing backends (AppKit on macOS, Wayland/X11 on Linux,
// Win32 on Windows) must be driven from the process' main thread. Etch locks
// the main goroutine to the main thread during package initialization, so
// App.Run must be called from main(). Every other function and method is safe
// to call from any goroutine: calls made off the main thread are forwarded to
// it and wait for the result.
package etch

import (
	"errors"
	"runtime"
	"sync"
	"time"

	"ekesti.dev/etch/internal/os/bootstrap"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/version"
)

// Version is the Etch framework version.
const Version = version.Version

// Sentinel errors returned by Etch APIs. Callers may match them with errors.Is.
var (
	// ErrLoopStopped reports that the main event loop has stopped.
	ErrLoopStopped error = host.ErrLoopStopped
	// ErrUnsupported reports that an operation is not supported on this platform or backend.
	ErrUnsupported error = driver.ErrUnsupported
	// ErrWindowClosed reports that the window has been closed or destroyed.
	ErrWindowClosed = errors.New("etch: window has been destroyed")
)

func init() {
	// AppKit, Linux Wayland/X11, and Win32 require the UI loop to live on the
	// thread that started the process. Keep the main goroutine there.
	runtime.LockOSThread()

	host.Backend = backend
	host.IsMainThread = isMainThread
	host.OnMain = onMain
	host.PostMain = PostOnMain
	host.NeedsApp = needsApp
	host.WaitReady = App.waitReady
	host.WhenReady = App.WhenReady
	host.IsReady = App.IsReady
	host.Stopped = loop.stopped
	host.Done = loop.done
	host.Initialized = func() bool { return App.initialized.Load() }
	host.OnQuit = App.OnQuit
	host.AppName = App.Name
	host.PackageInfo = packageInfo
	host.SetPackageMeta = func(name, version, id, schemes, exts string) {
		pkgMetaOverride.Store(&packageMeta{
			name:           name,
			version:        version,
			identifier:     id,
			urlSchemes:     schemes,
			fileExtensions: exts,
		})
	}
	host.FireOpenFile = func(p string) { fire1(&App.onOpenFile, p) }
	host.FireNotificationClick = func(id string) { fire1(&App.onNotificationClick, id) }
	host.DeliverArgs = deliverArgs
	host.URLArgs = urlArgs
	host.HandleScheme = handlesScheme
	host.MakeTrayAnchor = func(native func() (driver.Tray, bool)) any {
		return &TrayAnchor{get: native}
	}
	host.MakeContent = func(attach func(*content.Conn)) any {
		return Content{attach: attach}
	}
	host.SetWindowThumbBar = setWindowThumbBar
	host.WindowThumbButtons = windowThumbButtons
	host.SetWindowActiveAppearance = setWindowActiveAppearance
	host.PopupMenuForSurface = popupMenuForSurface
	host.ResolveEmbeddedView = resolveEmbeddedView
	host.EmbeddedViewHandles = embeddedViewHandles
	host.SetEmbeddedViewDelegate = setEmbeddedViewDelegate
	host.EmbeddedViewSnapshotter = embeddedViewSnapshotter
	host.RasterizeSVG = rt.RasterizeSVG
	host.WindowNative = func(win any) driver.Window {
		if w, ok := win.(*Window); ok && w != nil {
			return w.native
		}
		return nil
	}
	host.CloseWindow = func(win any) {
		if w, ok := win.(*Window); ok && w != nil {
			w.close()
		}
	}
	host.ContentCommand = func(win any, cmd string) {
		if w, ok := win.(*Window); ok && w != nil {
			w.contentCommand(cmd)
		}
	}
	host.Windows = func() []host.WindowHandle {
		windows.Lock()
		out := make([]host.WindowHandle, len(windows.list))
		for i, w := range windows.list {
			out[i] = host.WindowHandle{Win: w, Native: w.native}
		}
		windows.Unlock()
		return out
	}
	host.UpdateBackgrounds = updateBackgrounds
	host.ContentThemeChanged = contentThemeChanged
	host.ContentLocaleChanged = contentLocaleChanged
	host.ActivationPolicy = activationPolicyString
	host.SetActivationPolicy = setActivationPolicyString
	host.SetTestBackend = func(b driver.Backend) {
		backendOnce.Do(func() { theBackend = b })
	}
	host.SetStopGrace = func(d time.Duration) { stopGrace = d }
	host.FireQuitHook = func() { fire(&App.onQuit) }
	host.DrainMainLoop = loop.drain
}

var (
	backendOnce       sync.Once
	theBackend        driver.Backend
	policyMu          sync.Mutex
	appPolicy         = "regular"
	policyInitialized bool
)

func activationPolicyString() string {
	policyMu.Lock()
	defer policyMu.Unlock()
	if appPolicy == "" {
		return "regular"
	}
	return appPolicy
}

func setActivationPolicyString(p string) {
	if p == "" {
		p = "regular"
	}
	policyMu.Lock()
	appPolicy = p
	inited := policyInitialized
	policyMu.Unlock()
	if inited {
		onMain(func() { backend().App().SetActivationPolicy(activationPolicyString()) })
	}
}

// backend returns the platform backend, creating it on first use.
func backend() driver.Backend {
	backendOnce.Do(func() { theBackend = bootstrap.NewBackend() })
	return theBackend
}
