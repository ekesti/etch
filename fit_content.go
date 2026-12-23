package etch

import (
	"math"

	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
)

// fitContent tracks sizing state for FlyoutOptions.FitContent windows whose
// native UI content measures its own desired DIP dimensions. Main thread only.
type fitContent struct {
	min, max      driver.Size // DIPs, 0 for none
	size          driver.Size
	width, height float64
	// native connects a flyout's native UI to it (connectFit), and show
	// sizes it to that UI before it shows (fitBeforeShow).
	native   func(w *Window, c *content.Conn)
	show     func(w *Window)
	measured bool
}

// maxFitDIPs bounds measured sizes to prevent integer overflow.
const maxFitDIPs = 1 << 16

// fit returns the DIP size clamped to configured limits and maxHeight (0 for none).
func (f *fitContent) fit(w, h float64, maxHeight int) (driver.Size, bool) {
	if !(w >= 0 && h >= 0) {
		return driver.Size{}, false
	}
	dips := func(v float64) int {
		return max(int(math.Ceil(min(v, maxFitDIPs)-1.0/128)), 1)
	}
	within := func(v, lo, hi int) int {
		v = max(v, lo)
		if hi > 0 {
			v = min(v, hi)
		}
		return v
	}
	maxH := f.max.Height
	if maxHeight > 0 && (maxH == 0 || maxHeight < maxH) {
		maxH = maxHeight
	}
	return driver.Size{
		Width:  within(dips(w), f.min.Width, f.max.Width),
		Height: within(dips(h), f.min.Height, maxH),
	}, true
}

// connectFit has a flyout's native UI tell the size of its content
// (content.Conn.ContentSize) as it lays it out. Main thread only.
func (w *Window) connectFit(c *content.Conn) {
	c.FitWidth, c.ContentSize = w.fitWidths, w.fitNative
}

// fitNative sizes a flyout of native UI that takes its content's size
// (FlyoutOptions.FitContent) to the size its content measured, in DIPs,
// within its limits and the work area its flyout goes to (fitWidths):
// as for a page, a size SetSize gave holds until that changes. The
// content measures it as it builds a frame: the flyout resizes and places
// itself again after that frame, and the next lays the content out at
// its size. Main thread only.
func (w *Window) fitNative(width, height float64) {
	if f := w.fit; f != nil {
		f.width, f.height, f.measured = width, height, true
		PostOnMain(w.resizeFitNative)
	}
}

// resizeFitNative resizes a flyout of native UI to the size its content
// last measured (fitNative), unless it took it already. Main thread only.
func (w *Window) resizeFitNative() {
	f := w.fit
	if f == nil || !f.measured || w.native == nil || w.flyout == nil {
		return
	}
	f.measured = false
	maxW, maxH := w.fitWorkArea()
	s, ok := f.fit(f.width, f.height, maxH)
	if !ok {
		return
	}
	if maxW > 0 {
		s.Width = min(s.Width, maxW)
	}
	if s == f.size {
		return
	}
	f.size = s
	if s != w.flyoutSize {
		w.setFlyoutSize(s.Width, s.Height)
	}
}

// fitBeforeShow sizes a hidden flyout of native UI that takes its
// content's size to the content it shows now, before it shows: a hidden
// window draws no frames, so the content changed since it hid lays out
// now (surface.Conn.Fit), rather than in the frame that shows it, at the
// size it had. Main thread only.
func (w *Window) fitBeforeShow() {
	c := w.conn.Load()
	if c == nil || c.Fit == nil {
		return
	}
	if w.invalidating.Swap(false) {
		// Invalidate asked for a frame that has yet to be asked for.
		w.contentChanged()
	}
	if c.Fit() {
		w.resizeFitNative()
	}
}

// fitAndPlaceFlyout flushes a pending content invalidation, measures the new
// FitContent dimensions against the updated anchor's work area, and calls
// placeFlyout once with both the new anchor and the new size so re-anchored
// flyouts move and resize atomically without a 1-frame size or flip jump.
// Main thread only.
func (w *Window) fitAndPlaceFlyout() {
	c := w.conn.Load()
	if c != nil && c.Fit != nil {
		if w.invalidating.Swap(false) {
			w.contentChanged()
		}
		if c.Fit() {
			if f := w.fit; f != nil && f.measured {
				f.measured = false
				maxW, maxH := w.fitWorkArea()
				if s, ok := f.fit(f.width, f.height, maxH); ok {
					if maxW > 0 {
						s.Width = min(s.Width, maxW)
					}
					f.size = s
					w.flyoutSize = driver.Size{Width: max(s.Width, 1), Height: max(s.Height, 1)}
				}
			}
		}
	}
	w.placeFlyout()
}

// fitWidths returns the least and the most width native UI that takes its
// content's size may take, in DIPs, 0 for no bound: its limits, and the
// work area its flyout goes to. Main thread only.
func (w *Window) fitWidths() (lo, hi float64) {
	f := w.fit
	if f == nil || w.native == nil {
		return 0, 0
	}
	maxW, _ := w.fitWorkArea()
	if f.max.Width > 0 && (maxW == 0 || f.max.Width < maxW) {
		maxW = f.max.Width
	}
	return float64(f.min.Width), float64(maxW)
}

// fitWorkArea returns the size of the work area a flyout is in, which
// the platforms keep it within: derived from the current tray or parent
// anchor so SetAnchor and fitBeforeShow always resolve the target display
// rather than stale pre-move native bounds. Zero where none is known.
// Main thread only.
func (w *Window) fitWorkArea() (width, height int) {
	displays := Screen.rawSnapshot()
	var wa driver.Rect
	switch {
	case w.flyout != nil && w.flyout.Tray != nil:
		if b := w.flyout.Tray.Bounds(); b.Width > 0 && b.Height > 0 {
			wa = driver.WorkAreaFor(b, displays)
		} else {
			wa = driver.PrimaryWorkArea(displays)
		}
	case w.flyout != nil && w.parent != nil && w.parent.native != nil:
		cb := w.parent.native.ContentBounds()
		anchor := driver.Rect{
			X:      cb.X + w.flyout.Anchor.X,
			Y:      cb.Y + w.flyout.Anchor.Y,
			Width:  w.flyout.Anchor.Width,
			Height: w.flyout.Anchor.Height,
		}
		wa = driver.WorkAreaFor(anchor, displays)
	case w.native != nil:
		wa = driver.WorkAreaFor(w.native.Bounds(), displays)
	}
	return max(wa.Width, 0), max(wa.Height, 0)
}
