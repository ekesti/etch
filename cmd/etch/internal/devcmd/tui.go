package devcmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/term"
	"ekesti.dev/etch/internal/version"
)

type devUIStatus struct {
	Pkg          string
	CtlAddr      string
	PID          int
	LiveMode     bool
	Building     bool
	BuildErr     bool
	Overlay      string
	ProbeMask    string
	Dark         bool
	RTL          bool
	MotionScale  float64
	MotionPaused bool
	Reloads      int
	ReadyDur     time.Duration
}

type devTerminalUI struct {
	mu      sync.Mutex
	out     io.Writer
	errOut  io.Writer
	st      term.Styler
	isTTY   bool
	spinner bool
	spinCh  chan struct{}
	spinWg  sync.WaitGroup
}

func newDevTerminalUI(out, errOut io.Writer, noColor bool) *devTerminalUI {
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	tty := false
	if f, ok := out.(*os.File); ok {
		tty = term.IsTerminal(f)
	}
	return &devTerminalUI{
		out:    out,
		errOut: errOut,
		st:     term.NewStyler(out, noColor),
		isTTY:  tty,
	}
}

func (u *devTerminalUI) wrappedStdout() io.Writer {
	return &uiAppWriter{ui: u, w: u.out, atLineStart: true}
}

func (u *devTerminalUI) wrappedStderr() io.Writer {
	return &uiAppWriter{ui: u, w: u.errOut, atLineStart: true}
}

// uiAppWriter streams child app output line-by-line with a quiet dim gutter
// ("  │ ") so application logs stay clearly separated from Etch status events.
type uiAppWriter struct {
	ui          *devTerminalUI
	w           io.Writer
	atLineStart bool
}

func (aw *uiAppWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	aw.ui.mu.Lock()
	defer aw.ui.mu.Unlock()
	if aw.ui.spinner && aw.ui.isTTY {
		_, _ = io.WriteString(aw.ui.out, "\r\x1b[2K")
	}
	prefix := "  " + aw.ui.st.Dim("│") + " "
	rem := p
	for len(rem) > 0 {
		if aw.atLineStart {
			if _, err := io.WriteString(aw.w, prefix); err != nil {
				return len(p) - len(rem), err
			}
			aw.atLineStart = false
		}
		if idx := bytes.IndexByte(rem, '\n'); idx >= 0 {
			if _, err := aw.w.Write(rem[:idx+1]); err != nil {
				return len(p) - len(rem), err
			}
			rem = rem[idx+1:]
			aw.atLineStart = true
			continue
		}
		if _, err := aw.w.Write(rem); err != nil {
			return len(p) - len(rem), err
		}
		break
	}
	return len(p), nil
}

func (u *devTerminalUI) formatBanner(st devUIStatus) string {
	s := u.st
	var b strings.Builder

	mode := s.Dim("dev")
	if st.LiveMode {
		mode = s.Cyan("live")
	}
	ready := ""
	if st.ReadyDur > 0 {
		ready = s.Dim("  ready in ") + s.Bold(term.FormatDuration(st.ReadyDur))
	}
	fmt.Fprintf(&b, "\n  %s %s  %s%s\n\n", s.BoldCyan("etch"), s.Dim(version.String()), mode, ready)

	arrow := s.Green("➜")
	var meta []string
	if st.PID > 0 {
		meta = append(meta, fmt.Sprintf("pid %d", st.PID))
	}
	switch {
	case st.Building:
		arrow = s.Yellow("●")
		meta = append(meta, s.Yellow("compiling"))
	case st.BuildErr:
		arrow = s.Red("✗")
		meta = append(meta, s.Red("compile error (old build live)"))
	}
	appMeta := ""
	if len(meta) > 0 {
		appMeta = "  " + s.Dim(strings.Join(meta, " · "))
	}
	fmt.Fprintf(&b, "  %s  %s  %s%s\n", arrow, s.Dim("App    "), s.Bold(st.Pkg), appMeta)
	if st.CtlAddr != "" {
		fmt.Fprintf(&b, "  %s  %s  %s\n", s.Dim("➜"), s.Dim("Control"), s.Dim(st.CtlAddr))
	}
	if summary := u.statusSummaryLine(st); summary != "" {
		fmt.Fprintf(&b, "  %s  %s  %s\n", s.Dim("➜"), s.Dim("Status "), summary)
	}
	fmt.Fprintf(&b, "  %s  %s\n\n", s.Dim("➜"), u.keyHintsLine())
	return b.String()
}

// statusSummaryLine surfaces only non-default overrides and reload counts so
// the startup banner stays quiet when everything is at defaults.
func (u *devTerminalUI) statusSummaryLine(st devUIStatus) string {
	s := u.st
	var parts []string
	if st.Overlay != "" && st.Overlay != "off" {
		parts = append(parts, s.Dim("overlay ")+s.Yellow(st.Overlay))
	}
	if st.ProbeMask != "" && st.ProbeMask != "default" {
		parts = append(parts, s.Dim("probe ")+s.Cyan(st.ProbeMask))
	}
	if st.Dark {
		parts = append(parts, s.Magenta("dark"))
	}
	if st.RTL {
		parts = append(parts, s.Cyan("rtl"))
	}
	if st.MotionPaused {
		parts = append(parts, s.Dim("motion ")+s.Yellow("paused"))
	} else if st.MotionScale > 0 && st.MotionScale != 1.0 {
		parts = append(parts, s.Dim("motion ")+s.Cyan(fmt.Sprintf("%.2gx", st.MotionScale)))
	}
	if st.Reloads > 0 {
		parts = append(parts, s.Dim(term.Plural(st.Reloads, "reload", "reloads")))
	}
	return strings.Join(parts, s.Dim(" · "))
}

func (u *devTerminalUI) keyHintsLine() string {
	s := u.st
	kv := func(k, label string) string {
		return s.Bold(k) + " " + s.Dim(label)
	}
	return s.Dim("press ") + strings.Join([]string{
		kv("r", "reload"),
		kv("h", "help"),
		kv("q", "quit"),
	}, s.Dim(" · "))
}

func (u *devTerminalUI) printBanner(st devUIStatus) {
	u.mu.Lock()
	if u.spinner && u.isTTY {
		_, _ = io.WriteString(u.out, "\r\x1b[2K")
	}
	_, _ = io.WriteString(u.out, u.formatBanner(st))
	u.mu.Unlock()
}

func (u *devTerminalUI) clearAndBanner(st devUIStatus) {
	u.stopSpinner()
	u.mu.Lock()
	if u.isTTY {
		_, _ = io.WriteString(u.out, "\x1b[2J\x1b[H")
	}
	_, _ = io.WriteString(u.out, u.formatBanner(st))
	u.mu.Unlock()
}

func (u *devTerminalUI) startSpinner(label string) {
	u.stopSpinner()
	u.mu.Lock()
	if !u.isTTY {
		_, _ = fmt.Fprintf(u.out, "  %s  %s %s\n", u.timeStamp(), u.st.Dim("compiling"), label)
		u.mu.Unlock()
		return
	}
	u.spinner = true
	stopCh := make(chan struct{})
	u.spinCh = stopCh
	u.spinWg.Add(1)
	u.mu.Unlock()

	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	go func() {
		defer u.spinWg.Done()
		tk := time.NewTicker(80 * time.Millisecond)
		defer tk.Stop()
		idx := 0
		for {
			u.mu.Lock()
			if !u.spinner {
				u.mu.Unlock()
				return
			}
			_, _ = fmt.Fprintf(u.out, "\r\x1b[2K  %s  %s %s", u.st.Cyan(frames[idx%len(frames)]), u.st.Dim("compiling"), label)
			u.mu.Unlock()
			idx++
			select {
			case <-stopCh:
				return
			case <-tk.C:
			}
		}
	}()
}

func (u *devTerminalUI) stopSpinner() {
	u.mu.Lock()
	ch := u.spinCh
	wasSpin := u.spinner
	u.spinCh = nil
	u.spinner = false
	if wasSpin && u.isTTY {
		_, _ = io.WriteString(u.out, "\r\x1b[2K")
	}
	u.mu.Unlock()
	if ch != nil {
		close(ch)
		u.spinWg.Wait()
	}
}

func (u *devTerminalUI) timeStamp() string {
	return u.st.Dim(time.Now().Format("15:04:05"))
}

func (u *devTerminalUI) logSuccess(msg string) {
	u.stopSpinner()
	u.mu.Lock()
	_, _ = fmt.Fprintf(u.out, "  %s  %s  %s\n", u.timeStamp(), u.st.Green("✓"), msg)
	u.mu.Unlock()
}

func (u *devTerminalUI) logAction(tag, msg string) {
	u.stopSpinner()
	u.mu.Lock()
	_, _ = fmt.Fprintf(u.out, "  %s  %s  %s\n", u.timeStamp(), u.st.Cyan(tag), msg)
	u.mu.Unlock()
}

func (u *devTerminalUI) logWarn(msg string) {
	u.stopSpinner()
	u.mu.Lock()
	_, _ = fmt.Fprintf(u.errOut, "  %s  %s  %s\n", u.timeStamp(), u.st.Yellow("!"), msg)
	u.mu.Unlock()
}

func (u *devTerminalUI) logError(title, detail string) {
	u.stopSpinner()
	u.mu.Lock()
	_, _ = fmt.Fprintf(u.errOut, "  %s  %s  %s\n", u.timeStamp(), u.st.BoldRed("✗"), u.st.Red(title))
	if strings.TrimSpace(detail) != "" {
		gutter := u.st.Dim("│")
		for _, ln := range strings.Split(strings.TrimRight(detail, "\n"), "\n") {
			_, _ = fmt.Fprintf(u.errOut, "            %s %s\n", gutter, u.st.Dim(ln))
		}
	}
	u.mu.Unlock()
}

func (u *devTerminalUI) printHelp() {
	s := u.st
	u.stopSpinner()
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.out, "\n  %s\n", s.Bold("Shortcuts"))
	rows := [][2]string{
		{"r", "State-preserving rebuild & swap"},
		{"R", "Cold reset (clear state vault and rebuild)"},
		{"o", "Cycle GPU overlay (off → damage → clips → rebuilds → layout → hits → all)"},
		{"f", "Toggle changed-area flash overlay (--live)"},
		{"d", "Toggle light / dark appearance"},
		{"l", "Toggle LTR / RTL direction"},
		{"L", "Cycle locale across catalog & pseudo-locales"},
		{"m", "Cycle motion speed (1.0x → 0.25x → paused)"},
		{"s", "Single-step paused motion (+16.67ms)"},
		{"p", "Print probe & memory summary"},
		{"i", "Open visual DevTools workbench"},
		{"c", "Clear screen"},
		{"h", "Show shortcuts"},
		{"q", "Quit"},
	}
	for _, rw := range rows {
		fmt.Fprintf(u.out, "    %s  %s\n", s.Bold(fmt.Sprintf("%-2s", rw[0])), s.Dim(rw[1]))
	}
	fmt.Fprintln(u.out)
}
