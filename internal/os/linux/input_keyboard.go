//go:build linux && !android && (amd64 || arm64)

package linux

import (
	"time"

	"ekesti.dev/wlx/proto/core"
	wlxkb "ekesti.dev/wlx/xkb"

	"ekesti.dev/etch/internal/os/driver"
)

const (
	// Linux evdev modifier keycodes (linux/input-event-codes.h).
	evdevKeyLeftCtrl   = 29
	evdevKeyLeftShift  = 42
	evdevKeyRightShift = 54
	evdevKeyLeftAlt    = 56
	evdevKeyRightCtrl  = 97
	evdevKeyRightAlt   = 100
	evdevKeyLeftMeta   = 125
	evdevKeyRightMeta  = 126

	// Bit positions in Backend.heldModSides for paired left/right modifiers.
	modSideLeftShift  uint8 = 1 << 0
	modSideRightShift uint8 = 1 << 1
	modSideLeftCtrl   uint8 = 1 << 2
	modSideRightCtrl  uint8 = 1 << 3
	modSideLeftAlt    uint8 = 1 << 4
	modSideRightAlt   uint8 = 1 << 5
	modSideLeftMeta   uint8 = 1 << 6
	modSideRightMeta  uint8 = 1 << 7

	modPairShift = modSideLeftShift | modSideRightShift
	modPairCtrl  = modSideLeftCtrl | modSideRightCtrl
	modPairAlt   = modSideLeftAlt | modSideRightAlt
	modPairMeta  = modSideLeftMeta | modSideRightMeta
)

// modSideBit returns the single-side bit and pair mask in Backend.heldModSides
// for left/right modifier evdev keycodes so releasing one side keeps the
// modifier active while the opposite side stays held.
func modSideBit(evdev uint32) (bit, pair uint8) {
	switch evdev {
	case evdevKeyLeftShift:
		return modSideLeftShift, modPairShift
	case evdevKeyRightShift:
		return modSideRightShift, modPairShift
	case evdevKeyLeftCtrl:
		return modSideLeftCtrl, modPairCtrl
	case evdevKeyRightCtrl:
		return modSideRightCtrl, modPairCtrl
	case evdevKeyLeftAlt:
		return modSideLeftAlt, modPairAlt
	case evdevKeyRightAlt:
		return modSideRightAlt, modPairAlt
	case evdevKeyLeftMeta:
		return modSideLeftMeta, modPairMeta
	case evdevKeyRightMeta:
		return modSideRightMeta, modPairMeta
	default:
		return 0, 0
	}
}

func modsFromHeldSides(sides uint8) driver.Modifiers {
	var m driver.Modifiers
	if sides&modPairShift != 0 {
		m |= driver.ModShift
	}
	if sides&modPairCtrl != 0 {
		m |= driver.ModCtrl
	}
	if sides&modPairAlt != 0 {
		m |= driver.ModAlt
	}
	if sides&modPairMeta != 0 {
		m |= driver.ModSuper
	}
	return m
}

func (b *Backend) onKeyboardKeymap(raw []byte) {
	if b.xkb != nil {
		b.xkb.SetKeymap(raw)
	}
	if !b.xkb.Ready() {
		b.mods = modsFromHeldSides(b.heldModSides)
	}
}

func (b *Backend) onKeyboardEnter(_ uint32, surf core.Surface, keys []uint32) {
	b.keyEventSeq++
	b.xkb.ResetCompose()
	b.heldModSides = 0
	for _, code := range keys {
		if side, _ := modSideBit(code); side != 0 {
			b.heldModSides |= side
		}
	}
	if !b.xkb.Ready() {
		b.mods = modsFromHeldSides(b.heldModSides)
	}
	surfID := surf.ID()
	if cs := b.chromeSurfaces[surfID]; cs != nil {
		b.chromeKeyboard = cs
		b.keyboardFocus = nil
		return
	}
	b.chromeKeyboard = nil
	w := b.windows[surfID]
	b.keyboardFocus = w
	if w != nil && w.xdgToplevel.IsZero() {
		// Layer surfaces and popups have no xdg_toplevel.configure activated state.
		w.setFocused(true)
	}
}

func (b *Backend) onKeyboardLeave(_ uint32, surf core.Surface) {
	if surfID := surf.ID(); surfID != 0 {
		if b.chromeKeyboard != nil {
			if b.chromeSurfaces[surfID] != b.chromeKeyboard {
				return
			}
		} else if b.keyboardFocus != nil && !b.keyboardFocus.surface.IsZero() && b.keyboardFocus.surface.ID() != surfID {
			return
		}
	}
	b.clearKeyboardFocus(false)
}

func (b *Backend) resetKeyboardState(clearKeymap bool) {
	b.clearKeyboardFocus(true)
	if b.lastUserEventKind == userEventKeyboard {
		b.lastUserEventSerial = 0
		b.lastUserEventKind = userEventNone
	}
	if clearKeymap && b.xkb != nil {
		b.xkb.SetKeymap(nil)
	}
}

func (b *Backend) clearKeyboardFocus(emitModClear bool) {
	b.keyEventSeq++
	b.stopKeyRepeat()
	b.xkb.ResetCompose()
	prev := b.keyboardFocus
	mods := b.mods
	b.heldModSides = 0
	b.mods = 0
	b.chromeKeyboard = nil
	b.keyboardFocus = nil
	if b.clip != nil {
		b.clip.onKeyboardLeave()
	}
	if b.dataDev != nil && !b.dataDev.HasDataControl() {
		b.dataDev.InvalidateCoreSelection()
	}
	if prev != nil {
		prev.held.LiftAll(mods, prev.send)
		if emitModClear && mods != 0 && b.canDeliverInput(prev) {
			prev.send(driver.SurfaceEvent{
				Kind:      driver.ModifiersChanged,
				Mods:      0,
				Timestamp: driver.MonotonicNow(),
			})
		}
		if prev.xdgToplevel.IsZero() {
			prev.setFocused(false)
		}
	}
}

func (b *Backend) onKeyboardKey(serial, _, code uint32, pressed bool) {
	b.keyEventSeq++
	seq := b.keyEventSeq
	b.noteInputSerial(serial)
	if pressed {
		b.recordUserEventSerial(serial, userEventKeyboard)
	}
	if cs := b.chromeKeyboard; cs != nil {
		if b.modalBlocksChrome(cs) {
			return
		}
		_, key, _ := translateXKBKey(b.xkb, code)
		cs.onKey(key, pressed)
		return
	}
	if !pressed && b.repeatKey == code {
		b.stopKeyRepeat()
	}
	w := b.keyboardFocus
	if !b.canDeliverInput(w) {
		return
	}
	b.dispatchKey(code, pressed, false)
	if pressed && b.keyEventSeq == seq && b.keyboardFocus == w && b.canDeliverInput(w) {
		b.startKeyRepeat(code)
	}
}

func (b *Backend) onKeyboardModifiers(_, depressed, latched, locked, group uint32) {
	if !b.xkb.Ready() {
		return
	}
	b.xkb.UpdateModifiers(depressed, latched, locked, group)
	newMods := xkbModsToDriver(b.xkb.Modifiers())
	if newMods == b.mods {
		return
	}
	b.mods = newMods
	if b.canDeliverInput(b.keyboardFocus) {
		b.keyboardFocus.send(driver.SurfaceEvent{
			Kind:      driver.ModifiersChanged,
			Mods:      b.mods,
			Timestamp: driver.MonotonicNow(),
		})
	}
}

func (b *Backend) onKeyboardRepeatInfo(rate int, delay time.Duration) {
	b.repeatRate = rate
	b.repeatDelay = delay
	if b.repeatRate <= 0 {
		b.stopKeyRepeat()
	}
}

func (b *Backend) dispatchKey(evdevCode uint32, pressed, repeat bool) {
	w := b.keyboardFocus
	if w == nil || w.h == nil || w.closed {
		return
	}
	sym, key, text := translateXKBKey(b.xkb, evdevCode)
	if pressed && !b.imeComposing && b.xkb.Ready() && b.xkb.HasCompose() && sym != 0 && modifierKeysym(sym) == 0 {
		if b.mods&(driver.ModCtrl|driver.ModAlt|driver.ModSuper) != 0 {
			b.xkb.ResetCompose()
		} else {
			switch status, composedText, composedSym := b.xkb.ComposeFeed(sym); status {
			case wlxkb.ComposeComposing, wlxkb.ComposeCancelled:
				text = ""
			case wlxkb.ComposeComposed:
				text = filterPrintableUTF8(composedText)
				if composedSym != 0 {
					sym = composedSym
					if ck := keysymToKey(composedSym, b.xkb); ck != driver.KeyUnknown {
						key = ck
					}
				}
			}
		}
	}
	b.dispatchKeyEvent(w, evdevCode, sym, key, text, pressed, repeat)
}

func (b *Backend) dispatchKeyEvent(w *window, evdevCode, sym uint32, key driver.Key, text string, pressed, repeat bool) {
	if w == nil || w.h == nil || w.closed {
		return
	}
	phys := driver.KeyForScancode(uint16(evdevCode))
	code := driver.KeyCodeForEvdev(uint16(evdevCode))
	ts := driver.MonotonicNow()
	kind, rawKind := driver.KeyPressed, driver.RawKeyPressed
	if !pressed {
		kind, rawKind = driver.KeyReleased, driver.RawKeyReleased
	}

	// Modifier key on its own: keep the modifier bit while the opposite side
	// stays held, and emit ModifiersChanged + RawKey.
	if bit := modifierKeysym(sym); bit != 0 {
		side, pair := modSideBit(evdevCode)
		if pressed {
			b.heldModSides |= side
			b.mods |= bit
		} else {
			b.heldModSides &^= side
			if b.heldModSides&pair == 0 {
				b.mods &^= bit
			}
		}
		w.send(driver.SurfaceEvent{Kind: driver.ModifiersChanged, Mods: b.mods, Timestamp: ts})
		if code != driver.CodeUnknown {
			w.send(driver.SurfaceEvent{
				Kind:        rawKind,
				PhysicalKey: phys,
				Code:        code,
				Mods:        b.mods,
				Repeat:      repeat,
				Timestamp:   ts,
			})
		}
		return
	}

	evText := ""
	if pressed {
		w.clientComposition.Reset()
		evText = text
	}
	ev := driver.SurfaceEvent{
		Kind:        kind,
		Key:         key,
		PhysicalKey: phys,
		Code:        code,
		Mods:        b.mods,
		Repeat:      repeat,
		Text:        evText,
		Timestamp:   ts,
	}
	if key == driver.KeyUnknown && (pressed || phys == driver.KeyUnknown) && !driver.KeyByPosition(key, phys, b.mods) {
		if code == driver.CodeUnknown {
			return
		}
		ev.Kind = rawKind
		ev.Text = ""
	}

	if out := w.send(ev); pressed && out != driver.OutcomeHandled && text != "" && b.mods&(driver.ModCtrl|driver.ModAlt|driver.ModSuper) == 0 {
		w.commitText(text)
	}
}

func (b *Backend) startKeyRepeat(evdevCode uint32) {
	if b.repeatRate <= 0 {
		b.stopKeyRepeat()
		return
	}
	if b.xkb != nil && !b.xkb.KeyRepeats(evdevCode) {
		// Non-repeating keys (e.g. Shift/Ctrl) must not interrupt an active repeat.
		return
	}
	b.repeatKey = evdevCode
	b.repeatActive = true
	if b.repeatTimer != nil {
		interval := time.Second / time.Duration(b.repeatRate)
		b.repeatTimer.Arm(b.repeatDelay, interval)
	}
}

func (b *Backend) stopKeyRepeat() {
	if !b.repeatActive {
		return
	}
	b.repeatActive = false
	b.repeatKey = 0
	if b.repeatTimer != nil {
		b.repeatTimer.Disarm()
	}
}

func (b *Backend) onKeyRepeatTick() {
	if !b.repeatActive || !b.canDeliverInput(b.keyboardFocus) {
		b.stopKeyRepeat()
		return
	}
	b.dispatchKey(b.repeatKey, true, true)
}
