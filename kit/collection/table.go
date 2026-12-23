package collection

import (
	"slices"
	"strconv"

	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// SortDir specifies the column sort direction for Table headers.
type SortDir uint8

const (
	SortNone SortDir = iota
	SortAsc
	SortDesc
)

// TableColumn describes a column definition for a headless Table.
type TableColumn struct {
	ID        string
	Label     string
	Width     float32
	MinWidth  float32
	MaxWidth  float32
	Sortable  bool
	Resizable bool
}

// TableState holds reactive sort, column width, row selection, and data version
// state for a Table. Row selection is keyed by TableOpts.RowKey, so it follows
// rows through sorting and filtering.
type TableState struct {
	sortCol   *ui.State[string]
	sortDir   *ui.State[SortDir]
	colWidths *ui.State[[]float32]
	selection *focus.SelectionModel[string]
	version   *ui.State[uint64]

	colWidthSigs []*ui.State[float32]
	colWidthMap  map[string]*ui.State[float32]
}

func tableColKeys(cols []TableColumn) []string {
	keys := make([]string, len(cols))
	if len(cols) == 0 {
		return keys
	}
	seen := make(map[string]int, len(cols))
	for i, col := range cols {
		base := "pos:" + strconv.Itoa(i)
		if col.ID != "" {
			base = "id:" + col.ID
		}
		occ := seen[base]
		seen[base] = occ + 1
		if occ > 0 {
			keys[i] = base + "#" + strconv.Itoa(occ)
		} else {
			keys[i] = base
		}
	}
	return keys
}

func initTableState(s *TableState, cols []TableColumn, mode focus.SelectionMode) {
	colKeys := tableColKeys(cols)
	widths := make([]float32, len(cols))
	s.colWidthMap = make(map[string]*ui.State[float32], len(cols))
	s.colWidthSigs = make([]*ui.State[float32], len(cols))
	for i, col := range cols {
		w := clampColWidth(defaultColWidth(col.Width), col)
		widths[i] = w
		sig := ui.NewState(w)
		s.colWidthMap[colKeys[i]] = sig
		s.colWidthSigs[i] = sig
	}
	s.sortCol = ui.NewState("")
	s.sortDir = ui.NewState(SortNone)
	s.colWidths = ui.NewState(widths)
	s.selection = focus.NewSelectionModel[string](mode)
	s.version = ui.NewState(uint64(0))
}

// NewTableState creates a reactive TableState seeded from cols and selection mode.
func NewTableState(cols []TableColumn, mode focus.SelectionMode) *TableState {
	s := &TableState{}
	initTableState(s, cols, mode)
	return s
}

// UseTableState pins a TableState created with NewTableState to the active ui.Scope.
func UseTableState(c *ui.Ctx, cols []TableColumn, mode focus.SelectionMode) *TableState {
	return ui.Use(c, func(s *TableState) { initTableState(s, cols, mode) })
}

// Selection returns the row selection, keyed by TableOpts.RowKey.
func (s *TableState) Selection() *focus.SelectionModel[string] {
	if s == nil {
		return nil
	}
	return s.selection
}

// Sort returns the active sort column ID and direction. A non-nil c subscribes
// the current scope to sort changes.
func (s *TableState) Sort(c *ui.Ctx) (colID string, dir SortDir) {
	if s == nil {
		return "", SortNone
	}
	if c == nil {
		return s.sortCol.Peek(), s.sortDir.Peek()
	}
	return s.sortCol.Get(c), s.sortDir.Get(c)
}

// ColWidths returns a copy of the current column widths in DIPs.
func (s *TableState) ColWidths() []float32 {
	if s == nil {
		return nil
	}
	if len(s.colWidthSigs) > 0 {
		return s.snapshotWidths(len(s.colWidthSigs))
	}
	return slices.Clone(s.colWidths.Peek())
}

// Version returns the data version; a non-nil c subscribes the current scope.
func (s *TableState) Version(c *ui.Ctx) uint64 {
	if s == nil {
		return 0
	}
	if c == nil {
		return s.version.Peek()
	}
	return s.version.Get(c)
}

// BumpVersion increments Version so virtualized table rows refresh cleanly.
func (s *TableState) BumpVersion() {
	if s != nil {
		s.version.Set(s.version.Peek() + 1)
	}
}

func (s *TableState) ensureColWidthSigsForCols(cols []TableColumn, colKeys []string) []*ui.State[float32] {
	if s == nil {
		return nil
	}
	if s.colWidthMap == nil {
		s.colWidthMap = make(map[string]*ui.State[float32], len(cols))
	}
	sigs := make([]*ui.State[float32], len(cols))
	for i, col := range cols {
		ck := colKeys[i]
		sig, ok := s.colWidthMap[ck]
		if !ok {
			w := clampColWidth(defaultColWidth(col.Width), col)
			sig = ui.NewState(w)
			s.colWidthMap[ck] = sig
		} else {
			cur := sig.Peek()
			clamped := clampColWidth(cur, col)
			if clamped != cur {
				sig.Set(clamped)
			}
		}
		sigs[i] = sig
	}
	s.colWidthSigs = sigs
	return sigs
}

func (s *TableState) snapshotWidths(n int) []float32 {
	out := make([]float32, n)
	for i := range n {
		if i < len(s.colWidthSigs) {
			out[i] = s.colWidthSigs[i].Peek()
		}
	}
	return out
}

// SetSort updates the sort column and direction and bumps Version.
func (s *TableState) SetSort(colID string, dir SortDir) {
	if s == nil {
		return
	}
	s.sortCol.Set(colID)
	s.sortDir.Set(dir)
	s.BumpVersion()
}

// TableHeaderCellParts passes pre-wired header cell and resize handles to renderHeader.
type TableHeaderCellParts struct {
	Handle       ui.Node
	Column       TableColumn
	ColIndex     int
	SortDir      SortDir
	Width        float32
	ResizeHandle ui.Node
}

// TableCellParts passes a pre-wired body cell handle (RoleCell, sized to the
// column width; focusable in GridMode) and its row/column context to renderCell.
type TableCellParts[T any] struct {
	Handle   ui.Node
	Row      T
	RowIndex int
	RowKey   string
	Column   TableColumn
	ColIndex int
	Width    float32
	Selected bool
}

// TableRowParts exposes live row handle, data, selection, and column widths.
type TableRowParts[T any] struct {
	Handle    ui.Node
	Row       T
	RowIndex  int
	RowKey    string
	Selected  bool
	ColWidths []float32
}

// TableOpts configures a headless Table or interactive Grid.
//
// RowKey identifies rows for selection so it survives sorting and filtering.
// Without RowKey, string rows are keyed by value and other rows by position
// (selection then stays with the position when rows are reordered).
// ViewportHeight fixes the virtualized body viewport height in DIPs.
type TableOpts[T any] struct {
	RowKey             func(T) string
	Scroll             *ui.ScrollState
	RowHeight          float32
	EstimatedRowHeight float32
	ViewportHeight     float32
	Overscan           int
	GridMode           bool
	Label              string
	Description        string
	TestID             string
	OnSort             func(colID string, dir SortDir)
	OnResize           func(colID string, width float32)
	OnResizeEnd        func(colID string, width float32)
	OnRowClick         func(idx int, row T)
	OnActivate         func(idx int, row T)
	AccessRow          func(idx int, row T) string
	RowTestID          func(idx int, row T) string
	RenderRow          func(c *ui.Ctx, p TableRowParts[T], renderCells func())
}

type tableVarRowItem struct {
	idx int
	key strOccKey
	gen uint64
}

func tableVarRowKey(v tableVarRowItem) strOccKey {
	return v.key
}

type tableController struct {
	fallbackState   *TableState
	rowIsString     bool
	idxKeys         []string
	keyBuf          []string
	resizeActive    bool
	resizeColKey    string
	resizeStartX    float32
	resizeStartW    float32
	cellRefs        []*ui.Ref
	rowRefs         []*ui.Ref
	mountedCells    map[uint64]*ui.Ref
	mountedRows     map[int]*ui.Ref
	activeRow       *ui.State[int]
	activeCol       *ui.State[int]
	pendingFocusRow int
	pendingFocusCol int
	varRowBuf       []tableVarRowItem
	varRowGen       uint64
}

// indexKey returns the cached decimal key for row position i so position-keyed
// selection never formats strings on the per-frame path.
func (t *tableController) indexKey(i int) string {
	for len(t.idxKeys) <= i {
		t.idxKeys = append(t.idxKeys, strconv.Itoa(len(t.idxKeys)))
	}
	return t.idxKeys[i]
}

func defaultColWidth(w float32) float32 {
	if w <= 0 {
		return 120
	}
	return w
}

func clampColWidth(w float32, col TableColumn) float32 {
	minW := col.MinWidth
	if minW <= 0 {
		minW = 32
	}
	if w < minW {
		w = minW
	}
	if col.MaxWidth > 0 && w > col.MaxWidth {
		w = col.MaxWidth
	}
	return w
}

func nextSortDir(curCol string, curDir SortDir, colID string) SortDir {
	if curCol != colID {
		return SortAsc
	}
	switch curDir {
	case SortNone:
		return SortAsc
	case SortAsc:
		return SortDesc
	default:
		return SortNone
	}
}

func cellCoordKey(rowIdx, colIdx int) uint64 {
	return (uint64(uint32(rowIdx)) << 32) | uint64(uint32(colIdx))
}

func scrollAxisIntoView(scroll *ui.ScrollState, itemIdx int, itemExtent, viewportExtent float32, horizontal bool) {
	if scroll == nil || itemExtent <= 0 {
		return
	}
	sx, sy := scroll.Offset()
	vpW, vpH := scroll.ViewportSize()
	vp := viewportExtent
	if vp <= 0 {
		if horizontal {
			vp = vpW
		} else {
			vp = vpH
		}
	}
	cur := sy
	if horizontal {
		cur = sx
	}
	itemStart := float32(itemIdx) * itemExtent
	itemEnd := itemStart + itemExtent
	next := cur
	if itemStart < cur {
		next = itemStart
	} else if vp > 0 && itemEnd > cur+vp {
		next = itemEnd - vp
	}
	if next != cur {
		if horizontal {
			scroll.ScrollTo(next, sy)
		} else {
			scroll.ScrollTo(sx, next)
		}
	}
}

func scrollRowIntoView(scroll *ui.ScrollState, rowIdx int, rowHeight, viewportHeight float32) {
	scrollAxisIntoView(scroll, rowIdx, rowHeight, viewportHeight, false)
}

// Table renders a headless, WAI-ARIA compliant Table (or Grid when GridMode is
// true) with sticky headers, sortable columns, pointer-capture resizable columns,
// single/multi row selection, and pull-based ui.ForN virtualization when
// Scroll and RowHeight are provided.
func Table[T any](
	c *ui.Ctx,
	rows []T,
	cols []TableColumn,
	state *TableState,
	renderHeader func(c *ui.Ctx, p TableHeaderCellParts),
	renderCell func(c *ui.Ctx, p TableCellParts[T]),
	opts ...TableOpts[T],
) ui.Node {
	var o TableOpts[T]
	if len(opts) > 0 {
		o = opts[0]
	}

	uniformVirt := o.Scroll != nil && o.RowHeight > 0
	varVirt := o.Scroll != nil && o.RowHeight <= 0 && o.EstimatedRowHeight > 0
	virtualized := uniformVirt || varVirt
	role := input.RoleTable
	if o.GridMode {
		role = input.RoleGrid
	}
	var tableStates input.AccessStates
	if state != nil && state.selection.Mode() == focus.SelectionMultiple {
		tableStates |= input.AccessMultiselectable
	}

	root := ui.Col(c).
		Access(ui.Access{
			Role:        role,
			Label:       o.Label,
			Description: o.Description,
			TestID:      o.TestID,
			RowCount:    1 + len(rows),
			ColCount:    len(cols),
			States:      tableStates,
		})

	root.Body(func() {
		ui.Scope(c, func(c *ui.Ctx) {
			ctrl := ui.Use(c, func(tc *tableController) {
				_, isStr := any(*new(T)).(string)
				tc.rowIsString = isStr
				tc.mountedCells = make(map[uint64]*ui.Ref, 64)
				tc.mountedRows = make(map[int]*ui.Ref, 32)
				tc.activeRow = ui.NewState(0)
				tc.activeCol = ui.NewState(0)
				tc.pendingFocusRow = -1
				tc.pendingFocusCol = -1
			})

			st := state
			if st == nil {
				if ctrl.fallbackState == nil {
					ctrl.fallbackState = NewTableState(cols, focus.SelectionSingle)
				}
				st = ctrl.fallbackState
			}

			sortCol, sortDir := st.Sort(c)
			_ = st.version.Get(c)
			sel := st.selection
			rowKey := func(i int) string {
				if o.RowKey != nil {
					return o.RowKey(rows[i])
				}
				if ctrl.rowIsString {
					return any(rows[i]).(string)
				}
				return ctrl.indexKey(i)
			}

			if ctrl.pendingFocusRow >= len(rows) {
				ctrl.pendingFocusRow = -1
				ctrl.pendingFocusCol = -1
			}
			if ctrl.pendingFocusCol >= len(cols) {
				ctrl.pendingFocusCol = -1
			}

			colKeys := tableColKeys(cols)
			colSigs := st.ensureColWidthSigsForCols(cols, colKeys)

			toggleSort := func(col TableColumn) {
				if !col.Sortable {
					return
				}
				curCol, curDir := st.Sort(nil)
				nextDir := nextSortDir(curCol, curDir, col.ID)
				nextCol := col.ID
				if nextDir == SortNone {
					nextCol = ""
				}
				st.SetSort(nextCol, nextDir)
				if o.OnSort != nil {
					o.OnSort(col.ID, nextDir)
				}
			}

			if o.GridMode && !virtualized {
				needCells := len(rows) * len(cols)
				if cap(ctrl.cellRefs) < needCells {
					ctrl.cellRefs = make([]*ui.Ref, needCells)
				} else {
					if len(ctrl.cellRefs) > needCells {
						clear(ctrl.cellRefs[needCells:])
					}
					ctrl.cellRefs = ctrl.cellRefs[:needCells]
				}
			} else if len(ctrl.cellRefs) > 0 {
				clear(ctrl.cellRefs)
				ctrl.cellRefs = ctrl.cellRefs[:0]
			}
			if !o.GridMode && !virtualized {
				needRows := len(rows)
				if cap(ctrl.rowRefs) < needRows {
					ctrl.rowRefs = make([]*ui.Ref, needRows)
				} else {
					if len(ctrl.rowRefs) > needRows {
						clear(ctrl.rowRefs[needRows:])
					}
					ctrl.rowRefs = ctrl.rowRefs[:needRows]
				}
			} else if len(ctrl.rowRefs) > 0 {
				clear(ctrl.rowRefs)
				ctrl.rowRefs = ctrl.rowRefs[:0]
			}

			clampActiveRow := func(v int) int {
				if len(rows) == 0 {
					return -1
				}
				if v < 0 {
					return 0
				}
				if v >= len(rows) {
					return len(rows) - 1
				}
				return v
			}
			clampActiveCol := func(v int) int {
				if len(cols) == 0 {
					return -1
				}
				if v < 0 {
					return 0
				}
				if v >= len(cols) {
					return len(cols) - 1
				}
				return v
			}
			pageStep := func() int {
				rowH := o.RowHeight
				if rowH <= 0 {
					rowH = o.EstimatedRowHeight
				}
				vpH := o.ViewportHeight
				if vpH <= 0 && o.Scroll != nil {
					_, vpH = o.Scroll.ViewportSize()
				}
				if rowH > 0 && vpH > 0 {
					return max(int(vpH/rowH), 1)
				}
				return 10
			}

			innerTbl := ui.Col(c).Size(ui.Fill, ui.Hug)
			if virtualized || o.Scroll != nil {
				innerTbl = innerTbl.Fill()
			}
			innerTbl.Body(func() {
				buildHeaderCells := func() {
					for ci, colVal := range cols {
						colIdx := ci
						col := colVal
						colKey := colKeys[colIdx]
						colSig := colSigs[colIdx]
						colSortDir := SortNone
						if sortCol == col.ID {
							colSortDir = sortDir
						}

						ui.Key(c, colKey, func() {
							ui.Scope(c, func(hc *ui.Ctx) {
								w := clampColWidth(colSig.Get(hc), col)
								colSlot := ui.Row(hc).Size(ui.Px(w), ui.Hug)
								colSlot.Body(func() {
									var hdrStates input.AccessStates
									var hdrActions input.AccessActions
									if col.Sortable {
										hdrStates |= input.AccessFocusable
										hdrActions |= input.ActionPress
									}
									switch colSortDir {
									case SortAsc:
										hdrStates |= input.AccessSortAscending
									case SortDesc:
										hdrStates |= input.AccessSortDescending
									}

									hdrH := ui.Row(hc).
										Size(ui.Fill, ui.Hug).
										Access(ui.Access{
											Role:     input.RoleColumnHeader,
											Label:    col.Label,
											ColIndex: colIdx + 1,
											RowIndex: 1,
											States:   hdrStates,
											Actions:  hdrActions,
											OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
												if col.Sortable && kind == input.AccessPress {
													toggleSort(col)
													return true
												}
												return false
											},
										})

									if col.Sortable {
										hdrH = hdrH.
											Focusable().
											Cursor(input.CursorPointer).
											OnClick(func(*ui.InputEvent) {
												toggleSort(col)
											}).
											OnKeyDown(func(ev *ui.InputEvent) {
												if isPlainActivateKey(ev) {
													toggleSort(col)
													ev.StopPropagation()
												}
											})
									}

									resizeH := ui.Box(hc)
									if col.Resizable {
										applyColWidth := func(nw float32, ended bool) {
											nw = clampColWidth(nw, col)
											colSig.Set(nw)
											next := slices.Clone(st.snapshotWidths(len(cols)))
											next[colIdx] = nw
											st.colWidths.Set(next)
											if o.OnResize != nil {
												o.OnResize(col.ID, nw)
											}
											if ended && o.OnResizeEnd != nil {
												o.OnResizeEnd(col.ID, nw)
											}
										}
										resizeH = resizeH.
											Size(ui.Px(6), ui.Fill).
											Focusable().
											Cursor(input.CursorResizeEW).
											Access(ui.Access{
												Role:   input.RoleSplitter,
												Label:  "Resize " + col.Label,
												States: input.AccessFocusable | input.AccessVertical,
											}).
											OnKeyDown(func(ev *ui.InputEvent) {
												step := float32(10)
												if ev.Mods&input.ModShift != 0 {
													step = 25
												}
												curW := colSig.Peek()
												switch ev.Key {
												case input.KeyLeft:
													applyColWidth(curW-step, true)
													ev.StopPropagation()
												case input.KeyRight:
													applyColWidth(curW+step, true)
													ev.StopPropagation()
												}
											}).
											Input(ui.Input{
												Opaque: true,
												OnPointerDown: func(ev *ui.InputEvent) {
													if ev.Button != 0 {
														return
													}
													ctrl.resizeActive = true
													ctrl.resizeColKey = colKey
													ctrl.resizeStartX = ev.WindowX
													ctrl.resizeStartW = colSig.Peek()
													ev.SetCapture()
													ev.StopPropagation()
												},
												OnPointerMove: func(ev *ui.InputEvent) {
													if !ctrl.resizeActive || ctrl.resizeColKey != colKey {
														return
													}
													dx := ev.WindowX - ctrl.resizeStartX
													applyColWidth(ctrl.resizeStartW+dx, false)
												},
												OnPointerUp: func(ev *ui.InputEvent) {
													if ctrl.resizeActive && ctrl.resizeColKey == colKey {
														dx := ev.WindowX - ctrl.resizeStartX
														ctrl.resizeActive = false
														ev.ReleaseCapture()
														applyColWidth(ctrl.resizeStartW+dx, true)
													}
												},
												OnPointerCancel: func(ev *ui.InputEvent) {
													if ctrl.resizeActive && ctrl.resizeColKey == colKey {
														ctrl.resizeActive = false
														ev.ReleaseCapture()
													}
												},
											})
									} else {
										resizeH = resizeH.Collapsed()
									}

									if renderHeader != nil {
										renderHeader(hc, TableHeaderCellParts{
											Handle:       hdrH,
											Column:       col,
											ColIndex:     colIdx,
											SortDir:      colSortDir,
											Width:        w,
											ResizeHandle: resizeH,
										})
									}
								})
							})
						})
					}
				}

				// Sticky header row (ARIA RowIndex 1) with ZOrder(1) and L1 horizontal
				// offset sync when Scroll is provided.
				if o.Scroll != nil {
					ui.Box(c).
						Size(ui.Fill, ui.Hug).
						Clip(ui.ClipRect).
						Sticky(ui.StickyTop(0)).
						ZOrder(1).
						Body(func() {
							hdrRow := ui.Row(c).
								Size(ui.Hug, ui.Hug).
								Access(ui.Access{
									Role:     input.RoleRow,
									RowIndex: 1,
								})
							hdrRow.Bind().TranslateX(o.Scroll.OffsetX(c).Mul(c, -1))
							hdrRow.Body(buildHeaderCells)
						})
				} else {
					ui.Row(c).
						Sticky(ui.StickyTop(0)).
						ZOrder(1).
						Access(ui.Access{
							Role:     input.RoleRow,
							RowIndex: 1,
						}).
						Body(buildHeaderCells)
				}

				selectRow := func(rowIdx int, mods input.Modifiers, clicks int) {
					row := rows[rowIdx]
					if mode := sel.Mode(); mode != focus.SelectionNone {
						// Shift-range needs the full ordered key list; build it only then.
						var ordered []string
						if mods&input.ModShift != 0 && mode == focus.SelectionMultiple {
							ordered = ctrl.keyBuf[:0]
							for i := range rows {
								ordered = append(ordered, rowKey(i))
							}
							ctrl.keyBuf = ordered
						}
						sel.HandleClick(ordered, rowKey(rowIdx), mods, nil)
						if len(ctrl.keyBuf) > 0 {
							clear(ctrl.keyBuf)
							ctrl.keyBuf = ctrl.keyBuf[:0]
						}
					}
					if o.OnRowClick != nil {
						o.OnRowClick(rowIdx, row)
					}
					if o.OnActivate != nil && clicks >= 2 {
						o.OnActivate(rowIdx, row)
					}
				}

				focusBodyRow := func(targetR int) {
					if targetR < 0 || targetR >= len(rows) {
						return
					}
					ctrl.activeRow.Set(targetR)
					if !virtualized {
						if targetR < len(ctrl.rowRefs) && ctrl.rowRefs[targetR] != nil {
							ctrl.rowRefs[targetR].Focus()
							ctrl.rowRefs[targetR].ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
						}
						return
					}
					if uniformVirt {
						scrollRowIntoView(o.Scroll, targetR, o.RowHeight, o.ViewportHeight)
						if r := ctrl.mountedRows[targetR]; r != nil && r.Key() != 0 {
							r.Focus()
						} else {
							ctrl.pendingFocusRow = targetR
						}
						return
					}
					if r := ctrl.mountedRows[targetR]; r != nil && r.Key() != 0 {
						r.Focus()
						r.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
					} else {
						scrollRowIntoView(o.Scroll, targetR, o.EstimatedRowHeight, o.ViewportHeight)
						ctrl.pendingFocusRow = targetR
					}
				}

				renderBodyRow := func(rc *ui.Ctx, rowH ui.Node, rowIdx int) {
					row := rows[rowIdx]
					key := rowKey(rowIdx)
					_ = sel.Version(rc)
					selected := sel.IsSelected(key)
					var rowStates input.AccessStates
					if !o.GridMode {
						rowStates |= input.AccessFocusable
					}
					if sel.Mode() != focus.SelectionNone {
						rowStates |= input.AccessSelectable
						if selected {
							rowStates |= input.AccessSelected | input.AccessChecked
						}
					}
					rowLabel := ""
					if o.AccessRow != nil {
						rowLabel = o.AccessRow(rowIdx, row)
					}
					rowTestID := ""
					if o.RowTestID != nil {
						rowTestID = o.RowTestID(rowIdx, row)
					}

					if !o.GridMode {
						rowRef := ui.Use[ui.Ref](rc)
						rowH = rowH.Ref(rowRef)
						if virtualized {
							trackMountedRef(rc, ctrl.mountedRows, rowIdx, rowRef)
							if ctrl.pendingFocusRow == rowIdx {
								ctrl.pendingFocusRow = -1
								rowRef.Focus()
								if varVirt {
									rowRef.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
								}
							}
						} else if rowIdx < len(ctrl.rowRefs) {
							ctrl.rowRefs[rowIdx] = rowRef
						}
						aRow := clampActiveRow(ctrl.activeRow.Get(rc))
						tabIdx := -1
						if rowIdx == aRow {
							tabIdx = 0
						}
						rowH = rowH.
							Focusable().
							TabIndex(tabIdx).
							OnFocus(func(bool) {
								ctrl.activeRow.Set(rowIdx)
								ctrl.pendingFocusRow = -1
							}).
							OnKeyDown(func(ev *ui.InputEvent) {
								if ev == nil || ev.Target != rowH.Key() {
									return
								}
								if ev.Mods&input.ModAlt != 0 {
									return
								}
								cmd := ev.Mods&(input.ModCtrl|input.ModSuper) != 0
								nextR := rowIdx
								moved := false
								switch ev.Key {
								case input.KeyUp:
									if !cmd && rowIdx > 0 {
										nextR = rowIdx - 1
										moved = true
									}
								case input.KeyDown:
									if !cmd && rowIdx+1 < len(rows) {
										nextR = rowIdx + 1
										moved = true
									}
								case input.KeyHome:
									if !cmd && len(rows) > 0 {
										nextR = 0
										moved = true
									}
								case input.KeyEnd:
									if !cmd && len(rows) > 0 {
										nextR = len(rows) - 1
										moved = true
									}
								case input.KeyPageUp:
									if !cmd && len(rows) > 0 {
										nextR = max(rowIdx-pageStep(), 0)
										moved = true
									}
								case input.KeyPageDown:
									if !cmd && len(rows) > 0 {
										nextR = min(rowIdx+pageStep(), len(rows)-1)
										moved = true
									}
								case input.KeySpace:
									if isPlainKey(ev, input.KeySpace) {
										if sel.Mode() == focus.SelectionMultiple {
											if ev.Mods&input.ModShift != 0 {
												selectRow(rowIdx, input.ModShift, 1)
											} else {
												sel.Toggle(key)
												if o.OnRowClick != nil {
													o.OnRowClick(rowIdx, row)
												}
											}
										} else if sel.Mode() == focus.SelectionSingle {
											sel.Select(key)
											if o.OnRowClick != nil {
												o.OnRowClick(rowIdx, row)
											}
										}
										ev.StopPropagation()
										return
									}
								case input.KeyEnter:
									if isPlainKey(ev, input.KeyEnter) {
										if sel.Mode() != focus.SelectionNone && !sel.IsSelected(key) {
											sel.Select(key)
										}
										if o.OnActivate != nil {
											o.OnActivate(rowIdx, row)
										} else if o.OnRowClick != nil {
											o.OnRowClick(rowIdx, row)
										}
										ev.StopPropagation()
										return
									}
								}
								if moved {
									focusBodyRow(nextR)
									ev.StopPropagation()
								}
							})
					}

					rowH = rowH.
						Access(ui.Access{
							Role:     input.RoleRow,
							Label:    rowLabel,
							TestID:   rowTestID,
							RowIndex: rowIdx + 2,
							States:   rowStates,
							Actions:  input.ActionPress,
							OnAction: func(kind input.AccessActionKind, _ input.AccessActionEvent) bool {
								if kind != input.AccessPress {
									return false
								}
								if sel.Mode() != focus.SelectionNone {
									sel.Select(key)
								}
								if o.OnRowClick != nil {
									o.OnRowClick(rowIdx, row)
								}
								return true
							},
						}).
						Input(func() ui.Input {
							var downMods input.Modifiers
							return ui.Input{
								OnPointerDown: func(ev *ui.InputEvent) {
									downMods = ev.Mods
								},
								OnClick: func(ev *ui.InputEvent) {
									mods := ev.Mods | downMods
									downMods = 0
									ctrl.pendingFocusRow = -1
									ctrl.pendingFocusCol = -1
									selectRow(rowIdx, mods, ev.Clicks)
								},
							}
						}())

					renderCells := func() {
						for ci, colVal := range cols {
							colIdx := ci
							col := colVal
							colKey := colKeys[colIdx]
							colSig := colSigs[colIdx]
							ui.Key(rc, colKey, func() {
								ui.Scope(rc, func(cc *ui.Ctx) {
									cw := clampColWidth(colSig.Get(cc), col)
									var cellH ui.Node
									if o.GridMode {
										cellRef := ui.Use[ui.Ref](cc)
										if !virtualized {
											cellID := rowIdx*len(cols) + colIdx
											cellH = ui.Row(cc).
												Ref(cellRef).
												Size(ui.Px(cw), ui.Hug).
												MinW(ui.Px(cw)).MaxW(ui.Px(cw)).
												Focusable()
											ctrl.cellRefs[cellID] = cellRef
										} else {
											coord := cellCoordKey(rowIdx, colIdx)
											trackMountedRef(cc, ctrl.mountedCells, coord, cellRef)
											cellH = ui.Row(cc).
												Ref(cellRef).
												Size(ui.Px(cw), ui.Fill).
												MinW(ui.Px(cw)).MaxW(ui.Px(cw)).
												Focusable()
											if ctrl.pendingFocusRow == rowIdx && ctrl.pendingFocusCol == colIdx {
												ctrl.pendingFocusRow = -1
												ctrl.pendingFocusCol = -1
												cellRef.Focus()
												if varVirt {
													cellRef.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
												}
											}
										}

										aRow := clampActiveRow(ctrl.activeRow.Get(cc))
										aCol := clampActiveCol(ctrl.activeCol.Get(cc))
										tabIdx := -1
										if rowIdx == aRow && colIdx == aCol {
											tabIdx = 0
										}

										var cellStates input.AccessStates = input.AccessFocusable
										if selected {
											cellStates |= input.AccessSelected
										}
										cellH = cellH.
											TabIndex(tabIdx).
											Access(ui.Access{
												Role:     input.RoleCell,
												RowIndex: rowIdx + 2,
												ColIndex: colIdx + 1,
												States:   cellStates,
											}).
											OnFocus(func(bool) {
												ctrl.activeRow.Set(rowIdx)
												ctrl.activeCol.Set(colIdx)
												ctrl.pendingFocusRow = -1
												ctrl.pendingFocusCol = -1
											}).
											OnKeyDown(func(ev *ui.InputEvent) {
												if ev == nil || ev.Mods&input.ModAlt != 0 {
													return
												}
												cmd := ev.Mods&(input.ModCtrl|input.ModSuper) != 0
												nextR, nextC := rowIdx, colIdx
												moved := false
												switch ev.Key {
												case input.KeyLeft:
													if !cmd && colIdx > 0 {
														nextC--
														moved = true
													}
												case input.KeyRight:
													if !cmd && colIdx+1 < len(cols) {
														nextC++
														moved = true
													}
												case input.KeyUp:
													if !cmd && rowIdx > 0 {
														nextR--
														moved = true
													}
												case input.KeyDown:
													if !cmd && rowIdx+1 < len(rows) {
														nextR++
														moved = true
													}
												case input.KeyHome:
													if len(cols) > 0 {
														nextC = 0
														if cmd && len(rows) > 0 {
															nextR = 0
														}
														moved = true
													}
												case input.KeyEnd:
													if len(cols) > 0 {
														nextC = len(cols) - 1
														if cmd && len(rows) > 0 {
															nextR = len(rows) - 1
														}
														moved = true
													}
												case input.KeyPageUp:
													if !cmd && len(rows) > 0 {
														nextR = max(rowIdx-pageStep(), 0)
														moved = true
													}
												case input.KeyPageDown:
													if !cmd && len(rows) > 0 {
														nextR = min(rowIdx+pageStep(), len(rows)-1)
														moved = true
													}
												case input.KeySpace:
													if ev.Target == cellH.Key() && isPlainKey(ev, input.KeySpace) {
														if sel.Mode() == focus.SelectionMultiple {
															sel.Toggle(key)
														} else if sel.Mode() == focus.SelectionSingle {
															sel.Select(key)
														}
														if o.OnRowClick != nil {
															o.OnRowClick(rowIdx, row)
														}
														ev.StopPropagation()
														return
													}
												case input.KeyEnter:
													if ev.Target == cellH.Key() && isPlainKey(ev, input.KeyEnter) {
														if o.OnActivate != nil {
															o.OnActivate(rowIdx, row)
														} else if o.OnRowClick != nil {
															o.OnRowClick(rowIdx, row)
														}
														ev.StopPropagation()
														return
													}
												}
												if !moved {
													return
												}
												ctrl.activeRow.Set(nextR)
												ctrl.activeCol.Set(nextC)
												if !virtualized {
													tid := nextR*len(cols) + nextC
													if tid >= 0 && tid < len(ctrl.cellRefs) && ctrl.cellRefs[tid] != nil {
														ctrl.cellRefs[tid].Focus()
														ctrl.cellRefs[tid].ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
														ev.StopPropagation()
													}
													return
												}
												if uniformVirt {
													if nextR != rowIdx {
														scrollRowIntoView(o.Scroll, nextR, o.RowHeight, o.ViewportHeight)
													}
													if fref, ok := ctrl.mountedCells[cellCoordKey(nextR, nextC)]; ok && fref != nil && fref.Key() != 0 {
														fref.Focus()
													} else {
														ctrl.pendingFocusRow = nextR
														ctrl.pendingFocusCol = nextC
													}
													ev.StopPropagation()
													return
												}
												if fref, ok := ctrl.mountedCells[cellCoordKey(nextR, nextC)]; ok && fref != nil && fref.Key() != 0 {
													fref.Focus()
													fref.ScrollIntoView(ui.ScrollIntoOpts{Margin: ui.EdgeAll(4)})
												} else {
													if nextR != rowIdx {
														scrollRowIntoView(o.Scroll, nextR, o.EstimatedRowHeight, o.ViewportHeight)
													}
													ctrl.pendingFocusRow = nextR
													ctrl.pendingFocusCol = nextC
												}
												ev.StopPropagation()
											})
									} else {
										cellH = ui.Row(cc).
											Size(ui.Px(cw), ui.Fill).
											MinW(ui.Px(cw)).MaxW(ui.Px(cw)).
											Access(ui.Access{
												Role:     input.RoleCell,
												RowIndex: rowIdx + 2,
												ColIndex: colIdx + 1,
											})
										if !virtualized {
											cellH = cellH.H(ui.Hug)
										}
									}

									if renderCell != nil {
										renderCell(cc, TableCellParts[T]{
											Handle:   cellH,
											Row:      row,
											RowIndex: rowIdx,
											RowKey:   key,
											Column:   col,
											ColIndex: colIdx,
											Width:    cw,
											Selected: selected,
										})
									}
								})
							})
						}
					}
					if o.RenderRow != nil {
						o.RenderRow(rc, TableRowParts[T]{
							Handle:    rowH,
							Row:       row,
							RowIndex:  rowIdx,
							RowKey:    key,
							Selected:  selected,
							ColWidths: st.snapshotWidths(len(cols)),
						}, renderCells)
						return
					}
					rowH.Body(renderCells)
				}

				if virtualized {
					vpH := ui.Col(c).Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollBoth})
					if o.ViewportHeight > 0 {
						vpH = vpH.H(ui.Px(o.ViewportHeight))
					}
					if uniformVirt {
						forOpts := ui.ForOpts{
							UniformExtent: o.RowHeight,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.RowHeight
						}
						vpH.Body(func() {
							ui.ForN(c, len(rows), func(vc *ui.Ctx, rowIdx int) {
								ui.Key(vc, rowKey(rowIdx), func() {
									rowH := ui.Row(vc).
										Size(ui.Hug, ui.Px(o.RowHeight)).
										MinH(ui.Px(o.RowHeight)).
										MaxH(ui.Px(o.RowHeight)).
										Clip(ui.ClipRect)
									renderBodyRow(vc, rowH, rowIdx)
								})
							}, forOpts)
						})
					} else {
						ctrl.varRowGen++
						oldLen := len(ctrl.varRowBuf)
						ctrl.varRowBuf = ctrl.varRowBuf[:0]
						seenRows := make(map[string]int, len(rows))
						for ri := range rows {
							rk := rowKey(ri)
							occ := seenRows[rk]
							seenRows[rk] = occ + 1
							ctrl.varRowBuf = append(ctrl.varRowBuf, tableVarRowItem{
								idx: ri,
								key: strOccKey{key: rk, occ: occ},
								gen: ctrl.varRowGen,
							})
						}
						if len(ctrl.varRowBuf) < oldLen {
							clear(ctrl.varRowBuf[len(ctrl.varRowBuf):oldLen])
						}
						forOpts := ui.ForOpts{
							EstimatedExtent: o.EstimatedRowHeight,
							Virtualize:      ui.ForVirtualizeAlways,
						}
						if o.Overscan > 0 {
							forOpts.Overscan = float32(o.Overscan) * o.EstimatedRowHeight
						}
						vpH.Body(func() {
							ui.For(c, ctrl.varRowBuf, tableVarRowKey, func(vc *ui.Ctx, v tableVarRowItem) {
								rowH := ui.Row(vc).Size(ui.Hug, ui.Hug)
								renderBodyRow(vc, rowH, v.idx)
							}, forOpts)
						})
					}
					return
				}

				bodyCol := ui.Col(c)
				if o.Scroll != nil {
					bodyCol = bodyCol.Fill().Clip(ui.ClipRect).Scroll(ui.ScrollOpts{State: o.Scroll, Axes: ui.ScrollBoth})
				} else {
					bodyCol = bodyCol.Size(ui.Fill, ui.Hug)
				}
				bodyCol.Body(func() {
					seenRows := make(map[string]int, len(rows))
					for ri := range rows {
						rowIdx := ri
						rk := rowKey(rowIdx)
						occ := seenRows[rk]
						seenRows[rk] = occ + 1
						ui.Key(c, strOccKey{key: rk, occ: occ}, func() {
							ui.Scope(c, func(rc *ui.Ctx) {
								rowH := ui.Row(rc).Size(ui.Hug, ui.Hug)
								renderBodyRow(rc, rowH, rowIdx)
							})
						})
					}
				})
			})
		})
	})

	return root
}
