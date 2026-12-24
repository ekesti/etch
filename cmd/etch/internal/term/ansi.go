package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// Styler formats ANSI terminal output when color is enabled.
type Styler struct {
	Enabled bool
}

// NewStyler returns a Styler enabled when writing to a non-dumb TTY (or forced
// via CLICOLOR_FORCE/FORCE_COLOR) and disabled when noColor or NO_COLOR is set.
func NewStyler(w io.Writer, noColor bool) Styler {
	if noColor || strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return Styler{Enabled: false}
	}
	for _, k := range []string{"CLICOLOR_FORCE", "FORCE_COLOR"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && v != "0" {
			return Styler{Enabled: true}
		}
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return Styler{Enabled: false}
	}
	if f, ok := w.(*os.File); ok {
		return Styler{Enabled: enableVirtualTerminal(f)}
	}
	return Styler{Enabled: false}
}

// IsTerminal reports whether f is connected to a character device.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func (s Styler) wrap(code, text string) string {
	if !s.Enabled || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s Styler) Bold(t string) string        { return s.wrap("1", t) }
func (s Styler) Dim(t string) string         { return s.wrap("2", t) }
func (s Styler) Red(t string) string         { return s.wrap("31", t) }
func (s Styler) Green(t string) string       { return s.wrap("32", t) }
func (s Styler) Yellow(t string) string      { return s.wrap("33", t) }
func (s Styler) Blue(t string) string        { return s.wrap("34", t) }
func (s Styler) Magenta(t string) string     { return s.wrap("35", t) }
func (s Styler) Cyan(t string) string        { return s.wrap("36", t) }
func (s Styler) Gray(t string) string        { return s.wrap("90", t) }
func (s Styler) BoldCyan(t string) string    { return s.wrap("1;36", t) }
func (s Styler) BoldGreen(t string) string   { return s.wrap("1;32", t) }
func (s Styler) BoldYellow(t string) string  { return s.wrap("1;33", t) }
func (s Styler) BoldRed(t string) string     { return s.wrap("1;31", t) }
func (s Styler) BadgeCyan(t string) string   { return s.wrap("1;30;46", " "+t+" ") }
func (s Styler) BadgeGreen(t string) string  { return s.wrap("1;30;42", " "+t+" ") }
func (s Styler) BadgeYellow(t string) string { return s.wrap("1;30;43", " "+t+" ") }
func (s Styler) BadgeRed(t string) string    { return s.wrap("1;97;41", " "+t+" ") }

func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return "0"
	}
	if d < time.Microsecond {
		return fmt.Sprintf("%dns", d.Nanoseconds())
	}
	if d < time.Millisecond {
		return fmt.Sprintf("%.1fµs", float64(d.Nanoseconds())/1000.0)
	}
	if d < time.Second {
		return fmt.Sprintf("%.2fms", float64(d.Nanoseconds())/1e6)
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

func FormatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// Plural formats n with singular when n == 1 and plural otherwise.
func Plural(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func TruncateEnd(s string, maxCols int) string {
	s = strings.ReplaceAll(s, "\n", "↵")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\t", " ")
	if maxCols <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	var b strings.Builder
	b.Grow(maxCols + 4)
	n := 0
	for _, r := range s {
		if n >= maxCols-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteRune('…')
	return b.String()
}
