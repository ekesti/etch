package etch

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"math"
	"slices"
	"time"

	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/transfer"
)

// Content is an opaque handle to a retained user interface rendered by Etch
// (returned by ui.View.Content()).
type Content struct {
	attach func(*content.Conn)
}

// Valid reports whether c references an attachable UI root.
func (c Content) Valid() bool { return c.attach != nil }

// contentWindow adapts *Window to content.WindowHost without exposing
// duplicate MinSize/MaxSize setters on the public Window type.
type contentWindow struct{ *Window }

func (w contentWindow) MinSize(width, height int) { w.SetMinimumSize(width, height) }
func (w contentWindow) MaxSize(width, height int) { w.SetMaximumSize(width, height) }

var _ content.WindowHost = contentWindow{}

// popupMenuForSurface presents a sys/menu.Menu over the window owning surf
// without smuggling *driver.Menu through any.
func popupMenuForSurface(surf any, menu any, x, y float64, dispatch func(func())) bool {
	ds, ok := surf.(driver.Surface)
	if !ok || ds == nil || host.PreparePopupMenu == nil {
		return false
	}
	var target *Window
	var popup func(*driver.Menu, float64, float64, func(int))
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if c := w.conn.Load(); c != nil && c.Surface == ds && c.PopupMenu != nil {
				target = w
				popup = c.PopupMenu
				break
			}
		}
	})
	if popup == nil {
		return false
	}
	snap, chosen := host.PreparePopupMenu(menu, target, dispatch)
	if snap == nil {
		return false
	}
	popup(snap, x, y, chosen)
	return true
}

// attachContent connects the window's Content to its surface. Main thread
// only.
func (w *Window) attachContent(ct Content) {
	s := w.native.Surface()
	if s == nil {
		panic("etch: the backend " + backend().Name() + " created no surface for the window's Content")
	}
	th := backend().Theme()
	prefs := th.Preferences()
	if host.ThemeCachePreferences != nil {
		host.ThemeCachePreferences(prefs)
	}
	var loc string
	var reg osinput.Region
	var rtl bool
	if host.LocaleCurrent != nil {
		loc = host.LocaleCurrent()
	}
	if host.LocaleRegion != nil {
		reg = host.LocaleRegion()
	}
	if host.LocaleRTL != nil {
		rtl = host.LocaleRTL()
	}
	_, _, scale := s.Size()
	refreshPeriod := surfaceRefreshPeriod(s)
	focused := w.isFocusedEffective()
	conn := &content.Conn{
		Surface:       s,
		Host:          s,
		Window:        contentWindow{w},
		FocusOnDemand: w.focus == FocusOnDemand,
		Env: content.Env{
			Dark:              themeIsDark(),
			Preferences:       prefs,
			Locale:            loc,
			Region:            reg,
			RightToLeft:       rtl,
			UIFont:            th.UIFont(),
			FontRendering:     th.FontRendering(),
			TitleBar:          w.envTitleBar(),
			Active:            w.active,
			Focused:           focused,
			Occluded:          s.Occluded(),
			HideWindowButtons: w.hideWindowButtons,
			WideGamut:         s.WideGamut(),
			Scale:             scale,
			RefreshPeriod:     refreshPeriod,
			ContentCorners:    w.contentCorners(),
			ShowsMaterial:     s.ShowsMaterial(),
			AccessibilityOn:   w.accessibilityOn.Load(),
		},
		Clipboard:      backend().Clipboard(),
		StartDataDrag:  w.startDataDrag,
		CancelDataDrag: w.cancelDataDrag,
		StartDrag: func() {
			if w.native != nil {
				w.native.StartDrag()
			}
		},
		TitleBarDoubleClicked: func() {
			if w.native != nil {
				w.native.TitleBarDoubleClicked()
			}
		},
		Escape: func() func() {
			if w.flyout != nil || w.panel {
				return w.escape
			}
			return nil
		}(),
		OpenURL: func(url string, done func(error)) {
			// The system may take a while, as Windows' shell does: not
			// in the frame.
			go func() {
				err := onMainValue(func() error { return backend().Shell().OpenExternal(url) })
				if done != nil {
					PostOnMain(func() {
						if w.native != nil {
							done(err)
						}
					})
				}
			}()
		},
		Invalidate: w.Invalidate,
		Ready:      w.readyToShow,
		Post: func(fn func()) {
			PostOnMain(func() {
				if w.native != nil {
					fn()
				}
			})
		},
		PlaceViews:     w.placeViews,
		SyncCompositor: w.syncCompositor,
		SyncOverlays:   w.syncOverlays,
		PopupMenu: func(m *driver.Menu, x, y float64, chosen func(int)) {
			pos := &driver.Point{X: int(math.Round(x)), Y: int(math.Round(y))}
			snap := m
			if host.SnapshotPopupMenu != nil {
				snap = host.SnapshotPopupMenu(m, chosen)
			}
			// The menu waits for the user in a loop of its own: not in the
			// event that asked for it, which the surface is handling.
			PostOnMain(func() {
				if w.native != nil {
					backend().PopupMenu(snap, w.native, pos)
				}
			})
		},
		Flyout: func(spec content.FlyoutSpec, ct content.Content) content.Flyout {
			return w.contentFlyout(spec, ct)
		},
	}
	w.conn.Store(conn)
	if f := w.fit; f != nil && f.native != nil && w.flyout != nil {
		f.native(w, conn)
	}
	ct.attach(conn)
}

// contentFlyout opens a flyout for the window's Content (content.Conn.Flyout):
// a focusable flyout of the window, or of the flyout spec.Parent, that fits
// its content and casts the system's shadow, hidden until shown.
func (w *Window) contentFlyout(spec content.FlyoutSpec, ct content.Content) content.Flyout {
	if w.native == nil {
		return nil
	}
	parent := w
	if p, ok := spec.Parent.(*flyoutOfContent); ok {
		parent = p.w
	}
	a := spec.Anchor
	var material Vibrancy
	if spec.Material {
		material = VibrancyMenu
	}
	f, err := NewFlyout(FlyoutOptions{
		Parent: parent,
		Anchor: Rectangle{
			X: int(math.Round(a[0])), Y: int(math.Round(a[1])),
			Width: int(math.Round(a[2])), Height: int(math.Round(a[3])),
		},
		Side:         AnchorSide(spec.Side),
		Align:        AnchorAlign(spec.Align),
		Gap:          spec.Gap,
		FitContent:   true,
		MinWidth:     spec.MinWidth,
		MinHeight:    spec.MinHeight,
		MaxWidth:     spec.MaxWidth,
		MaxHeight:    spec.MaxHeight,
		Focusable:    spec.Focusable,
		Popover:      spec.Popover,
		Shadow:       spec.Shadow,
		Hidden:       true,
		Vibrancy:     material,
		CornerRadius: int(math.Round(spec.Radius)),
		FadeIn:       spec.FadeIn,
		Content:      Content{attach: ct.AttachContent},
	})
	if err != nil {
		return nil
	}
	return &flyoutOfContent{f}
}

// flyoutOfContent is a flyout contentFlyout opened.
type flyoutOfContent struct{ w *Window }

func (f *flyoutOfContent) Show(focus bool) {
	if focus {
		f.w.Show()
	} else {
		f.w.ShowInactive()
	}
}
func (f *flyoutOfContent) Focus()             { f.w.Focus() }
func (f *flyoutOfContent) CanSetAnchor() bool { return f.w.canRepositionFlyout() }
func (f *flyoutOfContent) RelativeBounds() ([4]float64, bool) {
	if f.w == nil || f.w.parent == nil {
		return [4]float64{}, false
	}
	cb := f.w.ContentBounds()
	pb := f.w.parent.ContentBounds()
	if cb.Width <= 0 || cb.Height <= 0 || (cb.X == pb.X && cb.Y == pb.Y) {
		return [4]float64{}, false
	}
	return [4]float64{
		float64(cb.X - pb.X),
		float64(cb.Y - pb.Y),
		float64(cb.Width),
		float64(cb.Height),
	}, true
}
func (f *flyoutOfContent) SetAnchor(a [4]float64) {
	f.w.SetAnchor(Rectangle{
		X: int(math.Round(a[0])), Y: int(math.Round(a[1])),
		Width: int(math.Round(a[2])), Height: int(math.Round(a[3])),
	})
}
func (f *flyoutOfContent) Invalidate() { f.w.Invalidate() }
func (f *flyoutOfContent) Close()      { f.w.Close() }
func (f *flyoutOfContent) OnBeforeClose(fn func() bool) {
	if fn == nil {
		return
	}
	f.w.OnClose(func(e *CloseEvent) {
		if !fn() {
			e.PreventDefault()
		}
	})
}
func (f *flyoutOfContent) OnClosed(fn func()) { f.w.OnClosed(fn) }

// Invalidate marks DirtyTree and redraws the window's Content, as after a
// change of the state its user interface shows. Safe from any goroutine;
// calls made before the next frame make one frame.
func (w *Window) Invalidate() {
	if !w.content {
		return
	}
	if c := w.conn.Load(); c != nil {
		c.MarkDirty(content.DirtyTree)
	}
	w.scheduleInvalidate()
}

func (w *Window) scheduleInvalidate() {
	if !w.invalidating.CompareAndSwap(false, true) {
		return
	}
	PostOnMain(func() {
		if w.invalidating.Swap(false) {
			w.contentChanged()
		}
	})
}

// Update runs fn on the main thread and coalesces a rebuild of the Content.
func (w *Window) Update(fn func()) {
	if fn == nil {
		return
	}
	PostOnMain(func() {
		fn()
		w.Invalidate()
	})
}

func (w *Window) envTitleBar() driver.TitleBar {
	if !w.hiddenTitleBar || w.native == nil {
		return driver.TitleBar{}
	}
	return w.native.TitleBar()
}

func surfaceRefreshPeriod(s driver.Surface) time.Duration {
	if s == nil {
		return 0
	}
	if hz := s.RefreshRate(); hz > 0 && !math.IsInf(hz, 0) {
		return time.Duration(float64(time.Second) / hz)
	}
	return 0
}

// syncSurfaceEnv updates Surface-derived reactive fields in Conn.Env and notifies EnvChanged on diff.
func (w *Window) syncSurfaceEnv() {
	c := w.conn.Load()
	if c == nil || w.native == nil {
		return
	}
	s := w.native.Surface()
	if s == nil {
		return
	}
	var mask content.EnvMask
	_, _, scale := s.Size()
	if scale > 0 && c.Env.Scale != scale {
		c.Env.Scale = scale
		mask |= content.EnvScale
	}
	if wg := s.WideGamut(); c.Env.WideGamut != wg {
		c.Env.WideGamut = wg
		mask |= content.EnvWideGamut
	}
	if rp := surfaceRefreshPeriod(s); rp != c.Env.RefreshPeriod {
		c.Env.RefreshPeriod = rp
		mask |= content.EnvRefreshPeriod
	}
	if occ := s.Occluded(); c.Env.Occluded != occ {
		c.Env.Occluded = occ
		mask |= content.EnvOccluded
	}
	if tb := w.envTitleBar(); c.Env.TitleBar != tb {
		c.Env.TitleBar = tb
		mask |= content.EnvTitleBar
	}
	if r := w.contentCorners(); c.Env.ContentCorners != r {
		c.Env.ContentCorners = r
		mask |= content.EnvContentCorners
	}
	if mask != 0 && c.EnvChanged != nil {
		c.EnvChanged(c.Env, mask)
	}
}

// contentChanged asks the Content for a frame built anew, on the main
// thread, after the app changed its state.
func (w *Window) contentChanged() {
	c := w.conn.Load()
	switch {
	case c == nil || w.native == nil:
	case c.Changed != nil:
		c.Changed()
	default:
		c.Surface.RequestFrame(driver.FrameImmediate)
	}
}

// captureContent renders the Content into a PNG image.
func (w *Window) captureContent() ([]byte, error) {
	var captureFn func() (int, int, []byte)
	onMain(func() {
		if c := w.conn.Load(); c != nil {
			captureFn = c.Capture
		}
	})
	if captureFn == nil {
		return nil, errDestroyed
	}
	width, height, pix := captureFn()
	if width == 0 || height == 0 || len(pix) == 0 {
		return nil, errors.New("etch: the window's content has no size")
	}
	img := &image.RGBA{Pix: pix, Stride: 4 * width, Rect: image.Rect(0, 0, width, height)}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SurfaceEvent passes the surface's events to the Content, noting while it
// draws a frame (framing). Files the Content does not take go to
// OnFileDrop, when it has listeners.
func (h *windowHandler) SurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if ev.Kind == driver.SurfaceFrame {
		framing := h.w.framing
		h.w.framing = true
		outcome := h.dispatchSurfaceEvent(ev)
		h.w.framing = framing
		if !framing && h.w.showLater {
			// The frame waited handling events (Secrets.Get), where
			// the settleShow NewWindow posted ran and left the
			// window to show: it shows on the next turn.
			PostOnMain(h.w.settleShow)
		}
		return outcome
	}
	return h.dispatchSurfaceEvent(ev)
}

func (h *windowHandler) dispatchSurfaceEvent(ev driver.SurfaceEvent) driver.EventOutcome {
	if isVirtuallyFocused(h.w) {
		switch ev.Kind {
		case driver.SurfaceBlur:
			return driver.OutcomeIgnored
		case driver.SurfaceHidden:
			if h.w.visible.Load() && (h.w.native == nil || !h.w.native.IsMinimized()) {
				return driver.OutcomeIgnored
			}
		}
	}
	resolveDataDrag(ev.Drag)
	switch ev.Kind {
	case driver.AccessibilityOn:
		h.w.accessibilityOn.Store(true)
	case driver.AccessibilityOff:
		h.w.accessibilityOn.Store(false)
	}
	c := h.w.conn.Load()
	if c != nil {
		switch ev.Kind {
		case driver.SurfaceShown:
			if c.Env.Occluded {
				c.Env.Occluded = false
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvOccluded)
				}
			}
		case driver.SurfaceHidden:
			if !c.Env.Occluded {
				c.Env.Occluded = true
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvOccluded)
				}
			}
		case driver.AccessibilityOn:
			if !c.Env.AccessibilityOn {
				c.Env.AccessibilityOn = true
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvAccessibility)
				}
			}
		case driver.AccessibilityOff:
			if c.Env.AccessibilityOn {
				c.Env.AccessibilityOn = false
				if c.EnvChanged != nil {
					c.EnvChanged(c.Env, content.EnvAccessibility)
				}
			}
		case driver.SurfaceResize:
			h.w.syncSurfaceEnv()
		}
		if c.Event != nil {
			if out := c.Event(ev); out.Consumed() {
				return out
			}
		}
	}
	if d := ev.Drag; d != nil {
		switch ev.Kind {
		case driver.DataDragLeave:
			if c != nil && c.Event != nil {
				c.Event(driver.SurfaceEvent{Kind: driver.FileDragLeave})
			}
		case driver.DataDragOver, driver.DataDrop:
			if d.HasFiles || slices.Contains(d.Offer.Formats, transfer.FileList) {
				d.Operation = transfer.Negotiate(d.Offer.Operations, transfer.Copy, d.Offer.Suggested)
				if d.Operation == transfer.None {
					return driver.OutcomeIgnored
				}
				fileEvent := driver.SurfaceEvent{Kind: driver.FileDragOver, X: ev.X, Y: ev.Y}
				if ev.Kind == driver.DataDrop {
					fileEvent.Kind = driver.FileDrop
					paths := ev.Files
					if len(paths) == 0 {
						paths, _ = d.Data.Files()
					}
					if len(paths) == 0 {
						d.Operation = transfer.None
						d.Formats = nil
						return driver.OutcomeIgnored
					}
					fileEvent.Files = paths
				}
				d.Formats = []transfer.Format{transfer.FileList}
				if out := h.dispatchSurfaceEvent(fileEvent); out.Consumed() {
					return out
				}
			}
		}
		d.Operation = transfer.None
		d.Formats = nil
	}
	switch ev.Kind {
	case driver.FileDragOver:
		if h.w.onFileDrop.len() > 0 {
			return driver.OutcomeHandled
		}
		return driver.OutcomeIgnored
	case driver.FileDrop:
		if h.w.onFileDrop.len() == 0 {
			return driver.OutcomeIgnored
		}
		fire1(&h.w.onFileDrop, &FileDropEvent{Paths: ev.Files, X: int(ev.X), Y: int(ev.Y)})
		return driver.OutcomeHandled
	}
	return driver.OutcomeIgnored
}

// contentCommand performs an edit command (an Edit menu role: "copy",
// "paste", …) in the window's native UI. Main thread only.
func (w *Window) contentCommand(cmd string) {
	(&windowHandler{w}).SurfaceEvent(driver.SurfaceEvent{Kind: driver.SurfaceCommand, Text: cmd})
}

// detachContent tells the Content its window closed. Main thread only.
func (w *Window) detachContent() {
	if c := w.conn.Swap(nil); c != nil {
		if c.Detach != nil {
			c.Detach()
		}
	}
}

// contentLocaleChanged tells the windows of native UI that the language
// the app shows or the regional formats changed, which they draw anew.
// Main thread only.
func contentLocaleChanged() {
	var locale string
	var region osinput.Region
	var rtl bool
	if host.LocaleCurrent != nil {
		locale = host.LocaleCurrent()
	}
	if host.LocaleRegion != nil {
		region = host.LocaleRegion()
	}
	if host.LocaleRTL != nil {
		rtl = host.LocaleRTL()
	}
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if c := w.conn.Load(); c != nil {
				var mask content.EnvMask
				if c.Env.Locale != locale {
					c.Env.Locale = locale
					mask |= content.EnvLocale
				}
				if c.Env.Region != region {
					c.Env.Region = region
					mask |= content.EnvRegion
				}
				if c.Env.RightToLeft != rtl {
					c.Env.RightToLeft = rtl
					mask |= content.EnvRightToLeft
				}
				if mask != 0 && c.EnvChanged != nil {
					c.EnvChanged(c.Env, mask)
				}
			}
		}
	})
}

// contentThemeChanged tells the Contents of the windows that the system
// appearance changed. Main thread only.
func contentThemeChanged() {
	th := backend().Theme()
	dark := themeIsDark()
	prefs := th.Preferences()
	if host.ThemeCachePreferences != nil {
		host.ThemeCachePreferences(prefs)
	}
	uiFont, fontRendering := th.UIFont(), th.FontRendering()
	withWindowsSnapshot(func(list []*Window) {
		for _, w := range list {
			if c := w.conn.Load(); c != nil {
				var mask content.EnvMask
				if c.Env.Dark != dark {
					c.Env.Dark = dark
					mask |= content.EnvDark
				}
				if c.Env.Preferences != prefs {
					c.Env.Preferences = prefs
					mask |= content.EnvPreferences
				}
				if c.Env.UIFont != uiFont {
					c.Env.UIFont = uiFont
					mask |= content.EnvUIFont
				}
				if c.Env.FontRendering != fontRendering {
					c.Env.FontRendering = fontRendering
					mask |= content.EnvFontRendering
				}
				if mask != 0 && c.EnvChanged != nil {
					c.EnvChanged(c.Env, mask)
				}
			}
		}
	})
}

// placeViews positions and clips embedded native/plugin views inside the
// window's surface. Main thread only.
func (w *Window) placeViews(views []driver.ViewPlacement) {
	if w.native == nil {
		return
	}
	if s, ok := w.native.Surface().(driver.ViewSurface); ok {
		s.PlaceViews(views)
	}
}

// syncCompositor submits promoted OS compositor layers to the window's surface
// when it implements platform.CompositorHost. Main thread only.
func (w *Window) syncCompositor(layers []driver.CompositorLayer) bool {
	if w.native == nil {
		return false
	}
	if s, ok := w.native.Surface().(driver.CompositorHost); ok {
		return s.SyncCompositor(layers)
	}
	return false
}

// syncOverlays submits or clears OS-compositor-lowered animation overlays on
// the window's surface when it implements driver.OverlayHost. Main thread only.
func (w *Window) syncOverlays(layers []driver.OverlayLayer) bool {
	if w.native == nil {
		return len(layers) == 0
	}
	if s, ok := w.native.Surface().(driver.OverlayHost); ok {
		return s.SyncOverlays(layers)
	}
	return len(layers) == 0
}
