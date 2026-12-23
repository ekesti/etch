package ui

import (
	"unicode/utf16"

	"ekesti.dev/etch/gfx/geom"
	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/input"
)

type TextInputOpts struct {
	Client                       input.TextInputClient
	Purpose                      input.TextInputPurpose
	NoInputMethod, CaretInWindow bool
}

type viewTextInputClient struct {
	input.TextInputClient
	v         *Root
	node      liveNode
	translate bool
}

func (c *viewTextInputClient) ReplaceText(r *input.TextRange, text string) {
	if c.v != nil && !c.v.detached.Load() {
		target := c.v.liveID(c.node)
		if target == 0 {
			target = c.v.defaultKeyTarget()
		}
		ev := osinput.SurfaceEvent{Kind: osinput.TextInput, Text: text}
		if r != nil {
			ev.Replace, ev.From, ev.To = true, r.Start, r.End
		}
		if _, prevented := c.v.dispatchInputPath(target, ev, false); prevented {
			c.v.SyncTextInput()
			return
		}
	}
	c.TextInputClient.ReplaceText(r, text)
	c.v.SyncTextInput()
}
func (c *viewTextInputClient) SetMarkedText(r *input.TextRange, text string, sel input.TextRange) {
	c.TextInputClient.SetMarkedText(r, text, sel)
	c.v.SyncTextInput()
}
func (c *viewTextInputClient) UnmarkText() {
	c.TextInputClient.UnmarkText()
	c.v.SyncTextInput()
}
func (c *viewTextInputClient) worldOff() (float64, float64) {
	if c.translate && c.v != nil {
		if id := c.v.liveID(c.node); id != 0 {
			wx, wy := c.v.nodeWorldOrigin(id)
			return float64(wx), float64(wy)
		}
	}
	return 0, 0
}
func (c *viewTextInputClient) BoundsForRange(r input.TextRange) (geom.RectF, input.TextRange, bool) {
	rect, actual, ok := c.TextInputClient.BoundsForRange(r)
	if !ok {
		return rect, actual, false
	}
	if c.translate && c.v != nil {
		id := c.v.liveID(c.node)
		if id == 0 {
			return geom.RectF{}, input.TextRange{}, false
		}
		if c.v.surf != nil {
			if pr, okP := c.v.surf.ProjectNodeRect(uint64(id), c.node.gen, rect); okP {
				return pr, actual, true
			}
		}
		ox, oy := c.worldOff()
		rect.X, rect.Y = rect.X+ox, rect.Y+oy
	}
	return rect, actual, true
}
func (c *viewTextInputClient) IndexForPoint(x, y float64) (int, bool) {
	lx, ly := x, y
	if c.translate && c.v != nil {
		id := c.v.liveID(c.node)
		if id == 0 {
			return 0, false
		}
		if c.v.surf != nil {
			if wx, wy, okW := c.v.surf.WorldToLocalNode(uint64(id), x, y); okW {
				lx, ly = wx, wy
				return c.TextInputClient.IndexForPoint(lx, ly)
			}
		}
		ox, oy := c.worldOff()
		lx, ly = x-ox, y-oy
	}
	return c.TextInputClient.IndexForPoint(lx, ly)
}

func (c *Ctx) SyncTextInput() {
	if c != nil {
		c.v.SyncTextInput()
	}
}
func (v *Root) SyncTextInput() {
	if v != nil && !v.detached.Load() {
		v.syncTextInput()
	}
}

func (v *Root) pushSurfaceTextInput(st input.TextInputState) {
	if v == nil || v.surf == nil {
		return
	}
	if v.hasLastTextInput && st == v.lastTextInput {
		return
	}
	v.lastTextInput, v.hasLastTextInput = st, true
	v.surf.SetTextInput(st)
}

func finalizeStrandedMarkedText(prevClient input.TextInputClient) {
	if prevClient == nil {
		return
	}
	if _, marked := prevClient.MarkedRange(); marked {
		// Invoke unwrapped client directly (never viewTextInputClient) to avoid re-entering SyncTextInput.
		prevClient.UnmarkText()
	}
}

func (v *Root) prevRawIMEClient() input.TextInputClient {
	if v.imeClient != nil {
		return v.imeClient.TextInputClient
	}
	if prevID := v.liveID(v.imeNode); prevID != 0 {
		return v.textInputs[prevID].Client
	}
	return nil
}

func (v *Root) clearTextInputState() {
	if !v.imeActive && (!v.hasLastTextInput || !v.lastTextInput.Active) {
		return
	}
	prevRaw := v.prevRawIMEClient()
	v.imeActive, v.imeNode, v.imeClient = false, liveNode{}, nil
	v.imeComp.Reset()
	// Native-first IME blur teardown: let OS backends (Darwin discardMarkedText,
	// Linux retireStaleIMEClient, Windows CPS_CANCEL) finalize first, then clean up
	// only if marked text remains stranded (e.g. headless/synthetic compositions).
	v.pushSurfaceTextInput(input.TextInputState{Active: false})
	finalizeStrandedMarkedText(prevRaw)
}

func (v *Root) syncTextInput() {
	if v == nil || v.surf == nil || v.detached.Load() {
		return
	}
	if !v.windowFocused {
		v.clearTextInputState()
		return
	}
	id := v.focusedID()
	opts, ok := v.textInputs[id]
	if id == 0 || !v.isNodeFocusable(id) || !ok || (opts.Client == nil && !opts.NoInputMethod) {
		v.clearTextInputState()
		return
	}
	node := v.focused
	prevNode := v.imeNode
	prevRaw := v.prevRawIMEClient()
	if prevNode != node {
		v.imeComp.Reset()
	}
	if opts.Client == nil {
		v.imeActive, v.imeNode, v.imeClient = true, node, nil
		v.pushSurfaceTextInput(input.TextInputState{Active: true, Purpose: opts.Purpose, NoInputMethod: true})
		if prevRaw != nil {
			finalizeStrandedMarkedText(prevRaw)
		}
		return
	}
	client := opts.Client
	tc := osinput.ClientTextContext(client)
	caretIdx := max(0, client.Selection().Caret())
	caretFallback := geom.RectF{W: 1, H: max(14, float64(v.box(id).Rect[3]))}
	caretRect, _, okBounds := client.BoundsForRange(input.TextRange{Start: caretIdx, End: caretIdx})
	if !okBounds {
		caretRect = caretFallback
	}
	if !opts.CaretInWindow {
		if pr, okP := v.surf.ProjectNodeRect(uint64(id), node.gen, caretRect); okP {
			caretRect = pr
		} else {
			wx, wy := v.nodeWorldOrigin(id)
			caretRect.X, caretRect.Y = caretRect.X+float64(wx), caretRect.Y+float64(wy)
		}
	}
	switched := prevNode != node || (prevRaw != nil && prevRaw != client)
	v.imeActive, v.imeNode = true, node
	wantTranslate := !opts.CaretInWindow
	if v.imeClient == nil || v.imeClient.node != node || v.imeClient.TextInputClient != client || v.imeClient.translate != wantTranslate {
		v.imeClient = &viewTextInputClient{TextInputClient: client, v: v, node: node, translate: wantTranslate}
	}
	v.pushSurfaceTextInput(input.TextInputState{Active: true, Purpose: opts.Purpose, Caret: caretRect, Text: tc.Text, Start: tc.Start, End: tc.End, Client: v.imeClient, NoInputMethod: opts.NoInputMethod})
	if switched && prevRaw != client {
		finalizeStrandedMarkedText(prevRaw)
	}
}

func (v *Root) focusedTextClient() (input.TextInputClient, bool) {
	id := v.focusedID()
	if id == 0 || !v.isNodeFocusable(id) {
		return nil, false
	}
	opts, ok := v.textInputs[id]
	return opts.Client, ok && opts.Client != nil
}

func surfaceReplaceRange(ev osinput.SurfaceEvent) *input.TextRange {
	if !ev.Replace {
		return nil
	}
	r := input.TextRange{Start: ev.From, End: ev.To}
	return &r
}

func (v *Root) handleTextInputIME(ev osinput.SurfaceEvent) bool {
	client, ok := v.focusedTextClient()
	if !ok {
		return false
	}
	v.imeComp.Replace(client, surfaceReplaceRange(ev), ev.Text)
	v.syncTextInput()
	return true
}

func runeOffsetToUTF16(s string, runeOff int) int {
	u, i := 0, 0
	for _, r := range s {
		if i >= runeOff {
			break
		}
		u += max(utf16.RuneLen(r), 1)
		i++
	}
	return u
}

func (v *Root) handleTextCompositionIME(ev osinput.SurfaceEvent) bool {
	client, ok := v.focusedTextClient()
	if !ok {
		return false
	}
	if ev.Canceled {
		v.imeComp.Cancel(client)
	} else if ev.Text == "" {
		v.imeComp.End(client)
	} else {
		v.imeComp.Reset()
		s16, e16 := runeOffsetToUTF16(ev.Text, ev.CompositionSelStart), runeOffsetToUTF16(ev.Text, ev.CompositionSelEnd)
		if s16 == 0 && e16 == 0 && ev.Caret > 0 {
			c16 := runeOffsetToUTF16(ev.Text, ev.Caret)
			s16, e16 = c16, c16
		}
		client.SetMarkedText(surfaceReplaceRange(ev), ev.Text, input.TextRange{Start: s16, End: e16})
	}
	v.syncTextInput()
	return true
}
