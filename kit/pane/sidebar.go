package pane

import (
	"math"
	"strconv"
	"strings"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// SidebarSide identifies which side of the content area hosts a Sidebar.
type SidebarSide uint8

const (
	SidebarLeading SidebarSide = iota
	SidebarTrailing
)

// SidebarState holds mutable width and collapse state for a Sidebar.
type SidebarState struct {
	Width     *ui.State[float32]
	Collapsed *ui.State[bool]
}

func initSidebarState(s *SidebarState, defaultWidth float32, collapsed bool) {
	if defaultWidth <= 0 {
		defaultWidth = 240
	}
	s.Width = ui.NewState(defaultWidth)
	s.Collapsed = ui.NewState(collapsed)
}

// NewSidebarState initializes a SidebarState with defaultWidth and collapsed.
func NewSidebarState(defaultWidth float32, collapsed bool) *SidebarState {
	s := &SidebarState{}
	initSidebarState(s, defaultWidth, collapsed)
	return s
}

// UseSidebarState creates or reuses a SidebarState scoped to c.
func UseSidebarState(c *ui.Ctx, defaultWidth float32, collapsed bool) *SidebarState {
	return ui.Use(c, func(s *SidebarState) { initSidebarState(s, defaultWidth, collapsed) })
}

// SidebarHandleState describes the live interactive state of a Sidebar resize handle.
type SidebarHandleState struct {
	Width     float32
	Dragging  bool
	Hovered   bool
	Focused   bool
	Collapsed bool
}

// SidebarAPI exposes live state, mutators, and an accessible ToggleButton
// builder to a Sidebar's sidebar render callback.
type SidebarAPI struct {
	Collapsed bool
	Width     float32
	Toggle    func()
	SetWidth  func(float32)

	c           *ui.Ctx
	sidebarRef  *ui.Ref
	disabled    bool
	toggleLabel string
}

// ToggleButton builds a focusable RoleButton handle pre-wired with
// AccessExpanded, AddControls targeting the sidebar region, click, plain
// Enter/Space activation, and AccessPress handling.
func (a SidebarAPI) ToggleButton(c *ui.Ctx) ui.Node {
	ctx := c
	if ctx == nil {
		ctx = a.c
	}
	h := ui.Row(ctx)
	if ctx == nil {
		return h
	}
	label := a.toggleLabel
	if label == "" {
		label = "Toggle sidebar"
	}
	var states input.AccessStates
	if a.disabled {
		states |= input.AccessDisabled
	} else {
		states |= input.AccessFocusable
	}
	if !a.Collapsed {
		states |= input.AccessExpanded
	}
	h = h.
		Focusable().
		Disabled(a.disabled).
		Access(ui.Access{
			Role:    input.RoleButton,
			Label:   label,
			States:  states,
			Actions: input.ActionPress,
			OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
				if a.disabled || kind != input.AccessPress || a.Toggle == nil {
					return false
				}
				a.Toggle()
				return true
			},
		}).
		OnClick(func(*ui.InputEvent) {
			if !a.disabled && a.Toggle != nil {
				a.Toggle()
			}
		}).
		OnKeyDown(func(ev *ui.InputEvent) {
			if !a.disabled && a.Toggle != nil && isPlainActivateKey(ev) {
				a.Toggle()
				ev.StopPropagation()
			}
		})
	if a.sidebarRef != nil {
		h = h.AddControls(a.sidebarRef)
	}
	if !a.disabled {
		h = h.Cursor(input.CursorPointer)
	}
	return h
}

// SidebarOpts configures a headless collapsible (and optionally resizable) Sidebar layout.
type SidebarOpts struct {
	Side           SidebarSide
	Width          *ui.State[float32]
	Collapsed      *ui.State[bool]
	DefaultWidth   float32
	MinWidth       float32
	MaxWidth       float32
	CollapsedWidth float32
	Resizable      bool
	HandleSize     float32
	Step           float32
	LargeStep      float32
	Disabled       bool
	Label          string
	HandleLabel    string
	ToggleLabel    string
	Description    string
	TestID         string
	OnWidthChange  func(float32)
	OnCollapse     func(bool)
	OnDragEnd      func(float32)
}

type sidebarCtrl struct {
	fallbackWidth     ui.State[float32]
	fallbackCollapsed ui.State[bool]
	hovered           ui.State[bool]
	focused           ui.State[bool]
	dragState         ui.State[bool]
	parentBuildGen    uint64
	dragging          bool
	moved             bool
	startPos          float32
	startWidth        float32
}

// Sidebar builds a headless collapsible leading or trailing sidebar paired with
// a filling content area and an optional resizable RoleSplitter handle.
func Sidebar(
	c *ui.Ctx,
	renderSidebar func(c *ui.Ctx, h ui.Node, api SidebarAPI),
	renderContent func(c *ui.Ctx, h ui.Node),
	renderHandle func(c *ui.Ctx, h ui.Node, st SidebarHandleState),
	opts ...SidebarOpts,
) ui.Node {
	root := ui.Row(c)
	if c == nil {
		return root
	}
	var o SidebarOpts
	if len(opts) > 0 {
		o = opts[0]
	}

	defaultW := o.DefaultWidth
	if defaultW <= 0 {
		defaultW = 240
	}
	minW := max(o.MinWidth, 0)
	maxW := o.MaxWidth
	if maxW <= 0 {
		maxW = max(defaultW*2, 480)
	}
	if maxW < minW {
		maxW = minW
	}
	defaultW = clampRange(defaultW, minW, maxW)
	collapsedW := max(o.CollapsedWidth, 0)
	handleSize := o.HandleSize
	if handleSize <= 0 {
		handleSize = 6
	}
	step := o.Step
	if step <= 0 {
		step = 10
	}
	largeStep := o.LargeStep
	if largeStep <= 0 {
		largeStep = 40
	}

	sideLabel := o.Label
	if sideLabel == "" {
		sideLabel = "Sidebar"
	}
	handleLabel := o.HandleLabel
	if handleLabel == "" {
		handleLabel = "Resize sidebar"
	}

	root.Body(func() {
		st := ui.Use(c, func(s *sidebarCtrl) {
			s.fallbackWidth.Set(defaultW)
		})
		st.parentBuildGen++
		paneGen := st.parentBuildGen

		ui.Scope(c, func(c *ui.Ctx) {
			widthState := o.Width
			if widthState == nil {
				widthState = &st.fallbackWidth
			}
			collapsedState := o.Collapsed
			if collapsedState == nil {
				collapsedState = &st.fallbackCollapsed
			}

			rawW := widthState.Get(c)
			isCollapsed := collapsedState.Get(c)
			if o.Disabled && st.dragging {
				st.dragging = false
				st.dragState.Set(false)
			}

			effW := clampRange(rawW, minW, maxW)
			displayW := effW
			if isCollapsed {
				displayW = collapsedW
			}

			applyWidth := func(next float32) {
				clamped := clampRange(next, minW, maxW)
				prev := widthState.Peek()
				widthState.Set(clamped)
				if clamped != prev && o.OnWidthChange != nil {
					o.OnWidthChange(clamped)
				}
			}
			setCollapsed := func(next bool) {
				prev := collapsedState.Peek()
				collapsedState.Set(next)
				if next != prev && o.OnCollapse != nil {
					o.OnCollapse(next)
				}
			}
			toggle := func() {
				if o.Disabled {
					return
				}
				setCollapsed(!collapsedState.Peek())
			}

			sidebarRef := ui.Use[ui.Ref](c)
			buildSidebar := func() {
				var states input.AccessStates
				if !isCollapsed {
					states |= input.AccessExpanded
				}
				sh := ui.Box(c).
					Ref(sidebarRef).
					Size(ui.Px(displayW), ui.Fill).
					Access(ui.Access{
						Role:        input.RoleComplementary,
						Label:       sideLabel,
						Description: o.Description,
						TestID:      o.TestID,
						States:      states,
					})
				if isCollapsed && collapsedW == 0 {
					sh = sh.Collapsed()
				}
				if renderSidebar != nil {
					renderSidebar(c, sh, SidebarAPI{
						Collapsed:   isCollapsed,
						Width:       effW,
						Toggle:      toggle,
						SetWidth:    applyWidth,
						c:           c,
						sidebarRef:  sidebarRef,
						disabled:    o.Disabled,
						toggleLabel: o.ToggleLabel,
					})
				}
			}

			buildContent := func() {
				ch := ui.Box(c).
					Size(ui.Flex(1), ui.Fill).
					Access(ui.Access{
						Role: input.RoleMain,
					})
				if renderContent != nil {
					ch.Body(func() {
						ui.Memo(c, paneGen, func(c *ui.Ctx, _ uint64) {
							renderContent(c, ui.Box(c).Fill())
						})
					})
				}
			}

			buildHandle := func() {
				if !o.Resizable {
					return
				}
				ui.Key(c, "sidebar.handle", func() {
					ui.Scope(c, func(c *ui.Ctx) {
						hovered := st.hovered.Get(c)
						focused := st.focused.Get(c)
						dragging := st.dragState.Get(c)
						if o.Disabled {
							hovered = false
							dragging = false
						}
						hh := ui.Box(c).Size(ui.Px(handleSize), ui.Fill)
						if !o.Disabled {
							hh = hh.Cursor(input.CursorResizeEW)
						}

						states := input.AccessHorizontal
						if o.Disabled {
							states |= input.AccessDisabled
						} else {
							states |= input.AccessFocusable
						}
						var actions input.AccessActions
						if !o.Disabled {
							actions = input.ActionIncrement | input.ActionDecrement | input.ActionSetValue | input.ActionExpand | input.ActionCollapse
						}

						endDrag := func(ev *ui.InputEvent) {
							if !st.dragging {
								return
							}
							st.dragging = false
							st.moved = false
							st.dragState.Set(false)
							ev.ReleaseCapture()
							if o.OnDragEnd != nil {
								o.OnDragEnd(clampRange(widthState.Peek(), minW, maxW))
							}
							ev.StopPropagation()
						}

						decKey, incKey := input.KeyLeft, input.KeyRight
						if o.Side == SidebarTrailing {
							decKey, incKey = input.KeyRight, input.KeyLeft
						}

						hh = hh.
							Focus(ui.FocusNode{
								Disabled: o.Disabled,
								OnFocus:  func(bool) { st.focused.Set(true) },
								OnBlur:   func() { st.focused.Set(false) },
							}).
							Access(ui.Access{
								Role:    input.RoleSplitter,
								Label:   handleLabel,
								States:  states,
								Actions: actions,
								Min:     float64(minW),
								Max:     float64(maxW),
								Now:     float64(effW),
								Step:    float64(step),
								OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
									if o.Disabled {
										return false
									}
									cur := clampRange(widthState.Peek(), minW, maxW)
									switch kind {
									case input.AccessIncrement:
										setCollapsed(false)
										applyWidth(cur + step)
										return true
									case input.AccessDecrement:
										setCollapsed(false)
										applyWidth(cur - step)
										return true
									case input.AccessSetValue:
										txt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ev.Text), "px"))
										val, err := strconv.ParseFloat(txt, 64)
										if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
											return false
										}
										setCollapsed(false)
										applyWidth(float32(val))
										return true
									case input.AccessExpand:
										if collapsedState.Peek() {
											setCollapsed(false)
											return true
										}
									case input.AccessCollapse:
										if !collapsedState.Peek() {
											setCollapsed(true)
											return true
										}
									}
									return false
								},
							}).
							Input(ui.Input{
								Opaque: true,
								OnPointerHover: func(entered bool, _ *ui.InputEvent) {
									if !o.Disabled {
										st.hovered.Set(entered)
									}
								},
								OnPointerDown: func(ev *ui.InputEvent) {
									if o.Disabled || ev.Button != 0 {
										return
									}
									if ev.Clicks == 2 {
										setCollapsed(false)
										applyWidth(defaultW)
										ev.StopPropagation()
										return
									}
									ev.SetCapture()
									st.dragging = true
									st.moved = false
									st.dragState.Set(true)
									st.startPos = ev.WindowX
									st.startWidth = displayW
									ev.StopPropagation()
								},
								OnPointerMove: func(ev *ui.InputEvent) {
									if !st.dragging || o.Disabled {
										return
									}
									delta := ev.WindowX - st.startPos
									if o.Side == SidebarTrailing {
										delta = -delta
									}
									if delta != 0 {
										st.moved = true
									}
									if !st.moved {
										ev.StopPropagation()
										return
									}
									if collapsedState.Peek() {
										setCollapsed(false)
									}
									applyWidth(st.startWidth + delta)
									ev.StopPropagation()
								},
								OnPointerUp:     endDrag,
								OnPointerCancel: endDrag,
								OnKeyDown: func(ev *ui.InputEvent) {
									if o.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
										return
									}
									cur := clampRange(widthState.Peek(), minW, maxW)
									d := step
									if ev.Mods&input.ModShift != 0 {
										d = largeStep
									}
									switch ev.Key {
									case decKey:
										setCollapsed(false)
										applyWidth(cur - d)
										ev.StopPropagation()
									case incKey:
										setCollapsed(false)
										applyWidth(cur + d)
										ev.StopPropagation()
									case input.KeyHome:
										setCollapsed(false)
										applyWidth(minW)
										ev.StopPropagation()
									case input.KeyEnd:
										setCollapsed(false)
										applyWidth(maxW)
										ev.StopPropagation()
									case input.KeyEnter:
										if isPlainKey(ev, input.KeyEnter) {
											toggle()
											ev.StopPropagation()
										}
									}
								},
							})

						if renderHandle != nil {
							renderHandle(c, hh, SidebarHandleState{
								Width:     effW,
								Dragging:  dragging,
								Hovered:   hovered,
								Focused:   focused,
								Collapsed: isCollapsed,
							})
						}
					})
				})
			}

			inner := ui.Row(c).Fill()
			inner.Body(func() {
				if o.Side == SidebarTrailing {
					buildContent()
					buildHandle()
					buildSidebar()
				} else {
					buildSidebar()
					buildHandle()
					buildContent()
				}
			})
		})
	})

	return root
}

// PanelSpec describes one pane inside a multi-pane PanelGroup.
//
// InitialSize, MinSize, and MaxSize are expressed as fractional shares in
// [0, 1] summing to 1.0 (or percentages summing to 100, which are normalized
// proportionally by the same factor). All-zero InitialSize values distribute
// equally across panes.
type PanelSpec struct {
	ID          string
	InitialSize float32
	MinSize     float32
	MaxSize     float32
	Collapsed   bool
	Collapsible bool
	Label       string
	TestID      string
	Render      func(c *ui.Ctx, h ui.Node, st PanelState)
}

// PanelState describes the live layout state of one panel inside a PanelGroup.
type PanelState struct {
	ID        string
	Index     int
	Size      float32
	PixelSize float32
	Collapsed bool
}

// PanelHandleState describes the live interactive state of a divider handle
// between adjacent panels in a PanelGroup.
type PanelHandleState struct {
	Index    int
	Dragging bool
	Hovered  bool
	Focused  bool
}

// PanelGroupOpts configures a headless multi-pane PanelGroup.
type PanelGroupOpts struct {
	Orientation  focus.Orientation
	HandleSize   float32
	Step         float32
	LargeStep    float32
	Disabled     bool
	Label        string
	Description  string
	TestID       string
	RenderHandle func(c *ui.Ctx, h ui.Node, st PanelHandleState)
	HandleLabel  func(index int) string
	OnChange     func(sizes []float32)
	OnDragEnd    func(sizes []float32)
}

// PanelGroupState holds mutable normalized panel shares and collapsed flags for
// a PanelGroup.
type PanelGroupState struct {
	sizes       ui.State[[]float32]
	collapsed   ui.State[[]bool]
	initial     []float32
	saved       []float32
	mins        []float32
	maxs        []float32
	collapsible []bool
	ids         []string
}

// NewPanelGroupState initializes a PanelGroupState from specs.
func NewPanelGroupState(specs []PanelSpec) *PanelGroupState {
	s := &PanelGroupState{}
	s.initFromSpecs(specs)
	return s
}

// UsePanelGroupState creates or reuses a PanelGroupState scoped to c.
func UsePanelGroupState(c *ui.Ctx, specs []PanelSpec) *PanelGroupState {
	return ui.Use(c, func(s *PanelGroupState) { s.initFromSpecs(specs) })
}

// Sizes returns a copy of the current normalized panel shares (summing to 1).
func (s *PanelGroupState) Sizes() []float32 {
	if s == nil {
		return nil
	}
	return cloneF32(s.sizes.Peek())
}

// Collapsed returns a copy of the current per-panel collapsed flags.
func (s *PanelGroupState) Collapsed() []bool {
	if s == nil {
		return nil
	}
	return cloneBool(s.collapsed.Peek())
}

// Reset restores all panels to their initial normalized sizes and expanded state.
func (s *PanelGroupState) Reset() {
	if s == nil || len(s.initial) == 0 {
		return
	}
	s.sizes.Set(cloneF32(s.initial))
	s.collapsed.Set(make([]bool, len(s.initial)))
	s.saved = cloneF32(s.initial)
}

// ToggleCollapse toggles panel idx's collapsed state when it is collapsible and
// at least one other panel remains expanded, proportionally redistributing its
// share across the remaining expanded panels.
func (s *PanelGroupState) ToggleCollapse(idx int) bool {
	if s == nil {
		return false
	}
	curSizes := cloneF32(s.sizes.Peek())
	curCollapsed := cloneBool(s.collapsed.Peek())
	nextSizes, nextCollapsed, ok := togglePanelCollapse(curSizes, curCollapsed, s.saved, s.initial, s.mins, s.maxs, s.collapsible, idx)
	if !ok {
		return false
	}
	s.sizes.Set(nextSizes)
	s.collapsed.Set(nextCollapsed)
	return true
}

func (s *PanelGroupState) initFromSpecs(specs []PanelSpec) {
	initial, mins, maxs := resolvePanelSpecs(specs)
	n := len(specs)
	ids := make([]string, n)
	collapsible := make([]bool, n)
	collapsed := make([]bool, n)
	saved := cloneF32(initial)
	sizes := cloneF32(initial)
	for i, sp := range specs {
		ids[i] = sp.ID
		collapsible[i] = sp.Collapsible
	}
	// Apply initial collapsed flags while keeping at least one pane expanded.
	expandedCount := n
	for i, sp := range specs {
		if sp.Collapsed && sp.Collapsible && expandedCount > 1 {
			saved[i] = sizes[i]
			freed := sizes[i]
			sizes[i] = 0
			collapsed[i] = true
			expandedCount--
			distributeFreedShare(sizes, collapsed, mins, maxs, i, freed)
		}
	}
	s.ids = ids
	s.initial = initial
	s.saved = saved
	s.mins = mins
	s.maxs = maxs
	s.collapsible = collapsible
	s.sizes.Set(sizes)
	s.collapsed.Set(collapsed)
}

func (s *PanelGroupState) syncSpecs(specs []PanelSpec) {
	if len(specs) != len(s.ids) {
		s.initFromSpecs(specs)
		return
	}
	for i, sp := range specs {
		if sp.ID != s.ids[i] {
			s.initFromSpecs(specs)
			return
		}
	}
	initial, mins, maxs := resolvePanelSpecs(specs)
	s.initial = initial
	s.mins = mins
	s.maxs = maxs
	for i, sp := range specs {
		s.collapsible[i] = sp.Collapsible
	}
}

type panelGroupCtrl struct {
	fallback       PanelGroupState
	extentVal      float32
	parentBuildGen uint64
	hovered        []*ui.State[bool]
	focused        []*ui.State[bool]
	dragged        []*ui.State[bool]
	dragHandle     int
	startPos       float32
	startSizes     []float32
	startClosed    []bool
}

type panelMemoKey struct {
	gen       uint64
	idx       int
	size      float32
	collapsed bool
}

func (c *panelGroupCtrl) ensureHandleStates(n int) {
	for len(c.hovered) < n {
		c.hovered = append(c.hovered, ui.NewState(false))
		c.focused = append(c.focused, ui.NewState(false))
		c.dragged = append(c.dragged, ui.NewState(false))
	}
	if len(c.hovered) > n {
		clear(c.hovered[n:])
		clear(c.focused[n:])
		clear(c.dragged[n:])
		c.hovered = c.hovered[:n]
		c.focused = c.focused[:n]
		c.dragged = c.dragged[:n]
	}
}

// PanelGroup builds a headless horizontal or vertical multi-pane resizable
// container with draggable, keyboard-accessible RoleSplitter handles between
// adjacent panels. Total share is preserved across drags and collapses.
func PanelGroup(
	c *ui.Ctx,
	state *PanelGroupState,
	specs []PanelSpec,
	opts ...PanelGroupOpts,
) ui.Node {
	var o PanelGroupOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	isVert := o.Orientation == focus.Vertical
	axisContainer := ui.Row
	if isVert {
		axisContainer = ui.Col
	}
	root := axisContainer(c)
	if c == nil || len(specs) == 0 {
		return root
	}

	handleSize := o.HandleSize
	if handleSize <= 0 {
		handleSize = 6
	}
	step := o.Step
	if step <= 0 {
		step = 0.02
	}
	largeStep := o.LargeStep
	if largeStep <= 0 {
		largeStep = 0.10
	}

	if o.Label != "" || o.Description != "" || o.TestID != "" {
		root = root.Access(ui.Access{
			Role:        input.RoleGroup,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
		})
	}

	root.Body(func() {
		ctrl := ui.Use(c, func(p *panelGroupCtrl) {
			p.fallback.initFromSpecs(specs)
			p.dragHandle = -1
		})
		ctrl.parentBuildGen++
		paneGen := ctrl.parentBuildGen

		ui.Scope(c, func(c *ui.Ctx) {
			st := state
			if st == nil {
				st = &ctrl.fallback
			}
			st.syncSpecs(specs)
			ctrl.ensureHandleStates(max(len(specs)-1, 0))

			sizes := cloneF32(st.sizes.Get(c))
			collapsed := cloneBool(st.collapsed.Get(c))
			ext := ctrl.extentVal

			numHandles := max(len(specs)-1, 0)
			if ctrl.dragHandle >= 0 && (o.Disabled || ctrl.dragHandle >= numHandles) {
				idx := ctrl.dragHandle
				ctrl.dragHandle = -1
				ctrl.startSizes = nil
				ctrl.startClosed = nil
				if idx < len(ctrl.dragged) {
					ctrl.dragged[idx].Set(false)
				}
			}

			totalHandlePx := float32(numHandles) * handleSize
			avail := max(ext-totalHandlePx, 0)

			applySizes := func(next []float32, nextCollapsed []bool) {
				prev := st.sizes.Peek()
				changed := !slicesEqualF32(prev, next)
				st.sizes.Set(next)
				if nextCollapsed != nil {
					st.collapsed.Set(nextCollapsed)
				}
				if changed && o.OnChange != nil {
					o.OnChange(cloneF32(next))
				}
			}

			resizeHandle := func(baseSizes []float32, baseCollapsed []bool, handleIdx int, delta float32) {
				next := resizePanelHandle(baseSizes, baseCollapsed, st.mins, st.maxs, handleIdx, delta)
				applySizes(next, nil)
			}

			toggleCollapseForHandle := func(handleIdx int) bool {
				target := -1
				if handleIdx >= 0 && handleIdx < len(specs) && specs[handleIdx].Collapsible {
					target = handleIdx
				} else if handleIdx+1 >= 0 && handleIdx+1 < len(specs) && specs[handleIdx+1].Collapsible {
					target = handleIdx + 1
				}
				if target < 0 {
					return false
				}
				curSizes := cloneF32(st.sizes.Peek())
				curCollapsed := cloneBool(st.collapsed.Peek())
				nextSizes, nextCollapsed, ok := togglePanelCollapse(curSizes, curCollapsed, st.saved, st.initial, st.mins, st.maxs, st.collapsible, target)
				if !ok {
					return false
				}
				applySizes(nextSizes, nextCollapsed)
				return true
			}

			inner := axisContainer(c).Fill().OnLayout(func(bounds, _ geom.RectF) {
				m := float32(bounds.W)
				if isVert {
					m = float32(bounds.H)
				}
				ctrl.extentVal = m
			})

			inner.Body(func() {
				for i, spVal := range specs {
					idx := i
					sp := spVal
					sz := sizes[idx]
					isCol := collapsed[idx]
					var px float32
					if ext > 0 {
						px = avail * sz
					}
					paneKey := sp.ID
					if paneKey == "" {
						paneKey = "panel." + strconv.Itoa(idx)
					}

					ui.Key(c, paneKey, func() {
						ph := ui.Box(c)
						main := ui.Px(0)
						if !isCol && sz > 0 {
							main = ui.Flex(sz)
						}
						if isVert {
							ph = ph.Size(ui.Fill, main)
						} else {
							ph = ph.Size(main, ui.Fill)
						}
						if isCol {
							ph = ph.Collapsed()
						}
						if sp.Label != "" || sp.TestID != "" {
							ph = ph.Access(ui.Access{
								Role:   input.RoleRegion,
								Label:  sp.Label,
								TestID: sp.TestID,
							})
						}
						if sp.Render != nil {
							ph.Body(func() {
								ui.Memo(c, panelMemoKey{gen: paneGen, idx: idx, size: sz, collapsed: isCol}, func(c *ui.Ctx, _ panelMemoKey) {
									sp.Render(c, ui.Box(c).Fill(), PanelState{
										ID:        sp.ID,
										Index:     idx,
										Size:      sz,
										PixelSize: px,
										Collapsed: isCol,
									})
								})
							})
						}
					})

					if idx == len(specs)-1 {
						continue
					}
					hIdx := idx
					ui.Key(c, "handle."+strconv.Itoa(hIdx), func() {
						ui.Scope(c, func(c *ui.Ctx) {
							hovered := ctrl.hovered[hIdx].Get(c)
							focused := ctrl.focused[hIdx].Get(c)
							dragging := ctrl.dragged[hIdx].Get(c)
							if o.Disabled {
								hovered = false
								dragging = false
							}

							hh := ui.Box(c)
							if isVert {
								hh = hh.Size(ui.Fill, ui.Px(handleSize))
							} else {
								hh = hh.Size(ui.Px(handleSize), ui.Fill)
							}
							if !o.Disabled {
								if isVert {
									hh = hh.Cursor(input.CursorResizeNS)
								} else {
									hh = hh.Cursor(input.CursorResizeEW)
								}
							}

							orientState := input.AccessHorizontal
							if isVert {
								orientState = input.AccessVertical
							}
							states := orientState
							if o.Disabled {
								states |= input.AccessDisabled
							} else {
								states |= input.AccessFocusable
							}
							collapsiblePair := specs[hIdx].Collapsible || specs[hIdx+1].Collapsible
							var actions input.AccessActions
							if !o.Disabled {
								actions = input.ActionIncrement | input.ActionDecrement | input.ActionSetValue
								if collapsiblePair {
									actions |= input.ActionExpand | input.ActionCollapse
								}
							}

							hLabel := ""
							if o.HandleLabel != nil {
								hLabel = o.HandleLabel(hIdx)
							} else if specs[hIdx].Label != "" {
								hLabel = "Resize " + specs[hIdx].Label
							} else {
								hLabel = "Resize panel divider"
							}

							ariaMin := st.mins[hIdx]
							if specs[hIdx].Collapsible {
								ariaMin = 0
							}
							ariaMax := st.maxs[hIdx]
							ariaNow := clampRange(sizes[hIdx], ariaMin, ariaMax)

							endDrag := func(ev *ui.InputEvent) {
								if ctrl.dragHandle != hIdx {
									return
								}
								ctrl.dragHandle = -1
								ctrl.startSizes = nil
								ctrl.startClosed = nil
								ctrl.dragged[hIdx].Set(false)
								ev.ReleaseCapture()
								if o.OnDragEnd != nil {
									o.OnDragEnd(cloneF32(st.sizes.Peek()))
								}
								ev.StopPropagation()
							}

							decKey, incKey := input.KeyLeft, input.KeyRight
							if isVert {
								decKey, incKey = input.KeyUp, input.KeyDown
							}

							hh = hh.
								Focus(ui.FocusNode{
									Disabled: o.Disabled,
									OnFocus:  func(bool) { ctrl.focused[hIdx].Set(true) },
									OnBlur:   func() { ctrl.focused[hIdx].Set(false) },
								}).
								Access(ui.Access{
									Role:    input.RoleSplitter,
									Label:   hLabel,
									States:  states,
									Actions: actions,
									Min:     float64(ariaMin * 100),
									Max:     float64(ariaMax * 100),
									Now:     float64(ariaNow * 100),
									Step:    float64(step * 100),
									OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
										if o.Disabled {
											return false
										}
										curSizes := cloneF32(st.sizes.Peek())
										curClosed := cloneBool(st.collapsed.Peek())
										switch kind {
										case input.AccessIncrement:
											resizeHandle(curSizes, curClosed, hIdx, step)
											return true
										case input.AccessDecrement:
											resizeHandle(curSizes, curClosed, hIdx, -step)
											return true
										case input.AccessSetValue:
											txt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ev.Text), "%"))
											pct, err := strconv.ParseFloat(txt, 64)
											if err != nil || math.IsNaN(pct) || math.IsInf(pct, 0) {
												return false
											}
											delta := float32(pct/100) - curSizes[hIdx]
											resizeHandle(curSizes, curClosed, hIdx, delta)
											return true
										case input.AccessExpand:
											target := -1
											if specs[hIdx].Collapsible && curClosed[hIdx] {
												target = hIdx
											} else if specs[hIdx+1].Collapsible && curClosed[hIdx+1] {
												target = hIdx + 1
											}
											if target >= 0 {
												nextSizes, nextClosed, ok := togglePanelCollapse(curSizes, curClosed, st.saved, st.initial, st.mins, st.maxs, st.collapsible, target)
												if ok {
													applySizes(nextSizes, nextClosed)
													return true
												}
											}
										case input.AccessCollapse:
											target := -1
											if specs[hIdx].Collapsible && !curClosed[hIdx] {
												target = hIdx
											} else if specs[hIdx+1].Collapsible && !curClosed[hIdx+1] {
												target = hIdx + 1
											}
											if target >= 0 {
												nextSizes, nextClosed, ok := togglePanelCollapse(curSizes, curClosed, st.saved, st.initial, st.mins, st.maxs, st.collapsible, target)
												if ok {
													applySizes(nextSizes, nextClosed)
													return true
												}
											}
										}
										return false
									},
								}).
								Input(ui.Input{
									Opaque: true,
									OnPointerHover: func(entered bool, _ *ui.InputEvent) {
										if !o.Disabled {
											ctrl.hovered[hIdx].Set(entered)
										}
									},
									OnPointerDown: func(ev *ui.InputEvent) {
										if o.Disabled || ev.Button != 0 {
											return
										}
										if ev.Clicks == 2 {
											next := cloneF32(st.initial)
											nextClosed := make([]bool, len(specs))
											st.saved = cloneF32(st.initial)
											applySizes(next, nextClosed)
											ev.StopPropagation()
											return
										}
										ev.SetCapture()
										ctrl.dragHandle = hIdx
										ctrl.dragged[hIdx].Set(true)
										if isVert {
											ctrl.startPos = ev.WindowY
										} else {
											ctrl.startPos = ev.WindowX
										}
										ctrl.startSizes = cloneF32(st.sizes.Peek())
										ctrl.startClosed = cloneBool(st.collapsed.Peek())
										ev.StopPropagation()
									},
									OnPointerMove: func(ev *ui.InputEvent) {
										if ctrl.dragHandle != hIdx || o.Disabled {
											return
										}
										curAvail := max(ctrl.extentVal-totalHandlePx, 0)
										if curAvail <= 0 {
											return
										}
										pos := ev.WindowX
										if isVert {
											pos = ev.WindowY
										}
										delta := (pos - ctrl.startPos) / curAvail
										resizeHandle(ctrl.startSizes, ctrl.startClosed, hIdx, delta)
										ev.StopPropagation()
									},
									OnPointerUp:     endDrag,
									OnPointerCancel: endDrag,
									OnKeyDown: func(ev *ui.InputEvent) {
										if o.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
											return
										}
										d := step
										if ev.Mods&input.ModShift != 0 {
											d = largeStep
										}
										curSizes := cloneF32(st.sizes.Peek())
										curClosed := cloneBool(st.collapsed.Peek())
										switch ev.Key {
										case decKey:
											resizeHandle(curSizes, curClosed, hIdx, -d)
											ev.StopPropagation()
										case incKey:
											resizeHandle(curSizes, curClosed, hIdx, d)
											ev.StopPropagation()
										case input.KeyHome:
											resizeHandle(curSizes, curClosed, hIdx, -1)
											ev.StopPropagation()
										case input.KeyEnd:
											resizeHandle(curSizes, curClosed, hIdx, 1)
											ev.StopPropagation()
										case input.KeyEnter:
											if isPlainKey(ev, input.KeyEnter) && toggleCollapseForHandle(hIdx) {
												ev.StopPropagation()
											}
										}
									},
								})

							if o.RenderHandle != nil {
								o.RenderHandle(c, hh, PanelHandleState{
									Index:    hIdx,
									Dragging: dragging,
									Hovered:  hovered,
									Focused:  focused,
								})
							}
						})
					})
				}
			})
		})
	})

	return root
}

func resolvePanelSpecs(specs []PanelSpec) (sizes, mins, maxs []float32) {
	n := len(specs)
	sizes = make([]float32, n)
	mins = make([]float32, n)
	maxs = make([]float32, n)
	if n == 0 {
		return sizes, mins, maxs
	}

	var rawSum float32
	setCount, unsetCount := 0, 0
	for _, sp := range specs {
		if sp.InitialSize > 0 {
			rawSum += sp.InitialSize
			setCount++
		} else {
			unsetCount++
		}
	}

	var scale float32 = 1
	switch {
	case unsetCount == n:
		eq := float32(1) / float32(n)
		for i := range sizes {
			sizes[i] = eq
		}
	case unsetCount == 0:
		scale = 1 / rawSum
		for i, sp := range specs {
			sizes[i] = sp.InitialSize * scale
		}
	default:
		var target float32
		switch {
		case rawSum < 1:
			target = 1
		case rawSum < 100:
			target = 100
		default:
			eq := rawSum / float32(setCount)
			target = rawSum + float32(unsetCount)*eq
		}
		rem := max(target-rawSum, 0) / float32(unsetCount)
		scale = 1 / target
		for i, sp := range specs {
			if sp.InitialSize > 0 {
				sizes[i] = sp.InitialSize * scale
			} else {
				sizes[i] = rem * scale
			}
		}
	}

	for i, sp := range specs {
		lo := max(sp.MinSize*scale, 0)
		lo = clamp01(lo)
		hi := float32(1)
		if sp.MaxSize > 0 {
			hi = clamp01(sp.MaxSize * scale)
		}
		if hi < lo {
			hi = lo
		}
		mins[i] = lo
		maxs[i] = hi
	}
	return sizes, mins, maxs
}

func resizePanelHandle(sizes []float32, collapsed []bool, mins, maxs []float32, handleIdx int, delta float32) []float32 {
	out := cloneF32(sizes)
	n := len(out)
	if n < 2 || handleIdx < 0 || handleIdx >= n-1 || delta == 0 {
		return out
	}

	if delta > 0 {
		var leftCap, rightCap float32
		for i := handleIdx; i >= 0; i-- {
			if !collapsed[i] {
				leftCap += max(maxs[i]-out[i], 0)
			}
		}
		for i := handleIdx + 1; i < n; i++ {
			if !collapsed[i] {
				rightCap += max(out[i]-mins[i], 0)
			}
		}
		move := min(delta, min(leftCap, rightCap))
		if move <= 0 {
			return out
		}
		rem := move
		for i := handleIdx; i >= 0 && rem > 0; i-- {
			if collapsed[i] {
				continue
			}
			d := min(rem, max(maxs[i]-out[i], 0))
			out[i] += d
			rem -= d
		}
		rem = move
		for i := handleIdx + 1; i < n && rem > 0; i++ {
			if collapsed[i] {
				continue
			}
			d := min(rem, max(out[i]-mins[i], 0))
			out[i] -= d
			rem -= d
		}
		return out
	}

	var leftCap, rightCap float32
	for i := handleIdx; i >= 0; i-- {
		if !collapsed[i] {
			leftCap += max(out[i]-mins[i], 0)
		}
	}
	for i := handleIdx + 1; i < n; i++ {
		if !collapsed[i] {
			rightCap += max(maxs[i]-out[i], 0)
		}
	}
	move := min(-delta, min(leftCap, rightCap))
	if move <= 0 {
		return out
	}
	rem := move
	for i := handleIdx; i >= 0 && rem > 0; i-- {
		if collapsed[i] {
			continue
		}
		d := min(rem, max(out[i]-mins[i], 0))
		out[i] -= d
		rem -= d
	}
	rem = move
	for i := handleIdx + 1; i < n && rem > 0; i++ {
		if collapsed[i] {
			continue
		}
		d := min(rem, max(maxs[i]-out[i], 0))
		out[i] += d
		rem -= d
	}
	return out
}

func togglePanelCollapse(
	sizes []float32,
	collapsed []bool,
	saved []float32,
	initial []float32,
	mins, maxs []float32,
	collapsible []bool,
	idx int,
) ([]float32, []bool, bool) {
	n := len(sizes)
	if idx < 0 || idx >= n || !collapsible[idx] {
		return sizes, collapsed, false
	}
	outSizes := cloneF32(sizes)
	outClosed := cloneBool(collapsed)

	if !outClosed[idx] {
		expanded := 0
		for _, c := range outClosed {
			if !c {
				expanded++
			}
		}
		if expanded <= 1 {
			return sizes, collapsed, false
		}
		freed := outSizes[idx]
		saved[idx] = freed
		outSizes[idx] = 0
		outClosed[idx] = true
		distributeFreedShare(outSizes, outClosed, mins, maxs, idx, freed)
		return outSizes, outClosed, true
	}

	target := saved[idx]
	if target <= 0 {
		target = initial[idx]
	}
	target = clampRange(target, mins[idx], maxs[idx])
	reclaimed := -redistributeProportional(outSizes, outClosed, mins, maxs, idx, -target)
	if reclaimed <= 0 {
		return sizes, collapsed, false
	}
	outClosed[idx] = false
	outSizes[idx] = reclaimed
	return outSizes, outClosed, true
}

func distributeFreedShare(sizes []float32, collapsed []bool, mins, maxs []float32, skip int, freed float32) {
	applied := redistributeProportional(sizes, collapsed, mins, maxs, skip, freed)
	if leftover := freed - applied; leftover > 1e-6 {
		// If remaining expanded panes' MaxSize values cannot cover the freed
		// share, distribute the leftover proportionally so total share stays 1.0.
		ones := make([]float32, len(sizes))
		for i := range ones {
			ones[i] = 1
		}
		redistributeProportional(sizes, collapsed, mins, ones, skip, leftover)
	}
}

// redistributeProportional adds amount (> 0) or removes -amount (< 0)
// proportionally across all expanded panels other than skip while respecting
// [mins[i], maxs[i]]. It returns the net delta applied to the other panels.
func redistributeProportional(sizes []float32, collapsed []bool, mins, maxs []float32, skip int, amount float32) float32 {
	rem := amount
	var applied float32
	for iter := 0; iter < len(sizes)+2 && math.Abs(float64(rem)) > 1e-6; iter++ {
		var weightSum float32
		eligible := 0
		for i := range sizes {
			if i == skip || collapsed[i] {
				continue
			}
			var room float32
			if rem > 0 {
				room = max(maxs[i]-sizes[i], 0)
			} else {
				room = max(sizes[i]-mins[i], 0)
			}
			if room <= 1e-6 {
				continue
			}
			eligible++
			weightSum += sizes[i]
		}
		if eligible == 0 {
			break
		}
		var stepTotal float32
		for i := range sizes {
			if i == skip || collapsed[i] {
				continue
			}
			var room float32
			if rem > 0 {
				room = max(maxs[i]-sizes[i], 0)
			} else {
				room = max(sizes[i]-mins[i], 0)
			}
			if room <= 1e-6 {
				continue
			}
			w := float32(1) / float32(eligible)
			if weightSum > 1e-6 {
				w = sizes[i] / weightSum
			}
			share := rem * w
			if rem > 0 {
				d := min(share, room)
				sizes[i] += d
				stepTotal += d
			} else {
				d := min(-share, room)
				sizes[i] -= d
				stepTotal -= d
			}
		}
		if math.Abs(float64(stepTotal)) <= 1e-6 {
			break
		}
		rem -= stepTotal
		applied += stepTotal
	}
	return applied
}

func cloneF32(src []float32) []float32 {
	if src == nil {
		return nil
	}
	dst := make([]float32, len(src))
	copy(dst, src)
	return dst
}

func cloneBool(src []bool) []bool {
	if src == nil {
		return nil
	}
	dst := make([]bool, len(src))
	copy(dst, src)
	return dst
}

func slicesEqualF32(a, b []float32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
