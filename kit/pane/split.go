// Package pane provides headless layout-splitting (SplitPane) and scrollable
// viewport (ScrollArea) primitives built on ui and sys/input.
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

// SashState describes the live interactive state of a SplitPane divider sash.
type SashState struct {
	Ratio     float32
	Dragging  bool
	Hovered   bool
	Focused   bool
	Collapsed bool
	Index     int
}

// SplitPaneOpts configures a headless SplitPane container and divider sash.
type SplitPaneOpts struct {
	Orientation  focus.Orientation
	MinFirst     float32
	MinSecond    float32
	MinRatio     float32
	MaxRatio     float32
	SashSize     float32
	Step         float32
	LargeStep    float32
	DefaultRatio float32
	Collapsible  bool
	Disabled     bool
	Label        string
	Description  string
	TestID       string
	OnChange     func(float32)
	OnDragEnd    func(float32)
}

type splitPaneState struct {
	extent         ui.State[float32]
	extentVal      float32
	lastEffRatio   float32
	lastSashPx     float32
	hasApplied     bool
	parentBuildGen uint64
	hovered        ui.State[bool]
	focused        ui.State[bool]
	dragState      ui.State[bool]
	collapsed      ui.State[bool]
	fallbackRatio  ui.State[float32]
	savedRatio     float32
	dragging       bool
	moved          bool
	startPos       float32
	startRatio     float32
}

func splitPaneSizes(effRatio float32) (firstMain, secondMain ui.Size) {
	switch {
	case effRatio <= 0:
		return ui.Px(0), ui.Flex(1)
	case effRatio >= 1:
		return ui.Flex(1), ui.Px(0)
	default:
		return ui.Flex(effRatio), ui.Flex(1 - effRatio)
	}
}

func initSplitPaneBox(h ui.Node, main ui.Size, isVert bool) ui.Node {
	if isVert {
		return h.Size(ui.Fill, main).MinH(ui.Px(0))
	}
	return h.Size(main, ui.Fill).MinW(ui.Px(0))
}

// SplitPane builds a two-pane resizable split container with a focusable,
// keyboard- and pointer-driven divider sash and full ARIA splitter semantics.
func SplitPane(
	c *ui.Ctx,
	ratio *ui.State[float32],
	renderFirst func(c *ui.Ctx, h ui.Node),
	renderSecond func(c *ui.Ctx, h ui.Node),
	renderSash func(c *ui.Ctx, h ui.Node, st SashState),
	opts ...SplitPaneOpts,
) ui.Node {
	var o SplitPaneOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	isVert := o.Orientation == focus.Vertical

	axisContainer := ui.Row
	if isVert {
		axisContainer = ui.Col
	}
	root := axisContainer(c)
	if c == nil {
		return root
	}

	sashSize := o.SashSize
	if sashSize <= 0 {
		sashSize = 6
	}
	step := o.Step
	if step <= 0 {
		step = 0.02
	}
	largeStep := o.LargeStep
	if largeStep <= 0 {
		largeStep = 0.10
	}

	root.Body(func() {
		st := ui.Use(c, func(s *splitPaneState) {
			initRatio := float32(0.5)
			if o.DefaultRatio > 0 {
				initRatio = clamp01(o.DefaultRatio)
			}
			s.fallbackRatio.Set(initRatio)
		})
		// Increment on every parent build of SplitPane so pane Memos re-run
		// when caller props change, while staying constant across sash drag
		// and resize rebuilds of the inner Scope.
		st.parentBuildGen++
		paneGen := st.parentBuildGen

		ui.Scope(c, func(c *ui.Ctx) {
			ratioState := ratio
			if ratioState == nil {
				ratioState = &st.fallbackRatio
			}

			computeLayout := func(rawRatio, ext float32, isCollapsed bool) (effRatio, lo, hi, sashPx float32) {
				sashPx = sashSize
				if ext > 0 && sashPx > ext {
					sashPx = ext
				}
				avail := max(ext-sashPx, 0)
				lo, hi = splitRatioBounds(avail, o)
				effRatio = clampRange(rawRatio, lo, hi)
				if isCollapsed && o.Collapsible {
					effRatio = 0
				}
				return effRatio, lo, hi, sashPx
			}

			rawRatio := ratioState.Get(c)
			ext := st.extent.Get(c)
			if st.extentVal > 0 {
				ext = st.extentVal
			}
			isCollapsed := st.collapsed.Get(c)
			if isCollapsed && rawRatio > 0 {
				isCollapsed = false
				st.collapsed.Set(false)
			}
			if o.Disabled && st.dragging {
				st.dragging = false
				st.dragState.Set(false)
			}

			effRatio, lo, hi, sashPx := computeLayout(rawRatio, ext, isCollapsed)
			st.lastEffRatio = effRatio
			st.lastSashPx = sashPx
			st.hasApplied = true
			firstMain, secondMain := splitPaneSizes(effRatio)

			applyRatio := func(next float32) {
				prev := ratioState.Peek()
				ratioState.Set(next)
				if next != prev && o.OnChange != nil {
					o.OnChange(next)
				}
			}

			toggleCollapse := func() bool {
				if !o.Collapsible || o.Disabled {
					return false
				}
				if !st.collapsed.Peek() {
					prev := effRatio
					if prev <= 0 {
						if o.DefaultRatio > 0 {
							prev = o.DefaultRatio
						} else {
							prev = 0.5
						}
					}
					st.savedRatio = prev
					st.collapsed.Set(true)
					applyRatio(0)
					return true
				}
				restore := st.savedRatio
				if restore <= 0 {
					if o.DefaultRatio > 0 {
						restore = o.DefaultRatio
					} else {
						restore = 0.5
					}
				}
				curAvail := max(st.extentVal-sashSize, 0)
				cLo, cHi := splitRatioBounds(curAvail, o)
				restore = clampRange(restore, cLo, cHi)
				st.collapsed.Set(false)
				applyRatio(restore)
				return true
			}

			inner := axisContainer(c)
			inner.Fill().OnLayout(func(bounds, _ geom.RectF) {
				m := float32(bounds.W)
				if isVert {
					m = float32(bounds.H)
				}
				if m != st.extentVal {
					st.extentVal = m
					// Only rebuild if the new extent actually changes clamped
					// ratio or sash size, eliminating the 2-frame initial bounce.
					nextEff, _, _, nextSashPx := computeLayout(ratioState.Peek(), m, st.collapsed.Peek())
					if !st.hasApplied || nextEff != st.lastEffRatio || nextSashPx != st.lastSashPx {
						st.extent.Set(m)
					}
				}
			}).Body(func() {
				firstSlot := initSplitPaneBox(ui.Box(c), firstMain, isVert)
				if renderFirst != nil {
					firstSlot.Body(func() {
						ui.Memo(c, paneGen, func(c *ui.Ctx, _ uint64) {
							renderFirst(c, ui.Box(c).Fill())
						})
					})
				}

				ui.Key(c, "sash", func() {
					ui.Scope(c, func(c *ui.Ctx) {
						hovered := st.hovered.Get(c)
						focused := st.focused.Get(c)
						dragging := st.dragState.Get(c)
						if o.Disabled {
							hovered = false
							dragging = false
						}
						sash := ui.Box(c)
						if isVert {
							sash = sash.Size(ui.Fill, ui.Px(sashPx))
						} else {
							sash = sash.Size(ui.Px(sashPx), ui.Fill)
						}
						if !o.Disabled {
							if isVert {
								sash = sash.Cursor(input.CursorResizeNS)
							} else {
								sash = sash.Cursor(input.CursorResizeEW)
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
						var actions input.AccessActions
						if !o.Disabled {
							actions = input.ActionIncrement | input.ActionDecrement | input.ActionSetValue
							if o.Collapsible {
								actions |= input.ActionExpand | input.ActionCollapse
							}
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
								curAvail := max(st.extentVal-sashSize, 0)
								cLo, cHi := splitRatioBounds(curAvail, o)
								o.OnDragEnd(clampRange(ratioState.Peek(), cLo, cHi))
							}
							ev.StopPropagation()
						}

						ariaMin := lo
						if isCollapsed && o.Collapsible {
							ariaMin = 0
						}
						sash = sash.
							Focus(ui.FocusNode{
								Disabled: o.Disabled,
								OnFocus:  func(bool) { st.focused.Set(true) },
								OnBlur:   func() { st.focused.Set(false) },
							}).
							Access(ui.Access{
								Role:        input.RoleSplitter,
								Label:       o.Label,
								Description: o.Description,
								TestID:      o.TestID,
								States:      states,
								Actions:     actions,
								Min:         float64(ariaMin * 100),
								Max:         float64(hi * 100),
								Now:         float64(effRatio * 100),
								Step:        float64(step * 100),
								OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
									if o.Disabled {
										return false
									}
									curAvail := max(st.extentVal-sashSize, 0)
									cLo, cHi := splitRatioBounds(curAvail, o)
									cur := clampRange(ratioState.Peek(), cLo, cHi)
									if st.collapsed.Peek() && o.Collapsible {
										cur = 0
									}
									switch kind {
									case input.AccessIncrement:
										st.collapsed.Set(false)
										applyRatio(clampRange(cur+step, cLo, cHi))
										return true
									case input.AccessDecrement:
										st.collapsed.Set(false)
										applyRatio(clampRange(cur-step, cLo, cHi))
										return true
									case input.AccessSetValue:
										txt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ev.Text), "%"))
										pct, err := strconv.ParseFloat(txt, 64)
										if err != nil || math.IsNaN(pct) || math.IsInf(pct, 0) {
											return false
										}
										st.collapsed.Set(false)
										applyRatio(clampRange(float32(pct/100), cLo, cHi))
										return true
									case input.AccessExpand:
										if o.Collapsible && st.collapsed.Peek() {
											return toggleCollapse()
										}
									case input.AccessCollapse:
										if o.Collapsible && !st.collapsed.Peek() {
											return toggleCollapse()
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
									if ev.Clicks == 2 && o.DefaultRatio > 0 {
										curAvail := max(st.extentVal-sashSize, 0)
										cLo, cHi := splitRatioBounds(curAvail, o)
										next := clampRange(o.DefaultRatio, cLo, cHi)
										st.collapsed.Set(false)
										applyRatio(next)
										ev.StopPropagation()
										return
									}
									ev.SetCapture()
									st.dragging = true
									st.moved = false
									st.dragState.Set(true)
									if isVert {
										st.startPos = ev.WindowY
									} else {
										st.startPos = ev.WindowX
									}
									st.startRatio = effRatio
									ev.StopPropagation()
								},
								OnPointerMove: func(ev *ui.InputEvent) {
									if !st.dragging || o.Disabled {
										return
									}
									curAvail := max(st.extentVal-sashSize, 0)
									if curAvail <= 0 {
										return
									}
									pos := ev.WindowX
									if isVert {
										pos = ev.WindowY
									}
									if !st.moved && pos == st.startPos {
										ev.StopPropagation()
										return
									}
									st.moved = true
									cLo, cHi := splitRatioBounds(curAvail, o)
									next := clampRange(st.startRatio+(pos-st.startPos)/curAvail, cLo, cHi)
									if st.collapsed.Peek() {
										st.collapsed.Set(false)
									}
									applyRatio(next)
									ev.StopPropagation()
								},
								OnPointerUp:     endDrag,
								OnPointerCancel: endDrag,
								OnKeyDown: func(ev *ui.InputEvent) {
									if o.Disabled || ev == nil || ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
										return
									}
									curAvail := max(st.extentVal-sashSize, 0)
									cLo, cHi := splitRatioBounds(curAvail, o)
									cur := clampRange(ratioState.Peek(), cLo, cHi)
									if st.collapsed.Peek() && o.Collapsible {
										cur = 0
									}
									d := step
									if ev.Mods&input.ModShift != 0 {
										d = largeStep
									}
									decKey, incKey := input.KeyLeft, input.KeyRight
									if isVert {
										decKey, incKey = input.KeyUp, input.KeyDown
									}
									switch ev.Key {
									case decKey:
										st.collapsed.Set(false)
										applyRatio(clampRange(cur-d, cLo, cHi))
										ev.StopPropagation()
									case incKey:
										st.collapsed.Set(false)
										applyRatio(clampRange(cur+d, cLo, cHi))
										ev.StopPropagation()
									case input.KeyHome:
										st.collapsed.Set(false)
										applyRatio(cLo)
										ev.StopPropagation()
									case input.KeyEnd:
										st.collapsed.Set(false)
										applyRatio(cHi)
										ev.StopPropagation()
									case input.KeyEnter:
										if isPlainKey(ev, input.KeyEnter) && toggleCollapse() {
											ev.StopPropagation()
										}
									}
								},
							})

						if renderSash != nil {
							renderSash(c, sash, SashState{
								Ratio:     effRatio,
								Dragging:  dragging,
								Hovered:   hovered,
								Focused:   focused,
								Collapsed: isCollapsed && o.Collapsible,
								Index:     0,
							})
						}
					})
				})

				secondSlot := initSplitPaneBox(ui.Box(c), secondMain, isVert)
				if renderSecond != nil {
					secondSlot.Body(func() {
						ui.Memo(c, paneGen, func(c *ui.Ctx, _ uint64) {
							renderSecond(c, ui.Box(c).Fill())
						})
					})
				}
			})
		})
	})

	return root
}

func splitRatioBounds(avail float32, o SplitPaneOpts) (lo, hi float32) {
	lo = clamp01(o.MinRatio)
	hi = o.MaxRatio
	if hi <= 0 {
		hi = 1
	} else {
		hi = clamp01(hi)
	}
	if hi < lo {
		hi = lo
	}
	if avail > 0 {
		if o.MinFirst > 0 {
			lo = max(lo, o.MinFirst/avail)
		}
		if o.MinSecond > 0 {
			hi = min(hi, 1-o.MinSecond/avail)
		}
		lo = clamp01(lo)
		hi = clamp01(hi)
		if hi < lo {
			minF := max(o.MinFirst, 0)
			minS := max(o.MinSecond, 0)
			if sum := minF + minS; sum > 0 {
				lo = clamp01(minF / sum)
			} else {
				lo = clamp01((lo + hi) * 0.5)
			}
			hi = lo
		}
	}
	return lo, hi
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampRange(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func isPlainKey(ev *ui.InputEvent, key input.Key) bool {
	return ev != nil && ev.Key == key && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0
}

// isPlainActivateKey reports whether ev is Enter or Space without shortcut
// modifiers (Ctrl, Super, or Alt) so modified presses reach window shortcuts.
func isPlainActivateKey(ev *ui.InputEvent) bool {
	return isPlainKey(ev, input.KeyEnter) || isPlainKey(ev, input.KeySpace)
}
