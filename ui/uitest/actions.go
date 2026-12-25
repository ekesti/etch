package uitest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	osinput "ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/sys/input"
	"ekesti.dev/etch/ui"
)

// EnvOverride selectively overrides fields of the surface input.Env in tests.
type EnvOverride struct {
	Dark          *bool
	RightToLeft   *bool
	HighContrast  *bool
	ReduceMotion  *bool
	Active        *bool
	Focused       *bool
	Occluded      *bool
	ShowsMaterial *bool
	TitleBar      *ui.TitleBar
	TextScale     *float64
	Scale         *float64
}

type timedEvent struct {
	delay time.Duration
	ev    Event
}

func (tv *TestRoot) sendTimed(steps ...timedEvent) EventOutcome {
	if tv == nil || tv.harness == nil {
		return 0
	}
	var out EventOutcome
	for _, s := range steps {
		tv.Advance(s.delay)
		out = tv.SendEvent(s.ev)
	}
	tv.StepFrame(16 * time.Millisecond)
	return out
}

func (tv *TestRoot) sendAndStep(evs ...Event) EventOutcome {
	steps := make([]timedEvent, len(evs))
	for i, ev := range evs {
		steps[i] = timedEvent{time.Millisecond, ev}
	}
	return tv.sendTimed(steps...)
}

// MoveTo moves the synthetic pointer to (x, y) in DIPs and steps one frame.
func (tv *TestRoot) MoveTo(x, y float64) { tv.sendAndStep(Event{Kind: PointerMove, X: x, Y: y}) }

func firstBtn(b []int) int {
	if len(b) > 0 {
		return b[0]
	}
	return 0
}

// Down dispatches a PointerDown event at (x, y) in DIPs (default button 0) and steps one frame.
func (tv *TestRoot) Down(x, y float64, button ...int) {
	btn := firstBtn(button)
	tv.sendAndStep(Event{Kind: PointerDown, X: x, Y: y, Button: btn, Buttons: 1 << uint(btn), Clicks: 1})
}

// Up dispatches a PointerUp event at (x, y) in DIPs (default button 0) and steps one frame.
func (tv *TestRoot) Up(x, y float64, button ...int) {
	tv.sendAndStep(Event{Kind: PointerUp, X: x, Y: y, Button: firstBtn(button), Clicks: 1})
}

// Hover moves the synthetic pointer onto the center of n and steps one frame.
func (tv *TestRoot) Hover(n Node) { cx, cy := n.Center(); tv.MoveTo(cx, cy) }

func (tv *TestRoot) clickButtonAt(x, y float64, btn int) {
	tv.sendTimed(
		timedEvent{time.Millisecond, Event{Kind: PointerMove, X: x, Y: y}},
		timedEvent{time.Millisecond, Event{Kind: PointerDown, X: x, Y: y, Button: btn, Buttons: 1 << uint(btn), Clicks: 1}},
		timedEvent{16 * time.Millisecond, Event{Kind: PointerUp, X: x, Y: y, Button: btn, Clicks: 1}},
	)
}

// ClickAt dispatches a primary mouse move, press, release, and frame step at (x, y) in DIPs.
func (tv *TestRoot) ClickAt(x, y float64) { tv.clickButtonAt(x, y, 0) }

// Click dispatches a primary click at the center of n.
func (tv *TestRoot) Click(n Node) { cx, cy := n.Center(); tv.ClickAt(cx, cy) }

// ClickTestID finds testID and clicks its center.
func (tv *TestRoot) ClickTestID(t testing.TB, testID string) {
	t.Helper()
	tv.Click(tv.MustFindByTestID(t, testID))
}

// RightClickAt dispatches a secondary mouse click (ButtonSecondary) at (x, y) in DIPs and steps one frame.
func (tv *TestRoot) RightClickAt(x, y float64) { tv.clickButtonAt(x, y, input.ButtonSecondary) }

// RightClick dispatches a secondary mouse click at the center of n.
func (tv *TestRoot) RightClick(n Node) { cx, cy := n.Center(); tv.RightClickAt(cx, cy) }

// DoubleClickAt dispatches two rapid primary clicks at (x, y) in DIPs.
func (tv *TestRoot) DoubleClickAt(x, y float64) {
	tv.sendTimed(
		timedEvent{time.Millisecond, Event{Kind: PointerMove, X: x, Y: y}},
		timedEvent{0, Event{Kind: PointerDown, X: x, Y: y, Button: 0, Buttons: 1, Clicks: 1}},
		timedEvent{16 * time.Millisecond, Event{Kind: PointerUp, X: x, Y: y, Button: 0, Clicks: 1}},
		timedEvent{32 * time.Millisecond, Event{Kind: PointerDown, X: x, Y: y, Button: 0, Buttons: 1, Clicks: 2}},
		timedEvent{16 * time.Millisecond, Event{Kind: PointerUp, X: x, Y: y, Button: 0, Clicks: 2}},
	)
}

// DoubleClick dispatches two rapid primary clicks at the center of n.
func (tv *TestRoot) DoubleClick(n Node) { cx, cy := n.Center(); tv.DoubleClickAt(cx, cy) }

// Drag presses at (fromX, fromY), interpolates pointer motion to (toX, toY), releases, and steps a frame.
func (tv *TestRoot) Drag(fromX, fromY, toX, toY float64) {
	if tv == nil || tv.harness == nil {
		return
	}
	steps := []timedEvent{
		{time.Millisecond, Event{Kind: PointerMove, X: fromX, Y: fromY}},
		{0, Event{Kind: PointerDown, X: fromX, Y: fromY, Button: 0, Buttons: 1, Clicks: 1}},
	}
	for i := 1; i <= 4; i++ {
		t := float64(i) / 4
		steps = append(steps, timedEvent{16 * time.Millisecond, Event{Kind: PointerMove, X: fromX + (toX-fromX)*t, Y: fromY + (toY-fromY)*t, Buttons: 1}})
	}
	tv.sendTimed(append(steps, timedEvent{time.Millisecond, Event{Kind: PointerUp, X: toX, Y: toY, Button: 0, Clicks: 1}})...)
}

// Scroll dispatches a smooth scroll wheel event at (x, y) and steps one frame.
func (tv *TestRoot) Scroll(x, y, dx, dy float64) {
	tv.sendAndStep(Event{Kind: PointerMove, X: x, Y: y}, Event{Kind: PointerScroll, X: x, Y: y, DX: dx, DY: dy, Precise: true})
}

func combineMods(mods []input.Modifiers) (m input.Modifiers) {
	for _, mod := range mods {
		m |= mod
	}
	return m
}

// KeyDown sends KeyPressed with optional modifier bitmasks and steps one frame.
func (tv *TestRoot) KeyDown(key input.Key, mods ...input.Modifiers) {
	m := combineMods(mods)
	tv.sendAndStep(Event{Kind: KeyPressed, Key: key, Mods: m, Text: printableASCIIKeyText(key, m)})
}

// KeyUp sends KeyReleased with optional modifier bitmasks and steps one frame.
func (tv *TestRoot) KeyUp(key input.Key, mods ...input.Modifiers) {
	tv.sendAndStep(Event{Kind: KeyReleased, Key: key, Mods: combineMods(mods)})
}

// PressKey sends KeyPressed, followed by TextInput for printable ASCII keys
// without shortcut modifiers, followed by KeyReleased, then steps one frame.
// Matching real OS dispatch, ui suppresses the TextInput automatically when
// KeyPressed was consumed by a key handler or window shortcut.
func (tv *TestRoot) PressKey(key input.Key, mods ...input.Modifiers) {
	m := combineMods(mods)
	txt := printableASCIIKeyText(key, m)
	steps := make([]timedEvent, 0, 3)
	steps = append(steps, timedEvent{time.Millisecond, Event{Kind: KeyPressed, Key: key, Mods: m, Text: txt}})
	if txt != "" {
		steps = append(steps, timedEvent{0, Event{Kind: TextInput, Text: txt}})
	}
	steps = append(steps, timedEvent{16 * time.Millisecond, Event{Kind: KeyReleased, Key: key, Mods: m}})
	tv.sendTimed(steps...)
}

var shiftedDigits = [10]byte{')', '!', '@', '#', '$', '%', '^', '&', '*', '('}

func printableASCIIKeyText(key input.Key, mods input.Modifiers) string {
	if mods&(input.ModCtrl|input.ModAlt|input.ModSuper) != 0 {
		return ""
	}
	shift := mods&input.ModShift != 0
	if key >= input.KeyA && key <= input.KeyZ {
		base := byte('a')
		if shift {
			base = 'A'
		}
		return string(base + byte(key-input.KeyA))
	}
	if key >= input.Key0 && key <= input.Key9 {
		d := key - input.Key0
		if shift {
			return string(shiftedDigits[d])
		}
		return string(byte('0') + byte(d))
	}
	switch key {
	case input.KeySpace:
		return " "
	case input.KeyMinus:
		if shift {
			return "_"
		}
		return "-"
	case input.KeyEqual:
		if shift {
			return "+"
		}
		return "="
	case input.KeyBracketLeft:
		if shift {
			return "{"
		}
		return "["
	case input.KeyBracketRight:
		if shift {
			return "}"
		}
		return "]"
	case input.KeyBackslash:
		if shift {
			return "|"
		}
		return "\\"
	case input.KeySemicolon:
		if shift {
			return ":"
		}
		return ";"
	case input.KeyQuote:
		if shift {
			return "\""
		}
		return "'"
	case input.KeyBackquote:
		if shift {
			return "~"
		}
		return "`"
	case input.KeyComma:
		if shift {
			return "<"
		}
		return ","
	case input.KeyPeriod:
		if shift {
			return ">"
		}
		return "."
	case input.KeySlash:
		if shift {
			return "?"
		}
		return "/"
	}
	return ""
}

func asciiRuneToKey(r rune) (input.Key, input.Modifiers, bool) {
	if r >= 'a' && r <= 'z' {
		return input.KeyA + input.Key(r-'a'), 0, true
	}
	if r >= 'A' && r <= 'Z' {
		return input.KeyA + input.Key(r-'A'), input.ModShift, true
	}
	if r >= '0' && r <= '9' {
		return input.Key0 + input.Key(r-'0'), 0, true
	}
	for i, ch := range shiftedDigits {
		if r == rune(ch) {
			return input.Key0 + input.Key(i), input.ModShift, true
		}
	}
	switch r {
	case ' ':
		return input.KeySpace, 0, true
	case '-':
		return input.KeyMinus, 0, true
	case '_':
		return input.KeyMinus, input.ModShift, true
	case '=':
		return input.KeyEqual, 0, true
	case '+':
		return input.KeyEqual, input.ModShift, true
	case '[':
		return input.KeyBracketLeft, 0, true
	case '{':
		return input.KeyBracketLeft, input.ModShift, true
	case ']':
		return input.KeyBracketRight, 0, true
	case '}':
		return input.KeyBracketRight, input.ModShift, true
	case '\\':
		return input.KeyBackslash, 0, true
	case '|':
		return input.KeyBackslash, input.ModShift, true
	case ';':
		return input.KeySemicolon, 0, true
	case ':':
		return input.KeySemicolon, input.ModShift, true
	case '\'':
		return input.KeyQuote, 0, true
	case '"':
		return input.KeyQuote, input.ModShift, true
	case '`':
		return input.KeyBackquote, 0, true
	case '~':
		return input.KeyBackquote, input.ModShift, true
	case ',':
		return input.KeyComma, 0, true
	case '<':
		return input.KeyComma, input.ModShift, true
	case '.':
		return input.KeyPeriod, 0, true
	case '>':
		return input.KeyPeriod, input.ModShift, true
	case '/':
		return input.KeySlash, 0, true
	case '?':
		return input.KeySlash, input.ModShift, true
	}
	return input.KeyUnknown, 0, false
}

// TypeText simulates typing s with realistic OS event sequencing: printable
// ASCII runes dispatch KeyPressed -> TextInput -> KeyReleased, while non-ASCII
// runes dispatch committed TextInput events, followed by one frame step.
func (tv *TestRoot) TypeText(s string) {
	if s == "" {
		tv.StepFrame(16 * time.Millisecond)
		return
	}
	steps := make([]timedEvent, 0, len(s)*3)
	for _, r := range s {
		ch := string(r)
		if key, mods, ok := asciiRuneToKey(r); ok {
			steps = append(steps,
				timedEvent{time.Millisecond, Event{Kind: KeyPressed, Key: key, Mods: mods, Text: ch}},
				timedEvent{0, Event{Kind: TextInput, Text: ch}},
				timedEvent{time.Millisecond, Event{Kind: KeyReleased, Key: key, Mods: mods}},
			)
		} else {
			steps = append(steps, timedEvent{time.Millisecond, Event{Kind: TextInput, Text: ch}})
		}
	}
	tv.sendTimed(steps...)
}

// TypeInto clicks the node matching testID to focus it and types s.
func (tv *TestRoot) TypeInto(t testing.TB, testID, s string) {
	t.Helper()
	n := tv.MustFindByTestID(t, testID)
	tv.Click(n)
	tv.TypeText(s)
}

func (tv *TestRoot) Focus(key ui.NodeKey) {
	if tv != nil && tv.view != nil {
		tv.view.Dev().FocusKey(key)
		tv.StepFrame(16 * time.Millisecond)
	}
}
func (tv *TestRoot) FocusTestID(t testing.TB, testID string) {
	t.Helper()
	tv.Focus(tv.MustFindByTestID(t, testID).Key)
}
func (tv *TestRoot) Tab(shift bool) {
	if shift {
		tv.PressKey(input.KeyTab, input.ModShift)
		return
	}
	tv.PressKey(input.KeyTab)
}
func (tv *TestRoot) SetAccessibility(on bool) {
	if tv != nil && tv.harness != nil {
		tv.harness.SetAccessibility(on)
		tv.StepFrame(16 * time.Millisecond)
	}
}
func (tv *TestRoot) AccessTree() *AccessTree { return tv.ensureAccessSynced() }
func (tv *TestRoot) Announcements() []string {
	if tv == nil {
		return nil
	}
	return tv.harness.Announcements()
}
func (tv *TestRoot) Alerts() []string {
	if tv == nil {
		return nil
	}
	return tv.harness.Alerts()
}
func (tv *TestRoot) ClearAnnouncements() {
	if tv != nil && tv.harness != nil {
		tv.harness.ClearAnnouncements()
	}
}
func (tv *TestRoot) DispatchAccessAction(id uint64, action input.AccessActionKind) EventOutcome {
	return tv.sendAndStep(Event{Kind: AccessAction, ID: id, Action: action})
}

func applyEnvField[T any](ovVal *T, saved **T, dst *T, mask *osinput.EnvMask, bit osinput.EnvMask) {
	if ovVal != nil {
		v := *ovVal
		*saved = &v
	}
	if *saved != nil {
		*dst = **saved
		*mask |= bit
	}
}

// OverrideEnv applies dev environment overrides to the surface and steps one frame.
func (tv *TestRoot) OverrideEnv(ov EnvOverride) {
	if tv == nil || tv.harness == nil || tv.harness.surface == nil {
		return
	}
	h := tv.harness
	if !h.hasBaseEnv {
		h.baseEnv = h.surface.Env()
		h.hasBaseEnv = true
	}
	env := h.baseEnv
	env.AccessibilityOn = h.surface.AccessibilityOn()
	var mask osinput.EnvMask
	applyEnvField(ov.Dark, &h.override.Dark, &env.Dark, &mask, osinput.EnvDark)
	applyEnvField(ov.RightToLeft, &h.override.RightToLeft, &env.RightToLeft, &mask, osinput.EnvRightToLeft)
	applyEnvField(ov.HighContrast, &h.override.HighContrast, &env.Preferences.HighContrast, &mask, osinput.EnvPreferences)
	applyEnvField(ov.ReduceMotion, &h.override.ReduceMotion, &env.Preferences.ReduceMotion, &mask, osinput.EnvPreferences)
	applyEnvField(ov.Active, &h.override.Active, &env.Active, &mask, osinput.EnvActive)
	applyEnvField(ov.Focused, &h.override.Focused, &env.Focused, &mask, osinput.EnvFocused)
	applyEnvField(ov.Occluded, &h.override.Occluded, &env.Occluded, &mask, osinput.EnvOccluded)
	applyEnvField(ov.ShowsMaterial, &h.override.ShowsMaterial, &env.ShowsMaterial, &mask, osinput.EnvVibrancy)
	if ov.TitleBar != nil {
		tb := *ov.TitleBar
		h.override.TitleBar = &tb
	}
	if h.override.TitleBar != nil {
		tb := *h.override.TitleBar
		env.TitleBar = osinput.TitleBar{Height: tb.Height, Left: tb.Left, Right: tb.Right, Bottom: tb.Bottom}
		mask |= osinput.EnvTitleBar
	}
	applyEnvField(ov.TextScale, &h.override.TextScale, &env.Preferences.TextScale, &mask, osinput.EnvPreferences)
	applyEnvField(ov.Scale, &h.override.Scale, &env.Scale, &mask, osinput.EnvScale)
	h.surface.SetEnv(env, mask)
	if env.Scale > 0 && float32(env.Scale) != h.scale {
		h.syncScale(float32(env.Scale))
	}
	h.pending.Store(true)
	tv.StepFrame(16 * time.Millisecond)
}

// SetDark toggles dark-mode environment override and steps one frame.
func (tv *TestRoot) SetDark(dark bool) { tv.OverrideEnv(EnvOverride{Dark: &dark}) }

// SetRTL toggles right-to-left environment override and steps one frame.
func (tv *TestRoot) SetRTL(rtl bool) { tv.OverrideEnv(EnvOverride{RightToLeft: &rtl}) }

// SetTextScale sets the accessibility text scale override and steps one frame.
func (tv *TestRoot) SetTextScale(scale float64) { tv.OverrideEnv(EnvOverride{TextScale: &scale}) }

// SetHighContrast toggles the high-contrast accessibility preference override and steps one frame.
func (tv *TestRoot) SetHighContrast(hc bool) { tv.OverrideEnv(EnvOverride{HighContrast: &hc}) }

// ResetEnvOverrides clears all surface environment overrides and steps one frame.
func (tv *TestRoot) ResetEnvOverrides() {
	if tv == nil || tv.harness == nil || tv.harness.surface == nil {
		return
	}
	h := tv.harness
	h.override = EnvOverride{}
	if h.hasBaseEnv {
		env := h.baseEnv
		env.AccessibilityOn = h.surface.AccessibilityOn()
		h.surface.SetEnv(env, osinput.EnvAll)
		if env.Scale > 0 && float32(env.Scale) != h.scale {
			h.syncScale(float32(env.Scale))
		}
	}
	h.pending.Store(true)
	tv.StepFrame(16 * time.Millisecond)
}

// WaitTasksCtx drives frames until all ui.Task goroutines on tv finish and animations settle, or ctx expires.
func (tv *TestRoot) WaitTasksCtx(ctx context.Context) error {
	if tv == nil || tv.view == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		tv.StepFrame(16 * time.Millisecond)
		if tv.view.ActiveTasks() == 0 {
			tv.Settle(30)
			if tv.view.ActiveTasks() == 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("uitest WaitTasksCtx (%d active tasks): %w", tv.view.ActiveTasks(), ctx.Err())
		case <-ticker.C:
		}
	}
}

func (tv *TestRoot) WaitFor(t testing.TB, timeout time.Duration, pred func() bool) {
	t.Helper()
	if pred == nil {
		return
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline, ticker := time.Now().Add(timeout), time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		tv.StepFrame(16 * time.Millisecond)
		if pred() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("uitest.WaitFor: condition remained false after %s", timeout)
		}
		<-ticker.C
	}
}
func (tv *TestRoot) WaitTasks(t testing.TB, timeout time.Duration) {
	t.Helper()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := tv.WaitTasksCtx(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// LookUp dispatches a PointerLookUp event at (x, y) and steps one frame.
func (tv *TestRoot) LookUp(x, y float64) { tv.sendAndStep(Event{Kind: PointerLookUp, X: x, Y: y}) }

// Zoom dispatches a PointerZoom event with multiplicative scale factor at (x, y)
// (with optional modifier bitmasks) and steps one frame.
func (tv *TestRoot) Zoom(x, y, scale float64, mods ...input.Modifiers) EventOutcome {
	return tv.sendAndStep(Event{Kind: PointerZoom, X: x, Y: y, Scale: scale, Mods: combineMods(mods)})
}
