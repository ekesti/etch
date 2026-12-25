//go:build darwin && !ios

package darwin

import (
	"errors"
	"math"
	"slices"
	"sync"

	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/os/driver"
)

// An embedded view in a window of native UI (driver.ViewSurface.EmbedView)
// is a child NSView hosted inside an EtchClipView and pane under the surface,
// scaled and clipped to its content placement.

const (
	// nsViewMinYMargin is NSViewMinYMargin, keeping distance to the top edge of
	// an unflipped superview during resize before the next PlaceViews runs.
	nsViewMinYMargin = 8
	// nsWindowBelow is NSWindowBelow, for addSubview:positioned:relativeTo:.
	nsWindowBelow = ^uintptr(0)

	nsEventTypeLeftMouseDown  = 1
	nsEventTypeRightMouseDown = 3
	nsEventTypeMouseMoved     = 5
	nsEventTypeMouseEntered   = 8
	nsEventTypeMouseExited    = 9
	nsEventTypeCursorUpdate   = 17
	nsEventTypeOtherMouseDown = 25

	// syntheticExitCoord places synthesized NSEventTypeMouseExited far outside
	// the window so WKWebView and AppKit tracking areas clear :hover state.
	syntheticExitCoord = -1e5
)

var (
	_ driver.ViewSurface        = (*surface)(nil)
	_ driver.EmbeddedView       = (*window)(nil)
	_ driver.NativeEmbeddedView = (*window)(nil)
)

// hostWin returns the live NSWindow hosting w: embedded views resolve this
// dynamically from w.host.win so popover hosts whose NSWindow is created on
// show and forgotten on hide never leave a dangling NSWindow pointer.
func (w *window) hostWin() id {
	if w == nil || w.closed {
		return 0
	}
	if w.host != nil {
		if w.host.closed {
			return 0
		}
		return w.host.win
	}
	return w.win
}

// NativeHandles returns the embedded NSView* and dynamically resolved host
// NSWindow* (0 while detached, closed, or in a hidden popover).
func (w *window) NativeHandles() driver.EmbeddedViewHandles {
	if w == nil || w.closed || w.host == nil {
		return driver.EmbeddedViewHandles{}
	}
	return driver.EmbeddedViewHandles{
		NSView:   uintptr(w.embeddedView),
		NSWindow: uintptr(w.hostWin()),
	}
}

// EmbedView puts an NSView* of an external native module under the surface,
// which places and clips it alongside the UI.
func (s *surface) EmbedView(view uintptr) (driver.EmbeddedView, error) {
	if s == nil || s.w == nil || s.w.closed {
		return nil, errors.New("darwin: the window is closed")
	}
	if view == 0 {
		return nil, errors.New("darwin: nil native view")
	}
	host := s.w
	v := &window{b: host.b, h: host.h, opts: &driver.WindowOptions{}, host: host, embeddedView: id(view)}
	withPool(func() {
		retain(v.embeddedView)
		send(v.embeddedView, "removeFromSuperview")
		send(v.embeddedView, "setAutoresizingMask:", 0)
		v.clip = msgInitRect(send(class("EtchClipView"), "alloc"), sel("initWithFrame:"), NSRect{})
		send(v.clip, "setWantsLayer:", 1)
		send(send(v.clip, "layer"), "setMasksToBounds:", 1)
		send(v.clip, "setAutoresizingMask:", nsViewMinYMargin)
		send(v.clip, "setHidden:", 1)
		v.pane = msgInitRect(send(class("EtchClipView"), "alloc"), sel("initWithFrame:"), NSRect{})
		send(v.pane, "setWantsLayer:", 1)
		send(send(v.pane, "layer"), "setMasksToBounds:", 1)
		send(v.pane, "addSubview:", uintptr(v.embeddedView))
		send(v.clip, "addSubview:", uintptr(v.pane))
		send(host.view, "addSubview:positioned:relativeTo:", uintptr(v.clip), nsWindowBelow, uintptr(s.view))
	})
	host.embeddedViews = append(host.embeddedViews, v)
	if host.popover != 0 && host.b != nil {
		host.b.watchPopoverEmbedPresses()
	}
	return v, nil
}

// clampOpacity clamps opacity into [0, 1], defaulting NaN/Inf to 1.
func clampOpacity(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 1
	}
	return min(max(v, 0), 1)
}

// clampCornerRadii sanitizes and CSS-scales corner radii [TL, TR, BR, BL] so
// adjacent corners never exceed width or height.
func clampCornerRadii(r [4]float64, width, height float64) [4]float64 {
	for i := range r {
		if math.IsNaN(r[i]) || math.IsInf(r[i], 0) || r[i] <= 0 {
			r[i] = 0
		}
	}
	if width <= 0 || height <= 0 {
		return [4]float64{}
	}
	f := 1.0
	if sum := r[0] + r[1]; sum > 0 && width/sum < f {
		f = width / sum
	}
	if sum := r[1] + r[2]; sum > 0 && height/sum < f {
		f = height / sum
	}
	if sum := r[2] + r[3]; sum > 0 && width/sum < f {
		f = width / sum
	}
	if sum := r[3] + r[0]; sum > 0 && height/sum < f {
		f = height / sum
	}
	if f < 1 {
		for i := range r {
			r[i] *= f
		}
	}
	return r
}

// storePlaced copies views into s.placed using s.placedCovers as a reusable
// contiguous backing buffer for Covers slices.
func (s *surface) storePlaced(views []driver.ViewPlacement) {
	if len(views) == 0 {
		clear(s.placed)
		s.placed = s.placed[:0]
		s.placedCovers = s.placedCovers[:0]
		return
	}
	totalCovers := 0
	for i := range views {
		totalCovers += len(views[i].Covers)
	}
	if cap(s.placedCovers) < totalCovers {
		s.placedCovers = make([]driver.RectF, 0, totalCovers)
	} else {
		s.placedCovers = s.placedCovers[:0]
	}
	prevLen := len(s.placed)
	s.placed = append(s.placed[:0], views...)
	for i := range s.placed {
		if n := len(s.placed[i].Covers); n > 0 {
			start := len(s.placedCovers)
			s.placedCovers = append(s.placedCovers, s.placed[i].Covers...)
			s.placed[i].Covers = s.placedCovers[start : start+n]
		} else {
			s.placed[i].Covers = nil
		}
	}
	if len(views) < prevLen {
		clear(s.placed[len(views):prevLen])
	}
}

// PlaceViews shows the window's embedded views where the content shows
// them, in its paint order under the surface, and hides the others.
func (s *surface) PlaceViews(views []driver.ViewPlacement) {
	host := s.w
	if host == nil || host.closed {
		return
	}
	if s.placedInit && len(s.placed) == 0 && len(views) == 0 {
		return
	}
	var height float64
	if host.view != 0 {
		height = msgRect(host.view, sel("bounds")).Size.Height
	}
	if s.placedInit && height == s.placedHeight && driver.ViewPlacementsEqual(s.placed, views) {
		return
	}
	s.storePlaced(views)
	s.placedHeight = height
	s.placedInit = true
	if len(views) == 0 && len(host.embeddedViews) == 0 {
		return
	}
	shown := make([]*window, 0, len(views))
	withPool(func() {
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", 1)
		defer send(class("CATransaction"), "commit")

		for _, p := range views {
			v, ok := p.View.(*window)
			if !ok || v.host != host || v.closed {
				continue
			}
			c, f := p.Clip, p.Frame
			pw, ph := p.Size()
			if c.W <= 0 || c.H <= 0 || f.W <= 0 || f.H <= 0 || pw <= 0 || ph <= 0 {
				continue
			}
			if send(v.embeddedView, "superview") != v.pane {
				// A view of a native module that another window showed
				// since: back to this one.
				send(v.pane, "addSubview:", uintptr(v.embeddedView))
			}
			msgSetRect(v.clip, sel("setFrame:"), NSRect{Origin: NSPoint{c.X, height - c.Y - c.H}, Size: NSSize{c.W, c.H}})
			msgSetRect(v.pane, sel("setFrame:"), NSRect{Origin: NSPoint{f.X - c.X, f.Y - c.Y}, Size: NSSize{f.W, f.H}})
			msgSetSize(v.pane, sel("setBoundsSize:"), NSSize{pw, ph})
			msgSetRect(v.embeddedView, sel("setFrame:"), NSRect{Size: NSSize{pw, ph}})
			v.roundPane(p.Radii, pw, ph)
			msgSetFloat(v.clip, sel("setAlphaValue:"), clampOpacity(p.Opacity))
			if sendBool(v.clip, "isHidden") {
				send(v.clip, "setHidden:", 0)
			}
			shown = append(shown, v)
		}
		for _, v := range host.embeddedViews {
			if !slices.Contains(shown, v) && !sendBool(v.clip, "isHidden") {
				if win := host.win; win != 0 && v.hasKeyboard() {
					// A hidden view keeps no keyboard: it goes back to the
					// content.
					send(win, "makeFirstResponder:", uintptr(s.view))
				}
				send(v.clip, "setHidden:", 1)
			}
		}
		s.stackViews(shown)
	})
	s.syncEmbeddedHoverAfterPlace(shown)
}

var (
	paneOnce         sync.Once
	symCGPathCreate  uintptr
	symCGPathMoveTo  uintptr
	symCGPathArcTo   uintptr
	symCGPathClose   uintptr
	symCGPathRelease uintptr
)

//c0:c noreenter
var (
	//c0:fn symCGPathCreate
	cgPathCreate func() uintptr
	//c0:fn symCGPathMoveTo
	cgPathMoveTo func(path, transform uintptr, x, y float64)
	//c0:fn symCGPathArcTo
	cgPathArcTo func(path, transform uintptr, x1, y1, x2, y2, radius float64)
	//c0:fn symCGPathClose
	cgPathClose func(path uintptr)
	//c0:fn symCGPathRelease
	cgPathRelease func(path uintptr)
)

// backingScale returns the host surface's backing scale factor (defaulting to 1).
func (w *window) backingScale() float64 {
	if w != nil && w.host != nil && w.host.surface != nil {
		if sc := w.host.surface.scale(); sc > 0 {
			return sc
		}
	}
	return 1
}

// roundPane cuts the pane of embedded view w, its bounds width by height,
// to corners of radii, in its bounds' units, from the top-left clockwise,
// as continuous as the content's when they are the same.
func (w *window) roundPane(radii [4]float64, width, height float64) {
	paneOnce.Do(func() {
		symCGPathCreate = mustDlsym(libCG, "CGPathCreateMutable")
		symCGPathMoveTo = mustDlsym(libCG, "CGPathMoveToPoint")
		symCGPathArcTo = mustDlsym(libCG, "CGPathAddArcToPoint")
		symCGPathClose = mustDlsym(libCG, "CGPathCloseSubpath")
		symCGPathRelease = mustDlsym(libCG, "CGPathRelease")
	})
	layer := send(w.pane, "layer")
	radii = clampCornerRadii(radii, width, height)
	if radii == [4]float64{} || width <= 0 || height <= 0 {
		msgSetFloat(layer, sel("setCornerRadius:"), 0)
		w.unmask(layer)
		return
	}
	// The pane's corners in its layer, which AppKit scales and flips as
	// it does: by the layer's own transform, or its sublayers'.
	toLayer := func(x, y float64) NSPoint { return msgPointToPoint(w.pane, sel("convertPointToLayer:"), NSPoint{x, y}) }
	corners := [4]NSPoint{toLayer(0, 0), toLayer(width, 0), toLayer(width, height), toLayer(0, height)}
	k := math.Abs(corners[1].X-corners[0].X) / width // the layer's units per the bounds'
	if math.IsNaN(k) || math.IsInf(k, 0) || k <= 0 {
		k = 1
	}
	same, r := true, 0.0
	for _, v := range radii {
		if v <= 0 {
			continue
		}
		if r > 0 && v != r {
			same = false
		}
		r = max(r, v)
	}
	if r <= 0 {
		msgSetFloat(layer, sel("setCornerRadius:"), 0)
		w.unmask(layer)
		return
	}
	if same {
		// kCALayerMinXMinYCorner and the others, for the corners whose
		// radius is not 0, by where they are in the layer.
		var mask uint
		for i, v := range radii {
			if v <= 0 {
				continue
			}
			p, o := corners[i], corners[(i+2)%4]
			bit := uint(1)
			if p.X > o.X {
				bit <<= 1
			}
			if p.Y > o.Y {
				bit <<= 2
			}
			mask |= bit
		}
		w.unmask(layer)
		msgSetFloat(layer, sel("setCornerRadius:"), r*k)
		send(layer, "setCornerCurve:", uintptr(nsString("continuous")))
		send(layer, "setMaskedCorners:", uintptr(mask))
		return
	}
	// Corners of different radii, circular: a mask of their path, at the
	// layer's bounds, which may not start at 0, 0.
	msgSetFloat(layer, sel("setCornerRadius:"), 0)
	b := msgRect(layer, sel("bounds"))
	for i := range corners {
		corners[i].X -= b.Origin.X
		corners[i].Y -= b.Origin.Y
	}
	path := cgPathCreate()
	mid := func(a, b NSPoint) NSPoint { return NSPoint{(a.X + b.X) / 2, (a.Y + b.Y) / 2} }
	start := mid(corners[3], corners[0])
	cgPathMoveTo(path, 0, start.X, start.Y)
	for i := range 4 {
		p, next := corners[i], mid(corners[i], corners[(i+1)%4])
		rad := radii[i] * k
		if math.IsNaN(rad) || math.IsInf(rad, 0) || rad < 0 {
			rad = 0
		}
		cgPathArcTo(path, 0, p.X, p.Y, next.X, next.Y, rad)
	}
	cgPathClose(path)
	scale := w.backingScale()
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", 1)
	if w.mask == 0 {
		w.mask = send(send(class("CAShapeLayer"), "alloc"), "init")
		send(layer, "setMask:", uintptr(w.mask))
	}
	msgSetFloat(w.mask, sel("setContentsScale:"), scale)
	msgSetRect(w.mask, sel("setFrame:"), b)
	send(w.mask, "setPath:", path)
	send(class("CATransaction"), "commit")
	cgPathRelease(path)
}

// syncEmbeddedScale updates CAShapeLayer mask contentsScale on active embedded
// views after a display backing scale transition (e.g. Retina <-> 1x).
func (s *surface) syncEmbeddedScale() {
	if s == nil || s.w == nil || len(s.w.embeddedViews) == 0 {
		return
	}
	hasMask := false
	for _, v := range s.w.embeddedViews {
		if !v.closed && v.mask != 0 {
			hasMask = true
			break
		}
	}
	if !hasMask {
		return
	}
	scale := s.scale()
	if scale <= 0 {
		scale = 1
	}
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", 1)
	for _, v := range s.w.embeddedViews {
		if !v.closed && v.mask != 0 {
			msgSetFloat(v.mask, sel("setContentsScale:"), scale)
		}
	}
	send(class("CATransaction"), "commit")
}

// unmask takes away the mask of the pane's layer.
func (w *window) unmask(layer id) {
	if w.mask != 0 {
		send(layer, "setMask:", 0)
		release(w.mask)
		w.mask = 0
	}
}

// stackViews enforces [w.effect (if present)] < shown[0..n-1].clip < s.view
// inside s.w.view, preserving firstResponder across any subview reorder.
func (s *surface) stackViews(shown []*window) {
	if len(shown) == 0 || s.w == nil || s.w.view == 0 {
		return
	}
	subviews := send(s.w.view, "subviews")
	n := sendInt(subviews, "count")
	effect := s.w.effect
	effectIdx := -1
	surfIdx := -1
	firstClipIdx := -1
	lastClipIdx := -1
	at := 0
	for i := range n {
		sub := send(subviews, "objectAtIndex:", uintptr(i))
		if effect != 0 && sub == effect {
			effectIdx = i
		}
		if sub == s.view {
			surfIdx = i
		}
		if at < len(shown) && sub == shown[at].clip {
			if firstClipIdx < 0 {
				firstClipIdx = i
			}
			lastClipIdx = i
			at++
		}
	}
	inOrder := at == len(shown) &&
		surfIdx >= 0 &&
		lastClipIdx < surfIdx &&
		(effect == 0 || (effectIdx >= 0 && effectIdx < firstClipIdx))
	if inOrder {
		return
	}
	// Moving a view out of its superview takes the keyboard from it: restore
	// firstResponder afterward. If firstResponder is the window's field editor
	// (e.g. an NSTextView editing an NSTextField), resolve its delegate NSView
	// because detaching the superview ends editing and detaches the field editor.
	var first id
	if s.w.win != 0 {
		first = send(s.w.win, "firstResponder")
		if first != 0 && respondsTo(first, "isFieldEditor") && sendBool(first, "isFieldEditor") {
			if del := send(first, "delegate"); del != 0 && sendBool(del, "isKindOfClass:", uintptr(class("NSView"))) {
				first = del
			}
		}
	}
	if effect != 0 && (effectIdx < 0 || (surfIdx >= 0 && effectIdx > surfIdx) || (firstClipIdx >= 0 && effectIdx > firstClipIdx)) {
		retain(effect)
		send(effect, "removeFromSuperview")
		send(s.w.view, "addSubview:positioned:relativeTo:", uintptr(effect), nsWindowBelow, 0)
		release(effect)
	}
	for _, v := range shown {
		retain(v.clip)
		send(v.clip, "removeFromSuperview")
		send(s.w.view, "addSubview:positioned:relativeTo:", uintptr(v.clip), nsWindowBelow, uintptr(s.view))
		release(v.clip)
	}
	if s.w.win != 0 && first != 0 && first != send(s.w.win, "firstResponder") {
		send(s.w.win, "makeFirstResponder:", uintptr(first))
	}
}

// viewAt returns the embedded view that takes the pointer at x, y in the
// surface: the last placed, as the content painted it over the others,
// whose placement takes it.
func (s *surface) viewAt(x, y float64) *window {
	for i := len(s.placed) - 1; i >= 0; i-- {
		if p := &s.placed[i]; p.At(x, y) {
			if v, ok := p.View.(*window); ok && !v.closed {
				return v
			}
		}
	}
	return nil
}

// placedBoxAt returns the topmost visible placed embedded view whose Clip or
// Frame contains (x, y) in surface DIPs (even when covered by Covers or outside
// rounded corners).
func (s *surface) placedBoxAt(x, y float64) *window {
	for i := len(s.placed) - 1; i >= 0; i-- {
		p := &s.placed[i]
		if p.Clip.W <= 0 || p.Clip.H <= 0 || p.Frame.W <= 0 || p.Frame.H <= 0 {
			continue
		}
		if p.Clip.Contains(x, y) || p.Frame.Contains(x, y) {
			if v, ok := p.View.(*window); ok && !v.closed {
				return v
			}
		}
	}
	return nil
}

// leaveEmbeddedView clears v.pointerIn and delivers a single synthetic
// NSEventTypeMouseExited far outside the view so WKWebView and AppKit tracking
// areas immediately drop CSS :hover / hover highlights without re-entering
// sendEvent:. When force is false, it is a no-op unless v.pointerIn was true.
func (v *window) leaveEmbeddedView(ts float64, force bool) {
	if v == nil || v.closed {
		return
	}
	if !v.pointerIn && !force {
		return
	}
	v.pointerIn = false
	if v.embeddedView == 0 || v.sendingSyntheticExit {
		return
	}
	win := v.hostWin()
	if win == 0 {
		return
	}
	host := v.host
	v.sendingSyntheticExit = true
	prevHostGuard := false
	if host != nil {
		prevHostGuard = host.inSyntheticExit
		host.inSyntheticExit = true
	}
	defer func() {
		v.sendingSyntheticExit = false
		if host != nil {
			host.inSyntheticExit = prevHostGuard
		}
	}()
	if ts == 0 && symCACurrentMediaTime != 0 {
		ts = caCurrentMediaTime()
	}
	withPool(func() {
		winNum := sendInt(win, "windowNumber")
		exitEv := msgEnterExitEvent(
			class("NSEvent"),
			sel("enterExitEventWithType:location:modifierFlags:timestamp:windowNumber:context:eventNumber:trackingNumber:userData:"),
			nsEventTypeMouseExited,
			NSPoint{X: syntheticExitCoord, Y: syntheticExitCoord},
			0,
			ts,
			winNum,
			0,
			0,
			0,
			0,
		)
		if exitEv != 0 {
			send(v.embeddedView, "mouseExited:", uintptr(exitEv))
		}
	})
}

// syncEmbeddedHoverAfterPlace emits synthetic mouseExited: for any embedded
// view that was hovered before PlaceViews and is now hidden or covered at the
// last known pointer position (for example when a keyboard shortcut opens an
// Etch popover over a stationary cursor).
func (s *surface) syncEmbeddedHoverAfterPlace(shown []*window) {
	host := s.w
	if host == nil || host.closed || len(host.embeddedViews) == 0 {
		return
	}
	var vActive *window
	if s.hasPointer {
		vActive = s.viewAt(s.pointerX, s.pointerY)
	}
	for i := 0; i < len(host.embeddedViews); i++ {
		v := host.embeddedViews[i]
		if v == nil || v.closed || !v.pointerIn {
			continue
		}
		if !slices.Contains(shown, v) || (s.hasPointer && vActive != v) {
			v.leaveEmbeddedView(0, false)
			if host.closed {
				return
			}
			if i >= len(host.embeddedViews) || host.embeddedViews[i] != v {
				i--
			}
		}
	}
}

// hasKeyboard reports whether the embedded view, or a view in it, is the first
// responder of its window.
func (w *window) hasKeyboard() bool {
	win := w.hostWin()
	if win == 0 || w.embeddedView == 0 {
		return false
	}
	r := send(win, "firstResponder")
	if r == 0 || !sendBool(r, "isKindOfClass:", uintptr(class("NSView"))) {
		return false
	}
	return sendBool(r, "isDescendantOf:", uintptr(w.embeddedView)) ||
		(w.clip != 0 && sendBool(r, "isDescendantOf:", uintptr(w.clip)))
}

// edgeFocusableDescendant returns the first (back=false) or last (back=true)
// visible descendant of root that can take keyboard focus, or 0 if none exists.
func edgeFocusableDescendant(root id, back bool) id {
	if root == 0 {
		return 0
	}
	if !back {
		if next := send(root, "nextValidKeyView"); next != 0 && next != root && sendBool(next, "isDescendantOf:", uintptr(root)) {
			return next
		}
	}
	return walkFocusableDescendant(root, back, 0)
}

func walkFocusableDescendant(view id, back bool, depth int) id {
	if view == 0 || depth > 32 {
		return 0
	}
	subviews := send(view, "subviews")
	n := sendInt(subviews, "count")
	for i := range n {
		idx := i
		if back {
			idx = n - 1 - i
		}
		sub := send(subviews, "objectAtIndex:", uintptr(idx))
		if sub == 0 || sendBool(sub, "isHidden") {
			continue
		}
		if back {
			if found := walkFocusableDescendant(sub, true, depth+1); found != 0 {
				return found
			}
			if sendBool(sub, "canBecomeKeyView") || sendBool(sub, "acceptsFirstResponder") {
				return sub
			}
		} else {
			if sendBool(sub, "canBecomeKeyView") || sendBool(sub, "acceptsFirstResponder") {
				return sub
			}
			if found := walkFocusableDescendant(sub, false, depth+1); found != 0 {
				return found
			}
		}
	}
	return 0
}

// focusEmbeddedView makes w.embeddedView first responder, falling back to its
// first focusable descendant when w.embeddedView is a container NSView.
func (w *window) focusEmbeddedView() {
	win := w.hostWin()
	if w.closed || win == 0 || w.embeddedView == 0 {
		return
	}
	withPool(func() {
		if sendBool(w.embeddedView, "acceptsFirstResponder") && sendBool(win, "makeFirstResponder:", uintptr(w.embeddedView)) {
			return
		}
		if target := edgeFocusableDescendant(w.embeddedView, false); target != 0 {
			if sendBool(win, "makeFirstResponder:", uintptr(target)) {
				return
			}
		}
		send(win, "makeFirstResponder:", uintptr(w.embeddedView))
	})
}

// blurEmbeddedView returns keyboard focus from w back to its host surface when
// w currently holds keyboard focus.
func (w *window) blurEmbeddedView() {
	if w.closed || w.host == nil || w.host.closed || w.host.surface == nil {
		return
	}
	win := w.hostWin()
	if win == 0 || !w.hasKeyboard() {
		return
	}
	withPool(func() {
		send(win, "makeFirstResponder:", uintptr(w.host.surface.view))
	})
}

// TabInto gives the embedded view the keyboard as the window's key view loop
// does.
func (w *window) TabInto(back bool) {
	win := w.hostWin()
	if w.closed || w.host == nil || w.host.surface == nil || win == 0 {
		return
	}
	s := w.host.surface
	withPool(func() {
		if w.clip != 0 && sendBool(w.clip, "isHidden") {
			return
		}
		target := w.embeddedView
		if !sendBool(target, "canBecomeKeyView") && !sendBool(target, "acceptsFirstResponder") {
			if d := edgeFocusableDescendant(target, back); d != 0 {
				target = d
			}
		}
		if back {
			send(target, "setNextKeyView:", uintptr(s.view))
			send(win, "selectKeyViewPrecedingView:", uintptr(s.view))
		} else {
			send(s.view, "setNextKeyView:", uintptr(target))
			send(win, "selectKeyViewFollowingView:", uintptr(s.view))
		}
	})
}

// hasNextInternalKeyView reports whether AppKit's next/previous valid key view
// from view remains inside w.embeddedView's subtree (supporting multi-subview
// native AppKit containers without intercepting internal Tab navigation).
func (w *window) hasNextInternalKeyView(view id, back bool) bool {
	if w == nil || w.closed || w.embeddedView == 0 || w.host == nil || w.host.surface == nil {
		return false
	}
	selName := "nextValidKeyView"
	if back {
		selName = "previousValidKeyView"
	}
	next := send(view, selName)
	if next == 0 || next == view || next == w.host.surface.view {
		return false
	}
	return sendBool(next, "isDescendantOf:", uintptr(w.embeddedView))
}

// tabOut gives the content the keyboard back as Tab leaves an embedded view.
func (w *window) tabOut(back bool) {
	if w == nil || w.host == nil || w.host.closed {
		return
	}
	s := w.host.surface
	if s == nil {
		return
	}
	if win := w.hostWin(); win != 0 {
		send(win, "makeFirstResponder:", uintptr(s.view))
	}
	ev := driver.SurfaceEvent{Kind: driver.ViewTabOut, Key: driver.KeyTab, View: w}
	if back {
		ev.Mods = driver.ModShift
	}
	s.send(ev)
}

// embeddedViewHolding returns the live embedded view of host w that owns view.
func (w *window) embeddedViewHolding(view id) *window {
	if w == nil || view == 0 {
		return nil
	}
	for _, v := range w.embeddedViews {
		if v.closed {
			continue
		}
		if view == v.clip || view == v.pane || view == v.embeddedView ||
			(v.embeddedView != 0 && sendBool(view, "isDescendantOf:", uintptr(v.embeddedView))) ||
			(v.clip != 0 && sendBool(view, "isDescendantOf:", uintptr(v.clip))) {
			return v
		}
	}
	return nil
}

// embeddedViewOf returns the embedded view that is view or holds it.
func embeddedViewOf(view id) *window {
	if view == 0 || theBackend == nil {
		return nil
	}
	for _, w := range theBackend.byNSWindow {
		if v := w.embeddedViewHolding(view); v != nil {
			return v
		}
	}
	return nil
}

// embedPressButton maps an NSEvent mouse-down type/event to Etch's button index.
func embedPressButton(typ int, ev id) int {
	switch typ {
	case nsEventTypeLeftMouseDown:
		if eventMods(ev)&driver.ModCtrl != 0 || sendInt(ev, "buttonNumber") == 1 {
			return 1
		}
		return 0
	case nsEventTypeRightMouseDown:
		return 1
	case nsEventTypeOtherMouseDown:
		return min(max(sendInt(ev, "buttonNumber"), 0), 2)
	default:
		return -1
	}
}

// eventTimestamp reads ev.timestamp when available (returning 0 otherwise so
// leaveEmbeddedView falls back to CACurrentMediaTime).
func eventTimestamp(ev id) float64 {
	if ev != 0 && respondsTo(ev, "timestamp") {
		return msgFloat(ev, sel("timestamp"))
	}
	return 0
}

// surfaceLocation converts ev's locationInWindow into surface DIPs (top-left
// origin) using w.view (a plain unflipped NSView) so steady-state 120Hz
// MouseMoved handling avoids purego reflection callbacks on EtchSurfaceView's
// isFlipped override.
func (w *window) surfaceLocation(ev id) (x, y float64, bounds NSSize) {
	if w.view == 0 {
		if w.surface != nil {
			x, y = w.surface.location(ev)
		}
		return x, y, bounds
	}
	b := msgRect(w.view, sel("bounds"))
	p := msgPointFromView(w.view, sel("convertPoint:fromView:"), msgPoint(ev, sel("locationInWindow")), 0)
	return p.X, b.Size.Height - p.Y, b.Size
}

// hitTestRoot runs AppKit hit-testing from the window's root frame view at ev's
// locationInWindow.
func (w *window) hitTestRoot(ev id) id {
	if w.view == 0 {
		return 0
	}
	loc := msgPoint(ev, sel("locationInWindow"))
	root := w.view
	for p := send(root, "superview"); p != 0; p = send(root, "superview") {
		root = p
	}
	return msgFloat2ID(root, sel("hitTest:"), loc.X, loc.Y)
}

// hitTestInClip runs AppKit hit-testing from the window's root frame view to
// confirm the event targets clip (excluding traffic lights, titlebar controls,
// window resize chrome, and Etch Covers intercepted by EtchSurfaceView).
func (w *window) hitTestInClip(ev id, clip id) bool {
	if clip == 0 {
		return false
	}
	hit := w.hitTestRoot(ev)
	return hit != 0 && sendBool(hit, "isDescendantOf:", uintptr(clip))
}

// hitTestIsSurface reports whether AppKit root hit-testing at ev resolves to
// EtchSurfaceView (excluding traffic lights and window chrome).
func (w *window) hitTestIsSurface(ev id) bool {
	return w.surface != nil && w.surface.view != 0 && w.hitTestRoot(ev) == w.surface.view
}

// pointInSurface reports whether ev at surface DIPs (x, y) resolves to
// EtchSurfaceView rather than window chrome (such as traffic lights in a
// hidden-titlebar window). Avoids root hitTest: on steady-state moves outside
// the titlebar strip so 120Hz hover isolation stays zero-allocation.
func (w *window) pointInSurface(ev id, x, y float64, bounds NSSize) bool {
	if x < 0 || y < 0 || x >= bounds.Width || y >= bounds.Height {
		return false
	}
	if w.opts != nil && (w.hiddenTitleBar() || w.trafficLights != nil) {
		limit := 80.0
		if w.trafficLights != nil {
			limit = max(limit, float64(w.trafficLights.Y)+40)
		}
		if y < limit {
			return w.hitTestIsSurface(ev)
		}
	}
	return w.surface != nil && w.surface.view != 0
}

// handleEmbedWindowEvent inspects NSWindow events for embedded views:
//   - Mouse-down targeting an uncovered embedded NSView fires driver.ViewPress
//     before AppKit dispatches mouseDown: to the native view.
//   - MouseMoved / MouseEntered / MouseExited isolate covered embedded views
//     from NSTrackingArea hover delivery: entering a Cover synthesizes a single
//     NSEventTypeMouseExited at (-1e5, -1e5) and prevents covered moves/enters
//     from reaching the underlying NSView while EtchSurfaceView keeps receiving
//     normal PointerMove events.
//   - CursorUpdate events owned by a descendant of a covered embedded view are
//     suppressed so covered native views cannot override Etch's popover cursor.
func (w *window) handleEmbedWindowEvent(ev id) (suppress bool) {
	if w == nil || w.closed || w.inSyntheticExit || w.surface == nil || len(w.surface.placed) == 0 || ev == 0 {
		return false
	}
	s := w.surface
	typ := sendInt(ev, "type")
	switch typ {
	case nsEventTypeLeftMouseDown, nsEventTypeRightMouseDown, nsEventTypeOtherMouseDown:
		x, y, _ := w.surfaceLocation(ev)
		s.hasPointer = true
		s.pointerX, s.pointerY = x, y
		v := s.viewAt(x, y)
		if v == nil || !w.hitTestInClip(ev, v.clip) {
			return false
		}
		v.pointerIn = true
		btn := embedPressButton(typ, ev)
		if btn < 0 {
			return false
		}
		s.send(driver.SurfaceEvent{
			Kind:   driver.ViewPress,
			X:      x,
			Y:      y,
			Button: btn,
			Mods:   eventMods(ev),
			View:   v,
		})
		return false

	case nsEventTypeMouseMoved:
		x, y, bounds := w.surfaceLocation(ev)
		s.hasPointer = true
		s.pointerX, s.pointerY = x, y
		vActive := s.viewAt(x, y)
		var ts float64
		var haveTS bool
		exitedAny := false
		for i := 0; i < len(w.embeddedViews); i++ {
			v := w.embeddedViews[i]
			if v == nil || v.closed || !v.pointerIn || v == vActive {
				continue
			}
			if !haveTS {
				ts = eventTimestamp(ev)
				haveTS = true
			}
			v.leaveEmbeddedView(ts, false)
			exitedAny = true
			if w.closed {
				return true
			}
			if i >= len(w.embeddedViews) || w.embeddedViews[i] != v {
				i--
			}
		}
		if vActive != nil {
			vActive.pointerIn = true
			return false
		}
		if exitedAny && s.inside {
			s.applyCursor()
		}
		if s.placedBoxAt(x, y) != nil && w.pointInSurface(ev, x, y, bounds) {
			// Deliver PointerMove directly to EtchSurfaceView while suppressing
			// NSWindow.sendEvent: so covered embedded views never receive
			// mouseMoved: through their NSTrackingArea or firstResponder chain.
			s.mouseAt(driver.PointerMove, ev, 0, x, y)
			return true
		}
		return false

	case nsEventTypeMouseEntered:
		// trackingArea is valid for NSEventTypeMouseEntered.
		ta := send(ev, "trackingArea")
		if ta == 0 {
			return false
		}
		owner := send(ta, "owner")
		if owner == 0 || !sendBool(owner, "isKindOfClass:", uintptr(class("NSView"))) {
			return false
		}
		vOwner := w.embeddedViewHolding(owner)
		if vOwner == nil {
			return false
		}
		x, y, _ := w.surfaceLocation(ev)
		s.hasPointer = true
		s.pointerX, s.pointerY = x, y
		vActive := s.viewAt(x, y)
		var ts float64
		var haveTS bool
		exitedOwner := false
		for i := 0; i < len(w.embeddedViews); i++ {
			v := w.embeddedViews[i]
			if v == nil || v.closed || !v.pointerIn || v == vActive {
				continue
			}
			if !haveTS {
				ts = eventTimestamp(ev)
				haveTS = true
			}
			v.leaveEmbeddedView(ts, false)
			if v == vOwner {
				exitedOwner = true
			}
			if w.closed {
				return true
			}
			if i >= len(w.embeddedViews) || w.embeddedViews[i] != v {
				i--
			}
		}
		if vOwner != vActive {
			if !exitedOwner && !vOwner.closed {
				if !haveTS {
					ts = eventTimestamp(ev)
				}
				vOwner.leaveEmbeddedView(ts, true)
			}
			if vActive != nil && !vActive.closed {
				vActive.pointerIn = true
			}
			return true
		}
		vOwner.pointerIn = true
		return false

	case nsEventTypeMouseExited:
		// trackingArea is valid for NSEventTypeMouseExited.
		ta := send(ev, "trackingArea")
		if ta == 0 {
			return false
		}
		owner := send(ta, "owner")
		if owner == 0 || !sendBool(owner, "isKindOfClass:", uintptr(class("NSView"))) {
			return false
		}
		if vOwner := w.embeddedViewHolding(owner); vOwner != nil {
			vOwner.pointerIn = false
		}
		return false

	case nsEventTypeCursorUpdate:
		// trackingArea is valid for NSEventTypeCursorUpdate (never call on MouseMoved).
		ta := send(ev, "trackingArea")
		if ta == 0 {
			return false
		}
		owner := send(ta, "owner")
		if owner == 0 || !sendBool(owner, "isKindOfClass:", uintptr(class("NSView"))) {
			return false
		}
		v := w.embeddedViewHolding(owner)
		if v == nil {
			return false
		}
		x, y, _ := w.surfaceLocation(ev)
		if s.viewAt(x, y) != v {
			s.applyCursor()
			return true
		}
		return false
	}
	return false
}

// popoverEmbedMonitor handles ViewPress, Covers hover isolation, and covered
// CursorUpdate for embedded views hosted inside NSPopover's private
// _NSPopoverWindow (lazily installed only if a popover embeds a view, and
// strictly scoped to w.popover != 0 so EtchWindow/EtchPanel/EtchFlyout
// sendEvent: never double-dispatches).
var popoverEmbedMonitor id

func (b *Backend) watchPopoverEmbedPresses() {
	if popoverEmbedMonitor != 0 {
		return
	}
	const mask = 1<<nsEventTypeLeftMouseDown |
		1<<nsEventTypeRightMouseDown |
		1<<nsEventTypeMouseMoved |
		1<<nsEventTypeMouseEntered |
		1<<nsEventTypeMouseExited |
		1<<nsEventTypeCursorUpdate |
		1<<nsEventTypeOtherMouseDown
	blk := newBlock(func(_ objc.Block, ev id) id {
		win := send(ev, "window")
		if win == 0 {
			return ev
		}
		cur := theBackend
		if cur == nil {
			cur = b
		}
		w := cur.byNSWindow[win]
		if w == nil || w.popover == 0 {
			return ev
		}
		if w.handleEmbedWindowEvent(ev) || w.closed {
			return 0
		}
		return ev
	})
	popoverEmbedMonitor = retain(send(class("NSEvent"), "addLocalMonitorForEventsMatchingMask:handler:", mask, uintptr(blk)))
	blk.Release()
}

// closeEmbeddedView closes an embedded view: by Close, or as its window closes.
func (w *window) closeEmbeddedView() {
	if w == nil || w.closed {
		return
	}
	win := w.hostWin()
	hadKB := win != 0 && w.hasKeyboard()
	w.pointerIn = false
	w.closed = true
	withPool(func() {
		if hadKB && w.host != nil && w.host.surface != nil {
			send(win, "makeFirstResponder:", uintptr(w.host.surface.view))
		}
		if w.pane != 0 && w.mask != 0 {
			if layer := send(w.pane, "layer"); layer != 0 {
				send(layer, "setMask:", 0)
			}
		}
		if w.embeddedView != 0 {
			if w.pane == 0 || send(w.embeddedView, "superview") == w.pane {
				send(w.embeddedView, "removeFromSuperview")
			}
		}
		if w.clip != 0 {
			send(w.clip, "removeFromSuperview")
		}
		release(w.embeddedView)
		release(w.mask)
		release(w.pane)
		release(w.clip)
		w.embeddedView, w.mask, w.pane, w.clip = 0, 0, 0, 0
	})
	if h := w.host; h != nil {
		h.embeddedViews = slices.DeleteFunc(h.embeddedViews, func(v *window) bool { return v == w })
		if s := h.surface; s != nil {
			s.placed = slices.DeleteFunc(s.placed, func(p driver.ViewPlacement) bool { return p.View == driver.EmbeddedView(w) })
		}
	}
}

// closeEmbeddedViews closes the embedded views of a window that closes.
func (w *window) closeEmbeddedViews() {
	for len(w.embeddedViews) > 0 {
		w.embeddedViews[len(w.embeddedViews)-1].closeEmbeddedView()
	}
}

// unhandledKey gives the content a key that an embedded view in the clip view
// clip left unhandled, and reports whether it did.
func unhandledKey(clip, ev id) bool {
	w := clipEmbeddedView(clip)
	if w == nil {
		return false
	}
	k := eventKey(ev)
	if k == driver.KeyTab {
		return false
	}
	w.host.surface.send(driver.SurfaceEvent{
		Kind:        driver.ViewKey,
		Key:         k,
		PhysicalKey: physicalKey(ev),
		Code:        eventKeyCode(ev),
		Mods:        eventMods(ev),
		Repeat:      sendBool(ev, "isARepeat"),
		View:        w,
	})
	return true
}

// unhandledCommand gives the content the key k of a command an embedded view in
// the clip view clip left, and reports whether it did.
func unhandledCommand(clip id, k driver.Key) bool {
	w := clipEmbeddedView(clip)
	if w == nil {
		return false
	}
	var code driver.KeyCode
	if k == driver.KeyEscape {
		code = driver.CodeEscape
	}
	w.host.surface.send(driver.SurfaceEvent{
		Kind:        driver.ViewKey,
		Key:         k,
		PhysicalKey: k,
		Code:        code,
		View:        w,
	})
	return true
}

// clipEmbeddedView returns the embedded view in clip or pane.
func clipEmbeddedView(clip id) *window {
	if clip == 0 || theBackend == nil {
		return nil
	}
	for _, hw := range theBackend.byNSWindow {
		for _, v := range hw.embeddedViews {
			if !v.closed && (v.clip == clip || v.pane == clip) {
				if v.host == nil || v.host.closed || v.host.surface == nil {
					return nil
				}
				return v
			}
		}
	}
	return nil
}

// clipHostView returns the embedded view whose outer clip view is clip.
func clipHostView(clip id) *window {
	if clip == 0 || theBackend == nil {
		return nil
	}
	for _, hw := range theBackend.byNSWindow {
		for _, v := range hw.embeddedViews {
			if !v.closed && v.clip == clip {
				if v.host == nil || v.host.closed || v.host.surface == nil {
					return nil
				}
				return v
			}
		}
	}
	return nil
}

func registerClipViewClass() {
	if hasClass("EtchClipView") {
		return
	}
	classDef("EtchClipView", "NSView", nil, []objc.MethodDef{
		method("isFlipped", func(self id, _ objc.SEL) bool { return true }),
		// Respect rounded corners and overlapping view z-order in hitTest: on
		// the outer clip view so clicks outside rounded corners pass through to
		// underlying views.
		method("hitTest:", func(self id, cmd objc.SEL, p NSPoint) id {
			if v := clipHostView(self); v != nil {
				s := v.host.surface
				local := msgPointFromView(s.view, sel("convertPoint:fromView:"), p, send(self, "superview"))
				if s.viewAt(local.X, local.Y) != v {
					return 0
				}
			}
			return sendSuperPoint(self, "EtchClipView", cmd, p)
		}),
		method("keyDown:", func(self id, cmd objc.SEL, ev id) {
			if !unhandledKey(self, ev) {
				sendSuper(self, "EtchClipView", cmd, uintptr(ev))
			}
		}),
		method("cancelOperation:", func(self id, cmd objc.SEL, sender id) {
			if !unhandledCommand(self, driver.KeyEscape) {
				if next := send(self, "nextResponder"); next != 0 {
					send(next, "doCommandBySelector:", uintptr(cmd))
				}
			}
		}),
		method("accessibilityChildren", func(self id, _ objc.SEL) id { return nsArray() }),
	})
}
