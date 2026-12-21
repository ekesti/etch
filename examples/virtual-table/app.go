package main

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

const (
	// DefaultRowCount is the default dataset size (50,000+ virtualized rows).
	DefaultRowCount = 50000
	rowHeightDIP    = float32(30)
	headerHeightDIP = float32(34)
)

// SortColumn identifies the active sort column.
type SortColumn uint8

const (
	SortID SortColumn = iota
	SortService
	SortRegion
	SortLevel
	SortLatency
	SortMemory
)

func (sc SortColumn) String() string {
	switch sc {
	case SortID:
		return "ID"
	case SortService:
		return "Service"
	case SortRegion:
		return "Region"
	case SortLevel:
		return "Level"
	case SortLatency:
		return "Latency"
	case SortMemory:
		return "Memory"
	default:
		return "ID"
	}
}

// LogRow is one row in the 50,000-row virtualized telemetry table.
type LogRow struct {
	ID        int
	Service   string
	Region    string
	Level     string
	LatencyMs float64
	MemoryMB  int
	Timestamp string
	Message   string
	// Cached lowercase search key for fast live filtering across 50,000 rows.
	searchKey string
}

// GenerateRows produces n deterministic synthetic telemetry rows.
func GenerateRows(n int) []LogRow {
	services := []string{"auth-api", "billing", "edge-gw", "indexer", "search", "sync-hub", "telemetry", "worker"}
	regions := []string{"us-west-2", "us-east-1", "eu-central-1", "ap-northeast-1"}
	levels := []string{"INFO", "INFO", "INFO", "WARN", "ERROR"}
	messages := []string{
		"Request completed within SLO budget",
		"Cache miss fell back to primary store",
		"Connection pool scaled dynamically",
		"Retry attempt succeeded on secondary shard",
		"Upstream timeout exceeded threshold",
		"Batch checkpoint flushed to disk",
	}

	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	rows := make([]LogRow, n)
	var x uint64 = 0x9e3779b97f4a7c15
	next := func() uint64 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		return x
	}

	for i := range n {
		svc := services[int(next()%uint64(len(services)))]
		reg := regions[int(next()%uint64(len(regions)))]
		lvl := levels[int(next()%uint64(len(levels)))]
		msg := messages[int(next()%uint64(len(messages)))]
		lat := float64(4+next()%480) + float64(next()%10)/10.0
		if lvl == "ERROR" {
			lat += 120
		}
		mem := int(64 + next()%1920)
		ts := base.Add(time.Duration(i) * 3 * time.Second).Format("2006-01-02 15:04:05")
		id := i + 1
		rows[i] = LogRow{
			ID:        id,
			Service:   svc,
			Region:    reg,
			Level:     lvl,
			LatencyMs: lat,
			MemoryMB:  mem,
			Timestamp: ts,
			Message:   msg,
			searchKey: strings.ToLower(fmt.Sprintf("%d %s %s %s %s", id, svc, reg, lvl, msg)),
		}
	}
	return rows
}

// ExportCSV serializes rows as RFC 4180 CSV without performing any disk I/O.
func ExportCSV(rows []LogRow) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"id", "timestamp", "service", "region", "level", "latency_ms", "memory_mb", "message"})
	for _, r := range rows {
		_ = w.Write([]string{
			strconv.Itoa(r.ID),
			r.Timestamp,
			r.Service,
			r.Region,
			r.Level,
			strconv.FormatFloat(r.LatencyMs, 'f', 1, 64),
			strconv.Itoa(r.MemoryMB),
			r.Message,
		})
	}
	w.Flush()
	return buf.String()
}

// SelectionSnapshot describes current single/multi selection state.
type SelectionSnapshot struct {
	Selected map[int]struct{}
	Anchor   int
}

// Model holds all state for the 50,000-row virtualized data table.
type Model struct {
	AllRows []LogRow

	Query        *ui.State[string]
	LevelFilter  *ui.State[string]
	SortCol      *ui.State[SortColumn]
	SortAsc      *ui.State[bool]
	FilteredRows *ui.State[[]LogRow]

	ActiveIndex *ui.State[int]
	MultiSelect *ui.State[bool]
	Selection   *ui.State[SelectionSnapshot]
	DrawerOpen  *ui.State[bool]
	ExportInfo  *ui.State[string]
	LastCSV     string

	Scroll      *ui.ScrollState
	TableRef    *ui.Ref
	vpHeightDIP float32
}

// NewModel initializes the table model with n deterministic rows.
func NewModel(n int) *Model {
	if n <= 0 {
		n = DefaultRowCount
	}
	all := GenerateRows(n)
	m := &Model{
		AllRows:      all,
		Query:        ui.NewState(""),
		LevelFilter:  ui.NewState("ALL"),
		SortCol:      ui.NewState(SortID),
		SortAsc:      ui.NewState(true),
		FilteredRows: ui.NewState[[]LogRow](nil),
		ActiveIndex:  ui.NewState(0),
		MultiSelect:  ui.NewState(false),
		Selection:    ui.NewState(SelectionSnapshot{Selected: map[int]struct{}{}, Anchor: -1}),
		DrawerOpen:   ui.NewState(false),
		ExportInfo:   ui.NewState("Ready"),
		Scroll:       &ui.ScrollState{},
		TableRef:     &ui.Ref{},
		vpHeightDIP:  420,
	}
	m.Recompute()
	if len(m.FilteredRows.Peek()) > 0 {
		m.SelectSingle(0)
	}
	return m
}

// Recompute applies live text filtering, level filtering, and sorting.
func (m *Model) Recompute() {
	q := strings.ToLower(strings.TrimSpace(m.Query.Peek()))
	lvl := m.LevelFilter.Peek()
	col := m.SortCol.Peek()
	asc := m.SortAsc.Peek()

	var out []LogRow
	if q == "" && (lvl == "" || lvl == "ALL") {
		out = slices.Clone(m.AllRows)
	} else {
		out = make([]LogRow, 0, min(len(m.AllRows), 4096))
		for _, r := range m.AllRows {
			if lvl != "" && lvl != "ALL" && r.Level != lvl {
				continue
			}
			if q != "" && !strings.Contains(r.searchKey, q) {
				continue
			}
			out = append(out, r)
		}
	}

	levelRank := func(s string) int {
		switch s {
		case "ERROR":
			return 2
		case "WARN":
			return 1
		default:
			return 0
		}
	}

	slices.SortFunc(out, func(a, b LogRow) int {
		var d int
		switch col {
		case SortService:
			d = cmp.Compare(a.Service, b.Service)
		case SortRegion:
			d = cmp.Compare(a.Region, b.Region)
		case SortLevel:
			d = cmp.Compare(levelRank(a.Level), levelRank(b.Level))
		case SortLatency:
			d = cmp.Compare(a.LatencyMs, b.LatencyMs)
		case SortMemory:
			d = cmp.Compare(a.MemoryMB, b.MemoryMB)
		default:
			d = cmp.Compare(a.ID, b.ID)
		}
		if d == 0 {
			d = cmp.Compare(a.ID, b.ID)
		}
		if !asc {
			return -d
		}
		return d
	})

	m.FilteredRows.Set(out)
	if len(out) == 0 {
		m.ActiveIndex.Set(-1)
	} else if idx := m.ActiveIndex.Peek(); idx < 0 || idx >= len(out) {
		m.ActiveIndex.Set(0)
	}
}

// ToggleSort switches sort column or reverses direction when clicking the active column.
func (m *Model) ToggleSort(col SortColumn) {
	if m.SortCol.Peek() == col {
		m.SortAsc.Set(!m.SortAsc.Peek())
	} else {
		m.SortCol.Set(col)
		m.SortAsc.Set(true)
	}
	m.Recompute()
}

// SetLevelFilter sets the level pill filter and recomputes.
func (m *Model) SetLevelFilter(lvl string) {
	m.LevelFilter.Set(lvl)
	m.Recompute()
	m.Scroll.ScrollTo(0, 0)
}

// SetQuery updates the live search text and recomputes.
func (m *Model) SetQuery(q string) {
	m.Query.Set(q)
	m.Recompute()
	m.Scroll.ScrollTo(0, 0)
}

// SelectSingle selects only row at idx.
func (m *Model) SelectSingle(idx int) {
	rows := m.FilteredRows.Peek()
	if idx < 0 || idx >= len(rows) {
		return
	}
	sel := make(map[int]struct{}, 1)
	sel[rows[idx].ID] = struct{}{}
	m.ActiveIndex.Set(idx)
	m.Selection.Set(SelectionSnapshot{Selected: sel, Anchor: idx})
	m.ensureRowVisible(idx)
}

// ToggleRowSelection adds or removes row at idx from the multi-selection set.
func (m *Model) ToggleRowSelection(idx int) {
	rows := m.FilteredRows.Peek()
	if idx < 0 || idx >= len(rows) {
		return
	}
	prev := m.Selection.Peek()
	next := make(map[int]struct{}, len(prev.Selected)+1)
	for k := range prev.Selected {
		next[k] = struct{}{}
	}
	id := rows[idx].ID
	if _, ok := next[id]; ok {
		delete(next, id)
	} else {
		next[id] = struct{}{}
	}
	m.ActiveIndex.Set(idx)
	m.Selection.Set(SelectionSnapshot{Selected: next, Anchor: idx})
	m.ensureRowVisible(idx)
}

// SelectRange selects rows inclusively from anchor to idx.
func (m *Model) SelectRange(idx int) {
	rows := m.FilteredRows.Peek()
	if idx < 0 || idx >= len(rows) {
		return
	}
	prev := m.Selection.Peek()
	anchor := prev.Anchor
	if anchor < 0 || anchor >= len(rows) {
		anchor = idx
	}
	lo, hi := min(anchor, idx), max(anchor, idx)
	next := make(map[int]struct{}, hi-lo+1)
	for i := lo; i <= hi; i++ {
		next[rows[i].ID] = struct{}{}
	}
	m.ActiveIndex.Set(idx)
	m.Selection.Set(SelectionSnapshot{Selected: next, Anchor: anchor})
	m.ensureRowVisible(idx)
}

// HandleRowClick applies single, toggle (primary/multi), or range (shift) selection.
func (m *Model) HandleRowClick(idx int, mods input.Modifiers) {
	switch {
	case mods&input.ModShift != 0:
		m.SelectRange(idx)
	case m.MultiSelect.Peek() || mods&input.ModPrimary != 0:
		m.ToggleRowSelection(idx)
	default:
		m.SelectSingle(idx)
	}
}

// HandleKey processes table navigation keys (Up/Down/Home/End/PageUp/PageDown/Enter).
func (m *Model) HandleKey(ev *ui.InputEvent) bool {
	if ev == nil {
		return false
	}
	rows := m.FilteredRows.Peek()
	if len(rows) == 0 {
		return false
	}
	cur := m.ActiveIndex.Peek()
	if cur < 0 {
		cur = 0
	}
	pageStep := max(int(m.vpHeightDIP/rowHeightDIP)-1, 5)
	next := cur
	moved := false

	switch ev.Key {
	case input.KeyUp:
		next = max(cur-1, 0)
		moved = true
	case input.KeyDown:
		next = min(cur+1, len(rows)-1)
		moved = true
	case input.KeyHome:
		next = 0
		moved = true
	case input.KeyEnd:
		next = len(rows) - 1
		moved = true
	case input.KeyPageUp:
		next = max(cur-pageStep, 0)
		moved = true
	case input.KeyPageDown:
		next = min(cur+pageStep, len(rows)-1)
		moved = true
	case input.KeyEnter:
		if cur >= 0 && cur < len(rows) {
			m.DrawerOpen.Set(!m.DrawerOpen.Peek())
		}
		ev.StopPropagation()
		return true
	case input.KeyEscape:
		if m.DrawerOpen.Peek() {
			m.DrawerOpen.Set(false)
			ev.StopPropagation()
			return true
		}
		return false
	default:
		return false
	}

	if moved {
		if ev.Mods&input.ModShift != 0 {
			m.SelectRange(next)
		} else {
			m.SelectSingle(next)
		}
		ev.StopPropagation()
		return true
	}
	return false
}

func (m *Model) ensureRowVisible(idx int) {
	if m.Scroll == nil || idx < 0 {
		return
	}
	top := float32(idx) * rowHeightDIP
	bot := top + rowHeightDIP
	_, curY := m.Scroll.Offset()
	vpH := m.vpHeightDIP
	if vpH <= 0 {
		vpH = 420
	}
	if top < curY {
		m.Scroll.ScrollTo(0, top)
	} else if bot > curY+vpH {
		m.Scroll.ScrollTo(0, max(bot-vpH, 0))
	}
}

// SelectedRows returns the currently selected rows in table order.
func (m *Model) SelectedRows() []LogRow {
	rows := m.FilteredRows.Peek()
	sel := m.Selection.Peek().Selected
	if len(sel) == 0 {
		return nil
	}
	out := make([]LogRow, 0, len(sel))
	for _, r := range rows {
		if _, ok := sel[r.ID]; ok {
			out = append(out, r)
		}
	}
	return out
}

// TriggerCSVExport generates CSV for selected rows (or filtered rows if none selected).
func (m *Model) TriggerCSVExport() {
	src := m.SelectedRows()
	kind := "selected"
	if len(src) == 0 {
		src = m.FilteredRows.Peek()
		kind = "filtered"
	}
	m.LastCSV = ExportCSV(src)
	m.ExportInfo.Set(fmt.Sprintf("Exported %d %s rows (%d bytes CSV)", len(src), kind, len(m.LastCSV)))
}

// ActiveRow returns the currently focused row, if valid.
func (m *Model) ActiveRow() (LogRow, bool) {
	rows := m.FilteredRows.Peek()
	idx := m.ActiveIndex.Peek()
	if idx < 0 || idx >= len(rows) {
		return LogRow{}, false
	}
	return rows[idx], true
}

// --- UI Rendering ---

type palette struct {
	bg      ui.Color
	surface ui.Color
	alt     ui.Color
	header  ui.Color
	rowOdd  ui.Color
	selRow  ui.Color
	border  ui.Color
	fg      ui.Color
	muted   ui.Color
	accent  ui.Color
	info    ui.Color
	warn    ui.Color
	errCol  ui.Color
}

func makePalette(dark bool) palette {
	if dark {
		return palette{
			bg:      ui.Hex(0x0B1120),
			surface: ui.Hex(0x131C31),
			alt:     ui.Hex(0x1E293B),
			header:  ui.Hex(0x17223B),
			rowOdd:  ui.Hex(0x0F172A),
			selRow:  ui.Hex(0x273566),
			border:  ui.Hex(0x2A3852),
			fg:      ui.Hex(0xE2E8F0),
			muted:   ui.Hex(0x94A3B8),
			accent:  ui.Hex(0x818CF8),
			info:    ui.Hex(0x38BDF8),
			warn:    ui.Hex(0xFBBF24),
			errCol:  ui.Hex(0xF87171),
		}
	}
	return palette{
		bg:      ui.Hex(0xF1F5F9),
		surface: ui.Hex(0xFFFFFF),
		alt:     ui.Hex(0xE2E8F0),
		header:  ui.Hex(0xF8FAFC),
		rowOdd:  ui.Hex(0xF8FAFC),
		selRow:  ui.Hex(0xE0E7FF),
		border:  ui.Hex(0xCBD5E1),
		fg:      ui.Hex(0x0F172A),
		muted:   ui.Hex(0x475569),
		accent:  ui.Hex(0x4F46E5),
		info:    ui.Hex(0x0284C7),
		warn:    ui.Hex(0xD97706),
		errCol:  ui.Hex(0xDC2626),
	}
}

func levelColor(p palette, lvl string) ui.Color {
	switch lvl {
	case "ERROR":
		return p.errCol
	case "WARN":
		return p.warn
	default:
		return p.info
	}
}

type colSpec struct {
	col   SortColumn
	label string
	width ui.Size
}

var tableCols = []colSpec{
	{col: SortID, label: "ID", width: ui.Px(74)},
	{col: SortService, label: "Service", width: ui.Px(110)},
	{col: SortRegion, label: "Region", width: ui.Px(120)},
	{col: SortLevel, label: "Level", width: ui.Px(76)},
	{col: SortLatency, label: "Latency", width: ui.Px(88)},
	{col: SortMemory, label: "Memory", width: ui.Px(88)},
}

// Root builds the 50,000-row virtualized data table UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel(DefaultRowCount) })
	}
	p := makePalette(c.Env().Dark)
	rows := m.FilteredRows.Get(c)
	sortCol := m.SortCol.Get(c)
	sortAsc := m.SortAsc.Get(c)
	activeIdx := m.ActiveIndex.Get(c)
	sel := m.Selection.Get(c)
	multi := m.MultiSelect.Get(c)
	drawerOpen := m.DrawerOpen.Get(c)

	ui.Col(c).Fill().Bg(p.bg).PadAll(12).Gap(10).Body(func() {
		// Toolbar
		ui.Row(c).W(ui.Fill).Bg(p.surface).Radius(8).PadXY(12, 8).Gap(10).
			Border(ui.Border{Width: 1, Color: p.border}).Cross(ui.AlignCenter).Body(func() {
			edit.TextInput(c, m.Query, edit.TextInputOpts{
				Label:            "Filter rows",
				Placeholder:      "Filter by service, region, level, message…",
				TextColor:        p.fg,
				PlaceholderColor: p.muted,
				TestID:           "filter-input",
				OnChange: func(_ string) {
					m.Recompute()
					m.Scroll.ScrollTo(0, 0)
				},
			}).W(ui.Px(260)).H(ui.Px(32)).Bg(p.bg).Radius(6).PadXY(10, 0).
				Border(ui.Border{Width: 1, Color: p.border})

			for _, lvl := range []string{"ALL", "INFO", "WARN", "ERROR"} {
				active := m.LevelFilter.Get(c) == lvl
				bg := p.alt
				fg := p.fg
				if active {
					bg = p.accent
					fg = ui.Hex(0xFFFFFF)
				}
				control.Button(c, func() { m.SetLevelFilter(lvl) }, control.ButtonOpts{
					Label:  lvl,
					TestID: "lvl-" + lvl,
				}).H(ui.Px(30)).PadXY(10, 0).Radius(6).Bg(bg).Center().Body(func() {
					ui.Text(c, lvl, text.Style{Size: 11}).Fg(fg).NoWrap()
				})
			}

			ui.Spacer(c)

			msBg := p.alt
			msFg := p.fg
			if multi {
				msBg = p.accent
				msFg = ui.Hex(0xFFFFFF)
			}
			control.Button(c, func() {
				m.MultiSelect.Set(!m.MultiSelect.Peek())
			}, control.ButtonOpts{
				Label:  "Multi-Select",
				TestID: "btn-multiselect",
			}).H(ui.Px(30)).PadXY(10, 0).Radius(6).Bg(msBg).Center().Body(func() {
				ui.Text(c, fmt.Sprintf("Multi: %v", multi), text.Style{Size: 11}).Fg(msFg).NoWrap()
			})

			control.Button(c, m.TriggerCSVExport, control.ButtonOpts{
				Label:  "Export CSV",
				TestID: "btn-export-csv",
			}).H(ui.Px(30)).PadXY(12, 0).Radius(6).Bg(p.accent).Center().Body(func() {
				ui.Text(c, "Export CSV", text.Style{Size: 11}).Fg(ui.Hex(0xFFFFFF)).NoWrap()
			})
		})

		// Main split: virtualized table + optional detail drawer
		ui.Row(c).W(ui.Fill).H(ui.Flex(1)).Gap(10).Body(func() {
			// Table container (focusable for keyboard nav)
			ui.Col(c).Ref(m.TableRef).W(ui.Flex(1)).H(ui.Fill).Bg(p.surface).Radius(8).
				Clip(ui.ClipRounded).Border(ui.Border{Width: 1, Color: p.border}).
				Focusable().TestID("virtual-table").
				OnKeyDown(func(ev *ui.InputEvent) {
					m.HandleKey(ev)
				}).Body(func() {
				// Pinned sticky header aligned to the exact same columns.
				ui.Row(c).W(ui.Fill).H(ui.Px(headerHeightDIP)).Bg(p.header).PadXY(10, 0).Gap(6).
					Cross(ui.AlignCenter).Border(ui.Border{Width: 1, Color: p.border}).Body(func() {
					for _, col := range tableCols {
						arrow := ""
						if sortCol == col.col {
							if sortAsc {
								arrow = " ▲"
							} else {
								arrow = " ▼"
							}
						}
						colCopy := col.col
						control.Button(c, func() {
							m.ToggleSort(colCopy)
						}, control.ButtonOpts{
							Label:  col.label,
							TestID: "sort-" + col.label,
						}).W(col.width).H(ui.Px(28)).Radius(4).Cross(ui.AlignCenter).Body(func() {
							ui.Text(c, col.label+arrow, text.Style{Size: 12, Weight: 600}).
								Fg(p.fg).NoWrap()
						})
					}
					ui.Text(c, "Message", text.Style{Size: 12, Weight: 600}).
						W(ui.Flex(1)).Fg(p.fg).NoWrap()
				})

				// Virtualized scrolling body using ui.For with UniformExtent.
				ui.Col(c).W(ui.Fill).H(ui.Flex(1)).Clip(ui.ClipRect).
					Scroll(ui.ScrollOpts{State: m.Scroll, Axes: ui.ScrollVertical}).
					OnLayout(func(bounds, _ geom.RectF) {
						if bounds.H > 0 {
							m.vpHeightDIP = float32(bounds.H)
						}
					}).Body(func() {
					if len(rows) == 0 {
						ui.Box(c).W(ui.Fill).H(ui.Px(120)).Center().Body(func() {
							ui.Text(c, "No matching rows.", text.Style{Size: 13}).Fg(p.muted).NoWrap()
						})
						return
					}
					ui.Col(c).W(ui.Fill).H(ui.Hug).Body(func() {
						ui.For(c, rows, func(r LogRow) int { return r.ID }, func(rc *ui.Ctx, r LogRow) {
							_, isSel := sel.Selected[r.ID]
							isActive := activeIdx >= 0 && activeIdx < len(rows) && rows[activeIdx].ID == r.ID
							rowBg := p.surface
							if r.ID%2 == 0 {
								rowBg = p.rowOdd
							}
							if isSel {
								rowBg = p.selRow
							}
							h := ui.Row(rc).W(ui.Fill).H(ui.Px(rowHeightDIP)).Bg(rowBg).PadXY(10, 0).Gap(6).
								Cross(ui.AlignCenter).
								OnPointerDown(func(ev *ui.InputEvent) {
									curRows := m.FilteredRows.Peek()
									for i := range curRows {
										if curRows[i].ID == r.ID {
											m.HandleRowClick(i, ev.Mods)
											break
										}
									}
									m.TableRef.Focus()
								})
							if isActive {
								h = h.Border(ui.Border{Width: 1, Color: p.accent})
							}
							h.Body(func() {
								ui.Text(rc, strconv.Itoa(r.ID), text.Style{Size: 11}).W(ui.Px(74)).Fg(p.muted).NoWrap()
								ui.Text(rc, r.Service, text.Style{Size: 11}).W(ui.Px(110)).Fg(p.fg).Truncate(ui.TruncateEnd).NoWrap()
								ui.Text(rc, r.Region, text.Style{Size: 11}).W(ui.Px(120)).Fg(p.muted).Truncate(ui.TruncateEnd).NoWrap()
								ui.Text(rc, r.Level, text.Style{Size: 11, Weight: 600}).W(ui.Px(76)).Fg(levelColor(p, r.Level)).NoWrap()
								ui.Text(rc, fmt.Sprintf("%.1f ms", r.LatencyMs), text.Style{Size: 11}).W(ui.Px(88)).Fg(p.fg).NoWrap()
								ui.Text(rc, fmt.Sprintf("%d MB", r.MemoryMB), text.Style{Size: 11}).W(ui.Px(88)).Fg(p.muted).NoWrap()
								ui.Text(rc, r.Message, text.Style{Size: 11}).W(ui.Flex(1)).Fg(p.fg).Truncate(ui.TruncateEnd).NoWrap()
							})
						}, ui.ForOpts{
							UniformExtent: rowHeightDIP,
							Virtualize:    ui.ForVirtualizeAlways,
						})
					})
				})
			})

			// Detail drawer with smooth ui.Presence transition.
			ui.Presence(c, drawerOpen, ui.PresenceSpec{
				Enter: ui.SpringSnappy(),
				Exit:  ui.SpringSnappy(),
				From:  ui.PresenceVisual{}.Opacity(0),
			}, func(dc *ui.Ctx, _ ui.PresenceState) {
				row, hasRow := m.ActiveRow()
				ui.Col(dc).W(ui.Px(260)).H(ui.Fill).Bg(p.surface).Radius(8).PadAll(14).Gap(8).
					Border(ui.Border{Width: 1, Color: p.border}).
					TestID("detail-drawer").Body(func() {
					ui.Row(dc).W(ui.Fill).Cross(ui.AlignCenter).Body(func() {
						ui.Text(dc, "Row Details", text.Style{Size: 14, Weight: 600}).Fg(p.fg).NoWrap()
						ui.Spacer(dc)
						control.Button(dc, func() { m.DrawerOpen.Set(false) }, control.ButtonOpts{
							Label:  "Close",
							TestID: "btn-close-drawer",
						}).H(ui.Px(24)).PadXY(8, 0).Radius(4).Bg(p.alt).Center().Body(func() {
							ui.Text(dc, "×", text.Style{Size: 13}).Fg(p.fg).NoWrap()
						})
					})
					ui.Box(dc).W(ui.Fill).H(ui.Px(1)).Bg(p.border)
					if !hasRow {
						ui.Text(dc, "Select a row and press Enter.", text.Style{Size: 12}).Fg(p.muted)
					} else {
						detailField(dc, p, "ID", strconv.Itoa(row.ID))
						detailField(dc, p, "Timestamp", row.Timestamp)
						detailField(dc, p, "Service", row.Service)
						detailField(dc, p, "Region", row.Region)
						detailField(dc, p, "Level", row.Level)
						detailField(dc, p, "Latency", fmt.Sprintf("%.1f ms", row.LatencyMs))
						detailField(dc, p, "Memory", fmt.Sprintf("%d MB", row.MemoryMB))
						detailField(dc, p, "Message", row.Message)
					}
				})
			})
		})

		// Status bar
		ui.Row(c).W(ui.Fill).H(ui.Px(28)).Bg(p.surface).Radius(6).PadXY(12, 0).Gap(12).
			Border(ui.Border{Width: 1, Color: p.border}).Cross(ui.AlignCenter).Body(func() {
			ui.Text(c, fmt.Sprintf("Showing %d / %d rows  •  Selected: %d  •  Sort: %s (%s)",
				len(rows), len(m.AllRows), len(sel.Selected), sortCol.String(), ascLabel(sortAsc)),
				text.Style{Size: 11}).Fg(p.fg).TestID("table-status").NoWrap()
			ui.Spacer(c)
			ui.Text(c, m.ExportInfo.Get(c), text.Style{Size: 11}).Fg(p.muted).NoWrap()
		})
	})
}

func detailField(c *ui.Ctx, p palette, k, v string) {
	ui.Col(c).W(ui.Fill).Gap(2).Body(func() {
		ui.Text(c, k, text.Style{Size: 10}).Fg(p.muted).NoWrap()
		ui.Text(c, v, text.Style{Size: 12}).Fg(p.fg)
	})
}

func ascLabel(asc bool) string {
	if asc {
		return "ASC"
	}
	return "DESC"
}
