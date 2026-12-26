package term

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// Elapsed rounds command timings to the precision useful in a build log.
func Elapsed(d time.Duration) string {
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond).String()
	case d >= 10*time.Millisecond:
		return d.Round(time.Millisecond).String()
	case d >= time.Millisecond:
		return d.Round(100 * time.Microsecond).String()
	default:
		return d.Round(time.Microsecond).String()
	}
}

func Count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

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

func Columns(w io.Writer) int {
	if f, ok := w.(*os.File); ok && IsTerminal(f) {
		cols, _ := Size(int(f.Fd()))
		return cols
	}
	return 100
}

func runeWidth(r rune) int {
	switch {
	case r < ' ':
		return 0
	case r < utf8.RuneSelf:
		return 1
	case unicode.Is(unicode.Mn, r), unicode.Is(unicode.Me, r), unicode.Is(unicode.Cf, r):
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianFullwidth, width.EastAsianWide:
		return 2
	}
	return 1
}

// Width counts terminal cells, excluding ANSI styling emitted by Styler.
func Width(s string) int {
	n := 0
	for len(s) > 0 {
		if strings.HasPrefix(s, "\x1b[") {
			if _, rest, ok := strings.Cut(s, "m"); ok {
				s = rest
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s)
		n += runeWidth(r)
		s = s[size:]
	}
	return n
}

func Pad(s string, cols int) string {
	return s + strings.Repeat(" ", max(0, cols-Width(s)))
}

// TruncateEnd shortens plain text before styling it.
func TruncateEnd(s string, maxCols int) string {
	s = strings.ReplaceAll(s, "\n", "↵")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\t", " ")
	if maxCols <= 0 {
		return ""
	}
	if Width(s) <= maxCols {
		return s
	}
	n := 0
	for i, r := range s {
		n += runeWidth(r)
		if n >= maxCols {
			return s[:i] + "…"
		}
	}
	return s
}

// Line wraps between whole fields, giving long paths the full terminal width
// rather than truncating them. Indent and gap are spaces.
func Line(cols int, prefix, indent, gap string, parts ...string) string {
	if cols <= 0 {
		return prefix + strings.Join(parts, gap)
	}
	if len(parts) > 0 && strings.TrimSpace(prefix) == "" {
		prefix = prefix[:min(len(prefix), max(0, cols-Width(parts[0])))]
	}
	var b strings.Builder
	b.WriteString(prefix)
	n := Width(prefix)
	sep := ""
	for _, part := range parts {
		w := Width(part)
		if n > 0 && n+len(sep)+w > cols {
			b.WriteByte('\n')
			n = 0
			sep = indent[:min(len(indent), max(0, cols-w))]
		}
		b.WriteString(sep)
		b.WriteString(part)
		n += len(sep) + w
		sep = gap
	}
	return b.String()
}
