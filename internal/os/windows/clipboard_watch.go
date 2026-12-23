//go:build windows && (amd64 || arm64)

package windows

import "fmt"

const wmClipboardUpdate = 0x031D

var (
	procAddClipboardFormatListener    = user32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatListener = user32.NewProc("RemoveClipboardFormatListener")
	procGetClipboardSequenceNumber    = user32.NewProc("GetClipboardSequenceNumber")
)

func (c clipboard) WatchChanges(changed func()) (func(), error) {
	sequence, _, _ := procGetClipboardSequenceNumber.Call()
	if len(c.b.clipboardWatchers) == 0 {
		if ok, _, err := procAddClipboardFormatListener.Call(c.b.appHwnd.Load()); ok == 0 {
			return nil, fmt.Errorf("etch: watch clipboard: %w", err)
		}
	}
	if c.b.clipboardWatchers == nil {
		c.b.clipboardWatchers = map[uint64]func(){}
	}
	c.b.clipboardWatchGen++
	id := c.b.clipboardWatchGen
	c.b.clipboardWatchers[id] = func() {
		current, _, _ := procGetClipboardSequenceNumber.Call()
		if current != sequence {
			sequence = current
			changed()
		}
	}
	stopped := false
	return func() {
		if stopped {
			return
		}
		stopped = true
		delete(c.b.clipboardWatchers, id)
		if len(c.b.clipboardWatchers) == 0 {
			procRemoveClipboardFormatListener.Call(c.b.appHwnd.Load())
		}
	}, nil
}
