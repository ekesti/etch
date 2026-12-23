package control

import (
	"math"
	"slices"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// DisclosureState describes the live visibility and ChannelBank transition state
// of a Disclosure or Accordion panel.
type DisclosureState struct {
	Open     bool
	Entering bool
	Exiting  bool
	Progress ui.Channel
}

// DisclosureOpts configures a headless collapsible Disclosure control.
type DisclosureOpts struct {
	Label        string
	Description  string
	TestID       string
	Disabled     bool
	Transition   ui.TransitionSpec
	Fold         bool
	KeepMounted  bool
	OnOpenChange func(bool)
}

// Disclosure binds an expandable/collapsible section to open inside an isolated
// ui.Scope, attaching RoleDisclosure, AccessExpanded, Controls, and ChannelBank
// enter/exit transitions (or collapsed retention when KeepMounted is true),
// and returning the container root ui.Handle.
func Disclosure(
	c *ui.Ctx,
	open *ui.State[bool],
	renderTrigger func(c *ui.Ctx, h ui.Node, open bool),
	renderContent func(c *ui.Ctx, h ui.Node, st DisclosureState),
	opts ...DisclosureOpts,
) ui.Node {
	var o DisclosureOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	root := ui.Col(c)
	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			localOpen := ui.UseState(c, false)
			openState := open
			if openState == nil {
				openState = localOpen
			}
			isOpen := openState.Get(c)
			panelRef := ui.Use[ui.Ref](c)

			setOpen := func(next bool) {
				if o.Disabled {
					return
				}
				cur := openState.Peek()
				if cur == next {
					return
				}
				openState.Set(next)
				if o.OnOpenChange != nil {
					o.OnOpenChange(next)
				}
			}
			toggle := func() {
				setOpen(!openState.Peek())
			}

			var states input.AccessStates
			if o.Disabled {
				states |= input.AccessDisabled
			} else {
				states |= input.AccessFocusable
			}
			if isOpen {
				states |= input.AccessExpanded
			}

			var actions input.AccessActions
			if !o.Disabled {
				actions = input.ActionPress | input.ActionExpand | input.ActionCollapse
			}

			trigger := ui.Row(c).
				Focusable().
				Disabled(o.Disabled).
				Access(ui.Access{
					Role:        input.RoleDisclosure,
					Label:       o.Label,
					Description: o.Description,
					TestID:      o.TestID,
					States:      states,
					Actions:     actions,
					OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
						if o.Disabled {
							return false
						}
						switch kind {
						case input.AccessPress:
							toggle()
							return true
						case input.AccessExpand:
							setOpen(true)
							return true
						case input.AccessCollapse:
							setOpen(false)
							return true
						}
						return false
					},
				}).
				OnClick(func(*ui.InputEvent) {
					toggle()
				}).
				OnKeyDown(func(ev *ui.InputEvent) {
					if !o.Disabled && isPlainActivateKey(ev) {
						toggle()
						ev.StopPropagation()
					}
				})
			if !o.Disabled {
				trigger = trigger.Cursor(input.CursorPointer)
			}

			if renderTrigger != nil {
				renderTrigger(c, trigger, isOpen)
			}

			if renderContent != nil {
				panelMounted := renderCollapsiblePanel(c, isOpen, o.Transition, o.Fold, o.KeepMounted, o.Label, panelRef, renderContent)
				if isOpen && panelMounted {
					trigger.AddControls(panelRef)
				}
			}
		})
	})
	return root
}

// AccordionOpts configures a headless multi-section Accordion control.
type AccordionOpts[T any] struct {
	Multiple       bool
	Collapsible    bool
	Orientation    focus.Orientation
	HasOrientation bool // set true to explicitly select focus.Horizontal (zero value defaults to focus.Vertical)
	NoLoop         bool
	Disabled       bool
	Label          string
	Description    string
	TestID         string
	// ItemKey identifies items by a stable string. It is required when T is
	// not comparable; comparable T uses == when ItemKey is nil.
	ItemKey      func(T) string
	ItemDisabled func(T) bool
	ItemLabel    func(T) string
	ItemTestID   func(T) string
	Transition   ui.TransitionSpec
	Fold         bool
	KeepMounted  bool
	OnOpenChange func([]T)
}

// AccordionItemParts provides the pre-wired header Handle, item state, and
// ChannelBank-backed RenderContent helper for each section of an Accordion.
type AccordionItemParts struct {
	Header        ui.Node
	Open          bool
	Focused       bool
	Disabled      bool
	Index         int
	Count         int
	RenderContent func(c *ui.Ctx, body func(c *ui.Ctx, h ui.Node, st DisclosureState))
}

type accordionState struct {
	roving     *focus.RovingController
	focusedIdx ui.State[int]
	comparable bool
}

// Accordion builds a keyboard-navigable (ArrowUp/ArrowDown/Home/End across headers)
// collapsible section group inside an isolated ui.Scope. Items of a
// non-comparable T must supply AccordionOpts.ItemKey.
func Accordion[T any](
	c *ui.Ctx,
	openItems *ui.State[[]T],
	items []T,
	renderItem func(c *ui.Ctx, item T, parts AccordionItemParts),
	opts ...AccordionOpts[T],
) ui.Node {
	var o AccordionOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	orient := o.Orientation
	if orient == 0 && !o.HasOrientation {
		orient = focus.Vertical
	}
	loop := !o.NoLoop

	var container ui.Node
	if orient == focus.Horizontal {
		container = ui.Row(c)
	} else {
		container = ui.Col(c)
	}
	var groupStates input.AccessStates
	if orient == focus.Vertical {
		groupStates |= input.AccessVertical
	} else if orient == focus.Horizontal {
		groupStates |= input.AccessHorizontal
	}
	if o.Disabled {
		groupStates |= input.AccessDisabled
	}

	if o.Disabled {
		container = container.Disabled(true)
	}
	return container.
		Access(ui.Access{
			Role:        input.RoleGroup,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			States:      groupStates,
		}).
		Body(func() {
			rovingOpts := focus.RovingOpts{
				Orientation: orient,
				Loop:        loop,
				RTL:         c != nil && c.EffectiveDir() == ui.DirRTL,
			}
			st := ui.Use(c, func(st *accordionState) {
				st.roving = focus.NewRovingController(rovingOpts)
				st.focusedIdx.Set(-1)
				st.comparable = itemComparable[T]("Accordion", o.ItemKey != nil)
			})
			match := itemMatcher[T]{key: o.ItemKey, comparable: st.comparable}
			st.roving.SetOpts(rovingOpts)

			st.roving.Begin(len(items))
			for i, itemVal := range items {
				itemDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(itemVal))
				st.roving.Register(i, nil, itemDis)
			}

			setItemOpen := func(v T, wantOpen bool) {
				if o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(v)) {
					return
				}
				var cur []T
				if openItems != nil {
					cur = openItems.Peek()
				}
				currentlyOpen := match.index(cur, v) >= 0
				if currentlyOpen == wantOpen {
					return
				}
				var next []T
				if o.Multiple {
					if wantOpen {
						next = append(slices.Clone(cur), v)
					} else {
						next = make([]T, 0, len(cur))
						for _, x := range cur {
							if !match.equal(x, v) {
								next = append(next, x)
							}
						}
					}
				} else {
					if wantOpen {
						next = []T{v}
					} else {
						if !o.Collapsible {
							return
						}
						next = nil
					}
				}
				if openItems != nil {
					openItems.Set(next)
				}
				if o.OnOpenChange != nil {
					o.OnOpenChange(slices.Clone(next))
				}
			}
			toggleItem := func(v T) {
				var cur []T
				if openItems != nil {
					cur = openItems.Peek()
				}
				setItemOpen(v, match.index(cur, v) < 0)
			}

			if renderItem == nil {
				return
			}

			var seenStr map[string]int
			var seenAny map[any]int
			if match.key != nil {
				seenStr = make(map[string]int, len(items))
			} else {
				seenAny = make(map[any]int, len(items))
			}
			for i, itemVal := range items {
				idx := i
				v := itemVal
				ui.Key(c, match.keyFor(v, seenStr, seenAny), func() {
					ui.Scope(c, func(c *ui.Ctx) {
						headerRef := ui.Use[ui.Ref](c)
						panelRef := ui.Use[ui.Ref](c)
						var curOpen []T
						if openItems != nil {
							curOpen = openItems.Get(c)
						}
						curFocused := st.focusedIdx.Get(c)
						itemDis := o.Disabled || (o.ItemDisabled != nil && o.ItemDisabled(v))
						itemOpen := match.index(curOpen, v) >= 0
						var itemLabel, itemTestID string
						if o.ItemLabel != nil {
							itemLabel = o.ItemLabel(v)
						}
						if o.ItemTestID != nil {
							itemTestID = o.ItemTestID(v)
						}

						ui.Col(c).Body(func() {
							var hStates input.AccessStates
							if itemDis {
								hStates |= input.AccessDisabled
							} else {
								hStates |= input.AccessFocusable
							}
							if itemOpen {
								hStates |= input.AccessExpanded
							}
							var hActions input.AccessActions
							if !itemDis {
								hActions = input.ActionPress | input.ActionExpand | input.ActionCollapse
							}

							header := ui.Row(c).
								Ref(headerRef).
								Focusable().
								Disabled(itemDis).
								TabIndex(st.roving.TabIndex(c, idx)).
								OnFocus(func(bool) {
									st.focusedIdx.Set(idx)
								}).
								OnBlur(func() {
									if st.focusedIdx.Peek() == idx {
										st.focusedIdx.Set(-1)
									}
								}).
								Access(ui.Access{
									Role:     input.RoleDisclosure,
									Label:    itemLabel,
									TestID:   itemTestID,
									States:   hStates,
									Actions:  hActions,
									PosInSet: idx + 1,
									SetSize:  len(items),
									OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
										if itemDis {
											return false
										}
										switch kind {
										case input.AccessPress:
											st.roving.SetActive(idx)
											toggleItem(v)
											return true
										case input.AccessExpand:
											st.roving.SetActive(idx)
											setItemOpen(v, true)
											return true
										case input.AccessCollapse:
											st.roving.SetActive(idx)
											setItemOpen(v, false)
											return true
										}
										return false
									},
								}).
								OnClick(func(*ui.InputEvent) {
									if itemDis {
										return
									}
									st.roving.SetActive(idx)
									toggleItem(v)
								}).
								OnKeyDown(func(ev *ui.InputEvent) {
									if itemDis {
										return
									}
									if _, moved := st.roving.HandleKey(c, idx, ev); moved {
										return
									}
									if isPlainActivateKey(ev) {
										toggleItem(v)
										ev.StopPropagation()
									}
								})
							if !itemDis {
								header = header.Cursor(input.CursorPointer)
							}
							st.roving.Register(idx, headerRef, itemDis)

							renderContent := func(rc *ui.Ctx, body func(c *ui.Ctx, h ui.Node, st DisclosureState)) {
								if body == nil {
									return
								}
								panelMounted := renderCollapsiblePanel(rc, itemOpen, o.Transition, o.Fold, o.KeepMounted, itemLabel, panelRef, body)
								if itemOpen && panelMounted {
									header.AddControls(panelRef)
								}
							}

							renderItem(c, v, AccordionItemParts{
								Header:        header,
								Open:          itemOpen,
								Focused:       curFocused == idx,
								Disabled:      itemDis,
								Index:         idx,
								Count:         len(items),
								RenderContent: renderContent,
							})
						})
					})
				})
			}
		})
}

type foldPanelCtrl struct {
	naturalH ui.State[float32]
	measured bool
	bodyGen  uint64
}

func renderCollapsiblePanel(
	c *ui.Ctx,
	isOpen bool,
	spec ui.TransitionSpec,
	fold bool,
	keepMounted bool,
	label string,
	panelRef *ui.Ref,
	body func(c *ui.Ctx, h ui.Node, st DisclosureState),
) bool {
	if body == nil {
		return false
	}
	if fold {
		if spec.Duration == 0 && !spec.Instant && spec.Curve == nil {
			spec = ui.TransitionSpec{Duration: 180 * time.Millisecond, Bezier: motion.EaseOutCubic()}
		}
		if c != nil && c.Env().Preferences.ReduceMotion {
			spec.Instant = true
		}
	}
	mountedOut := false
	psSpec := ui.PresenceTransition(spec)
	psSpec.KeepMounted = keepMounted

	if !fold {
		ui.Presence(c, isOpen, psSpec, func(c *ui.Ctx, ps ui.PresenceState) {
			mountedOut = true
			panel := ui.Col(c).Ref(panelRef).Access(ui.Access{
				Role:  input.RoleRegion,
				Label: label,
			})
			if ps.Closed {
				panel = panel.Collapsed()
			}
			panel.Body(func() {
				body(c, panel, DisclosureState{
					Open:     isOpen,
					Entering: ps.Entering,
					Exiting:  ps.Exiting,
					Progress: ps.Progress,
				})
			})
		})
		return mountedOut
	}

	fc := ui.Use[foldPanelCtrl](c)
	fc.bodyGen++
	bodyGen := fc.bodyGen

	ui.Presence(c, isOpen, psSpec, func(c *ui.Ctx, ps ui.PresenceState) {
		mountedOut = true
		// Isolate per-frame clip-height ticks inside a tiny 2-node Scope while
		// Memo-isolating caller content so large panel subtrees never rebuild
		// during 120-144 Hz folding.
		ui.Scope(c, func(c *ui.Ctx) {
			natH := fc.naturalH.Get(c)
			clipBox := ui.Col(c).
				Ref(panelRef).
				Clip(ui.ClipRect).
				Access(ui.Access{
					Role:  input.RoleRegion,
					Label: label,
				})
			if ps.Closed {
				clipBox = clipBox.Collapsed()
			} else {
				clipBox = clipBox.Bind().Opacity(ps.Progress).Node()
				if ps.Entering || ps.Exiting {
					p := ps.Progress.Observe(c)
					if fc.measured && natH > 0 {
						clipBox = clipBox.H(ui.Px(max(natH*p, 0)))
					} else if ps.Entering {
						// Start clipped at 0px on first frame while inner Shrink(0)
						// child still lays out to measure natural height without a 1-frame jump.
						clipBox = clipBox.H(ui.Px(0))
					}
				}
			}
			clipBox.Body(func() {
				ui.Memo(c, bodyGen, func(c *ui.Ctx, _ uint64) {
					inner := ui.Col(c).Shrink(0).OnLayout(func(b, _ geom.RectF) {
						h := float32(b.H)
						if h > 0 && (!fc.measured || math.Abs(float64(h-fc.naturalH.Peek())) > 0.5) {
							fc.measured = true
							fc.naturalH.Set(h)
						}
					})
					inner.Body(func() {
						body(c, inner, DisclosureState{
							Open:     isOpen,
							Entering: ps.Entering,
							Exiting:  ps.Exiting,
							Progress: ps.Progress,
						})
					})
				})
			})
		})
	})
	return mountedOut
}
