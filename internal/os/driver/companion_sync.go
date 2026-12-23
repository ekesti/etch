package driver

import "sync"

// SupportsAttachedPanel reports whether b supports non-activating external
// companion panels mounted outside a parent window's frame.
func SupportsAttachedPanel(b Backend) bool {
	if b == nil {
		return false
	}
	ap, ok := b.(AttachedPanelBackend)
	return ok && ap.SupportsAttachedPanel()
}

// CompanionTracker keeps an external companion Window positioned flush against
// an outer boundary of its parent Window within the parent's display work area.
type CompanionTracker struct {
	mu              sync.Mutex
	b               Backend
	parent          Window
	companion       Window
	edge            CompanionEdge
	activeEdge      CompanionEdge
	size            Size
	gap             int
	bounds          Rect
	hasSyncedBounds bool
	syncing         bool
	inFullScreen    bool
	hiddenByFS      bool
}

// NewCompanionTracker creates a tracker for parent and companion and computes the
// initial companion placement when both windows are non-nil. Negative gap
// values default to DefaultCompanionGap (2 DIPs), while 0 or positive values
// are preserved verbatim.
func NewCompanionTracker(b Backend, parent, companion Window, edge CompanionEdge, size Size, gap int) *CompanionTracker {
	if gap < 0 {
		gap = DefaultCompanionGap
	}
	t := &CompanionTracker{
		b:          b,
		parent:     parent,
		companion:  companion,
		edge:       edge,
		activeEdge: edge,
		size:       size,
		gap:        gap,
	}
	if parent != nil && companion != nil {
		t.Sync()
	}
	return t
}

// AdoptCurrentSize inspects companion's current OS bounds and, when the user
// manually resized width or height away from the tracker's last placed bounds,
// persists those custom dimensions so subsequent parent drags preserve them.
func (t *CompanionTracker) AdoptCurrentSize() (Size, bool) {
	if t == nil {
		return Size{}, false
	}
	t.mu.Lock()
	if t.inFullScreen || t.syncing || t.companion == nil || !t.hasSyncedBounds {
		sz := t.size
		t.mu.Unlock()
		return sz, false
	}
	companion := t.companion
	t.mu.Unlock()

	if isWindowClosed(companion) {
		return Size{}, false
	}
	curBounds := companion.Bounds()
	if curBounds.Width <= 0 || curBounds.Height <= 0 {
		return Size{}, false
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasSyncedBounds || t.syncing {
		return t.size, false
	}
	changed := false
	if curBounds.Width != t.bounds.Width {
		t.size.Width = curBounds.Width
		t.bounds.Width = curBounds.Width
		changed = true
	}
	if curBounds.Height != t.bounds.Height {
		t.size.Height = curBounds.Height
		t.bounds.Height = curBounds.Height
		changed = true
	}
	return t.size, changed
}

// Sync recomputes companion bounds via PlaceCompanion against the parent's
// display work area and applies them via SetBounds without stealing focus.
func (t *CompanionTracker) Sync() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.inFullScreen || t.parent == nil || t.companion == nil || t.syncing {
		t.mu.Unlock()
		return
	}
	b := t.b
	parent := t.parent
	companion := t.companion
	hasSynced := t.hasSyncedBounds
	prevBounds := t.bounds
	edge := t.edge
	size := t.size
	gap := t.gap
	t.mu.Unlock()

	if isWindowClosed(parent) || isWindowClosed(companion) {
		return
	}

	curBounds := companion.Bounds()
	if hasSynced && curBounds.Width > 0 && curBounds.Height > 0 {
		adopted := false
		if curBounds.Width != prevBounds.Width {
			size.Width = curBounds.Width
			adopted = true
		}
		if curBounds.Height != prevBounds.Height {
			size.Height = curBounds.Height
			adopted = true
		}
		if adopted {
			t.mu.Lock()
			t.size = size
			t.mu.Unlock()
		}
	}

	parentBounds := parent.Bounds()
	workArea := workAreaForParent(b, parentBounds)
	r, actualEdge := PlaceCompanion(parentBounds, edge, size, gap, workArea)

	t.mu.Lock()
	t.bounds = r
	t.activeEdge = actualEdge
	t.hasSyncedBounds = true
	needSet := curBounds != r
	if needSet {
		t.syncing = true
	}
	t.mu.Unlock()

	if needSet {
		defer func() {
			t.mu.Lock()
			t.syncing = false
			t.mu.Unlock()
		}()
		companion.SetBounds(r)
	}
}

// SetEdge sets the preferred companion edge and re-syncs bounds.
func (t *CompanionTracker) SetEdge(edge CompanionEdge) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.edge = edge
	t.hasSyncedBounds = false
	inFS := t.inFullScreen
	t.mu.Unlock()
	if !inFS {
		t.Sync()
	}
}

// SetSize sets the requested companion size and re-syncs bounds.
func (t *CompanionTracker) SetSize(size Size) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.size = size
	t.hasSyncedBounds = false
	inFS := t.inFullScreen
	t.mu.Unlock()
	if !inFS {
		t.Sync()
	}
}

// ActiveEdge returns the effective edge computed by the most recent Sync.
func (t *CompanionTracker) ActiveEdge() CompanionEdge {
	if t == nil {
		return CompanionRight
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.activeEdge
}

// Bounds returns the companion bounds computed by the most recent Sync.
func (t *CompanionTracker) Bounds() Rect {
	if t == nil {
		return Rect{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bounds
}

// OnParentFullScreen transitions companion presentation when the parent enters
// or exits Full Screen. When inFS is true it hides the external companion and
// returns true to signal in-window fallback; when false it restores visibility
// via ShowInactive (unless closed or previously hidden), re-syncs, and returns false.
func (t *CompanionTracker) OnParentFullScreen(inFS bool) (fallbackInWindow bool) {
	if t == nil {
		return inFS
	}
	if inFS {
		t.mu.Lock()
		companion := t.companion
		wasFS := t.inFullScreen
		t.inFullScreen = true
		t.mu.Unlock()

		if companion != nil && !isWindowClosed(companion) {
			if !wasFS {
				visible := companion.IsVisible()
				t.mu.Lock()
				if t.inFullScreen && t.companion == companion {
					t.hiddenByFS = visible
				}
				t.mu.Unlock()
			}
			companion.Hide()
		}
		return true
	}

	t.mu.Lock()
	companion := t.companion
	shouldShow := t.hiddenByFS
	t.inFullScreen = false
	t.hiddenByFS = false
	t.mu.Unlock()

	if companion != nil && !isWindowClosed(companion) {
		if shouldShow {
			companion.ShowInactive()
		}
		t.Sync()
	}
	return false
}

// BeginTextFocus preserves the parent window's active appearance while the
// companion temporarily holds key focus for text input.
func (t *CompanionTracker) BeginTextFocus() {
	if t == nil {
		return
	}
	t.mu.Lock()
	parent := t.parent
	t.mu.Unlock()
	if parent != nil && !isWindowClosed(parent) {
		parent.SetActiveAppearance(true)
	}
}

// EndTextFocus returns key focus to the parent window and restores its normal
// active appearance tracking when temporary companion text focus ends.
func (t *CompanionTracker) EndTextFocus() {
	if t == nil {
		return
	}
	t.mu.Lock()
	parent := t.parent
	t.mu.Unlock()
	if parent != nil && !isWindowClosed(parent) {
		parent.Focus()
		parent.SetActiveAppearance(false)
	}
}

func workAreaForParent(b Backend, parentBounds Rect) Rect {
	if b == nil {
		return Rect{}
	}
	scr := b.Screen()
	if scr == nil {
		return Rect{}
	}
	displays := scr.Displays()
	if len(displays) == 0 {
		return Rect{}
	}
	workArea := WorkAreaFor(parentBounds, displays)
	if workArea.Width <= 0 || workArea.Height <= 0 {
		workArea = PrimaryWorkArea(displays)
	}
	return workArea
}

func isWindowClosed(w Window) bool {
	if w == nil {
		return true
	}
	if c, ok := w.(interface{ IsClosed() bool }); ok {
		return c.IsClosed()
	}
	return false
}
