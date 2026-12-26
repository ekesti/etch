package devcmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"ekesti.dev/etch/internal/term"
	"ekesti.dev/etch/internal/version"
)

type devUIStatus struct {
	Pkg, CtlAddr, Watching                               string
	PID, Reloads                                         int
	LiveMode, LiveDiff, Building, BuildErr               bool
	Overlay, ProbeMask, Theme, Direction, Locale, Motion string
	ReadyDur                                             time.Duration
}

type devTerminalUI struct {
	mu           sync.Mutex // child output and complete supervisor messages share a terminal
	out, errOut  io.Writer
	st, errStyle term.Styler
}

func newDevTerminalUI(out, errOut io.Writer, noColor bool) *devTerminalUI {
	return &devTerminalUI{
		out: out, errOut: errOut,
		st:       term.NewStyler(out, noColor),
		errStyle: term.NewStyler(errOut, noColor),
	}
}

type uiLockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (lw uiLockedWriter) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.w.Write(p)
}

func (u *devTerminalUI) stdout() io.Writer { return uiLockedWriter{&u.mu, u.out} }
func (u *devTerminalUI) stderr() io.Writer { return uiLockedWriter{&u.mu, u.errOut} }

// Give each child stream its own gutter on a terminal. Keep redirected output
// byte-for-byte intact, including structured logs on stderr.
func (u *devTerminalUI) childOutput() (io.Writer, io.Writer) {
	wrap := func(w io.Writer, st term.Styler) io.Writer {
		if f, ok := w.(*os.File); ok && term.IsTerminal(f) {
			w = &uiAppWriter{w: w, prefix: "  " + st.Dim("│") + " "}
		}
		return uiLockedWriter{&u.mu, w}
	}
	return wrap(u.out, u.st), wrap(u.errOut, u.errStyle)
}

type uiAppWriter struct {
	w       io.Writer
	prefix  string
	partial bool
}

func (aw *uiAppWriter) Write(p []byte) (int, error) {
	n := 0
	for line := range bytes.Lines(p) {
		if !aw.partial {
			if _, err := io.WriteString(aw.w, aw.prefix); err != nil {
				return n, err
			}
		}
		written, err := aw.w.Write(line)
		n += written
		if err != nil {
			return n, err
		}
		aw.partial = line[len(line)-1] != '\n'
	}
	return n, nil
}

var shortcuts = [][]struct{ key, label, action string }{
	{
		{"r", "reload", "Rebuild and reload the app"},
		{"R", "cold reset", "Clear saved state and reload"},
		{"c", "clear", "Clear the screen and show shortcuts"},
		{"h", "help", "Show session details and help (also ?)"},
		{"q", "quit", "Stop the app and exit"},
	},
	{
		{"d", "theme", "Switch between light and dark"},
		{"l", "direction", "Switch between LTR and RTL"},
		{"L", "locale", "Cycle languages and pseudo-locales"},
		{"m", "motion", "Cycle motion: 1×, 0.25×, paused"},
		{"s", "step frame", "Pause and advance one frame (16.67ms)"},
	},
	{
		{"o", "overlay", "Cycle GPU overlays"},
		{"f", "reload diff", "Flash changed regions on reload (--live)"},
		{"p", "probe", "Show frame and memory statistics"},
		{"i", "devtools", "Open visual DevTools workbench"},
	},
}

func (u *devTerminalUI) writeShortcuts(b *strings.Builder, cols int, live bool) {
	var widths [5]int
	for _, group := range shortcuts {
		for i, item := range group {
			widths[i] = max(widths[i], 2+len(item.label))
		}
	}
	const margin = "  "
	gap := "   "
	n, content := len(widths), 0
	for _, w := range widths {
		content += w
	}
	if len(margin)+content+(n-1)*len(gap) > cols {
		gap = "  "
	}
	if len(margin)+content+(n-1)*len(gap) > cols {
		n = 3
	}
	for _, group := range shortcuts {
		for chunk := range slices.Chunk(group, n) {
			var items []string
			for i, item := range chunk {
				label := item.label
				if item.key == "f" && !live {
					label = "diff (live)"
				}
				text := u.st.Accent(item.key) + " " + u.st.Dim(label)
				if i+1 < len(chunk) {
					text = term.Pad(text, widths[i])
				}
				items = append(items, text)
			}
			fmt.Fprintln(b, term.Line(cols, margin, margin, gap, items...))
		}
	}
}

func (u *devTerminalUI) printBanner(st devUIStatus, clear bool) {
	var b strings.Builder
	if f, ok := u.out.(*os.File); clear && ok && term.IsTerminal(f) && os.Getenv("TERM") != "dumb" {
		b.WriteString("\x1b[2J\x1b[H")
	}
	cols := term.Columns(u.out)
	s := u.st
	dir, name := filepath.Split(st.Pkg)
	mode := "dev"
	if st.LiveMode {
		mode = "live"
	}
	switch {
	case st.Building:
		mode += s.Dim(" · building")
	case st.BuildErr:
		mode += s.Failure(" · build failed")
	case st.ReadyDur > 0:
		mode += " in " + s.Success(term.Elapsed(st.ReadyDur))
	}
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, term.Line(cols, "  ", "  ", "   ", s.Brand(version.String(), cols-2), s.Dim(dir)+s.Bold(name), mode))
	var details []string
	if st.PID != 0 {
		details = append(details, s.Dim(fmt.Sprintf("pid %d", st.PID)))
	}
	details = append(details, s.Dim("watching "+st.Watching), s.Dim("control "+st.CtlAddr))
	fmt.Fprintln(&b, term.Line(cols, "  ", "  ", "   ", details...))
	fmt.Fprintln(&b)
	u.writeShortcuts(&b, cols, st.LiveMode)
	fmt.Fprintln(&b)
	io.WriteString(u.stdout(), b.String())
}

func (u *devTerminalUI) printHelp(st devUIStatus) {
	var b strings.Builder
	cols := term.Columns(u.out)
	row := func(fields ...string) { fmt.Fprintln(&b, term.Line(cols, "  ", "  ", "   ", fields...)) }
	fmt.Fprintln(&b)
	title := "Dev session"
	if st.LiveMode {
		title = "Live session"
	}
	status := "No app running"
	if st.PID > 0 {
		status = fmt.Sprintf("pid %d", st.PID)
	}
	row(u.st.Title(title), status, term.Count(st.Reloads, "reload"))
	row(u.st.Dim("control ") + st.CtlAddr)
	row(st.Theme, st.Direction, "locale "+st.Locale, "motion "+st.Motion)
	tools := []string{"overlay " + st.Overlay, "probe " + st.ProbeMask}
	if st.LiveMode {
		tools = append(tools, "reload diff "+onOff(st.LiveDiff))
	}
	row(tools...)
	for _, group := range shortcuts {
		fmt.Fprintln(&b)
		for _, item := range group {
			fmt.Fprintln(&b, term.Line(cols, "    "+u.st.Accent(item.key)+"  ", "       ", " ", strings.Fields(item.action)...))
		}
	}
	fmt.Fprintln(&b)
	io.WriteString(u.stdout(), b.String())
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (u *devTerminalUI) info(msg string) {
	fmt.Fprintln(u.stdout(), u.st.Timestamp(time.Now())+msg)
}

func (u *devTerminalUI) reloaded(trigger string, pid int, build, swap time.Duration, verbose bool) {
	if trigger == "manual reload" {
		trigger = "manual"
	}
	cols := term.Columns(u.out)
	indent := eventIndent(cols)
	msg := term.Line(cols, u.st.Timestamp(time.Now()), indent, " ", u.st.ReloadBadge(), trigger, u.st.Dim("("+term.Elapsed(build+swap)+")"))
	if verbose {
		msg += "\n" + u.st.Dim(term.Line(cols, indent, indent, "   ", term.Elapsed(build)+" build + "+term.Elapsed(swap)+" swap", fmt.Sprintf("pid %d", pid)))
	}
	fmt.Fprintln(u.stdout(), msg)
}

func eventIndent(cols int) string {
	if cols < 53 {
		return "    "
	}
	return "            "
}

func (u *devTerminalUI) patched(count int, files string, dur time.Duration) {
	cols := term.Columns(u.out)
	fmt.Fprintln(u.stdout(), term.Line(cols, u.st.Timestamp(time.Now()), eventIndent(cols), " ", "Patched "+term.Count(count, "value"), "in "+files+u.st.Dim(" ("+term.Elapsed(dur)+")")))
}

func (u *devTerminalUI) logWarn(msg string) {
	s := u.errStyle
	fmt.Fprintln(u.stderr(), s.Timestamp(time.Now())+s.Accent("Warning:"), msg)
}

func (u *devTerminalUI) logError(title, detail string, pid int) {
	var b strings.Builder
	s := u.errStyle
	cols := term.Columns(u.errOut)
	indent := eventIndent(cols)
	fields := []string{s.Failure(title)}
	if pid > 0 {
		fields = append(fields, s.Dim(fmt.Sprintf("(pid %d still running)", pid)))
	}
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, term.Line(cols, s.Timestamp(time.Now()), indent, " ", fields...))
	for line := range strings.Lines(strings.TrimSpace(detail)) {
		line = strings.TrimRight(line, "\r\n")
		if path, msg, ok := strings.Cut(line, ": "); ok && strings.Contains(path, ".go:") {
			dir, file := filepath.Split(path)
			fmt.Fprintln(&b, term.Line(cols, indent, indent, " ", s.Dim(dir)+s.Bold(file+":"), msg))
		} else {
			fmt.Fprintln(&b, indent+line)
		}
	}
	fmt.Fprintln(&b)
	io.WriteString(u.stderr(), b.String())
}
