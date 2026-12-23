package etch

import (
	"cmp"
	"errors"
	"fmt"

	"ekesti.dev/etch/internal/os/driver"
)

// AnchorSide specifies which side of an anchor rectangle a flyout or overlay prefers.
type AnchorSide uint8

const (
	AnchorBottom AnchorSide = iota
	AnchorTop
	AnchorLeft
	AnchorRight
)

// AnchorAlign specifies cross-axis alignment along the anchor side.
type AnchorAlign uint8

const (
	AnchorStart AnchorAlign = iota
	AnchorCenter
	AnchorEnd
)

// TrayAnchor anchors a flyout to a tray icon (returned by shell.Tray.Anchor).
type TrayAnchor struct {
	get func() (driver.Tray, bool)
}

// FlyoutOptions configures NewFlyout.
type FlyoutOptions struct {
	// Parent owns the flyout, which stays above it, follows it as it moves
	// and closes with it. A flyout has a Parent or a Tray.
	Parent *Window
	// Tray anchors the flyout to a tray icon instead.
	Tray *TrayAnchor
	// Anchor is the rectangle the flyout is placed against, in DIPs
	// relative to the parent's content area: the box of the element
	// that opens it (such as Ref.Bounds), or a point (a rectangle of
	// zero size), such as the pointer's.
	Anchor Rectangle
	// Side is the side of Anchor where the flyout opens (default AnchorBottom).
	// Where the display's work area has no room for it there, the flyout flips
	// to the other side of the anchor, or to its other end, if that has room,
	// then slides back into the work area, then shrinks to fit it.
	Side AnchorSide
	// Align lines the flyout up with Anchor along Side (default AnchorStart).
	Align AnchorAlign
	// Gap is the distance between Anchor and the flyout, in DIPs.
	Gap int
	// Width and Height of the flyout in DIPs (default 200x200).
	Width, Height int
	// FitContent sizes the flyout to its Content, and follows it as it
	// changes: each frame measures the root's content as it lays it out,
	// at its max-content width within MinWidth and MaxWidth and its
	// height at that width, within MinHeight and MaxHeight, beyond which
	// a Scroll in it scrolls; what is placed Float takes none of it. A
	// frame that measures another size resizes the flyout, and the next
	// lays the content out at that size. A hidden flyout draws no frames:
	// content changed while it was hidden lays out as Show or
	// ShowInactive shows it, which shows the flyout at the size it takes.
	FitContent bool
	// MinWidth, MinHeight, MaxWidth and MaxHeight bound the size
	// FitContent gives the flyout, in DIPs; 0 is no bound. The work area
	// bounds it too, as it bounds any flyout.
	MinWidth, MinHeight int
	MaxWidth, MaxHeight int
	// Focusable makes the flyout take the keyboard as it shows, and close
	// as a menu does when the user presses outside it, another window
	// takes the keyboard or the app is deactivated: OnClose listeners
	// hear it, and may keep it open, except on Wayland, whose compositor
	// dismisses it. On Linux and Windows the press only closes it, as it
	// closes their menus; on macOS it goes on to what is under the
	// pointer, but on Anchor, as AppKit's popovers: so a click on the
	// button that opened it closes it, and does not open it again.
	// Menus, lists to choose from and popovers are focusable, and handle
	// their own keys. A window modal to the flyout (WindowOptions.Modal)
	// keeps it open while it shows: a confirmation the flyout asks for.
	//
	// Without it, the flyout never takes the keyboard, which stays in
	// the parent, and stays until it is closed: tooltips, hover cards,
	// or the suggestions of a text field in the parent, which closes
	// them as it sees fit, as when it loses the keyboard.
	//
	// Either closes, as the user closing it, on an Escape its content
	// does not handle (no element or shortcut of native UI takes it).
	Focusable bool
	// Hidden creates the flyout without showing it.
	Hidden bool
	// Shadow gives the flyout the system's window shadow (macOS,
	// Windows). On macOS it follows the shape of what the content draws,
	// and outlines it with a hairline: the content draws no border there.
	// On Windows 11 the system rounds the flyout's corners as it rounds
	// its menus, and outlines it: the content draws neither a border nor
	// rounded corners there.
	Shadow bool
	// Popover gives the flyout the look of the system's popovers on macOS:
	// it shows in an NSPopover, which draws its material, rounded corners,
	// shadow and an arrow pointing at the middle of Anchor, and animates
	// as it opens and closes. AppKit places it on the side Placement
	// names, or the opposite one where the screen has no room: the rest
	// of Placement, and Gap, do not apply. As AppKit's popovers do, it has
	// the keyboard while it shows, Focusable or not, which makes it close
	// as the user clicks elsewhere. Its content draws no background there
	// (c.Env().ShowsMaterial reports whether the material shows):
	// elsewhere, where Popover changes nothing, it draws its own. A
	// Tray's icon is highlighted while its popover shows, as a status
	// item is while its menu does.
	Popover bool
	// Vibrancy puts a translucent, blurred material behind the flyout's
	// content, as WindowOptions.Vibrancy does behind a window's: the
	// content draws no background where the material shows
	// (c.Env().ShowsMaterial reports it). A Popover has its own.
	Vibrancy Vibrancy
	// CornerRadius rounds the flyout's corners on macOS, in DIPs: its
	// material and content are cut to them, and its shadow follows them.
	// Windows 11 rounds flyouts as it rounds its menus; Linux does not.
	CornerRadius int
	// FadeIn fades the flyout in as it shows, as a menu comes in: its
	// material, shadow and content together, on macOS; elsewhere, and
	// while the desktop asks for less motion, it shows at once.
	FadeIn bool

	// Content makes the flyout show native UI built with etch.
	Content Content
	// OnBeforeClose runs before the flyout closes; returning false cancels the close.
	OnBeforeClose func() bool
	// OnClosed runs once after the flyout has closed.
	OnClosed func()
}

// NewFlyout creates a flyout: a window without a frame, a background, a
// shadow or a taskbar button, owned by its parent and placed next to a
// rectangle of it, which may extend beyond the parent but stays in the
// work area of a display. Its native UI draws all of it. Like NewWindow, it must
// be called after the application is ready.
func NewFlyout(opts FlyoutOptions) (*Window, error) {
	if (opts.Parent == nil) == (opts.Tray == nil) {
		return nil, errors.New("etch: NewFlyout needs a Parent or a Tray")
	}
	fo, err := opts.platform()
	if err != nil {
		return nil, err
	}
	var fit *fitContent
	if opts.FitContent {
		fit = &fitContent{
			min: driver.Size{Width: opts.MinWidth, Height: opts.MinHeight},
			max: driver.Size{Width: opts.MaxWidth, Height: opts.MaxHeight},
		}
		if opts.Content.Valid() {
			fit.native, fit.show = (*Window).connectFit, (*Window).fitBeforeShow
		}
	}
	return createWindow("NewFlyout", WindowOptions{
		Width:             cmp.Or(opts.Width, 200),
		Height:            cmp.Or(opts.Height, 200),
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		DisableShadow:     !opts.Shadow,
		SkipTaskbar:       true,
		Parent:            opts.Parent,
		Content:           opts.Content,
		Hidden:            opts.Hidden,
		Vibrancy:          opts.Vibrancy,
		CornerRadius:      opts.CornerRadius,
	}, nil, nil, &flyoutOptions{
		flyout:        fo,
		tray:          opts.Tray,
		fit:           fit,
		onBeforeClose: opts.OnBeforeClose,
		onClosed:      opts.OnClosed,
	})
}

// flyoutOptions carries what newWindow needs of a flyout: its tray's
// native icon is read on the main thread, FitContent's limits, and close
// callbacks registered before OnWindowCreated and Show.
type flyoutOptions struct {
	flyout        *driver.Flyout
	tray          *TrayAnchor
	fit           *fitContent
	onBeforeClose func() bool
	onClosed      func()
}

func (o *FlyoutOptions) platform() (*driver.Flyout, error) {
	var side driver.Side
	switch o.Side {
	case AnchorBottom:
		side = driver.SideBottom
	case AnchorTop:
		side = driver.SideTop
	case AnchorLeft:
		side = driver.SideLeft
	case AnchorRight:
		side = driver.SideRight
	default:
		return nil, fmt.Errorf("etch: unknown flyout anchor side %d", o.Side)
	}
	var align driver.Align
	switch o.Align {
	case AnchorStart:
		align = driver.AlignStart
	case AnchorCenter:
		align = driver.AlignCenter
	case AnchorEnd:
		align = driver.AlignEnd
	default:
		return nil, fmt.Errorf("etch: unknown flyout anchor align %d", o.Align)
	}
	return &driver.Flyout{
		Anchor:    driver.Rect(o.Anchor),
		Side:      side,
		Align:     align,
		Gap:       o.Gap,
		Focusable: o.Focusable,
		Popover:   o.Popover,
		Radius:    o.CornerRadius,
		FadeIn:    o.FadeIn,
	}, nil
}

// IsFlyout reports whether NewFlyout created the window.
func (w *Window) IsFlyout() bool { return w.flyout != nil }

// canRepositionFlyout reports whether SetAnchor can move this flyout in place
// on the active backend.
func (w *Window) canRepositionFlyout() bool {
	return onMainValue(func() bool {
		if w.flyout == nil || w.native == nil {
			return false
		}
		if cap, ok := w.native.(driver.FlyoutRepositionCap); ok {
			return cap.CanRepositionFlyout()
		}
		return true
	})
}

// SetAnchor places a flyout against another rectangle of its parent, in
// DIPs relative to the parent's content area, as FlyoutOptions.Anchor. It
// does nothing for other windows.
func (w *Window) SetAnchor(anchor Rectangle) {
	onMain(func() {
		if w.flyout == nil || w.native == nil {
			return
		}
		w.flyout.Anchor = driver.Rect(anchor)
		if w.fit != nil && w.invalidating.Load() {
			w.fitAndPlaceFlyout()
			return
		}
		w.placeFlyout()
	})
}

// placeFlyout places a flyout where it goes now. Main thread only.
func (w *Window) placeFlyout() {
	if w.flyout != nil && w.native != nil {
		w.native.PlaceFlyout(*w.flyout, w.flyoutSize)
	}
}

// placeFlyouts places the flyouts of a window that moved or resized
// again, which keeps them next to their anchors and in the work area.
// Main thread only.
func (w *Window) placeFlyouts() {
	windows.Lock()
	hasFlyouts := windows.flyouts > 0
	if !hasFlyouts {
		windows.Unlock()
		return
	}
	var flyouts []*Window
	for _, x := range windows.list {
		if x.parent == w && x.flyout != nil {
			flyouts = append(flyouts, x)
		}
	}
	windows.Unlock()
	for _, x := range flyouts {
		x.placeFlyout()
	}
}

// setFlyoutSize resizes a flyout, which SetSize and SetContentSize do
// alike, and places it again: it reports false for other windows. Main
// thread only.
func (w *Window) setFlyoutSize(width, height int) bool {
	if w.flyout == nil {
		return false
	}
	w.flyoutSize = driver.Size{Width: max(width, 1), Height: max(height, 1)}
	w.placeFlyout()
	return true
}

// escape closes a flyout or a panel on an Escape its page or native UI
// did not handle, as the user closing it: menus, popovers and launchers
// close so. Its content may be building a frame: the window closes after
// it. Main thread only.
func (w *Window) escape() {
	if w.flyout != nil || w.panel {
		PostOnMain(func() { w.close() })
	}
}
