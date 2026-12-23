package nav

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// SegmentedOpts configures a headless WAI-ARIA Segmented control with a
// spring-animated selection indicator.
type SegmentedOpts[T any] struct {
	Orientation  focus.Orientation
	NoLoop       bool
	Dir          ui.Dir
	Disabled     bool
	ItemDisabled func(T) bool
	ItemLabel    func(T) string
	ItemTestID   func(T) string
	// ItemKey returns a stable identity for item. Required when T is not
	// comparable; when set it is used instead of == for all item matching.
	ItemKey     func(T) string
	Label       string
	Description string
	TestID      string
	DescribedBy []*ui.Ref
	Spring      ui.SpringSpec
	OnChange    func(T)
}

// SegmentedItemState describes the live per-item state passed to the item
// render callback inside SegmentedParts[T].RenderItems.
type SegmentedItemState struct {
	Selected     bool
	Focused      bool
	FocusVisible bool
	Disabled     bool
	Index        int
	Count        int
}

// SegmentedParts exposes the pre-wired Root, the spring-animated indicator
// coordinates, the active value, and lazy slot builders: Indicator builds the
// floating indicator Box only when called, and RenderItems emits the items.
// Call p.Indicator() before p.RenderItems(...) to paint it beneath the items.
type SegmentedParts[T any] struct {
	Root         ui.Node
	IndicatorX   float32
	IndicatorY   float32
	IndicatorW   float32
	IndicatorH   float32
	HasIndicator bool
	Active       T

	ctrl *segmentedCtrl[T]
}

type segmentedRect struct {
	x, y, w, h float32
}

type segmentedCtrl[T any] struct {
	comparable    bool
	roving        *focus.RovingController
	focusedIdx    ui.State[int]
	fallbackState ui.State[T]
	layoutGen     ui.State[uint64]
	rootBounds    geom.RectF
	hasRootBounds bool
	itemBounds    []geom.RectF
	hasItemBounds []bool
	curActiveIdx  int
	measured      segmentedRect
	hasMeasured   bool
	indInit       bool
	prevActive    T
	hasPrevActive bool

	// Latest-frame inputs, read by SegmentedParts slot methods during the build
	// and by item event handlers between frames.
	c          *ui.Ctx
	items      []T
	opts       SegmentedOpts[T]
	eq         itemEq[T]
	active     *ui.State[T]
	focusedVal int
	hasTarget  bool
	targetW    float32
	targetH    float32
	indX       ui.Channel
	indY       ui.Channel
	indW       ui.Channel
	indH       ui.Channel
	ind        ui.Node
	indBuilt   bool
}

func (c *segmentedCtrl[T]) itemDisabled(i int) bool {
	if i < 0 || i >= len(c.items) {
		return true
	}
	return c.opts.Disabled || (c.opts.ItemDisabled != nil && c.opts.ItemDisabled(c.items[i]))
}

func (c *segmentedCtrl[T]) selectIndex(idx int) {
	if c.itemDisabled(idx) {
		return
	}
	next := c.items[idx]
	changed := !c.eq.equal(next, c.active.Peek())
	c.active.Set(next)
	c.roving.SetActive(idx)
	if changed && c.opts.OnChange != nil {
		c.opts.OnChange(next)
	}
}

func (c *segmentedCtrl[T]) ensureItemCap(n int) {
	if cap(c.itemBounds) < n {
		nb := make([]geom.RectF, n)
		nh := make([]bool, n)
		copy(nb, c.itemBounds)
		copy(nh, c.hasItemBounds)
		c.itemBounds = nb
		c.hasItemBounds = nh
		return
	}
	prev := len(c.itemBounds)
	c.itemBounds = c.itemBounds[:n]
	c.hasItemBounds = c.hasItemBounds[:n]
	for i := prev; i < n; i++ {
		c.itemBounds[i] = geom.RectF{}
		c.hasItemBounds[i] = false
	}
}

func (c *segmentedCtrl[T]) activeIndicatorRect(idx int) (segmentedRect, bool) {
	if !c.hasRootBounds || idx < 0 || idx >= len(c.itemBounds) || !c.hasItemBounds[idx] {
		return segmentedRect{}, false
	}
	ib := c.itemBounds[idx]
	rb := c.rootBounds
	return segmentedRect{
		x: float32(ib.X - rb.X),
		y: float32(ib.Y - rb.Y),
		w: float32(ib.W),
		h: float32(ib.H),
	}, true
}

func (c *segmentedCtrl[T]) syncTarget() {
	rect, ok := c.activeIndicatorRect(c.curActiveIdx)
	if !ok {
		return
	}
	if !c.hasMeasured || c.measured != rect {
		c.measured = rect
		c.hasMeasured = true
		c.layoutGen.Set(c.layoutGen.Peek() + 1)
	}
}

// Segmented builds a headless WAI-ARIA segmented control (RoleRadioGroup root,
// RoleRadio item handles with AccessChecked and AccessSegment, roving keyboard
// navigation, and a spring-animated floating indicator built lazily via
// SegmentedParts.Indicator) inside an isolated ui.Scope. Non-comparable T
// requires SegmentedOpts.ItemKey.
func Segmented[T any](
	c *ui.Ctx,
	active *ui.State[T],
	items []T,
	render func(c *ui.Ctx, parts SegmentedParts[T]),
	opts ...SegmentedOpts[T],
) ui.Node {
	var o SegmentedOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}

	dipSpring := o.Spring.ForDIP()
	loop := !o.NoLoop
	isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
	rovingOpts := focus.RovingOpts{
		Orientation: o.Orientation,
		Loop:        loop,
		RTL:         isRTL,
	}

	var root ui.Node
	ui.Scope(c, func(c *ui.Ctx) {
		ctrl := ui.Use(c, func(ctrl *segmentedCtrl[T]) {
			eq := itemEq[T]{key: o.ItemKey, comparable: itemComparable[T]()}
			eq.check("Segmented", "SegmentedOpts")
			if len(items) > 0 {
				ctrl.fallbackState.Set(items[0])
			}
			initIdx := 0
			if active != nil {
				if idx := eq.indexOf(items, active.Peek()); idx >= 0 {
					initIdx = idx
				}
			}
			ctrl.comparable = eq.comparable
			ctrl.roving = focus.NewRovingController(rovingOpts, initIdx)
			ctrl.focusedIdx.Set(-1)
			ctrl.curActiveIdx = -1
		})
		eq := itemEq[T]{key: o.ItemKey, comparable: ctrl.comparable}
		eq.check("Segmented", "SegmentedOpts")
		ctrl.roving.SetOpts(rovingOpts)
		ctrl.ensureItemCap(len(items))

		activeState := active
		if activeState == nil {
			activeState = &ctrl.fallbackState
		}
		activeVal := activeState.Get(c)
		_ = ctrl.layoutGen.Get(c)
		focusedIdx := ctrl.focusedIdx.Get(c)

		activeIdx := eq.indexOf(items, activeVal)
		ctrl.curActiveIdx = activeIdx

		ctrl.c = c
		ctrl.items = items
		ctrl.opts = o
		ctrl.eq = eq
		ctrl.active = activeState
		ctrl.focusedVal = focusedIdx
		ctrl.ind = ui.Node{}
		ctrl.indBuilt = false

		if !ctrl.hasPrevActive || !eq.equal(ctrl.prevActive, activeVal) {
			ctrl.prevActive = activeVal
			ctrl.hasPrevActive = true
			if activeIdx >= 0 && !ctrl.itemDisabled(activeIdx) {
				ctrl.roving.SetActive(activeIdx)
			}
		}

		var targetRect segmentedRect
		hasTarget := false
		if activeIdx >= 0 {
			if r, ok := ctrl.activeIndicatorRect(activeIdx); ok {
				targetRect = r
				hasTarget = true
			} else if ctrl.hasMeasured {
				targetRect = ctrl.measured
				hasTarget = true
			}
		}

		var targetX, targetY, targetW, targetH float32
		snap := true
		if hasTarget {
			targetX, targetY, targetW, targetH = targetRect.x, targetRect.y, targetRect.w, targetRect.h
			snap = !ctrl.indInit
			ctrl.measured = targetRect
			ctrl.hasMeasured = true
			ctrl.indInit = true
		} else {
			ctrl.indInit = false
			ctrl.hasMeasured = false
		}

		sp := dipSpring
		if snap {
			sp.Instant = true
		}
		var indXCh, indYCh, indWCh, indHCh ui.Channel
		if hasTarget {
			indXCh = ui.Spring(c, targetX, sp)
			indYCh = ui.Spring(c, targetY, sp)
			indWCh = ui.Spring(c, targetW, sp)
			indHCh = ui.Spring(c, targetH, sp)
		}
		ctrl.hasTarget = hasTarget
		ctrl.targetW, ctrl.targetH = targetW, targetH
		ctrl.indX, ctrl.indY, ctrl.indW, ctrl.indH = indXCh, indYCh, indWCh, indHCh

		if o.Orientation == focus.Vertical {
			root = ui.Col(c)
		} else {
			root = ui.Row(c)
		}

		var groupStates input.AccessStates
		switch o.Orientation {
		case focus.Vertical:
			groupStates |= input.AccessVertical
		case focus.Horizontal:
			groupStates |= input.AccessHorizontal
		default:
			groupStates |= input.AccessHorizontal | input.AccessVertical
		}
		if o.Disabled {
			groupStates |= input.AccessDisabled
		}

		if o.Dir != ui.DirAuto {
			root = root.Dir(o.Dir)
		}
		if o.Disabled {
			root = root.Disabled(true)
		}
		root = root.
			Access(ui.Access{
				Role:        input.RoleRadioGroup,
				Label:       o.Label,
				Description: o.Description,
				TestID:      o.TestID,
				DescribedBy: o.DescribedBy,
				States:      groupStates,
			}).
			OnLayout(func(bounds, _ geom.RectF) {
				ctrl.rootBounds = bounds
				ctrl.hasRootBounds = true
				ctrl.syncTarget()
			})

		root.Body(func() {
			roving := ctrl.roving
			roving.Begin(len(items))
			for i := range items {
				roving.Register(i, nil, ctrl.itemDisabled(i))
			}

			parts := SegmentedParts[T]{
				Root:         root,
				IndicatorX:   indXCh.Value(),
				IndicatorY:   indYCh.Value(),
				IndicatorW:   indWCh.Value(),
				IndicatorH:   indHCh.Value(),
				HasIndicator: hasTarget,
				Active:       activeVal,
				ctrl:         ctrl,
			}
			if render != nil {
				render(c, parts)
			} else {
				parts.RenderItems(func(*ui.Ctx, ui.Node, T, SegmentedItemState) {})
			}
		})
		// Slot builders are only valid during this build pass.
		ctrl.c = nil
	})

	return root
}

// Indicator lazily builds the floating, pass-through indicator Box inside
// Root, pre-wired with Bind().TranslateX/TranslateY/Width/Height to the spring-animated active
// item rect (or Collapsed while no item rect is known), and returns it for
// styling. Repeated calls in the same build return the same handle; the Box
// is not built at all unless Indicator is called.
func (p SegmentedParts[T]) Indicator() ui.Node {
	s := p.ctrl
	if s == nil || s.c == nil {
		return ui.Node{}
	}
	if s.indBuilt {
		return s.ind
	}
	s.indBuilt = true
	c := s.c
	ui.Key(c, "nav.segmented.indicator", func() {
		ind := ui.Box(c).
			Absolute().
			PassThrough().
			Pos(0, 0)
		if s.hasTarget {
			ind = ind.Size(ui.Px(s.targetW), ui.Px(s.targetH))
			ind.Bind().TranslateX(s.indX).TranslateY(s.indY).Width(s.indW).Height(s.indH)
		} else {
			ind = ind.Size(ui.Px(0), ui.Px(0)).Collapsed()
		}
		s.ind = ind
	})
	return s.ind
}

// RenderItems emits one pre-wired RoleRadio item handle per item (keyed by
// index) and calls itemRender with it so the caller can style and fill it.
func (p SegmentedParts[T]) RenderItems(itemRender func(c *ui.Ctx, h ui.Node, item T, st SegmentedItemState)) {
	ctrl := p.ctrl
	if itemRender == nil || ctrl == nil || ctrl.c == nil {
		return
	}
	c := ctrl.c
	roving := ctrl.roving
	items := ctrl.items
	count := len(items)
	activeIdx := ctrl.curActiveIdx
	focusedIdx := ctrl.focusedVal
	var seenStr map[string]int
	var seenAny map[any]int
	if ctrl.eq.key != nil {
		seenStr = make(map[string]int, count)
	} else {
		seenAny = make(map[any]int, count)
	}
	for i, itemVal := range items {
		idx := i
		item := itemVal
		dis := ctrl.itemDisabled(idx)
		sel := idx == activeIdx
		foc := idx == focusedIdx
		lbl := resolveTabLabel(item, ctrl.opts.ItemLabel)
		var testID string
		if ctrl.opts.ItemTestID != nil {
			testID = ctrl.opts.ItemTestID(item)
		}

		var states input.AccessStates
		if dis {
			states |= input.AccessDisabled
		} else {
			states |= input.AccessFocusable
		}
		states |= input.AccessSegment
		if sel {
			states |= input.AccessChecked
		}

		ui.Key(c, ctrl.eq.keyFor(item, seenStr, seenAny), func() {
			itemRef := ui.Use[ui.Ref](c)
			h := ui.Row(c).Ref(itemRef)
			roving.Register(idx, itemRef, dis)

			h = h.
				Focusable().
				Disabled(dis).
				TabIndex(roving.TabIndex(c, idx)).
				OnFocus(func(bool) {
					roving.SetActive(idx)
					ctrl.focusedIdx.Set(idx)
				}).
				OnBlur(func() {
					if ctrl.focusedIdx.Peek() == idx {
						ctrl.focusedIdx.Set(-1)
					}
				}).
				Access(ui.Access{
					Role:     input.RoleRadio,
					Label:    lbl,
					TestID:   testID,
					States:   states,
					Actions:  input.ActionPress,
					PosInSet: idx + 1,
					SetSize:  count,
					OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
						if !dis && kind == input.AccessPress {
							roving.FocusItem(idx)
							ctrl.selectIndex(idx)
							return true
						}
						return false
					},
				}).
				OnClick(func(*ui.InputEvent) {
					if !dis {
						roving.SetActive(idx)
						ctrl.selectIndex(idx)
					}
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if ctrl.opts.Disabled {
						return
					}
					if nxt, moved := roving.HandleKey(c, idx, ev); moved {
						ctrl.selectIndex(nxt)
						return
					}
					if !dis && isPlainActivateKey(ev) {
						ctrl.selectIndex(idx)
						ev.StopPropagation()
						return
					}
				}).
				OnLayout(func(bounds, _ geom.RectF) {
					if idx < len(ctrl.itemBounds) {
						ctrl.itemBounds[idx] = bounds
						ctrl.hasItemBounds[idx] = true
						if idx == ctrl.curActiveIdx {
							ctrl.syncTarget()
						}
					}
				})
			if !dis {
				h = h.Cursor(input.CursorPointer)
			}

			itemRender(c, h, item, SegmentedItemState{
				Selected:     sel,
				Focused:      foc,
				FocusVisible: itemRef.IsFocusVisible(c),
				Disabled:     dis,
				Index:        idx,
				Count:        count,
			})
		})
	}
}
