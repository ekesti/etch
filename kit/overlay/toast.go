package overlay

import (
	"sync"
	"time"

	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// ToastSeverity classifies a notification's semantic urgency and ARIA live role.
type ToastSeverity uint8

const (
	ToastInfo ToastSeverity = iota
	ToastSuccess
	ToastWarning
	ToastError
)

// ToastPosition selects which viewport corner or edge Toaster docks to.
type ToastPosition uint8

const (
	ToastBottomRight ToastPosition = iota
	ToastBottomLeft
	ToastTopRight
	ToastTopLeft
	ToastTopCenter
	ToastBottomCenter
)

// ToastSpec configures a single toast notification pushed into ToastStore.
type ToastSpec struct {
	Title          string
	Description    string
	Severity       ToastSeverity
	Duration       time.Duration // Default 4s; <0 for persistent toast.
	Data           any
	NonDismissible bool
	OnDismiss      func()
}

// ToastItem represents an active toast entry tracked by ToastStore.
type ToastItem struct {
	ID      uint64
	Spec    ToastSpec
	Elapsed time.Duration
	Paused  bool
	gen     uint64
}

// ToastStore is a reactive, thread-safe queue of toast notifications.
type ToastStore struct {
	mu      sync.Mutex
	items   []ToastItem
	nextID  uint64
	nextGen uint64
	ver     ui.State[uint64]
}

// NewToastStore allocates an empty reactive ToastStore.
func NewToastStore() *ToastStore {
	return &ToastStore{}
}

// UseToastStore creates and retains an empty reactive ToastStore for the
// lifetime of c's current scope.
func UseToastStore(c *ui.Ctx) *ToastStore {
	return ui.Use[ToastStore](c)
}

func (s *ToastStore) bumpLocked() {
	v := s.ver.Peek() + 1
	s.ver.Set(v)
}

// Push appends a toast to the store (defaulting Duration == 0 to 4s) and returns its ID.
func (s *ToastStore) Push(spec ToastSpec) uint64 {
	if s == nil {
		return 0
	}
	if spec.Duration == 0 {
		spec.Duration = 4 * time.Second
	}
	s.mu.Lock()
	s.nextID++
	s.nextGen++
	id := s.nextID
	s.items = append(s.items, ToastItem{
		ID:   id,
		Spec: spec,
		gen:  s.nextGen,
	})
	s.bumpLocked()
	s.mu.Unlock()
	return id
}

// Update replaces the spec of active toast id (defaulting Duration == 0 to 4s)
// and restarts its countdown, e.g. to turn a "Saving…" toast into "Saved".
// The Toaster re-announces the toast when its title/description changed.
// It reports whether id was active.
func (s *ToastStore) Update(id uint64, spec ToastSpec) bool {
	if s == nil || id == 0 {
		return false
	}
	if spec.Duration == 0 {
		spec.Duration = 4 * time.Second
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			s.nextGen++
			s.items[i].Spec = spec
			s.items[i].Elapsed = 0
			s.items[i].gen = s.nextGen
			s.bumpLocked()
			return true
		}
	}
	return false
}

// Dismiss removes toast id if present and invokes its OnDismiss callback.
func (s *ToastStore) Dismiss(id uint64) {
	if s == nil || id == 0 {
		return
	}
	var cb func()
	s.mu.Lock()
	for i := range s.items {
		if s.items[i].ID == id {
			cb = s.items[i].Spec.OnDismiss
			s.items = append(s.items[:i], s.items[i+1:]...)
			s.bumpLocked()
			break
		}
	}
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
}

// DismissAll removes all active toasts and invokes their OnDismiss callbacks.
func (s *ToastStore) DismissAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if len(s.items) == 0 {
		s.mu.Unlock()
		return
	}
	removed := make([]ToastItem, len(s.items))
	copy(removed, s.items)
	s.items = s.items[:0]
	s.bumpLocked()
	s.mu.Unlock()
	for i := range removed {
		if removed[i].Spec.OnDismiss != nil {
			removed[i].Spec.OnDismiss()
		}
	}
}

// Pause updates the paused state of toast id.
func (s *ToastStore) Pause(id uint64, paused bool) {
	if s == nil || id == 0 {
		return
	}
	s.mu.Lock()
	changed := false
	for i := range s.items {
		if s.items[i].ID == id {
			if s.items[i].Paused != paused {
				s.items[i].Paused = paused
				changed = true
			}
			break
		}
	}
	if changed {
		s.bumpLocked()
	}
	s.mu.Unlock()
}

// Step advances elapsed timers on all non-paused timed toasts by dt and
// dismisses any whose Elapsed reaches Spec.Duration.
func (s *ToastStore) Step(dt time.Duration) {
	s.stepTracked(dt, 0, nil)
}

func (s *ToastStore) stepTracked(dt time.Duration, maxVisible int, tracked map[uint64]uint64) {
	if s == nil || dt <= 0 {
		return
	}
	var expired []func()
	s.mu.Lock()
	if len(s.items) > 0 {
		limit := len(s.items)
		if maxVisible > 0 && maxVisible < limit {
			limit = maxVisible
		}
		kept := s.items[:0]
		for i := range s.items {
			it := s.items[i]
			eligible := i < limit && !it.Paused && it.Spec.Duration > 0
			if eligible && tracked != nil {
				gen, ok := tracked[it.ID]
				eligible = ok && gen == it.gen
			}
			if eligible {
				it.Elapsed += dt
				if it.Elapsed >= it.Spec.Duration {
					if it.Spec.OnDismiss != nil {
						expired = append(expired, it.Spec.OnDismiss)
					}
					continue
				}
			}
			kept = append(kept, it)
		}
		if len(kept) != len(s.items) {
			clear(s.items[len(kept):])
			s.items = kept
			s.bumpLocked()
		} else {
			s.items = kept
		}
	}
	s.mu.Unlock()
	for _, cb := range expired {
		cb()
	}
}

// Len returns the number of currently active toasts.
func (s *ToastStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	n := len(s.items)
	s.mu.Unlock()
	return n
}

// Items returns a snapshot copy of currently active toasts (subscribing c when non-nil).
func (s *ToastStore) Items(c *ui.Ctx) []ToastItem {
	if s == nil {
		return nil
	}
	if c != nil {
		_ = s.ver.Get(c)
	}
	s.mu.Lock()
	out := make([]ToastItem, len(s.items))
	copy(out, s.items)
	s.mu.Unlock()
	return out
}

// ToasterOpts configures the headless Toaster portal viewport and behavior.
// TestID is applied to the toast stack container (a RoleGroup node labeled
// Label, default "Notifications").
type ToasterOpts struct {
	MaxVisible     int
	ZOrder         int32
	NoModalExempt  bool // by default toasts stay visible/interactive/AT-exposed over modal dialogs
	NoPauseOnHover bool
	NoPauseOnFocus bool
	Position       ToastPosition
	Margin         ui.Edge
	Gap            float32
	Label          string
	TestID         string
	Transition     ui.TransitionSpec
}

// ToastParts is passed to Toaster's renderToast for each toast: the pre-wired
// focusable Handle (live-region role, hover/focus pause, Escape dismissal), the
// toast Item, its transition State, and a Dismiss callback (no-op for
// NonDismissible toasts).
type ToastParts struct {
	Handle  ui.Node
	Item    ToastItem
	State   OverlayState
	Dismiss func()
}

type toastRenderEntry struct {
	item        ToastItem
	ref         ui.Ref
	shown       bool
	seenInBuild bool
	hoverPaused bool
	focusPaused bool
}

type toasterSlot struct {
	entries     []*toastRenderEntry
	announced   map[uint64]string
	tracked     map[uint64]uint64
	pruneTick   ui.State[int]
	lastClock   time.Duration
	wasRunning  bool
	deadline    time.Duration
	hasDeadline bool
}

// Toaster renders active toasts from store inside a pass-through portal corner,
// scheduling a single deadline c.WakeAfter per earliest active countdown (zero 60Hz
// polling wakeups), pausing on hover/focus, and wrapping each toast in Presence.
func Toaster(
	c *ui.Ctx,
	store *ToastStore,
	renderToast func(c *ui.Ctx, p ToastParts),
	opts ...ToasterOpts,
) {
	if store == nil {
		return
	}
	var o ToasterOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	maxVis := o.MaxVisible
	if maxVis <= 0 {
		maxVis = 5
	}
	pauseHover := !o.NoPauseOnHover
	pauseFocus := !o.NoPauseOnFocus
	margin := o.Margin
	if margin == (ui.Edge{}) {
		margin = ui.EdgeAll(16)
	}
	gap := o.Gap
	if gap == 0 {
		gap = 8
	}

	ui.Scope(c, func(c *ui.Ctx) {
		slot := ui.Use(c, func(s *toasterSlot) {
			s.announced = make(map[uint64]string, 8)
			s.tracked = make(map[uint64]uint64, 8)
		})
		_ = slot.pruneTick.Get(c)

		flushElapsed := func() {
			cur := c.Now()
			slot.hasDeadline = false
			if slot.wasRunning && cur > slot.lastClock {
				dt := cur - slot.lastClock
				slot.lastClock = cur
				store.stepTracked(dt, maxVis, slot.tracked)
			} else {
				slot.lastClock = cur
			}
		}

		now := c.Now()
		if slot.wasRunning && now > slot.lastClock {
			flushElapsed()
		}

		active := store.Items(c)
		if len(active) > maxVis {
			active = active[:maxVis]
		}

		// Reconcile active items with exiting presence entries.
		activeMap := make(map[uint64]ToastItem, len(active))
		for _, it := range active {
			activeMap[it.ID] = it
		}
		for i := range slot.entries {
			id := slot.entries[i].item.ID
			if cur, ok := activeMap[id]; ok {
				slot.entries[i].item = cur
				slot.entries[i].shown = true
				delete(activeMap, id)
			} else {
				slot.entries[i].shown = false
			}
			slot.entries[i].seenInBuild = false
		}
		for _, it := range active {
			if _, remaining := activeMap[it.ID]; remaining {
				slot.entries = append(slot.entries, &toastRenderEntry{
					item:  it,
					shown: true,
				})
			}
		}

		clear(slot.tracked)
		hasRunningTimer := false
		var minRem time.Duration
		for _, it := range active {
			if !it.Paused && it.Spec.Duration > 0 {
				slot.tracked[it.ID] = it.gen
				rem := it.Spec.Duration - it.Elapsed
				if rem < time.Millisecond {
					rem = time.Millisecond
				}
				if !hasRunningTimer || rem < minRem {
					minRem = rem
					hasRunningTimer = true
				}
			}
		}
		slot.lastClock = now
		slot.wasRunning = hasRunningTimer
		if hasRunningTimer {
			slot.deadline = now + minRem
			slot.hasDeadline = true
			c.WakeAfter(minRem)
		} else {
			slot.hasDeadline = false
		}

		if len(slot.entries) == 0 {
			clear(slot.announced)
			return
		}

		modalExempt := !o.NoModalExempt
		zOrder := o.ZOrder
		if modalExempt && zOrder == 0 {
			zOrder = 10000
		}
		p := ui.Box(c).Portal(ui.PortalOpts{
			ZOrder:      zOrder,
			ModalExempt: modalExempt,
		}).PassThrough()

		switch o.Position {
		case ToastBottomLeft:
			p = p.InsetBottom(margin.Bottom).InsetLeft(margin.Left)
		case ToastTopRight:
			p = p.InsetTop(margin.Top).InsetRight(margin.Right)
		case ToastTopLeft:
			p = p.InsetTop(margin.Top).InsetLeft(margin.Left)
		case ToastTopCenter:
			p = p.InsetTop(margin.Top).InsetLeft(margin.Left).InsetRight(margin.Right).Align(ui.AlignCenter, ui.AlignStart)
		case ToastBottomCenter:
			p = p.InsetBottom(margin.Bottom).InsetLeft(margin.Left).InsetRight(margin.Right).Align(ui.AlignCenter, ui.AlignEnd)
		default: // ToastBottomRight
			p = p.InsetBottom(margin.Bottom).InsetRight(margin.Right)
		}

		label := o.Label
		if label == "" {
			label = "Notifications"
		}
		p.Body(func() {
			ui.Col(c).Size(ui.Hug, ui.Hug).Gap(gap).Access(ui.Access{Role: input.RoleGroup, Label: label, TestID: o.TestID}).Body(func() {
				for i := range slot.entries {
					ent := slot.entries[i]
					id := ent.item.ID
					it := ent.item
					shown := ent.shown
					dismissible := !it.Spec.NonDismissible

					ui.Key(c, id, func() {
						ent.seenInBuild = runOverlayTransition(c, shown, o.Transition, func(c *ui.Ctx, st OverlayState) {
							role := input.RoleStatus
							if it.Spec.Severity == ToastError || it.Spec.Severity == ToastWarning {
								role = input.RoleAlert
							}
							if shown {
								if msg := toastAnnouncementText(it.Spec); slot.announced[id] != msg {
									slot.announced[id] = msg
									if role == input.RoleAlert {
										c.Alert(msg)
									} else {
										c.Announce(msg)
									}
								}
							}

							syncPause := func() {
								flushElapsed()
								store.Pause(id, ent.hoverPaused || ent.focusPaused)
							}
							dismiss := func() {
								if dismissible {
									store.Dismiss(id)
								}
							}
							var actions input.AccessActions
							if dismissible {
								actions = input.ActionCollapse
							}
							h := ui.Box(c).
								Ref(&ent.ref).
								Focusable().
								Input(ui.Input{
									OnPointerHover: func(entered bool, _ *ui.InputEvent) {
										if pauseHover {
											ent.hoverPaused = entered
											syncPause()
										}
									},
								}).
								OnKeyDown(func(ev *ui.InputEvent) {
									if dismissible && ev.Key == input.KeyEscape {
										dismiss()
										ev.StopPropagation()
									}
								}).
								Access(ui.Access{
									Role:        role,
									Label:       it.Spec.Title,
									Description: it.Spec.Description,
									States:      input.AccessFocusable,
									Actions:     actions,
									OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
										if dismissible && kind == input.AccessCollapse {
											dismiss()
											return true
										}
										return false
									},
								})

							if renderToast != nil {
								renderToast(c, ToastParts{Handle: h, Item: it, State: st, Dismiss: dismiss})
							}
							if pauseFocus {
								if shown {
									ui.Scope(c, func(fc *ui.Ctx) {
										nowFocused := ent.ref.FocusWithin(fc)
										if nowFocused != ent.focusPaused {
											ent.focusPaused = nowFocused
											syncPause()
										}
									})
								} else if ent.focusPaused {
									ent.focusPaused = false
								}
							}
						})
					})
				}
			})
		})

		// Prune entries whose Presence exit finished unmounting.
		kept := slot.entries[:0]
		for i := range slot.entries {
			ent := slot.entries[i]
			if ent.shown || ent.seenInBuild {
				kept = append(kept, ent)
			} else {
				delete(slot.announced, ent.item.ID)
			}
		}
		if len(kept) < len(slot.entries) {
			clear(slot.entries[len(kept):])
			slot.entries = kept
			if len(slot.entries) == 0 {
				slot.pruneTick.Set(slot.pruneTick.Peek() + 1)
			}
		}
	})
}

func toastAnnouncementText(spec ToastSpec) string {
	if spec.Title != "" && spec.Description != "" {
		return spec.Title + ": " + spec.Description
	}
	if spec.Title != "" {
		return spec.Title
	}
	return spec.Description
}
