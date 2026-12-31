package ctlcmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

type devtoolsTestHarness struct {
	upstream *ctl.Server
	host     *ctl.Server

	mu         sync.Mutex
	mountCfg   ctl.MountConfig
	overrides  []ctl.NodeOverridePatch
	vaultItems map[string]any
	clearedCap bool
}

func newDevToolsTestHarness(t *testing.T) *devtoolsTestHarness {
	t.Helper()
	gap := float32(12)
	bg := "#18181B"
	h := &devtoolsTestHarness{
		mountCfg: ctl.MountConfig{
			Mode:   ctl.MountAttachedPanel,
			Edge:   "right",
			Open:   true,
			Width:  360,
			Height: 640,
		},
		overrides: []ctl.NodeOverridePatch{
			{NodeID: 7, TestID: "card", Gap: &gap, Bg: &bg},
		},
		vaultItems: map[string]any{
			"counter":   42,
			"activeTab": "overview",
		},
	}

	// Upstream Process B server with DisableGlobals: true and view/probe commands.
	upRec := probe.NewRecorder(true)
	upSrv, err := ctl.ListenWithOptions("127.0.0.1:0", upRec, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdAudit: func(args []string, _ string) (any, error) {
				sub := "all"
				if len(args) > 0 {
					sub = strings.ToLower(args[0])
				}
				layoutRes := ctl.AuditLayoutResult{
					NodeCount: 42,
					Issues: []ctl.LayoutIssue{
						{
							Kind:         "zero_size",
							NodeID:       9,
							TestID:       "empty-pill",
							Detail:       "visible node laid out at 0x20",
							Bounds:       ctl.Rect{X: 10, Y: 20, W: 0, H: 20},
							ParentBounds: ctl.Rect{X: 0, Y: 0, W: 400, H: 200},
						},
						{
							Kind:   "overflow_x",
							NodeID: 14,
							Label:  "Long Title",
							Detail: "exceeds parent width by 24px",
							Bounds: ctl.Rect{X: 0, Y: 40, W: 424, H: 24},
						},
					},
				}
				idleRes := ctl.AuditIdleResult{
					Idle:                    false,
					ActiveChannels:          1,
					ActiveInteractiveLeases: 1,
					PendingScopes:           2,
					Blockers: []ctl.IdleBlocker{
						{Kind: "motion", ID: "dock-x", Detail: "v=12.4"},
						{Kind: "scope", ID: "sidebar.list"},
					},
				}
				parityRes := ctl.AuditParityResult{
					OK:                true,
					Backend:           "metal",
					Viewport:          [2]int{800, 600},
					Scale:             2,
					PixelChecked:      true,
					MaxDelta:          0,
					TotalPixels:       800 * 600,
					DrawableDeferrals: 2,
				}
				switch sub {
				case "layout":
					return layoutRes, nil
				case "idle":
					return idleRes, nil
				case "parity":
					return parityRes, nil
				case "all":
					return ctl.AuditAllResult{Layout: &layoutRes, Idle: &idleRes, Parity: &parityRes}, nil
				default:
					return nil, fmt.Errorf("unknown audit subcommand %q", sub)
				}
			},
			ctl.CmdTasks: func(args []string, _ string) (any, error) {
				if len(args) > 0 && args[0] == "clear" {
					return ctl.TasksResult{ActiveCount: 1, TotalStarted: 2}, nil
				}
				return ctl.TasksResult{
					ActiveCount:   1,
					TotalStarted:  2,
					TotalCanceled: 1,
					TotalRestarts: 1,
					Active: []ctl.TaskInfo{
						{
							ID:      2,
							ScopeID: 7,
							NodeID:  11,
							TestID:  "search-results",
							Key:     "query=go",
							KeyType: "string",
							Status:  "running",
							AgeMS:   42.5,
						},
					},
					History: []ctl.TaskInfo{
						{
							ID:           1,
							ScopeID:      7,
							NodeID:       11,
							Key:          "query=g",
							Status:       "canceled",
							CancelReason: "key_changed",
							DurationMS:   12.0,
							DrainMS:      0.4,
						},
					},
				}, nil
			},
			ctl.CmdInput: func(args []string, _ string) (any, error) {
				if len(args) > 0 && args[0] == "log" {
					args = args[1:]
				}
				events := []ctl.InputEventRecord{
					{
						Seq:          1,
						TimestampNS:  1000,
						Kind:         "PointerMove",
						X:            50,
						Y:            60,
						Outcome:      "Ignored",
						TargetNodeID: 2,
					},
					{
						Seq:          2,
						TimestampNS:  2000,
						Kind:         "PointerDown",
						X:            100,
						Y:            200,
						Outcome:      "Handled",
						TargetNodeID: 7,
						TargetTestID: "submit-btn",
						HitStack:     []uint64{1, 3, 7},
						CapturedBy:   7,
					},
					{
						Seq:         3,
						TimestampNS: 3000,
						Kind:        "KeyDown",
						Key:         "Enter",
						Outcome:     "Blocked",
						BlockedBy:   "modal-scrim",
					},
				}
				lim := 0
				for i := 0; i < len(args); i++ {
					if args[i] == "--limit" && i+1 < len(args) {
						_, _ = fmt.Sscanf(args[i+1], "%d", &lim)
						i++
					} else if _, serr := fmt.Sscanf(args[i], "%d", &lim); serr == nil {
					}
				}
				if lim > 0 && lim < len(events) {
					events = events[len(events)-lim:]
				}
				return ctl.ExplainInputResult{Events: events}, nil
			},
			ctl.CmdNode: func(args []string, rawArgs string) (any, error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				if len(args) > 0 && strings.EqualFold(args[0], "override") {
					args = args[1:]
					if idx := strings.Index(strings.ToLower(rawArgs), "override"); idx >= 0 {
						rawArgs = strings.TrimSpace(rawArgs[idx+len("override"):])
					}
				}
				op := "get"
				if len(args) > 0 {
					op = strings.ToLower(args[0])
				}
				switch op {
				case "get":
					cp := slices.Clone(h.overrides)
					return ctl.NodeOverrideResult{
						Active:    cp,
						GoSnippet: `.Gap(12).Bg(ui.Hex(0x18181B))`,
					}, nil
				case "set":
					payload := strings.TrimSpace(strings.TrimPrefix(rawArgs, args[0]))
					var patch ctl.NodeOverridePatch
					if err := json.Unmarshal([]byte(payload), &patch); err != nil {
						return nil, err
					}
					replaced := false
					for i := range h.overrides {
						if h.overrides[i].NodeID == patch.NodeID {
							h.overrides[i] = patch
							replaced = true
							break
						}
					}
					if !replaced {
						h.overrides = append(h.overrides, patch)
					}
					return ctl.NodeOverrideResult{
						Active:    slices.Clone(h.overrides),
						GoSnippet: fmt.Sprintf(`// node #%d updated`, patch.NodeID),
					}, nil
				case "clear":
					if len(args) >= 2 {
						var id uint64
						if _, serr := fmt.Sscanf(args[1], "%d", &id); serr == nil {
							var kept []ctl.NodeOverridePatch
							for _, o := range h.overrides {
								if o.NodeID != id {
									kept = append(kept, o)
								}
							}
							h.overrides = kept
						}
					} else {
						h.overrides = nil
					}
					return ctl.NodeOverrideResult{Active: slices.Clone(h.overrides)}, nil
				default:
					return nil, fmt.Errorf("unknown op %q", op)
				}
			},
			ctl.CmdJank: func(args []string, _ string) (any, error) {
				frames := []ctl.JankFrameEntry{
					{
						Seq:         11,
						TimestampNS: 1000,
						TotalNS:     19_500_000,
						BuildNS:     3_000_000,
						RenderNS:    5_000_000,
						DirtyScopes: []string{"sidebar.tree"},
						PrimCount:   120,
						BatchCount:  4,
						CaptureID:   2,
					},
					{
						Seq:         12,
						TimestampNS: 2000,
						TotalNS:     24_000_000,
						BuildNS:     4_000_000,
						RenderNS:    5_000_000,
						DirtyScopes: []string{"dashboard.root", "chart.grid"},
						PrimCount:   240,
						BatchCount:  8,
						CaptureID:   3,
					},
				}
				lim := 0
				for i := 0; i < len(args); i++ {
					if args[i] == "bundle" {
						continue
					}
					if args[i] == "--limit" && i+1 < len(args) {
						_, _ = fmt.Sscanf(args[i+1], "%d", &lim)
						i++
					} else if _, serr := fmt.Sscanf(args[i], "%d", &lim); serr == nil {
					}
				}
				if lim > 0 && lim < len(frames) {
					frames = frames[len(frames)-lim:]
				}
				return ctl.JankBundleResult{
					ThresholdMS: 16.6,
					Frames:      frames,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions upstream: %v", err)
	}
	t.Cleanup(func() { _ = upSrv.Close() })
	h.upstream = upSrv

	// Process A aggregator server proxying unknown commands to upstream.
	hostSrv, err := ctl.ListenWithOptions("127.0.0.1:0", nil, ctl.ServerOptions{
		DisableGlobals: true,
		Capabilities: func() ctl.Capabilities {
			return ctl.Capabilities{
				LiveHost:      true,
				AttachedPanel: true,
				FrameCapture:  true,
				ExplainPixel:  true,
				StateVault:    true,
			}
		},
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdPixel: func(args []string, _ string) (any, error) {
				return ctl.ExplainPixelResult{
					X:    120,
					Y:    240,
					RGBA: [4]uint8{22, 22, 26, 242},
					Hex:  "#16161AF2",
					Primitives: []ctl.PixelPrimHit{
						{Index: 0, Kind: "rect", NodeID: 7, Transform: 1, Bounds: ctl.Rect{X: 100, Y: 200, W: 80, H: 60}},
					},
					L2HitIDs:    []uint64{1, 7},
					L2TopTestID: "Summary Card",
				}, nil
			},
			ctl.CmdVault: func(args []string, _ string) (any, error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				op := "list"
				if len(args) > 0 {
					op = strings.ToLower(args[0])
				}
				if op == "clear" {
					n := len(h.vaultItems)
					h.vaultItems = map[string]any{}
					return map[string]any{"cleared": true, "removed": n}, nil
				}
				entries := make([]map[string]any, 0, len(h.vaultItems))
				for k, v := range h.vaultItems {
					entries = append(entries, map[string]any{
						"key":   k,
						"type":  fmt.Sprintf("%T", v),
						"value": v,
					})
				}
				return map[string]any{"entries": entries, "count": len(entries)}, nil
			},
			ctl.CmdMount: func(args []string, rawArgs string) (any, error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				if len(args) > 0 && strings.EqualFold(args[0], "set") {
					payload := strings.TrimSpace(strings.TrimPrefix(rawArgs, args[0]))
					var next ctl.MountConfig
					if err := json.Unmarshal([]byte(payload), &next); err != nil {
						return nil, err
					}
					h.mountCfg = next
				}
				return h.mountCfg, nil
			},
		},
		Fallback: func(rawLine string) (ctl.Response, bool, error) {
			cl, derr := ctl.Dial(upSrv.Addr())
			if derr != nil {
				return ctl.Response{}, false, derr
			}
			defer cl.Close()
			resp, cerr := cl.Command(rawLine)
			if cerr != nil {
				return ctl.Response{}, false, cerr
			}
			return resp, true, nil
		},
	})
	if err != nil {
		t.Fatalf("ListenWithOptions host: %v", err)
	}
	t.Cleanup(func() { _ = hostSrv.Close() })
	h.host = hostSrv
	return h
}

func runCLIForTest(addr string, args ...string) (int, string, string) {
	var out, errBuf bytes.Buffer
	full := append([]string{"--addr", addr}, args...)
	code := Run(full, nil, &out, &errBuf, nil)
	return code, out.String(), errBuf.String()
}

func TestDevToolsCLIJSONAndFormattedOutput(t *testing.T) {
	t.Parallel()
	h := newDevToolsTestHarness(t)
	addr := h.host.Addr()
	colorSt := term.Styler{Enabled: true}
	plainSt := term.Styler{Enabled: false}

	// 1. capabilities (--json + formatted TTY/plain)
	code, out, errOut := runCLIForTest(addr, "--json", "capabilities")
	if code != 0 || errOut != "" {
		t.Fatalf("capabilities --json failed (%d): %s", code, errOut)
	}
	var capResp struct {
		OK   bool             `json:"ok"`
		Data ctl.Capabilities `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &capResp); err != nil || !capResp.OK || !capResp.Data.LiveHost || !capResp.Data.ExplainPixel {
		t.Fatalf("unexpected capabilities JSON: err=%v out=%s", err, out)
	}
	code, humanCap, _ := runCLIForTest(addr, "capabilities")
	if code != 0 || !strings.Contains(humanCap, "Capabilities") || !strings.Contains(humanCap, "live_host=yes") {
		t.Fatalf("unexpected capabilities human output: code=%d out=%s", code, humanCap)
	}

	// 2. audit layout
	code, out, errOut = runCLIForTest(addr, "--json", "audit", "layout")
	if code != 0 || errOut != "" {
		t.Fatalf("audit layout --json failed (%d): %s", code, errOut)
	}
	var layoutResp struct {
		OK   bool                  `json:"ok"`
		Data ctl.AuditLayoutResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &layoutResp); err != nil || !layoutResp.OK || layoutResp.Data.NodeCount != 42 || len(layoutResp.Data.Issues) != 2 {
		t.Fatalf("unexpected audit layout JSON: err=%v out=%s", err, out)
	}
	code, humanLayout, _ := runCLIForTest(addr, "audit", "layout")
	if code != 0 || !strings.Contains(humanLayout, "empty-pill") || !strings.Contains(humanLayout, "overflow_x") {
		t.Fatalf("unexpected audit layout human output: %s", humanLayout)
	}

	// 3. audit idle & audit all
	code, out, _ = runCLIForTest(addr, "--json", "audit", "idle")
	if code != 0 {
		t.Fatalf("audit idle --json failed: %d", code)
	}
	var idleResp struct {
		OK   bool                `json:"ok"`
		Data ctl.AuditIdleResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &idleResp); err != nil || idleResp.Data.Idle || idleResp.Data.ActiveChannels != 1 {
		t.Fatalf("unexpected audit idle JSON: %s", out)
	}
	code, humanIdle, _ := runCLIForTest(addr, "audit", "idle")
	if code != 0 || !strings.Contains(humanIdle, "BUSY") || !strings.Contains(humanIdle, "dock-x") {
		t.Fatalf("unexpected audit idle human output: %s", humanIdle)
	}
	code, humanAll, _ := runCLIForTest(addr, "audit", "all")
	if code != 0 || !strings.Contains(humanAll, "Layout Audit") || !strings.Contains(humanAll, "Idle Audit") {
		t.Fatalf("unexpected audit all human output: %s", humanAll)
	}

	// 4. input [log [limit]]
	code, out, _ = runCLIForTest(addr, "--json", "input", "log", "2")
	if code != 0 {
		t.Fatalf("input log 2 --json failed: %d", code)
	}
	var inputResp struct {
		OK   bool                   `json:"ok"`
		Data ctl.ExplainInputResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &inputResp); err != nil || len(inputResp.Data.Events) != 2 {
		t.Fatalf("expected 2 events from input log 2, got err=%v out=%s", err, out)
	}
	code, humanInput, _ := runCLIForTest(addr, "input", "log")
	if code != 0 || !strings.Contains(humanInput, "submit-btn") || !strings.Contains(humanInput, "modal-scrim") {
		t.Fatalf("unexpected input log human output: %s", humanInput)
	}

	// 5. pixel <x> <y>
	code, out, _ = runCLIForTest(addr, "--json", "pixel", "120", "240")
	if code != 0 {
		t.Fatalf("pixel --json failed: %d", code)
	}
	var pxResp struct {
		OK   bool                   `json:"ok"`
		Data ctl.ExplainPixelResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &pxResp); err != nil || pxResp.Data.Hex != "#16161AF2" || pxResp.Data.X != 120 || pxResp.Data.Y != 240 {
		t.Fatalf("unexpected pixel JSON: %s", out)
	}
	code, humanPx, _ := runCLIForTest(addr, "pixel", "120", "240")
	if code != 0 || !strings.Contains(humanPx, "#16161AF2") || !strings.Contains(humanPx, "Summary Card") {
		t.Fatalf("unexpected pixel human output: %s", humanPx)
	}

	// 8. node override [get|set <json>|clear [id]]
	code, humanOverride, _ := runCLIForTest(addr, "node", "override", "get")
	if code != 0 || !strings.Contains(humanOverride, "#7") || !strings.Contains(humanOverride, ".Gap(12)") {
		t.Fatalf("unexpected node override get output: %s", humanOverride)
	}
	code, out, errOut = runCLIForTest(addr, "--json", "node", "override", "set", "{\n  \"node_id\": 19,\n  \"gap\": 8\n}")
	if code != 0 || errOut != "" {
		t.Fatalf("node override set --json failed (%d): %s", code, errOut)
	}
	var ovResp struct {
		OK   bool                   `json:"ok"`
		Data ctl.NodeOverrideResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &ovResp); err != nil || len(ovResp.Data.Active) != 2 {
		t.Fatalf("unexpected node override set JSON: %s", out)
	}
	code, _, _ = runCLIForTest(addr, "node", "override", "clear", "19")
	if code != 0 {
		t.Fatalf("node override clear 19 failed: %d", code)
	}
	code, out, _ = runCLIForTest(addr, "--json", "node", "override", "clear")
	if code != 0 {
		t.Fatalf("node override clear failed: %d", code)
	}
	if err := json.Unmarshal([]byte(out), &ovResp); err != nil || len(ovResp.Data.Active) != 0 {
		t.Fatalf("expected empty active overrides after clear, got: %s", out)
	}

	// 9. vault [list|clear]
	code, humanVault, _ := runCLIForTest(addr, "vault", "list")
	if code != 0 || !strings.Contains(humanVault, "State Vault") || !strings.Contains(humanVault, "counter") {
		t.Fatalf("unexpected vault list output: %s", humanVault)
	}
	code, out, _ = runCLIForTest(addr, "--json", "vault", "clear")
	if code != 0 || !strings.Contains(out, `"cleared":true`) {
		t.Fatalf("unexpected vault clear JSON: code=%d out=%s", code, out)
	}

	// 10. mount [get|set <json>]
	code, humanMount, _ := runCLIForTest(addr, "mount", "get")
	if code != 0 || !strings.Contains(humanMount, "attached_panel") || !strings.Contains(humanMount, "360x640") {
		t.Fatalf("unexpected mount get output: %s", humanMount)
	}
	code, out, errOut = runCLIForTest(addr, "--json", "mount", "set", `{"mode":"detached_window","open":true,"width":480,"height":720}`)
	if code != 0 || errOut != "" {
		t.Fatalf("mount set --json failed (%d): %s", code, errOut)
	}
	var mountResp struct {
		OK   bool            `json:"ok"`
		Data ctl.MountConfig `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &mountResp); err != nil || mountResp.Data.Mode != ctl.MountDetachedWindow || mountResp.Data.Width != 480 {
		t.Fatalf("unexpected mount set JSON: %s", out)
	}

	// Verify TTY ANSI colorized formatting vs plain formatting on live server responses.
	cl, err := ctl.Dial(addr)
	if err != nil {
		t.Fatalf("Dial host: %v", err)
	}
	defer cl.Close()

	liveChecks := []struct {
		cmdLine string
		sub     string
		want    string
	}{
		{"capabilities", ctl.CmdCapabilities, "Capabilities"},
		{"audit layout", ctl.CmdAudit, "Layout Audit"},
		{"audit idle", ctl.CmdAudit, "Idle Audit"},
		{"tasks", ctl.CmdTasks, "Tasks X-Ray"},
		{"input log", ctl.CmdInput, "Input Attribution"},
		{"node override get", ctl.CmdNode, "Node Overrides"},
		{"vault list", ctl.CmdVault, "State Vault"},
		{"mount get", ctl.CmdMount, "DevTools Mount"},
	}
	for _, tc := range liveChecks {
		resp, cerr := cl.Command(tc.cmdLine)
		if cerr != nil || !resp.OK {
			t.Fatalf("command %q failed: err=%v resp=%+v", tc.cmdLine, cerr, resp)
		}
		opts := ctlFormatOpts{Limit: 20, Width: 80}
		colored := formatCtlResponse(tc.sub, resp.Data, colorSt, opts)
		if !strings.Contains(colored, "\x1b[") || !strings.Contains(colored, tc.want) {
			t.Fatalf("expected ANSI-colored %q output for %q, got:\n%q", tc.want, tc.cmdLine, colored)
		}
		plain := formatCtlResponse(tc.sub, resp.Data, plainSt, opts)
		if !strings.HasPrefix(plain, tc.want) || ansiStyle.ReplaceAllString(colored, "") != plain {
			t.Fatalf("expected the same layout with or without color for %q:\n%s\n%s", tc.cmdLine, plain, colored)
		}
	}
}

func TestCtlColorAndRawProtocols(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	t.Setenv("NO_COLOR", "")
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", nil, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			"tree": func(_ []string, _ string) (any, error) { return []ctlTreeNode{{ID: 1, Kind: "Root"}}, nil },
			"echo": func(_ []string, raw string) (any, error) { return raw, nil },
			"fail": func(_ []string, _ string) (any, error) { return nil, fmt.Errorf("no target") },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	addr := srv.Addr()
	code, colored, stderr := runCLIForTest(addr, "ping")
	if code != 0 || stderr != "" || !ansiStyle.MatchString(colored) {
		t.Fatalf("forced color: exit=%d stdout=%q stderr=%q", code, colored, stderr)
	}
	code, out, stderr := runCLIForTest(addr, "--no-color", "ping")
	if code != 0 || stderr != "" || out != ansiStyle.ReplaceAllString(colored, "") {
		t.Fatalf("--no-color: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runCLIForTest(addr, "--no-color", "tree", "-i")
	if code != 0 || !strings.Contains(out, "Root #1") || !strings.HasPrefix(stderr, "Warning:") || strings.Contains(out+stderr, "\x1b[") {
		t.Fatalf("non-TTY tree: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runCLIForTest(addr, "--json", "raw", "echo", "--help", "--no-color", "--limit", "3")
	if code != 0 || stderr != "" || out != `{"ok":true,"data":"--help --no-color --limit 3"}`+"\n" {
		t.Fatalf("raw JSON: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runCLIForTest(addr, "--json", "raw", "fail")
	if code != 1 || out != "" || stderr != `{"ok":false,"error":"no target"}`+"\n" {
		t.Fatalf("JSON failure: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runCLIForTest(addr, "raw", "fail")
	if code != 1 || out != "" || !ansiStyle.MatchString(stderr) || ansiStyle.ReplaceAllString(stderr, "") != "Error: no target\n" {
		t.Fatalf("human failure: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = runCLIForTest(addr, "--no-color", "raw", "fail")
	if code != 1 || out != "" || stderr != "Error: no target\n" {
		t.Fatalf("plain failure: exit=%d stdout=%q stderr=%q", code, out, stderr)
	}
}

func TestDevToolsCLIValidation(t *testing.T) {
	t.Parallel()

	badCases := [][]string{
		{"capabilities", "extra"},
		{"audit", "bogus"},
		{"audit", "layout", "extra"},
		{"tasks", "bogus"},
		{"tasks", "-1"},
		{"input", "-1"},
		{"input", "abc"},
		{"node", "override", "set"},
		{"node", "override", "set", "{not-json"},
		{"node", "override", "clear", "1", "2"},
		{"node", "override", "bogus"},
		{"vault", "bogus"},
		{"mount", "set"},
		{"mount", "set", "{not-json"},
		{"mount", "bogus"},
	}
	for _, args := range badCases {
		var o, e bytes.Buffer
		c := Run(args, nil, &o, &e, nil)
		if c != 2 {
			t.Fatalf("expected exit code 2 for %v, got %d (err=%q)", args, c, e.String())
		}
	}
}

func TestDevToolsFormattersEdgeCases(t *testing.T) {
	t.Parallel()
	plain := term.Styler{Enabled: false}

	if out := formatAuditLayoutHuman(jsontext.Value(`{"node_count":15,"issues":[]}`), plain, 20); !strings.Contains(out, "no layout issues detected") {
		t.Fatalf("unexpected empty audit-layout output: %s", out)
	}
	if out := formatAuditIdleHuman(jsontext.Value(`{"idle":true,"active_channels":0,"pending_scopes":0}`), plain); !strings.Contains(out, "IDLE") {
		t.Fatalf("unexpected idle audit-idle output: %s", out)
	}
	if out := formatL1Human(jsontext.Value(`{"surface":{"frame_seq":7},"pacer":{"frames":7},"probe":{"total_frames":7},"telemetry":{"item_count":10,"param_count":4,"transform_count":2,"clip_count":1,"glyph_run_count":3,"active_channels":5,"active_interactive_leases":2,"buffer_age_hits":6,"cull_mode":1,"memoryless_depth":2,"scratch_rt_bytes":4096,"snapshot_build_ns":250000}}`), plain, 80); !strings.Contains(out, "items=10") || !strings.Contains(out, "cull=gpu") || !strings.Contains(out, "active_ch=5") {
		t.Fatalf("unexpected L1 telemetry output: %s", out)
	}
	if out := formatXrayHuman(jsontext.Value(`{"backend":"metal","surfaces":1,"telemetry":{"item_count":8,"param_count":3,"transform_count":2,"clip_count":1,"glyph_run_count":1,"active_channels":2,"active_interactive_leases":1,"buffer_age_hits":3,"cull_mode":0,"memoryless_depth":1,"scratch_rt_bytes":2048,"snapshot_build_ns":120000}}`), plain, 80); !strings.Contains(out, "Scene X-Ray") || !strings.Contains(out, "items=8") {
		t.Fatalf("unexpected Xray telemetry output: %s", out)
	}
	if out := formatTasksHuman(jsontext.Value(`{"active_count":1,"canceling_count":1,"leak_suspects":1,"total_started":3,"total_completed":1,"total_canceled":1,"total_restarts":1,"active":[{"id":3,"scope_id":4,"node_id":9,"test_id":"feed","key":"page=2","status":"canceling","cancel_reason":"unmount","age_ms":900,"drain_ms":650,"leak_suspect":true}]}`), plain, 20); !strings.Contains(out, "1 leak suspect") || !strings.Contains(out, "page=2") {
		t.Fatalf("unexpected tasks human output: %s", out)
	}
	if out := formatTasksHuman(jsontext.Value(`{"active_count":0,"total_started":0,"total_completed":0,"total_canceled":0,"total_restarts":0}`), plain, 20); !strings.Contains(out, "no active ui.Task goroutines") {
		t.Fatalf("unexpected empty tasks output: %s", out)
	}
	if out := formatExplainInputHuman(jsontext.Value(`{"events":[]}`), plain, 20); !strings.Contains(out, "no input events recorded") {
		t.Fatalf("unexpected empty explain-input output: %s", out)
	}
	if out := formatVaultHuman(jsontext.Value(`["alpha","beta","gamma"]`), plain, 2); !strings.Contains(out, "showing 2 of 3") {
		t.Fatalf("unexpected sliced vault string-list output: %s", out)
	}
}

func TestDevToolsCLIConcurrentRace(t *testing.T) {
	t.Parallel()
	h := newDevToolsTestHarness(t)
	addr := h.host.Addr()

	cmds := [][]string{
		{"--json", "capabilities"},
		{"audit", "layout"},
		{"audit", "idle"},
		{"audit", "parity"},
		{"input", "log", "2"},
		{"node", "override", "get"},
		{"vault", "list"},
		{"mount", "get"},
	}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < len(cmds); i++ {
				args := cmds[(worker+i)%len(cmds)]
				code, out, errOut := runCLIForTest(addr, args...)
				if code != 0 || strings.TrimSpace(out) == "" || errOut != "" {
					t.Errorf("concurrent cmd %v failed: code=%d out=%q err=%q", args, code, out, errOut)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestCtlCallsitesTreeDisplayAndTraceStopReplayFile(t *testing.T) {
	t.Parallel()
	var replayedRaw string
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", probe.NewRecorder(false), ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdCallsites: func(args []string, _ string) (any, error) {
				return map[string]bool{"enabled": len(args) > 0 && args[0] == "on"}, nil
			},
			"trace": func(args []string, rawArgs string) (any, error) {
				if len(args) > 0 && args[0] == "stop" {
					return map[string]any{
						"recording": false,
						"count":     1,
						"events":    []map[string]any{{"OffsetNS": 0, "Event": map[string]any{"Kind": 1, "X": 10, "Y": 20}}},
					}, nil
				}
				if len(args) > 0 && args[0] == "replay" {
					replayedRaw = rawArgs
					return map[string]int{"replayed": 1}, nil
				}
				return map[string]any{"recording": false, "count": 0}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	addr := srv.Addr()
	code, out, errOut := runCLIForTest(addr, ctl.CmdCallsites, "on")
	if code != 0 || errOut != "" || !strings.Contains(out, "Callsites") || !strings.Contains(out, "enabled") {
		t.Fatalf("callsites on failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Render callsite in human tree output.
	tree := formatTreeHuman([]ctlTreeNode{{ID: 7, Kind: "Box", Visible: true, Callsite: "app/main.go:42"}}, term.Styler{}, ctlFormatOpts{Width: 120})
	if !strings.Contains(tree, "@app/main.go:42") {
		t.Fatalf("tree missing callsite: %q", tree)
	}

	// trace stop -o <file> and trace replay <file>
	tracePath := filepath.Join(t.TempDir(), "recorded.json")
	code, out, errOut = runCLIForTest(addr, "trace", "stop", "-o", tracePath)
	if code != 0 || errOut != "" || !strings.Contains(out, "Wrote trace") {
		t.Fatalf("trace stop -o failed: code=%d out=%q err=%q", code, out, errOut)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil || !strings.Contains(string(raw), `"events"`) {
		t.Fatalf("trace file invalid: err=%v raw=%q", err, string(raw))
	}
	code, out, errOut = runCLIForTest(addr, "trace", "replay", tracePath)
	if code != 0 || errOut != "" || !strings.Contains(replayedRaw, `"events"`) {
		t.Fatalf("trace replay <file> failed: code=%d out=%q err=%q replayed=%q", code, out, errOut, replayedRaw)
	}

	// Format dev warnings response.
	warnFormatted := formatCtlResponse(ctl.CmdWarnings, jsontext.Value(`{"warnings":[{"code":"duplicate_key","severity":"warning","message":"dup key","hint":"use distinct keys","callsite":"app.go:10","count":2,"last_seen_ns":1}],"total":2}`), term.NewStyler(io.Discard, true), ctlFormatOpts{Limit: 10})
	if !strings.Contains(warnFormatted, "Dev Warnings") || !strings.Contains(warnFormatted, "duplicate_key") || !strings.Contains(warnFormatted, "(x2)") {
		t.Fatalf("unexpected formatWarningsHuman output:\n%s", warnFormatted)
	}
}

func TestCtlV2SessionsDiagAndDidYouMean(t *testing.T) {
	regFile := filepath.Join(t.TempDir(), "sessions.json")
	t.Setenv("ETCH_DEV_SESSIONS_FILE", regFile)

	h := newDevToolsTestHarness(t)
	addr := h.host.Addr()

	// Cross-CWD session registration -> sessions command + auto-discovery without --addr.
	if err := ctl.RegisterSession(ctl.SessionRecord{
		PID:  os.Getpid(),
		Addr: addr,
		CWD:  t.TempDir(),
		App:  "./examples/showcase",
		Mode: "live",
	}); err != nil {
		t.Fatalf("RegisterSession: %v", err)
	}

	var out, errBuf bytes.Buffer
	if code := Run([]string{"sessions"}, nil, &out, &errBuf, nil); code != 0 || !strings.Contains(out.String(), "./examples/showcase") {
		t.Fatalf("sessions command failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// Empty --addr discovers single global session even from different CWD!
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"--json", ctl.CmdDiag}, nil, &out, &errBuf, nil); code != 0 {
		t.Fatalf("diag --json failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	var diagResp struct {
		OK   bool          `json:"ok"`
		Data ctlDiagBundle `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &diagResp); err != nil || !diagResp.OK || len(diagResp.Data.Audit) == 0 || len(diagResp.Data.Status) == 0 || len(diagResp.Data.JankBundle) == 0 {
		t.Fatalf("unexpected diag JSON: err=%v out=%s", err, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{ctl.CmdDiag}, nil, &out, &errBuf, nil); code != 0 || !strings.Contains(out.String(), "Layout Audit") || !strings.Contains(out.String(), "Jank Bundle") {
		t.Fatalf("diag human failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// Typo suggestion across client/server.
	code, _, typoErr := runCLIForTest(addr, "framse")
	if code != 1 || !strings.Contains(typoErr, `did you mean "frames"`) {
		t.Fatalf("expected did you mean suggestion for typo, got code=%d err=%q", code, typoErr)
	}

	// Interactive input shorthand formatting & CLI wire construction.
	actOut := formatCtlResponse(ctl.CmdInput, jsontext.Value(`{"action":"click","x":50,"y":30,"node_id":12,"test_id":"save-btn","events":3,"outcome":"Handled"}`), term.NewStyler(io.Discard, true), ctlFormatOpts{})
	if !strings.Contains(actOut, "Input click") || !strings.Contains(actOut, "save-btn") || !strings.Contains(actOut, "Handled") {
		t.Fatalf("unexpected formatInputActionHuman output: %s", actOut)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"click", "--test-id", "save-btn"}, `input click --test-id save-btn`},
		{[]string{"click", "--text", "Save Changes"}, `input click --text "Save Changes"`},
		{[]string{"type", "hello", "world"}, `input type "hello world"`},
		{[]string{"key", "cmd+s"}, `input key cmd+s`},
		{[]string{"scroll", "0", "-120", "--at", "100,80"}, `input scroll 0 -120 --at 100,80`},
		{[]string{"drag", "10", "20", "100", "200", "--steps", "5"}, `input drag 10 20 100 200 --steps 5`},
	} {
		rebuilt := append([]string{ctl.CmdInput}, tc.args...)
		got, err := buildCtlCommand(ctl.CmdInput, rebuilt, defaultCtlCLIOpts())
		if err != nil || got != tc.want {
			t.Fatalf("buildCtlCommand(%v) = %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}

	// Verify summary phase labels align 1:1 with probe.Phase[0..7] (including "compile" at index 4).
	sumJSON := jsontext.Value(`{"Epoch":1,"TotalFrames":10,"Buffered":10,"PhaseP95":[0,0,0,0,500000,1000000,2000000,300000],"PhaseMax":[0,0,0,0,600000,1500000,2500000,400000]}`)
	sumOut := FormatSummaryHuman(sumJSON, term.NewStyler(io.Discard, true), 80)
	for _, want := range []string{"compile", "gpu-encode", "gpu-present", "access"} {
		if !strings.Contains(sumOut, want) {
			t.Fatalf("FormatSummaryHuman missing phase %q in:\n%s", want, sumOut)
		}
	}
	if !strings.Contains(sumOut, "gpu-encode  p95=1.00ms") || !strings.Contains(sumOut, "gpu-present p95=2.00ms") {
		t.Fatalf("FormatSummaryHuman phase labels shifted:\n%s", sumOut)
	}

	// Verify negative scroll deltas pass through parseCtlArgs without requiring `--`.
	_, posScroll, serr := parseCtlArgs([]string{"input", "scroll", "400", "420", "0", "-30"})
	if serr != nil || len(posScroll) != 6 || posScroll[5] != "-30" {
		t.Fatalf("parseCtlArgs negative scroll delta failed: pos=%v err=%v", posScroll, serr)
	}

	hostFrameOut := formatFramesHuman(jsontext.Value(`[{"Seq":1,"Frame":9,"Total":4000000,"Wake":1,"Draws":3,"Instances":10,"DamageRects":1,"host":{"frame_seq":9,"host_decode_ns":150000,"host_render_app_ns":900000,"host_present_ns":400000,"devtools_contended":true}}]`), term.NewStyler(io.Discard, true), 10)
	if !strings.Contains(hostFrameOut, "host=") || !strings.Contains(hostFrameOut, "+dt") || strings.Contains(hostFrameOut, "host=q:") {
		t.Fatalf("expected compact host timing split in frames output without q: when queue wait <500us:\n%s", hostFrameOut)
	}

	queuedFrameOut := formatFramesHuman(jsontext.Value(`[{"Seq":2,"Frame":10,"Total":4000000,"Wake":1,"Draws":3,"Instances":10,"DamageRects":1,"host":{"frame_seq":10,"host_queue_wait_ns":8200000,"host_decode_ns":150000,"host_render_app_ns":900000,"host_present_ns":400000}}]`), term.NewStyler(io.Discard, true), 10)
	if !strings.Contains(queuedFrameOut, "host=q:") {
		t.Fatalf("expected host=q: queue wait tag when host_queue_wait_ns >= 500us:\n%s", queuedFrameOut)
	}
}

func TestRenderTelemetryEndToEndCtlCommands(t *testing.T) {
	t.Parallel()
	rec := probe.NewRecorderMask(probe.MaskAll)
	rec.SetJankBudget(5 * 1000 * 1000)
	rec.Record(probe.FrameRecord{
		Frame:                   12,
		Total:                   9_000_000,
		Draws:                   4,
		Instances:               18,
		ItemCount:               18,
		ParamCount:              6,
		TransformCount:          3,
		ClipCount:               2,
		GlyphRunCount:           5,
		ActiveChannels:          7,
		ActiveInteractiveLeases: 1,
		BufferAgeHits:           11,
		CullMode:                1,
		MemorylessDepth:         2,
		ScratchRTBytes:          8192,
		SnapshotBuildNS:         320000,
	})
	srv, err := ctl.Listen("127.0.0.1:0", rec, ctl.Hooks{
		Info: func() ctl.RuntimeInfo { return ctl.RuntimeInfo{Backend: "metal", Surfaces: 1} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	for _, args := range [][]string{
		{"status"},
		{"frames"},
		{"l1"},
		{"xray"},
		{"jank"},
	} {
		code, out, errOut := runCLIForTest(srv.Addr(), args...)
		if code != 0 || errOut != "" || strings.TrimSpace(out) == "" {
			t.Fatalf("ctl %v failed: code=%d out=%q err=%q", args, code, out, errOut)
		}
		if args[0] == "status" || args[0] == "l1" || args[0] == "xray" {
			for _, want := range []string{"items=18", "params=6", "transforms=3", "clips=2", "glyph_runs=5", "active_ch=7", "interactive_leases=1", "buf_age_hits=11", "cull=gpu", "memless_depth=2", "8.0 KiB"} {
				if !strings.Contains(out, want) {
					t.Fatalf("ctl %v missing %q in:\n%s", args, want, out)
				}
			}
		}
		if args[0] == "frames" && (!strings.Contains(out, "items=18") || !strings.Contains(out, "ch=7") || !strings.Contains(out, "cull=gpu") || !strings.Contains(out, "age=11")) {
			t.Fatalf("ctl frames missing telemetry tags:\n%s", out)
		}
	}
}

func TestCtlBuildCaptureXrayAndInputMoveCommands(t *testing.T) {
	t.Parallel()
	cases := []struct {
		sub  string
		rest []string
		want string
	}{
		{ctl.CmdCapture, []string{"capture"}, "capture list"},
		{ctl.CmdCapture, []string{"capture", "snap"}, "capture snap"},
		{ctl.CmdCapture, []string{"capture", "scrub", "2", "10", "3"}, "capture scrub 2 10 3"},
		{ctl.CmdCapture, []string{"capture", "scrub", "exit"}, "capture exit"},
		{ctl.CmdCapture, []string{"capture", "exit"}, "capture exit"},
		{ctl.CmdCapture, []string{"capture", "export", "out.etch-snap"}, "capture export out.etch-snap"},
		{ctl.CmdXray, []string{"xray"}, "xray"},
		{ctl.CmdXray, []string{"xray", "now"}, "xray now"},
		{ctl.CmdXray, []string{"xray", "dump", "3"}, "xray dump 3"},
		{ctl.CmdInput, []string{"input", "move", "12", "34"}, "input move 12 34"},
	}
	for _, tc := range cases {
		got, err := buildCtlCommand(tc.sub, tc.rest, ctlCLIOpts{})
		if err != nil {
			t.Fatalf("buildCtlCommand(%v): %v", tc.rest, err)
		}
		if got != tc.want {
			t.Fatalf("buildCtlCommand(%v) = %q, want %q", tc.rest, got, tc.want)
		}
	}

	plain := term.Styler{Enabled: false}
	if out := formatCaptureHuman(jsontext.Value(`[{"capture_id":1,"frame_seq":7,"viewport":[800,600],"scale":2,"item_count":12,"span_count":2,"pass_count":1,"rdg_mode":"tbdr_memoryless"}]`), plain, 20); !strings.Contains(out, "Frame Captures") || !strings.Contains(out, "800x600@2x") {
		t.Fatalf("unexpected capture list format:\n%s", out)
	}
	if out := formatXrayHuman(jsontext.Value(`{"capture_id":2,"frame_seq":9,"viewport":[640,480],"scale":1,"item_count":5,"span_count":1,"pass_count":1,"rdg_mode":"imr_l2_scratch"}`), plain, 80); !strings.Contains(out, "Capture #2") || !strings.Contains(out, "frame=9") {
		t.Fatalf("unexpected xray summary format:\n%s", out)
	}
}

func TestCtlTreeDecodesDevNodeInfoBoundsAndRoleName(t *testing.T) {
	t.Parallel()
	// Mirror exact ui.DevNodeInfo JSON payload: lowercase geom.RectF fields,
	// numeric input.AccessRole in "role", and human string in "role_name".
	payload := jsontext.Value(`[
		{"id":1,"kind":"Col","bounds":{"x":0,"y":0,"w":320,"h":200},"screen_bounds":{"x":0,"y":0,"w":320,"h":200},"visible":true},
		{"id":2,"parent":1,"kind":"Box","bounds":{"x":12,"y":16,"w":160,"h":44},"screen_bounds":{"x":12,"y":16,"w":160,"h":44},"visible":true,"test_id":"save-btn","role":3,"role_name":"button","label":"Save"}
	]`)
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", nil, ctl.ServerOptions{
		DisableGlobals: true,
		Commands: map[string]ctl.RawCommandHandler{
			"tree": func(_ []string, _ string) (any, error) { return payload, nil },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	code, out, stderr := runCLIForTest(srv.Addr(), "--no-color", "tree")
	if code != 0 || stderr != "" {
		t.Fatalf("ctl tree failed: code=%d stderr=%q out=%q", code, stderr, out)
	}
	for _, want := range []string{"UI Tree", "320x200@0,0", "160x44@12,16", "[button]", "#save-btn"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ctl tree output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "0x0@0,0") {
		t.Fatalf("ctl tree unexpectedly rendered zero bounds:\n%s", out)
	}
}
