package ui

import (
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
)

type spyWindowHost struct {
	focusCalls int
	onFocus    func()
}

func (*spyWindowHost) ID() int          { return 1 }
func (*spyWindowHost) Show()            {}
func (*spyWindowHost) Hide()            {}
func (*spyWindowHost) Close()           {}
func (*spyWindowHost) Invalidate()      {}
func (*spyWindowHost) Update(fn func()) { fn() }
func (*spyWindowHost) SetTitle(string)  {}
func (*spyWindowHost) MinSize(int, int) {}
func (*spyWindowHost) MaxSize(int, int) {}
func (*spyWindowHost) SetSize(int, int) {}
func (*spyWindowHost) Center()          {}
func (h *spyWindowHost) Focus() {
	h.focusCalls++
	if h.onFocus != nil {
		h.onFocus()
	}
}
func (*spyWindowHost) Minimize()          {}
func (*spyWindowHost) Maximize()          {}
func (*spyWindowHost) Restore()           {}
func (*spyWindowHost) IsMaximized() bool  { return false }
func (*spyWindowHost) SetFullScreen(bool) {}
func (*spyWindowHost) IsFullScreen() bool { return false }

func TestFocusOnDemandPromotesOnlyOnTextInputClick(t *testing.T) {
	sr := software.NewRenderer(240, 120, 1)
	defer sr.Destroy()

	surf := rt.NewSurface(sr, 240, 120, 1)
	hostWin := &spyWindowHost{}
	conn := &content.Conn{
		Window:        hostWin,
		FocusOnDemand: true,
	}
	surf.AttachConn(conn)

	var btnClicks int
	client := &testSyncIMEClient{}
	v := newView(surf, func(c *Ctx) {
		Col(c).Size(Px(240), Px(120)).Body(func() {
			Box(c).Size(Px(200), Px(40)).Focus(FocusNode{}).OnClick(func(*InputEvent) {
				btnClicks++
			})
			Box(c).Size(Px(200), Px(40)).Focusable().TextInput(TextInputOpts{Client: client})
		})
	}, RootOpts{DisableTasks: true})
	defer v.Detach()
	hostWin.onFocus = func() {
		v.dispatchEvent(input.SurfaceEvent{Kind: input.SurfaceFocus})
	}

	// Window starts unfocused (FocusOnDemand).
	v.windowFocused = false
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}

	// 1. Clicking the button must dispatch without stealing keyboard focus.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 20, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 20, Button: 0, Buttons: 0})
	if btnClicks != 1 {
		t.Fatalf("button clicks = %d, want 1", btnClicks)
	}
	if hostWin.focusCalls != 0 {
		t.Fatalf("button click promoted FocusOnDemand window (%d calls), want 0", hostWin.focusCalls)
	}

	// 2. Clicking the text input promotes the window to key immediately.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 60, Button: 0, Buttons: 1})
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerUp, X: 20, Y: 60, Button: 0, Buttons: 0})
	if hostWin.focusCalls != 1 {
		t.Fatalf("text input click focusCalls = %d, want 1", hostWin.focusCalls)
	}

	// 3. User switches to another app (SurfaceBlur); background frames must NOT steal focus back.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.SurfaceBlur})
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("post-blur stepFrame: %v", err)
	}
	if hostWin.focusCalls != 1 {
		t.Fatalf("background frame after blur re-stole focus: focusCalls = %d, want 1", hostWin.focusCalls)
	}

	// 4. Clicking the already-focused text input again promotes the window again.
	v.dispatchEvent(input.SurfaceEvent{Kind: input.PointerDown, X: 20, Y: 60, Button: 0, Buttons: 1})
	if hostWin.focusCalls != 2 {
		t.Fatalf("re-clicking text input focusCalls = %d, want 2", hostWin.focusCalls)
	}
}
