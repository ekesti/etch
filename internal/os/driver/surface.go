package driver

import (
	"os"
	"strings"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/input"
)

var log = logging.New("Display")

// MonotonicNow returns a monotonic duration since process startup for frame
// pacing and SurfaceFrame timestamps.
func MonotonicNow() time.Duration { return time.Since(input.FrameEpoch) }

// PacingUncapped reports whether ETCH_UNCAPPED enabled uncapped frame presentation
// at process startup.
var PacingUncapped = ParsePacingSetting(os.Getenv("ETCH_UNCAPPED"))

// ParsePacingSetting reports whether v asks for uncapped frames:
// 1 (or true, on, yes) enables it; "", 0 (false, off, no) disables it.
// Unknown values log a warning and keep frames paced.
func ParsePacingSetting(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "off", "no":
		return false
	case "1", "true", "on", "yes":
		return true
	}
	log.Warn("invalid ETCH_UNCAPPED setting; frames stay paced by the display", "value", v)
	return false
}

// Surface is the drawing area of a window created with WindowOptions.Surface.
type Surface interface {
	RenderHost
	SurfaceInput
}

// DeltaAccessSurface is an optional Surface extension supporting incremental
// accessibility updates keyed by stable node ID.
type DeltaAccessSurface interface {
	ApplyAccessibilityDelta(delta *AccessDelta)
}

// ViewSurface is a Surface that hosts embedded native views under it.
type ViewSurface interface {
	EmbedView(view uintptr) (EmbeddedView, error)
	PlaceViews(views []ViewPlacement)
}

// DefinitionSurface is a Surface that shows what a word or a phrase means.
type DefinitionSurface interface {
	ShowDefinition(text string, x, y float64, font DefinitionFont) bool
}

// DefinitionFont is the font text to be looked up is drawn in.
type DefinitionFont struct {
	Family string
	Size   float64
	Weight int
	Italic bool
}

// MaximizeButtonSurface is a Surface whose window makes the maximize button
// its content draws the system's for the pointer.
type MaximizeButtonSurface interface {
	SetMaximizeButton(r RectF)
}

// SurfaceNative holds the native objects of a Surface.
type SurfaceNative struct {
	HWND                                   uintptr
	Composed                               bool
	View, Layer, MetalLayer                uintptr
	Widget, WaylandDisplay, WaylandSurface uintptr
	X11Display, X11Window                  uintptr
}

type (
	TextInputPurpose  = input.TextInputPurpose
	TextInputState    = input.TextInputState
	RectF             = geom.RectF
	SurfaceEventKind  = input.SurfaceEventKind
	EventOutcome      = input.EventOutcome
	ScrollPhase       = input.ScrollPhase
	CompositionClause = input.CompositionClause
	SurfaceEvent      = input.SurfaceEvent
	PointerKind       = input.PointerKind
	Modifiers         = input.Modifiers
	Key               = input.Key
	Cursor            = input.Cursor
)

var (
	EditCommands = input.EditCommands
	scancodeKeys = input.ScancodeKeys
)

const (
	TextPurposeNormal    = input.TextPurposeNormal
	TextPurposePassword  = input.TextPurposePassword
	TextPurposeEmail     = input.TextPurposeEmail
	TextPurposeURL       = input.TextPurposeURL
	TextPurposeNumber    = input.TextPurposeNumber
	TextPurposeSearch    = input.TextPurposeSearch
	TextPurposeMultiline = input.TextPurposeMultiline

	SurfaceFrame          = input.SurfaceFrame
	SurfaceResize         = input.SurfaceResize
	PointerMove           = input.PointerMove
	PointerDown           = input.PointerDown
	PointerUp             = input.PointerUp
	PointerCancel         = input.PointerCancel
	PointerLeave          = input.PointerLeave
	PointerScroll         = input.PointerScroll
	PointerZoom           = input.PointerZoom
	KeyPressed            = input.KeyPressed
	KeyReleased           = input.KeyReleased
	ModifiersChanged      = input.ModifiersChanged
	RawKeyPressed         = input.RawKeyPressed
	RawKeyReleased        = input.RawKeyReleased
	TextInput             = input.TextInput
	TextComposition       = input.TextComposition
	SurfaceFocus          = input.SurfaceFocus
	SurfaceBlur           = input.SurfaceBlur
	SurfaceCommand        = input.SurfaceCommand
	SurfaceCommandEnabled = input.SurfaceCommandEnabled
	FileDragOver          = input.FileDragOver
	FileDragLeave         = input.FileDragLeave
	FileDrop              = input.FileDrop
	AccessibilityOn       = input.AccessibilityOn
	AccessibilityOff      = input.AccessibilityOff
	AccessAction          = input.AccessAction
	SurfaceShown          = input.SurfaceShown
	SurfaceHidden         = input.SurfaceHidden
	DataDragOver          = input.DataDragOver
	DataDragLeave         = input.DataDragLeave
	DataDrop              = input.DataDrop
	SurfaceRenew          = input.SurfaceRenew
	ViewPress             = input.ViewPress
	ViewTabOut            = input.ViewTabOut
	SurfaceLowMemory      = input.SurfaceLowMemory
	ViewKey               = input.ViewKey
	TouchDown             = input.TouchDown
	TouchMove             = input.TouchMove
	TouchUp               = input.TouchUp
	TouchCancel           = input.TouchCancel
	DragRegionAt          = input.DragRegionAt
	PointerLookUp         = input.PointerLookUp
	SurfaceMemoryNormal   SurfaceEventKind = input.PointerLookUp + 1

	OutcomeIgnored   = input.OutcomeIgnored
	OutcomeHandled   = input.OutcomeHandled
	OutcomeTextInput = input.OutcomeTextInput
	OutcomeDeferred  = input.OutcomeDeferred

	ScrollPhaseNone      = input.ScrollPhaseNone
	ScrollPhaseMayBegin  = input.ScrollPhaseMayBegin
	ScrollPhaseBegan     = input.ScrollPhaseBegan
	ScrollPhaseChanged   = input.ScrollPhaseChanged
	ScrollPhaseEnded     = input.ScrollPhaseEnded
	ScrollPhaseCancelled = input.ScrollPhaseCancelled

	PointerMouse = input.PointerMouse
	PointerPen   = input.PointerPen
	PointerTouch = input.PointerTouch

	ModShift = input.ModShift
	ModCtrl  = input.ModCtrl
	ModAlt   = input.ModAlt
	ModSuper = input.ModSuper

	KeyUnknown      = input.KeyUnknown
	KeyEnter        = input.KeyEnter
	KeyEscape       = input.KeyEscape
	KeyBackspace    = input.KeyBackspace
	KeyTab          = input.KeyTab
	KeySpace        = input.KeySpace
	KeyDelete       = input.KeyDelete
	KeyInsert       = input.KeyInsert
	KeyHome         = input.KeyHome
	KeyEnd          = input.KeyEnd
	KeyPageUp       = input.KeyPageUp
	KeyPageDown     = input.KeyPageDown
	KeyLeft         = input.KeyLeft
	KeyRight        = input.KeyRight
	KeyUp           = input.KeyUp
	KeyDown         = input.KeyDown
	KeyF1           = input.KeyF1
	KeyF2           = input.KeyF2
	KeyF3           = input.KeyF3
	KeyF4           = input.KeyF4
	KeyF5           = input.KeyF5
	KeyF6           = input.KeyF6
	KeyF7           = input.KeyF7
	KeyF8           = input.KeyF8
	KeyF9           = input.KeyF9
	KeyF10          = input.KeyF10
	KeyF11          = input.KeyF11
	KeyF12          = input.KeyF12
	KeyMinus        = input.KeyMinus
	KeyEqual        = input.KeyEqual
	KeyComma        = input.KeyComma
	KeyPeriod       = input.KeyPeriod
	KeySlash        = input.KeySlash
	KeySemicolon    = input.KeySemicolon
	KeyQuote        = input.KeyQuote
	KeyBracketLeft  = input.KeyBracketLeft
	KeyBracketRight = input.KeyBracketRight
	KeyBackslash    = input.KeyBackslash
	KeyBackquote    = input.KeyBackquote
	KeyContextMenu  = input.KeyContextMenu
	Key0            = input.Key0
	Key1            = input.Key1
	Key2            = input.Key2
	Key3            = input.Key3
	Key4            = input.Key4
	Key5            = input.Key5
	Key6            = input.Key6
	Key7            = input.Key7
	Key8            = input.Key8
	Key9            = input.Key9
	KeyA            = input.KeyA
	KeyB            = input.KeyB
	KeyC            = input.KeyC
	KeyD            = input.KeyD
	KeyE            = input.KeyE
	KeyF            = input.KeyF
	KeyG            = input.KeyG
	KeyH            = input.KeyH
	KeyI            = input.KeyI
	KeyJ            = input.KeyJ
	KeyK            = input.KeyK
	KeyL            = input.KeyL
	KeyM            = input.KeyM
	KeyN            = input.KeyN
	KeyO            = input.KeyO
	KeyP            = input.KeyP
	KeyQ            = input.KeyQ
	KeyR            = input.KeyR
	KeyS            = input.KeyS
	KeyT            = input.KeyT
	KeyU            = input.KeyU
	KeyV            = input.KeyV
	KeyW            = input.KeyW
	KeyX            = input.KeyX
	KeyY            = input.KeyY
	KeyZ            = input.KeyZ
	KeyBack         = input.KeyBack
	KeyForward      = input.KeyForward

	CursorDefault      = input.CursorDefault
	CursorPointer      = input.CursorPointer
	CursorText         = input.CursorText
	CursorMove         = input.CursorMove
	CursorResizeEW     = input.CursorResizeEW
	CursorResizeNS     = input.CursorResizeNS
	CursorResizeNWSE   = input.CursorResizeNWSE
	CursorResizeNESW   = input.CursorResizeNESW
	CursorNotAllowed   = input.CursorNotAllowed
	CursorCrosshair    = input.CursorCrosshair
	CursorGrab         = input.CursorGrab
	CursorGrabbing     = input.CursorGrabbing
	CursorResizeN      = input.CursorResizeN
	CursorResizeE      = input.CursorResizeE
	CursorResizeS      = input.CursorResizeS
	CursorResizeW      = input.CursorResizeW
	CursorResizeColumn = input.CursorResizeColumn
	CursorResizeRow    = input.CursorResizeRow
	CursorVerticalText = input.CursorVerticalText
	CursorCopy         = input.CursorCopy
	CursorAlias        = input.CursorAlias
	CursorContextMenu  = input.CursorContextMenu
	CursorNone         = input.CursorNone
	CursorProgress     = input.CursorProgress
	CursorWait         = input.CursorWait
	CursorHelp         = input.CursorHelp
	CursorCell         = input.CursorCell
	CursorZoomIn       = input.CursorZoomIn
	CursorZoomOut      = input.CursorZoomOut
	CursorAllScroll    = input.CursorAllScroll
	CursorNoDrop       = input.CursorNoDrop
)

func KeyForRune(r rune) Key                             { return input.KeyForRune(r) }
func KeyForScancode(code uint16) Key                    { return input.KeyForScancode(code) }
func KeyByPosition(key, physical Key, m Modifiers) bool { return input.KeyByPosition(key, physical, m) }
