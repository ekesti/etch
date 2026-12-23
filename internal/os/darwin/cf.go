//go:build darwin && !ios

package darwin

import (
	"unsafe"

	"github.com/ebitengine/purego"
)

var (
	symCFRunLoopGetMain                  uintptr
	symCFRunLoopSourceCreate             uintptr
	symCFRunLoopAddSource                uintptr
	symCFRunLoopSourceSignal             uintptr
	symCFRunLoopWakeUp                   uintptr
	symCFRelease                         uintptr
	kCFRunLoopCommonModes                uintptr
	symLSSetDefaultHandlerForURLScheme   uintptr
	symLSCopyDefaultHandlerForURLScheme  uintptr
	symIOPSCopyPowerSourcesInfo          uintptr
	symIOPSGetProvidingPowerSourceType   uintptr
	symCGEventSourceSecondsSinceLastType uintptr
	symCGEventGetLocation                uintptr
	symCGDisplayIsBuiltin                uintptr
	symCGDisplayRotation                 uintptr
	symNSBeep                            uintptr
	symGetApplicationEventTarget         uintptr
	symRegisterEventHotKey               uintptr
	symUnregisterEventHotKey             uintptr
	symInstallEventHandler               uintptr
	symGetEventParameter                 uintptr
)

//c0:c noreenter
var (
	//c0:fn symCFRunLoopGetMain
	cfRunLoopGetMain func() uintptr
	//c0:fn symCFRunLoopSourceCreate
	cfRunLoopSourceCreate func(alloc uintptr, order int, ctx unsafe.Pointer) uintptr
	//c0:fn symCFRunLoopAddSource
	cfRunLoopAddSource func(rl, src, mode uintptr)
	//c0:fn symCFRunLoopSourceSignal
	cfRunLoopSourceSignal func(src uintptr)
	//c0:fn symCFRunLoopWakeUp
	cfRunLoopWakeUp func(rl uintptr)
	//c0:fn symCFRelease reenter
	rawCFRelease func(obj uintptr)

	// LaunchServices.
	//c0:fn symLSSetDefaultHandlerForURLScheme
	lsSetDefaultHandlerForURLScheme func(scheme, bundleID id) int32
	//c0:fn symLSCopyDefaultHandlerForURLScheme
	lsCopyDefaultHandlerForURLScheme func(scheme id) id

	// Power.
	//c0:fn symIOPSCopyPowerSourcesInfo
	iopsCopyPowerSourcesInfo func() uintptr
	//c0:fn symIOPSGetProvidingPowerSourceType
	iopsGetProvidingPowerSourceType func(snapshot uintptr) id
	//c0:fn symCGEventSourceSecondsSinceLastType
	cgEventSourceSecondsSinceLastType func(state int32, eventType uint32) float64

	// cgEventGetLocation is CGEventGetLocation: where an event happened,
	// in the display space of Core Graphics.
	//c0:fn symCGEventGetLocation
	cgEventGetLocation func(event uintptr) NSPoint

	//c0:fn symCGDisplayIsBuiltin
	cgDisplayIsBuiltin func(display uint32) bool
	//c0:fn symCGDisplayRotation
	cgDisplayRotation func(display uint32) float64
	//c0:fn symNSBeep
	nsBeep func()

	// Carbon hot keys.
	//c0:fn symGetApplicationEventTarget
	getApplicationEventTarget func() uintptr
	//c0:fn symRegisterEventHotKey
	registerEventHotKey func(keyCode, modifiers uint32, hotKeyID eventHotKeyID, target uintptr, options uint32, outRef *uintptr) int32
	//c0:fn symUnregisterEventHotKey
	unregisterEventHotKey func(ref uintptr) int32
	//c0:fn symInstallEventHandler
	installEventHandler func(target, handler uintptr, numTypes uint32, list *eventTypeSpec, userData uintptr, outRef *uintptr) int32
	//c0:fn symGetEventParameter
	getEventParameter func(event uintptr, name, typ uint32, outType uintptr, size uintptr, outSize uintptr, data unsafe.Pointer) int32
)

func cfRelease(obj uintptr) {
	if obj != 0 {
		rawCFRelease(obj)
	}
}

type eventHotKeyID struct {
	Signature uint32
	ID        uint32
}

type eventTypeSpec struct {
	Class uint32
	Kind  uint32
}

func loadCF() {
	symCFRunLoopGetMain = mustDlsym(libCF, "CFRunLoopGetMain")
	symCFRunLoopSourceCreate = mustDlsym(libCF, "CFRunLoopSourceCreate")
	symCFRunLoopAddSource = mustDlsym(libCF, "CFRunLoopAddSource")
	symCFRunLoopSourceSignal = mustDlsym(libCF, "CFRunLoopSourceSignal")
	symCFRunLoopWakeUp = mustDlsym(libCF, "CFRunLoopWakeUp")
	symCFRelease = mustDlsym(libCF, "CFRelease")
	p := mustDlsym(libCF, "kCFRunLoopCommonModes")
	kCFRunLoopCommonModes = **(**uintptr)(unsafe.Pointer(&p))

	symLSSetDefaultHandlerForURLScheme = mustDlsym(libCoreServices, "LSSetDefaultHandlerForURLScheme")
	symLSCopyDefaultHandlerForURLScheme = mustDlsym(libCoreServices, "LSCopyDefaultHandlerForURLScheme")

	if iokit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err == nil {
		if a, err := purego.Dlsym(iokit, "IOPSCopyPowerSourcesInfo"); err == nil && a != 0 {
			symIOPSCopyPowerSourcesInfo = a
		}
		if a, err := purego.Dlsym(iokit, "IOPSGetProvidingPowerSourceType"); err == nil && a != 0 {
			symIOPSGetProvidingPowerSourceType = a
		}
	}
	symCGEventSourceSecondsSinceLastType = mustDlsym(libCG, "CGEventSourceSecondsSinceLastEventType")
	symCGEventGetLocation = mustDlsym(libCG, "CGEventGetLocation")
	symCGDisplayIsBuiltin = mustDlsym(libCG, "CGDisplayIsBuiltin")
	symCGDisplayRotation = mustDlsym(libCG, "CGDisplayRotation")
	symNSBeep = mustDlsym(libAppKit, "NSBeep")

	symGetApplicationEventTarget = mustDlsym(libCarbon, "GetApplicationEventTarget")
	symRegisterEventHotKey = mustDlsym(libCarbon, "RegisterEventHotKey")
	symUnregisterEventHotKey = mustDlsym(libCarbon, "UnregisterEventHotKey")
	symInstallEventHandler = mustDlsym(libCarbon, "InstallEventHandler")
	symGetEventParameter = mustDlsym(libCarbon, "GetEventParameter")
}

// constString reads an exported NSString constant such as
// NSPasteboardTypeString.
func constString(lib uintptr, name string) id {
	p, err := purego.Dlsym(lib, name)
	if err != nil || p == 0 {
		return 0
	}
	return **(**id)(unsafe.Pointer(&p))
}
