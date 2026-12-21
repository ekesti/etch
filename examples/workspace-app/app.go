package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"ekesti.dev/etch"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/i18n"
	"ekesti.dev/etch/kit/collection"
	"ekesti.dev/etch/kit/control"
	"ekesti.dev/etch/kit/edit"
	"ekesti.dev/etch/kit/focus"
	"ekesti.dev/etch/kit/nav"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/kit/pane"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/theme"
	"ekesti.dev/etch/ui"
)

var workspaceLocales = []string{"en", "zh-Hans", "ja"}

type wsStrings struct {
	Workspace  string
	SearchCmd  string
	NewNote    string
	Preview    string
	Inspector  string
	Prefs      string
	Activity   string
	Words      string
	Lines      string
	Theme      string
	Language   string
	FontSize   string
	PaletteTip string
	Close      string
}

var wsCatalog = map[string]wsStrings{
	"en": {
		Workspace:  "Workspace",
		SearchCmd:  "Command Palette",
		NewNote:    "New Note",
		Preview:    "Preview",
		Inspector:  "Inspector",
		Prefs:      "Preferences",
		Activity:   "Edit Activity",
		Words:      "Words",
		Lines:      "Lines",
		Theme:      "Theme",
		Language:   "Language",
		FontSize:   "Editor Font Size",
		PaletteTip: "Run a command…",
		Close:      "Close",
	},
	"zh-Hans": {
		Workspace:  "工作区",
		SearchCmd:  "命令面板",
		NewNote:    "新建笔记",
		Preview:    "预览",
		Inspector:  "检查器",
		Prefs:      "偏好设置",
		Activity:   "编辑活跃度",
		Words:      "字数",
		Lines:      "行数",
		Theme:      "主题",
		Language:   "语言",
		FontSize:   "编辑字号",
		PaletteTip: "搜索命令…",
		Close:      "关闭",
	},
	"ja": {
		Workspace:  "ワークスペース",
		SearchCmd:  "コマンドパレット",
		NewNote:    "新規ノート",
		Preview:    "プレビュー",
		Inspector:  "インスペクタ",
		Prefs:      "環境設定",
		Activity:   "編集アクティビティ",
		Words:      "単語数",
		Lines:      "行数",
		Theme:      "テーマ",
		Language:   "言語",
		FontSize:   "エディタ文字サイズ",
		PaletteTip: "コマンドを検索…",
		Close:      "閉じる",
	},
}

func wsText(loc string) wsStrings {
	idx := i18n.ResolveIndex(loc, workspaceLocales)
	if idx >= 0 && idx < len(workspaceLocales) {
		if s, ok := wsCatalog[workspaceLocales[idx]]; ok {
			return s
		}
	}
	return wsCatalog["en"]
}

// NoteNode is either a folder or a note document in the sidebar TreeView.
type NoteNode struct {
	ID       string
	Title    string
	Folder   bool
	Children []*NoteNode
}

// CommandItem describes an entry in the Cmd/Ctrl+K command palette.
type CommandItem struct {
	ID       string
	Label    string
	Shortcut string
	Run      func()
}

// Model holds all reactive state for the multi-window workspace app.
type Model struct {
	TreeRoots []*NoteNode
	TreeState *collection.TreeState[*NoteNode]
	Notes     map[string]*ui.State[string]
	Titles    map[string]string
	OpenTabs  *ui.State[[]string]
	ActiveTab *ui.State[string]

	LeftRatio   *ui.State[float32]
	RightRatio  *ui.State[float32]
	ShowPreview *ui.State[bool]
	ShowInspect *ui.State[bool]
	PaletteOpen *ui.State[bool]
	PaletteQ    *ui.State[string]
	PaletteVal  *ui.State[string]

	ThemeMode  *ui.State[theme.Mode]
	LocaleTag  *ui.State[string]
	EditorSize *ui.State[float64]
	Activity   *ui.State[[]float32]
	Toasts     *overlay.ToastStore

	// Secondary preferences/inspector window lifecycle.
	PrefsOpen      *ui.State[bool]
	OpenPrefsWin   func()
	ClosePrefsWin  func()
	SetThemeSource func(theme.Mode)
	SetLocaleHook  func(string) error
	prefsWin       *etch.Window

	noteSeq       int
	EditorScroll  *ui.ScrollState
	SidebarScroll *ui.ScrollState
}

// NewModel initializes a rich demo workspace with folders, sample notes, and activity data.
func NewModel() *Model {
	notes := map[string]*ui.State[string]{
		"welcome": ui.NewState("# Welcome to Etch Workspace\n\nA multi-window notes & IDE demo built with pure Go.\n\n- Resizable 3-column `kit/pane` layout\n- `kit/nav` tabs & `kit/collection` TreeView\n- Press Cmd/Ctrl+K for the command palette\n- Live `ui.Canvas` activity sparkline"),
		"roadmap": ui.NewState("# 1.0 Roadmap\n\n- Virtualized 50k row table\n- Cross-platform AOT WGSL shaders\n- Signed delta self-updater\n- Accessible headless kit primitives"),
		"scratch": ui.NewState("# Scratchpad\n\nTry editing this note and watching the preview & sparkline update live."),
	}
	titles := map[string]string{
		"welcome": "Welcome.md",
		"roadmap": "Roadmap.md",
		"scratch": "Scratchpad.md",
	}

	welcomeNode := &NoteNode{ID: "welcome", Title: "Welcome.md"}
	roadmapNode := &NoteNode{ID: "roadmap", Title: "Roadmap.md"}
	scratchNode := &NoteNode{ID: "scratch", Title: "Scratchpad.md"}

	docsFolder := &NoteNode{
		ID:       "folder-docs",
		Title:    "Docs",
		Folder:   true,
		Children: []*NoteNode{welcomeNode, roadmapNode},
	}
	draftsFolder := &NoteNode{
		ID:       "folder-drafts",
		Title:    "Drafts",
		Folder:   true,
		Children: []*NoteNode{scratchNode},
	}
	roots := []*NoteNode{docsFolder, draftsFolder}
	ts := collection.NewKeyedTreeState(focus.SelectionSingle, func(n *NoteNode) string { return n.ID }, docsFolder, draftsFolder)

	m := &Model{
		TreeRoots:     roots,
		TreeState:     ts,
		Notes:         notes,
		Titles:        titles,
		OpenTabs:      ui.NewState([]string{"welcome", "roadmap"}),
		ActiveTab:     ui.NewState("welcome"),
		LeftRatio:     ui.NewState[float32](0.22),
		RightRatio:    ui.NewState[float32](0.72),
		ShowPreview:   ui.NewState(true),
		ShowInspect:   ui.NewState(true),
		PaletteOpen:   ui.NewState(false),
		PaletteQ:      ui.NewState(""),
		PaletteVal:    ui.NewState(""),
		ThemeMode:     ui.NewState(theme.System),
		LocaleTag:     ui.NewState("en"),
		EditorSize:    ui.NewState(13.0),
		Activity:      ui.NewState([]float32{3, 7, 5, 11, 8, 14, 10, 16, 12, 18, 15, 20}),
		Toasts:        overlay.NewToastStore(),
		PrefsOpen:     ui.NewState(false),
		EditorScroll:  &ui.ScrollState{},
		SidebarScroll: &ui.ScrollState{},
		noteSeq:       1,
	}
	return m
}

// OpenNote activates id in the tab bar (appending it if not already open).
func (m *Model) OpenNote(id string) {
	if _, ok := m.Notes[id]; !ok {
		return
	}
	tabs := m.OpenTabs.Peek()
	if !slices.Contains(tabs, id) {
		next := append(slices.Clone(tabs), id)
		m.OpenTabs.Set(next)
	}
	m.ActiveTab.Set(id)
}

// CloseTab removes id from open tabs while keeping at least one note available.
func (m *Model) CloseTab(id string) {
	tabs := m.OpenTabs.Peek()
	idx := slices.Index(tabs, id)
	if idx < 0 {
		return
	}
	next := slices.Delete(slices.Clone(tabs), idx, idx+1)
	m.OpenTabs.Set(next)
	if m.ActiveTab.Peek() == id {
		if len(next) > 0 {
			m.ActiveTab.Set(next[max(idx-1, 0)])
		} else {
			m.ActiveTab.Set("")
		}
	}
}

// CreateNote appends a new note under Drafts and opens it.
func (m *Model) CreateNote() string {
	id := fmt.Sprintf("note-%d", m.noteSeq)
	m.noteSeq++
	title := fmt.Sprintf("Untitled-%d.md", m.noteSeq-1)
	m.Notes[id] = ui.NewState("# " + title + "\n\nNew note created in Workspace.")
	m.Titles[id] = title
	node := &NoteNode{ID: id, Title: title}
	if len(m.TreeRoots) > 1 {
		m.TreeRoots[1].Children = append(m.TreeRoots[1].Children, node)
	}
	m.OpenNote(id)
	m.recordEditActivity()
	m.Toasts.Push(overlay.ToastSpec{
		Title:    "Created " + title,
		Severity: overlay.ToastSuccess,
		Duration: 3 * time.Second,
	})
	return id
}

func (m *Model) recordEditActivity() {
	next := slices.Clone(m.Activity.Peek())
	if len(next) >= 16 {
		next = next[1:]
	}
	last := float32(6)
	if len(next) > 0 {
		last = min(next[len(next)-1]+2, 24)
	}
	m.Activity.Set(append(next, last))
}

// TogglePreview flips the formatted Markdown preview pane.
func (m *Model) TogglePreview() {
	m.ShowPreview.Set(!m.ShowPreview.Peek())
}

// ToggleInspector flips the right inspector pane.
func (m *Model) ToggleInspector() {
	m.ShowInspect.Set(!m.ShowInspect.Peek())
}

// OpenPreferences opens or focuses the secondary preferences window.
func (m *Model) OpenPreferences() {
	m.PrefsOpen.Set(true)
	if m.OpenPrefsWin != nil {
		m.OpenPrefsWin()
	}
}

// ClosePreferences closes the secondary preferences window.
func (m *Model) ClosePreferences() {
	m.PrefsOpen.Set(false)
	if m.ClosePrefsWin != nil {
		m.ClosePrefsWin()
	}
}

// SetThemeMode updates the workspace theme mode and optional OS hook.
func (m *Model) SetThemeMode(mode theme.Mode) {
	m.ThemeMode.Set(mode)
	if m.SetThemeSource != nil {
		m.SetThemeSource(mode)
	}
}

// SetLocale updates the workspace locale tag and optional OS hook.
func (m *Model) SetLocale(tag string) {
	m.LocaleTag.Set(tag)
	if m.SetLocaleHook != nil {
		_ = m.SetLocaleHook(tag)
	}
}

// Commands builds the current command palette items.
func (m *Model) Commands() []CommandItem {
	return []CommandItem{
		{ID: "new-note", Label: "New Note", Shortcut: "CmdOrCtrl+N", Run: func() { m.CreateNote() }},
		{ID: "toggle-preview", Label: "Toggle Preview", Shortcut: "CmdOrCtrl+P", Run: m.TogglePreview},
		{ID: "toggle-inspector", Label: "Toggle Inspector", Shortcut: "CmdOrCtrl+I", Run: m.ToggleInspector},
		{ID: "open-prefs", Label: "Open Preferences Window", Shortcut: "CmdOrCtrl+,", Run: m.OpenPreferences},
		{ID: "theme-dark", Label: "Switch to Dark Theme", Run: func() { m.SetThemeMode(theme.Dark) }},
		{ID: "theme-light", Label: "Switch to Light Theme", Run: func() { m.SetThemeMode(theme.Light) }},
		{ID: "toast-demo", Label: "Show Toast Notification", Run: func() {
			m.Toasts.Push(overlay.ToastSpec{
				Title:       "Workspace Saved",
				Description: "All notes are synced in memory.",
				Severity:    overlay.ToastInfo,
				Duration:    3 * time.Second,
			})
		}},
	}
}

// WireLiveWindows connects real etch.NewWindow lifecycle for the secondary Preferences window.
func (m *Model) WireLiveWindows() {
	m.SetThemeSource = theme.SetSource
	m.OpenPrefsWin = func() {
		if m.prefsWin != nil && !m.prefsWin.IsDestroyed() {
			m.prefsWin.Show()
			return
		}
		v := ui.New(func(c *ui.Ctx) {
			PrefsRoot(c, m)
		})
		w, err := etch.NewWindow(etch.WindowOptions{
			Title:     "Workspace Preferences",
			Width:     420,
			Height:    340,
			MinWidth:  360,
			MinHeight: 280,
			StateKey:  "example-workspace-prefs",
			Content:   v.Content(),
		})
		if err != nil {
			m.Toasts.Push(overlay.ToastSpec{Title: "Failed to open preferences: " + err.Error(), Severity: overlay.ToastError})
			return
		}
		m.prefsWin = w
		w.OnClosed(func() {
			m.prefsWin = nil
			m.PrefsOpen.Set(false)
		})
	}
	m.ClosePrefsWin = func() {
		if m.prefsWin != nil && !m.prefsWin.IsDestroyed() {
			m.prefsWin.Close()
		}
	}
}

// --- Palette ---

type wsPalette struct {
	dark    bool
	bg      ui.Color
	sidebar ui.Color
	surface ui.Color
	alt     ui.Color
	border  ui.Color
	fg      ui.Color
	muted   ui.Color
	accent  ui.Color
	ok      ui.Color
	warn    ui.Color
}

func resolveWSPalette(c *ui.Ctx, mode theme.Mode) wsPalette {
	dark := c.Env().Dark
	switch mode {
	case theme.Dark:
		dark = true
	case theme.Light:
		dark = false
	}
	if dark {
		return wsPalette{
			dark:    true,
			bg:      ui.Hex(0x0B1120),
			sidebar: ui.Hex(0x0F172A),
			surface: ui.Hex(0x131C31),
			alt:     ui.Hex(0x1E293B),
			border:  ui.Hex(0x283548),
			fg:      ui.Hex(0xE2E8F0),
			muted:   ui.Hex(0x94A3B8),
			accent:  ui.Hex(0x818CF8),
			ok:      ui.Hex(0x34D399),
			warn:    ui.Hex(0xFBBF24),
		}
	}
	return wsPalette{
		dark:    false,
		bg:      ui.Hex(0xF1F5F9),
		sidebar: ui.Hex(0xF8FAFC),
		surface: ui.Hex(0xFFFFFF),
		alt:     ui.Hex(0xE2E8F0),
		border:  ui.Hex(0xCBD5E1),
		fg:      ui.Hex(0x0F172A),
		muted:   ui.Hex(0x475569),
		accent:  ui.Hex(0x4F46E5),
		ok:      ui.Hex(0x059669),
		warn:    ui.Hex(0xD97706),
	}
}

func toolbarBtn(c *ui.Ctx, p wsPalette, label, tip, testID string, active bool, onClick func()) ui.Node {
	bg := p.alt
	fg := p.fg
	if active {
		bg = p.accent
		fg = ui.Hex(0xFFFFFF)
	}
	h := control.Button(c, onClick, control.ButtonOpts{Label: label, TestID: testID}).
		H(ui.Px(28)).PadXY(10, 0).Radius(6).Bg(bg).Center().Body(func() {
		ui.Text(c, label, text.Style{Size: 11}).Fg(fg).NoWrap()
	})
	return overlay.AttachTooltip(c, h, func(tc *ui.Ctx, th ui.Node, st overlay.OverlayState) {
		th.Bind().Opacity(st.Progress)
		th.PadXY(8, 4).Radius(5).Bg(p.alt).Border(ui.Border{Width: 1, Color: p.border}).Body(func() {
			ui.Text(tc, tip, text.Style{Size: 11}).Fg(p.fg).NoWrap()
		})
	})
}

// Root builds the main 3-column workspace window UI.
func Root(c *ui.Ctx, m *Model) {
	if m == nil {
		m = ui.Use[Model](c, func(dst *Model) { *dst = *NewModel() })
	}
	mode := m.ThemeMode.Get(c)
	loc := m.LocaleTag.Get(c)
	p := resolveWSPalette(c, mode)
	tr := wsText(loc)
	dir := ui.DirLTR
	if i18n.Direction(loc) == i18n.DirRTL {
		dir = ui.DirRTL
	}

	ui.OnWindowShortcut(c, input.KeyK, input.ModPrimary, func() {
		m.PaletteOpen.Set(!m.PaletteOpen.Peek())
	}, ui.ShortcutOpts{AllowInTextInput: true})

	ui.Col(c).Fill().Dir(dir).Bg(p.bg).Body(func() {
		// Top toolbar with tooltips & palette trigger.
		ui.Row(c).W(ui.Fill).H(ui.Px(42)).Bg(p.surface).PadXY(12, 0).Gap(8).
			Cross(ui.AlignCenter).Border(ui.Border{Width: 1, Color: p.border}).Body(func() {
			ui.Text(c, tr.Workspace, text.Style{Size: 14, Weight: 600}).Fg(p.fg).NoWrap()
			ui.Spacer(c)
			toolbarBtn(c, p, tr.NewNote, "Create a new note in Drafts", "btn-new-note", false, func() { m.CreateNote() })
			toolbarBtn(c, p, tr.Preview, "Toggle formatted preview pane", "btn-toggle-preview", m.ShowPreview.Get(c), m.TogglePreview)
			toolbarBtn(c, p, tr.Inspector, "Toggle right inspector panel", "btn-toggle-inspector", m.ShowInspect.Get(c), m.ToggleInspector)
			toolbarBtn(c, p, tr.SearchCmd+" (⌘K)", "Open command palette", "btn-palette", m.PaletteOpen.Get(c), func() {
				m.PaletteOpen.Set(true)
			})
			toolbarBtn(c, p, tr.Prefs, "Open secondary preferences window", "btn-prefs", m.PrefsOpen.Get(c), m.OpenPreferences)
		})

		// 3-column resizable workspace via nested kit/pane.SplitPane.
		pane.SplitPane(c, m.LeftRatio,
			func(c *ui.Ctx, h ui.Node) {
				renderSidebar(c, m, p, h)
			},
			func(c *ui.Ctx, h ui.Node) {
				h.Body(func() {
					if m.ShowInspect.Get(c) {
						pane.SplitPane(c, m.RightRatio,
							func(c *ui.Ctx, eh ui.Node) {
								renderEditorArea(c, m, p, tr, eh)
							},
							func(c *ui.Ctx, ih ui.Node) {
								renderInspector(c, m, p, tr, ih)
							},
							func(c *ui.Ctx, sh ui.Node, st pane.SashState) {
								sashColor := p.border
								if st.Hovered || st.Dragging {
									sashColor = p.accent
								}
								sh.Bg(sashColor)
							},
							pane.SplitPaneOpts{MinFirst: 260, MinSecond: 180, SashSize: 4, Label: "Editor/Inspector Split"},
						).Fill()
					} else {
						renderEditorArea(c, m, p, tr, ui.Box(c).Fill())
					}
				})
			},
			func(c *ui.Ctx, sh ui.Node, st pane.SashState) {
				sashColor := p.border
				if st.Hovered || st.Dragging {
					sashColor = p.accent
				}
				sh.Bg(sashColor)
			},
			pane.SplitPaneOpts{MinFirst: 150, MinSecond: 320, SashSize: 4, Label: "Sidebar/Main Split"},
		).W(ui.Fill).H(ui.Flex(1))

		// Command Palette dialog (kit/overlay.Dialog + kit/collection.Combobox).
		overlay.Dialog(c, m.PaletteOpen, func(dc *ui.Ctx, d overlay.DialogParts) {
			cmds := m.Commands()
			labels := make([]string, len(cmds))
			byLabel := make(map[string]CommandItem, len(cmds))
			for i, cmd := range cmds {
				labels[i] = cmd.Label
				byLabel[cmd.Label] = cmd
			}
			d.Backdrop.Bg(ui.RGBA(0, 0, 0, 0.45)).Center()
			d.Panel.W(ui.Px(440)).Bg(p.surface).Radius(10).PadAll(12).Gap(8).
				Border(ui.Border{Width: 1, Color: p.accent}).TestID("command-palette").Body(func() {
				ui.Row(dc).W(ui.Fill).Cross(ui.AlignCenter).Body(func() {
					ui.Text(dc, tr.SearchCmd, text.Style{Size: 13, Weight: 600}).Fg(p.fg).NoWrap()
					ui.Spacer(dc)
					control.Button(dc, d.Close, control.ButtonOpts{Label: tr.Close, TestID: "btn-palette-close"}).
						H(ui.Px(24)).PadXY(8, 0).Radius(4).Bg(p.alt).Center().Body(func() {
						ui.Text(dc, "Esc", text.Style{Size: 11}).Fg(p.muted).NoWrap()
					})
				})
				collection.Combobox(dc, m.PaletteVal, m.PaletteQ, labels, func(oc *ui.Ctx, oh ui.Node, item string, st collection.ComboboxItemState) {
					bg := p.surface
					if st.Highlighted || st.Selected {
						bg = p.alt
					}
					oh.W(ui.Fill).H(ui.Px(32)).PadXY(10, 0).Radius(5).Bg(bg).Cross(ui.AlignCenter).Body(func() {
						ui.Text(oc, item, text.Style{Size: 12}).W(ui.Flex(1)).Fg(p.fg).NoWrap()
						if cmd, ok := byLabel[item]; ok && cmd.Shortcut != "" {
							ui.Text(oc, cmd.Shortcut, text.Style{Size: 10}).Fg(p.muted).NoWrap()
						}
					})
				}, collection.ComboboxOpts[string]{
					Placeholder: tr.PaletteTip,
					Inline:      true,
					Label:       tr.SearchCmd,
					TestID:      "palette-combobox",
					OnChange: func(chosen string, ok bool) {
						if !ok {
							return
						}
						if cmd, exists := byLabel[chosen]; exists && cmd.Run != nil {
							m.PaletteOpen.Set(false)
							m.PaletteQ.Set("")
							cmd.Run()
						}
					},
				})
			})
		}, overlay.DialogOpts{Label: tr.SearchCmd, TestID: "palette-dialog"})

		// Toast notifications.
		overlay.Toaster(c, m.Toasts, func(tc *ui.Ctx, tp overlay.ToastParts) {
			accent := p.accent
			switch tp.Item.Spec.Severity {
			case overlay.ToastSuccess:
				accent = p.ok
			case overlay.ToastError:
				accent = p.warn
			}
			tp.Handle.Bind().Opacity(tp.State.Progress)
			tp.Handle.W(ui.Px(260)).Bg(p.surface).Radius(8).PadAll(10).Gap(4).
				Border(ui.Border{Width: 1, Color: accent}).Body(func() {
				ui.Text(tc, tp.Item.Spec.Title, text.Style{Size: 12, Weight: 600}).Fg(p.fg).NoWrap()
				if tp.Item.Spec.Description != "" {
					ui.Text(tc, tp.Item.Spec.Description, text.Style{Size: 11}).Fg(p.muted)
				}
			})
		}, overlay.ToasterOpts{Position: overlay.ToastBottomRight, Label: "Workspace Toasts"})
	})
}

func renderSidebar(c *ui.Ctx, m *Model, p wsPalette, h ui.Node) {
	ctxItems := []overlay.MenuItem{
		{ID: "new", Label: "New Note", OnSelect: func() { m.CreateNote() }},
		{ID: "prefs", Label: "Preferences…", OnSelect: m.OpenPreferences},
	}
	h = h.Bg(p.sidebar).PadAll(8)
	h = overlay.AttachContextMenu(c, h, ctxItems, func(mc *ui.Ctx, mh ui.Node, item overlay.MenuItem, st overlay.MenuRenderItemState) {
		bg := p.surface
		if st.Highlighted {
			bg = p.alt
		}
		mh.W(ui.Fill).H(ui.Px(28)).PadXY(10, 0).Bg(bg).Cross(ui.AlignCenter).Body(func() {
			ui.Text(mc, item.Label, text.Style{Size: 12}).Fg(p.fg).NoWrap()
		})
	}, overlay.ContextMenuOpts{Label: "Sidebar Context Menu"})

	h.Body(func() {
		ui.Col(c).Fill().Gap(6).Body(func() {
			ui.Text(c, "EXPLORER", text.Style{Size: 10, Weight: 600}).Fg(p.muted).PadXY(6, 2).NoWrap()
			collection.TreeView(c, m.TreeRoots, m.TreeState, func(tc *ui.Ctx, nh ui.Node, item *NoteNode, st collection.TreeNodeState) {
				bg := ui.Transparent()
				if st.Selected {
					bg = p.alt
				}
				prefix := "  "
				if item.Folder {
					if st.Expanded {
						prefix = "▾ "
					} else {
						prefix = "▸ "
					}
				}
				indent := float32((st.Level - 1) * 12)
				nh.W(ui.Fill).H(ui.Px(26)).PadTRBL(0, 6, 0, 6+indent).Radius(5).Bg(bg).Cross(ui.AlignCenter).
					TestID("tree-" + item.ID).Body(func() {
					ui.Text(tc, prefix+item.Title, text.Style{Size: 12}).Fg(p.fg).Truncate(ui.TruncateEnd).NoWrap()
				})
			}, collection.TreeOpts[*NoteNode]{
				ItemKey:     func(n *NoteNode) string { return n.ID },
				GetChildren: func(n *NoteNode) []*NoteNode { return n.Children },
				ItemLabel:   func(n *NoteNode) string { return n.Title },
				Scroll:      m.SidebarScroll,
				Label:       "Workspace Files",
				OnActivate: func(n *NoteNode) {
					if !n.Folder {
						m.OpenNote(n.ID)
					}
				},
			}).W(ui.Fill).H(ui.Flex(1))
		})
	})
}

func renderEditorArea(c *ui.Ctx, m *Model, p wsPalette, tr wsStrings, h ui.Node) {
	openTabs := m.OpenTabs.Get(c)
	showPreview := m.ShowPreview.Get(c)
	fontSize := float32(m.EditorSize.Get(c))

	h.Bg(p.bg).Body(func() {
		ui.Col(c).Fill().Body(func() {
			if len(openTabs) == 0 {
				ui.Box(c).Fill().Center().Body(func() {
					ui.Text(c, "Open a note from the Explorer or press New Note.", text.Style{Size: 13}).Fg(p.muted).NoWrap()
				})
				return
			}
			nav.Tabs(c, m.ActiveTab, openTabs, func(tc *ui.Ctx, api nav.TabsAPI[string]) {
				api.TabList(tc, func(render func(func(*ui.Ctx, ui.Node, string, nav.TabState))) {
					render(func(rc *ui.Ctx, th ui.Node, id string, st nav.TabState) {
						bg := p.sidebar
						if st.Selected {
							bg = p.surface
						}
						title := m.Titles[id]
						if title == "" {
							title = id
						}
						th.H(ui.Px(34)).PadXY(12, 0).Gap(8).Bg(bg).
							Border(ui.Border{Width: 1, Color: p.border}).Cross(ui.AlignCenter).
							TestID("open-tab-" + id).Body(func() {
							ui.Text(rc, title, text.Style{Size: 12}).Fg(p.fg).NoWrap()
						})
					})
				}).W(ui.Fill).Bg(p.sidebar)

				active := api.Active()
				noteState, ok := m.Notes[active]
				if !ok {
					return
				}
				api.Panel(tc, active, func(pc *ui.Ctx, ph ui.Node, ps nav.TabPanelState) {
					ph.Bind().Opacity(ps.Progress)
					ph.W(ui.Fill).H(ui.Flex(1)).PadAll(12).Gap(12).Body(func() {
						ui.Row(pc).Fill().Gap(12).Body(func() {
							edit.TextArea(pc, noteState, edit.TextAreaOpts{
								Label:  "Note Editor",
								TestID: "note-editor",
								Style:  text.Style{Size: fontSize},
								Scroll: m.EditorScroll,
								OnChange: func(_ string) {
									m.recordEditActivity()
								},
							}).W(ui.Flex(1)).H(ui.Fill).Bg(p.surface).Radius(8).PadAll(12).
								Border(ui.Border{Width: 1, Color: p.border})

							ui.Presence(pc, showPreview, ui.PresenceSpec{
								Enter: ui.SpringGentle(),
								Exit:  ui.SpringGentle(),
								From:  ui.PresenceVisual{}.Opacity(0),
							}, func(pvc *ui.Ctx, _ ui.PresenceState) {
								ui.Col(pvc).W(ui.Flex(1)).H(ui.Fill).Bg(p.surface).Radius(8).PadAll(12).Gap(6).
									Border(ui.Border{Width: 1, Color: p.border}).
									TestID("markdown-preview").
									Clip(ui.ClipRect).Scroll(ui.ScrollOpts{Axes: ui.ScrollVertical}).Body(func() {
									ui.Col(pvc).W(ui.Fill).H(ui.Hug).Gap(6).Body(func() {
										ui.Text(pvc, strings.ToUpper(tr.Preview), text.Style{Size: 10, Weight: 600}).Fg(p.muted).NoWrap()
										renderPreviewLines(pvc, noteState.Get(pvc), p)
									})
								})
							})
						})
					})
				})
			}, nav.TabsOpts[string]{Label: "Open Note Tabs"})
		})
	})
}

func renderPreviewLines(c *ui.Ctx, src string, p wsPalette) {
	for _, line := range strings.Split(src, "\n") {
		switch {
		case strings.HasPrefix(line, "# "):
			ui.Text(c, strings.TrimPrefix(line, "# "), text.Style{Size: 16, Weight: 600}).Fg(p.fg)
		case strings.HasPrefix(line, "- "):
			ui.Text(c, "• "+strings.TrimPrefix(line, "- "), text.Style{Size: 12}).Fg(p.fg)
		case strings.TrimSpace(line) == "":
			ui.Box(c).H(ui.Px(4))
		default:
			ui.Text(c, line, text.Style{Size: 12}).Fg(p.muted)
		}
	}
}

func renderInspector(c *ui.Ctx, m *Model, p wsPalette, tr wsStrings, h ui.Node) {
	active := m.ActiveTab.Get(c)
	content := ""
	if ns, ok := m.Notes[active]; ok {
		content = ns.Get(c)
	}
	words := len(strings.Fields(content))
	lines := strings.Count(content, "\n") + 1
	if content == "" {
		lines = 0
	}
	samples := m.Activity.Get(c)

	h.Bg(p.sidebar).PadAll(12).Body(func() {
		ui.Col(c).Fill().Gap(12).Body(func() {
			ui.Text(c, strings.ToUpper(tr.Inspector), text.Style{Size: 10, Weight: 600}).Fg(p.muted).NoWrap()
			ui.Col(c).W(ui.Fill).Bg(p.surface).Radius(8).PadAll(10).Gap(6).
				Border(ui.Border{Width: 1, Color: p.border}).Body(func() {
				ui.Text(c, fmt.Sprintf("%s: %d", tr.Words, words), text.Style{Size: 12}).Fg(p.fg).NoWrap()
				ui.Text(c, fmt.Sprintf("%s: %d", tr.Lines, lines), text.Style{Size: 12}).Fg(p.muted).NoWrap()
			})

			ui.Text(c, tr.Activity, text.Style{Size: 11, Weight: 600}).Fg(p.fg).NoWrap()
			// Custom ui.Canvas sparkline.
			ui.Box(c).W(ui.Fill).H(ui.Px(90)).Bg(p.surface).Radius(8).
				Border(ui.Border{Width: 1, Color: p.border}).
				Draw(func(cv *ui.Canvas, bounds geom.RectF) {
					drawSparkline(cv, bounds, samples, p.accent, p.border)
				})
		})
	})
}

func drawSparkline(cv *ui.Canvas, bounds geom.RectF, samples []float32, accent, grid ui.Color) {
	if cv == nil || len(samples) < 2 || bounds.W <= 16 || bounds.H <= 16 {
		return
	}
	pad := float32(10)
	x0 := float32(bounds.X) + pad
	y0 := float32(bounds.Y) + pad
	w := float32(bounds.W) - pad*2
	h := float32(bounds.H) - pad*2

	// Subtle baseline.
	cv.Line([2]float32{x0, y0 + h}, [2]float32{x0 + w, y0 + h}, 1, grid)

	var maxV float32 = 1
	for _, s := range samples {
		if s > maxV {
			maxV = s
		}
	}
	step := w / float32(len(samples)-1)
	for i := range len(samples) - 1 {
		ax := x0 + float32(i)*step
		ay := y0 + h - (samples[i]/maxV)*h
		bx := x0 + float32(i+1)*step
		by := y0 + h - (samples[i+1]/maxV)*h
		cv.Line([2]float32{ax, ay}, [2]float32{bx, by}, 2, accent)
		cv.FillCircle(bx, by, 2.5, accent)
	}
}

// PrefsRoot renders the secondary Preferences window content (also testable headless).
func PrefsRoot(c *ui.Ctx, m *Model) {
	mode := m.ThemeMode.Get(c)
	loc := m.LocaleTag.Get(c)
	p := resolveWSPalette(c, mode)
	tr := wsText(loc)

	ui.Col(c).Fill().Bg(p.bg).PadAll(18).Gap(14).TestID("prefs-window").Body(func() {
		ui.Text(c, tr.Prefs, text.Style{Size: 16, Weight: 600}).Fg(p.fg).NoWrap()

		ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
			ui.Text(c, tr.Theme, text.Style{Size: 12}).Fg(p.muted).NoWrap()
			ui.Row(c).Gap(8).Body(func() {
				for _, tm := range []theme.Mode{theme.System, theme.Light, theme.Dark} {
					bg := p.alt
					fg := p.fg
					if mode == tm {
						bg = p.accent
						fg = ui.Hex(0xFFFFFF)
					}
					control.Button(c, func() { m.SetThemeMode(tm) }, control.ButtonOpts{
						Label:  string(tm),
						TestID: "prefs-theme-" + string(tm),
					}).H(ui.Px(30)).PadXY(12, 0).Radius(6).Bg(bg).Center().Body(func() {
						ui.Text(c, string(tm), text.Style{Size: 12}).Fg(fg).NoWrap()
					})
				}
			})
		})

		ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
			ui.Text(c, tr.Language, text.Style{Size: 12}).Fg(p.muted).NoWrap()
			ui.Row(c).Gap(8).Body(func() {
				for _, tag := range workspaceLocales {
					bg := p.alt
					fg := p.fg
					if loc == tag {
						bg = p.accent
						fg = ui.Hex(0xFFFFFF)
					}
					control.Button(c, func() { m.SetLocale(tag) }, control.ButtonOpts{
						Label:  i18n.Autonym(tag),
						TestID: "prefs-lang-" + tag,
					}).H(ui.Px(30)).PadXY(12, 0).Radius(6).Bg(bg).Center().Body(func() {
						ui.Text(c, i18n.Autonym(tag), text.Style{Size: 12}).Fg(fg).NoWrap()
					})
				}
			})
		})

		ui.Col(c).W(ui.Fill).Gap(6).Body(func() {
			ui.Text(c, fmt.Sprintf("%s: %.0f px", tr.FontSize, m.EditorSize.Get(c)), text.Style{Size: 12}).Fg(p.muted).NoWrap()
			control.Slider(c, m.EditorSize, func(sc *ui.Ctx, sp control.SliderParts) {
				sp.Root.W(ui.Px(260)).H(ui.Px(26)).Body(func() {
					sp.Track().W(ui.Px(260)).H(ui.Px(8)).Bg(p.alt).Radius(4).Body(func() {
						sp.Thumb().Size(ui.Px(16), ui.Px(16)).Bg(p.accent).Radius(8)
					})
				})
			}, control.SliderOpts{Min: 11, Max: 20, Label: tr.FontSize})
		})

		ui.Spacer(c)
		ui.Row(c).W(ui.Fill).Justify(ui.AlignEnd).Body(func() {
			control.Button(c, m.ClosePreferences, control.ButtonOpts{
				Label:  tr.Close,
				TestID: "btn-prefs-close",
			}).H(ui.Px(30)).PadXY(14, 0).Radius(6).Bg(p.accent).Center().Body(func() {
				ui.Text(c, tr.Close, text.Style{Size: 12}).Fg(ui.Hex(0xFFFFFF)).NoWrap()
			})
		})
	})
}
