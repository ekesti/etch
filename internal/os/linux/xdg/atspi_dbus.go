//go:build linux && !android && (amd64 || arm64)

package xdg

import (
	"fmt"
	"slices"
	"strconv"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"ekesti.dev/etch/internal/os/driver"
)

// atspiRef matches AT-SPI2 object reference wire signature (so).
type atspiRef struct {
	BusName string
	Path    dbus.ObjectPath
}

// atspiActionDesc matches AT-SPI2 Action.GetActions item (sss).
type atspiActionDesc struct {
	Name        string
	Description string
	KeyBinding  string
}

// atspiRect matches AT-SPI2 Component.GetExtents return struct (iiii).
type atspiRect struct {
	X, Y, W, H int32
}

// atspiRelation matches AT-SPI2 Accessible.GetRelationSet item (u a(so)).
type atspiRelation struct {
	Type    uint32
	Targets []atspiRef
}

const (
	atspiRelationControllerFor uint32 = 1
	atspiRelationDescribedBy   uint32 = 15
	atspiRelationErrorMessage  uint32 = 22
)

func sameNameMethods(names ...string) map[string]string {
	m := make(map[string]string, len(names))
	for _, n := range names {
		m[n] = n
	}
	return m
}

func dbusPropLookup(iface, prop string, props map[string]dbus.Variant) (dbus.Variant, *dbus.Error) {
	v, ok := props[prop]
	if !ok {
		return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("unknown property %s.%s", iface, prop))
	}
	return v, nil
}

func (a *ATSPI) nullRef() atspiRef {
	return atspiRef{BusName: a.busName, Path: "/org/a11y/atspi/null"}
}

func (a *ATSPI) exportRoot(conn *dbus.Conn) error {
	// Export Application root at /org/a11y/atspi/accessible/root.
	rootExports := []struct {
		iface   string
		methods map[string]any
	}{
		{atspiAccessIface, map[string]any{
			"GetRole":              func() (uint32, *dbus.Error) { return atspiRoleApplication, nil },
			"GetRoleName":          func() (string, *dbus.Error) { return "application", nil },
			"GetLocalizedRoleName": func() (string, *dbus.Error) { return "application", nil },
			"GetState":             func() ([]uint32, *dbus.Error) { return []uint32{0, 0}, nil },
			"GetAttributes":        func() (map[string]string, *dbus.Error) { return map[string]string{}, nil },
			"GetIndexInParent":     func() (int32, *dbus.Error) { return -1, nil },
			"GetChildAtIndex":      a.rootGetChildAtIndex,
			"GetChildren":          a.rootGetChildren,
			"GetInterfaces":        func() ([]string, *dbus.Error) { return []string{atspiAccessIface, atspiAppIface}, nil },
		}},
		{dbusPropsIface, map[string]any{
			"Get": func(iface, prop string) (dbus.Variant, *dbus.Error) {
				return dbusPropLookup(iface, prop, a.rootProps(iface))
			},
			"GetAll": func(iface string) (map[string]dbus.Variant, *dbus.Error) { return a.rootProps(iface), nil },
		}},
	}
	for _, exp := range rootExports {
		if err := conn.ExportMethodTable(exp.methods, atspiAppRootPath, exp.iface); err != nil {
			return err
		}
	}

	// Export dynamic subtree handler for all windows and nodes under atspiPrefix.
	node := &atspiSubtree{a: a}
	subtreeExports := []struct {
		iface   string
		methods map[string]string
	}{
		{atspiAccessIface, sameNameMethods(
			"GetRole", "GetRoleName", "GetLocalizedRoleName",
			"GetState", "GetAttributes", "GetRelationSet", "GetIndexInParent",
			"GetChildAtIndex", "GetChildren", "GetInterfaces",
		)},
		{dbusPropsIface, map[string]string{
			"PropGet": "Get", "PropGetAll": "GetAll", "PropSet": "Set",
		}},
		{atspiCompIface, sameNameMethods(
			"GetExtents", "GetPosition", "GetSize", "GetAccessibleAtPoint", "GrabFocus", "ScrollTo",
		)},
		{atspiActionIface, map[string]string{
			"DoAction":             "DoAction",
			"GetActionName":        "GetName",
			"GetActionDescription": "GetDescription",
			"GetKeyBinding":        "GetKeyBinding",
			"GetActions":           "GetActions",
		}},
		{atspiTextIface, sameNameMethods(
			"GetText", "GetStringAtOffset", "GetTextAtOffset", "GetCharacterAtOffset",
			"GetCharacterCount", "GetCaretOffset", "SetCaretOffset",
			"GetNSelections", "GetSelection", "SetSelection",
			"GetCharacterExtents", "GetRangeExtents",
		)},
		{atspiEditTextIface, sameNameMethods(
			"SetTextContents", "InsertText", "DeleteText",
		)},
	}
	for _, exp := range subtreeExports {
		if err := conn.ExportSubtreeWithMap(node, exp.methods, dbus.ObjectPath(atspiPrefix), exp.iface); err != nil {
			return err
		}
	}
	return nil
}

func (a *ATSPI) rootGetChildAtIndex(idx int32) (atspiRef, *dbus.Error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if idx < 0 || int(idx) >= len(a.winOrder) {
		return a.nullRef(), nil
	}
	return atspiRef{BusName: a.busName, Path: a.windowPath(a.winOrder[idx])}, nil
}

func (a *ATSPI) rootGetChildren() ([]atspiRef, *dbus.Error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]atspiRef, len(a.winOrder))
	for i, wid := range a.winOrder {
		out[i] = atspiRef{BusName: a.busName, Path: a.windowPath(wid)}
	}
	return out, nil
}

func (a *ATSPI) rootProps(iface string) map[string]dbus.Variant {
	a.mu.RLock()
	defer a.mu.RUnlock()
	parent := a.registryRef
	if parent.Path == "" {
		parent = atspiRef{BusName: atspiRegistryDest, Path: atspiRegistryRoot}
	}
	props := map[string]dbus.Variant{}
	if iface == "" || iface == atspiAccessIface {
		props["Name"] = dbus.MakeVariant(a.bus.AppName())
		props["Description"] = dbus.MakeVariant("")
		props["Parent"] = dbus.MakeVariant(parent)
		props["ChildCount"] = dbus.MakeVariant(int32(len(a.winOrder)))
	}
	if iface == "" || iface == atspiAppIface {
		props["ToolkitName"] = dbus.MakeVariant("Etch")
		props["Version"] = dbus.MakeVariant("1.0")
		props["AtspiVersion"] = dbus.MakeVariant("2.1")
		props["Id"] = dbus.MakeVariant(int32(0))
	}
	return props
}

// atspiSubtree serves dynamic window/node D-Bus calls under atspiPrefix.
type atspiSubtree struct{ a *ATSPI }

func (s *atspiSubtree) lookupLocked(msg dbus.Message) (*atspiWindow, *driver.AccessNode, uint64, bool) {
	path, _ := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	wid, nid, _, ok := parseATSPIPath(path)
	if !ok {
		return nil, nil, 0, false
	}
	w := s.a.windows[wid]
	if w == nil {
		return nil, nil, 0, false
	}
	if nid == 0 {
		return w, nil, wid, true
	}
	n := w.node(nid)
	if n == nil {
		return nil, nil, 0, false
	}
	return w, n, wid, true
}

func (s *atspiSubtree) GetRole(msg dbus.Message) (uint32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok {
		return atspiRoleInvalid, nil
	}
	if n == nil {
		return atspiRoleFrame, nil
	}
	return atspiRole(n.Role, n.States), nil
}

func (s *atspiSubtree) GetRoleName(msg dbus.Message) (string, *dbus.Error) {
	r, _ := s.GetRole(msg)
	return atspiRoleName(r), nil
}

func (s *atspiSubtree) GetLocalizedRoleName(msg dbus.Message) (string, *dbus.Error) {
	return s.GetRoleName(msg)
}

func (s *atspiSubtree) GetState(msg dbus.Message) ([]uint32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok {
		return []uint32{0, 0}, nil
	}
	if n == nil {
		return atspiFrameStatesBitset(w.focused, w.visible, w.minimized), nil
	}
	focused := w.tree != nil && w.tree.Focus == n.ID
	return atspiStatesBitset(n.Role, n.States, focused, false, n.HasPopup, n.AutoComplete), nil
}

func (s *atspiSubtree) GetAttributes(msg dbus.Message) (map[string]string, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return map[string]string{}, nil
	}
	return atspiNodeAttributes(n), nil
}

func (s *atspiSubtree) GetRelationSet(msg dbus.Message) ([]atspiRelation, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return []atspiRelation{}, nil
	}
	var out []atspiRelation
	addRel := func(relType uint32, ids []uint64) {
		if len(ids) == 0 {
			return
		}
		var refs []atspiRef
		for _, id := range ids {
			if w.node(id) != nil {
				refs = append(refs, atspiRef{BusName: s.a.busName, Path: s.a.nodePath(wid, id)})
			}
		}
		if len(refs) > 0 {
			out = append(out, atspiRelation{Type: relType, Targets: refs})
		}
	}
	addRel(atspiRelationControllerFor, n.Controls)
	addRel(atspiRelationDescribedBy, n.DescribedBy)
	addRel(atspiRelationErrorMessage, n.ErrorMessage)
	return out, nil
}

func (s *atspiSubtree) GetIndexInParent(msg dbus.Message) (int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok {
		return -1, nil
	}
	if n == nil {
		return int32(slices.Index(s.a.winOrder, wid)), nil
	}
	return int32(slices.Index(w.childrenOf[parentIDOf(w.tree, n)], n.ID)), nil
}

func (s *atspiSubtree) GetChildAtIndex(msg dbus.Message, idx int32) (atspiRef, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok || idx < 0 {
		return s.a.nullRef(), nil
	}
	kids := w.childIDs(n)
	if int(idx) >= len(kids) {
		return s.a.nullRef(), nil
	}
	return atspiRef{BusName: s.a.busName, Path: s.a.nodePath(wid, kids[idx])}, nil
}

func (s *atspiSubtree) GetChildren(msg dbus.Message) ([]atspiRef, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok {
		return []atspiRef{}, nil
	}
	kids := w.childIDs(n)
	out := make([]atspiRef, len(kids))
	for i, cid := range kids {
		out[i] = atspiRef{BusName: s.a.busName, Path: s.a.nodePath(wid, cid)}
	}
	return out, nil
}

func (s *atspiSubtree) GetInterfaces(msg dbus.Message) ([]string, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok {
		return []string{}, nil
	}
	ifaces := []string{atspiAccessIface, atspiCompIface}
	if n == nil {
		return ifaces, nil
	}
	if len(atspiNodeActions(n)) > 0 {
		ifaces = append(ifaces, atspiActionIface)
	}
	if n.Role == driver.RoleTextField || n.Role == driver.RoleText {
		ifaces = append(ifaces, atspiTextIface)
		if n.Role == driver.RoleTextField && n.States&driver.AccessReadOnly == 0 && n.States&driver.AccessDisabled == 0 {
			ifaces = append(ifaces, atspiEditTextIface)
		}
	}
	if n.Role.Ranged() {
		ifaces = append(ifaces, atspiValueIface)
	}
	return ifaces, nil
}

func (s *atspiSubtree) PropGet(msg dbus.Message, iface, prop string) (dbus.Variant, *dbus.Error) {
	all, _ := s.PropGetAll(msg, iface)
	return dbusPropLookup(iface, prop, all)
}

func (s *atspiSubtree) PropSet(msg dbus.Message, iface, prop string, val dbus.Variant) *dbus.Error {
	if iface != atspiValueIface || prop != "CurrentValue" {
		return dbus.MakeFailedError(fmt.Errorf("property %s.%s is read-only", iface, prop))
	}
	f, ok := toFloat64(val)
	if !ok {
		return dbus.MakeFailedError(fmt.Errorf("property %s.%s is read-only", iface, prop))
	}

	s.a.mu.RLock()
	w, n, _, found := s.lookupLocked(msg)
	var (
		fn      func(driver.SurfaceEvent)
		id      uint64
		now     float64
		actions driver.AccessActions
	)
	if found && n != nil {
		fn, id, now, actions = w.onAction, n.ID, n.Now, n.Actions
	}
	s.a.mu.RUnlock()

	if found && n != nil {
		switch {
		case actions&driver.ActionSetValue != 0:
			s.a.dispatchAction(fn, id, driver.AccessSetValue, strconv.FormatFloat(f, 'f', -1, 64))
			return nil
		case f > now && actions&driver.ActionIncrement != 0:
			s.a.dispatchAction(fn, id, driver.AccessIncrement, "")
			return nil
		case f < now && actions&driver.ActionDecrement != 0:
			s.a.dispatchAction(fn, id, driver.AccessDecrement, "")
			return nil
		}
	}
	return dbus.MakeFailedError(fmt.Errorf("property %s.%s is read-only", iface, prop))
}

func (s *atspiSubtree) PropGetAll(msg dbus.Message, iface string) (map[string]dbus.Variant, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok {
		return map[string]dbus.Variant{}, nil
	}
	if n == nil {
		if iface != "" && iface != atspiAccessIface {
			return map[string]dbus.Variant{}, nil
		}
		return map[string]dbus.Variant{
			"Name":         dbus.MakeVariant(w.title),
			"Description":  dbus.MakeVariant(""),
			"Parent":       dbus.MakeVariant(atspiRef{BusName: s.a.busName, Path: atspiAppRootPath}),
			"ChildCount":   dbus.MakeVariant(int32(len(w.childIDs(nil)))),
			"AccessibleId": dbus.MakeVariant(fmt.Sprintf("window-%d", wid)),
		}, nil
	}

	parentPath := s.a.windowPath(wid)
	if pid := parentIDOf(w.tree, n); pid != 0 {
		if _, ok := w.byID[pid]; ok {
			parentPath = s.a.nodePath(wid, pid)
		}
	}
	props := map[string]dbus.Variant{}
	if iface == "" || iface == atspiAccessIface {
		props["Name"] = dbus.MakeVariant(n.Label)
		props["Description"] = dbus.MakeVariant(n.Description)
		props["Parent"] = dbus.MakeVariant(atspiRef{BusName: s.a.busName, Path: parentPath})
		props["ChildCount"] = dbus.MakeVariant(int32(len(w.childIDs(n))))
		props["AccessibleId"] = dbus.MakeVariant(n.TestID)
	}
	if iface == "" || iface == atspiActionIface {
		props["NActions"] = dbus.MakeVariant(int32(len(atspiNodeActions(n))))
	}
	if iface == "" || iface == atspiTextIface {
		props["CharacterCount"] = dbus.MakeVariant(int32(utf8.RuneCountInString(n.Value)))
		props["CaretOffset"] = dbus.MakeVariant(int32(n.SelEnd))
	}
	if iface == "" || iface == atspiValueIface {
		props["CurrentValue"] = dbus.MakeVariant(n.Now)
		props["MinimumValue"] = dbus.MakeVariant(n.Min)
		props["MaximumValue"] = dbus.MakeVariant(n.Max)
		props["MinimumIncrement"] = dbus.MakeVariant(n.Step)
	}
	return props, nil
}

func (s *atspiSubtree) GetExtents(msg dbus.Message, coordType uint32) (atspiRect, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok {
		return atspiRect{}, nil
	}
	if n == nil {
		return atspiRect{X: 0, Y: 0, W: int32(w.width), H: int32(w.height)}, nil
	}
	return atspiRect{X: int32(n.Bounds.X), Y: int32(n.Bounds.Y), W: int32(n.Bounds.W), H: int32(n.Bounds.H)}, nil
}

func (s *atspiSubtree) GetPosition(msg dbus.Message, coordType uint32) (int32, int32, *dbus.Error) {
	ext, _ := s.GetExtents(msg, coordType)
	return ext.X, ext.Y, nil
}

func (s *atspiSubtree) GetSize(msg dbus.Message) (int32, int32, *dbus.Error) {
	ext, _ := s.GetExtents(msg, 0)
	return ext.W, ext.H, nil
}

func (s *atspiSubtree) GetAccessibleAtPoint(msg dbus.Message, x, y int32, coordType uint32) (atspiRef, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	w, n, wid, ok := s.lookupLocked(msg)
	if !ok {
		return s.a.nullRef(), nil
	}
	var rootKids []uint64
	if n == nil {
		rootKids = w.childIDs(nil)
	} else {
		rootKids = w.childIDs(n)
	}
	fx, fy := float64(x), float64(y)
	var hit func(ids []uint64) uint64
	hit = func(ids []uint64) uint64 {
		for i := len(ids) - 1; i >= 0; i-- {
			cn := w.node(ids[i])
			if cn == nil || cn.States&driver.AccessOffscreen != 0 {
				continue
			}
			if fx >= cn.Bounds.X && fx <= cn.Bounds.X+cn.Bounds.W &&
				fy >= cn.Bounds.Y && fy <= cn.Bounds.Y+cn.Bounds.H {
				if sub := hit(w.childIDs(cn)); sub != 0 {
					return sub
				}
				return cn.ID
			}
		}
		return 0
	}
	if match := hit(rootKids); match != 0 {
		return atspiRef{BusName: s.a.busName, Path: s.a.nodePath(wid, match)}, nil
	}
	return s.a.nullRef(), nil
}

func (s *atspiSubtree) dispatchNodeAction(msg dbus.Message, act driver.AccessActionKind) bool {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	var (
		fn func(driver.SurfaceEvent)
		id uint64
	)
	if ok && n != nil {
		fn, id = w.onAction, n.ID
	}
	s.a.mu.RUnlock()
	return s.a.dispatchAction(fn, id, act, "")
}

func (s *atspiSubtree) GrabFocus(msg dbus.Message) (bool, *dbus.Error) {
	return s.dispatchNodeAction(msg, driver.AccessFocus), nil
}

func (s *atspiSubtree) ScrollTo(msg dbus.Message, scrollType uint32) (bool, *dbus.Error) {
	return s.dispatchNodeAction(msg, driver.AccessScrollIntoView), nil
}

type atspiActionEntry struct {
	name string
	kind driver.AccessActionKind
}

func atspiNodeActions(n *driver.AccessNode) []atspiActionEntry {
	if n == nil {
		return nil
	}
	var out [4]atspiActionEntry
	nOut := 0
	add := func(name string, kind driver.AccessActionKind) {
		if nOut < len(out) {
			out[nOut] = atspiActionEntry{name: name, kind: kind}
			nOut++
		}
	}
	if n.Actions&driver.ActionPress != 0 {
		add("click", driver.AccessPress)
	}
	if n.Actions&driver.ActionExpand != 0 {
		add("expand", driver.AccessExpand)
	}
	if n.Actions&driver.ActionCollapse != 0 {
		add("collapse", driver.AccessCollapse)
	}
	if n.Actions&driver.ActionShowMenu != 0 {
		add("show-menu", driver.AccessShowMenu)
	}
	if nOut == 0 && n.Actions == 0 && n.States&driver.AccessDisabled == 0 {
		switch n.Role {
		case driver.RoleButton, driver.RoleCheckBox, driver.RoleRadio, driver.RoleSwitch,
			driver.RoleLink, driver.RoleMenuItem, driver.RoleMenuItemCheckBox, driver.RoleMenuItemRadio, driver.RoleTab:
			add("click", driver.AccessPress)
		}
	}
	return slices.Clone(out[:nOut])
}

func (s *atspiSubtree) DoAction(msg dbus.Message, index int32) (bool, *dbus.Error) {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		s.a.mu.RUnlock()
		return false, nil
	}
	acts := atspiNodeActions(n)
	if index < 0 || int(index) >= len(acts) {
		s.a.mu.RUnlock()
		return false, nil
	}
	fn, id, kind := w.onAction, n.ID, acts[index].kind
	s.a.mu.RUnlock()
	return s.a.dispatchAction(fn, id, kind, ""), nil
}

func (s *atspiSubtree) GetActionName(msg dbus.Message, index int32) (string, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || index < 0 {
		return "", nil
	}
	acts := atspiNodeActions(n)
	if int(index) >= len(acts) {
		return "", nil
	}
	return acts[index].name, nil
}

func (*atspiSubtree) GetActionDescription(msg dbus.Message, index int32) (string, *dbus.Error) {
	return "", nil
}

func (s *atspiSubtree) GetKeyBinding(msg dbus.Message, index int32) (string, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if ok && n != nil && index == 0 {
		return n.KeyShortcuts, nil
	}
	return "", nil
}

func (s *atspiSubtree) GetActions(msg dbus.Message) ([]atspiActionDesc, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return []atspiActionDesc{}, nil
	}
	acts := atspiNodeActions(n)
	out := make([]atspiActionDesc, len(acts))
	for i, a := range acts {
		kb := ""
		if i == 0 {
			kb = n.KeyShortcuts
		}
		out[i] = atspiActionDesc{Name: a.name, KeyBinding: kb}
	}
	return out, nil
}

func (s *atspiSubtree) GetText(msg dbus.Message, start, end int32) (string, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return "", nil
	}
	runes := []rune(n.Value)
	if start < 0 {
		start = 0
	}
	if end < 0 || int(end) > len(runes) {
		end = int32(len(runes))
	}
	if start >= end || int(start) >= len(runes) {
		return "", nil
	}
	return string(runes[start:end]), nil
}

// AT-SPI2 Text granularity constants (AtspiTextGranularity).
const (
	atspiGranularityChar      uint32 = 0
	atspiGranularityWord      uint32 = 1
	atspiGranularitySentence  uint32 = 2
	atspiGranularityLine      uint32 = 3
	atspiGranularityParagraph uint32 = 4
)

// AT-SPI2 legacy boundary constants (AtspiTextBoundaryType).
const (
	atspiBoundaryChar          uint32 = 0
	atspiBoundaryWordStart     uint32 = 1
	atspiBoundaryWordEnd       uint32 = 2
	atspiBoundarySentenceStart uint32 = 3
	atspiBoundarySentenceEnd   uint32 = 4
	atspiBoundaryLineStart     uint32 = 5
	atspiBoundaryLineEnd       uint32 = 6
)

func atspiWordClass(r rune) uint8 {
	switch {
	case unicode.IsSpace(r):
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	default:
		return 2
	}
}

func atspiIsSentenceEnd(r rune) bool {
	return r == '.' || r == '!' || r == '?'
}

func atspiStringAtOffset(text string, offset int, granularity uint32) (string, int32, int32) {
	runes := []rune(text)
	n := len(runes)
	if n == 0 || offset < 0 || offset >= n {
		return "", 0, 0
	}
	switch granularity {
	case atspiGranularityChar:
		return string(runes[offset : offset+1]), int32(offset), int32(offset + 1)
	case atspiGranularityWord:
		cls := atspiWordClass(runes[offset])
		start, end := offset, offset+1
		for start > 0 && atspiWordClass(runes[start-1]) == cls {
			start--
		}
		for end < n && atspiWordClass(runes[end]) == cls {
			end++
		}
		return string(runes[start:end]), int32(start), int32(end)
	case atspiGranularitySentence:
		start := offset
		for start > 0 {
			if runes[start-1] == '\n' {
				break
			}
			// Sentence starts after sentence-ending punctuation followed by whitespace.
			if start >= 2 && unicode.IsSpace(runes[start-1]) && atspiIsSentenceEnd(runes[start-2]) && !unicode.IsSpace(runes[start]) {
				break
			}
			start--
		}
		end := offset
		for end < n {
			if runes[end] == '\n' {
				if end == offset {
					end++
				}
				break
			}
			if atspiIsSentenceEnd(runes[end]) {
				end++
				for end < n && atspiIsSentenceEnd(runes[end]) {
					end++
				}
				break
			}
			end++
		}
		if end <= start {
			end = min(start+1, n)
		}
		return string(runes[start:end]), int32(start), int32(end)
	case atspiGranularityLine, atspiGranularityParagraph:
		start := offset
		for start > 0 && runes[start-1] != '\n' {
			start--
		}
		end := offset
		for end < n && runes[end] != '\n' {
			end++
		}
		if end < n && runes[end] == '\n' {
			end++
		}
		return string(runes[start:end]), int32(start), int32(end)
	default:
		return string(runes[offset : offset+1]), int32(offset), int32(offset + 1)
	}
}

func (s *atspiSubtree) GetStringAtOffset(msg dbus.Message, offset int32, granularity uint32) (string, int32, int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return "", 0, 0, nil
	}
	str, start, end := atspiStringAtOffset(n.Value, int(offset), granularity)
	return str, start, end, nil
}

func (s *atspiSubtree) GetTextAtOffset(msg dbus.Message, offset int32, boundaryType uint32) (string, int32, int32, *dbus.Error) {
	var gran uint32
	switch boundaryType {
	case atspiBoundaryChar:
		gran = atspiGranularityChar
	case atspiBoundaryWordStart, atspiBoundaryWordEnd:
		gran = atspiGranularityWord
	case atspiBoundarySentenceStart, atspiBoundarySentenceEnd:
		gran = atspiGranularitySentence
	case atspiBoundaryLineStart, atspiBoundaryLineEnd:
		gran = atspiGranularityLine
	default:
		gran = atspiGranularityChar
	}
	return s.GetStringAtOffset(msg, offset, gran)
}

func (s *atspiSubtree) GetCharacterAtOffset(msg dbus.Message, offset int32) (int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || offset < 0 {
		return 0, nil
	}
	runes := []rune(n.Value)
	if int(offset) >= len(runes) {
		return 0, nil
	}
	return int32(runes[offset]), nil
}

func (s *atspiSubtree) GetCharacterCount(msg dbus.Message) (int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return 0, nil
	}
	return int32(utf8.RuneCountInString(n.Value)), nil
}

func (s *atspiSubtree) GetCaretOffset(msg dbus.Message) (int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return 0, nil
	}
	return int32(n.SelEnd), nil
}

func (s *atspiSubtree) SetCaretOffset(msg dbus.Message, off int32) (bool, *dbus.Error) {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	var (
		fn func(driver.SurfaceEvent)
		id uint64
	)
	if ok && n != nil {
		fn, id = w.onAction, n.ID
	}
	s.a.mu.RUnlock()
	pos := max(int(off), 0)
	return s.a.dispatchSelectText(fn, id, pos, pos), nil
}

func (s *atspiSubtree) GetNSelections(msg dbus.Message) (int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if ok && n != nil && n.SelStart != n.SelEnd {
		return 1, nil
	}
	return 0, nil
}

func (s *atspiSubtree) GetSelection(msg dbus.Message, selNum int32) (int32, int32, *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || selNum != 0 || n.SelStart == n.SelEnd {
		return 0, 0, nil
	}
	a, e := min(n.SelStart, n.SelEnd), max(n.SelStart, n.SelEnd)
	return int32(a), int32(e), nil
}

func (s *atspiSubtree) SetSelection(msg dbus.Message, selNum, startOff, endOff int32) (bool, *dbus.Error) {
	if selNum != 0 {
		return false, nil
	}
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	var (
		fn func(driver.SurfaceEvent)
		id uint64
	)
	if ok && n != nil {
		fn, id = w.onAction, n.ID
	}
	s.a.mu.RUnlock()
	return s.a.dispatchSelectText(fn, id, max(int(startOff), 0), max(int(endOff), 0)), nil
}

func runeSpanToUTF16(s string, startRune, endRune int) (u, count int) {
	if startRune < 0 {
		startRune = 0
	}
	if endRune < startRune {
		endRune = startRune
	}
	idx, u16 := 0, 0
	startSet := false
	for _, r := range s {
		if !startSet && idx >= startRune {
			u = u16
			startSet = true
		}
		if idx >= endRune {
			return u, u16 - u
		}
		u16 += utf16.RuneLen(r)
		idx++
	}
	if !startSet {
		u = u16
	}
	return u, max(u16-u, 0)
}

func atspiRangeRectLocked(n *driver.AccessNode, startOff, endOff int) atspiRect {
	if n == nil {
		return atspiRect{}
	}
	u, count := runeSpanToUTF16(n.Value, startOff, endOff)
	b := driver.RangeBounds(n, u, count)
	return atspiRect{
		X: int32(b.X),
		Y: int32(b.Y),
		W: max(int32(b.W), 1),
		H: max(int32(b.H), 1),
	}
}

func (s *atspiSubtree) GetCharacterExtents(msg dbus.Message, offset int32, coordType uint32) (x, y, w, h int32, err *dbus.Error) {
	return s.GetRangeExtents(msg, offset, offset+1, coordType)
}

func (s *atspiSubtree) GetRangeExtents(msg dbus.Message, startOff, endOff int32, coordType uint32) (x, y, w, h int32, err *dbus.Error) {
	s.a.mu.RLock()
	defer s.a.mu.RUnlock()
	_, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil {
		return 0, 0, 0, 0, nil
	}
	r := atspiRangeRectLocked(n, int(startOff), int(endOff))
	return r.X, r.Y, r.W, r.H, nil
}

func (s *atspiSubtree) SetTextContents(msg dbus.Message, contents string) (bool, *dbus.Error) {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || n.States&driver.AccessReadOnly != 0 || n.States&driver.AccessDisabled != 0 {
		s.a.mu.RUnlock()
		return false, nil
	}
	fn, id := w.onAction, n.ID
	s.a.mu.RUnlock()
	return s.a.dispatchAction(fn, id, driver.AccessSetValue, contents), nil
}

func (s *atspiSubtree) InsertText(msg dbus.Message, pos int32, text string, length int32) (bool, *dbus.Error) {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || n.States&driver.AccessReadOnly != 0 || n.States&driver.AccessDisabled != 0 {
		s.a.mu.RUnlock()
		return false, nil
	}
	fn, id := w.onAction, n.ID
	s.a.mu.RUnlock()
	if length >= 0 {
		if rs := []rune(text); int(length) < len(rs) {
			text = string(rs[:length])
		}
	}
	p := max(int(pos), 0)
	return s.a.dispatchEvents(fn,
		driver.SurfaceEvent{Kind: driver.AccessAction, ID: id, Action: driver.AccessSelectText, From: p, To: p},
		driver.SurfaceEvent{Kind: driver.AccessAction, ID: id, Action: driver.AccessInsertText, Text: text},
	), nil
}

func (s *atspiSubtree) DeleteText(msg dbus.Message, startOff, endOff int32) (bool, *dbus.Error) {
	s.a.mu.RLock()
	w, n, _, ok := s.lookupLocked(msg)
	if !ok || n == nil || n.States&driver.AccessReadOnly != 0 || n.States&driver.AccessDisabled != 0 {
		s.a.mu.RUnlock()
		return false, nil
	}
	fn, id := w.onAction, n.ID
	s.a.mu.RUnlock()
	a, e := max(int(startOff), 0), max(int(endOff), 0)
	if e <= a {
		return false, nil
	}
	return s.a.dispatchEvents(fn,
		driver.SurfaceEvent{Kind: driver.AccessAction, ID: id, Action: driver.AccessSelectText, From: a, To: e},
		driver.SurfaceEvent{Kind: driver.AccessAction, ID: id, Action: driver.AccessInsertText, Text: ""},
	), nil
}
