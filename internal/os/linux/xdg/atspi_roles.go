//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"strconv"

	"ekesti.dev/etch/internal/os/driver"
)

// Standard AT-SPI2 role numbers (verified directly against atspi-constants.h).
const (
	atspiRoleInvalid          = 0
	atspiRoleAlert            = 2
	atspiRoleCheckBox         = 7
	atspiRoleCheckMenuItem    = 8
	atspiRoleComboBox         = 11
	atspiRoleDialog           = 16
	atspiRoleFrame            = 23
	atspiRoleImage            = 27
	atspiRoleLabel            = 29
	atspiRoleList             = 31
	atspiRoleListItem         = 32
	atspiRoleMenu             = 33
	atspiRoleMenuBar          = 34
	atspiRoleMenuItem         = 35
	atspiRoleTab              = 37
	atspiRoleTabList          = 38
	atspiRolePanel            = 39
	atspiRolePasswordText     = 40
	atspiRolePopupMenu        = 41
	atspiRoleProgressBar      = 42
	atspiRolePushButton       = 43
	atspiRoleRadioButton      = 44
	atspiRoleRadioMenuItem    = 45
	atspiRoleScrollPane       = 49
	atspiRoleSeparator        = 50
	atspiRoleSlider           = 51
	atspiRoleSpinButton       = 52
	atspiRoleSplitPane        = 53
	atspiRoleStatusBar        = 54
	atspiRoleTable            = 55
	atspiRoleTableCell        = 56
	atspiRoleColumnHeader     = 57
	atspiRoleRowHeader        = 58
	atspiRoleText             = 61
	atspiRoleToggleButton     = 62
	atspiRoleToolBar          = 63
	atspiRoleToolTip          = 64
	atspiRoleTree             = 65
	atspiRoleTreeTable        = 66
	atspiRoleApplication      = 75
	atspiRoleHeading          = 83
	atspiRoleForm             = 87
	atspiRoleLink             = 88
	atspiRoleTableRow         = 90
	atspiRoleTreeItem         = 91
	atspiRoleLevelBar         = 103
	atspiRoleArticle          = 109
	atspiRoleLandmark         = 110
	atspiRoleLog              = 111
	atspiRoleTimer            = 115
	atspiRoleContentDeletion  = 125
	atspiRoleContentInsertion = 126
	atspiRoleSwitch           = 130
)

// Standard AT-SPI2 state enum values (verified directly against atspi-constants.h).
const (
	atspiStateActive                 = 1
	atspiStateBusy                   = 3
	atspiStateChecked                = 4
	atspiStateEditable               = 7
	atspiStateEnabled                = 8
	atspiStateExpandable             = 9
	atspiStateExpanded               = 10
	atspiStateFocusable              = 11
	atspiStateFocused                = 12
	atspiStateHorizontal             = 14
	atspiStateIconified              = 15
	atspiStateMultiLine              = 17
	atspiStateMultiselectable        = 18
	atspiStateSelectable             = 22
	atspiStateSelected               = 23
	atspiStateSensitive              = 24
	atspiStateShowing                = 25
	atspiStateSingleLine             = 26
	atspiStateVertical               = 29
	atspiStateVisible                = 30
	atspiStateIndeterminate          = 32
	atspiStateInvalidEntry           = 36
	atspiStateSupportsAutocompletion = 37
	atspiStateCheckable              = 41
	atspiStateHasPopup               = 42
	atspiStateReadOnly               = 43
)

var (
	atspiRoles = map[driver.AccessRole]uint32{
		driver.RoleText: atspiRoleLabel, driver.RoleLink: atspiRoleLink, driver.RoleImage: atspiRoleImage,
		driver.RoleButton: atspiRolePushButton, driver.RoleMenuButton: atspiRolePushButton,
		driver.RolePopUpButton: atspiRolePushButton, driver.RoleDisclosure: atspiRolePushButton,
		driver.RoleColorWell: atspiRolePushButton, driver.RoleToggleButton: atspiRoleToggleButton,
		driver.RoleCheckBox: atspiRoleCheckBox, driver.RoleRadio: atspiRoleRadioButton, driver.RoleSwitch: atspiRoleSwitch,
		driver.RoleSlider: atspiRoleSlider, driver.RoleProgress: atspiRoleProgressBar,
		driver.RoleMeter: atspiRoleLevelBar, driver.RoleStepper: atspiRoleSpinButton,
		driver.RoleList: atspiRoleList, driver.RoleListItem: atspiRoleListItem,
		driver.RoleScroll: atspiRoleScrollPane, driver.RoleTabPanel: atspiRoleScrollPane,
		driver.RoleDialog: atspiRoleDialog, driver.RoleAlertDialog: atspiRoleDialog,
		driver.RolePopup: atspiRolePopupMenu, driver.RoleTooltip: atspiRoleToolTip,
		driver.RoleTabList: atspiRoleTabList, driver.RoleTab: atspiRoleTab,
		driver.RoleSplitter: atspiRoleSplitPane, driver.RoleSeparator: atspiRoleSeparator, driver.RoleStatus: atspiRoleStatusBar,
		driver.RoleTable: atspiRoleTable, driver.RoleGrid: atspiRoleTable, driver.RoleTreeGrid: atspiRoleTreeTable,
		driver.RoleRow: atspiRoleTableRow, driver.RoleCell: atspiRoleTableCell,
		driver.RoleColumnHeader: atspiRoleColumnHeader, driver.RoleRowHeader: atspiRoleRowHeader,
		driver.RoleTree: atspiRoleTree, driver.RoleTreeItem: atspiRoleTreeItem,
		driver.RoleToolbar: atspiRoleToolBar, driver.RoleComboBox: atspiRoleComboBox,
		driver.RoleRadioGroup: atspiRolePanel,
		driver.RoleMenu: atspiRoleMenu, driver.RoleMenuBar: atspiRoleMenuBar, driver.RoleMenuItem: atspiRoleMenuItem,
		driver.RoleMenuItemCheckBox: atspiRoleCheckMenuItem, driver.RoleMenuItemRadio: atspiRoleRadioMenuItem,
		driver.RoleHeading: atspiRoleHeading, driver.RoleForm: atspiRoleForm, driver.RoleArticle: atspiRoleArticle,
		driver.RoleNavigation: atspiRoleLandmark, driver.RoleRegion: atspiRoleLandmark, driver.RoleSearch: atspiRoleLandmark,
		driver.RoleMain: atspiRoleLandmark, driver.RoleBanner: atspiRoleLandmark,
		driver.RoleContentInfo: atspiRoleLandmark, driver.RoleComplementary: atspiRoleLandmark,
		driver.RoleLog: atspiRoleLog, driver.RoleTimer: atspiRoleTimer, driver.RoleAlert: atspiRoleAlert,
		driver.RoleDeletion: atspiRoleContentDeletion, driver.RoleInsertion: atspiRoleContentInsertion,
	}

	atspiRoleNames = map[uint32]string{
		atspiRoleApplication: "application", atspiRoleFrame: "frame",
		atspiRolePushButton: "push button", atspiRoleToggleButton: "toggle button",
		atspiRoleCheckBox: "check box", atspiRoleCheckMenuItem: "check menu item",
		atspiRoleRadioButton: "radio button", atspiRoleRadioMenuItem: "radio menu item",
		atspiRoleSwitch: "switch", atspiRoleText: "text", atspiRolePasswordText: "password text",
		atspiRoleLabel: "label", atspiRoleLink: "link", atspiRoleImage: "image",
		atspiRoleSlider: "slider", atspiRoleSpinButton: "spin button",
		atspiRoleProgressBar: "progress bar", atspiRoleLevelBar: "level bar",
		atspiRoleComboBox: "combo box", atspiRoleList: "list", atspiRoleListItem: "list item",
		atspiRoleScrollPane: "scroll pane", atspiRoleSeparator: "separator",
		atspiRoleSplitPane: "split pane", atspiRoleStatusBar: "status bar",
		atspiRoleTabList: "page tab list", atspiRoleTab: "page tab",
		atspiRoleTable: "table", atspiRoleTreeTable: "tree table",
		atspiRoleTableRow: "table row", atspiRoleTableCell: "table cell",
		atspiRoleColumnHeader: "column header", atspiRoleRowHeader: "row header",
		atspiRoleTree: "tree", atspiRoleTreeItem: "tree item",
		atspiRoleMenuBar: "menu bar", atspiRoleMenu: "menu",
		atspiRolePopupMenu: "popup menu", atspiRoleMenuItem: "menu item",
		atspiRoleToolBar: "tool bar", atspiRoleToolTip: "tool tip",
		atspiRoleHeading: "heading", atspiRoleForm: "form", atspiRoleArticle: "article",
		atspiRoleLandmark: "landmark", atspiRoleLog: "log", atspiRoleTimer: "timer",
		atspiRoleContentDeletion: "content deletion", atspiRoleContentInsertion: "content insertion",
		atspiRoleDialog: "dialog", atspiRoleAlert: "alert",
	}

	atspiStateFlags = [...]struct {
		flag  driver.AccessStates
		state uint
	}{
		{driver.AccessFocusable, atspiStateFocusable},
		{driver.AccessChecked, atspiStateChecked},
		{driver.AccessMixed, atspiStateIndeterminate},
		{driver.AccessSelectable, atspiStateSelectable},
		{driver.AccessSelected, atspiStateSelected},
		{driver.AccessMultiselectable, atspiStateMultiselectable},
		{driver.AccessExpandable, atspiStateExpandable},
		{driver.AccessExpanded, atspiStateExpanded},
		{driver.AccessInvalid, atspiStateInvalidEntry},
		{driver.AccessVertical, atspiStateVertical},
		{driver.AccessHorizontal, atspiStateHorizontal},
		{driver.AccessBusy, atspiStateBusy},
	}

	atspiPopupNames = map[driver.AccessPopup]string{
		driver.PopupMenu: "menu", driver.PopupListBox: "listbox",
		driver.PopupTree: "tree", driver.PopupGrid: "grid", driver.PopupDialog: "dialog",
	}
	atspiCurrentNames = map[driver.AccessCurrent]string{
		driver.CurrentItem: "true", driver.CurrentPage: "page", driver.CurrentStep: "step",
		driver.CurrentLocation: "location", driver.CurrentDate: "date", driver.CurrentTime: "time",
	}
	atspiAutoCompleteNames = map[driver.AccessAutoComplete]string{
		driver.AutoCompleteInline: "inline", driver.AutoCompleteList: "list", driver.AutoCompleteBoth: "both",
	}
	atspiXMLRoles = map[driver.AccessRole]string{
		driver.RoleNavigation: "navigation", driver.RoleRegion: "region", driver.RoleSearch: "search",
		driver.RoleMain: "main", driver.RoleBanner: "banner", driver.RoleContentInfo: "contentinfo",
		driver.RoleComplementary: "complementary", driver.RoleForm: "form", driver.RoleGrid: "grid",
		driver.RoleTreeGrid: "treegrid", driver.RoleTabPanel: "tabpanel", driver.RoleRadioGroup: "radiogroup",
		driver.RoleLog: "log", driver.RoleTimer: "timer", driver.RoleAlert: "alert", driver.RoleStatus: "status",
	}
)

func atspiRole(r driver.AccessRole, st driver.AccessStates) uint32 {
	if r == driver.RoleTextField {
		if st&driver.AccessPassword != 0 {
			return atspiRolePasswordText
		}
		return atspiRoleText
	}
	if role, ok := atspiRoles[r]; ok {
		return role
	}
	return atspiRolePanel
}

func atspiRoleName(role uint32) string {
	if name, ok := atspiRoleNames[role]; ok {
		return name
	}
	return "panel"
}

func atspiFrameStatesBitset(focused, visible, minimized bool) []uint32 {
	var bits [2]uint32
	set := func(state uint) {
		if state < 64 {
			bits[state/32] |= 1 << (state % 32)
		}
	}
	set(atspiStateEnabled)
	set(atspiStateSensitive)
	if visible && !minimized {
		set(atspiStateVisible)
		set(atspiStateShowing)
		if focused {
			set(atspiStateActive)
		}
	}
	if minimized {
		set(atspiStateIconified)
	}
	return bits[:]
}

func atspiStatesBitset(
	role driver.AccessRole,
	st driver.AccessStates,
	focused, isFrame bool,
	hasPopup driver.AccessPopup,
	autoComplete driver.AccessAutoComplete,
) []uint32 {
	var bits [2]uint32
	set := func(state uint) {
		if state < 64 {
			bits[state/32] |= 1 << (state % 32)
		}
	}

	if st&driver.AccessDisabled == 0 {
		set(atspiStateEnabled)
		set(atspiStateSensitive)
	}
	if st&driver.AccessOffscreen == 0 {
		set(atspiStateVisible)
		set(atspiStateShowing)
	}
	if isFrame {
		set(atspiStateActive)
		return bits[:]
	}

	switch role {
	case driver.RoleCheckBox, driver.RoleRadio, driver.RoleSwitch,
		driver.RoleMenuItemCheckBox, driver.RoleMenuItemRadio, driver.RoleToggleButton:
		set(atspiStateCheckable)
	}
	if focused {
		set(atspiStateFocused)
	}
	for _, m := range atspiStateFlags {
		if st&m.flag != 0 {
			set(m.state)
		}
	}
	if st&driver.AccessMultiline != 0 {
		set(atspiStateMultiLine)
	} else if role == driver.RoleTextField {
		set(atspiStateSingleLine)
	}
	if st&driver.AccessReadOnly != 0 {
		set(atspiStateReadOnly)
	} else if role == driver.RoleTextField && st&driver.AccessDisabled == 0 {
		set(atspiStateEditable)
	}
	if hasPopup != driver.PopupNone {
		set(atspiStateHasPopup)
	}
	if autoComplete != driver.AutoCompleteNone {
		set(atspiStateSupportsAutocompletion)
	}
	return bits[:]
}

func atspiNodeAttributes(n *driver.AccessNode) map[string]string {
	attrs := map[string]string{}
	if n.RoleDescription != "" {
		attrs["roledescription"] = n.RoleDescription
	}
	if n.Placeholder != "" {
		attrs["placeholder-text"] = n.Placeholder
	}
	if n.Level > 0 {
		attrs["level"] = strconv.Itoa(n.Level)
	}
	if n.PosInSet > 0 {
		attrs["posinset"] = strconv.Itoa(n.PosInSet)
	}
	if n.SetSize > 0 {
		attrs["setsize"] = strconv.Itoa(n.SetSize)
	}
	if hp := atspiPopupNames[n.HasPopup]; hp != "" {
		attrs["haspopup"] = hp
	}
	if cur := atspiCurrentNames[n.Current]; cur != "" {
		attrs["current"] = cur
	}
	if ac := atspiAutoCompleteNames[n.AutoComplete]; ac != "" {
		attrs["autocomplete"] = ac
	}
	if n.States&driver.AccessInvalid != 0 {
		attrs["invalid"] = "true"
	}
	switch {
	case n.States&driver.AccessSortAscending != 0:
		attrs["sort"] = "ascending"
	case n.States&driver.AccessSortDescending != 0:
		attrs["sort"] = "descending"
	case n.States&driver.AccessSortOther != 0:
		attrs["sort"] = "other"
	}
	if xr := atspiXMLRoles[n.Role]; xr != "" {
		attrs["xml-roles"] = xr
	}
	if live, atomic := n.Role.Live(); live != "" {
		attrs["live"] = live
		if atomic {
			attrs["atomic"] = "true"
		}
	}
	return attrs
}
