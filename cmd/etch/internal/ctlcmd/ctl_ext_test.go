package ctlcmd

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

func TestParseCLIChainStepAndRuleBuild(t *testing.T) {
	st, err := parseCLIChainStep(`[id=s1] if:prev.ok == true => screenshot -o relative/shot-{frame}.png`)
	if err != nil {
		t.Fatalf("parseCLIChainStep: %v", err)
	}
	if st.ID != "s1" || st.If != "prev.ok == true" || !filepath.IsAbs(strings.TrimPrefix(strings.Fields(st.Cmd)[2], "")) {
		t.Fatalf("unexpected parsed step: %+v", st)
	}

	wu, err := parseCLIChainStep(`unless:prev.idle == true => wait-until:audit idle?idle == true@2s`)
	if err != nil {
		t.Fatalf("parseCLIChainStep wait-until: %v", err)
	}
	if wu.Unless != "prev.idle == true" || wu.WaitUntil == nil || wu.WaitUntil.Cmd != "audit idle" || wu.WaitUntil.TimeoutMS != 2000 {
		t.Fatalf("unexpected wait-until step: %+v", wu)
	}

	line, _, waitDur, hasWait, err := buildRuleCommand([]string{
		"rule", "add", "--on", "frame.jank", "--once", "--post-frames", "2",
		"--do", "wait:10ms", "--do", "screenshot -o /tmp/a.png", "--wait", "3s",
	}, defaultCtlCLIOpts())
	if err != nil {
		t.Fatalf("buildRuleCommand: %v", err)
	}
	if !hasWait || waitDur != 3*time.Second || !strings.HasPrefix(line, "rule add ") {
		t.Fatalf("unexpected buildRuleCommand result: line=%q waitDur=%v hasWait=%v", line, waitDur, hasWait)
	}
	var spec ctl.RuleSpec
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "rule add ")), &spec); err != nil {
		t.Fatalf("unmarshal built rule spec: %v", err)
	}
	if spec.When != "frame.jank" || spec.MaxFires != 1 || spec.PostFrames != 2 || len(spec.Actions) != 2 {
		t.Fatalf("unexpected built RuleSpec: %+v", spec)
	}
}

func TestCtlCLIExtEndToEndScreenshotChainAndWhenWait(t *testing.T) {
	probe.SetGlobalMask(probe.MaskOff)
	rec := probe.NewRecorder(false)

	srv, err := ctl.ListenWithOptions("127.0.0.1:0", rec, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdScreenshot: func(args []string, rawArgs string) (any, error) {
				req, perr := ctl.ParseScreenshotArgs(args, rawArgs)
				if perr != nil {
					return nil, perr
				}
				if req.Out != "" {
					if mkErr := os.MkdirAll(filepath.Dir(req.Out), 0o755); mkErr != nil {
						return nil, mkErr
					}
					if wErr := os.WriteFile(req.Out, []byte("PNGDATA"), 0o644); wErr != nil {
						return nil, wErr
					}
				}
				return ctl.ScreenshotResult{
					Path:       req.Out,
					Width:      320,
					Height:     200,
					FullWidth:  320,
					FullHeight: 200,
					Scale:      1,
					Backend:    "software",
					Format:     "png",
					Bytes:      2048,
					SHA256:     "abcdef1234567890",
					FrameSeq:   12,
					RenderMS:   1.25,
					EncodeMS:   0.75,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions: %v", err)
	}
	defer srv.Close()

	dir := t.TempDir()

	// 1. `etch ctl screenshot -o ...`
	shotPath := filepath.Join(dir, "direct.png")
	var out, errBuf bytes.Buffer
	code := runWithIO([]string{"--addr", srv.Addr(), "--no-color", "shot", "-o", shotPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("shot exit=%d stderr=%q stdout=%q", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), shotPath) || !strings.Contains(out.String(), "320x200") {
		t.Fatalf("unexpected shot output:\n%s", out.String())
	}

	// 2. `etch ctl chain`
	out.Reset()
	errBuf.Reset()
	chainShot := filepath.Join(dir, "chained.png")
	code = runWithIO([]string{
		"--addr", srv.Addr(), "--no-color",
		"chain", "ping", "if:prev.pong == true => screenshot -o " + chainShot,
	}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("chain exit=%d stderr=%q stdout=%q", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), "Chain") || !strings.Contains(out.String(), chainShot) {
		t.Fatalf("unexpected chain output:\n%s", out.String())
	}

	// 3. `etch ctl when "frame.jank" --once --do "screenshot -o ..." --wait 3s`
	go func() {
		time.Sleep(100 * time.Millisecond)
		rec.Record(probe.FrameRecord{Frame: 42, Total: 30 * time.Millisecond})
	}()
	out.Reset()
	errBuf.Reset()
	whenShot := filepath.Join(dir, "jank-{frame}.png")
	code = runWithIO([]string{
		"--addr", srv.Addr(), "--no-color",
		"when", "frame.jank", "--once", "--do", "screenshot -o " + whenShot, "--wait", "3s",
	}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("when --wait exit=%d stderr=%q stdout=%q", code, errBuf.String(), out.String())
	}
	expectedPath := filepath.Join(dir, "jank-42.png")
	if !strings.Contains(out.String(), "FIRED") || !strings.Contains(out.String(), expectedPath) {
		t.Fatalf("unexpected when --wait output:\n%s", out.String())
	}
	if _, statErr := os.Stat(expectedPath); statErr != nil {
		t.Fatalf("expected file %q on disk: %v", expectedPath, statErr)
	}
}

func TestFormatExtHumanHelpers(t *testing.T) {
	st := term.NewStyler(&bytes.Buffer{}, true)
	rawList, _ := json.Marshal([]ctl.RuleStatus{
		{ID: "r1", Event: "frame", When: "frame.jank", Enabled: true, Fires: 2, MaxFires: 5, ActionCount: 1},
	})
	formatted := formatRuleHuman(rawList, st, 20)
	if !strings.Contains(formatted, "r1") || !strings.Contains(formatted, "frame.jank") || !strings.Contains(formatted, "2/5") {
		t.Fatalf("unexpected formatted rule list:\n%s", formatted)
	}
}
