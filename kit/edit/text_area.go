package edit

import (
	"runtime"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/gfx/text"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// TextAreaRenderState supplies live multiline editing, layout geometry, line
// boxes, and focus state to a custom TextArea Render callback.
type TextAreaRenderState struct {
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
	ScrollY        float32
	SelectionRects []geom.RectF
	MarkedRange    input.TextRange
	MarkedRects    []geom.RectF
	HasMarked      bool
	Disabled       bool
	ReadOnly       bool
	Invalid        bool
	LineCount      int
	LineBoxes      []input.AccessLineBox
	Buffer         *TextBuffer
	// OnTextLayout must be attached to the node that renders the text (e.g.
	// via Handle.OnLayout) so caret, selection, and hit-testing geometry
	// align with it.
	OnTextLayout func(bounds geom.RectF)
}

// TextAreaOpts configures a pure headless, multiline, IME-aware edit.TextArea.
type TextAreaOpts struct {
	Buffer           *TextBuffer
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
	AcceptTab        bool
	NoWrap           bool
	Scroll           *ui.ScrollState
	Filter           func(string) string
	Label            string
	Description      string
	TestID           string
	DescribedBy      []*ui.Ref
	ErrorMessage     []*ui.Ref
	OnChange         func(string)
	OnSubmit         func(string) // invoked on Cmd/Ctrl+Enter
	OnCancel         func()
	OnFocus          func(visible bool)
	OnBlur           func()
	OnKeyDown        func(*ui.InputEvent)
	OnTextInput      func(*ui.InputEvent)
	ReadClipboard    func() string
	WriteClipboard   func(string)
	Render           func(c *ui.Ctx, st TextAreaRenderState)
	// RenderContextMenu replaces the default in-app edit context menu; see
	// TextInputOpts.RenderContextMenu.
	RenderContextMenu func(c *ui.Ctx, p TextContextMenuParts)
}

func (fc *textFieldCtrl) wrapWidth(noWrap bool) float32 {
	if noWrap {
		return 0
	}
	return fc.viewportWidth()
}

func ensureTextAreaCaretVisible(buf *TextBuffer, scroll *ui.ScrollState, vpW, vpH float32, horiz bool) {
	if scroll == nil || (vpH <= 0 && (!horiz || vpW <= 0)) {
		return
	}
	sx, sy := scroll.Offset()
	buf.scrollX = sx
	buf.scrollY = sy
	cr := buf.CaretRect()
	nextSX := sx
	nextSY := sy
	if vpH > 0 {
		// cr.Y is relative to viewport (layoutY - sy); convert back to layoutY.
		layY := float32(cr.Y) + sy
		layBottom := layY + float32(cr.H)
		if layY < sy {
			nextSY = max(layY, 0)
		} else if layBottom > sy+vpH {
			nextSY = layBottom - vpH
		}
	}
	if horiz && vpW > 0 {
		// cr.X is relative to viewport (layoutX - sx); convert back to layoutX.
		layX := float32(cr.X) + sx
		layRight := layX + float32(max(cr.W, 2))
		if layX < sx {
			nextSX = max(layX-8, 0)
		} else if layRight > sx+vpW {
			nextSX = layRight - vpW
		}
	}
	if nextSX != sx || nextSY != sy {
		scroll.ScrollTo(nextSX, nextSY)
		buf.scrollX = nextSX
		buf.scrollY = nextSY
	}
}

// TextArea creates a pure headless, focusable, IME-aware multi-line text area
// bound bidirectionally to value. The root ui.Box is allocated first so the
// enclosing ui.Key binds directly to the returned ui.Handle, while value.Get(c) is
// isolated inside an inner ui.Scope so steady typing never rebuilds parent scopes.
func TextArea(c *ui.Ctx, value *ui.State[string], opts ...TextAreaOpts) ui.Node {
	h := ui.Box(c).Clip(ui.ClipRect)
	var o TextAreaOpts
	if len(opts) > 0 {
		o = opts[0]
	}
	isRTL := o.Dir == ui.DirRTL || (o.Dir == ui.DirAuto && c != nil && c.EffectiveDir() == ui.DirRTL)
	if o.Dir != ui.DirAuto {
		h = h.Dir(o.Dir)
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
	buf.Multiline = true
	ctrl.applyBufferConfig(o.Buffer != nil, o.ReadOnly, o.MaxLength, 0, o.Buffer == nil, o.Filter, o.OnChange)
	// Effective config: an external buffer may carry its own settings.
	o.ReadOnly, o.MaxLength = buf.ReadOnly, buf.MaxLength
	buf.BindState(value)
	buf.onIMEEdit = nil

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

	var ts *text.System
	if c != nil {
		ts = c.TextSystem()
	}
	docParamsFn := func() text.Params {
		w := float32(0)
		if !o.NoWrap {
			w = ctrl.wrapWidth(false)
		}
		return text.Params{
			Style:      scaledStyle,
			Width:      w,
			NoWrap:     o.NoWrap,
			KeepSpaces: true,
			RTL:        ctrl.lastRTL,
		}
	}
	var shaper func(string) *text.Layout
	if ts != nil {
		shaper = func(disp string) *text.Layout {
			p := docParamsFn()
			p.Text = disp
			return ts.Layout(p)
		}
	}
	buf.setShaper(shaper)
	buf.setDocShaper(ts, docParamsFn)
	rtlChanged := !ctrl.shapeInit ||
		(o.Dir != ui.DirAuto && ctrl.lastRTL != isRTL) ||
		(o.Dir == ui.DirAuto && isRTL != ctrl.lastParentRTL)
	if !ctrl.shapeInit || ctrl.lastStyle != scaledStyle || ctrl.lastNoWrap != o.NoWrap || rtlChanged {
		if ctrl.shapeInit {
			buf.invalidateLayout()
		}
		ctrl.lastStyle = scaledStyle
		ctrl.lastNoWrap = o.NoWrap
		if rtlChanged {
			ctrl.lastRTL = isRTL
		}
		ctrl.lastParentRTL = isRTL
		ctrl.shapeInit = true
	}
	extDirty := buf.syncFromStateChanged(o.Placeholder)

	scrollOffset := func() (float32, float32) {
		if o.Scroll != nil {
			return o.Scroll.Offset()
		}
		return 0, 0
	}
	buf.scrollX, buf.scrollY = scrollOffset()
	buf.viewportH = ctrl.viewportHeight()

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

	masked := buf.MaskChar != 0
	purpose := input.TextPurposeMultiline
	if masked {
		purpose = input.TextPurposePassword
	}
	noIME := masked && runtime.GOOS != "darwin"

	ctrl.accessOn = c.Env().AccessibilityOn
	accessCfg := textAccessConfig{
		buf:           buf,
		purpose:       purpose,
		disabled:      o.Disabled,
		readOnly:      o.ReadOnly,
		invalid:       o.Invalid,
		multiline:     true,
		accessEnabled: ctrl.accessOn,
		label:         o.Label,
		placeholder:   o.Placeholder,
		description:   o.Description,
		testID:        o.TestID,
		describedBy:   o.DescribedBy,
		errorMessage:  o.ErrorMessage,
		syncIME:       syncIME,
	}
	if ctrl.accessOn {
		if ox, oy, ok := ctrl.liveRootOrigin(); ok {
			accessCfg.lineBoxes = buf.LineBoxes(ox, oy)
		}
	}

	if o.Scroll != nil {
		axes := ui.ScrollVertical
		if o.NoWrap {
			axes = ui.ScrollBoth
		}
		h = h.Clip(ui.ClipRect).Scroll(ui.ScrollOpts{
			State: o.Scroll, Axes: axes,
			OnOffset: func(x, y float32) {
				changed := buf.scrollX != x || buf.scrollY != y
				buf.scrollX = x
				buf.scrollY = y
				buf.viewportH = ctrl.viewportHeight()
				syncIME()
				if changed && ctrl.accessOn && o.Render == nil {
					if ox, oy, ok := ctrl.liveRootOrigin(); ok {
						cfg := accessCfg
						cfg.accessEnabled = true
						cfg.lineBoxes = buf.LineBoxes(ox, oy)
						h.Access(buildTextAccess(cfg))
					}
				}
			},
		})
	}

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

	ensureCaretVisible := func() {
		ensureTextAreaCaretVisible(buf, o.Scroll, ctrl.viewportWidth(), ctrl.viewportHeight(), o.NoWrap)
	}

	canCmd := func(cmd string) bool {
		return canEditCommand(cmd, buf, o.Disabled, o.ReadOnly, masked, canPaste)
	}
	runCmd := func(cmd string) {
		if execEditCommand(cmd, buf, o.Disabled, o.ReadOnly, masked, readClip, writeClip) {
			ctrl.resetCaretBlink(true)
			ensureCaretVisible()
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
			buf.viewportH = ctrl.viewportHeight()
			wrapW := ctrl.wrapWidth(o.NoWrap)
			if ts != nil && !o.NoWrap && wrapW > 0 && (wrapW != ctrl.lastWrapW || textScale != ctrl.lastTextScale) {
				ctrl.lastWrapW = wrapW
				ctrl.lastTextScale = textScale
				buf.invalidateLayout()
				ctrl.rev.Set(ctrl.rev.Peek() + 1)
			}
			if o.Render == nil && ctrl.accessOn && (!prevHad || prevBounds != bounds) {
				cfg := accessCfg
				cfg.accessEnabled = ctrl.accessOn
				cfg.lineBoxes = buf.LineBoxes(bounds.X, bounds.Y)
				h.Access(buildTextAccess(cfg))
			}
		}).
		Input(ui.Input{
			Opaque: true,
			OnPointerDown: func(ev *ui.InputEvent) {
				if o.Scroll != nil {
					buf.scrollX, buf.scrollY = o.Scroll.Offset()
				}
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
				ctrl.handlePointerDown(ev, o.Disabled, true, syncIME)
			},
			OnPointerMove: func(ev *ui.InputEvent) {
				if o.Scroll != nil {
					buf.scrollX, buf.scrollY = o.Scroll.Offset()
				}
				ctrl.handlePointerMove(ev, o.Disabled, true, syncIME)
				if !o.Disabled && ctrl.dragActive && o.Scroll != nil {
					prevX, prevY := buf.scrollX, buf.scrollY
					ensureCaretVisible()
					if buf.scrollX != prevX || buf.scrollY != prevY {
						syncIME()
					}
				}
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
					ensureCaretVisible()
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
						ensureCaretVisible()
						syncIME()
						return
					}
				}
				em := editModsOf(macKeys, ev.Mods)
				if em.multi {
					return
				}
				shift, cmd, super := em.shift, em.primary, em.line

				switch ev.Key {
				case input.KeyEnter:
					if cmd {
						resetHandledBlink()
						if o.OnSubmit != nil {
							o.OnSubmit(buf.Text())
						}
						ev.StopPropagation()
						return
					}
					if ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
						return
					}
					if !o.ReadOnly {
						buf.ReplaceText(nil, "\n")
						resetHandledBlink()
						ensureCaretVisible()
						syncIME()
					}
					ev.StopPropagation()
					return
				case input.KeyTab:
					if o.AcceptTab && !o.ReadOnly && ev.Mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0 {
						buf.ReplaceText(nil, "\t")
						resetHandledBlink()
						ensureCaretVisible()
						syncIME()
						ev.StopPropagation()
						return
					}
					return
				case input.KeyUp:
					if super {
						buf.MoveDocStart(shift)
					} else {
						buf.MoveUp(shift)
					}
					resetHandledBlink()
					ensureCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				case input.KeyDown:
					if super {
						buf.MoveDocEnd(shift)
					} else {
						buf.MoveDown(shift)
					}
					resetHandledBlink()
					ensureCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				case input.KeyPageUp:
					lines := max(1, int(ctrl.viewportHeight()/buf.effectiveLineHeight()))
					buf.MoveLines(-lines, shift)
					resetHandledBlink()
					ensureCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				case input.KeyPageDown:
					lines := max(1, int(ctrl.viewportHeight()/buf.effectiveLineHeight()))
					buf.MoveLines(lines, shift)
					resetHandledBlink()
					ensureCaretVisible()
					syncIME()
					ev.StopPropagation()
					return
				}
				if handleCommonEditKeyDown(ev, buf, o.ReadOnly, masked, true, macKeys, readClip, writeClip, o.OnCancel) {
					resetHandledBlink()
					ensureCaretVisible()
					syncIME()
				}
			},
		}).
		Access(buildTextAccess(accessCfg)).
		Body(func() {
			if o.Render != nil || extDirty {
				ctrl.forceEpoch++
			}
			optsKey := textFieldOptsKey{
				valueState:       value,
				bufPtr:           buf,
				dir:              o.Dir,
				isRTL:            isRTL,
				purpose:          input.TextPurposeMultiline,
				placeholder:      o.Placeholder,
				style:            baseStyle,
				textColor:        o.TextColor,
				placeholderColor: o.PlaceholderColor,
				caretColor:       o.CaretColor,
				selectionColor:   o.SelectionColor,
				disabled:         o.Disabled,
				readOnly:         o.ReadOnly,
				invalid:          o.Invalid,
				noWrap:           o.NoWrap,
				maxLength:        o.MaxLength,
				hasRender:        o.Render != nil,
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
				buf.scrollX, buf.scrollY = scrollOffset()
				buf.viewportH = ctrl.viewportHeight()
				if !ctrl.scrollRevInit {
					ctrl.lastScrollRev = buf.caretRev
					ctrl.scrollRevInit = true
				} else if buf.caretRev != ctrl.lastScrollRev {
					ctrl.lastScrollRev = buf.caretRev
					ensureCaretVisible()
				}
				ctrl.accessOn = c.Env().AccessibilityOn
				cfg := accessCfg
				cfg.accessEnabled = ctrl.accessOn
				if ctrl.accessOn {
					if ox, oy, ok := ctrl.liveRootOrigin(); ok {
						cfg.lineBoxes = buf.LineBoxes(ox, oy)
					}
				}
				h.Access(buildTextAccess(cfg))

				empty := buf.RuneCount() == 0
				focused := fieldRef.IsFocused(c)
				caretVisible, caretOpacity := ctrl.caretBlinkChannel(c, focused, o.Disabled)

				if o.Render != nil {
					disp := buf.DisplayText()
					marked, hasMarked := buf.MarkedRange()
					var renderLineBoxes []input.AccessLineBox
					if ctrl.accessOn {
						ox, oy, _ := ctrl.liveRootOrigin()
						renderLineBoxes = buf.LineBoxes(ox, oy)
					}
					o.Render(c, TextAreaRenderState{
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
						ScrollY:        buf.scrollY,
						SelectionRects: buf.SelectionRects(),
						MarkedRange:    marked,
						MarkedRects:    buf.MarkedRects(),
						HasMarked:      hasMarked,
						Disabled:       o.Disabled,
						ReadOnly:       o.ReadOnly,
						Invalid:        o.Invalid,
						LineCount:      buf.LineCount(),
						LineBoxes:      renderLineBoxes,
						Buffer:         buf,
						OnTextLayout: func(bounds geom.RectF) {
							ctrl.textBounds = bounds
							ctrl.hasTextBounds = true
							ctrl.updateOrigin()
							wrapW := ctrl.wrapWidth(o.NoWrap)
							if ts != nil && !o.NoWrap && wrapW > 0 && (wrapW != ctrl.lastWrapW || textScale != ctrl.lastTextScale) {
								ctrl.lastWrapW = wrapW
								ctrl.lastTextScale = textScale
								buf.invalidateLayout()
								ctrl.rev.Set(ctrl.rev.Peek() + 1)
							}
						},
					})
					return
				}

				_, hasMarked := buf.MarkedRange()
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
				scrollCompensation := func() (float64, float64) {
					if o.Scroll == nil {
						return 0, 0
					}
					return float64(buf.scrollX), float64(buf.scrollY)
				}
				if focused && buf.HasSelection() {
					ui.Box(c).Absolute().PassThrough().Inset(ui.Edge{}).Draw(func(cv *ui.Canvas, rect geom.RectF) {
						tx, ty := ctrl.overlayTextOrigin(rect)
						sx, sy := scrollCompensation()
						vpH := float64(buf.viewportH)
						for _, sr := range buf.SelectionRects() {
							if vpH > 0 && (sr.Y+sr.H < 0 || sr.Y > vpH) {
								continue
							}
							cv.FillRect(geom.RectF{
								X: tx + sx + sr.X,
								Y: ty + sy + sr.Y,
								W: sr.W,
								H: sr.H,
							}, selCol)
						}
					})
				}

				ui.Scope(c, func(c *ui.Ctx) {
					var th ui.Node
					if buf.Multiline && buf.MaskChar == 0 && buf.Len() >= 4096 {
						buf.useSourceView = true
						th = ui.TextSource(c, buf.ensureDocSource(), baseStyle)
					} else {
						if buf.useSourceView {
							buf.useSourceView = false
							buf.syncDisplayState()
						}
						th = ui.Text(c, buf.displayState.Get(c), baseStyle)
					}
					th = th.TextOpts(ui.TextOpts{NoWrap: o.NoWrap, KeepSpaces: true}).OnLayout(func(bounds, _ geom.RectF) {
						ctrl.textBounds = bounds
						ctrl.hasTextBounds = true
						ctrl.updateOrigin()
						wrapW := ctrl.wrapWidth(o.NoWrap)
						if ts != nil && !o.NoWrap && wrapW > 0 && (wrapW != ctrl.lastWrapW || textScale != ctrl.lastTextScale) {
							ctrl.lastWrapW = wrapW
							ctrl.lastTextScale = textScale
							buf.invalidateLayout()
							ctrl.rev.Set(ctrl.rev.Peek() + 1)
						}
					})
					if empty && !o.PlaceholderColor.IsZero() {
						th = th.Fg(o.PlaceholderColor)
					} else if !o.TextColor.IsZero() {
						th = th.Fg(o.TextColor)
					}
				})
				if focused && hasMarked {
					ui.Box(c).Absolute().PassThrough().Inset(ui.Edge{}).Draw(func(cv *ui.Canvas, rect geom.RectF) {
						tx, ty := ctrl.overlayTextOrigin(rect)
						sx, sy := scrollCompensation()
						markCol := caretCol.WithAlpha(0.85)
						for _, mr := range buf.MarkedRects() {
							cv.FillRect(geom.RectF{
								X: tx + sx + mr.X,
								Y: ty + sy + mr.Y + max(mr.H-1.5, 0),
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
					sx, sy := scrollCompensation()
					ui.Box(c).Absolute().PassThrough().
						Pos(float32(sx+cr.X), float32(sy+cr.Y)).
						Size(ui.Px(cw), ui.Px(ch)).
						Bg(caretCol).
						Bind().Opacity(caretOpacity)
				}
			})
			renderEditContextMenu(c, ctrl, fieldRef, canCmd, runCmd, o.RenderContextMenu)
		})

	return h
}
