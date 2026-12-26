package ctl

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
)

// NodeTargetCandidate mirrors ui.DevNodeInfo JSON fields for selector resolution
// across both standalone ui.View and LiveHost upstream tree queries.
type NodeTargetCandidate struct {
	ID           uint64 `json:"id"`
	Kind         string `json:"kind,omitempty"`
	Bounds       Rect   `json:"bounds"`
	ScreenBounds Rect   `json:"screen_bounds,omitzero"`
	VisibleRect  Rect   `json:"visible_rect,omitzero"`
	Visible      bool   `json:"visible"`
	Disabled     bool   `json:"disabled,omitzero"`
	Text         string `json:"text,omitempty"`
	TestID       string `json:"test_id,omitempty"`
	Label        string `json:"label,omitempty"`
}

// InputExecDeps connects ExecuteInputCommand to either LiveHost (Process A) or
// a standalone ui.View / Window (Process B).
type InputExecDeps struct {
	Dispatch        func(ev driver.SurfaceEvent) (driver.EventOutcome, error)
	Nodes           func() ([]NodeTargetCandidate, error)
	Viewport        func() (w, h float64)
	TryMenuShortcut func(k input.Key, mods input.Modifiers, roles bool) bool
	HandleLog       func(args []string, rawArgs string) (any, error)
	Now             func() time.Duration
}

// ExecuteInputCommand parses and executes `input <click|rclick|dblclick|hover|type|key|scroll|drag|log> ...`
// identically for both Live Mode and Standalone Mode.
func ExecuteInputCommand(args []string, rawArgs string, deps InputExecDeps) (any, error) {
	if len(args) == 0 || strings.EqualFold(args[0], "log") || strings.HasPrefix(args[0], "--limit") {
		if deps.HandleLog != nil {
			return deps.HandleLog(args, rawArgs)
		}
		return ExplainInputResult{Events: []InputEventRecord{}}, nil
	}
	if _, err := strconv.Atoi(args[0]); err == nil {
		if deps.HandleLog != nil {
			return deps.HandleLog(args, rawArgs)
		}
		return ExplainInputResult{Events: []InputEventRecord{}}, nil
	}
	if deps.Dispatch == nil {
		return nil, errors.New("input: event dispatcher unavailable")
	}

	nowFn := deps.Now
	if nowFn == nil {
		nowFn = driver.MonotonicNow
	}
	var lastTS time.Duration
	nextTS := func(step time.Duration) time.Duration {
		ts := nowFn()
		if ts <= 0 {
			ts = time.Millisecond
		}
		if lastTS > 0 && ts < lastTS+step {
			ts = lastTS + step
		}
		lastTS = ts
		return ts
	}

	tokens := splitInputTokens(rawArgs)
	if len(tokens) == 0 {
		tokens = args
	}
	op := strings.ToLower(tokens[0])
	opArgs := tokens[1:]

	switch op {
	case "click", "rclick", "dblclick", "hover", "move":
		x, y, match, err := resolvePointOrSelector(op, opArgs, deps.Nodes)
		if err != nil {
			return nil, err
		}
		btn := input.ButtonPrimary
		if op == "rclick" {
			btn = input.ButtonSecondary
		}
		evs := []driver.SurfaceEvent{
			{Kind: input.PointerMove, X: x, Y: y, Timestamp: nextTS(time.Millisecond)},
		}
		if op != "hover" && op != "move" {
			evs = append(evs,
				driver.SurfaceEvent{Kind: input.PointerDown, X: x, Y: y, Button: btn, Buttons: 1 << btn, Clicks: 1, Timestamp: nextTS(time.Millisecond)},
				driver.SurfaceEvent{Kind: input.PointerUp, X: x, Y: y, Button: btn, Clicks: 1, Timestamp: nextTS(time.Millisecond)},
			)
		}
		if op == "dblclick" {
			evs = append(evs,
				driver.SurfaceEvent{Kind: input.PointerDown, X: x, Y: y, Button: btn, Buttons: 1 << btn, Clicks: 2, Timestamp: nextTS(20 * time.Millisecond)},
				driver.SurfaceEvent{Kind: input.PointerUp, X: x, Y: y, Button: btn, Clicks: 2, Timestamp: nextTS(time.Millisecond)},
			)
		}
		out, derr := dispatchAll(deps.Dispatch, evs)
		if derr != nil {
			return nil, derr
		}
		res := InputActionResult{
			Action:  op,
			X:       float32(x),
			Y:       float32(y),
			Events:  len(evs),
			Outcome: OutcomeLabel(out),
		}
		if match != nil {
			res.NodeID = match.NodeID
			res.TestID = match.TestID
		}
		return res, nil

	case "scroll":
		x, y, dx, dy, match, err := parseScrollArgs(opArgs, deps.Nodes, deps.Viewport)
		if err != nil {
			return nil, err
		}
		evs := []driver.SurfaceEvent{
			{Kind: input.PointerMove, X: x, Y: y, Timestamp: nextTS(time.Millisecond)},
			{Kind: input.PointerScroll, X: x, Y: y, DX: dx, DY: dy, Timestamp: nextTS(time.Millisecond)},
		}
		out, derr := dispatchAll(deps.Dispatch, evs)
		if derr != nil {
			return nil, derr
		}
		res := InputActionResult{
			Action:  op,
			X:       float32(x),
			Y:       float32(y),
			DX:      float32(dx),
			DY:      float32(dy),
			Events:  len(evs),
			Outcome: OutcomeLabel(out),
		}
		if match != nil {
			res.NodeID = match.NodeID
			res.TestID = match.TestID
		}
		return res, nil

	case "drag":
		x1, y1, x2, y2, steps, match, err := parseDragArgs(opArgs, deps.Nodes)
		if err != nil {
			return nil, err
		}
		evs := make([]driver.SurfaceEvent, 0, steps+3)
		evs = append(evs,
			driver.SurfaceEvent{Kind: input.PointerMove, X: x1, Y: y1, Timestamp: nextTS(time.Millisecond)},
			driver.SurfaceEvent{Kind: input.PointerDown, X: x1, Y: y1, Button: input.ButtonPrimary, Buttons: 1 << input.ButtonPrimary, Clicks: 1, Timestamp: nextTS(time.Millisecond)},
		)
		for i := 1; i <= steps; i++ {
			t := float64(i) / float64(steps)
			px := x1 + (x2-x1)*t
			py := y1 + (y2-y1)*t
			evs = append(evs, driver.SurfaceEvent{
				Kind:      input.PointerMove,
				X:         px,
				Y:         py,
				Button:    input.ButtonPrimary,
				Buttons:   1 << input.ButtonPrimary,
				Timestamp: nextTS(8 * time.Millisecond),
			})
		}
		evs = append(evs, driver.SurfaceEvent{
			Kind:      input.PointerUp,
			X:         x2,
			Y:         y2,
			Button:    input.ButtonPrimary,
			Clicks:    1,
			Timestamp: nextTS(time.Millisecond),
		})
		out, derr := dispatchAll(deps.Dispatch, evs)
		if derr != nil {
			return nil, derr
		}
		res := InputActionResult{
			Action:  op,
			X:       float32(x2),
			Y:       float32(y2),
			DX:      float32(x2 - x1),
			DY:      float32(y2 - y1),
			Events:  len(evs),
			Outcome: OutcomeLabel(out),
		}
		if match != nil {
			res.NodeID = match.NodeID
			res.TestID = match.TestID
		}
		return res, nil

	case "key":
		if len(opArgs) < 1 {
			return nil, errors.New("usage: input key <spec>")
		}
		spec := opArgs[0]
		k, mods, err := ParseKeySpec(spec)
		if err != nil {
			return nil, fmt.Errorf("input key: %w", err)
		}
		if mods != 0 && deps.TryMenuShortcut != nil && deps.TryMenuShortcut(k, mods, false) {
			return InputActionResult{Action: op, Key: spec, Events: 1, Outcome: OutcomeLabel(driver.OutcomeHandled)}, nil
		}
		code := KeyCodeForKey(k)
		txt := PrintableKeyText(k, mods)
		downEv := driver.SurfaceEvent{
			Kind:        input.KeyPressed,
			Key:         k,
			PhysicalKey: k,
			Code:        code,
			Mods:        mods,
			Text:        txt,
			Timestamp:   nextTS(time.Millisecond),
		}
		downOut, derr := deps.Dispatch(downEv)
		if derr != nil {
			return nil, derr
		}
		evCount := 1
		bestOut := downOut
		// When a printable key is not consumed as a command/shortcut, synthesize the
		// accompanying TextInput event (just like OS WM_CHAR / insertText:) so IME-backed
		// text controls insert the character.
		if txt != "" && mods&(input.ModCtrl|input.ModSuper|input.ModAlt) == 0 && downOut != driver.OutcomeHandled {
			txtEv := driver.SurfaceEvent{
				Kind:      input.TextInput,
				Text:      txt,
				Timestamp: nextTS(time.Millisecond),
			}
			tOut, terr := deps.Dispatch(txtEv)
			if terr != nil {
				return nil, terr
			}
			evCount++
			bestOut = mergeOutcome(bestOut, tOut)
		}
		upEv := driver.SurfaceEvent{
			Kind:        input.KeyReleased,
			Key:         k,
			PhysicalKey: k,
			Code:        code,
			Mods:        mods,
			Timestamp:   nextTS(time.Millisecond),
		}
		upOut, uerr := deps.Dispatch(upEv)
		if uerr != nil {
			return nil, uerr
		}
		evCount++
		bestOut = mergeOutcome(bestOut, upOut)
		if !bestOut.Consumed() && mods != 0 && deps.TryMenuShortcut != nil && deps.TryMenuShortcut(k, mods, true) {
			bestOut = driver.OutcomeHandled
		}
		return InputActionResult{Action: op, Key: spec, Events: evCount, Outcome: OutcomeLabel(bestOut)}, nil

	case "type":
		text := extractTypeText(rawArgs, opArgs)
		if text == "" {
			return nil, errors.New("usage: input type <text>")
		}
		evs := SynthesizeTypeEvents(text, nextTS)
		out, derr := dispatchAll(deps.Dispatch, evs)
		if derr != nil {
			return nil, derr
		}
		return InputActionResult{Action: op, Text: text, Events: len(evs), Outcome: OutcomeLabel(out)}, nil

	default:
		return nil, fmt.Errorf("unknown input op %q (expected click|rclick|dblclick|hover|type|key|scroll|drag|log)", tokens[0])
	}
}

// SynthesizeTypeEvents builds realistic OS-order keyboard + text input events for text:
//   - Printable ASCII runes emit KeyPressed -> TextInput -> KeyReleased (matching WM_KEYDOWN/WM_CHAR/WM_KEYUP
//     so both IME TextInputClient controls and OnKeyDown editors receive each character once without duplicates).
//   - '\n'/'\r' emit KeyEnter and '\t' emits KeyTab.
//   - Consecutive non-ASCII runes (CJK, emoji, etc.) emit a single TextInput event.
func SynthesizeTypeEvents(text string, nextTS func(time.Duration) time.Duration) []driver.SurfaceEvent {
	if nextTS == nil {
		var ts time.Duration
		nextTS = func(step time.Duration) time.Duration {
			ts += max(step, time.Millisecond)
			return ts
		}
	}
	var evs []driver.SurfaceEvent
	var nonASCII strings.Builder
	flushNonASCII := func() {
		if nonASCII.Len() == 0 {
			return
		}
		evs = append(evs, driver.SurfaceEvent{
			Kind:      input.TextInput,
			Text:      nonASCII.String(),
			Timestamp: nextTS(time.Millisecond),
		})
		nonASCII.Reset()
	}
	for _, r := range text {
		switch r {
		case '\n', '\r':
			flushNonASCII()
			evs = append(evs,
				driver.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyEnter, PhysicalKey: input.KeyEnter, Code: input.CodeEnter, Timestamp: nextTS(time.Millisecond)},
				driver.SurfaceEvent{Kind: input.KeyReleased, Key: input.KeyEnter, PhysicalKey: input.KeyEnter, Code: input.CodeEnter, Timestamp: nextTS(time.Millisecond)},
			)
		case '\t':
			flushNonASCII()
			evs = append(evs,
				driver.SurfaceEvent{Kind: input.KeyPressed, Key: input.KeyTab, PhysicalKey: input.KeyTab, Code: input.CodeTab, Timestamp: nextTS(time.Millisecond)},
				driver.SurfaceEvent{Kind: input.KeyReleased, Key: input.KeyTab, PhysicalKey: input.KeyTab, Code: input.CodeTab, Timestamp: nextTS(time.Millisecond)},
			)
		default:
			if k, mods, ok := KeyForASCII(r); ok {
				flushNonASCII()
				code := KeyCodeForKey(k)
				s := string(r)
				evs = append(evs,
					driver.SurfaceEvent{Kind: input.KeyPressed, Key: k, PhysicalKey: k, Code: code, Mods: mods, Text: s, Timestamp: nextTS(time.Millisecond)},
					driver.SurfaceEvent{Kind: input.TextInput, Text: s, Timestamp: nextTS(time.Millisecond)},
					driver.SurfaceEvent{Kind: input.KeyReleased, Key: k, PhysicalKey: k, Code: code, Mods: mods, Timestamp: nextTS(time.Millisecond)},
				)
			} else {
				nonASCII.WriteRune(r)
			}
		}
	}
	flushNonASCII()
	return evs
}

func dispatchAll(fn func(driver.SurfaceEvent) (driver.EventOutcome, error), evs []driver.SurfaceEvent) (driver.EventOutcome, error) {
	best := driver.OutcomeIgnored
	for _, ev := range evs {
		out, err := fn(ev)
		if err != nil {
			return best, err
		}
		best = mergeOutcome(best, out)
	}
	return best, nil
}

func mergeOutcome(a, b driver.EventOutcome) driver.EventOutcome {
	rank := func(o driver.EventOutcome) int {
		switch o {
		case driver.OutcomeHandled:
			return 3
		case driver.OutcomeTextInput:
			return 2
		case driver.OutcomeDeferred:
			return 1
		default:
			return 0
		}
	}
	if rank(b) >= rank(a) {
		return b
	}
	return a
}

// OutcomeLabel formats a driver.EventOutcome into the canonical ctl string.
func OutcomeLabel(o driver.EventOutcome) string {
	switch o {
	case driver.OutcomeHandled:
		return "handled"
	case driver.OutcomeTextInput:
		return "text_input"
	case driver.OutcomeDeferred:
		return "deferred"
	default:
		return "ignored"
	}
}

// SurfaceEventKindLabel maps driver.SurfaceEventKind into a human-readable log label.
func SurfaceEventKindLabel(k input.SurfaceEventKind) string {
	switch k {
	case input.PointerMove:
		return "pointer_move"
	case input.PointerDown:
		return "pointer_down"
	case input.PointerUp:
		return "pointer_up"
	case input.PointerCancel:
		return "pointer_cancel"
	case input.PointerLeave:
		return "pointer_leave"
	case input.PointerLookUp:
		return "pointer_lookup"
	case input.PointerScroll:
		return "pointer_scroll"
	case input.KeyPressed:
		return "key_down"
	case input.KeyReleased:
		return "key_up"
	case input.ModifiersChanged:
		return "modifiers"
	case input.TextInput:
		return "text_input"
	case input.TextComposition:
		return "text_composition"
	case input.SurfaceFocus:
		return "focus"
	case input.SurfaceBlur:
		return "blur"
	case input.SurfaceCommand:
		return "command"
	default:
		return fmt.Sprintf("event#%d", k)
	}
}

// ParseKeySpec parses a key/chord specification such as "Enter", "Ctrl+n", "primary+s",
// "cmd+shift+k", "CmdOrCtrl+N", or "ctrl++".
func ParseKeySpec(spec string) (input.Key, input.Modifiers, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return input.KeyUnknown, 0, errors.New("empty key spec")
	}
	var parts []string
	if spec == "+" {
		parts = []string{"+"}
	} else if strings.HasSuffix(spec, "++") {
		prefix := strings.TrimSuffix(spec, "++")
		if prefix != "" {
			parts = strings.Split(prefix, "+")
		}
		parts = append(parts, "+")
	} else {
		parts = strings.Split(spec, "+")
	}
	var mods input.Modifiers
	keyPart := strings.TrimSpace(parts[len(parts)-1])
	for _, raw := range parts[:len(parts)-1] {
		p := strings.ToLower(strings.TrimSpace(raw))
		switch p {
		case "":
		case "cmd", "super", "meta", "command", "win":
			mods |= input.ModSuper
		case "ctrl", "control":
			mods |= input.ModCtrl
		case "shift":
			mods |= input.ModShift
		case "alt", "opt", "option":
			mods |= input.ModAlt
		case "primary", "mod", "cmdorctrl", "commandorcontrol":
			if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
				mods |= input.ModSuper
			} else {
				mods |= input.ModCtrl
			}
		default:
			return input.KeyUnknown, 0, fmt.Errorf("unknown modifier %q in %q", raw, spec)
		}
	}
	k, ok := resolveNamedKey(keyPart)
	if !ok {
		return input.KeyUnknown, 0, fmt.Errorf("unknown key %q", keyPart)
	}
	return k, mods, nil
}

func resolveNamedKey(keyPart string) (input.Key, bool) {
	if k, ok := input.KeyNamed(keyPart); ok {
		return k, true
	}
	switch strings.ToLower(strings.TrimSpace(keyPart)) {
	case "+", "plus":
		return input.KeyEqual, true
	case "spacebar":
		return input.KeySpace, true
	case "pgup":
		return input.KeyPageUp, true
	case "pgdn":
		return input.KeyPageDown, true
	case "bs":
		return input.KeyBackspace, true
	}
	return input.KeyUnknown, false
}

// MatchMenuShortcut searches menus for an enabled, visible item whose Accelerator matches (k, mods).
// When roles is false, only non-role items are matched; when roles is true, only role items are matched.
func MatchMenuShortcut(menus []*driver.Menu, k input.Key, mods input.Modifiers, roles bool) (int, bool) {
	var walk func(m *driver.Menu) (int, bool)
	walk = func(m *driver.Menu) (int, bool) {
		if m == nil {
			return 0, false
		}
		for _, it := range m.Items {
			if it == nil || !it.Visible {
				continue
			}
			if it.Submenu != nil {
				if id, ok := walk(it.Submenu); ok {
					return id, true
				}
			}
			if !it.Enabled || it.Accelerator == "" || it.ID == 0 {
				continue
			}
			isRole := it.Role != ""
			if isRole != roles {
				continue
			}
			ak, amods, err := ParseKeySpec(it.Accelerator)
			if err == nil && ak == k && amods == mods {
				return it.ID, true
			}
		}
		return 0, false
	}
	for _, m := range menus {
		if id, ok := walk(m); ok {
			return id, true
		}
	}
	return 0, false
}

// KeyCodeForKey returns the standard US ANSI USB HID KeyCode for a logical Key.
func KeyCodeForKey(k input.Key) input.KeyCode {
	if k >= input.KeyA && k <= input.KeyZ {
		return input.CodeKeyA + input.KeyCode(k-input.KeyA)
	}
	if k >= input.Key1 && k <= input.Key9 {
		return input.CodeDigit1 + input.KeyCode(k-input.Key1)
	}
	if k == input.Key0 {
		return input.CodeDigit0
	}
	if k >= input.KeyF1 && k <= input.KeyF12 {
		return input.CodeF1 + input.KeyCode(k-input.KeyF1)
	}
	switch k {
	case input.KeyEnter:
		return input.CodeEnter
	case input.KeyEscape:
		return input.CodeEscape
	case input.KeyBackspace:
		return input.CodeBackspace
	case input.KeyTab:
		return input.CodeTab
	case input.KeySpace:
		return input.CodeSpace
	case input.KeyMinus:
		return input.CodeMinus
	case input.KeyEqual:
		return input.CodeEqual
	case input.KeyBracketLeft:
		return input.CodeBracketLeft
	case input.KeyBracketRight:
		return input.CodeBracketRight
	case input.KeyBackslash:
		return input.CodeBackslash
	case input.KeySemicolon:
		return input.CodeSemicolon
	case input.KeyQuote:
		return input.CodeQuote
	case input.KeyBackquote:
		return input.CodeBackquote
	case input.KeyComma:
		return input.CodeComma
	case input.KeyPeriod:
		return input.CodePeriod
	case input.KeySlash:
		return input.CodeSlash
	case input.KeyInsert:
		return input.CodeInsert
	case input.KeyHome:
		return input.CodeHome
	case input.KeyPageUp:
		return input.CodePageUp
	case input.KeyDelete:
		return input.CodeDelete
	case input.KeyEnd:
		return input.CodeEnd
	case input.KeyPageDown:
		return input.CodePageDown
	case input.KeyRight:
		return input.CodeArrowRight
	case input.KeyLeft:
		return input.CodeArrowLeft
	case input.KeyDown:
		return input.CodeArrowDown
	case input.KeyUp:
		return input.CodeArrowUp
	case input.KeyContextMenu:
		return input.CodeContextMenu
	default:
		return input.CodeUnknown
	}
}

// PrintableKeyText returns the character produced by a US ANSI key with mods (empty for chords/non-printable keys).
func PrintableKeyText(k input.Key, mods input.Modifiers) string {
	if mods&(input.ModCtrl|input.ModSuper|input.ModAlt) != 0 {
		return ""
	}
	shift := mods&input.ModShift != 0
	if k >= input.KeyA && k <= input.KeyZ {
		base := byte('a')
		if shift {
			base = 'A'
		}
		return string(base + byte(k-input.KeyA))
	}
	if k >= input.Key0 && k <= input.Key9 {
		if !shift {
			return string(byte('0') + byte(k-input.Key0))
		}
		const shiftedDigits = ")!@#$%^&*("
		return string(shiftedDigits[k-input.Key0])
	}
	switch k {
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
	default:
		return ""
	}
}

// KeyForASCII maps a printable US ASCII rune to its logical Key and Shift modifier.
func KeyForASCII(r rune) (input.Key, input.Modifiers, bool) {
	if r >= 'a' && r <= 'z' {
		return input.KeyA + input.Key(r-'a'), 0, true
	}
	if r >= 'A' && r <= 'Z' {
		return input.KeyA + input.Key(r-'A'), input.ModShift, true
	}
	if r >= '0' && r <= '9' {
		return input.Key0 + input.Key(r-'0'), 0, true
	}
	switch r {
	case ' ':
		return input.KeySpace, 0, true
	case '!':
		return input.Key1, input.ModShift, true
	case '@':
		return input.Key2, input.ModShift, true
	case '#':
		return input.Key3, input.ModShift, true
	case '$':
		return input.Key4, input.ModShift, true
	case '%':
		return input.Key5, input.ModShift, true
	case '^':
		return input.Key6, input.ModShift, true
	case '&':
		return input.Key7, input.ModShift, true
	case '*':
		return input.Key8, input.ModShift, true
	case '(':
		return input.Key9, input.ModShift, true
	case ')':
		return input.Key0, input.ModShift, true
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
	default:
		return input.KeyUnknown, 0, false
	}
}

// ResolveNodeTarget finds the best matching node for q and returns its center point.
func ResolveNodeTarget(q NodeTargetQuery, nodes []NodeTargetCandidate) (float64, float64, *NodeTargetMatch, error) {
	if q.NodeID == 0 && q.TestID == "" && q.Label == "" && q.Text == "" {
		return 0, 0, nil, errors.New("empty node target selector")
	}
	var best *NodeTargetCandidate
	bestScore := -1
	for i := range nodes {
		n := &nodes[i]
		score := -1
		switch {
		case q.NodeID != 0:
			if n.ID == q.NodeID {
				score = 100
			}
		case q.TestID != "":
			if n.TestID == q.TestID {
				score = 90
			}
		case q.Text != "":
			needle := q.Text
			needleLow := strings.ToLower(needle)
			switch {
			case n.Text == needle || n.Label == needle:
				score = 80
			case strings.EqualFold(n.Text, needle) || strings.EqualFold(n.Label, needle):
				score = 70
			case strings.Contains(strings.ToLower(n.Text), needleLow) || strings.Contains(strings.ToLower(n.Label), needleLow):
				score = 50
			}
		case q.Label != "":
			if n.Label == q.Label {
				score = 80
			} else if strings.EqualFold(n.Label, q.Label) {
				score = 70
			}
		}
		if score < 0 {
			continue
		}
		if n.Visible {
			score += 10
		}
		if !n.Disabled {
			score += 2
		}
		if rectArea(bestNodeRect(n)) > 0 {
			score += 1
		}
		if score > bestScore {
			bestScore = score
			best = n
		}
	}
	if best == nil {
		switch {
		case q.NodeID != 0:
			return 0, 0, nil, fmt.Errorf("node #%d not found", q.NodeID)
		case q.TestID != "":
			return 0, 0, nil, fmt.Errorf("node with --test-id %q not found", q.TestID)
		default:
			return 0, 0, nil, fmt.Errorf("node with --text %q not found", q.Text)
		}
	}
	r := bestNodeRect(best)
	cx := float64(r.X + r.W*0.5)
	cy := float64(r.Y + r.H*0.5)
	return cx, cy, &NodeTargetMatch{
		NodeID:       best.ID,
		TestID:       best.TestID,
		Label:        best.Label,
		Text:         best.Text,
		Bounds:       best.Bounds,
		ScreenBounds: best.ScreenBounds,
	}, nil
}

func bestNodeRect(n *NodeTargetCandidate) Rect {
	if n.VisibleRect.W > 0 && n.VisibleRect.H > 0 {
		return n.VisibleRect
	}
	if n.ScreenBounds.W > 0 && n.ScreenBounds.H > 0 {
		return n.ScreenBounds
	}
	return n.Bounds
}

func rectArea(r Rect) float32 {
	if r.W <= 0 || r.H <= 0 {
		return 0
	}
	return r.W * r.H
}

func resolvePointOrSelector(op string, args []string, nodesFn func() ([]NodeTargetCandidate, error)) (float64, float64, *NodeTargetMatch, error) {
	var q NodeTargetQuery
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if k, v, ok := cutSelectorFlag(a, args, &i); ok {
			if err := applySelectorFlag(&q, k, v); err != nil {
				return 0, 0, nil, fmt.Errorf("input %s: %w", op, err)
			}
			continue
		}
		pos = append(pos, a)
	}
	if q.NodeID != 0 || q.TestID != "" || q.Text != "" || q.Label != "" {
		if nodesFn == nil {
			return 0, 0, nil, fmt.Errorf("input %s: node tree unavailable for selector", op)
		}
		nodes, err := nodesFn()
		if err != nil {
			return 0, 0, nil, fmt.Errorf("input %s: %w", op, err)
		}
		return ResolveNodeTarget(q, nodes)
	}
	if len(pos) < 2 {
		return 0, 0, nil, fmt.Errorf("usage: input %s <x y|--node id|--test-id id|--text str>", op)
	}
	x, err := strconv.ParseFloat(pos[0], 64)
	if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0, 0, nil, fmt.Errorf("input %s: invalid x %q", op, pos[0])
	}
	y, err := strconv.ParseFloat(pos[1], 64)
	if err != nil || math.IsNaN(y) || math.IsInf(y, 0) {
		return 0, 0, nil, fmt.Errorf("input %s: invalid y %q", op, pos[1])
	}
	return x, y, nil, nil
}

func parseScrollArgs(args []string, nodesFn func() ([]NodeTargetCandidate, error), vpFn func() (float64, float64)) (x, y, dx, dy float64, match *NodeTargetMatch, err error) {
	var q NodeTargetQuery
	var atVal string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if k, v, ok := cutSelectorFlag(a, args, &i); ok {
			if k == "at" {
				atVal = v
				continue
			}
			if err := applySelectorFlag(&q, k, v); err != nil {
				return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
			}
			continue
		}
		pos = append(pos, a)
	}

	hasSel := q.NodeID != 0 || q.TestID != "" || q.Text != "" || q.Label != ""
	switch len(pos) {
	case 4:
		if hasSel || atVal != "" {
			return 0, 0, 0, 0, nil, errors.New("usage: input scroll <dx> <dy> [--at x,y|--node id|--test-id id|--text str] or input scroll <x> <y> <dx> <dy>")
		}
		if x, err = parseFiniteFloat(pos[0], "x"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		if y, err = parseFiniteFloat(pos[1], "y"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		if dx, err = parseFiniteFloat(pos[2], "dx"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		if dy, err = parseFiniteFloat(pos[3], "dy"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		return x, y, dx, dy, nil, nil
	case 2:
		if dx, err = parseFiniteFloat(pos[0], "dx"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		if dy, err = parseFiniteFloat(pos[1], "dy"); err != nil {
			return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
		}
		if atVal != "" {
			x, y, err = parseXYPair(atVal)
			if err != nil {
				return 0, 0, 0, 0, nil, fmt.Errorf("input scroll --at: %w", err)
			}
			return x, y, dx, dy, nil, nil
		}
		if hasSel {
			if nodesFn == nil {
				return 0, 0, 0, 0, nil, errors.New("input scroll: node tree unavailable for selector")
			}
			nodes, nerr := nodesFn()
			if nerr != nil {
				return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", nerr)
			}
			x, y, match, err = ResolveNodeTarget(q, nodes)
			if err != nil {
				return 0, 0, 0, 0, nil, fmt.Errorf("input scroll: %w", err)
			}
			return x, y, dx, dy, match, nil
		}
		if vpFn != nil {
			vw, vh := vpFn()
			if vw > 0 && vh > 0 {
				return vw * 0.5, vh * 0.5, dx, dy, nil, nil
			}
		}
		return 400, 300, dx, dy, nil, nil
	default:
		return 0, 0, 0, 0, nil, errors.New("usage: input scroll <dx> <dy> [--at x,y|--node id|--test-id id|--text str] or input scroll <x> <y> <dx> <dy>")
	}
}

func parseDragArgs(args []string, nodesFn func() ([]NodeTargetCandidate, error)) (x1, y1, x2, y2 float64, steps int, match *NodeTargetMatch, err error) {
	steps = 8
	var fromVal, toVal string
	var fromNode, toNode uint64
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasEq := "", "", false
		if strings.HasPrefix(a, "--") {
			name, val, hasEq = strings.Cut(strings.TrimPrefix(a, "--"), "=")
			switch name {
			case "steps", "from", "to", "from-node", "to-node":
				if !hasEq {
					if i+1 >= len(args) {
						return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: flag --%s requires a value", name)
					}
					i++
					val = args[i]
				}
				switch name {
				case "steps":
					n, perr := strconv.Atoi(val)
					if perr != nil || n < 1 || n > 120 {
						return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: invalid --steps %q", val)
					}
					steps = n
				case "from":
					fromVal = val
				case "to":
					toVal = val
				case "from-node":
					id, perr := strconv.ParseUint(strings.TrimPrefix(val, "#"), 10, 64)
					if perr != nil || id == 0 {
						return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: invalid --from-node %q", val)
					}
					fromNode = id
				case "to-node":
					id, perr := strconv.ParseUint(strings.TrimPrefix(val, "#"), 10, 64)
					if perr != nil || id == 0 {
						return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: invalid --to-node %q", val)
					}
					toNode = id
				}
				continue
			}
		}
		pos = append(pos, a)
	}

	if fromNode != 0 || toNode != 0 {
		if nodesFn == nil {
			return 0, 0, 0, 0, 0, nil, errors.New("input drag: node tree unavailable")
		}
		nodes, nerr := nodesFn()
		if nerr != nil {
			return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: %w", nerr)
		}
		if fromNode != 0 {
			x1, y1, match, err = ResolveNodeTarget(NodeTargetQuery{NodeID: fromNode}, nodes)
			if err != nil {
				return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --from-node: %w", err)
			}
		}
		if toNode != 0 {
			x2, y2, _, err = ResolveNodeTarget(NodeTargetQuery{NodeID: toNode}, nodes)
			if err != nil {
				return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --to-node: %w", err)
			}
		}
		if fromVal != "" {
			if x1, y1, err = parseXYPair(fromVal); err != nil {
				return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --from: %w", err)
			}
		}
		if toVal != "" {
			if x2, y2, err = parseXYPair(toVal); err != nil {
				return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --to: %w", err)
			}
		}
		if (fromNode == 0 && fromVal == "") || (toNode == 0 && toVal == "") {
			return 0, 0, 0, 0, 0, nil, errors.New("usage: input drag <x1> <y1> <x2> <y2> [--steps N]")
		}
		return x1, y1, x2, y2, steps, match, nil
	}
	if fromVal != "" && toVal != "" {
		if x1, y1, err = parseXYPair(fromVal); err != nil {
			return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --from: %w", err)
		}
		if x2, y2, err = parseXYPair(toVal); err != nil {
			return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag --to: %w", err)
		}
		return x1, y1, x2, y2, steps, nil, nil
	}
	if len(pos) != 4 {
		return 0, 0, 0, 0, 0, nil, errors.New("usage: input drag <x1> <y1> <x2> <y2> [--steps N]")
	}
	if x1, err = parseFiniteFloat(pos[0], "x1"); err != nil {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: %w", err)
	}
	if y1, err = parseFiniteFloat(pos[1], "y1"); err != nil {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: %w", err)
	}
	if x2, err = parseFiniteFloat(pos[2], "x2"); err != nil {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: %w", err)
	}
	if y2, err = parseFiniteFloat(pos[3], "y2"); err != nil {
		return 0, 0, 0, 0, 0, nil, fmt.Errorf("input drag: %w", err)
	}
	return x1, y1, x2, y2, steps, nil, nil
}

func cutSelectorFlag(a string, args []string, idx *int) (name, val string, ok bool) {
	if !strings.HasPrefix(a, "--") {
		return "", "", false
	}
	k, v, hasEq := strings.Cut(strings.TrimPrefix(a, "--"), "=")
	switch k {
	case "node", "test-id", "text", "label", "at":
		if hasEq {
			return k, v, true
		}
		if *idx+1 < len(args) {
			*idx++
			return k, args[*idx], true
		}
		return k, "", true
	default:
		return "", "", false
	}
}

func applySelectorFlag(q *NodeTargetQuery, k, v string) error {
	if v == "" {
		return fmt.Errorf("flag --%s requires a value", k)
	}
	switch k {
	case "node":
		id, err := strconv.ParseUint(strings.TrimPrefix(v, "#"), 10, 64)
		if err != nil || id == 0 {
			return fmt.Errorf("invalid --node %q", v)
		}
		q.NodeID = id
	case "test-id":
		q.TestID = v
	case "text":
		q.Text = v
	case "label":
		q.Label = v
	}
	return nil
}

func parseXYPair(s string) (float64, float64, error) {
	xs, ys, ok := strings.Cut(strings.TrimSpace(s), ",")
	if !ok {
		return 0, 0, fmt.Errorf("expected x,y pair, got %q", s)
	}
	x, err := parseFiniteFloat(strings.TrimSpace(xs), "x")
	if err != nil {
		return 0, 0, err
	}
	y, err := parseFiniteFloat(strings.TrimSpace(ys), "y")
	if err != nil {
		return 0, 0, err
	}
	return x, y, nil
}

func parseFiniteFloat(s, name string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("invalid %s %q", name, s)
	}
	return v, nil
}

func extractTypeText(rawArgs string, opArgs []string) string {
	idx := strings.Index(strings.ToLower(rawArgs), "type")
	if idx >= 0 {
		text := strings.TrimSpace(rawArgs[idx+len("type"):])
		if u, err := strconv.Unquote(text); err == nil {
			return u
		}
		if text != "" {
			return text
		}
	}
	if len(opArgs) > 0 {
		return strings.Join(opArgs, " ")
	}
	return ""
}

// splitInputTokens splits rawArgs into shell-like tokens respecting double/single quotes.
func splitInputTokens(s string) []string {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if quote != 0 {
			if quote == '"' && r == '\\' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			inToken = true
			continue
		}
		if unicode.IsSpace(r) {
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out
}

// ParseInputLogArgs parses `input [log] [--limit N|N|clear]` arguments.
func ParseInputLogArgs(args []string) (limit int, clearLog bool, err error) {
	limit = 64
	i := 0
	if len(args) > 0 && strings.EqualFold(args[0], "log") {
		i = 1
	}
	for ; i < len(args); i++ {
		a := args[i]
		if strings.EqualFold(a, "clear") {
			clearLog = true
			continue
		}
		if val, ok := strings.CutPrefix(a, "--limit="); ok {
			n, perr := strconv.Atoi(val)
			if perr != nil || n < 0 {
				return 0, false, fmt.Errorf("invalid --limit %q", val)
			}
			limit = n
			continue
		}
		if a == "--limit" && i+1 < len(args) {
			i++
			n, perr := strconv.Atoi(args[i])
			if perr != nil || n < 0 {
				return 0, false, fmt.Errorf("invalid --limit %q", args[i])
			}
			limit = n
			continue
		}
		n, perr := strconv.Atoi(a)
		if perr != nil || n < 0 {
			return 0, false, fmt.Errorf("invalid input log argument %q", a)
		}
		limit = n
	}
	return limit, clearLog, nil
}

// InputEventRecordFromProbe converts a probe.InputRecord into a ctl.InputEventRecord.
func InputEventRecordFromProbe(r probe.InputRecord) InputEventRecord {
	return InputEventRecord{
		Seq:          r.Seq,
		TimestampNS:  r.Timestamp.Nanoseconds(),
		Kind:         SurfaceEventKindLabel(input.SurfaceEventKind(r.Kind)),
		Outcome:      OutcomeLabel(driver.EventOutcome(r.Outcome)),
		X:            r.X,
		Y:            r.Y,
		TargetNodeID: r.HitNodeID,
		CapturedBy:   r.Captured,
	}
}

// BuildExplainInputResult reads recent InputRecords from rec (above sinceSeq) into ExplainInputResult.
func BuildExplainInputResult(rec *probe.Recorder, sinceSeq uint64, limit int) ExplainInputResult {
	if rec == nil {
		return ExplainInputResult{Events: []InputEventRecord{}}
	}
	recs := rec.RecentInputs(nil, sinceSeq)
	if limit > 0 && len(recs) > limit {
		recs = recs[len(recs)-limit:]
	}
	out := make([]InputEventRecord, len(recs))
	for i, r := range recs {
		out[i] = InputEventRecordFromProbe(r)
	}
	return ExplainInputResult{Events: out}
}
