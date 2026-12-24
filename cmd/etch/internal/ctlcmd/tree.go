package ctlcmd

import (
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/term"
)

type ctlRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type ctlTreeNode struct {
	ID           uint64  `json:"id"`
	Parent       uint64  `json:"parent,omitempty"`
	Key          uint64  `json:"key,omitempty"`
	Kind         string  `json:"kind"`
	Bounds       ctlRect `json:"bounds"`
	ScreenBounds ctlRect `json:"screen_bounds,omitempty"`
	VisibleRect  ctlRect `json:"visible_rect,omitempty"`
	ScopeID      uint32  `json:"scope_id,omitempty"`
	Focused      bool    `json:"focused,omitempty"`
	Hovered      bool    `json:"hovered,omitempty"`
	Pressed      bool    `json:"pressed,omitempty"`
	Visible      bool    `json:"visible"`
	Text         string  `json:"text,omitempty"`
	Role         string  `json:"role,omitempty"`
	TestID       string  `json:"test_id,omitempty"`
	Label        string  `json:"label,omitempty"`
	ActiveTasks  int     `json:"active_tasks,omitempty"`
	Callsite     string  `json:"callsite,omitempty"`
}

type treeModel struct {
	byID     map[uint64]ctlTreeNode
	children map[uint64][]uint64
	roots    []uint64
	order    []ctlTreeNode
}

func buildTreeModel(nodes []ctlTreeNode) *treeModel {
	m := &treeModel{
		byID:     make(map[uint64]ctlTreeNode, len(nodes)),
		children: make(map[uint64][]uint64, len(nodes)),
		order:    nodes,
	}
	for _, n := range nodes {
		m.byID[n.ID] = n
	}
	for _, n := range nodes {
		if n.Parent != 0 {
			if _, ok := m.byID[n.Parent]; ok {
				m.children[n.Parent] = append(m.children[n.Parent], n.ID)
				continue
			}
		}
		m.roots = append(m.roots, n.ID)
	}
	return m
}

func (m *treeModel) matchNode(n ctlTreeNode, filterLower string) bool {
	if filterLower == "" {
		return true
	}
	if strings.Contains(strings.ToLower(n.Kind), filterLower) ||
		strings.Contains(strings.ToLower(n.Text), filterLower) ||
		strings.Contains(strings.ToLower(n.Label), filterLower) ||
		strings.Contains(strings.ToLower(n.TestID), filterLower) ||
		strings.Contains(strings.ToLower(n.Role), filterLower) ||
		strings.Contains(strings.ToLower(n.Callsite), filterLower) {
		return true
	}
	return strings.Contains(strconv.FormatUint(n.ID, 10), filterLower)
}

func (m *treeModel) filterSets(filter string) (include map[uint64]bool, matched map[uint64]bool) {
	filterLower := strings.ToLower(strings.TrimSpace(filter))
	if filterLower == "" {
		return nil, nil
	}
	include = make(map[uint64]bool, len(m.order))
	matched = make(map[uint64]bool, len(m.order))
	var visit func(id uint64) bool
	visit = func(id uint64) bool {
		n, ok := m.byID[id]
		if !ok {
			return false
		}
		selfMatch := m.matchNode(n, filterLower)
		childMatch := false
		for _, cid := range m.children[id] {
			if visit(cid) {
				childMatch = true
			}
		}
		if selfMatch {
			matched[id] = true
		}
		if selfMatch || childMatch {
			include[id] = true
			return true
		}
		return false
	}
	for _, r := range m.roots {
		visit(r)
	}
	return include, matched
}

func (m *treeModel) descendantCount(id uint64, include map[uint64]bool) int {
	total := 0
	for _, cid := range m.children[id] {
		if include != nil && !include[cid] {
			continue
		}
		total++
		total += m.descendantCount(cid, include)
	}
	return total
}

func formatTreeHuman(nodes []ctlTreeNode, st term.Styler, opts ctlFormatOpts) string {
	if len(nodes) == 0 {
		return st.Title("UI Tree") + "  " + st.Dim("No nodes")
	}
	m := buildTreeModel(nodes)
	include, matched := m.filterSets(opts.Filter)

	maxDepth := opts.MaxDepth
	maxChildren := opts.MaxChildren
	if opts.Filter == "" {
		if maxDepth < 0 && len(nodes) > 40 {
			maxDepth = 6
		}
		if maxChildren < 0 && len(nodes) > 40 {
			maxChildren = 12
		}
	}

	var b strings.Builder
	if opts.Width <= 0 {
		opts.Width = term.Columns(nil)
	}
	header := []string{st.Title("UI Tree"), st.Dim(term.Count(len(nodes), "node"))}
	if opts.Filter != "" {
		header = append(header, st.Accent(fmt.Sprintf("filter %q matched %d", opts.Filter, len(matched))))
	}
	fmt.Fprintln(&b, term.Line(opts.Width, "", "  ", "  ", header...))

	truncated := false
	shownRoots := filterIDs(m.roots, include)
	if len(shownRoots) == 0 {
		fmt.Fprintf(&b, "  %s", st.Dim("no nodes match filter"))
		return b.String()
	}

	var walk func(id uint64, prefix string, isLast bool, depth int, isRoot bool)
	walk = func(id uint64, prefix string, isLast bool, depth int, isRoot bool) {
		n := m.byID[id]
		branch := ""
		childPrefix := prefix
		if !isRoot {
			if isLast {
				branch = "└─ "
				childPrefix += "   "
			} else {
				branch = "├─ "
				childPrefix += "│  "
			}
		} else {
			prefix = "  "
			childPrefix = "  "
		}

		fields := treeNodeFields(n, st, matched[id], opts.Width)
		indent := strings.Repeat(" ", term.Width(prefix+branch)+2)
		fmt.Fprintln(&b, term.Line(opts.Width, st.Dim(prefix+branch), indent, " ", fields...))

		kids := filterIDs(m.children[id], include)
		if len(kids) == 0 {
			return
		}
		if maxDepth > 0 && depth >= maxDepth {
			truncated = true
			desc := m.descendantCount(id, include)
			fmt.Fprintf(&b, "%s%s\n", childPrefix, st.Dim("└─ … +"+term.Count(desc, "descendant")+" (--depth 0 for all)"))
			return
		}
		limitKids := kids
		omitted := 0
		if maxChildren > 0 && len(kids) > maxChildren {
			limitKids = kids[:maxChildren]
			omitted = len(kids) - maxChildren
			truncated = true
		}
		for i, cid := range limitKids {
			last := (i == len(limitKids)-1) && omitted == 0
			walk(cid, childPrefix, last, depth+1, false)
		}
		if omitted > 0 {
			label := "more children"
			if omitted == 1 {
				label = "more child"
			}
			fmt.Fprintf(&b, "%s%s\n", childPrefix, st.Dim(fmt.Sprintf("└─ … +%d %s (--max-children 0 for all)", omitted, label)))
		}
	}

	for i, rid := range shownRoots {
		walk(rid, "", i == len(shownRoots)-1, 0, true)
	}

	if truncated || len(nodes) > 25 {
		b.WriteString(term.Line(opts.Width, "  ", "  ", "  ", st.Dim("Navigate: etch ctl tree -i"),
			st.Dim("Show all: --depth 0 --max-children 0 or --json")))
	}
	return strings.TrimRight(b.String(), "\n")
}

func filterIDs(ids []uint64, include map[uint64]bool) []uint64 {
	if include == nil {
		return ids
	}
	out := make([]uint64, 0, len(ids))
	for _, id := range ids {
		if include[id] {
			out = append(out, id)
		}
	}
	return out
}

func treeNodeFields(n ctlTreeNode, st term.Styler, matched bool, width int) []string {
	var parts []string

	kind := n.Kind
	if kind == "" {
		kind = "node"
	}
	if matched {
		kind = st.Accent("*" + kind)
	} else if !n.Visible {
		kind = st.Dim(kind)
	}
	parts = append(parts, kind+st.Dim(fmt.Sprintf(" #%d", n.ID)))

	if n.Role != "" {
		parts = append(parts, st.Dim("["+n.Role+"]"))
	}
	if n.TestID != "" {
		parts = append(parts, "#"+n.TestID)
	}
	if n.Label != "" {
		parts = append(parts, "("+term.TruncateEnd(n.Label, 24)+")")
	}

	textLimit := 42
	if width >= 120 {
		textLimit = 64
	}
	if n.Text != "" {
		parts = append(parts, strconv.Quote(term.TruncateEnd(n.Text, textLimit)))
	}

	parts = append(parts, st.Dim(fmt.Sprintf("%.0fx%.0f@%.0f,%.0f", n.Bounds.W, n.Bounds.H, n.Bounds.X, n.Bounds.Y)))
	if n.ScreenBounds.W > 0 && n.ScreenBounds.H > 0 &&
		(math.Abs(n.ScreenBounds.X-n.Bounds.X) >= 0.5 ||
			math.Abs(n.ScreenBounds.Y-n.Bounds.Y) >= 0.5 ||
			math.Abs(n.ScreenBounds.W-n.Bounds.W) >= 0.5 ||
			math.Abs(n.ScreenBounds.H-n.Bounds.H) >= 0.5) {
		parts = append(parts, st.Dim(fmt.Sprintf("screen=%.0fx%.0f@%.0f,%.0f", n.ScreenBounds.W, n.ScreenBounds.H, n.ScreenBounds.X, n.ScreenBounds.Y)))
	}

	var states []string
	if n.Focused {
		states = append(states, st.Accent("focused"))
	}
	if n.Hovered {
		states = append(states, "hovered")
	}
	if n.Pressed {
		states = append(states, "pressed")
	}
	if !n.Visible {
		states = append(states, st.Dim("hidden"))
	}
	if n.ActiveTasks > 0 {
		states = append(states, fmt.Sprintf("tasks:%d", n.ActiveTasks))
	}
	if len(states) > 0 {
		parts = append(parts, strings.Join(states, ","))
	}
	if n.Callsite != "" {
		parts = append(parts, st.Dim("@"+n.Callsite))
	}
	return parts
}

type visibleTreeRow struct {
	id       uint64
	prefix   string
	isLast   bool
	isRoot   bool
	hasKids  bool
	expanded bool
	matched  bool
}

type treeBrowser struct {
	in            io.Reader
	out           io.Writer
	st            term.Styler
	width         int
	height        int
	model         *treeModel
	expanded      map[uint64]bool
	cursor        int
	scroll        int
	filter        string
	filterMode    bool
	liveHighlight bool
	highMu        sync.Mutex
	lastHighID    uint64
	outMu         sync.Mutex
	stopping      atomic.Bool
	statusMsg     string
	refreshErr    error
	highlightFn   func(id uint64)
	refreshFn     func() ([]ctlTreeNode, error)
	onBeforeClear func()
}

func newTreeBrowser(
	in io.Reader,
	out io.Writer,
	st term.Styler,
	width, height int,
	nodes []ctlTreeNode,
	highlightFn func(id uint64),
	refreshFn func() ([]ctlTreeNode, error),
) *treeBrowser {
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 28
	}
	m := buildTreeModel(nodes)
	exp := make(map[uint64]bool, len(nodes))
	// Auto-expand depths 0..2 on initial open for immediate orientation.
	var seed func(id uint64, depth int)
	seed = func(id uint64, depth int) {
		if depth <= 2 && len(m.children[id]) > 0 {
			exp[id] = true
			for _, cid := range m.children[id] {
				seed(cid, depth+1)
			}
		}
	}
	for _, r := range m.roots {
		seed(r, 0)
	}
	return &treeBrowser{
		in:            in,
		out:           out,
		st:            st,
		width:         width,
		height:        height,
		model:         m,
		expanded:      exp,
		liveHighlight: highlightFn != nil,
		highlightFn:   highlightFn,
		refreshFn:     refreshFn,
	}
}

func runInteractiveTree(
	nodes []ctlTreeNode,
	st term.Styler,
	initialFilter string,
	highlightFn func(id uint64),
	refreshFn func() ([]ctlTreeNode, error),
) int {
	w, h := term.Size(int(os.Stdout.Fd()))
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, interactiveTreeSignals()...)
	defer signal.Stop(sigCh)

	return runInteractiveTreeWith(
		os.Stdin,
		os.Stdout,
		w,
		h,
		nodes,
		st,
		initialFilter,
		highlightFn,
		refreshFn,
		func() (func(), bool) { return term.EnterRawModeNoISIG(int(os.Stdin.Fd())) },
		sigCh,
		os.Exit,
	)
}

func runInteractiveTreeWith(
	in io.Reader,
	out io.Writer,
	w, h int,
	nodes []ctlTreeNode,
	st term.Styler,
	initialFilter string,
	highlightFn func(id uint64),
	refreshFn func() ([]ctlTreeNode, error),
	enterRaw func() (func(), bool),
	sigCh <-chan os.Signal,
	exitFn func(int),
) int {
	restore, ok := enterRaw()
	if !ok {
		_, _ = fmt.Fprintln(out, formatTreeHuman(nodes, st, ctlFormatOpts{Filter: initialFilter, Width: w}))
		return 0
	}

	tb := newTreeBrowser(in, out, st, w, h, nodes, highlightFn, refreshFn)
	tb.filter = initialFilter

	var restoreOnce sync.Once
	restoreTerm := func() {
		restoreOnce.Do(func() {
			tb.outMu.Lock()
			tb.stopping.Store(true)
			_, _ = io.WriteString(out, "\x1b[?25h\x1b[?1049l")
			restore()
			tb.outMu.Unlock()
		})
	}
	tb.onBeforeClear = restoreTerm

	tb.outMu.Lock()
	_, _ = io.WriteString(out, "\x1b[?1049h\x1b[?25l")
	tb.outMu.Unlock()

	// Restore terminal state BEFORE any network I/O (LIFO defer order).
	defer tb.clearHighlight()
	defer restoreTerm()

	doneCh := make(chan struct{})
	var sigWG sync.WaitGroup
	if sigCh != nil {
		sigWG.Add(1)
		go func() {
			defer sigWG.Done()
			select {
			case sig, ok := <-sigCh:
				if !ok {
					return
				}
				restoreTerm()
				tb.clearHighlight()
				if exitFn != nil {
					exitFn(interactiveSignalExitCode(sig))
				}
			case <-doneCh:
			}
		}()
	}

	tb.run()
	close(doneCh)
	sigWG.Wait()
	return 0
}

func (tb *treeBrowser) clearHighlight() {
	if tb == nil || tb.highlightFn == nil {
		return
	}
	tb.highMu.Lock()
	defer tb.highMu.Unlock()
	tb.stopping.Store(true)
	if tb.lastHighID != 0 {
		tb.lastHighID = 0
		tb.highlightFn(0)
	}
}

func (tb *treeBrowser) run() {
	defer func() {
		if tb.onBeforeClear != nil {
			tb.onBeforeClear()
		}
		tb.clearHighlight()
	}()

	tb.syncHighlight(tb.rows())
	tb.render()

	for {
		if tb.stopping.Load() {
			return
		}
		ev, err := term.ReadKey(tb.in)
		if err != nil {
			return
		}
		if tb.handleKey(ev) {
			return
		}
		if tb.stopping.Load() {
			return
		}
		tb.render()
	}
}

func (tb *treeBrowser) rows() []visibleTreeRow {
	include, matched := tb.model.filterSets(tb.filter)
	out := make([]visibleTreeRow, 0, len(tb.model.order))

	var walk func(id uint64, prefix string, isLast, isRoot bool)
	walk = func(id uint64, prefix string, isLast, isRoot bool) {
		kids := filterIDs(tb.model.children[id], include)
		isExpanded := tb.expanded[id] || tb.filter != ""
		out = append(out, visibleTreeRow{
			id:       id,
			prefix:   prefix,
			isLast:   isLast,
			isRoot:   isRoot,
			hasKids:  len(kids) > 0,
			expanded: isExpanded,
			matched:  matched != nil && matched[id],
		})
		if !isExpanded || len(kids) == 0 {
			return
		}
		childPrefix := prefix
		if !isRoot {
			if isLast {
				childPrefix += "   "
			} else {
				childPrefix += "│  "
			}
		}
		for i, cid := range kids {
			walk(cid, childPrefix, i == len(kids)-1, false)
		}
	}

	roots := filterIDs(tb.model.roots, include)
	for i, r := range roots {
		walk(r, "", i == len(roots)-1, true)
	}
	return out
}

func (tb *treeBrowser) clampCursor(rows []visibleTreeRow) {
	if len(rows) == 0 {
		tb.cursor = 0
		tb.scroll = 0
		return
	}
	if tb.cursor < 0 {
		tb.cursor = 0
	}
	if tb.cursor >= len(rows) {
		tb.cursor = len(rows) - 1
	}
	viewH := tb.listHeight()
	if tb.cursor < tb.scroll {
		tb.scroll = tb.cursor
	}
	if tb.cursor >= tb.scroll+viewH {
		tb.scroll = tb.cursor - viewH + 1
	}
	if tb.scroll < 0 {
		tb.scroll = 0
	}
}

func (tb *treeBrowser) listHeight() int {
	// Title, status and shortcuts; show the four-line inspector when it fits.
	if tb.height < 8 {
		return max(1, tb.height-3)
	}
	return tb.height - 7
}

func (tb *treeBrowser) syncHighlight(rows []visibleTreeRow) {
	if tb.highlightFn == nil {
		return
	}
	tb.highMu.Lock()
	defer tb.highMu.Unlock()
	if tb.stopping.Load() {
		return
	}
	if !tb.liveHighlight || len(rows) == 0 {
		if tb.lastHighID != 0 {
			tb.lastHighID = 0
			tb.highlightFn(0)
		}
		return
	}
	id := rows[tb.cursor].id
	if id != tb.lastHighID {
		tb.lastHighID = id
		tb.highlightFn(id)
	}
}

func (tb *treeBrowser) handleKey(ev term.KeyEvent) (quit bool) {
	if ev.Kind == term.KeyCtrlC {
		return true
	}

	rows := tb.rows()
	tb.clampCursor(rows)
	tb.statusMsg = ""
	tb.refreshErr = nil

	if tb.filterMode {
		switch ev.Kind {
		case term.KeyEsc:
			tb.filter = ""
			tb.filterMode = false
			tb.statusMsg = "filter cleared"
		case term.KeyEnter:
			tb.filterMode = false
		case term.KeyBackspace:
			if len(tb.filter) > 0 {
				runes := []rune(tb.filter)
				tb.filter = string(runes[:len(runes)-1])
			}
		case term.KeyRune:
			if ev.Rune >= ' ' {
				tb.filter += string(ev.Rune)
			}
		}
		rows = tb.rows()
		tb.clampCursor(rows)
		tb.syncHighlight(rows)
		return false
	}

	switch ev.Kind {
	case term.KeyEsc:
		if tb.filter != "" {
			tb.filter = ""
			tb.statusMsg = "filter cleared"
			rows = tb.rows()
			tb.clampCursor(rows)
			tb.syncHighlight(rows)
			return false
		}
		return true
	case term.KeyUp:
		tb.cursor--
	case term.KeyDown:
		tb.cursor++
	case term.KeyPgUp:
		tb.cursor -= tb.listHeight()
	case term.KeyPgDn:
		tb.cursor += tb.listHeight()
	case term.KeyRight:
		if len(rows) > 0 {
			cur := rows[tb.cursor]
			if cur.hasKids && !tb.expanded[cur.id] {
				tb.expanded[cur.id] = true
			} else if cur.hasKids && tb.cursor+1 < len(rows) {
				tb.cursor++
			}
		}
	case term.KeyLeft:
		if len(rows) > 0 {
			cur := rows[tb.cursor]
			if cur.hasKids && tb.expanded[cur.id] {
				tb.expanded[cur.id] = false
			} else if parentID := tb.model.byID[cur.id].Parent; parentID != 0 {
				for i, r := range rows {
					if r.id == parentID {
						tb.cursor = i
						break
					}
				}
			}
		}
	case term.KeyEnter:
		if len(rows) > 0 && rows[tb.cursor].hasKids {
			id := rows[tb.cursor].id
			tb.expanded[id] = !tb.expanded[id]
		}
	case term.KeyRune:
		switch ev.Rune {
		case 'q':
			return true
		case 'k':
			tb.cursor--
		case 'j':
			tb.cursor++
		case 'l':
			return tb.handleKey(term.KeyEvent{Kind: term.KeyRight})
		case 'h':
			return tb.handleKey(term.KeyEvent{Kind: term.KeyLeft})
		case ' ':
			return tb.handleKey(term.KeyEvent{Kind: term.KeyEnter})
		case '/':
			tb.filterMode = true
		case 'H':
			if tb.highlightFn != nil {
				tb.liveHighlight = !tb.liveHighlight
				if tb.liveHighlight {
					tb.statusMsg = "live highlight enabled"
				} else {
					tb.statusMsg = "live highlight disabled"
				}
			}
		case 'r':
			if tb.refreshFn != nil {
				if fresh, err := tb.refreshFn(); err != nil {
					tb.refreshErr = err
				} else {
					tb.model = buildTreeModel(fresh)
					tb.statusMsg = "Refreshed " + term.Count(len(fresh), "node")
				}
			}
		}
	}

	rows = tb.rows()
	tb.clampCursor(rows)
	tb.syncHighlight(rows)
	return false
}

func (tb *treeBrowser) render() {
	if f, ok := tb.out.(*os.File); ok {
		tb.width, tb.height = term.Size(int(f.Fd()))
	}
	rows := tb.rows()
	tb.clampCursor(rows)

	// Leave the last cell free: auto-wrap must never scroll the alternate screen.
	cols := tb.width - 1
	s := tb.st
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")
	if tb.height >= 4 {
		title := s.Title("UI Tree")
		if term.Width(title) > cols {
			title = s.Bold(term.TruncateEnd("UI Tree", cols))
		}
		highlight := "off"
		if tb.liveHighlight {
			highlight = "live"
		}
		detail := fmt.Sprintf("  %d/%d visible  highlight:%s", len(rows), len(tb.model.order), highlight)
		fmt.Fprintln(&b, title+s.Dim(term.TruncateEnd(detail, cols-term.Width(title))))
	}
	if tb.height >= 3 {
		switch {
		case tb.filterMode:
			fmt.Fprintln(&b, s.Accent(term.TruncateEnd("/ "+tb.filter+"_", cols)))
		case tb.refreshErr != nil:
			prefix := s.Failure(term.TruncateEnd("Error:", cols))
			fmt.Fprintln(&b, prefix+term.TruncateEnd(" refresh failed: "+tb.refreshErr.Error(), cols-term.Width(prefix)))
		case tb.statusMsg != "":
			fmt.Fprintln(&b, s.Dim(term.TruncateEnd(tb.statusMsg, cols)))
		case tb.filter != "":
			fmt.Fprintln(&b, s.Accent(term.TruncateEnd("Filter: "+tb.filter, cols)))
		default:
			b.WriteByte('\n')
		}
	}

	for i := range tb.listHeight() {
		idx := tb.scroll + i
		if idx < len(rows) {
			b.WriteString(tb.renderRow(rows[idx], idx == tb.cursor, cols))
		} else if len(rows) == 0 && i == 0 {
			b.WriteString(s.Dim(term.TruncateEnd("  No matching nodes", cols)))
		}
		if tb.height > 1 {
			b.WriteByte('\n')
		}
	}
	if tb.height >= 8 {
		fmt.Fprintln(&b, s.Dim(strings.Repeat("─", cols)))
		if len(rows) > 0 {
			tb.writeInspector(&b, tb.model.byID[rows[tb.cursor].id], cols)
		} else {
			b.WriteString("\n\n\n")
		}
	}
	if tb.height >= 2 {
		b.WriteString(tb.shortcuts(cols))
	}

	tb.outMu.Lock()
	if !tb.stopping.Load() {
		_, _ = io.WriteString(tb.out, b.String())
	}
	tb.outMu.Unlock()
}

func (tb *treeBrowser) renderRow(r visibleTreeRow, selected bool, cols int) string {
	branch := r.prefix
	if !r.isRoot {
		if r.isLast {
			branch += "└─ "
		} else {
			branch += "├─ "
		}
	}
	if branch != "" && term.Width(branch)+16 > cols {
		branch = "… "
	}
	marker := "  "
	if r.hasKids {
		marker = "▸ "
		if r.expanded {
			marker = "▾ "
		}
	}
	cursor := "  "
	if selected {
		cursor = "› "
	}
	n := tb.model.byID[r.id]
	fields := treeNodeFields(n, term.Styler{}, r.matched, cols)
	line := term.TruncateEnd(cursor+branch+marker+strings.Join(fields, " "), cols)
	switch {
	case selected:
		return tb.st.Accent(line)
	case r.matched:
		return tb.st.Bold(line)
	case !n.Visible:
		return tb.st.Dim(line)
	default:
		return line
	}
}

func (tb *treeBrowser) writeInspector(b *strings.Builder, sel ctlTreeNode, cols int) {
	field := func(name, value string) {
		label := tb.st.Dim(term.TruncateEnd(term.Pad("  "+name+":", 11), cols))
		fmt.Fprintln(b, label+term.TruncateEnd(value, cols-term.Width(label)))
	}
	rect := func(r ctlRect) string {
		return fmt.Sprintf("%.1f,%.1f %.1fx%.1f", r.X, r.Y, r.W, r.H)
	}
	field("bounds", rect(sel.Bounds))
	field("visible", rect(sel.VisibleRect))
	var meta []string
	if sel.Role != "" {
		meta = append(meta, "role="+sel.Role)
	}
	if sel.TestID != "" {
		meta = append(meta, "test_id="+sel.TestID)
	}
	if sel.Label != "" {
		meta = append(meta, "label="+sel.Label)
	}
	if sel.Text != "" {
		meta = append(meta, "text="+strconv.Quote(term.TruncateEnd(sel.Text, cols)))
	}
	if len(meta) == 0 {
		meta = append(meta, "—")
	}
	field("meta", strings.Join(meta, "  "))
}

func (tb *treeBrowser) shortcuts(cols int) string {
	hints := []string{"q quit", "/ filter", "↑↓/jk move", "←→/hl fold"}
	if tb.highlightFn != nil {
		hints = append(hints, "H highlight")
	}
	if tb.refreshFn != nil {
		hints = append(hints, "r refresh")
	}
	hints = append(hints, "Enter toggle")
	if tb.filterMode {
		hints = []string{"Esc clear", "Enter apply"}
	}
	var parts []string
	for _, hint := range hints {
		if term.Width(hint) > cols {
			continue
		}
		key, action, _ := strings.Cut(hint, " ")
		parts = append(parts, tb.st.Accent(key)+" "+tb.st.Dim(action))
		cols -= term.Width(hint) + 2
	}
	return strings.Join(parts, "  ")
}
