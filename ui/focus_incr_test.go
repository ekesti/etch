package ui

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/os/input"
)

type refFocusCandidate struct {
	id       NodeID
	tabIndex int
	order    int
}

// referenceBuildFocusOrder reproduces the pre-incremental O(N) full-tree walk + sort.
func referenceBuildFocusOrder(v *Root, trapRoot NodeID) ([]NodeID, map[NodeID]int) {
	var cands []refFocusCandidate
	order := 0
	var walk func(NodeID)
	walk = func(id NodeID) {
		if id == 0 || int(id) >= v.nodeLen() {
			return
		}
		hdr := v.hdr(id)
		if !hdr.isAlive() || hdr.Flags&(nodeFlagHidden|nodeFlagCollapsed) != 0 {
			return
		}
		if (hdr.InteractIdx != 0 || hdr.HitFlags&uint16(hit.FlagFocusable) != 0 || hdr.Flags&nodeFlagTextInput != 0) && hdr.Flags&nodeFlagDisabled == 0 {
			ti := 0
			focusable := hdr.HitFlags&uint16(hit.FlagFocusable) != 0 || (hdr.Flags&nodeFlagTextInput != 0 && v.textInputs[id].Client != nil)
			if idx := hdr.InteractIdx; idx != 0 {
				in := v.interactSlot(idx)
				disabled := in.hasFocusNode && in.focusNode.Disabled
				if !disabled && (focusable || in.hasFocusNode || in.hasTabIndex || in.onFocus != nil || in.onBlur != nil) {
					focusable = true
					if in.hasTabIndex {
						ti = in.tabIndex
					} else if in.hasFocusNode {
						ti = in.focusNode.TabIndex
					}
				} else {
					focusable = false
				}
			}
			if focusable && ti >= 0 {
				cands = append(cands, refFocusCandidate{id, ti, order})
				order++
			}
		}
		for ch := hdr.FirstChild; ch != 0; ch = v.hdr(ch).NextSibling {
			walk(ch)
		}
	}
	walk(trapRoot)
	slices.SortStableFunc(cands, func(a, b refFocusCandidate) int {
		if a.tabIndex != b.tabIndex {
			if a.tabIndex > 0 && (b.tabIndex <= 0 || a.tabIndex < b.tabIndex) {
				return -1
			}
			return 1
		}
		return a.order - b.order
	})
	out := make([]NodeID, len(cands))
	idxMap := make(map[NodeID]int, len(cands))
	for i, c := range cands {
		out[i] = c.id
		idxMap[c.id] = i
	}
	return out, idxMap
}

func assertFocusOrderMatchesRef(t *testing.T, v *Root, step string) {
	t.Helper()
	trapRoot := v.activeTrapRoot()
	wantOrder, wantIdx := referenceBuildFocusOrder(v, trapRoot)

	// 1. Verify forward sequence starting from 0.
	gotFwd := make([]NodeID, 0, len(wantOrder))
	cur := NodeID(0)
	for i := 0; i < len(wantOrder); i++ {
		nxt := v.focus.nextFocusNode(v, trapRoot, cur, false)
		if nxt == 0 {
			t.Fatalf("%s: forward step %d returned 0, want %d (len=%d)", step, i, wantOrder[i], len(wantOrder))
		}
		gotFwd = append(gotFwd, nxt)
		cur = nxt
	}
	if !slices.Equal(gotFwd, wantOrder) {
		t.Fatalf("%s: forward order mismatch:\ngot:  %v\nwant: %v", step, gotFwd, wantOrder)
	}
	if len(wantOrder) > 0 {
		wrap := v.focus.nextFocusNode(v, trapRoot, cur, false)
		if wrap != wantOrder[0] {
			t.Fatalf("%s: forward wrap got %d, want %d", step, wrap, wantOrder[0])
		}
	} else {
		if nxt := v.focus.nextFocusNode(v, trapRoot, 0, false); nxt != 0 {
			t.Fatalf("%s: empty forward got %d, want 0", step, nxt)
		}
		if prev := v.focus.nextFocusNode(v, trapRoot, 0, true); prev != 0 {
			t.Fatalf("%s: empty reverse got %d, want 0", step, prev)
		}
	}

	// 2. Verify reverse sequence starting from 0.
	gotRev := make([]NodeID, 0, len(wantOrder))
	cur = 0
	for i := 0; i < len(wantOrder); i++ {
		prev := v.focus.nextFocusNode(v, trapRoot, cur, true)
		if prev == 0 {
			t.Fatalf("%s: reverse step %d returned 0, want %d", step, i, wantOrder[len(wantOrder)-1-i])
		}
		gotRev = append(gotRev, prev)
		cur = prev
	}
	slices.Reverse(gotRev)
	if !slices.Equal(gotRev, wantOrder) {
		t.Fatalf("%s: reverse order mismatch:\ngot:  %v\nwant: %v", step, gotRev, wantOrder)
	}
	if len(wantOrder) > 0 {
		wrap := v.focus.nextFocusNode(v, trapRoot, cur, true)
		if wrap != wantOrder[len(wantOrder)-1] {
			t.Fatalf("%s: reverse wrap got %d, want %d", step, wrap, wantOrder[len(wantOrder)-1])
		}
	}

	// 3. Verify starting from an arbitrary out-of-order / unfocused node behaves like curIdx == -1.
	if len(wantOrder) > 0 {
		// Check handleTabNavigation end-to-end as well.
		v.Blur()
		if !v.handleTabNavigation(false) {
			t.Fatalf("%s: handleTabNavigation(false) returned false for non-empty order", step)
		}
		if v.focusedID() != wantOrder[0] {
			t.Fatalf("%s: handleTabNavigation(false) from Blur focused %d, want %d", step, v.focusedID(), wantOrder[0])
		}
		if len(wantOrder) > 1 {
			if !v.handleTabNavigation(false) {
				t.Fatalf("%s: second handleTabNavigation(false) returned false", step)
			}
			if v.focusedID() != wantOrder[1] {
				t.Fatalf("%s: second handleTabNavigation(false) focused %d, want %d", step, v.focusedID(), wantOrder[1])
			}
		}
		v.Blur()
		if !v.handleTabNavigation(true) {
			t.Fatalf("%s: handleTabNavigation(true) from Blur returned false", step)
		}
		if v.focusedID() != wantOrder[len(wantOrder)-1] {
			t.Fatalf("%s: handleTabNavigation(true) from Blur focused %d, want %d", step, v.focusedID(), wantOrder[len(wantOrder)-1])
		}
	}

	_ = wantIdx
}

type simChildSpec struct {
	key        int
	focusable  bool
	useFN      bool
	fnDisabled bool
	fnTabIdx   int
	hasTabIdx  bool
	tabIdx     int
	disabled   bool
	collapsed  bool
	hidden     bool
	onFocus    bool
	trap       bool
	children   []simChildSpec
}

type simSubtreeState struct {
	collapsed bool
	hidden    bool
	trap      bool
	items     []simChildSpec
}

func renderSimChild(c *Ctx, sp simChildSpec, nodeMap map[int]NodeID) {
	Key(c, sp.key, func() {
		h := Box(c).Size(Px(20), Px(20))
		nodeMap[sp.key] = h.id
		if sp.focusable {
			h = h.Focusable()
		}
		if sp.useFN {
			h = h.Focus(FocusNode{
				TabIndex: sp.fnTabIdx,
				Disabled: sp.fnDisabled,
				Trap:     sp.trap,
			})
		} else if sp.trap {
			h = h.Focus(FocusNode{Trap: true, RestoreFocus: true})
		}
		if sp.hasTabIdx {
			h = h.TabIndex(sp.tabIdx)
		}
		if sp.disabled {
			h = h.Disabled(true)
		}
		if sp.onFocus {
			h = h.OnFocus(func(bool) {})
		}
		if sp.collapsed {
			h = h.Collapsed()
		}
		if len(sp.children) > 0 {
			h.Body(func() {
				for _, ch := range sp.children {
					renderSimChild(c, ch, nodeMap)
				}
			})
		}
	})
}

func applyHiddenFlags(v *Root, items []simChildSpec, nodeMap map[int]NodeID) {
	for _, sp := range items {
		if id, ok := nodeMap[sp.key]; ok && v.nodeAlive(id) {
			was := v.hdr(id).Flags&nodeFlagHidden != 0
			if was != sp.hidden {
				if sp.hidden {
					v.hdr(id).Flags |= nodeFlagHidden
				} else {
					v.hdr(id).Flags &^= nodeFlagHidden
				}
				v.markFocusNode(id)
			}
		}
		applyHiddenFlags(v, sp.children, nodeMap)
	}
}

func TestFocusOrderIncrementalEquivalence(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewSource(42))
	nextKey := 100
	var newSpec func(depth int) simChildSpec
	newSpec = func(depth int) simChildSpec {
		k := nextKey
		nextKey++
		tabChoices := []int{-1, 0, 0, 0, 1, 2, 3, 5}
		sp := simChildSpec{
			key:        k,
			focusable:  rng.Intn(10) < 6,
			useFN:      rng.Intn(6) == 0,
			fnDisabled: rng.Intn(5) == 0,
			fnTabIdx:   tabChoices[rng.Intn(len(tabChoices))],
			hasTabIdx:  rng.Intn(4) == 0,
			tabIdx:     tabChoices[rng.Intn(len(tabChoices))],
			disabled:   rng.Intn(6) == 0,
			collapsed:  rng.Intn(8) == 0,
			hidden:     rng.Intn(10) == 0,
			onFocus:    rng.Intn(6) == 0,
		}
		if depth > 0 {
			nCh := rng.Intn(4)
			for i := 0; i < nCh; i++ {
				sp.children = append(sp.children, newSpec(depth-1))
			}
		}
		return sp
	}

	const numScopes = 6
	subtrees := make([]*State[simSubtreeState], numScopes)
	scopeNodes := make([]NodeID, numScopes)
	nodeMaps := make([]map[int]NodeID, numScopes)
	for i := range numScopes {
		nodeMaps[i] = make(map[int]NodeID)
		initItems := make([]simChildSpec, 3)
		for j := range initItems {
			initItems[j] = newSpec(2)
		}
		subtrees[i] = NewState(simSubtreeState{items: initItems})
	}
	modalOpen := NewState(false)
	modalItems := NewState([]simChildSpec{newSpec(1), newSpec(1)})
	modalNodeMap := make(map[int]NodeID)

	surf := rt.NewSurface(nil, 800, 600, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(800), Px(600)).Body(func() {
			for i := range numScopes {
				idx := i
				Key(c, i+1, func() {
					Scope(c, func(sc *Ctx) {
						st := subtrees[idx].Get(sc)
						scopeNodes[idx] = sc.curParent
						h := Box(sc).Size(Px(100), Px(50))
						if st.trap {
							h = h.Focus(FocusNode{Trap: true, RestoreFocus: true})
						}
						if st.collapsed {
							h = h.Collapsed()
						}
						h.Body(func() {
							for _, sp := range st.items {
								renderSimChild(sc, sp, nodeMaps[idx])
							}
						})
					})
				})
			}
			if modalOpen.Get(c) {
				Box(c).Absolute().Portal(PortalOpts{Modal: true, FocusTrap: true}).Body(func() {
					for _, sp := range modalItems.Get(c) {
						renderSimChild(c, sp, modalNodeMap)
					}
				})
			}
		})
	}, RootOpts{DisableTasks: true})

	v.rebuildFrame()
	for i := range numScopes {
		applyHiddenFlags(v, subtrees[i].Peek().items, nodeMaps[i])
	}
	assertFocusOrderMatchesRef(t, v, "initial")

	for step := range 250 {
		op := rng.Intn(9)
		si := rng.Intn(numScopes)
		st := subtrees[si].Peek()
		switch op {
		case 0: // Mount new subtree inside scope si
			if len(st.items) < 12 {
				pos := 0
				if len(st.items) > 0 {
					pos = rng.Intn(len(st.items) + 1)
				}
				st.items = slices.Insert(st.items, pos, newSpec(2))
				subtrees[si].Set(st)
			}
		case 1: // Unmount subtree inside scope si
			if len(st.items) > 0 {
				pos := rng.Intn(len(st.items))
				st.items = slices.Delete(st.items, pos, pos+1)
				subtrees[si].Set(st)
			}
		case 2: // Reorder children inside scope si
			if len(st.items) >= 2 {
				rng.Shuffle(len(st.items), func(a, b int) {
					st.items[a], st.items[b] = st.items[b], st.items[a]
				})
				subtrees[si].Set(st)
			}
		case 3: // Toggle scope collapsed / hidden
			if rng.Intn(2) == 0 {
				st.collapsed = !st.collapsed
				subtrees[si].Set(st)
			} else if id := scopeNodes[si]; id != 0 && v.nodeAlive(id) {
				st.hidden = !st.hidden
				if st.hidden {
					v.hdr(id).Flags |= nodeFlagHidden
				} else {
					v.hdr(id).Flags &^= nodeFlagHidden
				}
				v.markFocusNode(id)
			}
		case 4: // Mutate a child's properties (drop/add Focusable, TabIndex, Disabled, Collapsed, children)
			if len(st.items) > 0 {
				pos := rng.Intn(len(st.items))
				ch := st.items[pos]
				switch rng.Intn(6) {
				case 0:
					ch.focusable = !ch.focusable
				case 1:
					ch.disabled = !ch.disabled
				case 2:
					ch.collapsed = !ch.collapsed
				case 3:
					ch.hasTabIdx = !ch.hasTabIdx
					ch.tabIdx = []int{-1, 0, 1, 2, 4}[rng.Intn(5)]
				case 4:
					ch.useFN = !ch.useFN
					ch.fnDisabled = !ch.fnDisabled
					ch.fnTabIdx = []int{-1, 0, 1, 3}[rng.Intn(4)]
				case 5:
					if len(ch.children) > 0 && rng.Intn(2) == 0 {
						rng.Shuffle(len(ch.children), func(a, b int) {
							ch.children[a], ch.children[b] = ch.children[b], ch.children[a]
						})
					} else if len(ch.children) < 4 {
						ch.children = append(ch.children, newSpec(1))
					} else {
						ch.children = ch.children[:len(ch.children)-1]
					}
				}
				st.items[pos] = ch
				subtrees[si].Set(st)
			}
		case 5: // Direct Handle mutation without rebuild (Disabled / Focusable / TabIndex / Collapsed)
			if len(st.items) > 0 {
				sp := st.items[rng.Intn(len(st.items))]
				if id, ok := nodeMaps[si][sp.key]; ok && v.nodeAlive(id) {
					h := Node{c: &v.ctx, id: id, gen: v.hdr(id).Gen}
					switch rng.Intn(4) {
					case 0:
						h.Disabled(rng.Intn(2) == 0)
					case 1:
						h.Focusable()
					case 2:
						h.TabIndex([]int{-1, 0, 1, 2}[rng.Intn(4)])
					case 3:
						h.Collapsed()
					}
				}
			}
		case 6: // Toggle FocusTrap on a scope
			st.trap = !st.trap
			subtrees[si].Set(st)
		case 7: // Toggle modal portal + mutate modal children
			if rng.Intn(2) == 0 {
				modalOpen.Set(!modalOpen.Peek())
			} else {
				mi := modalItems.Peek()
				if len(mi) > 0 {
					mi[0].focusable = !mi[0].focusable
					mi[0].collapsed = !mi[0].collapsed
				}
				modalItems.Set(mi)
			}
		case 8: // Direct nodeFlagHidden toggle on a child
			if len(st.items) > 0 {
				pos := rng.Intn(len(st.items))
				st.items[pos].hidden = !st.items[pos].hidden
				subtrees[si].Set(st)
			}
		}

		v.rebuildFrame()
		for i := range numScopes {
			applyHiddenFlags(v, subtrees[i].Peek().items, nodeMaps[i])
		}
		if modalOpen.Peek() {
			applyHiddenFlags(v, modalItems.Peek(), modalNodeMap)
		}
		assertFocusOrderMatchesRef(t, v, fmt.Sprintf("step=%d op=%d scope=%d", step, op, si))
	}
}

type dummyTextInputClient struct{}

func (dummyTextInputClient) TextForRange(r input.TextRange) (string, input.TextRange) {
	return "", r
}
func (dummyTextInputClient) Selection() input.TextSelection                          { return input.TextSelection{} }
func (dummyTextInputClient) MarkedRange() (input.TextRange, bool)                    { return input.TextRange{}, false }
func (dummyTextInputClient) ReplaceText(*input.TextRange, string)                    {}
func (dummyTextInputClient) SetMarkedText(*input.TextRange, string, input.TextRange) {}
func (dummyTextInputClient) UnmarkText()                                             {}
func (dummyTextInputClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	return geom.RectF{}, r, false
}
func (dummyTextInputClient) IndexForPoint(x, y float64) (int, bool) { return 0, false }

func TestFocusOrderEdgeCases(t *testing.T) {
	t.Parallel()

	// Test TextInput, TabIndex(-1), nested FocusTrap inside modal Portal, and root collapse/uncollapse.
	hasTI := NewState(true)
	keepFocusable := NewState(true)
	nestedTrap := NewState(true)
	var negNode, rootID NodeID

	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		root := Col(c).Size(Px(400), Px(300))
		rootID = root.id
		root.Body(func() {
			neg := Box(c).Size(Px(40), Px(20)).Focusable().TabIndex(-1)
			negNode = neg.id

			b1 := Box(c).Size(Px(40), Px(20))
			if keepFocusable.Get(c) {
				b1 = b1.Focusable().TabIndex(2)
			}

			ti := Box(c).Size(Px(40), Px(20))
			if hasTI.Get(c) {
				ti = ti.TextInput(TextInputOpts{Client: dummyTextInputClient{}})
			}

			Box(c).Absolute().Portal(PortalOpts{Modal: true}).Body(func() {
				Box(c).Size(Px(20), Px(20)).Focusable()
				inner := Box(c).Size(Px(20), Px(20))
				if nestedTrap.Get(c) {
					inner = inner.Focus(FocusNode{Trap: true, RestoreFocus: true})
				}
				inner.Body(func() {
					Box(c).Size(Px(10), Px(10)).Focusable().TabIndex(3)
					Box(c).Size(Px(10), Px(10)).Focusable()
				})
			})
		})
	}, RootOpts{DisableTasks: true})

	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "edge-init")

	// Programmatic focus on TabIndex(-1) outside trap; Tab should still land on first in-trap item.
	v.setFocusedNode(negNode, FocusOpts{}, true)
	assertFocusOrderMatchesRef(t, v, "edge-neg-focus")

	// Toggle nested FocusTrap off (falls back to modal portal).
	nestedTrap.Set(false)
	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "edge-nested-trap-off")

	// Drop Focusable + TextInput on reused nodes.
	hasTI.Set(false)
	keepFocusable.Set(false)
	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "edge-drop-focusable")

	// Restore and collapse root directly.
	hasTI.Set(true)
	keepFocusable.Set(true)
	v.rebuildFrame()
	v.hdr(rootID).Flags |= nodeFlagCollapsed
	v.markFocusNode(rootID)
	assertFocusOrderMatchesRef(t, v, "edge-root-collapsed")

	v.hdr(rootID).Flags &^= nodeFlagCollapsed
	v.markFocusNode(rootID)
	assertFocusOrderMatchesRef(t, v, "edge-root-uncollapsed")
}

func TestFocusOrderMultiBlockTrap(t *testing.T) {
	t.Parallel()

	// Exercise partial-block boundaries ([segStart, segEnd) spanning multiple 64-entry blocks)
	// inside a single scope with mixed TabIndex > 0, TabIndex == 0, and nested scopes.
	trapOn := NewState(true)
	toggleDisable := NewState(false)
	surf := rt.NewSurface(nil, 400, 300, 1)
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(400), Px(300)).Body(func() {
			for i := 0; i < 5; i++ {
				Key(c, i, func() {
					h := Box(c).Size(Px(10), Px(10)).Focusable()
					if i == 1 {
						h = h.TabIndex(4)
					}
				})
			}
			trap := Box(c).Size(Px(200), Px(200))
			if trapOn.Get(c) {
				trap = trap.Focus(FocusNode{Trap: true, RestoreFocus: true})
			}
			trap.Body(func() {
				for i := 0; i < 140; i++ {
					idx := i
					Key(c, 100+idx, func() {
						h := Box(c).Size(Px(10), Px(10)).Focusable()
						if idx == 5 || idx == 70 || idx == 130 {
							h = h.TabIndex(1 + (idx % 3))
						}
						if idx == 65 && toggleDisable.Get(c) {
							h = h.Disabled(true)
						}
					})
				}
				Scope(c, func(sc *Ctx) {
					Box(sc).Size(Px(10), Px(10)).Focusable().TabIndex(1)
					Box(sc).Size(Px(10), Px(10)).Focusable()
				})
			})
			for i := 0; i < 10; i++ {
				Key(c, 500+i, func() {
					Box(c).Size(Px(10), Px(10)).Focusable()
				})
			}
		})
	}, RootOpts{DisableTasks: true})

	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "multiblock-trap-on")

	toggleDisable.Set(true)
	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "multiblock-trap-disable-mid")

	trapOn.Set(false)
	v.rebuildFrame()
	assertFocusOrderMatchesRef(t, v, "multiblock-trap-off")
}

func buildLargeFocusTree(numScopes, nodesPerScope int, withTraps bool) (*Root, *State[bool], NodeID, NodeID) {
	mutToggle := NewState(false)
	var targetNode, secondNode NodeID
	surf := rt.NewSurface(nil, 800, 600, 1)
	v := newView(surf, func(c *Ctx) {
		root := Col(c).Size(Px(800), Px(600))
		if withTraps {
			root = root.Focus(FocusNode{Trap: true, RestoreFocus: true})
		}
		root.Body(func() {
			for s := range numScopes {
				scIdx := s
				Key(c, s+1, func() {
					Scope(c, func(sc *Ctx) {
						Box(sc).Size(Px(50), Px(20)).Body(func() {
							limit := nodesPerScope
							if scIdx == 0 && mutToggle.Get(sc) {
								limit = nodesPerScope - 1
							}
							for j := 0; j < limit; j++ {
								Key(sc, j+1, func() {
									h := Box(sc).Size(Px(10), Px(10))
									if j%2 == 0 {
										h = h.Focusable()
										if j == 0 && scIdx%50 == 0 {
											h = h.TabIndex(1 + (scIdx % 3))
										}
									}
									if scIdx == numScopes/2 && j == 0 {
										targetNode = h.id
									}
									if scIdx == numScopes/2 && j == 2 {
										secondNode = h.id
									}
								})
							}
						})
					})
				})
			}
		})
	}, RootOpts{DisableTasks: true})
	v.rebuildFrame()
	return v, mutToggle, targetNode, secondNode
}

func TestFocusOrderZeroAllocs(t *testing.T) {
	v, mutToggle, targetNode, _ := buildLargeFocusTree(100, 10, false)
	// Warm up both Tab and Shift-Tab, plus a few scope rebuilds so scratch buffers & free lists reach steady capacity.
	for range 4 {
		mutToggle.Set(!mutToggle.Peek())
		v.rebuildFrame()
		v.handleTabNavigation(false)
		v.handleTabNavigation(true)
	}

	// 1. Steady-state next/prev queries: 0 allocs.
	allocsQuery := testing.AllocsPerRun(100, func() {
		v.handleTabNavigation(false)
		v.handleTabNavigation(true)
	})
	if allocsQuery != 0 {
		t.Fatalf("steady-state next/prev query allocs = %v, want 0", allocsQuery)
	}

	// 2. Single-node Disabled toggle + Tab query: 0 allocs.
	disabled := false
	allocsNodeToggle := testing.AllocsPerRun(100, func() {
		disabled = !disabled
		Node{c: &v.ctx, id: targetNode, gen: v.hdr(targetNode).Gen}.Disabled(disabled)
		v.handleTabNavigation(false)
	})
	if allocsNodeToggle != 0 {
		t.Fatalf("single-node toggle + query allocs = %v, want 0", allocsNodeToggle)
	}

	// 3. Single-subtree Scope rebuild + Tab query: 0 allocs after warm-up.
	allocsSubtree := testing.AllocsPerRun(100, func() {
		mutToggle.Set(!mutToggle.Peek())
		v.rebuildFrame()
		v.handleTabNavigation(false)
	})
	if allocsSubtree != 0 {
		t.Fatalf("single-subtree rebuild + query allocs = %v, want 0", allocsSubtree)
	}

	// 4. Trapped subtree with TabIndex > 0 nodes: 0 allocs in steady state.
	vt, _, _, _ := buildLargeFocusTree(100, 10, true)
	for range 4 {
		vt.handleTabNavigation(false)
		vt.handleTabNavigation(true)
	}
	allocsTrap := testing.AllocsPerRun(100, func() {
		vt.handleTabNavigation(false)
		vt.handleTabNavigation(true)
	})
	if allocsTrap != 0 {
		t.Fatalf("trapped subtree next/prev query allocs = %v, want 0", allocsTrap)
	}
}

func BenchmarkFocusOrderSingleSubtreeMutation(b *testing.B) {
	sizes := []int{1000, 10000, 100000}
	const nodesPerScope = 10

	for _, n := range sizes {
		numScopes := n / nodesPerScope
		b.Run(fmt.Sprintf("ScopeRebuild_Incremental/N=%d", n), func(b *testing.B) {
			v, mutToggle, _, _ := buildLargeFocusTree(numScopes, nodesPerScope, false)
			for range 4 {
				mutToggle.Set(!mutToggle.Peek())
				v.buildDirty()
				v.handleTabNavigation(false)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				mutToggle.Set(!mutToggle.Peek())
				v.buildDirty()
				v.handleTabNavigation(false)
			}
		})

		b.Run(fmt.Sprintf("ScopeRebuild_OldFullRebuild/N=%d", n), func(b *testing.B) {
			v, mutToggle, _, _ := buildLargeFocusTree(numScopes, nodesPerScope, false)
			for range 4 {
				mutToggle.Set(!mutToggle.Peek())
				v.buildDirty()
				_, _ = referenceBuildFocusOrder(v, v.activeTrapRoot())
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				mutToggle.Set(!mutToggle.Peek())
				v.buildDirty()
				cands, _ := referenceBuildFocusOrder(v, v.activeTrapRoot())
				if len(cands) == 0 {
					b.Fatal("empty")
				}
			}
		})

		b.Run(fmt.Sprintf("NodeToggle_Incremental/N=%d", n), func(b *testing.B) {
			v, _, targetNode, _ := buildLargeFocusTree(numScopes, nodesPerScope, false)
			v.handleTabNavigation(false)
			disabled := false
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				disabled = !disabled
				Node{c: &v.ctx, id: targetNode, gen: v.hdr(targetNode).Gen}.Disabled(disabled)
				v.handleTabNavigation(false)
			}
		})

		b.Run(fmt.Sprintf("NodeToggle_OldFullRebuild/N=%d", n), func(b *testing.B) {
			v, _, targetNode, _ := buildLargeFocusTree(numScopes, nodesPerScope, false)
			_, _ = referenceBuildFocusOrder(v, v.activeTrapRoot())
			disabled := false
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				disabled = !disabled
				Node{c: &v.ctx, id: targetNode, gen: v.hdr(targetNode).Gen}.Disabled(disabled)
				cands, _ := referenceBuildFocusOrder(v, v.activeTrapRoot())
				if len(cands) == 0 {
					b.Fatal("empty")
				}
			}
		})
	}
}
