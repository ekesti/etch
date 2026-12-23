//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/driver"
)

func atspiMsgForPath(p dbus.ObjectPath) dbus.Message {
	return dbus.Message{
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath: dbus.MakeVariant(p),
		},
	}
}

// TestTrashSpecSymlinkDirAndInfoParsing covers FreeDesktop Trash 1.0 contracts
// ported from legacy Linux and Windows trash suites: symlinks must be trashed
// without dereferencing their target, directories move intact, invalid paths
// fail cleanly, and .trashinfo parsing handles CRLF and UTF-8 escapes.
func TestTrashSpecSymlinkDirAndInfoParsing(t *testing.T) {
	for _, tc := range []struct {
		body string
		want string
		ok   bool
	}{
		{"[Trash Info]\nPath=/home/u/a b.txt\nDeletionDate=2026-11-21T10:00:00\n", "/home/u/a b.txt", true},
		{"[Trash Info]\r\nPath=/home/u/caf%C3%A9.txt\r\n", "/home/u/café.txt", true},
		{"[Trash Info]\nPath=/home/u/a%2Fb.txt\n", "/home/u/a/b.txt", true},
		{"[Trash Info]\nPath=docs/a%20b.txt\n", "docs/a b.txt", true},
		{"[Trash Info]\nDeletionDate=2026-11-21T10:00:00\n", "", false},
		{"[Trash Info]\nPath=%zz\n", "", false},
	} {
		got, ok := parseTrashInfoPath([]byte(tc.body))
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseTrashInfoPath(%q) = (%q, %v), want (%q, %v)", tc.body, got, ok, tc.want, tc.ok)
		}
	}

	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg-data"))

	if _, err := TrashItemResult(""); err == nil {
		t.Fatal("expected error for empty path")
	}
	if _, err := TrashItemResult(filepath.Join(tmp, "does-not-exist")); err == nil {
		t.Fatal("expected error for missing path")
	}

	// Trashing a symlink must move the symlink itself and keep target untouched.
	target := filepath.Join(tmp, "keep-me.txt")
	if err := os.WriteFile(target, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link-to-target")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	dstLink, err := TrashItemResult(link)
	if err != nil {
		t.Fatalf("TrashItemResult(symlink): %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "precious" {
		t.Fatalf("symlink target modified/deleted: data=%q err=%v", data, err)
	}
	if fi, err := os.Lstat(dstLink); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("trashed entry is not a symlink: fi=%v err=%v", fi, err)
	}

	// Trashing a directory preserves its nested files.
	dir := filepath.Join(tmp, "folder")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inside.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	dstDir, err := TrashItemResult(dir)
	if err != nil {
		t.Fatalf("TrashItemResult(dir): %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "inside.txt")); err != nil || string(got) != "ok" {
		t.Fatalf("trashed dir file = (%q, %v), want (ok, nil)", got, err)
	}
}

// TestATSPILifecycleDeltaSelectionAndActions mirrors Darwin/Windows accessibility
// contract tests: delta removal/reparenting, UTF-8 text slicing, disabled/state
// bits, key bindings, attributes, action dispatch, and window unregister cleanup.
func TestATSPILifecycleDeltaSelectionAndActions(t *testing.T) {
	a := NewATSPI(NewBus(nil), nil, nil)
	var actions []driver.SurfaceEvent
	a.RegisterWindow(9, "Editor", func(ev driver.SurfaceEvent) {
		actions = append(actions, ev)
	})

	a.UpdateTree(9, "Editor", &driver.AccessTree{
		Focus: 10,
		Nodes: []driver.AccessNode{
			{
				ID:           10,
				Parent:       -1,
				Role:         driver.RoleTextField,
				Label:        "Input",
				Value:        "你好🌍World",
				SelStart:     2,
				SelEnd:       3,
				States:       driver.AccessFocusable,
				Placeholder:  "Type here",
				KeyShortcuts: "Ctrl+K",
				AutoComplete: driver.AutoCompleteList,
				Bounds:       geom.RectF{X: 10, Y: 20, W: 200, H: 30},
			},
			{
				ID:     11,
				Parent: -1,
				Role:   driver.RoleButton,
				Label:  "DisabledBtn",
				States: driver.AccessDisabled,
			},
			{
				ID:     12,
				Parent: -1,
				Role:   driver.RoleGroup,
				Label:  "Panel",
			},
			{
				ID:       13,
				ParentID: 12,
				Role:     driver.RoleButton,
				Label:    "ChildBtn",
				States:   driver.AccessFocusable,
			},
		},
	})

	sub := &atspiSubtree{a: a}
	msg10 := atspiMsgForPath(a.nodePath(9, 10))
	msg11 := atspiMsgForPath(a.nodePath(9, 11))
	msg13 := atspiMsgForPath(a.nodePath(9, 13))

	// UTF-8 rune slicing + bounds clamping + caret offset.
	if n, _ := sub.GetCharacterCount(msg10); n != 8 {
		t.Fatalf("GetCharacterCount = %d, want 8", n)
	}
	if s, _ := sub.GetText(msg10, 0, 3); s != "你好🌍" {
		t.Fatalf("GetText(0,3) = %q, want 你好🌍", s)
	}
	if s, _ := sub.GetText(msg10, -5, -1); s != "你好🌍World" {
		t.Fatalf("GetText(-5,-1) = %q", s)
	}
	if s, _ := sub.GetText(msg10, 5, 2); s != "" {
		t.Fatalf("GetText(5,2) = %q, want empty", s)
	}
	if caret, _ := sub.GetCaretOffset(msg10); caret != 3 {
		t.Fatalf("GetCaretOffset = %d, want 3", caret)
	}
	if kb, _ := sub.GetKeyBinding(msg10, 0); kb != "Ctrl+K" {
		t.Fatalf("GetKeyBinding = %q, want Ctrl+K", kb)
	}
	attrs, _ := sub.GetAttributes(msg10)
	if attrs["placeholder-text"] != "Type here" {
		t.Fatalf("placeholder-text attr = %q", attrs["placeholder-text"])
	}

	// Disabled button must NOT carry ENABLED (bit 8) or SENSITIVE (bit 24).
	st11, _ := sub.GetState(msg11)
	if len(st11) < 2 || st11[0]&(1<<8) != 0 || st11[0]&(1<<24) != 0 {
		t.Fatalf("disabled node unexpectedly enabled/sensitive: %x", st11)
	}

	// Action dispatch forwards exact AccessAction events to window callback.
	if ok, _ := sub.DoAction(msg13, 0); !ok {
		t.Fatal("DoAction(13) returned false")
	}
	if ok, _ := sub.GrabFocus(msg13); !ok {
		t.Fatal("GrabFocus(13) returned false")
	}
	if ok, _ := sub.ScrollTo(msg13, 0); !ok {
		t.Fatal("ScrollTo(13) returned false")
	}
	if len(actions) != 3 ||
		actions[0].Action != driver.AccessPress || actions[0].ID != 13 ||
		actions[1].Action != driver.AccessFocus ||
		actions[2].Action != driver.AccessScrollIntoView {
		t.Fatalf("unexpected dispatched AT-SPI actions: %+v", actions)
	}

	// Delta removes node 11 and reparents node 13 to root (ParentID=0).
	a.ApplyDelta(9, "Editor", &driver.AccessDelta{
		Removes: []uint64{11},
		Upserts: []driver.AccessNode{
			{ID: 13, Parent: -1, Role: driver.RoleButton, Label: "PromotedBtn"},
		},
	})
	if role, _ := sub.GetRole(msg11); role != atspiRoleInvalid {
		t.Fatalf("removed node 11 role = %d, want invalid(0)", role)
	}
	w := a.windows[9]
	if len(w.childrenOf[12]) != 0 {
		t.Fatalf("expected node 12 to have 0 children after reparent, got %v", w.childrenOf[12])
	}
	if len(w.childrenOf[0]) != 3 {
		t.Fatalf("expected 3 top-level children (10,12,13), got %v", w.childrenOf[0])
	}

	a.UnregisterWindow(9)
	if _, exists := a.windows[9]; exists {
		t.Fatal("window 9 still registered after UnregisterWindow")
	}
}

func TestATSPIActionsTextEditableRelationsAndHitTest(t *testing.T) {
	a := NewATSPI(NewBus(nil), nil, nil)
	var actions []driver.SurfaceEvent
	a.RegisterWindow(11, "Inspector", func(ev driver.SurfaceEvent) {
		actions = append(actions, ev)
	})

	a.UpdateTree(11, "Inspector", &driver.AccessTree{
		Nodes: []driver.AccessNode{
			{
				ID:       1,
				Parent:   -1,
				Role:     driver.RoleRadioGroup,
				Label:    "Alignment",
				Controls: []uint64{2},
				Bounds:   geom.RectF{X: 0, Y: 0, W: 300, H: 120},
			},
			{
				ID:           2,
				ParentID:     1,
				Role:         driver.RoleButton,
				Label:        "Options",
				DescribedBy:  []uint64{3},
				ErrorMessage: []uint64{4},
				Actions:      driver.ActionPress | driver.ActionExpand | driver.ActionCollapse | driver.ActionShowMenu,
				Bounds:       geom.RectF{X: 12, Y: 14, W: 80, H: 28},
			},
			{
				ID:       3,
				ParentID: 1,
				Role:     driver.RoleText,
				Label:    "Helper",
				Bounds:   geom.RectF{X: 12, Y: 50, W: 140, H: 20},
			},
			{
				ID:       4,
				ParentID: 1,
				Role:     driver.RoleText,
				Label:    "Required",
				Bounds:   geom.RectF{X: 12, Y: 74, W: 140, H: 20},
			},
			{
				ID:       5,
				Parent:   -1,
				Role:     driver.RoleTextField,
				Label:    "Notes",
				Value:    "a😀\nbc",
				SelStart: 1,
				SelEnd:   3,
				States:   driver.AccessFocusable | driver.AccessMultiline,
				Bounds:   geom.RectF{X: 10, Y: 130, W: 220, H: 80},
				LineBoxes: []driver.AccessLineBox{
					{Line: 0, Bounds: geom.RectF{X: 14, Y: 134, W: 40, H: 18}},
					{Line: 1, Bounds: geom.RectF{X: 14, Y: 154, W: 30, H: 18}},
				},
			},
		},
	})

	sub := &atspiSubtree{a: a}
	msg1 := atspiMsgForPath(a.nodePath(11, 1))
	msg2 := atspiMsgForPath(a.nodePath(11, 2))
	msg3 := atspiMsgForPath(a.nodePath(11, 3))
	msg5 := atspiMsgForPath(a.nodePath(11, 5))

	// Static RoleText must not advertise Action interface or synthesize click action.
	if ifaces3, _ := sub.GetInterfaces(msg3); slices.Contains(ifaces3, atspiActionIface) {
		t.Fatalf("static RoleText unexpectedly advertised Action iface: %v", ifaces3)
	}
	if acts3, _ := sub.GetActions(msg3); len(acts3) != 0 {
		t.Fatalf("static RoleText GetActions = %+v, want empty", acts3)
	}

	// RoleRadioGroup mapping + xml-roles attribute.
	if role, _ := sub.GetRole(msg1); role != atspiRolePanel {
		t.Fatalf("RoleRadioGroup GetRole = %d, want panel (%d)", role, atspiRolePanel)
	}
	if attrs1, _ := sub.GetAttributes(msg1); attrs1["xml-roles"] != "radiogroup" {
		t.Fatalf("RoleRadioGroup xml-roles = %q, want radiogroup", attrs1["xml-roles"])
	}

	// GetRelationSet (ControllerFor, DescribedBy, ErrorMessage).
	rels1, _ := sub.GetRelationSet(msg1)
	if len(rels1) != 1 || rels1[0].Type != atspiRelationControllerFor || len(rels1[0].Targets) != 1 || rels1[0].Targets[0].Path != a.nodePath(11, 2) {
		t.Fatalf("msg1 GetRelationSet = %+v", rels1)
	}
	rels2, _ := sub.GetRelationSet(msg2)
	if len(rels2) != 2 || rels2[0].Type != atspiRelationDescribedBy || rels2[1].Type != atspiRelationErrorMessage {
		t.Fatalf("msg2 GetRelationSet = %+v", rels2)
	}

	// GetAccessibleAtPoint picks innermost descendant inside RoleRadioGroup.
	hit, _ := sub.GetAccessibleAtPoint(msg1, 20, 20, 0)
	if hit.Path != a.nodePath(11, 2) {
		t.Fatalf("GetAccessibleAtPoint(20,20) = %s, want %s", hit.Path, a.nodePath(11, 2))
	}

	// Multi-action list & DoAction dispatch.
	acts, _ := sub.GetActions(msg2)
	if len(acts) != 4 || acts[0].Name != "click" || acts[1].Name != "expand" || acts[2].Name != "collapse" || acts[3].Name != "show-menu" {
		t.Fatalf("GetActions = %+v", acts)
	}
	if ok, _ := sub.DoAction(msg2, 1); !ok {
		t.Fatal("DoAction(expand) returned false")
	}
	if ok, _ := sub.DoAction(msg2, 3); !ok {
		t.Fatal("DoAction(show-menu) returned false")
	}

	// Text selection, caret, LineBoxes range extents across UTF-8/UTF-16 surrogate pair, and EditableText.
	if nSel, _ := sub.GetNSelections(msg5); nSel != 1 {
		t.Fatalf("GetNSelections = %d, want 1", nSel)
	}
	if s0, s1, _ := sub.GetSelection(msg5, 0); s0 != 1 || s1 != 3 {
		t.Fatalf("GetSelection = (%d,%d), want (1,3)", s0, s1)
	}
	_, ext0Y, _, _, _ := sub.GetRangeExtents(msg5, 0, 2, 0) // line 0 ("a😀")
	_, ext1Y, _, _, _ := sub.GetRangeExtents(msg5, 3, 5, 0) // line 1 ("bc")
	if ext0Y != 134 || ext1Y != 154 {
		t.Fatalf("GetRangeExtents mismatch: ext0Y=%d ext1Y=%d", ext0Y, ext1Y)
	}
	if ok, _ := sub.SetCaretOffset(msg5, 2); !ok {
		t.Fatal("SetCaretOffset returned false")
	}
	if ok, _ := sub.SetSelection(msg5, 0, 1, 4); !ok {
		t.Fatal("SetSelection returned false")
	}
	if ok, _ := sub.SetTextContents(msg5, "updated"); !ok {
		t.Fatal("SetTextContents returned false")
	}
	if ok, _ := sub.InsertText(msg5, 1, "XYZ", 2); !ok {
		t.Fatal("InsertText returned false")
	}
	if ok, _ := sub.DeleteText(msg5, 1, 3); !ok {
		t.Fatal("DeleteText returned false")
	}
	if len(actions) < 9 {
		t.Fatalf("expected >= 9 dispatched events, got %d (%+v)", len(actions), actions)
	}
	if actions[0].Action != driver.AccessExpand || actions[1].Action != driver.AccessShowMenu {
		t.Fatalf("unexpected button actions: %+v", actions[:2])
	}
	// InsertText with length=2 must slice "XYZ" to "XY".
	if actions[6].Action != driver.AccessInsertText || actions[6].Text != "XY" {
		t.Fatalf("InsertText length slicing got %+v, want XY", actions[6])
	}
}

// TestTrayMenuVisibilityChecksAndAppearanceSwitch verifies DBusMenu hidden-item
// filtering, check/radio toggles, submenu updates, and template icon re-encoding
// across dark/light panel appearance switches.
func TestTrayMenuVisibilityChecksAndAppearanceSwitch(t *testing.T) {
	tr := &Tray{
		id:      "contract-tray",
		dark:    true,
		menuRev: 1,
	}
	pngBytes := makeTestPNG(t, 8, 8, color.NRGBA{R: 20, G: 40, B: 60, A: 200})
	if err := tr.SetImage(pngBytes, true); err != nil {
		t.Fatalf("SetImage: %v", err)
	}
	// On dark panel, template icon pixels must be whitened.
	if len(tr.pixmaps) != 1 || tr.pixmaps[0].Pixels[1] != 255 || tr.pixmaps[0].Pixels[2] != 255 || tr.pixmaps[0].Pixels[3] != 255 {
		t.Fatalf("dark template icon not whitened: %+v", tr.pixmaps[0].Pixels[:4])
	}
	// Switching to light panel keeps original dark RGB values.
	tr.NotifyAppearanceChanged(false)
	if tr.pixmaps[0].Pixels[1] != 20 || tr.pixmaps[0].Pixels[2] != 40 || tr.pixmaps[0].Pixels[3] != 60 {
		t.Fatalf("light template icon unexpectedly whitened: %+v", tr.pixmaps[0].Pixels[:4])
	}

	// Hidden items and check/radio toggles.
	tr.SetMenu(&driver.Menu{
		Items: []*driver.MenuItem{
			{ID: 1, Type: driver.MenuItemCheckbox, Label: "Auto", Enabled: true, Visible: true, Checked: true},
			{ID: 2, Type: driver.MenuItemNormal, Label: "Secret", Enabled: true, Visible: false},
			{ID: 3, Type: driver.MenuItemRadio, Label: "Fast", Enabled: false, Visible: true, Checked: false},
		},
	})
	root := tr.menuNodes[0]
	if root == nil || len(root.children) != 3 {
		t.Fatalf("expected 3 menu children, got %+v", root)
	}
	hiddenID := tr.menuItemToDBus[2]
	if vis, ok := toBool(tr.menuNodes[hiddenID].props["visible"]); !ok || vis {
		t.Fatalf("hidden menu item visible = (%v, %v), want false", vis, ok)
	}
	checkID := tr.menuItemToDBus[1]
	if ts, ok := tr.menuNodes[checkID].props["toggle-state"].Value().(int32); !ok || ts != 1 {
		t.Fatalf("checked item toggle-state = %v, want 1", tr.menuNodes[checkID].props["toggle-state"])
	}
	radioID := tr.menuItemToDBus[3]
	if en, ok := toBool(tr.menuNodes[radioID].props["enabled"]); !ok || en {
		t.Fatalf("disabled radio enabled = (%v, %v), want false", en, ok)
	}

	// Updating menu to nil clears hasMenu cleanly without panicking.
	tr.SetMenu(nil)
	if tr.hasMenu {
		t.Fatal("expected hasMenu=false after SetMenu(nil)")
	}
}

// TestLINUX11ATSPIGetStringAtOffsetWindowTitleExtentsAndState verifies LINUX-11:
// GetStringAtOffset/GetTextAtOffset/GetCharacterAtOffset rune granularity,
// dynamic SetWindowTitle, window frame GetExtents/GetSize, and live frame GetState.
func TestLINUX11ATSPIGetStringAtOffsetWindowTitleExtentsAndState(t *testing.T) {
	a := NewATSPI(NewBus(nil), nil, nil)
	a.RegisterWindow(42, "Initial", nil)
	a.SetWindowBounds(42, 1024, 768)
	a.SetWindowState(42, false, true, false)
	a.UpdateTree(42, "Initial", &driver.AccessTree{
		Nodes: []driver.AccessNode{
			{
				ID:     1,
				Parent: -1,
				Role:   driver.RoleTextField,
				Value:  "Hello 🌍! Second line.\nThird line",
			},
		},
	})

	sub := &atspiSubtree{a: a}
	winMsg := atspiMsgForPath(a.windowPath(42))
	txtMsg := atspiMsgForPath(a.nodePath(42, 1))

	// 1. Dynamic window title update.
	a.SetWindowTitle(42, "Renamed")
	nameProp, err := sub.PropGet(winMsg, atspiAccessIface, "Name")
	if err != nil || nameProp.Value() != "Renamed" {
		t.Fatalf("window Name after SetWindowTitle = (%v, %v), want Renamed", nameProp.Value(), err)
	}

	// 2. Window frame extents & size.
	ext, _ := sub.GetExtents(winMsg, 0)
	if ext != (atspiRect{X: 0, Y: 0, W: 1024, H: 768}) {
		t.Fatalf("window frame GetExtents = %+v, want 1024x768", ext)
	}
	w, h, _ := sub.GetSize(winMsg)
	if w != 1024 || h != 768 {
		t.Fatalf("window frame GetSize = (%d, %d), want (1024, 768)", w, h)
	}

	// 3. Live frame state bitset (unfocused -> focused -> minimized -> hidden).
	hasBit := func(bits []uint32, st uint) bool {
		return len(bits) > int(st/32) && bits[st/32]&(1<<(st%32)) != 0
	}
	stUnfocused, _ := sub.GetState(winMsg)
	if hasBit(stUnfocused, atspiStateActive) || !hasBit(stUnfocused, atspiStateVisible) || !hasBit(stUnfocused, atspiStateShowing) {
		t.Fatalf("unfocused visible frame states = %x", stUnfocused)
	}
	a.SetWindowState(42, true, true, false)
	stFocused, _ := sub.GetState(winMsg)
	if !hasBit(stFocused, atspiStateActive) || hasBit(stFocused, atspiStateIconified) {
		t.Fatalf("focused visible frame states = %x", stFocused)
	}
	a.SetWindowState(42, false, true, true)
	stMin, _ := sub.GetState(winMsg)
	if hasBit(stMin, atspiStateActive) || hasBit(stMin, atspiStateVisible) || !hasBit(stMin, atspiStateIconified) {
		t.Fatalf("minimized frame states = %x", stMin)
	}

	// 4. GetStringAtOffset / GetTextAtOffset / GetCharacterAtOffset with rune offsets.
	ch, s, e, _ := sub.GetStringAtOffset(txtMsg, 6, atspiGranularityChar)
	if ch != "🌍" || s != 6 || e != 7 {
		t.Fatalf("CHAR(6) = (%q, %d, %d), want (🌍, 6, 7)", ch, s, e)
	}
	if runeVal, _ := sub.GetCharacterAtOffset(txtMsg, 6); runeVal != '🌍' {
		t.Fatalf("GetCharacterAtOffset(6) = %U, want U+1F30D", runeVal)
	}
	word, s, e, _ := sub.GetStringAtOffset(txtMsg, 2, atspiGranularityWord)
	if word != "Hello" || s != 0 || e != 5 {
		t.Fatalf("WORD(2) = (%q, %d, %d), want (Hello, 0, 5)", word, s, e)
	}
	sent, s, e, _ := sub.GetStringAtOffset(txtMsg, 10, atspiGranularitySentence)
	if sent != "Second line." || s != 9 || e != 21 {
		t.Fatalf("SENTENCE(10) = (%q, %d, %d), want (Second line., 9, 21)", sent, s, e)
	}
	line, s, e, _ := sub.GetStringAtOffset(txtMsg, 24, atspiGranularityLine)
	if line != "Third line" || s != 22 || e != 32 {
		t.Fatalf("LINE(24) = (%q, %d, %d), want (Third line, 22, 32)", line, s, e)
	}
	// Out-of-range offsets must return empty cleanly.
	empty, s, e, _ := sub.GetStringAtOffset(txtMsg, -1, atspiGranularityWord)
	if empty != "" || s != 0 || e != 0 {
		t.Fatalf("out-of-range(-1) = (%q, %d, %d)", empty, s, e)
	}
	empty, s, e, _ = sub.GetStringAtOffset(txtMsg, 999, atspiGranularityWord)
	if empty != "" || s != 0 || e != 0 {
		t.Fatalf("out-of-range(999) = (%q, %d, %d)", empty, s, e)
	}
}
