package edit

import (
	"runtime"
	"slices"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/kit/overlay"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/clipboard"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/sys/menu"
	"ekesti.dev/etch/sys/transfer"
	"ekesti.dev/etch/ui"
)

const caretBlinkInterval = 530 * time.Millisecond

// TextInputRenderState supplies live editing, geometry, and focus state to a
// custom TextInput Render callback.
type TextInputRenderState struct {
	Handle         ui.Node
	Text           string
	DisplayText    string
	Placeholder    string
	Empty          bool
	Focused        bool
	CaretVisible   bool
	CaretOpacity   ui.Channel
	Selection      input.TextRange
	RuneSelection  [2]int
	CaretRect      geom.RectF
	ScrollX        float32
	SelectionRects []geom.RectF
	MarkedRange    input.TextRange
	MarkedRects    []geom.RectF
	HasMarked      bool
	Disabled       bool
	ReadOnly       bool
	Invalid        bool
	Buffer         *TextBuffer
	OnTextLayout   func(bounds geom.RectF)
}

// TextInputOpts configures a pure headless single-line edit.TextInput.
type TextInputOpts struct {
	Buffer           *TextBuffer
	Purpose          input.TextInputPurpose
	Dir              ui.Dir
	Placeholder      string
	Style            text.Style
	TextColor        ui.Color
	PlaceholderColor ui.Color
	CaretColor       ui.Color
	SelectionColor   ui.Color
	Disabled         bool
	ReadOnly         bool
	Invalid          bool
	MaxLength        int
	Password         bool
	MaskChar         rune
	Filter           func(string) string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	OnChange         func(string)
	OnSubmit         func(string)
	OnCancel         func()
	OnFocus          func(visible bool)
	OnBlur           func()
	OnKeyDown        func(*ui.InputEvent)
	OnTextInput      func(*ui.InputEvent)
	ReadClipboard    func() string
	WriteClipboard   func(string)
	Render           func(c *ui.Ctx, st TextInputRenderState)
	// RenderText customizes only the text node (for example, ui.RichText query
	// highlighting or overriding st.Handle.Access for RoleComboBox) while
	// keeping built-in selection rectangles, IME marked underlines,
	// TranslateX(-ScrollX), caret opacity binding, and OnTextLayout.
	// Return a non-zero ui.Node to replace the default ui.Text node, or return
	// a zero ui.Node{} to keep the default ui.Text node. Ignored when Render is set.
	RenderText func(c *ui.Ctx, st TextInputRenderState) ui.Node
	// RenderContextMenu replaces the built-in edit context menu (including the
	// native popup menu on macOS). It runs on every build of the menu scope,
	// open or closed; see TextContextMenuParts.MenuOpts.
	RenderContextMenu func(c *ui.Ctx, p TextContextMenuParts)
}

// TextContextMenuParts supplies a custom TextInput/TextArea context-menu
// renderer with the menu's open state, anchor, and edit items wired to the
// field.
type TextContextMenuParts struct {
	Open         *ui.State[bool]
	IsOpen       bool
	X, Y         float32
	Target       *ui.Ref
	TargetBounds geom.RectF
	// Items holds the Cut/Copy/Paste/Select All entries; nil while closed.
	Items      []overlay.MenuItem
	CanCommand func(cmd string) bool
	RunCommand func(cmd string)
}

// MenuOpts returns overlay.PopupContextMenuOpts pre-filled with the menu's
// state, anchor, and items. Set RenderItem / RenderContainer (and optionally
// OnNativeOpen for native popup menus) on the result and pass it to
// overlay.PopupContextMenu.
func (p TextContextMenuParts) MenuOpts() overlay.PopupContextMenuOpts {
	return overlay.PopupContextMenuOpts{
		ContextMenuOpts: overlay.ContextMenuOpts{
			Open:   p.Open,
			ZOrder: 30000,
			Label:  "Edit context menu",
		},
		X:            p.X,
		Y:            p.Y,
		Target:       p.Target,
		TargetBounds: p.TargetBounds,
		Items:        p.Items,
	}
}

// macKeys selects the Mac editing conventions: Command (ModSuper) for
// shortcuts and, with the arrows, line/document ends; Option (ModAlt) for word
// moves; Control for the Emacs keys. Elsewhere Control is both the shortcut
// and the word modifier.
const macKeys = runtime.GOOS == "darwin" || runtime.GOOS == "ios"

// editMods classifies an event's modifiers under one platform's conventions.
type editMods struct {
	primary bool // Cmd on Mac, Ctrl elsewhere: clipboard, undo, select all, doc ends
	word    bool // Option on Mac, Ctrl elsewhere: word moves/deletes
	line    bool // Cmd on Mac only: arrows/backspace to line ends
	emacs   bool // bare Ctrl on Mac only: Emacs bindings
	shift   bool
	multi   bool // 2+ non-shift modifiers held (global chord; do not hijack)
}

func editModsOf(mac bool, m input.Modifiers) editMods {
	em := editMods{shift: m&input.ModShift != 0}
	nonShift := m & (input.ModCtrl | input.ModAlt | input.ModSuper)
	if nonShift&(nonShift-1) != 0 {
		em.multi = true
		return em
	}
	if mac {
		super := nonShift == input.ModSuper
		em.primary = super
		em.line = super
		em.word = nonShift == input.ModAlt
		em.emacs = nonShift == input.ModCtrl
		return em
	}
	ctrl := nonShift == input.ModCtrl
	em.primary = ctrl
	em.word = ctrl
	return em
}

// handleEmacsKey applies the Mac Control-key text bindings (A/E line ends,
// B/F/P/N moves, D/H deletes, K kill to line end).
func handleEmacsKey(key input.Key, shift bool, buf *TextBuffer, readOnly, multiline bool) bool {
	switch key {
	case input.KeyA:
		buf.MoveHome(shift)
	case input.KeyE:
		buf.MoveEnd(shift)
	case input.KeyB:
		buf.MoveLeft(shift)
	case input.KeyF:
		buf.MoveRight(shift)
	case input.KeyP:
		if multiline {
			buf.MoveUp(shift)
		} else {
			buf.MoveHome(shift)
		}
	case input.KeyN:
		if multiline {
			buf.MoveDown(shift)
		} else {
			buf.MoveEnd(shift)
		}
	case input.KeyD:
		if !readOnly {
			buf.DeleteForward()
		}
	case input.KeyH:
		if !readOnly {
			buf.Backspace()
		}
	case input.KeyK:
		if !readOnly {
			if !buf.HasSelection() {
				buf.MoveEnd(true)
			}
			if buf.HasSelection() {
				buf.ReplaceText(nil, "")
			} else {
				buf.DeleteForward()
			}
		}
	default:
		return false
	}
	return true
}

// bufOwnership records which TextBuffer config fields a TextInput/TextArea
// wrote into an externally supplied buffer, with the buffer's prior values, so
// unset opts never clobber caller configuration and fields the opts stop
// setting are restored.
type bufOwnership struct {
	buf                                         *TextBuffer
	readOnly, maxLength, mask, filter, onChange bool
	prevReadOnly                                bool
	prevMaxLength                               int
	prevMask                                    rune
	prevFilter                                  func(string) string
	prevOnChange                                func(string)
}

func ownBufField[T any](field *T, val T, set bool, owned *bool, prev *T) {
	if set {
		if !*owned {
			*prev, *owned = *field, true
		}
		*field = val
		return
	}
	if *owned {
		*field, *owned = *prev, false
	}
}

// applyBufferConfig writes opts-derived config into fc.buf. An internal buffer
// mirrors opts exactly; an external one only takes the fields opts set.
func (fc *textFieldCtrl) applyBufferConfig(external, readOnly bool, maxLen int, mask rune, setMask bool, filter func(string) string, onChange func(string)) {
	b := fc.buf
	if !external {
		b.ReadOnly, b.MaxLength, b.Filter, b.OnChange = readOnly, maxLen, filter, onChange
		if setMask {
			b.MaskChar = mask
		}
		return
	}
	ow := &fc.owned
	if ow.buf != b {
		*ow = bufOwnership{buf: b}
	}
	ownBufField(&b.ReadOnly, true, readOnly, &ow.readOnly, &ow.prevReadOnly)
	ownBufField(&b.MaxLength, maxLen, maxLen > 0, &ow.maxLength, &ow.prevMaxLength)
	if setMask {
		ownBufField(&b.MaskChar, mask, mask != 0, &ow.mask, &ow.prevMask)
	}
	ownBufField(&b.Filter, filter, filter != nil, &ow.filter, &ow.prevFilter)
	ownBufField(&b.OnChange, onChange, onChange != nil, &ow.onChange, &ow.prevOnChange)
}

type dragSelectMode uint8

const (
	dragSelectNone dragSelectMode = iota
	dragSelectChar
	dragSelectWord
	dragSelectLine
)

type textFieldCtrl struct {
	buf            *TextBuffer
	internalBuf    *TextBuffer
	rev            *ui.State[uint64]
	fieldRef       ui.Ref
	blinkResetSeq  uint64
	lastBlinkRev   uint64
	ctxMenuOpen    ui.State[bool]
	ctxMenuPos        [2]float32
	rootBounds        geom.RectF
	hasRootBounds     bool
	textBounds        geom.RectF
	hasTextBounds     bool
	accessOn          bool
	dragActive        bool
	dragMode          dragSelectMode
	dragAnchorOrig    input.TextRange
	lastWrapW         float32
	lastTextScale     float32
	lastNoWrap        bool
	lastRTL           bool
	lastParentRTL     bool
	lastMask          rune
	lastStyle         text.Style
	shapeInit         bool
	lastScrollRev     uint64
	scrollRevInit     bool
	forceEpoch        uint64
	onLayoutChange    func()
	owned             bufOwnership
}

func (fc *textFieldCtrl) liveRootOrigin() (float64, float64, bool) {
	if b, ok := fc.fieldRef.Bounds(); ok {
		return b.X, b.Y, true
	}
	if fc.hasRootBounds {
		return fc.rootBounds.X, fc.rootBounds.Y, true
	}
	return 0, 0, false
}

type textFieldOptsKey struct {
	valueState       *ui.State[string]
	bufPtr           *TextBuffer
	dir              ui.Dir
	isRTL            bool
	purpose          input.TextInputPurpose
	placeholder      string
	style            text.Style
	textColor        ui.Color
	placeholderColor ui.Color
	caretColor       ui.Color
	selectionColor   ui.Color
	disabled         bool
	readOnly         bool
	invalid          bool
	noWrap           bool
	maxLength        int
	maskChar         rune
	hasRender        bool
	hasRenderText    bool
	textScale        float32
	accessOn         bool
	forceEpoch       uint64
}

func initTextFieldCtrl(fc *textFieldCtrl, initial string) {
	buf := NewTextBuffer(initial)
	fc.internalBuf = buf
	fc.buf = buf
	fc.rev = &buf.rev
}

func (fc *textFieldCtrl) resetCaretBlink(bump bool) {
	fc.blinkResetSeq++
	if bump && fc.rev != nil {
		fc.rev.Set(fc.rev.Peek() + 1)
	}
}

func (fc *textFieldCtrl) caretBlinkChannel(c *ui.Ctx, focused, disabled bool) (bool, ui.Channel) {
	curRev := uint64(0)
	if fc.rev != nil {
		curRev = fc.rev.Peek()
	}
	if curRev != fc.lastBlinkRev {
		fc.lastBlinkRev = curRev
		fc.blinkResetSeq++
	}
	visible := focused && !disabled
	if !visible {
		return false, ui.ConstChannel(0)
	}
	reduceMotion := c != nil && c.Env().Preferences.ReduceMotion
	blinkActive := !fc.buf.HasSelection() && !fc.dragActive && !reduceMotion
	ch := ui.Tween(c, blinkActive, 1, 0, motion.TweenSpec{
		Duration:  2 * caretBlinkInterval,
		Repeat:    -1,
		CurveKind: motion.CurveStep,
	}, fc.blinkResetSeq)
	return true, ch
}

func (fc *textFieldCtrl) updateOrigin() {
	if fc.hasRootBounds && fc.hasTextBounds {
		ox := float32(fc.textBounds.X - fc.rootBounds.X)
		oy := float32(fc.textBounds.Y - fc.rootBounds.Y)
		fc.buf.SetOrigin(ox, oy)
	}
}

func (fc *textFieldCtrl) overlayTextOrigin(rect geom.RectF) (float64, float64) {
	if fc.hasTextBounds {
		return fc.textBounds.X, fc.textBounds.Y
	}
	return rect.X, rect.Y
}

func (fc *textFieldCtrl) viewportWidth() float32 {
	if cb, ok := fc.fieldRef.ContentBounds(); ok {
		return float32(cb.W)
	}
	if !fc.hasRootBounds {
		return 0
	}
	ox := float32(0)
	if fc.hasTextBounds {
		ox = max(float32(fc.textBounds.X-fc.rootBounds.X), 0)
	}
	return max(float32(fc.rootBounds.W)-ox*2, 0)
}

func (fc *textFieldCtrl) viewportHeight() float32 {
	if cb, ok := fc.fieldRef.ContentBounds(); ok {
		return float32(cb.H)
	}
	if !fc.hasRootBounds {
		return 0
	}
	oy := float32(0)
	if fc.hasTextBounds {
		oy = max(float32(fc.textBounds.Y-fc.rootBounds.Y), 0)
	}
	return max(float32(fc.rootBounds.H)-oy*2, 0)
}

func (fc *textFieldCtrl) ensureSingleLineCaretVisible() {
	vpW := fc.viewportWidth()
	if vpW <= 0 {
		fc.buf.scrollX = 0
		return
	}
	lay := fc.buf.usableLayout()
	if lay == nil || lay.Width <= vpW {
		fc.buf.scrollX = 0
		return
	}
	rCaret := fc.buf.UTF16ToRune(fc.buf.caret)
	cx, _, _ := lay.CaretAt(text.CaretPosition{Index: rCaret, Affinity: fc.buf.affinity})
	sx := fc.buf.scrollX
	if cx < sx {
		sx = max(cx-8, 0)
	} else if cx+2 > sx+vpW {
		sx = cx + 2 - vpW
	}
	maxSX := max(lay.Width-vpW+2, 0)
	fc.buf.scrollX = min(max(sx, 0), maxSX)
}

func (fc *textFieldCtrl) handlePointerDown(ev *ui.InputEvent, disabled, multiline bool, syncIME func()) {
	if disabled || ev.Button != 0 {
		return
	}
	fc.resetCaretBlink(true)
	lx := ev.LocalX - fc.buf.originX
	ly := ev.LocalY - fc.buf.originY
	switch {
	case ev.Clicks >= 3:
		idx := fc.buf.IndexForLocalPoint(lx, ly)
		if multiline {
			fc.buf.SelectLineAt(idx)
			fc.dragMode = dragSelectLine
		} else {
			fc.buf.SelectAll()
			fc.dragMode = dragSelectLine
		}
		fc.dragAnchorOrig = fc.buf.Selection().Range
		fc.dragActive = true
		ev.SetCapture()
	case ev.Clicks == 2:
		idx := fc.buf.IndexForLocalPoint(lx, ly)
		fc.buf.SelectWordAt(idx)
		fc.dragMode = dragSelectWord
		fc.dragAnchorOrig = fc.buf.Selection().Range
		fc.dragActive = true
		ev.SetCapture()
	default:
		idx, aff := fc.buf.positionForLocalPoint(lx, ly)
		if ev.Mods&input.ModShift != 0 {
			fc.buf.extendSelectionTo(idx, aff)
		} else {
			fc.buf.SetSelectionWithAffinity(idx, idx, aff)
		}
		fc.dragMode = dragSelectChar
		fc.dragActive = true
		ev.SetCapture()
	}
	if !multiline {
		fc.ensureSingleLineCaretVisible()
	}
	syncIME()
}

func (fc *textFieldCtrl) handlePointerMove(ev *ui.InputEvent, disabled, multiline bool, syncIME func()) {
	if disabled || !fc.dragActive {
		return
	}
	lx := ev.LocalX - fc.buf.originX
	ly := ev.LocalY - fc.buf.originY
	idx, aff := fc.buf.positionForLocalPoint(lx, ly)
	switch fc.dragMode {
	case dragSelectChar:
		fc.buf.extendSelectionTo(idx, aff)
	case dragSelectWord:
		fc.buf.SelectWordAt(idx)
		cur := fc.buf.Selection().Range
		if cur.End <= fc.dragAnchorOrig.Start {
			fc.buf.SetSelection(fc.dragAnchorOrig.End, cur.Start)
		} else if cur.Start >= fc.dragAnchorOrig.End {
			fc.buf.SetSelection(fc.dragAnchorOrig.Start, cur.End)
		} else {
			fc.buf.SetSelection(min(fc.dragAnchorOrig.Start, cur.Start), max(fc.dragAnchorOrig.End, cur.End))
		}
	case dragSelectLine:
		if multiline {
			fc.buf.SelectLineAt(idx)
			cur := fc.buf.Selection().Range
			if cur.End <= fc.dragAnchorOrig.Start {
				fc.buf.SetSelection(fc.dragAnchorOrig.End, cur.Start)
			} else if cur.Start >= fc.dragAnchorOrig.End {
				fc.buf.SetSelection(fc.dragAnchorOrig.Start, cur.End)
			} else {
				fc.buf.SetSelection(min(fc.dragAnchorOrig.Start, cur.Start), max(fc.dragAnchorOrig.End, cur.End))
			}
		}
	}
	if !multiline {
		fc.ensureSingleLineCaretVisible()
	}
	syncIME()
}

func (fc *textFieldCtrl) handlePointerUpOrCancel(ev *ui.InputEvent) {
	if fc.dragActive {
		fc.dragActive = false
		fc.dragMode = dragSelectNone
		ev.ReleaseCapture()
		fc.resetCaretBlink(true)
	}
}

func isSecondaryContextTrigger(ev *ui.InputEvent) bool {
	if ev == nil {
		return false
	}
	if ev.Button == input.ButtonSecondary {
		return true
	}
	return runtime.GOOS == "darwin" && ev.Button == input.ButtonPrimary && ev.Mods&input.ModCtrl != 0
}

func canEditCommand(cmd string, buf *TextBuffer, disabled, readOnly, masked bool, canPaste func() bool) bool {
	if disabled || buf == nil {
		return false
	}
	switch cmd {
	case "cut":
		return !readOnly && !masked && buf.HasSelection()
	case "copy":
		return !masked && buf.HasSelection()
	case "paste", "pasteAndMatchStyle":
		return !readOnly && canPaste != nil && canPaste()
	case "selectAll":
		return buf.Len() > 0
	case "undo":
		return !readOnly && buf.CanUndo()
	case "redo":
		return !readOnly && buf.CanRedo()
	case "delete":
		return !readOnly && (buf.HasSelection() || buf.caret < buf.Len())
	default:
		return false
	}
}

func execEditCommand(cmd string, buf *TextBuffer, disabled, readOnly, masked bool, readClip func() string, writeClip func(string)) bool {
	if disabled || buf == nil {
		return false
	}
	switch cmd {
	case "cut":
		if readOnly || masked {
			return false
		}
		if sel := buf.SelectedText(); sel != "" {
			if writeClip != nil {
				writeClip(sel)
			}
			buf.ReplaceText(nil, "")
			return true
		}
	case "copy":
		if masked {
			return false
		}
		if sel := buf.SelectedText(); sel != "" {
			if writeClip != nil {
				writeClip(sel)
			}
			return true
		}
	case "paste", "pasteAndMatchStyle":
		if readOnly || readClip == nil {
			return false
		}
		if clip := readClip(); clip != "" {
			buf.ReplaceText(nil, clip)
			return true
		}
	case "selectAll":
		if buf.Len() > 0 {
			buf.SelectAll()
			return true
		}
	case "undo":
		if !readOnly {
			return buf.Undo()
		}
	case "redo":
		if !readOnly {
			return buf.Redo()
		}
	case "delete":
		if !readOnly {
			if buf.HasSelection() {
				buf.ReplaceText(nil, "")
				return true
			}
			if buf.caret < buf.Len() {
				buf.DeleteForward()
				return true
			}
		}
	}
	return false
}

func (fc *textFieldCtrl) openContextMenu(c *ui.Ctx, x, y float32, canCmd func(string) bool, custom bool) {
	if !custom && runtime.GOOS == "darwin" && c != nil {
		m := menu.NewMenu([]*menu.MenuItem{
			{Role: menu.RoleCut, Disabled: !canCmd("cut")},
			{Role: menu.RoleCopy, Disabled: !canCmd("copy")},
			{Role: menu.RolePaste, Disabled: !canCmd("paste")},
			menu.Separator(),
			{Role: menu.RoleSelectAll, Disabled: !canCmd("selectAll")},
		})
		if c.PopupMenu(m, float64(x), float64(y)) {
			return
		}
	}
	fc.ctxMenuPos = [2]float32{x, y}
	fc.ctxMenuOpen.Set(true)
}

func renderEditContextMenu(
	c *ui.Ctx,
	fc *textFieldCtrl,
	fieldRef *ui.Ref,
	canCmd func(string) bool,
	runCmd func(string),
	custom func(c *ui.Ctx, p TextContextMenuParts),
) {
	ui.Scope(c, func(c *ui.Ctx) {
		p := TextContextMenuParts{
			Open:         &fc.ctxMenuOpen,
			IsOpen:       fc.ctxMenuOpen.Get(c),
			X:            fc.ctxMenuPos[0],
			Y:            fc.ctxMenuPos[1],
			Target:       fieldRef,
			TargetBounds: fc.rootBounds,
			CanCommand:   canCmd,
			RunCommand:   runCmd,
		}
		if p.IsOpen {
			p.Items = overlay.EditMenuItems(canCmd, runCmd)
		}
		if custom != nil {
			custom(c, p)
			return
		}
		renderEditContextMenuDefault(c, p)
	})
}

// renderEditContextMenuDefault is a minimal neutral menu derived from the
// inherited foreground color (ui.EnvFg) and the environment's light/dark mode.
func renderEditContextMenuDefault(c *ui.Ctx, p TextContextMenuParts) {
	opts := p.MenuOpts()
	if !p.IsOpen {
		overlay.PopupContextMenu(c, opts)
		return
	}
	dark := c.Env().Dark
	fg := ui.EnvFg().Get(c)
	bg := ui.RGBA(1, 1, 1, 1)
	if dark {
		bg = ui.RGBA(0.1, 0.1, 0.1, 1)
	}
	if fg.IsZero() {
		fg = ui.RGBA(0, 0, 0, 1)
		if dark {
			fg = ui.RGBA(1, 1, 1, 1)
		}
	}
	muted, disabledFg := fg.ScaleAlpha(0.6), fg.ScaleAlpha(0.4)
	hiBg, border := fg.ScaleAlpha(0.1), fg.ScaleAlpha(0.2)
	opts.RenderItem = func(c *ui.Ctx, h ui.Node, it overlay.MenuItem, st overlay.MenuRenderItemState) {
		row := h.MinW(ui.Px(150)).PadXY(10, 5).Radius(4).Justify(ui.AlignSpaceBetween).Gap(16)
		if st.Highlighted && !st.Disabled {
			row = row.Bg(hiBg)
		}
		labelCol, shortCol := fg, muted
		if st.Disabled {
			labelCol, shortCol = disabledFg, disabledFg
		}
		row.Body(func() {
			ui.Text(c, it.Label, text.Style{Size: 13}).Fg(labelCol)
			if it.Shortcut != "" {
				ui.Text(c, it.Shortcut, text.Style{Size: 12}).Fg(shortCol)
			}
		})
	}
	opts.RenderContainer = func(c *ui.Ctx, h ui.Node, _ overlay.OverlayState) {
		h.Bg(bg).Border(ui.Border{Width: 1, Color: border}).Radius(6).PadAll(4)
	}
	overlay.PopupContextMenu(c, opts)
}

func handleCommonEditKeyDown(
	ev *ui.InputEvent,
	buf *TextBuffer,
	readOnly bool,
	masked bool,
	multiline bool,
	mac bool,
	readClip func() string,
	writeClip func(string),
	onCancel func(),
) bool {
	m := editModsOf(mac, ev.Mods)
	if m.multi {
		return false
	}
	if m.emacs && handleEmacsKey(ev.Key, m.shift, buf, readOnly, multiline) {
		ev.StopPropagation()
		return true
	}
	cmd, super, wordMod, shift := m.primary, m.line, m.word, m.shift

	switch ev.Key {
	case input.KeyBackspace:
		if !readOnly {
			if wordMod {
				buf.DeleteWordBackward()
			} else if super {
				if buf.HasSelection() {
					buf.Backspace()
				} else {
					cur := buf.Selection().Range.End
					buf.MoveHome(true)
					if buf.HasSelection() {
						buf.Backspace()
					} else {
						buf.SetSelection(cur, cur)
					}
				}
			} else {
				buf.Backspace()
			}
		}
		ev.StopPropagation()
		return true
	case input.KeyDelete:
		if !readOnly {
			if wordMod {
				buf.DeleteWordForward()
			} else {
				buf.DeleteForward()
			}
		}
		ev.StopPropagation()
		return true
	case input.KeyLeft:
		if super {
			buf.MoveHome(shift)
		} else if wordMod {
			buf.MoveWordLeft(shift)
		} else {
			buf.MoveLeft(shift)
		}
		ev.StopPropagation()
		return true
	case input.KeyRight:
		if super {
			buf.MoveEnd(shift)
		} else if wordMod {
			buf.MoveWordRight(shift)
		} else {
			buf.MoveRight(shift)
		}
		ev.StopPropagation()
		return true
	case input.KeyHome:
		if cmd {
			buf.MoveDocStart(shift)
		} else {
			buf.MoveHome(shift)
		}
		ev.StopPropagation()
		return true
	case input.KeyEnd:
		if cmd {
			buf.MoveDocEnd(shift)
		} else {
			buf.MoveEnd(shift)
		}
		ev.StopPropagation()
		return true
	case input.KeyEscape:
		if onCancel != nil {
			onCancel()
			ev.StopPropagation()
			return true
		}
	case input.KeyA:
		if cmd {
			buf.SelectAll()
			ev.StopPropagation()
			return true
		}
	case input.KeyC:
		if cmd {
			if !masked {
				if sel := buf.SelectedText(); sel != "" {
					writeClip(sel)
				}
			}
			ev.StopPropagation()
			return true
		}
	case input.KeyX:
		if cmd && !readOnly {
			if !masked {
				if sel := buf.SelectedText(); sel != "" {
					writeClip(sel)
					buf.ReplaceText(nil, "")
				}
			}
			ev.StopPropagation()
			return true
		}
	case input.KeyV:
		if cmd && !readOnly {
			if clip := readClip(); clip != "" {
				buf.ReplaceText(nil, clip)
			}
			ev.StopPropagation()
			return true
		}
	case input.KeyZ:
		if cmd && !readOnly {
			if shift {
				buf.Redo()
			} else {
				buf.Undo()
			}
			ev.StopPropagation()
			return true
		}
	case input.KeyY:
		if !mac && cmd && !readOnly {
			buf.Redo()
			ev.StopPropagation()
			return true
		}
	}
	return false
}

type textAccessConfig struct {
	buf           *TextBuffer
	purpose       input.TextInputPurpose
	disabled      bool
	readOnly      bool
	invalid       bool
	multiline     bool
	accessEnabled bool
	label         string
	placeholder   string
	description   string
	testID        string
	describedBy   []*ui.Ref
	errorMessage  []*ui.Ref
	lineBoxes     []input.AccessLineBox
	syncIME       func()
}

func buildTextAccess(cfg textAccessConfig) ui.Access {
	var states input.AccessStates
	if !cfg.disabled {
		states |= input.AccessFocusable
	} else {
		states |= input.AccessDisabled
	}
	if cfg.readOnly {
		states |= input.AccessReadOnly
	}
	if cfg.invalid {
		states |= input.AccessInvalid
	}
	if cfg.multiline {
		states |= input.AccessMultiline
	}
	if cfg.purpose == input.TextPurposeSearch {
		states |= input.AccessSearch
	}
	if cfg.purpose == input.TextPurposePassword || cfg.buf.MaskChar != 0 {
		states |= input.AccessPassword
	}
	var actions input.AccessActions
	if !cfg.disabled && !cfg.readOnly {
		actions |= input.ActionSetValue
	}
	var val string
	var rs [2]int
	if cfg.accessEnabled {
		val = cfg.buf.Text()
		if states&input.AccessPassword != 0 {
			val = cfg.buf.DisplayText()
		}
		rs = cfg.buf.RuneSelection()
	}
	return ui.Access{
		Role:         input.RoleTextField,
		Label:        cfg.label,
		Value:        val,
		Placeholder:  cfg.placeholder,
		Description:  cfg.description,
		TestID:       cfg.testID,
		States:       states,
		Actions:      actions,
		SelStart:     rs[0],
		SelEnd:       rs[1],
		LineBoxes:    cfg.lineBoxes,
		DescribedBy:  cfg.describedBy,
		ErrorMessage: cfg.errorMessage,
		OnAction: func(kind input.AccessActionKind, ev input.AccessActionEvent) bool {
			if cfg.disabled {
				return false
			}
			switch kind {
			case input.AccessSetValue:
				if cfg.readOnly {
					return false
				}
				cfg.buf.SetText(ev.Text)
				if cfg.syncIME != nil {
					cfg.syncIME()
				}
				return true
			case input.AccessInsertText:
				if cfg.readOnly {
					return false
				}
				cfg.buf.ReplaceText(nil, ev.Text)
				if cfg.syncIME != nil {
					cfg.syncIME()
				}
				return true
			case input.AccessSelectText:
				cfg.buf.SetSelectionRunes(ev.From, ev.To)
				if cfg.syncIME != nil {
					cfg.syncIME()
				}
				return true
			}
			return false
		},
	}
}

// TextInput creates a pure headless, focusable, IME-aware single-line text input
// bound bidirectionally to value. The root ui.Row is allocated first so the
// enclosing ui.Key binds directly to the returned ui.Handle, while value.Get(c) is
// isolated inside an inner ui.Scope so steady typing never rebuilds parent scopes.
func TextInput(c *ui.Ctx, value *ui.State[string], opts ...TextInputOpts) ui.Node {
	h := ui.Row(c).Cross(ui.AlignCenter).Clip(ui.ClipRect)
	var o TextInputOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
	if o.Dir != ui.DirAuto {
		h = h.Dir(o.Dir)
	}

	purpose := o.Purpose
	maskChar := o.MaskChar
	if o.Password {
		if purpose == 0 {
			purpose = input.TextPurposePassword
		}
		if maskChar == 0 {
			maskChar = '•'
		}
	} else if purpose == input.TextPurposePassword && maskChar == 0 {
		maskChar = '•'
	}

	ctrl := ui.Use(c, func(fc *textFieldCtrl) {
		initStr := ""
		if value != nil {
			initStr = value.Peek()
		}
		initTextFieldCtrl(fc, initStr)
	})
	fieldRef := &ctrl.fieldRef
	h = h.Ref(fieldRef)
	if o.Buffer != nil {
		o.Buffer.ensureState()
		ctrl.buf = o.Buffer
	} else {
		ctrl.buf = ctrl.internalBuf
	}
	ctrl.rev = &ctrl.buf.rev
	buf := ctrl.buf
	buf.Multiline = false
	ctrl.applyBufferConfig(o.Buffer != nil, o.ReadOnly, o.MaxLength, maskChar, true, o.Filter, o.OnChange)
	// Effective config: an external buffer may carry its own settings.
	o.ReadOnly, o.MaxLength, maskChar = buf.ReadOnly, buf.MaxLength, buf.MaskChar
	if maskChar != 0 && purpose == 0 {
		purpose = input.TextPurposePassword
	}
	buf.BindState(value)
	buf.onIMEEdit = ctrl.ensureSingleLineCaretVisible

	baseStyle := o.Style
	if c != nil {
		if envStyle := ui.EnvTextStyle().Get(c); envStyle != (text.Style{}) {
			baseStyle = ui.MergeTextStyle(envStyle, o.Style)
		}
	}
	scaledStyle := baseStyle
	textScale := float32(1)
	if c != nil {
		textScale = c.TextScale()
	}
	if textScale != 1 {
		base := scaledStyle.Size
		if base <= 0 {
			base = 14
		}
		scaledStyle.Size = base * textScale
	}
	effSize := scaledStyle.FontSize()
	buf.lineHeight = max(effSize*1.25, 14)
	buf.charAdvance = max(effSize*0.55, 6)

	var shaper func(string) *text.Layout
	if ts := c.TextSystem(); ts != nil {
		shaper = func(disp string) *text.Layout {
			return ts.Layout(text.Params{
				Text:       disp,
				Style:      scaledStyle,
				NoWrap:     true,
				KeepSpaces: true,
				RTL:        ctrl.lastRTL,
			})
		}
	}
	buf.setShaper(shaper)
	rtlChanged := !ctrl.shapeInit ||
		(o.Dir != ui.DirAuto && ctrl.lastRTL != isRTL) ||
		(o.Dir == ui.DirAuto && isRTL != ctrl.lastParentRTL)
	if !ctrl.shapeInit || ctrl.lastStyle != scaledStyle || rtlChanged || ctrl.lastMask != maskChar {
		if ctrl.shapeInit {
			buf.invalidateLayout()
		}
		ctrl.lastStyle = scaledStyle
		if rtlChanged {
			ctrl.lastRTL = isRTL
		}
		ctrl.lastParentRTL = isRTL
		ctrl.lastMask = maskChar
		ctrl.shapeInit = true
	}
	extDirty := buf.syncFromStateChanged(o.Placeholder)

	readClip := o.ReadClipboard
	writeClip := o.WriteClipboard
	var canPaste func() bool
	if readClip == nil {
		readClip = func() string { return readClipboardTextFn() }
		canPaste = func() bool { return hasClipboardTextFn() }
	} else {
		canPaste = func() bool { return readClip() != "" }
	}
	if writeClip == nil {
		writeClip = safeWriteClipboardText
	}

	syncIME := func() {
		c.SyncTextInput()
	}
	syncAccessIME := func() {
		ctrl.ensureSingleLineCaretVisible()
		c.SyncTextInput()
	}

	ctrl.accessOn = c.Env().AccessibilityOn
	accessCfg := textAccessConfig{
		buf:           buf,
		purpose:       purpose,
		disabled:      o.Disabled,
		readOnly:      o.ReadOnly,
		invalid:       o.Invalid,
		multiline:     false,
		accessEnabled: ctrl.accessOn,
		label:         o.Label,
		placeholder:   o.Placeholder,
		description:   o.Description,
		testID:        o.TestID,
		describedBy:   o.DescribedBy,
		errorMessage:  o.ErrorMessage,
		syncIME:       syncAccessIME,
	}
	if ctrl.accessOn {
		if ox, oy, ok := ctrl.liveRootOrigin(); ok {
			accessCfg.lineBoxes = buf.LineBoxes(ox, oy)
		}
	}

	masked := maskChar != 0 || purpose == input.TextPurposePassword
	// Disable OS IMEs on password/masked fields on Windows & Linux (preserving
	// WM_CHAR and XKB compose). On macOS, keep interpretKeyEvents active so
	// dead-key accents (Opt+E -> é) continue working; masked TextForRange blocks
	// plaintext exposure to NSTextInputClient.
	noIME := masked && runtime.GOOS != "darwin"
	if !o.Disabled {
		h = h.
			Focusable().
			Cursor(input.CursorText).
			TextInput(ui.TextInputOpts{
				Client:        buf,
				Purpose:       purpose,
				NoInputMethod: noIME,
			})
	} else {
		h = h.TextInput(ui.TextInputOpts{
			Client:  nil,
			Purpose: purpose,
		})
	}

	canCmd := func(cmd string) bool {
		return canEditCommand(cmd, buf, o.Disabled, o.ReadOnly, masked, canPaste)
	}
	runCmd := func(cmd string) {
		if execEditCommand(cmd, buf, o.Disabled, o.ReadOnly, masked, readClip, writeClip) {
			ctrl.resetCaretBlink(true)
			ctrl.ensureSingleLineCaretVisible()
			syncIME()
		}
	}

	h = h.
		Disabled(o.Disabled).
		OnFocus(func(visible bool) {
			ctrl.resetCaretBlink(false)
			ctrl.rev.Set(ctrl.rev.Peek() + 1)
			if o.OnFocus != nil {
				o.OnFocus(visible)
			}
		}).
		OnBlur(func() {
			ctrl.rev.Set(ctrl.rev.Peek() + 1)
			if o.OnBlur != nil {
				o.OnBlur()
			}
		}).
		OnLayout(func(bounds, _ geom.RectF) {
			prevHad := ctrl.hasRootBounds
			prevBounds := ctrl.rootBounds
			ctrl.rootBounds = bounds
			ctrl.hasRootBounds = true
			ctrl.updateOrigin()
			prevScrollX := buf.scrollX
			ctrl.ensureSingleLineCaretVisible()
			if buf.scrollX != prevScrollX {
				ctrl.rev.Set(ctrl.rev.Peek() + 1)
			}
			if o.Render == nil && o.RenderText == nil && ctrl.accessOn && (!prevHad || prevBounds != bounds) {
				cfg := accessCfg
				cfg.accessEnabled = ctrl.accessOn
				cfg.lineBoxes = buf.LineBoxes(bounds.X, bounds.Y)
				h.Access(buildTextAccess(cfg))
			}
		}).
		Input(ui.Input{
			Opaque: true,
			OnPointerDown: func(ev *ui.InputEvent) {
				if isSecondaryContextTrigger(ev) {
					if !o.Disabled {
						fieldRef.Focus(ui.FocusOpts{PreventScroll: true})
						ctrl.resetCaretBlink(true)
						ctrl.openContextMenu(c, ev.WindowX, ev.WindowY, canCmd, o.RenderContextMenu != nil)
					}
					ev.PreventDefault()
					ev.StopPropagation()
					return
				}
				ctrl.handlePointerDown(ev, o.Disabled, false, syncIME)
			},
			OnPointerMove: func(ev *ui.InputEvent) {
				ctrl.handlePointerMove(ev, o.Disabled, false, syncIME)
			},
			OnPointerUp: func(ev *ui.InputEvent) {
				ctrl.handlePointerUpOrCancel(ev)
			},
			OnPointerCancel: func(ev *ui.InputEvent) {
				ctrl.handlePointerUpOrCancel(ev)
			},
			OnTextInput: func(ev *ui.InputEvent) {
				if o.Disabled {
					return
				}
				if o.OnTextInput != nil {
					o.OnTextInput(ev)
					if ev.Handled() {
						ev.PreventDefault()
						return
					}
				}
				ctrl.resetCaretBlink(false)
			},
			OnCommandEnabled: func(ev *ui.InputEvent) {
				if canCmd(ev.Text) {
					ev.StopPropagation()
				}
			},
			OnCommand: func(ev *ui.InputEvent) {
				if execEditCommand(ev.Text, buf, o.Disabled, o.ReadOnly, masked, readClip, writeClip) {
					ctrl.resetCaretBlink(true)
					ctrl.ensureSingleLineCaretVisible()
					syncIME()
					ev.StopPropagation()
				}
			},
			OnKeyDown: func(ev *ui.InputEvent) {
				if o.Disabled {
					return
				}
				prevRev := ctrl.rev.Peek()
				resetHandledBlink := func() {
					ctrl.resetCaretBlink(ctrl.rev.Peek() == prevRev)
				}
				if ev.Key == input.KeyContextMenu || (ev.Key == input.KeyF10 && ev.Mods&input.ModShift != 0 && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0) {
					resetHandledBlink()
					cr := buf.CaretRect()
					rb := ctrl.rootBounds
					if b, ok := fieldRef.Bounds(); ok {
						rb = b
					}
					px := float32(rb.X) + buf.originX + float32(cr.X)
					py := float32(rb.Y) + buf.originY + float32(cr.Y+cr.H)
					ctrl.openContextMenu(c, px, py, canCmd, o.RenderContextMenu != nil)
					ev.StopPropagation()
					return
				}
				if o.OnKeyDown != nil {
					o.OnKeyDown(ev)
					if ev.Handled() {
						resetHandledBlink()
						ctrl.ensureSingleLineCaretVisible()
						syncIME()
						return
					}
				}
				em := editModsOf(macKeys, ev.Mods)
				if em.multi {
					return
				}
				switch ev.Key {
				case input.KeyEnter:
					if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					if o.OnSubmit != nil {
						resetHandledBlink()
						o.OnSubmit(buf.Text())
						ev.StopPropagation()
					}
					return
				case input.KeyUp:
					if em.line {
						buf.MoveDocStart(em.shift)
					} else {
						buf.MoveHome(em.shift)
					}
					resetHandledBlink()
					ctrl.ensureSingleLineCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				case input.KeyDown:
					if em.line {
						buf.MoveDocEnd(em.shift)
					} else {
						buf.MoveEnd(em.shift)
					}
					resetHandledBlink()
					ctrl.ensureSingleLineCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				}
				if handleCommonEditKeyDown(ev, buf, o.ReadOnly, masked, false, macKeys, readClip, writeClip, o.OnCancel) {
					resetHandledBlink()
					ctrl.ensureSingleLineCaretVisible()
					syncIME()
				}
			},
		}).
		Access(buildTextAccess(accessCfg)).
		Body(func() {
			if o.Render != nil || o.RenderText != nil || extDirty {
				ctrl.forceEpoch++
			}
			optsKey := textFieldOptsKey{
				valueState:       value,
				bufPtr:           buf,
				dir:              o.Dir,
				isRTL:            isRTL,
				purpose:          purpose,
				placeholder:      o.Placeholder,
				style:            baseStyle,
				textColor:        o.TextColor,
				placeholderColor: o.PlaceholderColor,
				caretColor:       o.CaretColor,
				selectionColor:   o.SelectionColor,
				disabled:         o.Disabled,
				readOnly:         o.ReadOnly,
				invalid:          o.Invalid,
				maxLength:        o.MaxLength,
				maskChar:         maskChar,
				hasRender:        o.Render != nil,
				hasRenderText:    o.RenderText != nil,
				textScale:        textScale,
				accessOn:         ctrl.accessOn,
				forceEpoch:       ctrl.forceEpoch,
			}
			ui.Memo(c, optsKey, func(c *ui.Ctx, _ textFieldOptsKey) {
				if value != nil {
					_ = value.Get(c)
				}
				_ = ctrl.rev.Get(c)
				if o.Dir == ui.DirAuto && c != nil {
					if memoRTL := c.EffectiveDir() == ui.DirRTL; memoRTL != ctrl.lastRTL {
						ctrl.lastRTL = memoRTL
						buf.invalidateLayout()
					}
				}
				buf.SyncFromState(o.Placeholder)
				ctrl.ensureSingleLineCaretVisible()
				ctrl.accessOn = c.Env().AccessibilityOn
				cfg := accessCfg
				cfg.accessEnabled = ctrl.accessOn
				if ctrl.accessOn {
					if ox, oy, ok := ctrl.liveRootOrigin(); ok {
						cfg.lineBoxes = buf.LineBoxes(ox, oy)
					}
				}
				h.Access(buildTextAccess(cfg))

				disp := buf.DisplayText()
				empty := buf.RuneCount() == 0
				focused := fieldRef.IsFocused(c)
				caretVisible, caretOpacity := ctrl.caretBlinkChannel(c, focused, o.Disabled)

				marked, hasMarked := buf.MarkedRange()
				buildRenderState := func() TextInputRenderState {
					return TextInputRenderState{
						Handle:         h,
						Text:           buf.Text(),
						DisplayText:    disp,
						Placeholder:    o.Placeholder,
						Empty:          empty,
						Focused:        focused,
						CaretVisible:   caretVisible,
						CaretOpacity:   caretOpacity,
						Selection:      buf.Selection().Range,
						RuneSelection:  buf.RuneSelection(),
						CaretRect:      buf.CaretRect(),
						ScrollX:        buf.scrollX,
						SelectionRects: buf.SelectionRects(),
						MarkedRange:    marked,
						MarkedRects:    buf.MarkedRects(),
						HasMarked:      hasMarked,
						Disabled:       o.Disabled,
						ReadOnly:       o.ReadOnly,
						Invalid:        o.Invalid,
						Buffer:         buf,
						OnTextLayout: func(bounds geom.RectF) {
							ctrl.textBounds = bounds
							ctrl.hasTextBounds = true
							ctrl.updateOrigin()
						},
					}
				}
				if o.Render != nil {
					o.Render(c, buildRenderState())
					return
				}

				selCol := o.SelectionColor
				if selCol.IsZero() {
					selCol = ui.RGBA(0.35, 0.58, 0.98, 0.35)
				}
				caretCol := o.CaretColor
				if caretCol.IsZero() {
					if !o.TextColor.IsZero() {
						caretCol = o.TextColor
					} else {
						caretCol = ui.Hex(0x60A5FA)
					}
				}
				if focused && buf.HasSelection() {
					ui.Box(c).Absolute().PassThrough().Inset(ui.Edge{}).Draw(func(cv *ui.Canvas, rect geom.RectF) {
						tx, ty := ctrl.overlayTextOrigin(rect)
						for _, sr := range buf.SelectionRects() {
							cv.FillRect(geom.RectF{
								X: tx + sr.X,
								Y: ty + sr.Y,
								W: sr.W,
								H: sr.H,
							}, selCol)
						}
					})
				}

				ui.Scope(c, func(c *ui.Ctx) {
					var th ui.Node
					if o.RenderText != nil {
						th = o.RenderText(c, buildRenderState())
					}
					if !th.Valid() {
						th = ui.Text(c, buf.displayState.Get(c), baseStyle).TextOpts(ui.TextOpts{NoWrap: true, KeepSpaces: true})
						if empty && !o.PlaceholderColor.IsZero() {
							th = th.Fg(o.PlaceholderColor)
						} else if !o.TextColor.IsZero() {
							th = th.Fg(o.TextColor)
						}
					}
					th = th.OnLayout(func(bounds, _ geom.RectF) {
						ctrl.textBounds = bounds
						ctrl.hasTextBounds = true
						ctrl.updateOrigin()
					})
					if buf.scrollX != 0 {
						th = th.TranslateX(-buf.scrollX)
					}
				})
				if focused && hasMarked {
					ui.Box(c).Absolute().PassThrough().Inset(ui.Edge{}).Draw(func(cv *ui.Canvas, rect geom.RectF) {
						tx, ty := ctrl.overlayTextOrigin(rect)
						markCol := caretCol.WithAlpha(0.85)
						for _, mr := range buf.MarkedRects() {
							cv.FillRect(geom.RectF{
								X: tx + mr.X,
								Y: ty + mr.Y + max(mr.H-1.5, 0),
								W: mr.W,
								H: 1.5,
							}, markCol)
						}
					})
				}
				if caretVisible {
					cr := buf.CaretRect()
					cw := float32(max(cr.W, 1.5))
					ch := float32(max(cr.H, 12))
					ui.Box(c).Absolute().PassThrough().
						Pos(float32(cr.X), float32(cr.Y)).
						Size(ui.Px(cw), ui.Px(ch)).
						Bg(caretCol).
						Bind().Opacity(caretOpacity)
				}
			})
			renderEditContextMenu(c, ctrl, fieldRef, canCmd, runCmd, o.RenderContextMenu)
		})

	return h
}

var (
	readClipboardTextFn = safeReadClipboardText
	hasClipboardTextFn  = safeHasClipboardText
)

func safeHasClipboardText() (ok bool) {
	defer func() { _ = recover() }()
	return slices.Contains(clipboard.Formats(), transfer.Text)
}

func safeReadClipboardText() (out string) {
	defer func() { _ = recover() }()
	return clipboard.ReadText()
}

func safeWriteClipboardText(txt string) {
	defer func() { _ = recover() }()
	clipboard.WriteText(txt)
}
