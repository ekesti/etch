// Package term provides terminal styling, layout and keyboard input for Etch.
package term

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Styler formats human-readable output for one destination, not the whole process.
type Styler struct {
	Enabled bool
	light   bool
}

func NewStyler(w io.Writer, noColor bool) Styler {
	if noColor || strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return Styler{}
	}
	forced := false
	for _, k := range []string{"CLICOLOR_FORCE", "FORCE_COLOR"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && v != "0" {
			forced = true
		}
	}
	if !forced {
		f, ok := w.(*os.File)
		if !ok || strings.EqualFold(os.Getenv("TERM"), "dumb") || !enableVirtualTerminal(f) {
			return Styler{}
		}
	}
	return ColorStyler()
}

// ColorStyler uses the terminal palette when the output destination has
// already been checked (e.g. the supervisor forwards a child's stderr).
func ColorStyler() Styler {
	// Terminals that advertise COLORFGBG put the background index last.
	bg := os.Getenv("COLORFGBG")
	n, _ := strconv.Atoi(bg[strings.LastIndexByte(bg, ';')+1:])
	return Styler{Enabled: true, light: n == 7 || n == 15}
}

func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func (s Styler) wrap(code, text string) string {
	if !s.Enabled || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s Styler) ink(dark, light, text string) string {
	if s.light {
		return s.wrap(light, text)
	}
	return s.wrap(dark, text)
}

func (s Styler) Bold(t string) string    { return s.wrap("1", t) }
func (s Styler) Title(t string) string   { return s.Bold(t) }
func (s Styler) Dim(t string) string     { return s.ink("38;2;170;168;161", "38;2;87;84;99", t) }
func (s Styler) Accent(t string) string  { return s.ink("38;2;240;183;127", "38;2;145;64;0", t) }
func (s Styler) Success(t string) string { return s.ink("38;2;147;216;179", "38;2;20;102;71", t) }
func (s Styler) Failure(t string) string { return s.ink("1;38;2;255;144;142", "1;38;2;160;38;57", t) }

// Brand is the version heading shared by root help and dev startup.
func (s Styler) Brand(version string, width int) string {
	mark := s.wrap("38;2;178;110;87", "╱") + s.wrap("38;2;229;149;104", "╱") + s.Accent("╱")
	title := s.Title("etch") + " " + mark
	return title + s.Dim(TruncateEnd(" "+version, width-Width(title)))
}

func (s Styler) CommandTitle(path string) string {
	return s.Dim("etch") + " " + s.Accent("╱") + " " + s.Title(path)
}

func (s Styler) Timestamp(t time.Time) string {
	return "  " + s.ink("38;2;137;136;129", "38;2;107;105;112", t.Format(time.TimeOnly)) + "  "
}

// ReloadBadge marks a completed process swap, not a patch or a build attempt.
func (s Styler) ReloadBadge() string {
	if !s.Enabled {
		return "[reload]"
	}
	return s.ink("1;38;2;147;216;179;48;2;32;60;50", "1;38;2;20;102;71;48;2;217;242;229", " reload ")
}
