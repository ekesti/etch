package input

import (
	"context"
	"image"
	"time"

	"ekesti.dev/etch/sys/transfer"
)

const (
	TouchSlop = 8   // DIPs
	LongPress = 500 // milliseconds
)

// FrameEpoch is the process-wide monotonic epoch for SurfaceEvent timestamps and View clocks.
var FrameEpoch = time.Now()

// EmbeddedView is an embedded native view placed under a surface.
type EmbeddedView interface {
	// Focus gives the embedded view the keyboard.
	Focus()
	// Blur returns keyboard focus from the embedded view back to its host
	// surface if this view currently holds focus. No-op when unfocused or closed.
	Blur()
	// TabInto gives the embedded view the keyboard as Tab does.
	TabInto(back bool)
	// Close destroys or detaches the embedded view.
	Close()
}

// NativeViewSnapshotter captures the current visual contents of an embedded
// native view as an image.Image for composited screenshots and Window.Capture.
type NativeViewSnapshotter func(ctx context.Context) (image.Image, error)

// SnapshotEmbeddedView is an optional EmbeddedView extension for views
// (such as test mocks) that supply a snapshotter directly without a host window.
type SnapshotEmbeddedView interface {
	Snapshotter() NativeViewSnapshotter
}

// DragSessionFormat carries an unguessable, process-local registry key.
const DragSessionFormat transfer.Format = "application/x-etch-drag-session"

// DragRequest starts a native drag on the main thread during a pointer gesture.
type DragRequest struct {
	Data                      transfer.Data
	Operations                transfer.Operation
	Session                   string
	X, Y                      float64
	Preview                   []byte // premultiplied BGRA, one pixel per DIP
	Width, Height, HotX, HotY int
	Done                      func(transfer.Result)
}

// DataDragEvent is a synchronous destination query.
type DataDragEvent struct {
	Offer     transfer.Offer
	Session   string
	Local     any
	Data      transfer.Data
	Operation transfer.Operation
	Formats   []transfer.Format
	HasFiles  bool
	Resolved  bool
}

// SurfaceEventKind is the kind of a SurfaceEvent.
type SurfaceEventKind uint8

const (
	SurfaceFrame SurfaceEventKind = iota
	SurfaceResize
	PointerMove
	PointerDown
	PointerUp
	PointerCancel
	PointerLeave
	PointerScroll
	PointerZoom
	KeyPressed
	KeyReleased
	ModifiersChanged
	RawKeyPressed
	RawKeyReleased
	TextInput
	TextComposition
	SurfaceFocus
	SurfaceBlur
	SurfaceCommand
	SurfaceCommandEnabled
	FileDragOver
	FileDragLeave
	FileDrop
	AccessibilityOn
	AccessibilityOff
	AccessAction
	SurfaceShown
	SurfaceHidden
	DataDragOver
	DataDragLeave
	DataDrop
	SurfaceRenew
	ViewPress
	ViewTabOut
	SurfaceLowMemory
	ViewKey
	TouchDown
	TouchMove
	TouchUp
	TouchCancel
	DragRegionAt
	PointerLookUp
)

// EditCommands are the menu roles of edit commands sent as SurfaceCommand.
var EditCommands = map[string]bool{
	"copy": true, "cut": true, "paste": true, "pasteAndMatchStyle": true,
	"undo": true, "redo": true, "delete": true, "selectAll": true,
}

// EventOutcome reports how a surface handler processed a SurfaceEvent.
type EventOutcome uint8

const (
	OutcomeIgnored EventOutcome = iota
	OutcomeHandled
	OutcomeTextInput
	OutcomeDeferred
)

// Consumed reports whether o handled or deferred the event rather than ignoring it.
func (o EventOutcome) Consumed() bool { return o != OutcomeIgnored }

// SurfaceEvent is input on a Surface, or a change of it.
type SurfaceEvent struct {
	Kind                SurfaceEventKind
	X, Y                float64
	Button              int
	Buttons             uint8
	Clicks              int
	DX, DY              float64
	Precise             bool
	Momentum            bool
	Swipe               bool
	ScrollPhase         ScrollPhase
	Scale, Rotation     float64
	Pointer             PointerKind
	Pressure            float64
	Width, Height       float64
	Key                 Key
	PhysicalKey         Key
	Code                KeyCode
	Mods                Modifiers
	Repeat              bool
	Text                string
	Caret               int
	CompositionSelStart int
	CompositionSelEnd   int
	CompositionClauses  []CompositionClause
	Replace             bool
	From, To            int
	Files               []string
	Drag                *DataDragEvent
	ID                  uint64
	Action              AccessActionKind
	View                EmbeddedView
	Canceled            bool
	Paced               bool
	Timestamp           time.Duration
	TargetPresent       time.Duration
	RefreshPeriod       time.Duration
}

// ScancodeKeys maps ANSI US main-block scancodes (evdev keycode-8 / Windows XT set 1)
// to their positional Key.
var ScancodeKeys = map[uint16]Key{
	2: Key1, 3: Key2, 4: Key3, 5: Key4, 6: Key5, 7: Key6, 8: Key7, 9: Key8, 10: Key9, 11: Key0,
	12: KeyMinus, 13: KeyEqual,
	16: KeyQ, 17: KeyW, 18: KeyE, 19: KeyR, 20: KeyT, 21: KeyY, 22: KeyU, 23: KeyI, 24: KeyO, 25: KeyP,
	26: KeyBracketLeft, 27: KeyBracketRight,
	30: KeyA, 31: KeyS, 32: KeyD, 33: KeyF, 34: KeyG, 35: KeyH, 36: KeyJ, 37: KeyK, 38: KeyL,
	39: KeySemicolon, 40: KeyQuote, 41: KeyBackquote, 43: KeyBackslash,
	44: KeyZ, 45: KeyX, 46: KeyC, 47: KeyV, 48: KeyB, 49: KeyN, 50: KeyM,
	51: KeyComma, 52: KeyPeriod, 53: KeySlash,
}

// KeyForScancode returns the key at a scancode's position on an ANSI US keyboard.
func KeyForScancode(code uint16) Key { return ScancodeKeys[code] }

// KeyByPosition reports whether a key press may stand for its physical key.
func KeyByPosition(key, physical Key, mods Modifiers) bool {
	return key == KeyUnknown && physical != KeyUnknown && mods&(ModCtrl|ModAlt|ModSuper) != 0
}

// KeyMayProduceTextInput reports whether a key-down SurfaceEvent can produce a
// subsequent TextInput or IME event when not consumed by an action or shortcut.
func KeyMayProduceTextInput(ev SurfaceEvent) bool {
	if ev.Text != "" {
		return true
	}
	if ev.Mods&(ModCtrl|ModSuper) != 0 {
		return false
	}
	if ev.Key == KeyUnknown {
		return keyCodeMayProduceTextInput(ev.Code)
	}
	switch ev.Key {
	case KeySpace, KeyMinus, KeyEqual, KeyComma, KeyPeriod,
		KeySlash, KeySemicolon, KeyQuote, KeyBracketLeft, KeyBracketRight, KeyBackslash, KeyBackquote:
		return true
	}
	return (ev.Key >= Key0 && ev.Key <= Key9) || (ev.Key >= KeyA && ev.Key <= KeyZ)
}

func keyCodeMayProduceTextInput(code KeyCode) bool {
	if code == CodeUnknown {
		return true
	}
	if (code >= CodeKeyA && code <= CodeKeyZ) ||
		(code >= CodeDigit1 && code <= CodeDigit0) ||
		(code >= CodeNumpad1 && code <= CodeNumpad0) {
		return true
	}
	switch code {
	case CodeSpace, CodeMinus, CodeEqual, CodeBracketLeft, CodeBracketRight, CodeBackslash,
		CodeSemicolon, CodeQuote, CodeBackquote, CodeComma, CodePeriod, CodeSlash,
		CodeNumpadDivide, CodeNumpadMultiply, CodeNumpadSubtract, CodeNumpadAdd,
		CodeNumpadDecimal, CodeNumpadEqual, CodeNumpadComma,
		CodeIntlBackslash, CodeIntlRo, CodeIntlYen:
		return true
	}
	return false
}
