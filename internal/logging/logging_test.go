package logging

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/internal/term"
)

func captureStderr(t *testing.T, emit func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	prev := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = prev }()
	emit()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return regexp.MustCompile(`\d\d:\d\d:\d\d`).ReplaceAllString(string(out), "15:04:15")
}

func TestDefaultLevelsAndFormat(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	gpu := New("GPU")
	shell := New("Shell").With("app", "Editor")
	const (
		debug = "  15:04:15  GPU debug: retry\n"
		info  = "  15:04:15  Shell: waiting for the other instance to exit (app=Editor)\n"
		warn  = "  15:04:15  GPU warning: repeated device loss; using software rendering\n"
		fail  = "  15:04:15  GPU error: could not resize the renderer: device lost during resize (width=800, height=600)\n"
	)
	for _, tc := range []struct{ setting, want string }{
		{"", info + warn + fail},
		{"invalid", info + warn + fail},
		{"debug", debug + info + warn + fail},
		{"info", info + warn + fail},
		{"warn", warn + fail},
		{"error", fail},
		{"off", ""},
	} {
		t.Setenv("ETCH_LOG", tc.setting)
		got := captureStderr(t, func() {
			gpu.Debug("retry")
			shell.Info("waiting for the other instance to exit")
			gpu.Warn("repeated device loss; using software rendering")
			gpu.Error("could not resize the renderer", "error", errors.New("device lost\nduring resize"),
				"width", 800, "height", 600)
		})
		if got != tc.want {
			t.Errorf("ETCH_LOG=%q: got %q, want %q", tc.setting, got, tc.want)
		}
	}
}

func TestSupervisedColor(t *testing.T) {
	log := New("GPU")
	t.Setenv("ETCH_LOG", "info")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORFGBG", "")
	t.Setenv("CLICOLOR_FORCE", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("NO_COLOR", "")
	t.Setenv("ETCH_DEV_LOG_COLOR", "1")
	t.Setenv("ETCH_DEV_SUPERVISED", "")
	check := func(color bool) {
		t.Helper()
		got := captureStderr(t, func() {
			log.Warn("retrying")
			log.Error("failed")
		})
		st := term.Styler{Enabled: color}
		clock := st.Timestamp(time.Date(2026, 1, 1, 15, 4, 15, 0, time.UTC))
		want := clock + st.Accent("GPU warning:") + " retrying\n" + clock + st.Failure("GPU error:") + " failed\n"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	check(false) // Not supervised: stderr is a pipe.
	t.Setenv("ETCH_DEV_SUPERVISED", "1")
	check(true)
	t.Setenv("NO_COLOR", "1")
	check(false)
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("ETCH_DEV_LOG_COLOR", "0")
	check(false)
	t.Setenv("ETCH_DEV_SUPERVISED", "")
	check(true)
	DisableColor()
	t.Cleanup(func() { noColor.Store(false) })
	check(false)
}

type contextHandler struct {
	slog.Handler
	seen context.Context
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	h.seen = ctx
	return h.Handler.Handle(ctx, r)
}

func TestBoundLoggerFollowsSetLogger(t *testing.T) {
	t.Setenv("ETCH_LOG", "off")
	log := New("GPU").With("backend", "Metal").WithGroup("frame").With("index", 3)
	var out bytes.Buffer
	h := &contextHandler{Handler: slog.NewJSONHandler(&out, nil)}
	SetLogger(slog.New(h))
	t.Cleanup(func() { SetLogger(nil) })
	log.WarnContext(t.Context(), "skipped", "width", 800)
	if h.seen != t.Context() {
		t.Error("logger dropped the caller's context")
	}
	var got struct {
		Subsystem string `json:"subsystem"`
		Backend   string `json:"backend"`
		Frame     struct {
			Index int `json:"index"`
			Width int `json:"width"`
		} `json:"frame"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Subsystem != "gpu" || got.Backend != "Metal" || got.Frame.Index != 3 || got.Frame.Width != 800 {
		t.Errorf("unexpected attributes: %s", &out)
	}

	SetLogger(nil)
	t.Setenv("ETCH_LOG", "warn")
	t.Setenv("NO_COLOR", "1")
	line := captureStderr(t, func() { log.Warn("skipped", "width", 800) })
	if line != "  15:04:15  GPU warning: skipped (backend=Metal, frame.index=3, frame.width=800)\n" {
		t.Errorf("after reset: %q", line)
	}
}

func TestConcurrentLoggerReplacement(t *testing.T) {
	log := New("GPU").With("backend", "Vulkan")
	t.Setenv("ETCH_LOG", "off")
	t.Cleanup(func() { SetLogger(nil) })
	var out [2]bytes.Buffer
	var wg sync.WaitGroup
	for i := range out {
		l := slog.New(slog.NewTextHandler(&out[i], &slog.HandlerOptions{Level: slog.LevelDebug}))
		wg.Go(func() {
			for range 100 {
				SetLogger(l)
				log.Debug("retry")
			}
		})
	}
	wg.Wait()
	if n := bytes.Count(out[0].Bytes(), []byte("\n")) + bytes.Count(out[1].Bytes(), []byte("\n")); n != 200 {
		t.Errorf("received %d of 200 records", n)
	}
}
