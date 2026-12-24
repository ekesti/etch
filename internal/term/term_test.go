package term

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCLI22StylerEnvAndFormatting(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	var buf bytes.Buffer
	if st := NewStyler(&buf, false); st.Enabled {
		t.Fatal("expected non-file writer without FORCE_COLOR to disable styling")
	}

	t.Setenv("FORCE_COLOR", "1")
	st := NewStyler(&buf, false)
	if !st.Enabled {
		t.Fatal("expected FORCE_COLOR=1 to enable styling")
	}
	if got := st.ReloadBadge(); !strings.Contains(got, "48;2;") || !strings.HasSuffix(got, " reload \x1b[0m") {
		t.Fatalf("reload badge must reset its background: %q", got)
	}
	if disabled := NewStyler(&buf, true); disabled.Enabled {
		t.Fatal("expected explicit noColor=true to override FORCE_COLOR")
	}

	t.Setenv("NO_COLOR", "1")
	if disabled := NewStyler(&buf, false); disabled.Enabled {
		t.Fatal("expected NO_COLOR to override FORCE_COLOR")
	}

	if IsTerminal(nil) {
		t.Fatal("IsTerminal(nil) should be false")
	}
	if got := FormatDuration(1500 * time.Millisecond); got != "1.50s" {
		t.Fatalf("FormatDuration(1.5s) = %q", got)
	}
	if got := FormatBytes(2 * 1024 * 1024); got != "2.0 MiB" {
		t.Fatalf("FormatBytes(2MiB) = %q", got)
	}
	if got := TruncateEnd("hello world", 5); got != "hell…" {
		t.Fatalf("TruncateEnd = %q", got)
	}
}

func TestTerminalLayout(t *testing.T) {
	for _, st := range []Styler{{}, {Enabled: true}} {
		name := st.Bold("界e\u0301")
		if Width(name) != 3 || Pad(name, 5) != name+"  " || Width(st.ReloadBadge()) != 8 {
			t.Fatalf("incorrect display width: %q %q", name, st.ReloadBadge())
		}
		if got := Line(10, "  ", "    ", " ", name, "file", "config.go"); got != "  "+name+" file\n config.go" {
			t.Fatalf("wrapped fields: %q", got)
		}
	}
	if got := TruncateEnd("中文测试", 4); got != "中…" {
		t.Fatalf("truncated CJK: %q", got)
	}
}

func TestCLI22ParseKeyBytesAndReadKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		kind KeyKind
		r    rune
	}{
		{name: "ctrl_c", raw: []byte{0x03}, kind: KeyCtrlC},
		{name: "enter", raw: []byte{'\r'}, kind: KeyEnter},
		{name: "escape", raw: []byte{0x1b}, kind: KeyEsc},
		{name: "up_arrow", raw: []byte{0x1b, '[', 'A'}, kind: KeyUp},
		{name: "down_arrow", raw: []byte{0x1b, '[', 'B'}, kind: KeyDown},
		{name: "rune", raw: []byte{'r'}, kind: KeyRune, r: 'r'},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := ReadKey(bytes.NewReader(tc.raw))
			if err != nil {
				t.Fatalf("ReadKey(%q): %v", tc.name, err)
			}
			if ev.Kind != tc.kind || ev.Rune != tc.r {
				t.Fatalf("got {Kind:%v Rune:%q}, want {Kind:%v Rune:%q}", ev.Kind, ev.Rune, tc.kind, tc.r)
			}
		})
	}
}
