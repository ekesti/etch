package etch

import (
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
)

// Display describes a monitor.
type Display struct {
	ID    int64
	Label string
	// Bounds is the area of the display in screen coordinates.
	Bounds Rectangle
	// WorkArea excludes the menu bar, Dock and taskbars.
	WorkArea Rectangle
	// SafeArea is the unobstructed inset from each edge of the display in DIPs
	// (e.g. top inset for a hardware camera housing / notch). Zero when none.
	SafeArea geom.Insets
	// Cutout is the hardware display cutout (e.g. MacBook notch) in global
	// top-down screen DIP coordinates, matching Bounds and WorkArea. Empty
	// when the display has no cutout.
	Cutout      geom.RectF
	ScaleFactor float64
	Rotation    int
	Internal    bool
	Primary     bool
}

type screenSnapshot struct {
	public []Display
	raw    []driver.Display
}

// ScreenModule queries displays.
type ScreenModule struct {
	displays       atomic.Pointer[screenSnapshot]
	onChanged      listeners[func()]
	cursorMu       sync.Mutex
	cursorWatchers int
	onCursorMoved  listeners[func(Point)]
}

// Screen describes the connected displays.
var Screen = &ScreenModule{}

// snapshot returns an immutable display snapshot, reading from the backend on
// the main thread only when uncached or invalidated by DisplaysChanged.
func (s *ScreenModule) loadSnapshot() *screenSnapshot {
	if ds := s.displays.Load(); ds != nil {
		return ds
	}
	return onMainValue(s.readDisplays)
}

func (s *ScreenModule) snapshot() []Display {
	if ds := s.loadSnapshot(); ds != nil {
		return ds.public
	}
	return nil
}

func (s *ScreenModule) rawSnapshot() []driver.Display {
	if ds := s.loadSnapshot(); ds != nil {
		return ds.raw
	}
	return nil
}

func (s *ScreenModule) readDisplays() *screenSnapshot {
	if ds := s.displays.Load(); ds != nil {
		return ds
	}
	raw := backend().Screen().Displays()
	out := make([]Display, len(raw))
	for i, d := range raw {
		out[i] = Display{
			ID:          d.ID,
			Label:       d.Label,
			Bounds:      Rectangle(d.Bounds),
			WorkArea:    Rectangle(d.WorkArea),
			SafeArea:    d.SafeArea,
			Cutout:      d.Cutout,
			ScaleFactor: d.ScaleFactor,
			Rotation:    d.Rotation,
			Internal:    d.Internal,
			Primary:     d.Primary,
		}
	}
	snap := &screenSnapshot{public: out, raw: raw}
	s.displays.Store(snap)
	return snap
}

// Displays returns all displays; the primary one comes first.
func (s *ScreenModule) Displays() []Display {
	needsApp("Screen.Displays")
	return slices.Clone(s.snapshot())
}

// PrimaryDisplay returns the display with the menu bar or taskbar.
func (s *ScreenModule) PrimaryDisplay() Display {
	needsApp("Screen.PrimaryDisplay")
	ds := s.snapshot()
	for _, d := range ds {
		if d.Primary {
			return d
		}
	}
	if len(ds) > 0 {
		return ds[0]
	}
	return Display{}
}

// CursorScreenPoint returns the mouse position in screen coordinates.
func (s *ScreenModule) CursorScreenPoint() Point {
	needsApp("Screen.CursorScreenPoint")
	return onMainValue(func() Point { return Point(backend().Screen().CursorPoint()) })
}

// DisplayNearestPoint returns the display closest to p.
func (s *ScreenModule) DisplayNearestPoint(p Point) Display {
	needsApp("Screen.DisplayNearestPoint")
	best, bestDist := Display{}, math.Inf(1)
	for _, d := range s.snapshot() {
		b := d.Bounds
		dx := math.Max(math.Max(float64(b.X-p.X), 0), float64(p.X-(b.X+b.Width)))
		dy := math.Max(math.Max(float64(b.Y-p.Y), 0), float64(p.Y-(b.Y+b.Height)))
		if dist := dx*dx + dy*dy; dist < bestDist {
			best, bestDist = d, dist
		}
	}
	return best
}

// DisplayMatching returns the display that overlaps r the most.
func (s *ScreenModule) DisplayMatching(r Rectangle) Display {
	needsApp("Screen.DisplayMatching")
	best, bestArea := Display{}, -1
	for _, d := range s.snapshot() {
		b := d.Bounds
		w := min(b.X+b.Width, r.X+r.Width) - max(b.X, r.X)
		h := min(b.Y+b.Height, r.Y+r.Height) - max(b.Y, r.Y)
		area := max(w, 0) * max(h, 0)
		if area > bestArea {
			best, bestArea = d, area
		}
	}
	return best
}

// OnDisplaysChanged is called when displays are added, removed or change
// resolution.
func (s *ScreenModule) OnDisplaysChanged(fn func()) (off func()) { return s.onChanged.add(fn, false) }

// OnCursorMoved calls fn on the main thread whenever the pointer moves
// anywhere on screen, including over other applications and during drags.
// Because global pointer observation wakes the application on every pointer
// movement across the desktop, the OS monitor is installed only while at least
// one listener is active and removed once the last off is called.
//
// Returns ErrUnsupported where the platform forbids global pointer observation
// (Wayland).
func (s *ScreenModule) OnCursorMoved(fn func(Point)) (off func(), err error) {
	needsApp("Screen.OnCursorMoved")
	if fn == nil {
		return func() {}, nil
	}
	s.cursorMu.Lock()
	if s.cursorWatchers == 0 {
		var startErr error
		onMain(func() {
			cm, ok := backend().Screen().(driver.CursorMonitorScreen)
			if !ok {
				startErr = ErrUnsupported
				return
			}
			startErr = cm.StartCursorMonitor(s.cursorMoved)
		})
		if startErr != nil {
			s.cursorMu.Unlock()
			return nil, startErr
		}
	}
	remove := s.onCursorMoved.add(fn, false)
	s.cursorWatchers++
	s.cursorMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			remove()
			s.cursorMu.Lock()
			s.cursorWatchers--
			stop := s.cursorWatchers == 0
			s.cursorMu.Unlock()
			if stop {
				onMain(func() {
					if cm, ok := backend().Screen().(driver.CursorMonitorScreen); ok {
						cm.StopCursorMonitor()
					}
				})
			}
		})
	}, nil
}

func (s *ScreenModule) cursorMoved(p driver.Point) {
	fire1(&s.onCursorMoved, Point(p))
}

func (s *ScreenModule) changed() {
	s.displays.Store(nil)
	fire(&s.onChanged)
}
