package ctlcmd

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/term"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestInteractiveTreeCtrlCAndSignalRestoreBeforeHighlightNoClientRace(t *testing.T) {
	nodes := []ctlTreeNode{
		{ID: 1, Kind: "VStack", Bounds: ctlRect{W: 200, H: 100}},
		{ID: 2, Parent: 1, Kind: "Button", Bounds: ctlRect{X: 10, Y: 10, W: 80, H: 30}},
	}

	// 1. Ctrl+C (0x03 via NoISIG raw mode) restores terminal BEFORE highlight(0) exactly once.
	var (
		mu             sync.Mutex
		events         []string
		restoreCalls   int
		highlightCalls []uint64
	)
	var out bytes.Buffer
	code := runInteractiveTreeWith(
		bytes.NewReader([]byte{0x03}), // Ctrl+C
		&out,
		80, 24,
		nodes,
		term.Styler{},
		"",
		func(id uint64) {
			mu.Lock()
			highlightCalls = append(highlightCalls, id)
			if id == 0 {
				events = append(events, "highlight_off")
			}
			mu.Unlock()
		},
		nil,
		func() (func(), bool) {
			return func() {
				mu.Lock()
				restoreCalls++
				events = append(events, "restore_term")
				mu.Unlock()
			}, true
		},
		make(chan os.Signal, 1),
		func(int) { t.Error("exitFn should not be called on normal KeyCtrlC exit") },
	)
	if code != 0 {
		t.Fatalf("Ctrl+C exit code = %d, want 0", code)
	}
	if restoreCalls != 1 {
		t.Fatalf("restoreCalls = %d, want 1", restoreCalls)
	}
	if len(events) < 2 || events[0] != "restore_term" || events[1] != "highlight_off" {
		t.Fatalf("expected restore_term strictly before highlight_off, got %v", events)
	}
	if !strings.Contains(out.String(), "\x1b[?25h\x1b[?1049l") {
		t.Fatal("expected cursor show + alt-screen exit sequence on Ctrl+C")
	}

	// 2. Concurrent SIGTERM while refreshFn is hammering a real *ctl.Client must NOT data-race,
	// must write zero TUI render bytes after terminal restore, and must never re-highlight after "highlight off".
	var (
		srvHighMu   sync.Mutex
		srvHighSeq  []string
		highOffSeen atomic.Bool
	)
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", probe.NewRecorder(false), ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			"highlight": func(args []string, _ string) (any, error) {
				arg := ""
				if len(args) > 0 {
					arg = args[0]
				}
				srvHighMu.Lock()
				srvHighSeq = append(srvHighSeq, arg)
				srvHighMu.Unlock()
				if arg == "off" {
					highOffSeen.Store(true)
				}
				return map[string]any{"ok": true}, nil
			},
			"tree": func(_ []string, _ string) (any, error) {
				time.Sleep(15 * time.Millisecond)
				return nodes, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cl.Close()

	var clMu sync.Mutex
	highlightFn := func(id uint64) {
		clMu.Lock()
		defer clMu.Unlock()
		if id == 0 {
			cl.SetCommandTimeout(200 * time.Millisecond)
			_, _ = cl.Command("highlight off")
			cl.SetCommandTimeout(2 * time.Second)
			return
		}
		_, _ = cl.Command(fmt.Sprintf("highlight %d", id))
	}
	refreshFn := func() ([]ctlTreeNode, error) {
		clMu.Lock()
		defer clMu.Unlock()
		r, derr := cl.Command("tree")
		if derr != nil {
			return nil, derr
		}
		if !r.OK {
			return nil, errors.New(r.Error)
		}
		var fresh []ctlTreeNode
		if uerr := json.Unmarshal(r.Data, &fresh); uerr != nil {
			return nil, uerr
		}
		return fresh, nil
	}

	pr, pw := io.Pipe()
	sigCh := make(chan os.Signal, 1)
	var sigRestoreCount atomic.Int32
	var sigExitCode atomic.Int32
	exitDone := make(chan struct{})

	go func() {
		// Trigger 'r' (refreshFn) then immediately send SIGTERM while refreshFn is in flight.
		_, _ = pw.Write([]byte("r"))
		time.Sleep(5 * time.Millisecond)
		sigCh <- syscall.SIGTERM
		<-exitDone
		_ = pw.Close()
	}()

	var out2 bytes.Buffer
	_ = runInteractiveTreeWith(
		pr,
		&out2,
		80, 24,
		nodes,
		term.Styler{},
		"",
		highlightFn,
		refreshFn,
		func() (func(), bool) {
			return func() { sigRestoreCount.Add(1) }, true
		},
		sigCh,
		func(c int) {
			sigExitCode.Store(int32(c))
			close(exitDone)
		},
	)
	if got := sigRestoreCount.Load(); got != 1 {
		t.Fatalf("signal restore count = %d, want 1", got)
	}
	if got := sigExitCode.Load(); got != 143 {
		t.Fatalf("SIGTERM exit code = %d, want 143", got)
	}
	if !highOffSeen.Load() {
		t.Fatal("expected highlight off sent cleanly on SIGTERM")
	}

	// Verify NO bytes were written to terminal output after the restore sequence.
	const restoreSeq = "\x1b[?25h\x1b[?1049l"
	rendered := out2.String()
	idx := strings.Index(rendered, restoreSeq)
	if idx < 0 {
		t.Fatal("missing terminal restore escape sequence on SIGTERM")
	}
	if trailing := rendered[idx+len(restoreSeq):]; trailing != "" {
		t.Fatalf("unexpected TUI bytes written after terminal restore: %q", trailing)
	}

	// Verify NO highlight <id> arrived after "highlight off".
	srvHighMu.Lock()
	seqCopy := append([]string(nil), srvHighSeq...)
	srvHighMu.Unlock()
	if len(seqCopy) == 0 || seqCopy[len(seqCopy)-1] != "off" {
		t.Fatalf("expected final highlight command to be \"off\", got sequence %v", seqCopy)
	}
}
