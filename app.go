package etch

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	hostdevparam "ekesti.dev/etch/internal/devhost/devparam"
	"ekesti.dev/etch/internal/os/bootstrap"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// Application controls the event loop and the lifecycle of the process.
// Use the App singleton.
type Application struct {
	mu        sync.Mutex
	name      string
	version   string
	running   bool
	ready     bool
	readyCh   chan struct{}
	whenReady []func()
	// stateStore is the WindowStateStore, or nil for the file.
	stateStore WindowStateStore
	finished   sync.Once

	// quitting is only touched on the main thread.
	quitting      bool
	stopping      bool        // the quit sequence ran: the event loop is to stop (main thread)
	sessionEnding bool        // OS session shutdown preempted any interactive quit (main thread)
	ended         bool        // the event loop stopped: finish runs (main thread)
	relaunch      bool        // Relaunch: start again once quit (main thread)
	initialized   atomic.Bool // Run initialized the backend (written main thread, read any goroutine)
	background    atomic.Bool // ETCH_BACKGROUND=1: start without stealing OS foreground focus

	// relaunchArgs are Relaunch's arguments, nil for the ones the app
	// started with (main thread).
	relaunchArgs []string

	onReady           listeners[func()]
	onWindowAllClosed listeners[func()]
	onBeforeQuit      listeners[func(*QuitEvent)]
	onWillQuit        listeners[func(*QuitEvent)]
	onQuitCanceled    listeners[func()]
	onQuit            listeners[func()]
	onMemoryWarning   listeners[func()]
	onActivate        listeners[func(bool)]
	onDidBecomeActive listeners[func()]
	onDidResignActive listeners[func()]
	onOpenURL         listeners[func(string)]
	onOpenFile        listeners[func(string)]
	onWindowCreated   listeners[func(*Window)]

	onNotificationClick listeners[func(string)]
}

// App is the application singleton.
var App = &Application{readyCh: make(chan struct{})}

// Run starts the native event loop and blocks until the application quits.
// It must be called from the main goroutine, usually as the last statement
// of main.
//
// SIGINT and SIGTERM quit the application like Quit; a second signal exits
// immediately.
func (a *Application) Run() error {
	if !isMainThread() {
		return errors.New("etch: App.Run must be called from the main goroutine")
	}
	a.mu.Lock()
	if a.running {
		a.mu.Unlock()
		return errors.New("etch: App.Run called twice")
	}
	a.running = true
	a.mu.Unlock()

	b := backend()
	initialPolicy := activationPolicyString()
	bg := envBackgroundMode()
	a.background.Store(bg)
	if err := b.Init(appHandler{}, driver.AppOptions{
		Name:             a.Name(),
		ActivationPolicy: initialPolicy,
		Background:       bg,
	}); err != nil {
		a.mu.Lock()
		a.running = false
		a.mu.Unlock()
		loop.abort()
		return err
	}
	a.initialized.Store(true)
	policyMu.Lock()
	policyInitialized = true
	curPolicy := appPolicy
	if curPolicy == "" {
		curPolicy = "regular"
	}
	policyMu.Unlock()
	if curPolicy != initialPolicy {
		b.App().SetActivationPolicy(curPolicy)
	}
	// Settings made before Run, which the backend could not take yet.
	if host.ThemeInvalidate != nil {
		host.ThemeInvalidate()
	}
	if host.ThemeApply != nil {
		host.ThemeApply()
	}
	if host.LocaleStart != nil {
		host.LocaleStart()
	}
	if host.DockMenuSnapshot != nil {
		if m := host.DockMenuSnapshot(); m != nil {
			b.App().SetDockMenu(m)
		}
	}
	bootstrap.WatchSignals(func() { App.Quit() })
	// Run whatever was scheduled before the event loop existed.
	b.Signal()
	err := b.Run()
	a.finish()
	return err
}

// needsApp panics when main calls something that needs the running app
// before Run: the backend is not initialized yet (on Linux its libraries
// are not even loaded), and main cannot wait for it. Other goroutines
// wait for the app to start instead. call names the method.
func needsApp(call string) {
	if !App.initialized.Load() && isMainThread() {
		panic("etch: " + call + " called before App.Run; call it once the application is ready (App.WhenReady)")
	}
}

// WhenReady calls fn on the main thread once the application has finished
// launching. Windows can only be created after that point. If the
// application is already ready, fn is scheduled right away.
func (a *Application) WhenReady(fn func()) {
	a.mu.Lock()
	if !a.ready {
		a.whenReady = append(a.whenReady, fn)
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	PostOnMain(fn)
}

// IsReady reports whether the application has finished launching.
func (a *Application) IsReady() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ready
}

// Quit closes all windows and then quits. OnBeforeQuit and OnWillQuit
// listeners, as well as the OnClose listeners of every window, can cancel
// it.
func (a *Application) Quit() {
	a.quitWith(false)
}

func (a *Application) quitForReload() {
	a.quitWith(true)
}

func (a *Application) quitWith(reloading bool) {
	PostOnMain(func() {
		if a.stopping {
			backend().Quit()
			return
		}
		if a.prepareQuitWith(reloading) {
			a.stopLoop()
		}
	})
}

// stopGrace is how long the event loop has to stop once the quit sequence
// has run, before the app finishes and exits without it; 0 waits on.
var stopGrace = 3 * time.Second

// stopLoop stops the event loop once the quit sequence has run.
func (a *Application) stopLoop() {
	a.loopStopping()
	backend().Quit()
}

// loopStopping records that the quit sequence has run. Its windows closed,
// the app must not stay behind should the event loop go on: AppKit's has
// been seen to after a relaunch asked for from a daemon's reconnection,
// when every later quit was taken for one already under way. A later quit
// asks the loop to stop again (Quit, QuitRequested), and after stopGrace
// the app finishes and exits anyway.
func (a *Application) loopStopping() {
	a.stopping = true
	if stopGrace > 0 {
		time.AfterFunc(stopGrace, func() { PostOnMain(a.forceStop) })
	}
}

// forceStop finishes the app and exits, should its event loop not have
// stopped in time.
func (a *Application) forceStop() {
	if a.ended {
		return
	}
	a.finish()
	os.Exit(0)
}

// Exit terminates the process immediately with the given exit code,
// without emitting quit events or asking windows.
func (a *Application) Exit(code int) {
	if !a.initialized.Load() {
		os.Exit(code)
	}
	onMain(a.exitCleanup)
	os.Exit(code)
}

func (a *Application) exitCleanup() {
	a.quitting = true
	a.stopping = true
	beginDeferWindowStateSave()
	withWindowsSnapshot(func(list []*Window) {
		for i := len(list) - 1; i >= 0; i-- {
			list[i].destroy()
		}
	})
	endDeferWindowStateSave()
	saveWindowStates()
	backendExiting()
}

// prepareQuit runs the quit sequence on the main thread and reports whether
// the application may quit.
func (a *Application) prepareQuit() bool {
	return a.prepareQuitWith(false)
}

func (a *Application) prepareQuitWith(reloading bool) bool {
	if a.quitting {
		return false
	}
	a.quitting = true
	cancelQuit := func() {
		a.quitting = false
		a.relaunch, a.relaunchArgs = false, nil
		fire(&a.onQuitCanceled)
	}
	before := &QuitEvent{Reloading: reloading}
	fire1(&a.onBeforeQuit, before)
	if a.sessionEnding || a.stopping || a.ended {
		return false
	}
	if before.prevented {
		cancelQuit()
		return false
	}
	aborted := false
	beginDeferWindowStateSave()
	withWindowsSnapshot(func(list []*Window) {
		for i := len(list) - 1; i >= 0; i-- {
			w := list[i]
			if a.sessionEnding || a.stopping || a.ended {
				return
			}
			if !w.close() {
				aborted = true
				return
			}
		}
	})
	endDeferWindowStateSave()
	saveWindowStates()
	if a.sessionEnding || a.stopping || a.ended {
		return false
	}
	if aborted {
		cancelQuit()
		return false
	}
	will := &QuitEvent{Reloading: reloading}
	fire1(&a.onWillQuit, will)
	if a.sessionEnding || a.stopping || a.ended {
		return false
	}
	if will.prevented {
		cancelQuit()
		return false
	}
	// Providers are application-owned, independent of the windows just
	// closed. Persist them before the native loop ends; callers needing
	// error handling may Flush explicitly from a quit listener.
	if host.ClipboardFlush != nil {
		_ = host.ClipboardFlush()
	}
	return true
}

// endSession runs the quit sequence when the OS ends the session
// (Terminating: logout, restart or shutdown on Windows, macOS, and Linux),
// on the main thread before finish. The OS has decided, so it cannot be
// canceled: QuitEvent.SessionEnding is set, and what OnBeforeQuit,
// OnClose and OnWillQuit listeners prevent is ignored.
func (a *Application) endSession() {
	if a.stopping || a.ended || a.sessionEnding {
		return
	}
	a.sessionEnding = true
	a.quitting = true // the windows closing below do not quit
	a.stopping = true // a Quit from a listener only asks the loop to stop
	a.relaunch, a.relaunchArgs = false, nil
	fire1(&a.onBeforeQuit, &QuitEvent{SessionEnding: true})
	beginDeferWindowStateSave()
	withWindowsSnapshot(func(list []*Window) {
		for i := len(list) - 1; i >= 0; i-- {
			w := list[i]
			if w.native != nil {
				fire1(&w.onClose, &CloseEvent{Window: w})
				w.destroy()
			}
		}
	})
	endDeferWindowStateSave()
	saveWindowStates()
	fire1(&a.onWillQuit, &QuitEvent{SessionEnding: true})
	if host.ClipboardFlush != nil {
		_ = host.ClipboardFlush()
	}
}

// finish runs once after the event loop has stopped.
func (a *Application) finish() {
	a.finished.Do(func() {
		a.ended = true
		if host.ClipboardStop != nil {
			host.ClipboardStop()
		}
		backend().Clipboard().Close()
		saveWindowStates()
		fire(&a.onQuit)
		stopDevControl()
		backendExiting()
		if a.relaunch {
			// After OnQuit, which stops taking the command lines of later
			// instances: the new one waits for this process to exit, which
			// holds the single instance lock until then.
			relaunchNow()
		} else if host.UpdaterQuit != nil {
			host.UpdaterQuit()
		}
		loop.shutdown()
	})
}

// backendExiting tells the backend that the process is about to exit,
// once the app has finished (or Exit was called): see
// platform.ExitBackend. Main thread only.
func backendExiting() {
	if b, ok := backend().(driver.ExitBackend); ok {
		b.Exiting()
	}
}

// lastWindowClosed is called on the main thread when the last window has
// been closed.
func (a *Application) lastWindowClosed() {
	if a.quitting {
		return
	}
	if a.onWindowAllClosed.len() > 0 {
		fire(&a.onWindowAllClosed)
		return
	}
	a.Quit()
}

func (a *Application) handleReady() {
	startDevControl()
	if host.AppMenuInit != nil {
		host.AppMenuInit()
	}

	a.mu.Lock()
	a.ready = true
	fns := a.whenReady
	a.whenReady = nil
	a.mu.Unlock()
	close(a.readyCh)

	if host.AppMenuSnapshot != nil {
		backend().SetApplicationMenu(host.AppMenuSnapshot())
	}
	if host.UpdaterReady != nil {
		host.UpdaterReady()
	}
	fire(&a.onReady)
	for _, fn := range fns {
		fn()
	}
	// After the windows the app opens when ready, which URLs may target.
	PostOnMain(launchArgs)
}

// waitReady blocks a goroutine other than the main one until the
// application is ready, or returns early if the event loop shuts down first.
func (a *Application) waitReady() {
	select {
	case <-a.readyCh:
	case <-loop.done():
	}
}

// Name returns the application name. It defaults to the bundle name of a
// packaged app, else to the executable name.
func (a *Application) Name() string {
	a.mu.Lock()
	name := a.name
	a.mu.Unlock()
	if name != "" {
		return name
	}
	if info, ok := packageInfo(); ok && info.Name != "" {
		return info.Name
	}
	return startName
}

// Relaunch quits the app like Quit, then starts it again.
func (a *Application) Relaunch(args ...string) {
	if len(args) == 0 {
		args = nil
	} else {
		args = slices.Clone(args)
	}
	PostOnMain(func() {
		if a.sessionEnding || a.ended {
			return
		}
		if a.stopping {
			a.relaunch = true
			a.relaunchArgs = args
			backend().App().AllowForeground()
			backend().Quit()
			return
		}
		if a.quitting {
			a.relaunch = true
			a.relaunchArgs = args
			backend().App().AllowForeground()
			return
		}
		a.relaunch = true
		a.relaunchArgs = args
		backend().App().AllowForeground()
		if a.prepareQuit() {
			a.stopLoop()
		}
	})
}

// SetName overrides the application name. Call it before Run.
func (a *Application) SetName(name string) {
	a.mu.Lock()
	a.name = name
	a.mu.Unlock()
}

// Version returns the application version, which defaults to the version of
// the packaged app.
func (a *Application) Version() string {
	a.mu.Lock()
	v := a.version
	a.mu.Unlock()
	if v == "" {
		if info, ok := packageInfo(); ok {
			return info.Version
		}
	}
	return v
}

// SetVersion overrides the application version.
func (a *Application) SetVersion(v string) {
	a.mu.Lock()
	a.version = v
	a.mu.Unlock()
}

// Identifier returns the application's bundle or package identifier, if packaged.
func (a *Application) Identifier() string {
	if info, ok := packageInfo(); ok {
		return info.Identifier
	}
	return ""
}

// IsDev reports whether the application is running under an Etch dev session.
func (a *Application) IsDev() bool {
	return hostdevparam.IsDev()
}

// IsPackaged reports whether the application runs from an app bundle
// (created by `etch dev` and `etch build`) rather than a plain executable.
func (a *Application) IsPackaged() bool {
	_, ok := packageInfo()
	return ok
}

// Focus brings the application to the foreground.
func (a *Application) Focus() {
	needsApp("App.Focus")
	onMain(func() { backend().App().Activate() })
}

// IsActive reports whether the application is the active one: the app in
// front on macOS, the app with the window that has the keyboard on Windows
// and Linux, the focused page in browsers.
func (a *Application) IsActive() bool {
	needsApp("App.IsActive")
	return onMainValue(func() bool { return backend().App().IsActive() })
}

// Hide hides all windows of the application (macOS).
func (a *Application) Hide() {
	needsApp("App.Hide")
	onMain(func() { backend().App().Hide() })
}

// Show shows the application after Hide (macOS).
func (a *Application) Show() {
	needsApp("App.Show")
	onMain(func() { backend().App().Unhide() })
}

// IsHidden reports whether the application is hidden (macOS).
func (a *Application) IsHidden() bool {
	needsApp("App.IsHidden")
	return onMainValue(func() bool { return backend().App().IsHidden() })
}

// SetBadge shows text on the application icon; "" clears it. macOS shows
// it on the Dock icon, Windows on the taskbar buttons of the app's windows
// (numbers past 99 as 99+), and Linux on the launcher entry where the dock
// supports it.
func (a *Application) SetBadge(text string) {
	needsApp("App.SetBadge")
	onMain(func() { backend().App().SetBadge(text) })
}

// Badge returns the badge text currently shown on the application icon.
func (a *Application) Badge() string {
	needsApp("App.Badge")
	return onMainValue(func() string { return backend().App().Badge() })
}

// SetBadgeCount shows a counter on the application icon. Zero clears it.
func (a *Application) SetBadgeCount(n int) {
	needsApp("App.SetBadgeCount")
	label := ""
	if n > 0 {
		label = strconv.Itoa(n)
	}
	onMain(func() { backend().App().SetBadge(label) })
}

// AboutPanelOptions customizes the standard about panel.
type AboutPanelOptions struct {
	ApplicationName    string
	ApplicationVersion string
	// Version is the build version shown next to ApplicationVersion.
	Version   string
	Copyright string
	Credits   string
}

// ShowAboutPanel shows the standard about panel (macOS).
func (a *Application) ShowAboutPanel(opts AboutPanelOptions) {
	needsApp("App.ShowAboutPanel")
	onMain(func() { backend().App().ShowAboutPanel(driver.AboutPanelOptions(opts)) })
}

// OnReady is called once the application has finished launching.
func (a *Application) OnReady(fn func()) (off func()) { return a.onReady.add(fn, false) }

// OnWindowAllClosed is called when the last window has been closed, unless
// the application is quitting. Without listeners the application quits;
// registering one keeps it running (the common choice on macOS).
func (a *Application) OnWindowAllClosed(fn func()) (off func()) {
	return a.onWindowAllClosed.add(fn, false)
}

// OnBeforeQuit is called when a quit starts, before windows are closed.
// e.PreventDefault cancels the quit.
//
// When the OS ends the session (logout, restart, shutdown), on Windows
// (WM_ENDSESSION) and macOS (applicationWillTerminate:), OnBeforeQuit,
// the windows' OnClose and OnWillQuit listeners are called too, with
// e.SessionEnding set: the quit cannot be canceled, and the process may
// be ended as soon as the listeners and OnQuit return, so they must do
// their work synchronously, without dialogs or goroutines to wait for.
// They are not called twice: when a quit had already called them, the
// session's end only finishes it. On Linux, Etch hears of no session end:
// at shutdown, and at a logout that stops the user's processes, the app
// gets SIGTERM, which quits like Quit, cancelable.
func (a *Application) OnBeforeQuit(fn func(e *QuitEvent)) (off func()) {
	return a.onBeforeQuit.add(fn, false)
}

// OnWillQuit is called after all windows have been closed, right before the
// event loop stops. e.PreventDefault cancels the quit, unless the OS ends
// the session (e.SessionEnding; see OnBeforeQuit).
func (a *Application) OnWillQuit(fn func(e *QuitEvent)) (off func()) {
	return a.onWillQuit.add(fn, false)
}

// OnQuitCanceled is called when a quit that started was canceled: a
// listener prevented it in OnBeforeQuit or OnWillQuit, or a window kept
// itself open in OnClose. The windows a canceled OnWillQuit had already
// closed stay closed. Apps that track the quit in their own state from
// OnBeforeQuit clear it here; without this event that state would stay set
// although the app goes on running.
func (a *Application) OnQuitCanceled(fn func()) (off func()) {
	return a.onQuitCanceled.add(fn, false)
}

// OnQuit is called after the event loop has stopped, and after the
// windows' states are saved (WindowOptions.StateKey). When the OS ends
// the session, it is called after OnBeforeQuit and OnWillQuit (see
// OnBeforeQuit), and the process may end as soon as it returns: it is the
// last hook, and must finish its work synchronously.
func (a *Application) OnQuit(fn func()) (off func()) { return a.onQuit.add(fn, false) }

// OnMemoryWarning is called on the main thread when the system is short of
// memory: let go of what can be made again, as caches. Phones end apps that
// keep too much; desktops do not report it. Native UI drops its own caches
// after these listeners ran, and the garbage collector returns what it can.
func (a *Application) OnMemoryWarning(fn func()) (off func()) {
	return a.onMemoryWarning.add(fn, false)
}

// OnActivate is called when the application is re-activated, for example by
// clicking its Dock icon (macOS). Apps usually open a window when
// hasVisibleWindows is false.
func (a *Application) OnActivate(fn func(hasVisibleWindows bool)) (off func()) {
	return a.onActivate.add(fn, false)
}

// OnDidBecomeActive is called when the application becomes the active one.
func (a *Application) OnDidBecomeActive(fn func()) (off func()) {
	return a.onDidBecomeActive.add(fn, false)
}

// OnDidResignActive is called when the application stops being active.
func (a *Application) OnDidResignActive(fn func()) (off func()) {
	return a.onDidResignActive.add(fn, false)
}

// OnOpenURL is called when the application is asked to open a URL of a
// scheme it handles: one declared by the app bundle or registered with
// RegisterURLScheme. Register it before Run to receive the URL the app
// was launched with. On Windows and Linux, where a URL starts a new
// instance of the app, use RequestSingleInstanceLock so that the first
// instance gets the URLs of later ones.
func (a *Application) OnOpenURL(fn func(url string)) (off func()) {
	return a.onOpenURL.add(fn, false)
}

// OnOpenFile is called when a file is opened with the application: one
// associated with the application in the OS bundle/registry,
// a file dropped on the Dock icon (macOS), or one passed on the command
// line. Register it before Run to receive the files the app was launched
// with; on Windows and Linux, RequestSingleInstanceLock makes the first
// instance get those of later ones.
func (a *Application) OnOpenFile(fn func(path string)) (off func()) {
	return a.onOpenFile.add(fn, false)
}

// OnNotificationClick is called with the ID of every notification of the
// app that the user clicks, after its OnClick listeners: also one of an
// earlier run, which no Notification of this run holds, such as the one
// whose click launched the app (macOS). Register it before Run to receive
// that one. Give notifications IDs of the app's own, such as the
// conversation they are about, to know what to open.
func (a *Application) OnNotificationClick(fn func(id string)) (off func()) {
	return a.onNotificationClick.add(fn, false)
}

// OnWindowCreated is called for every new window.
func (a *Application) OnWindowCreated(fn func(w *Window)) (off func()) {
	return a.onWindowCreated.add(fn, false)
}

// appHandler receives application events from the backend.
type appHandler struct{}

func (appHandler) Ready()              { App.handleReady() }
func (appHandler) Dispatch()           { loop.drain() }
func (appHandler) Post(fn func()) bool { return loop.post(fn) }
func (appHandler) QuitRequested() bool {
	if App.stopping {
		// The loop goes on although asked to stop: ask again.
		return true
	}
	if !App.prepareQuit() {
		return false
	}
	// The backend stops its loop itself.
	App.loopStopping()
	return true
}
func (appHandler) Terminating() {
	App.endSession()
	App.finish()
}
func (appHandler) Activated(visible bool) {
	fire1(&App.onActivate, visible)
}
func (appHandler) DidBecomeActive() {
	fire(&App.onDidBecomeActive)
}
func (appHandler) DidResignActive() { fire(&App.onDidResignActive) }
func (appHandler) OpenURLs(urls []string) {
	for _, u := range urls {
		fire1(&App.onOpenURL, u)
	}
}
func (appHandler) OpenFiles(paths []string) {
	for _, p := range paths {
		fire1(&App.onOpenFile, p)
	}
}
func (appHandler) MenuItemClicked(id int) {
	if host.MenuItemClicked != nil {
		host.MenuItemClicked(id, FocusedWindow())
	} else if host.ClickPopupItem != nil {
		host.ClickPopupItem(id)
	}
}
func (appHandler) ThemeChanged() {
	if host.ThemeInvalidate != nil {
		host.ThemeInvalidate()
	}
	updateBackgrounds()
	contentThemeChanged()
	if host.ThemeChanged != nil {
		host.ThemeChanged()
	}
}
func (appHandler) MemoryWarning() {
	fire(&App.onMemoryWarning)
	ev := driver.SurfaceEvent{Kind: driver.SurfaceLowMemory, Timestamp: driver.MonotonicNow()}
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if w.native == nil {
				continue
			}
			if w.content {
				(&windowHandler{w}).dispatchSurfaceEvent(ev)
				continue
			}
			if s := w.native.Surface(); s != nil {
				s.SetResidency(driver.ResidencyLowMemory)
			}
		}
	})
}
func (appHandler) DisplaysChanged() {
	Screen.changed()
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			w.syncSurfaceEnv()
		}
	})
}
func (appHandler) LocaleChanged() {
	if host.LocaleChanged != nil {
		host.LocaleChanged()
	}
}
func (appHandler) PowerEvent(event string) {
	if host.PowerEvent != nil {
		host.PowerEvent(event)
	}
}
func (appHandler) HotkeyPressed(id int) {
	if host.HotkeyPressed != nil {
		host.HotkeyPressed(id)
	}
}
func (appHandler) NotificationClicked(id string) {
	if host.NotificationClicked != nil {
		host.NotificationClicked(id)
		return
	}
	fire1(&App.onNotificationClick, id)
}

func (appHandler) NetworkChanged(s driver.NetworkStatus) {
	if host.NetworkChanged != nil {
		host.NetworkChanged(s)
	}
}
func (appHandler) HotkeyBound(id int, keys string) {
	if host.HotkeyBound != nil {
		host.HotkeyBound(id, keys)
	}
}
