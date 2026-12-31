package rt

import (
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/input"
)

func (s *Surface) HostSurface() any {
	if c := s.connPtr.Load(); c != nil {
		return c.Surface
	}
	return nil
}

// WindowID returns the attached host window's ID, or 0 when headless/unattached.
func (s *Surface) WindowID() int {
	if s == nil {
		return 0
	}
	if c := s.connPtr.Load(); c != nil && c.Window != nil {
		return c.Window.ID()
	}
	return 0
}
func (s *Surface) StartWindowDrag() bool {
	if c := s.connPtr.Load(); c != nil && c.StartDrag != nil {
		c.StartDrag()
		return true
	}
	return false
}
func (s *Surface) TitleBarDoubleClick() bool {
	if c := s.connPtr.Load(); c != nil && c.TitleBarDoubleClicked != nil {
		c.TitleBarDoubleClicked()
		return true
	}
	return false
}

// FocusWindowOnDemand asks the host window to take keyboard focus when it was
// created with FocusOnDemand (e.g., when a click lands on a text input).
func (s *Surface) FocusWindowOnDemand() bool {
	if s == nil {
		return false
	}
	if c := s.connPtr.Load(); c != nil && c.FocusOnDemand && c.Window != nil {
		c.Window.Focus()
		return true
	}
	return false
}
func keepNonNil[T comparable](dst *T, v T) {
	var zero T
	if v != zero {
		*dst = v
	}
}
func (s *Surface) mergeResources(src gpu.Resources) {
	if s == nil {
		return
	}
	s.resMu.Lock()
	prev := s.res
	keepNonNil(&s.res.MaskAtlas, src.MaskAtlas)
	keepNonNil(&s.res.ShapeAtlas, src.ShapeAtlas)
	keepNonNil(&s.res.ColorAtlas, src.ColorAtlas)
	keepNonNil(&s.res.Images, src.Images)
	keepNonNil(&s.res.Textures, src.Textures)
	keepNonNil(&s.res.Materials, src.Materials)
	if src.AtlasLocker != nil {
		s.res.AtlasLocker = src.AtlasLocker
	}
	changed := s.res.Images != prev.Images || s.res.Textures != prev.Textures || s.res.Materials != prev.Materials
	s.resMu.Unlock()
	if changed {
		s.resourceEpoch.Add(1)
	}
}
func (s *Surface) ResolvedResources() gpu.Resources {
	if s == nil {
		return gpu.Resources{}
	}
	s.resMu.Lock()
	res := s.res
	s.resMu.Unlock()
	return res
}

// Resources returns the L0 GPU resource registries associated with this Surface.
func (s *Surface) Resources() gpu.Resources {
	if s == nil {
		return gpu.Resources{}
	}
	s.resMu.Lock()
	if s.res.Images == nil {
		s.res.Images = gpu.NewImageCache(0)
	}
	if s.res.Textures == nil {
		s.res.Textures = gpu.NewTextureRegistry()
	}
	if s.res.Materials == nil {
		s.res.Materials = gpu.NewMaterialRegistry()
	}
	res := s.res
	s.resMu.Unlock()
	return res
}
func (s *Surface) SetResources(r gpu.Resources) {
	if s == nil {
		return
	}
	s.resMu.Lock()
	prev := s.res
	if r.Images == nil {
		r.Images = s.res.Images
	}
	if r.Textures == nil {
		r.Textures = s.res.Textures
	}
	if r.Materials == nil {
		r.Materials = s.res.Materials
	}
	s.res = r
	changed := r.Images != prev.Images || r.Textures != prev.Textures || r.Materials != prev.Materials
	s.resMu.Unlock()
	if changed {
		s.resourceEpoch.Add(1)
	}
}

// PopupMenuAt presents an opaque driver popup menu (constructed by sys/menu)
// at surface DIP coordinates (x, y).
func (s *Surface) PopupMenuAt(driverMenu any, x, y float64, chosen func(id int)) bool {
	if s == nil {
		return false
	}
	m, ok := driverMenu.(*driver.Menu)
	if !ok || m == nil {
		return false
	}
	c := s.connPtr.Load()
	if c == nil || c.PopupMenu == nil {
		return false
	}
	c.PopupMenu(m, x, y, chosen)
	return true
}

// CanShowDefinition reports whether the surface or its test hook can present
// native dictionary Look Up definitions.
func (s *Surface) CanShowDefinition() bool {
	if s == nil {
		return false
	}
	if s.defFn != nil {
		return true
	}
	c := s.connPtr.Load()
	if c == nil || c.Surface == nil {
		return false
	}
	_, ok := c.Surface.(driver.DefinitionSurface)
	return ok
}

// ShowDefinition presents a native dictionary Look Up definition for word at
// surface DIP coordinates (x, y) styled with the given font metadata.
func (s *Surface) ShowDefinition(word string, x, y float64, family string, size float64, weight int, italic bool) bool {
	if s == nil || word == "" {
		return false
	}
	if s.defFn != nil {
		return s.defFn(word, x, y, family, size, weight, italic)
	}
	c := s.connPtr.Load()
	if c == nil || c.Surface == nil {
		return false
	}
	ds, ok := c.Surface.(driver.DefinitionSurface)
	if !ok {
		return false
	}
	font := driver.DefinitionFont{
		Family: family,
		Size:   size,
		Weight: weight,
		Italic: italic,
	}
	if c.Post != nil {
		c.Post(func() {
			_ = ds.ShowDefinition(word, x, y, font)
		})
		return true
	}
	return ds.ShowDefinition(word, x, y, font)
}

func (s *Surface) TextInputState() input.TextInputState { return s.textInput }
func (s *Surface) Cursor() input.Cursor                 { return s.cursor }

// HitCursorAtTarget returns the cursor shape of the captured or hovered hit region.
func (s *Surface) HitCursorAtTarget() input.Cursor {
	if s == nil || s.router == nil || s.hitIdx == nil {
		return input.CursorDefault
	}
	tid := s.router.Captured()
	if tid == 0 {
		tid = s.router.Hovered()
	}
	if tid != 0 {
		if reg, ok := s.hitIdx.LookupNode(tid); ok {
			return reg.Cursor
		}
	}
	return input.CursorDefault
}

func (s *Surface) SetTextInput(t input.TextInputState) {
	s.textInput = t
	if c := s.connPtr.Load(); c != nil && c.Surface != nil {
		c.Surface.SetTextInput(t)
	}
}

func (s *Surface) SetCursor(c input.Cursor) {
	s.cursor = c
	if conn := s.connPtr.Load(); conn != nil && conn.Surface != nil {
		conn.Surface.SetCursor(c)
	}
}

func (s *Surface) SetEnv(env input.Env, mask input.EnvMask) {
	s.env = env
	s.accessActive.Store(env.AccessibilityOn)
	if env.Scale > 0 && float32(env.Scale) != s.scale {
		s.Resize(s.width, s.height, float32(env.Scale))
	}
	if env.Preferences.ReduceMotion != s.reducedMotion {
		s.reducedMotion = env.Preferences.ReduceMotion
	}
	if s.onEnvHook != nil {
		s.onEnvHook(env, mask)
	}
}

func (s *Surface) Post(fn func()) {
	if fn == nil {
		return
	}
	if c := s.connPtr.Load(); c != nil && c.Post != nil {
		c.Post(fn)
		return
	}
	fn()
}

// Flyout controls a child OS flyout window opened via Surface.OpenFlyout.
type Flyout interface {
	Show(focus bool)
	Focus()
	SetAnchor([4]float64)
	Invalidate()
	Close()
	OnBeforeClose(func() bool)
	OnClosed(func())
}

// FlyoutSpec configures a child OS flyout window opened via Surface.OpenFlyout.
type FlyoutSpec struct {
	Parent                     Flyout
	Anchor                     [4]float64
	Side, Align                uint8
	Gap                        int
	Material, FadeIn           bool
	Radius                     float64
	Focusable, Popover, Shadow bool
	MinWidth, MinHeight        int
	MaxWidth, MaxHeight        int
}

// OpenFlyout opens a child OS flyout attached to this surface's window (or spec.Parent),
// returning nil when headless, disconnected, or unsupported by the active backend.
func (s *Surface) OpenFlyout(spec FlyoutSpec, child *Surface) Flyout {
	if s == nil || child == nil {
		return nil
	}
	c := s.connPtr.Load()
	if c == nil || c.Flyout == nil {
		return nil
	}
	var parent content.Flyout
	if spec.Parent != nil {
		parent = spec.Parent
	}
	return c.Flyout(content.FlyoutSpec{
		Parent: parent, Anchor: spec.Anchor, Side: spec.Side, Align: spec.Align, Gap: spec.Gap,
		Material: spec.Material, Radius: spec.Radius, FadeIn: spec.FadeIn,
		Focusable: spec.Focusable, Popover: spec.Popover, Shadow: spec.Shadow,
		MinWidth: spec.MinWidth, MinHeight: spec.MinHeight, MaxWidth: spec.MaxWidth, MaxHeight: spec.MaxHeight,
	}, child)
}

// AttachFlyoutHost binds a synthetic flyout host onto s (used by uitest without importing internal/os/*).
func (s *Surface) AttachFlyoutHost(env input.Env, open func(FlyoutSpec, *Surface) Flyout) {
	s.AttachContent(&content.Conn{
		Env: env,
		Flyout: func(spec content.FlyoutSpec, ct content.Content) content.Flyout {
			cs, _ := ct.(*Surface)
			return open(FlyoutSpec{
				Parent: spec.Parent, Anchor: spec.Anchor, Side: spec.Side, Align: spec.Align, Gap: spec.Gap,
				Material: spec.Material, Radius: spec.Radius, FadeIn: spec.FadeIn,
				Focusable: spec.Focusable, Popover: spec.Popover, Shadow: spec.Shadow,
				MinWidth: spec.MinWidth, MinHeight: spec.MinHeight, MaxWidth: spec.MaxWidth, MaxHeight: spec.MaxHeight,
			}, cs)
		},
	})
}

// AttachFlyoutChild binds a synthetic child flyout connection onto s and returns its lifecycle callbacks.
func (s *Surface) AttachFlyoutChild(env input.Env, fitWidth func() (float64, float64), contentSize func(w, h float64)) (fit func() bool, changed func(), dispatch func(input.SurfaceEvent), detach func()) {
	conn := &content.Conn{Env: env, FitWidth: fitWidth, ContentSize: contentSize}
	s.AttachContent(conn)
	return func() bool {
			if conn.Fit != nil {
				return conn.Fit()
			}
			return false
		}, func() {
			if conn.Changed != nil {
				conn.Changed()
			}
		}, func(ev input.SurfaceEvent) {
			if conn.Event != nil {
				conn.Event(driver.SurfaceEvent(ev))
			}
		}, func() {
			if conn.Detach != nil {
				conn.Detach()
			}
		}
}

// FitWidth returns the min/max DIP width bounds for a FitContent flyout surface.
func (s *Surface) FitWidth() (minW, maxW float64) {
	if s != nil {
		if c := s.connPtr.Load(); c != nil && c.FitWidth != nil {
			return c.FitWidth()
		}
	}
	return 0, 0
}

// HasContentSize reports whether the host window tracks content-fit sizing.
func (s *Surface) HasContentSize() bool {
	c := (*content.Conn)(nil)
	if s != nil {
		c = s.connPtr.Load()
	}
	return c != nil && c.ContentSize != nil
}

// ReportContentSize informs a FitContent host window of its measured content DIP size.
func (s *Surface) ReportContentSize(w, h float64) {
	if s != nil {
		if c := s.connPtr.Load(); c != nil && c.ContentSize != nil {
			c.ContentSize(w, h)
		}
	}
}

// Escape forwards an unhandled Escape key press to the host window (closing flyouts/panels).
func (s *Surface) Escape() bool {
	if s != nil {
		if c := s.connPtr.Load(); c != nil && c.Escape != nil {
			c.Escape()
			return true
		}
	}
	return false
}

// SetFitHook registers the synchronous FitContent callback wired to Conn.Fit.
func (s *Surface) SetFitHook(fn func() bool) {
	if s == nil {
		return
	}
	s.onFitHook = fn
	if c := s.connPtr.Load(); c != nil && c.ContentSize != nil {
		c.Fit = fn
	}
}

// SetChangedHook registers the host invalidation callback wired to Conn.Changed.
func (s *Surface) SetChangedHook(fn func()) {
	if s == nil {
		return
	}
	s.onChangedHook = fn
	if c := s.connPtr.Load(); c != nil {
		c.Changed = fn
	}
}

// SetContentHooks binds L2 content lifecycle callbacks onto L1 Surface without importing internal/*.
func (s *Surface) SetContentHooks(onAttach func(), onEnv func(input.Env, input.EnvMask), onEvent func(input.SurfaceEvent) input.EventOutcome, onDetach func()) {
	s.onAttachHook, s.onEnvHook, s.onEventHook, s.onDetachHook = onAttach, onEnv, onEvent, onDetach
}

// HasConn reports whether this Surface is attached to an OS platform window Conn.
func (s *Surface) HasConn() bool { return s.hasConn.Load() }

// AttachConn wires content.Conn onto this L1 Surface.
func (s *Surface) AttachConn(conn *content.Conn) {
	s.connPtr.Store(conn)
	s.hasConn.Store(conn != nil)
	if conn == nil {
		s.stopSparseWakeTimer()
		return
	}
	s.env = conn.Env
	s.accessActive.Store(conn.Env.AccessibilityOn)
	s.reducedMotion = conn.Env.Preferences.ReduceMotion
	conn.Invalidate = s.wake
}

// MakeContent constructs a sealed etch.Content handle for s via internal/os/host.
func (s *Surface) MakeContent() any {
	if s == nil || host.MakeContent == nil {
		return nil
	}
	return host.MakeContent(s.AttachContent)
}

// AttachContent implements content.Content so *rt.Surface attaches directly to etch.Window.
func (s *Surface) AttachContent(conn *content.Conn) {
	if s == nil || conn == nil {
		return
	}
	s.AttachConn(conn)
	if conn.Surface != nil {
		if w, h, sc := conn.Surface.Size(); w > 0 && h > 0 {
			s.Resize(float32(w), float32(h), float32(sc))
		}
	}
	if s.onEnvHook != nil {
		conn.EnvChanged = s.SetEnv
	}
	if s.onEventHook != nil {
		conn.Event = s.onEventHook
	}
	if s.onFitHook != nil && conn.ContentSize != nil {
		conn.Fit = s.onFitHook
	}
	if s.onChangedHook != nil {
		conn.Changed = s.onChangedHook
	}
	conn.Capture = s.captureContent
	conn.FrameStats = s.FrameStats
	onDetach := s.onDetachHook
	conn.Detach = func() {
		s.stopResidencyTimer()
		s.stopSparseWakeTimer()
		s.resetNativeViewState()
		s.DetachDev()
		if onDetach != nil {
			onDetach()
		}
		s.destroyOwnedRenderer()
		s.AttachConn(nil)
	}
	s.AttachDevControl()
	if s.onAttachHook != nil {
		s.onAttachHook()
	}
	if conn.Surface != nil {
		s.attachDefaultHostRenderer(conn.Surface)
	}
}
