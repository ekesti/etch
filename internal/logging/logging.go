// Package logging routes Etch runtime diagnostics without changing the app's loggers.
package logging

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/internal/term"
)

var (
	logger     atomic.Pointer[slog.Logger]
	noColor    atomic.Bool
	stderrMu   sync.Mutex
	singleLine = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\x1b", `\x1b`)
)

func SetLogger(l *slog.Logger) { logger.Store(l) }

// DisableColor applies the CLI host's --no-color to Etch's own stderr output.
func DisableColor() { noColor.Store(true) }

// New binds a subsystem once. Even loggers created at package initialization
// follow SetLogger, including loggers derived with With or WithGroup.
func New(name string) *slog.Logger {
	return slog.New(&handler{name: name, subsystem: slog.String("subsystem", strings.ToLower(name))})
}

type handler struct {
	name      string // display name at the root, group name below it
	subsystem slog.Attr
	attrs     []slog.Attr
	parent    *handler
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	child := *h
	child.attrs = append(slices.Clip(h.attrs), attrs...)
	return &child
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &handler{parent: h, name: name}
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return enabled(ctx, logger.Load(), level)
}

func enabled(ctx context.Context, target *slog.Logger, level slog.Level) bool {
	if target != nil {
		return target.Enabled(ctx, level)
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ETCH_LOG"))) {
	case "off":
		return false
	case "debug":
		return level >= slog.LevelDebug
	case "warn":
		return level >= slog.LevelWarn
	case "error":
		return level >= slog.LevelError
	default:
		return level >= slog.LevelInfo
	}
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	// SetLogger can change the destination between Enabled and Handle.
	target := logger.Load()
	if !enabled(ctx, target, r.Level) {
		return nil
	}
	for h.parent != nil {
		attrs := slices.Clip(h.attrs)
		r.Attrs(func(a slog.Attr) bool {
			attrs = append(attrs, a)
			return true
		})
		r = slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
		if len(attrs) > 0 {
			r.AddAttrs(slog.GroupAttrs(h.name, attrs...))
		}
		h = h.parent
	}
	if target != nil {
		// Forward the original call site and context, not a new log call here.
		out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
		out.AddAttrs(h.subsystem)
		out.AddAttrs(h.attrs...)
		r.Attrs(func(a slog.Attr) bool {
			out.AddAttrs(a)
			return true
		})
		return target.Handler().Handle(ctx, out)
	}
	return h.writeStderr(r)
}

func (h *handler) writeStderr(r slog.Record) error {
	st := stderrStyler()
	label := h.name + ":"
	switch {
	case r.Level >= slog.LevelError:
		label = st.Failure(h.name + " error:")
	case r.Level >= slog.LevelWarn:
		label = st.Accent(h.name + " warning:")
	case r.Level < slog.LevelInfo:
		label = st.Dim(h.name + " debug:")
	}
	msg := r.Message
	var details []string
	var add func(string, slog.Attr)
	add = func(prefix string, a slog.Attr) {
		a.Value = a.Value.Resolve()
		switch {
		case a.Equal(slog.Attr{}):
			return
		case a.Value.Kind() == slog.KindGroup:
			if a.Key != "" {
				prefix += a.Key + "."
			}
			for _, child := range a.Value.Group() {
				add(prefix, child)
			}
		case prefix == "" && a.Key == "error":
			msg += ": " + a.Value.String()
		default:
			details = append(details, prefix+a.String())
		}
	}
	for _, a := range h.attrs {
		add("", a)
	}
	r.Attrs(func(a slog.Attr) bool {
		add("", a)
		return true
	})
	msg = singleLine.Replace(msg)
	if len(details) > 0 {
		msg += st.Dim(" (" + singleLine.Replace(strings.Join(details, ", ")) + ")")
	}
	if !r.Time.IsZero() {
		label = st.Timestamp(r.Time) + label
	}
	stderrMu.Lock()
	_, err := fmt.Fprintln(os.Stderr, label, msg)
	stderrMu.Unlock()
	return err
}

func stderrStyler() term.Styler {
	if noColor.Load() || strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return term.Styler{}
	}
	// The dev supervisor forwards the child's pipe to its own stderr.
	if os.Getenv("ETCH_DEV_SUPERVISED") == "1" {
		switch os.Getenv("ETCH_DEV_LOG_COLOR") {
		case "0":
			return term.Styler{}
		case "1":
			return term.ColorStyler()
		}
	}
	return term.NewStyler(os.Stderr, false)
}
