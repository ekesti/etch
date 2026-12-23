package collection

import (
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/transfer"
	"ekesti.dev/etch/ui"
)

// MoveItem returns a new slice with the element at index from moved to final
// index to. Out-of-bounds indices or from == to return a shallow clone of items.
func MoveItem[T any](items []T, from, to int) []T {
	n := len(items)
	out := slices.Clone(items)
	if from < 0 || from >= n || to < 0 || to >= n || from == to {
		return out
	}
	v := out[from]
	if from < to {
		copy(out[from:to], out[from+1:to+1])
	} else {
		copy(out[to+1:from+1], out[to:from])
	}
	out[to] = v
	return out
}

// SortableItemState describes the live focus, drag, and drop-indicator state of
// an item passed to Sortable's render callback.
type SortableItemState struct {
	Index      int
	Count      int
	Focused    bool
	Dragging   bool
	DropBefore bool
	DropAfter  bool
	// DropIndex is the active insertion gap in [0..Count], or -1 when idle.
	DropIndex int
	Disabled  bool
	// DragHandle attaches drag-source behavior and grab cursors to an explicit
	// handle element when SortableOpts.UseDragHandle is true.
	DragHandle func(ui.Node) ui.Node
}

// SortableOrientation configures the layout and keyboard reorder axis of Sortable.
type SortableOrientation uint8

const (
	SortableVertical SortableOrientation = iota
	SortableHorizontal
)

// SortableOpts configures a headless generic Sortable reorderable list.
//
// ItemKey identifies items of non-comparable T (e.g. structs holding slices);
// comparable T is identified by value when ItemKey is nil.
type SortableOpts[T any] struct {
	Orientation   SortableOrientation
	ItemKey       func(T) string
	ItemLabel     func(T) string
	ItemDisabled  func(T) bool
	ItemTestID    func(T) string
	UseDragHandle bool
	DragThreshold float32
	Loop          bool
	Dir           ui.Dir
	Disabled      bool
	Label         string
	Description   string
	TestID        string
	DescribedBy   []*ui.Ref
	DragPreview   func(c *ui.Ctx, item T)
	OnMove        func(from, to int)
}

type sortableDragPayload struct {
	list any
	from int
	key  any
}

type sortableController struct {
	comparable      bool
	roving          *focus.RovingController
	focusedIdx      *ui.State[int]
	dragFrom        *ui.State[int]
	dropIndex       *ui.State[int]
	mountedRefs     map[any]*ui.Ref
	itemRects       map[itemOccKey]geom.RectF
	pendingFocusKey any
	hasPendingFocus bool
}

func sortableDropToIndex(from, insertAt, count int) int {
	if count <= 0 || from < 0 || from >= count || insertAt < 0 || insertAt > count {
		return -1
	}
	to := insertAt
	if from < insertAt {
		to = insertAt - 1
	}
	if to < 0 {
		return 0
	}
	if to >= count {
		return count - 1
	}
	return to
}

func sortableAxisDelta(orient focus.Orientation, rtl bool, key input.Key) (int, bool) {
	horiz := orient == focus.Horizontal || orient == focus.Both
	vert := orient == focus.Vertical || orient == focus.Both
	switch key {
	case input.KeyUp:
		if vert {
			return -1, true
		}
	case input.KeyDown:
		if vert {
			return 1, true
		}
	case input.KeyLeft:
		if horiz {
			if rtl {
				return 1, true
			}
			return -1, true
		}
	case input.KeyRight:
		if horiz {
			if rtl {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, false
}

// Sortable renders a headless, WAI-ARIA reorderable list supporting horizontal
// or vertical orientation, keyed items, pointer drag-and-drop with drop-index
// indicators, optional explicit drag handles, Arrow roving focus, and
// Alt+Arrow keyboard reordering.
func Sortable[T any](
	c *ui.Ctx,
	items []T,
	render func(c *ui.Ctx, h ui.Node, item T, st SortableItemState),
	opts ...SortableOpts[T],
) ui.Node {
	var o SortableOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}
	orient := focus.Vertical
	if o.Orientation == SortableHorizontal {
		orient = focus.Horizontal
	}

	var listStates input.AccessStates
	switch orient {
	case focus.Horizontal:
		listStates |= input.AccessHorizontal
	case focus.Both:
		listStates |= input.AccessHorizontal | input.AccessVertical
	default:
		listStates |= input.AccessVertical
	}
	if o.Disabled {
		listStates |= input.AccessDisabled
	}

	keyShortcuts := "Alt+ArrowUp Alt+ArrowDown"
	if orient == focus.Horizontal {
		keyShortcuts = "Alt+ArrowLeft Alt+ArrowRight"
	} else if orient == focus.Both {
		keyShortcuts = "Alt+ArrowUp Alt+ArrowDown Alt+ArrowLeft Alt+ArrowRight"
	}

	var root ui.Node
	if orient == focus.Horizontal {
		root = ui.Row(c)
	} else {
		root = ui.Col(c)
	}
	if o.Dir != ui.DirAuto {
		root = root.Dir(o.Dir)
	}
	root = root.Access(ui.Access{
		Role:        input.RoleList,
		Label:       o.Label,
		Description: o.Description,
		TestID:      o.TestID,
		States:      listStates,
		DescribedBy: o.DescribedBy,
	})

	root.Body(func() {
		ui.Scope(c, func(sc *ui.Ctx) {
			isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && sc != nil && sc.EffectiveDir() == ui.DirRTL)
			ctrl := ui.Use(sc, func(c *sortableController) {
				c.comparable = isComparable[T]()
				c.roving = focus.NewRovingController(focus.RovingOpts{Orientation: orient, Loop: o.Loop, RTL: isRTL})
				c.focusedIdx = ui.NewState(-1)
				c.dragFrom = ui.NewState(-1)
				c.dropIndex = ui.NewState(-1)
				c.mountedRefs = make(map[any]*ui.Ref)
				c.itemRects = make(map[itemOccKey]geom.RectF)
			})
			keys := newItemKeys("Sortable", "SortableOpts.ItemKey", ctrl.comparable, o.ItemKey)
			ctrl.roving.SetOpts(focus.RovingOpts{Orientation: orient, Loop: o.Loop, RTL: isRTL})

		count := len(items)
		isItemDisabled := func(i int) bool {
			if o.Disabled || i < 0 || i >= count {
				return true
			}
			return o.ItemDisabled != nil && o.ItemDisabled(items[i])
		}

		// Commit a pending focus transfer after a keyboard reorder rebuilds the list,
		// or clear it if the target item is no longer present.
		if ctrl.hasPendingFocus {
			found := false
			for i := 0; i < count; i++ {
				if keys.mapKey(items[i]) == ctrl.pendingFocusKey {
					ctrl.roving.SetActive(i)
					ctrl.focusedIdx.Set(i)
					if ref := ctrl.mountedRefs[ctrl.pendingFocusKey]; ref != nil {
						ref.Focus()
					}
					found = true
					break
				}
			}
			if found || count == 0 {
				ctrl.hasPendingFocus = false
				ctrl.pendingFocusKey = nil
			} else {
				// Target item vanished before focus transfer; drop stale request.
				ctrl.hasPendingFocus = false
				ctrl.pendingFocusKey = nil
			}
		}

		payloadFrom := func(de *ui.DragEvent) (*sortableDragPayload, bool) {
			if de == nil || o.Disabled {
				return nil, false
			}
			p, ok := de.Local.(*sortableDragPayload)
			if !ok || p == nil || p.list != ctrl || p.from < 0 || p.from >= count {
				return nil, false
			}
			if isItemDisabled(p.from) {
				return nil, false
			}
			return p, true
		}

		commitDrop := func(from, insertAt int) bool {
			ctrl.dragFrom.Set(-1)
			ctrl.dropIndex.Set(-1)
			to := sortableDropToIndex(from, insertAt, count)
			if to < 0 || to >= count || to == from {
				return false
			}
			if o.OnMove != nil {
				o.OnMove(from, to)
			}
			return true
		}

		// Container fallback DropTarget catches drops over gaps/padding and clears
		// the drop indicator when a drag leaves the list entirely.
		root = root.DropTarget(ui.DropTarget{
			OnDragOver: func(de *ui.DragEvent) transfer.Operation {
				if _, ok := payloadFrom(de); !ok {
					return transfer.None
				}
				return transfer.Move
			},
			OnDragLeave: func() {
				ctrl.dropIndex.Set(-1)
			},
			OnDrop: func(de *ui.DragEvent) bool {
				p, ok := payloadFrom(de)
				if !ok {
					ctrl.dragFrom.Set(-1)
					ctrl.dropIndex.Set(-1)
					return false
				}
				ins := ctrl.dropIndex.Peek()
				if ins < 0 {
					ctrl.dragFrom.Set(-1)
					ctrl.dropIndex.Set(-1)
					return false
				}
				commitDrop(p.from, ins)
				return true
			},
		})

		ctrl.roving.Begin(count)
		for i := range count {
			ctrl.roving.Register(i, nil, isItemDisabled(i))
		}
		occKeys := appendOccKeys(nil, keys, items)

		makeDragSource := func(idx int, item T, k any) ui.DragSource {
			ds := ui.DragSource{
				Threshold: o.DragThreshold,
				OnDragStart: func(*ui.InputEvent) (ui.DragPayload, bool) {
					if isItemDisabled(idx) {
						return ui.DragPayload{}, false
					}
					ctrl.dragFrom.Set(idx)
					ctrl.dropIndex.Set(-1)
					return ui.DragPayload{
						Local:      &sortableDragPayload{list: ctrl, from: idx, key: k},
						Operations: transfer.Move,
					}, true
				},
				OnDragEnd: func(transfer.Result) {
					ctrl.dragFrom.Set(-1)
					ctrl.dropIndex.Set(-1)
				},
			}
			if o.DragPreview != nil {
				ds.Preview = func(pc *ui.Ctx) {
					o.DragPreview(pc, item)
				}
			}
			return ds
		}

		for idx := 0; idx < count; idx++ {
				item := items[idx]
				k := keys.mapKey(item)
				okKey := occKeys[idx]
				ui.Key(sc, okKey, func() {
					ui.Scope(sc, func(ic *ui.Ctx) {
						dis := isItemDisabled(idx)
						lbl := resolveItemLabel(item, o.ItemLabel)
						var testID string
						if o.ItemTestID != nil {
							testID = o.ItemTestID(item)
						}
						ref := ui.Use[ui.Ref](ic)
						trackMountedRef(ic, ctrl.mountedRefs, k, ref)
						trackMapCleanup(ic, ctrl.itemRects, okKey)
						ctrl.roving.Register(idx, ref, dis)

						curFocused := ctrl.focusedIdx.Get(ic) == idx
						curDrag := ctrl.dragFrom.Get(ic)
						curDrop := ctrl.dropIndex.Get(ic)
						dragging := curDrag == idx
						showIndicator := curDrag >= 0 && curDrop >= 0 && sortableDropToIndex(curDrag, curDrop, count) != curDrag
						dropBefore := showIndicator && curDrop == idx
						dropAfter := showIndicator && curDrop == count && idx == count-1

						var itemStates input.AccessStates
						if dis {
							itemStates |= input.AccessDisabled
						} else {
							itemStates |= input.AccessFocusable
						}

						h := ui.Box(ic).
							Ref(ref).
							Focusable().
							TabIndex(ctrl.roving.TabIndex(ic, idx)).
							Disabled(dis).
							Access(ui.Access{
								Role:         input.RoleListItem,
								Label:        lbl,
								TestID:       testID,
								KeyShortcuts: keyShortcuts,
								PosInSet:     idx + 1,
								SetSize:      count,
								States:       itemStates,
							}).
							OnLayout(func(bounds, _ geom.RectF) {
								ctrl.itemRects[okKey] = bounds
							}).
							OnFocus(func(bool) {
								ctrl.hasPendingFocus = false
								ctrl.pendingFocusKey = nil
								ctrl.roving.SetActive(idx)
								ctrl.focusedIdx.Set(idx)
							}).
							OnBlur(func() {
								if ctrl.focusedIdx.Peek() == idx {
									ctrl.focusedIdx.Set(-1)
								}
							}).
							OnKeyDown(func(ev *ui.InputEvent) {
								if dis || ev == nil {
									return
								}
								if ev.Mods&input.ModAlt != 0 {
									if delta, ok := sortableAxisDelta(orient, isRTL, ev.Key); ok && ev.Mods&(input.ModCtrl|input.ModSuper) == 0 {
										to := idx + delta
										if to >= 0 && to < count && !isItemDisabled(to) {
											ctrl.pendingFocusKey = k
											ctrl.hasPendingFocus = true
											ctrl.roving.SetActive(to)
											if o.OnMove != nil {
												o.OnMove(idx, to)
											}
										}
										ev.StopPropagation()
									}
									return
								}
								if nxt, moved := ctrl.roving.HandleKey(ic, idx, ev); moved {
									ctrl.roving.SetActive(nxt)
									if r := ctrl.mountedRefs[keys.mapKey(items[nxt])]; r != nil {
										r.Focus()
									}
								}
							}).
							DropTarget(ui.DropTarget{
								OnDragOver: func(de *ui.DragEvent) transfer.Operation {
									if _, ok := payloadFrom(de); !ok {
										return transfer.None
									}
									sz := ctrl.itemRects[okKey]
									insertAt := idx
									if orient == focus.Horizontal {
										if sz.W > 0 {
											if isRTL {
												if de.LocalX < float32(sz.W)*0.5 {
													insertAt = idx + 1
												}
											} else if de.LocalX >= float32(sz.W)*0.5 {
												insertAt = idx + 1
											}
										}
									} else {
										if sz.H > 0 && de.LocalY >= float32(sz.H)*0.5 {
											insertAt = idx + 1
										}
									}
									if ctrl.dropIndex.Peek() != insertAt {
										ctrl.dropIndex.Set(insertAt)
									}
									return transfer.Move
								},
								OnDrop: func(de *ui.DragEvent) bool {
									p, ok := payloadFrom(de)
									if !ok {
										ctrl.dragFrom.Set(-1)
										ctrl.dropIndex.Set(-1)
										return false
									}
									sz := ctrl.itemRects[okKey]
									insertAt := idx
									if orient == focus.Horizontal {
										if sz.W > 0 {
											if isRTL {
												if de.LocalX < float32(sz.W)*0.5 {
													insertAt = idx + 1
												}
											} else if de.LocalX >= float32(sz.W)*0.5 {
												insertAt = idx + 1
											}
										}
									} else {
										if sz.H > 0 && de.LocalY >= float32(sz.H)*0.5 {
											insertAt = idx + 1
										}
									}
									commitDrop(p.from, insertAt)
									return true
								},
							})

						attachHandle := func(gh ui.Node) ui.Node {
							if dis {
								return gh
							}
							cur := input.CursorGrab
							if dragging {
								cur = input.CursorGrabbing
							}
							return gh.Cursor(cur).DragSource(makeDragSource(idx, item, k))
						}

						if !o.UseDragHandle && !dis {
							cur := input.CursorGrab
							if dragging {
								cur = input.CursorGrabbing
							}
							h = h.Cursor(cur).DragSource(makeDragSource(idx, item, k))
						}

						if render != nil {
							render(ic, h, item, SortableItemState{
								Index:      idx,
								Count:      count,
								Focused:    curFocused,
								Dragging:   dragging,
								DropBefore: dropBefore,
								DropAfter:  dropAfter,
								DropIndex:  curDrop,
								Disabled:   dis,
								DragHandle: attachHandle,
							})
						}
					})
				})
			}
		})
	})

	return root
}
