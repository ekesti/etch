//go:build darwin && !ios

package darwin

import (
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

// Backend is the macOS implementation of platform.Backend.
type Backend struct {
	h        driver.AppHandler
	app      id
	delegate id
	source   uintptr
	mainLoop uintptr

	// background is AppOptions.Background: the app does not come to the
	// front as it finishes launching, and while it is not the active app
	// ShowInactive orders windows in behind the active app's.
	background bool

	// Lookup tables for Objective-C callbacks. Main thread only.
	byDelegate map[id]*window
	byNSWindow map[id]*window
	bySurface  map[id]*surface
	byAccess   map[id]*accessElement

	menuTarget id
	menuItems  map[int][]id

	trays       map[id]*tray
	hotkeys     map[int]uintptr
	hkInstalled bool

	// sparePopovers are the NSPopovers of closed popover flyouts, which
	// the next ones show in (takePopover); closingPopovers those of them
	// that have not finished closing yet, whose delegate is spareDelegate
	// until they have (givePopover). Main thread only.
	sparePopovers   []id
	closingPopovers map[id]bool
	spareDelegate   id

	notifyDelegate id
	// notifyAnswered records that the user has answered whether the app
	// may show notifications; notifyWaiting holds those shown meanwhile.
	notifyAnswered  bool
	notifyWaiting   []waitingNotification
	notifyPreparing map[string]func()

	stepping       int
	quitAfterModal bool
	running        atomic.Bool
	quitting       atomic.Bool
	signaled       atomic.Bool

	// orderingChildren tells that child windows are being ordered above
	// their parent, or out with it (child_window.go): what AppKit tells
	// of their ordering then orders nothing more.
	orderingChildren bool

	dockProgress dockProgress
	// openedAtLogin records whether the system started the app as a login
	// item (WasOpenedAtLogin).
	openedAtLogin bool
	// dockMenu is returned by applicationDockMenu: (retained).
	dockMenu      id
	dockMenuOwner int
	// dockIcon is the image SetDockIcon gave (retained), given again as
	// the app turns regular.
	dockIcon id

	memPressureMu    sync.Mutex
	memPressureSrc   uintptr
	memPressureQueue uintptr

	cursorMoveFn  func(driver.Point)
	lastCursor    driver.Point
	hasLastCursor bool
}

// New creates the macOS backend.
func New() *Backend {
	load()
	return &Backend{
		byDelegate: map[id]*window{},
		byNSWindow: map[id]*window{},
		bySurface:  map[id]*surface{},
		byAccess:   map[id]*accessElement{},
		menuItems:  map[int][]id{},
		trays:      map[id]*tray{},
		hotkeys:    map[int]uintptr{},
	}
}

var theBackend *Backend

func (b *Backend) Name() string { return "darwin" }

// suppressActivation reports whether AppOptions.Background is active while
// another application holds macOS foreground focus, so window show/focus calls
// must not steal focus or activate the process. When the user physically clicks
// or activates this app, isActive becomes true and normal native focus applies.
func (b *Backend) suppressActivation() bool {
	return b != nil && b.background && b.app != 0 && !sendBool(b.app, "isActive")
}

func (b *Backend) IsMainThread() bool {
	return pthreadMainNP() != 0
}

const (
	nsApplicationActivationPolicyRegular    = 0
	nsApplicationActivationPolicyAccessory  = 1
	nsApplicationActivationPolicyProhibited = 2
)

func activationPolicy(p string) uintptr {
	switch p {
	case "accessory":
		return nsApplicationActivationPolicyAccessory
	case "prohibited":
		return nsApplicationActivationPolicyProhibited
	}
	return nsApplicationActivationPolicyRegular
}

func (b *Backend) Init(h driver.AppHandler, opts driver.AppOptions) error {
	b.h = h
	b.background = opts.Background
	theBackend = b
	registerClasses()

	// AppKit's AutoFill heuristics watch every text input client for
	// contact and password fields, in a helper process ("AutoFill (App)")
	// and with sync calls that cost CPU and stall scrolling on macOS 26.
	// Etch draws its own text fields, which never take those suggestions.
	// Ghostty, Zed and Chromium turn it off the same way. macOS 26 reads
	// NSAutoFillHeuristicControllerEnabled; macOS 27 reads only
	// NSAutoFillHeuristicsEnabled, and without it starts Safari's AutoFill
	// helper as soon as a view takes text input.
	// Turn off macOS AutoFill heuristics cleanly inside a pool.
	withPool(func() {
		no := nsBool(false)
		send(send(class("NSUserDefaults"), "standardUserDefaults"), "registerDefaults:",
			uintptr(send(class("NSDictionary"), "dictionaryWithObjects:forKeys:",
				uintptr(nsArray(no, no)),
				uintptr(nsArray(nsString("NSAutoFillHeuristicControllerEnabled"), nsString("NSAutoFillHeuristicsEnabled"))))))

		b.app = send(class("NSApplication"), "sharedApplication")
		send(b.app, "setActivationPolicy:", activationPolicy(opts.ActivationPolicy))
		// No automatic "Show Tab Bar" items and window tabbing.
		send(class("NSWindow"), "setAllowsAutomaticWindowTabbing:", 0)

		b.delegate = alloc("EtchAppDelegate")
		send(b.app, "setDelegate:", uintptr(b.delegate))
		b.menuTarget = alloc("EtchMenuTarget")
		b.attachNotificationDelegate()

		// A run loop source drives the queue of functions posted from other
		// goroutines. It fires in every run loop mode, including while menus
		// are tracked, windows are resized and modal dialogs run.
		b.mainLoop = cfRunLoopGetMain()
		var ctx [10]uintptr // CFRunLoopSourceContext; perform is the last field
		ctx[9] = dispatchCallback
		b.source = cfRunLoopSourceCreate(0, 0, unsafe.Pointer(&ctx[0]))
		cfRunLoopAddSource(b.mainLoop, b.source, kCFRunLoopCommonModes)

		// Appearance (dark mode) and display configuration changes.
		send(b.app, "addObserver:forKeyPath:options:context:", uintptr(b.delegate), uintptr(nsString("effectiveAppearance")), 1, 0)
		center := send(class("NSNotificationCenter"), "defaultCenter")
		send(center, "addObserver:selector:name:object:", uintptr(b.delegate), uintptr(sel("screensChanged:")),
			uintptr(nsString("NSApplicationDidChangeScreenParametersNotification")), 0)
		// The accent color, and the display settings of accessibility.
		send(center, "addObserver:selector:name:object:", uintptr(b.delegate), uintptr(sel("preferencesChanged:")),
			uintptr(nsString("NSSystemColorsDidChangeNotification")), 0)
		send(send(workspace(), "notificationCenter"), "addObserver:selector:name:object:", uintptr(b.delegate), uintptr(sel("preferencesChanged:")),
			uintptr(nsString("NSWorkspaceAccessibilityDisplayOptionsDidChangeNotification")), 0)
		// The languages and regional formats of the user: Foundation tells of
		// a new current locale, and System Settings of new languages, a new
		// time and date format, which the current locale may not change. The
		// time format's notification comes before the current locale has the
		// new format, so the region is read again at the current locale's,
		// which Foundation posts under the constant's value, not its name.
		send(center, "addObserver:selector:name:object:", uintptr(b.delegate), uintptr(sel("localeChanged:")),
			uintptr(currentLocaleDidChange()), 0)
		distributed := send(class("NSDistributedNotificationCenter"), "defaultCenter")
		for _, name := range []string{"AppleLanguagePreferencesChangedNotification", "AppleTimePreferencesChangedNotification", "AppleDatePreferencesChangedNotification"} {
			send(distributed, "addObserver:selector:name:object:", uintptr(b.delegate), uintptr(sel("localeChanged:")), uintptr(nsString(name)), 0)
		}
		b.startMemoryPressureMonitor()
	})
	return nil
}

const (
	dispatchMemoryPressureNormal   uintptr = 0x1
	dispatchMemoryPressureWarn     uintptr = 0x2
	dispatchMemoryPressureCritical uintptr = 0x4
)

var (
	memPressureBindOnce      sync.Once
	memPressureAvailable     bool
	memDispatchQueueCreate   func(label *byte, attr uintptr) uintptr
	memDispatchSourceCreate  func(sourceType, handle, mask, queue uintptr) uintptr
	memDispatchSourceGetData func(source uintptr) uintptr
	memDispatchSetHandler    func(source, handler uintptr)
	memDispatchResume        func(obj uintptr)
	memDispatchSourceCancel  func(source uintptr)
	memDispatchRelease       func(obj uintptr)
	memPressureSourceType    uintptr
)

func bindMemoryPressureAPI() bool {
	memPressureBindOnce.Do(func() {
		srcType, err := purego.Dlsym(purego.RTLD_DEFAULT, "_dispatch_source_type_memorypressure")
		if err != nil || srcType == 0 {
			return
		}
		for _, sym := range []string{
			"dispatch_queue_create",
			"dispatch_source_create",
			"dispatch_source_get_data",
			"dispatch_source_set_event_handler",
			"dispatch_resume",
			"dispatch_source_cancel",
			"dispatch_release",
		} {
			if p, err := purego.Dlsym(purego.RTLD_DEFAULT, sym); err != nil || p == 0 {
				return
			}
		}
		purego.RegisterLibFunc(&memDispatchQueueCreate, purego.RTLD_DEFAULT, "dispatch_queue_create")
		purego.RegisterLibFunc(&memDispatchSourceCreate, purego.RTLD_DEFAULT, "dispatch_source_create")
		purego.RegisterLibFunc(&memDispatchSourceGetData, purego.RTLD_DEFAULT, "dispatch_source_get_data")
		purego.RegisterLibFunc(&memDispatchSetHandler, purego.RTLD_DEFAULT, "dispatch_source_set_event_handler")
		purego.RegisterLibFunc(&memDispatchResume, purego.RTLD_DEFAULT, "dispatch_resume")
		purego.RegisterLibFunc(&memDispatchSourceCancel, purego.RTLD_DEFAULT, "dispatch_source_cancel")
		purego.RegisterLibFunc(&memDispatchRelease, purego.RTLD_DEFAULT, "dispatch_release")
		memPressureSourceType = srcType
		memPressureAvailable = true
	})
	return memPressureAvailable
}

func (b *Backend) startMemoryPressureMonitor() {
	if !bindMemoryPressureAPI() {
		return
	}
	b.memPressureMu.Lock()
	defer b.memPressureMu.Unlock()
	if b.memPressureSrc != 0 {
		return
	}
	label := []byte("etch.mempressure\x00")
	q := memDispatchQueueCreate(&label[0], 0)
	if q == 0 {
		return
	}
	mask := dispatchMemoryPressureNormal | dispatchMemoryPressureWarn | dispatchMemoryPressureCritical
	src := memDispatchSourceCreate(memPressureSourceType, 0, mask, q)
	if src == 0 {
		memDispatchRelease(q)
		return
	}
	blk := newBlock(func(_ objc.Block) {
		var flags uintptr
		if memDispatchSourceGetData != nil {
			flags = memDispatchSourceGetData(src)
		}
		b.post(func() {
			b.handleMemoryPressure(flags)
		})
	})
	memDispatchSetHandler(src, uintptr(blk))
	blk.Release()
	memDispatchResume(src)
	b.memPressureQueue = q
	b.memPressureSrc = src
}

func (b *Backend) stopMemoryPressureMonitor() {
	b.memPressureMu.Lock()
	src := b.memPressureSrc
	q := b.memPressureQueue
	b.memPressureSrc = 0
	b.memPressureQueue = 0
	b.memPressureMu.Unlock()
	if src != 0 && memDispatchSourceCancel != nil && memDispatchRelease != nil {
		memDispatchSourceCancel(src)
		memDispatchRelease(src)
	}
	if q != 0 && memDispatchRelease != nil {
		memDispatchRelease(q)
	}
}

func (b *Backend) handleMemoryPressure(flags uintptr) {
	if b == nil {
		return
	}
	if flags&(dispatchMemoryPressureWarn|dispatchMemoryPressureCritical) != 0 || flags == 0 {
		b.broadcastLowMemory()
		return
	}
	if flags&dispatchMemoryPressureNormal != 0 {
		b.broadcastMemoryNormal()
	}
}

func (b *Backend) broadcastLowMemory() {
	if b == nil {
		return
	}
	if b.h != nil {
		b.h.MemoryWarning()
		return
	}
	now := driver.MonotonicNow()
	for _, s := range b.bySurface {
		if s != nil {
			s.send(driver.SurfaceEvent{Kind: driver.SurfaceLowMemory, Timestamp: now})
		}
	}
}

func (b *Backend) broadcastMemoryNormal() {
	if b == nil {
		return
	}
	now := driver.MonotonicNow()
	for _, s := range b.bySurface {
		if s != nil {
			s.send(driver.SurfaceEvent{Kind: driver.SurfaceMemoryNormal, Timestamp: now})
		}
	}
}

var dispatchCallback = purego.NewCallback(func(info uintptr) {
	if theBackend != nil {
		theBackend.signaled.Store(false)
	}
	withPool(func() {
		theBackend.h.Dispatch()
	})
})

func (b *Backend) Run() error {
	b.quitting.Store(false)
	b.running.Store(true)
	defer b.running.Store(false)
	defer b.stopMemoryPressureMonitor()
	send(b.app, "run")
	return nil
}

func (b *Backend) Quit() {
	b.quitting.Store(true)
	if send(b.app, "modalWindow") != 0 {
		// stop: would end the modal session (an app-modal dialog) rather
		// than the event loop: abort the session, and stop once it has
		// unwound (see runPanel).
		b.quitAfterModal = true
		send(b.app, "abortModal")
		return
	}
	b.stopMemoryPressureMonitor()
	send(b.app, "stop:", 0)
	// stop: takes effect after the next event; make sure there is one.
	b.postEvent(0)
}

// Stopping reports whether Quit has been called on the macOS event loop.
func (b *Backend) Stopping() bool { return b.quitting.Load() }

func (b *Backend) Signal() {
	if b.source != 0 && b.signaled.CompareAndSwap(false, true) {
		cfRunLoopSourceSignal(b.source)
		cfRunLoopWakeUp(b.mainLoop)
	}
}

const (
	nsEventTypeApplicationDefined = 15
	wakeSubtype                   = 0x6d67 // 'mg'
)

func (b *Backend) postEvent(subtype int16) {
	withPool(func() {
		ev := msgOtherEvent(class("NSEvent"), sel("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
			nsEventTypeApplicationDefined, NSPoint{}, 0, 0, 0, 0, subtype, 0, 0)
		send(b.app, "postEvent:atStart:", uintptr(ev), 1)
	})
}

var stepRefs struct {
	once                         sync.Once
	nsDate                       id
	selDateWithTimeIntervalSince objc.SEL
	selNextEvent                 objc.SEL
	selType                      objc.SEL
	selSubtype                   objc.SEL
	selSendEvent                 objc.SEL
	defaultRunLoopMode           id
}

func (b *Backend) Step() {
	if b.quitting.Load() {
		return
	}
	b.stepping++
	defer func() { b.stepping-- }()
	stepRefs.once.Do(func() {
		stepRefs.nsDate = class("NSDate")
		stepRefs.selDateWithTimeIntervalSince = sel("dateWithTimeIntervalSinceNow:")
		stepRefs.selNextEvent = sel("nextEventMatchingMask:untilDate:inMode:dequeue:")
		stepRefs.selType = sel("type")
		stepRefs.selSubtype = sel("subtype")
		stepRefs.selSendEvent = sel("sendEvent:")
		stepRefs.defaultRunLoopMode = cachedNSString("kCFRunLoopDefaultMode")
	})
	withPool(func() {
		until := msgDateSince(stepRefs.nsDate, stepRefs.selDateWithTimeIntervalSince, 0.5)
		ev := msgNextEvent(b.app, stepRefs.selNextEvent, ^uint64(0), until, stepRefs.defaultRunLoopMode, true)
		if ev == 0 {
			return
		}
		if int(sendSel0(ev, stepRefs.selType)) == nsEventTypeApplicationDefined && int16(sendSel0(ev, stepRefs.selSubtype)) == wakeSubtype {
			return
		}
		sendSel1(b.app, stepRefs.selSendEvent, uintptr(ev))
	})
}

// Wake makes a pending Step return. It is called from any goroutine.
func (b *Backend) Wake() {
	if b.app == 0 {
		return
	}
	b.postEvent(wakeSubtype)
}

func (b *Backend) App() driver.AppController   { return appController{b} }
func (b *Backend) Dialogs() driver.Dialogs     { return dialogs{b} }
func (b *Backend) Clipboard() driver.Clipboard { return clipboard{} }
func (b *Backend) Shell() driver.Shell         { return shell{} }
func (b *Backend) Screen() driver.Screen       { return screen{b} }
func (b *Backend) Theme() driver.Theme         { return theme{b} }
func (b *Backend) Power() driver.Power         { return power{b} }
func (b *Backend) Secrets() driver.Secrets     { return secrets{} }

var classesOnce bool

func registerClasses() {
	if classesOnce {
		return
	}
	classesOnce = true
	registerAppDelegate()
	registerWindowClasses()
	registerSurfaceClass()
	registerClipboardClass()
	registerAccessClass()
	registerMenuTarget()
	registerTrayTarget()
	registerNotificationDelegate()
}

const (
	nsTerminateCancel = 0
	nsTerminateNow    = 1

	kCoreEventClass       = 0x61657674 // 'aevt'
	kAEQuitApplication    = 0x71756974 // 'quit'
	kAEQuitReason         = 0x7768793f // 'why?'
	kAELogOut             = 0x6c6f676f // 'logo'
	kAEReallyLogOut       = 0x726c676f // 'rlgo'
	kAEShowRestartDialog  = 0x72727374 // 'rrst'
	kAERestart            = 0x72657374 // 'rest'
	kAEShowShutdownDialog = 0x7273646e // 'rsdn'
	kAEShutDown           = 0x73687574 // 'shut'
	aeTypeEnumerated      = 0x656e756d // 'enum'
	aeTypeType            = 0x74797065 // 'type'
	keyErrorNumber        = 0x6572726E // 'errn'
	userCanceledErr       = -128
)

func isSessionEndingQuitReason(code uint32) bool {
	switch code {
	case kAELogOut, kAEReallyLogOut, kAEShowRestartDialog, kAERestart, kAEShowShutdownDialog, kAEShutDown:
		return true
	default:
		return false
	}
}

func isSessionEndingQuitEvent(event id) bool {
	if event == 0 {
		return false
	}
	desc := send(event, "attributeDescriptorForKeyword:", kAEQuitReason)
	if desc == 0 {
		return false
	}
	var code uint32
	switch uint32(send(desc, "descriptorType")) {
	case aeTypeEnumerated:
		code = uint32(send(desc, "enumCodeValue"))
	case aeTypeType:
		code = uint32(send(desc, "typeCodeValue"))
	default:
		code = uint32(send(desc, "enumCodeValue"))
		if code == 0 {
			code = uint32(send(desc, "typeCodeValue"))
		}
		if code == 0 {
			code = uint32(send(desc, "int32Value"))
		}
	}
	return isSessionEndingQuitReason(code)
}

func registerAppDelegate() {
	classDef("EtchAppDelegate", "NSObject", []string{"NSApplicationDelegate"}, []objc.MethodDef{
		method("applicationWillFinishLaunching:", func(self id, _ objc.SEL, n id) {
			// Handle the quit Apple Event (Dock > Quit, AppleScript, logout)
			// ourselves so the sender gets a proper reply while Run still
			// returns normally. AppKit installs its default handlers right
			// before this notification.
			aem := send(class("NSAppleEventManager"), "sharedAppleEventManager")
			send(aem, "setEventHandler:andSelector:forEventClass:andEventID:", uintptr(self),
				uintptr(sel("etchHandleQuitEvent:withReplyEvent:")), kCoreEventClass, kAEQuitApplication)
			// Observe NSWorkspaceWillPowerOffNotification unconditionally so OS
			// logout/restart/shutdown always reaches Terminating() even if Power().Watch()
			// was not enabled by the app.
			workspace := send(send(class("NSWorkspace"), "sharedWorkspace"), "notificationCenter")
			send(workspace, "addObserver:selector:name:object:", uintptr(self),
				uintptr(sel("etchWillPowerOff:")), uintptr(nsString("NSWorkspaceWillPowerOffNotification")), 0)
		}),
		method("applicationDidFinishLaunching:", func(self id, _ objc.SEL, n id) {
			b := theBackend
			// AppKit sends this notification while it handles the Apple
			// Event that launched the app, which it delivers only after
			// applicationWillFinishLaunching:.
			b.openedAtLogin = launchedAsLoginItem()
			if send(b.app, "activationPolicy") == nsApplicationActivationPolicyRegular && !b.background {
				// Plain executables (go run) do not come to the front on
				// their own.
				send(b.app, "activateIgnoringOtherApps:", 1)
			}
			b.h.Ready()
		}),
		// terminate: (Cmd+Q and the Quit menu item) ends up here. Rather
		// than letting AppKit exit the process, stop the run loop so Run
		// returns and deferred cleanup in main runs.
		method("applicationShouldTerminate:", func(self id, _ objc.SEL, app id) uint {
			b := theBackend
			if b.h.QuitRequested() {
				b.Quit()
			}
			return nsTerminateCancel
		}),
		// Power and session notifications (Backend.Power().Watch).
		method("etchPowerNotification:", func(self id, _ objc.SEL, n id) {
			if event := powerEvents[goString(send(n, "name"))]; event != "" {
				theBackend.h.PowerEvent(event)
			}
		}),
		method("etchHandleQuitEvent:withReplyEvent:", func(self id, _ objc.SEL, event, reply id) {
			b := theBackend
			if isSessionEndingQuitEvent(event) {
				b.h.Terminating()
				b.Quit()
				return
			}
			if b.h.QuitRequested() {
				b.Quit()
				return
			}
			if reply != 0 {
				canceled := int32(userCanceledErr)
				code := send(class("NSAppleEventDescriptor"), "descriptorWithInt32:", uintptr(uint32(canceled)))
				send(reply, "setParamDescriptor:forKeyword:", uintptr(code), keyErrorNumber)
			}
		}),
		method("etchWillPowerOff:", func(self id, _ objc.SEL, n id) {
			theBackend.h.Terminating()
			theBackend.Quit()
		}),
		method("applicationWillTerminate:", func(self id, _ objc.SEL, n id) {
			if pointerMonitorStop != nil {
				pointerMonitorStop()
			}
			theBackend.h.Terminating()
		}),
		method("applicationDockMenu:", func(self id, _ objc.SEL, app id) id {
			return theBackend.dockMenu
		}),
		method("applicationShouldHandleReopen:hasVisibleWindows:", func(self id, _ objc.SEL, app id, visible bool) bool {
			theBackend.h.Activated(visible)
			return true
		}),
		method("applicationDidBecomeActive:", func(self id, _ objc.SEL, n id) {
			clipboardWatchSetActive(true)
			theBackend.h.DidBecomeActive()
		}),
		method("applicationDidResignActive:", func(self id, _ objc.SEL, n id) {
			clipboardWatchSetActive(false)
			theBackend.h.DidResignActive()
		}),
		method("application:openURLs:", func(self id, _ objc.SEL, app id, urls id) {
			var files, links []string
			for _, u := range arrayItems(urls) {
				if sendBool(u, "isFileURL") {
					files = append(files, goString(send(u, "path")))
				} else {
					links = append(links, goString(send(u, "absoluteString")))
				}
			}
			if len(files) > 0 {
				theBackend.h.OpenFiles(files)
			}
			if len(links) > 0 {
				theBackend.h.OpenURLs(links)
			}
		}),
		method("applicationSupportsSecureRestorableState:", func(self id, _ objc.SEL, app id) bool { return true }),
		method("applicationShouldTerminateAfterLastWindowClosed:", func(self id, _ objc.SEL, app id) bool { return false }),
		method("observeValueForKeyPath:ofObject:change:context:", func(self id, _ objc.SEL, keyPath, object, change id, ctx uintptr) {
			if goString(keyPath) == "effectiveAppearance" {
				theBackend.refreshSystemBackings()
				theBackend.h.ThemeChanged()
			}
		}),
		method("screensChanged:", func(self id, _ objc.SEL, n id) {
			primaryScreenHeightCache.bits.Store(0)
			theBackend.h.DisplaysChanged()
		}),
		method("preferencesChanged:", func(self id, _ objc.SEL, n id) {
			theBackend.refreshSystemBackings()
			theBackend.h.ThemeChanged()
		}),
		method("localeChanged:", func(self id, _ objc.SEL, n id) {
			theBackend.h.LocaleChanged()
		}),
	})
}

type appController struct{ b *Backend }

func (a appController) SetActivationPolicy(p string) {
	send(a.b.app, "setActivationPolicy:", activationPolicy(p))
	if p == "regular" && a.b.dockIcon != 0 {
		// The Dock tile a process gets as it turns regular shows its
		// bundle's icon, or the generic one, whatever icon the app set
		// before: AppKit keeps applicationIconImage but does not give it
		// to the new tile. Given again, it reaches the tile.
		send(a.b.app, "setApplicationIconImage:", uintptr(a.b.dockIcon))
	}
	if p == "regular" && !a.b.suppressActivation() {
		send(a.b.app, "activateIgnoringOtherApps:", 1)
	}
}

func (a appController) Activate()                               { send(a.b.app, "activateIgnoringOtherApps:", 1) }
func (a appController) AllowForeground()                        {}
func (a appController) WithActivationToken(_ string, fn func()) { fn() }
func (a appController) Hide()                                   { send(a.b.app, "hide:", 0) }
func (a appController) Unhide()                                 { send(a.b.app, "unhide:", 0) }
func (a appController) IsHidden() bool                          { return sendBool(a.b.app, "isHidden") }
func (a appController) IsActive() bool                          { return sendBool(a.b.app, "isActive") }

func (a appController) SetBadge(label string) {
	withPool(func() {
		tile := send(a.b.app, "dockTile")
		var s id
		if label != "" {
			s = nsString(label)
		}
		send(tile, "setBadgeLabel:", uintptr(s))
	})
}

func (a appController) Badge() string {
	return goString(send(send(a.b.app, "dockTile"), "badgeLabel"))
}

func (a appController) Bounce(critical bool) int {
	kind := 10 // NSInformationalRequest
	if critical {
		kind = 0 // NSCriticalRequest
	}
	return sendInt(a.b.app, "requestUserAttention:", uintptr(kind))
}

func (a appController) CancelBounce(requestID int) {
	send(a.b.app, "cancelUserAttentionRequest:", uintptr(requestID))
}

func (a appController) SetDockMenu(m *driver.Menu) {
	b := a.b
	if b.dockMenuOwner == 0 {
		b.dockMenuOwner = newOwner()
	}
	withPool(func() {
		dropOwner(b.dockMenuOwner)
		release(b.dockMenu)
		b.dockMenu = 0
		if m != nil {
			b.dockMenu = retain(b.buildMenu(m, "", b.dockMenuOwner))
		}
	})
}

func (a appController) SetDockIcon(png []byte) error {
	var err error
	withPool(func() {
		var img id
		if len(png) > 0 {
			img = send(send(class("NSImage"), "alloc"), "initWithData:", uintptr(nsData(png)))
			if img == 0 {
				err = errInvalidImage
				return
			}
		}
		send(a.b.app, "setApplicationIconImage:", uintptr(img))
		release(a.b.dockIcon)
		a.b.dockIcon = img
	})
	return err
}

func (a appController) ShowAboutPanel(o driver.AboutPanelOptions) {
	withPool(func() {
		dict := send(class("NSMutableDictionary"), "dictionary")
		set := func(key, value string) {
			if value != "" {
				send(dict, "setObject:forKey:", uintptr(nsString(value)), uintptr(nsString(key)))
			}
		}
		set("ApplicationName", o.ApplicationName)
		set("ApplicationVersion", o.ApplicationVersion)
		set("Version", o.Version)
		set("Copyright", o.Copyright)
		if o.Credits != "" {
			credits := autorelease(send(send(class("NSAttributedString"), "alloc"), "initWithString:", uintptr(nsString(o.Credits))))
			send(dict, "setObject:forKey:", uintptr(credits), uintptr(nsString("Credits")))
		}
		if !a.b.suppressActivation() {
			send(a.b.app, "activateIgnoringOtherApps:", 1)
		}
		send(a.b.app, "orderFrontStandardAboutPanelWithOptions:", uintptr(dict))
	})
}

func (a appController) Package() (driver.PackageInfo, bool) {
	var info driver.PackageInfo
	ok := false
	withPool(func() {
		bundle := send(class("NSBundle"), "mainBundle")
		path := goString(send(bundle, "bundlePath"))
		if !strings.HasSuffix(path, ".app") {
			return
		}
		ok = true
		get := func(key string) string {
			return goString(send(bundle, "objectForInfoDictionaryKey:", uintptr(nsString(key))))
		}
		info.Name = get("CFBundleDisplayName")
		if info.Name == "" {
			info.Name = get("CFBundleName")
		}
		info.Version = get("CFBundleShortVersionString")
		info.Identifier = goString(send(bundle, "bundleIdentifier"))
	})
	return info, ok
}

func (a appController) AddRecentDocument(path string) error {
	withPool(func() {
		send(send(class("NSDocumentController"), "sharedDocumentController"), "noteNewRecentDocumentURL:", uintptr(fileURL(path)))
	})
	return nil
}

func (a appController) ClearRecentDocuments() error {
	withPool(func() {
		send(send(class("NSDocumentController"), "sharedDocumentController"), "clearRecentDocuments:", 0)
	})
	return nil
}

func (appController) SetJumpList(driver.JumpList) error { return driver.ErrUnsupported }

var (
	_ driver.AttachedPanelBackend = (*Backend)(nil)
	_ driver.CapabilityBackend    = (*Backend)(nil)
)

// SupportsAttachedPanel reports true on macOS where non-activating AppKit NSPanel
// companion windows can attach to parent windows without stealing active focus.
func (b *Backend) SupportsAttachedPanel() bool { return true }

// Capabilities reports desktop features supported on macOS.
func (b *Backend) Capabilities() driver.Capability {
	caps := driver.CapClipboardWatch | driver.CapTray | driver.CapGlobalShortcut |
		driver.CapSecrets | driver.CapTrash | driver.CapRecentDocuments |
		driver.CapAppMenu
	if _, err := bundlePath(); err == nil && mainAppService() != 0 {
		caps |= driver.CapLoginItem
	}
	if loadQuickLook() == nil && hasClass("QLPreviewPanel") {
		caps |= driver.CapPreviewItem
	}
	return caps
}
