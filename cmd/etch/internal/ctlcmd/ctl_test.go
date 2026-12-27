package ctlcmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
	"ekesti.dev/etch/internal/term"
)

var ansiStyle = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestParseCtlArgsPostSubcommand(t *testing.T) {
	t.Parallel()
	opts, rest, err := parseCtlArgs([]string{"tree", "-i", "--depth", "4", "--max-children=8", "--filter", "btn", "--limit", "10", "--no-color"})
	if err != nil {
		t.Fatalf("parseCtlArgs unexpected error: %v", err)
	}
	if !opts.interactive || opts.maxDepth != 4 || opts.maxChildren != 8 || opts.filter != "btn" || opts.limit != 10 || !opts.noColor {
		t.Fatalf("unexpected opts parsed: %+v", opts)
	}
	if len(rest) != 1 || rest[0] != "tree" {
		t.Fatalf("unexpected positional args: %v", rest)
	}

	rawOpts, rawRest, err := parseCtlArgs([]string{"raw", "env", "set", "--foo"})
	if err != nil {
		t.Fatalf("parseCtlArgs raw unexpected error: %v", err)
	}
	if rawOpts.jsonOut {
		t.Fatalf("expected default jsonOut=false")
	}
	if strings.Join(rawRest, " ") != "raw env set --foo" {
		t.Fatalf("expected raw args untouched, got %v", rawRest)
	}
}

func TestCtlHumanFormatters(t *testing.T) {
	t.Parallel()
	colorSt := term.Styler{Enabled: true}
	plainSt := term.Styler{Enabled: false}

	statusRaw := jsontext.Value(`{
		"mask": 3,
		"mask_names": "frames+scopes",
		"overlay": "damage",
		"has_storage": true,
		"epoch": 4,
		"frames": 120,
		"wakeups": 125,
		"root_rebuilds": 2,
		"jank_count": 1,
		"trigger": {"state":"armed","mask":1,"post_frames":4,"budget_ns":16666666,"one_shot":true,"has_incident":false},
		"capture": {"active":true,"count":32,"capacity":512,"wrap":true},
		"runtime": {"backend":"metal","surfaces":1}
	}`)
	colOut := formatCtlResponse("status", statusRaw, colorSt, ctlFormatOpts{Width: 52})
	if !strings.Contains(colOut, "\x1b[") || !strings.Contains(colOut, "metal") || !strings.Contains(colOut, "damage") {
		t.Fatalf("unexpected color status output: %q", colOut)
	}
	plainOut := formatCtlResponse("status", statusRaw, plainSt, ctlFormatOpts{Width: 52})
	if !strings.HasPrefix(plainOut, "Probe Status") || !strings.Contains(plainOut, "frames+scopes") || ansiStyle.ReplaceAllString(colOut, "") != plainOut {
		t.Fatalf("status layout changed with color:\n%s\n%s", colOut, plainOut)
	}
	for line := range strings.Lines(plainOut) {
		if term.Width(line) > 52 {
			t.Errorf("status overflows 52 columns: %q", line)
		}
	}

	summaryRaw := jsontext.Value(`{
		"Epoch": 2,
		"TotalFrames": 60,
		"Wakeups": 62,
		"RootRebuilds": 1,
		"JankCount": 0,
		"Buffered": 60,
		"TotalP50": 1200000,
		"TotalP95": 3500000,
		"TotalMax": 6100000,
		"PhaseP95": [100000,0,500000,400000,200000,800000,900000,300000,0],
		"PhaseMax": [200000,0,900000,700000,300000,1400000,1800000,500000,0],
		"AvgUploadBytes": 4096,
		"FullDamageCnt": 1,
		"ClipTierMax": [4,2,0,0],
		"WakeHist": [0,15,30,10,0,1,4]
	}`)
	sumOut := FormatSummaryHuman(summaryRaw, plainSt, 48)
	if !strings.Contains(sumOut, "1.20ms") || !strings.Contains(sumOut, "gpu-encode") || !strings.Contains(sumOut, "4.0 KiB") {
		t.Fatalf("unexpected summary output: %s", sumOut)
	}

	memRaw := jsontext.Value(`{
		"snapshot": {
			"Frame": 44,
			"AtlasMaskBytes": 2097152,
			"AtlasShapeBytes": 1048576,
			"AtlasColorBytes": 524288,
			"ImageCacheBytes": 16384,
			"PurgeableBytes": 8192,
			"HeapAlloc": 8388608,
			"HeapSys": 16777216,
			"TotalAlloc": 16777216,
			"NumGC": 3,
			"LastPauseNS": 450000,
			"GCCPUFraction": 0.012,
			"ResidencyTier": 1,
			"HasGoMemStats": true,
			"LiveChunks": 12,
			"LivePrims": 240,
			"LiveLayers": 8,
			"LiveParams": 16,
			"LiveBindings": 9,
			"ActiveMotions": 2,
			"HitRegions": 14,
			"ArenaNodeCap": 64,
			"ArenaNodeLive": 18,
			"ArenaTextCap": 16,
			"ArenaBytes": 32768
		}
	}`)
	memOut := FormatMemoryHuman(memRaw, plainSt, 48)
	for line := range strings.Lines(sumOut + "\n" + memOut) {
		if term.Width(line) > 48 {
			t.Errorf("probe output overflows 48 columns: %q", line)
		}
	}
	if !strings.Contains(memOut, "Memory & Scene Residency") || !strings.Contains(memOut, "32.0 KiB") {
		t.Fatalf("unexpected FormatMemoryHuman output: %s", memOut)
	}

	scopesRaw := jsontext.Value(`[{"Seq":1,"Frame":5,"ScopeID":7,"Reason":2,"label":"header-bar","via":"State.Set","trigger":"State.Set","callsite":"ui/header.go:42"},{"Seq":2,"Frame":6,"ScopeID":8,"Reason":4}]`)
	scopesOut := formatScopesHuman(scopesRaw, plainSt, 0)
	if !strings.Contains(scopesOut, "header-bar") || !strings.Contains(scopesOut, "via=State.Set") || !strings.Contains(scopesOut, "ui/header.go:42") {
		t.Fatalf("expected scope metadata in formatScopesHuman output, got: %s", scopesOut)
	}
	scopesOut = formatScopesHuman(scopesRaw, plainSt, 1)
	if !strings.Contains(scopesOut, "root_fallback") || !strings.Contains(scopesOut, "showing latest 1 of 2") {
		t.Fatalf("unexpected scopes output: %s", scopesOut)
	}

	winsRaw := jsontext.Value(`[{"id":1,"title":"Etch Demo","state_key":"main","x":10,"y":20,"width":1200,"height":800,"focused":true}]`)
	winsOut := formatWindowsHuman(winsRaw, plainSt)
	if !strings.Contains(winsOut, "Etch Demo") || !strings.Contains(winsOut, "1200x800") || !strings.Contains(winsOut, "focused") {
		t.Fatalf("unexpected windows output: %s", winsOut)
	}

	i18nRaw := jsontext.Value(`{"locale":"en-XA","dev_override":"en-XA","pseudo":true,"supported_languages":["en","ja","zh-Hans"],"catalogs":[{"name":"locales","source":"en","messages":10,"languages":["en","ja","zh-Hans"]}]}`)
	i18nOut := formatI18nHuman(i18nRaw, plainSt)
	for _, want := range []string{"en-XA", "[pseudo]", "en, ja, zh-Hans", "messages=10"} {
		if !strings.Contains(i18nOut, want) {
			t.Fatalf("expected %q in i18n output:\n%s", want, i18nOut)
		}
	}

	genericOut := formatGenericJSONHuman(jsontext.Value(`{"dark":true,"scale":2}`), plainSt, 10)
	if !strings.Contains(genericOut, "dark: true") || !strings.Contains(genericOut, "scale: 2") {
		t.Fatalf("unexpected generic output: %s", genericOut)
	}
}

func TestCtlVisibleColumns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		data    string
		markers []string
	}{
		{"frames", `[{"Seq":1000000,"Frame":9,"Total":23500000,"Draws":421,"FullDamage":true},{"Seq":2,"Frame":10,"Total":500,"Draws":92}]`, []string{"Draws", "421", "92"}},
		{"rule", `[{"id":"窗口","enabled":true,"event":"frame","fires":12,"max_fires":1000,"when":"frame.jank"},{"id":"a","event":"input","when":"input.kind"}]`, []string{"Condition", "frame.jank", "input.kind"}},
		{"audit", `{"node_count":5,"issues":[{"kind":"overflow","node_id":1000000,"label":"设置","detail":"overflow detail"},{"kind":"zero_size","node_id":2,"label":"row","detail":"empty"}]}`, []string{"Detail", "overflow detail", "empty"}},
		{"chain", `{"steps":[{"index":0,"cmd":"ping","ok":true,"duration_ms":1},{"index":10,"id":"保存","cmd":"input click","ok":false,"duration_ms":23,"error":"no target"}]}`, []string{"1.00ms", "23.00ms"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			data := jsontext.Value(tc.data)
			plain := formatCtlResponse(tc.command, data, term.Styler{}, ctlFormatOpts{Width: 100})
			colored := formatCtlResponse(tc.command, data, term.Styler{Enabled: true}, ctlFormatOpts{Width: 100})
			if !ansiStyle.MatchString(colored) || ansiStyle.ReplaceAllString(colored, "") != plain {
				t.Fatalf("plain and colored layouts differ:\n%s\n%s", plain, colored)
			}
			lines := strings.Split(plain, "\n")[1:]
			if len(lines) != len(tc.markers) {
				t.Fatalf("unexpected rows:\n%s", plain)
			}
			column := 0
			for i, marker := range tc.markers {
				prefix, _, ok := strings.Cut(lines[i], marker)
				if !ok || i > 0 && term.Width(prefix) != column {
					t.Fatalf("%q not in column %d:\n%s", marker, column, plain)
				}
				column = term.Width(prefix)
			}
		})
	}
}

func TestStaticTreeTrimmingAndFilter(t *testing.T) {
	t.Parallel()
	nodes := []ctlTreeNode{
		{ID: 1, Kind: "Root", Bounds: ctlRect{0, 0, 800, 600}, Visible: true},
		{ID: 2, Parent: 1, Kind: "Column", Bounds: ctlRect{0, 0, 800, 600}, Visible: true},
		{ID: 3, Parent: 2, Kind: "Row", Bounds: ctlRect{0, 0, 400, 40}, Visible: true},
		{ID: 4, Parent: 3, Kind: "Button", TestID: "save-btn", Text: strings.Repeat("VeryLongButtonLabel", 5), Visible: true},
		{ID: 5, Parent: 2, Kind: "Label", Text: "First", Visible: true},
		{ID: 6, Parent: 2, Kind: "Label", Text: "Second", Visible: true},
		{ID: 7, Parent: 2, Kind: "Label", Text: "Third", Visible: true},
	}
	st := term.Styler{Enabled: false}

	// Keep nodes through depth 2 and omit siblings beyond the first two.
	trimmed := formatTreeHuman(nodes, st, ctlFormatOpts{MaxDepth: 2, MaxChildren: 2, Width: 80})
	if !strings.Contains(trimmed, "… +2 more children") {
		t.Fatalf("expected max-children truncation note, got:\n%s", trimmed)
	}
	if !strings.Contains(trimmed, "… +1 descendant (") {
		t.Fatalf("expected max-depth truncation note, got:\n%s", trimmed)
	}

	// Text truncation on node 4.
	full := formatTreeHuman(nodes, st, ctlFormatOpts{MaxDepth: 0, MaxChildren: 0, Width: 80})
	if !strings.Contains(full, "…") {
		t.Fatalf("expected long text to be truncated with ellipsis, got:\n%s", full)
	}

	// Filter should keep ancestor chain 1 -> 2 -> 3 -> 4 and exclude unrelated 5..7.
	filtered := formatTreeHuman(nodes, st, ctlFormatOpts{Filter: "save-btn"})
	if !strings.Contains(filtered, "Button #4") || !strings.Contains(filtered, "Column #2") || strings.Contains(filtered, "Label #5") {
		t.Fatalf("unexpected filter output:\n%s", filtered)
	}
}

func TestInteractiveTreeBrowserNavigation(t *testing.T) {
	t.Parallel()
	nodes := []ctlTreeNode{
		{ID: 1, Kind: "Root", Bounds: ctlRect{0, 0, 800, 600}, Visible: true},
		{ID: 2, Parent: 1, Kind: "Panel", Visible: true},
		{ID: 3, Parent: 2, Kind: "Button", TestID: "submit", Text: "Submit Order", Visible: true},
		{ID: 4, Parent: 1, Kind: "Footer", Text: "Ready", Visible: true},
	}

	var highlighted []uint64
	refreshed := false
	pr, pw := io.Pipe()
	var out bytes.Buffer

	tb := newTreeBrowser(
		pr,
		&out,
		term.Styler{Enabled: false},
		100,
		24,
		nodes,
		func(id uint64) { highlighted = append(highlighted, id) },
		func() ([]ctlTreeNode, error) {
			refreshed = true
			return append(nodes, ctlTreeNode{ID: 5, Parent: 1, Kind: "Status", Text: "Reloaded", Visible: true}), nil
		},
	)

	done := make(chan struct{})
	go func() {
		defer close(done)
		tb.run()
	}()

	// Navigate down to Button #3, toggle collapse/expand on Panel, filter "/submit",
	// toggle live highlight 'H', trigger refresh 'r', clear Esc, then quit 'q'.
	seq := [][]byte{
		{0x1b, '[', 'B'}, // Down -> #2 Panel
		{0x1b, '[', 'B'}, // Down -> #3 Button
		{0x1b, '[', 'D'}, // Left -> jump to parent #2 Panel
		{'\r'},           // Enter -> collapse Panel
		{'\r'},           // Enter -> expand Panel
		{'/'},            // filter mode
		{'s', 'u', 'b'},  // type "sub"
		{'\r'},           // lock filter
		{'H'},            // disable live highlight
		{'H'},            // re-enable live highlight
		{'r'},            // refresh tree
		{0x1b},           // Esc clears filter
		{'q'},            // quit
	}
	for _, k := range seq {
		if _, err := pw.Write(k); err != nil {
			t.Fatalf("write key: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = pw.Close()
	<-done

	rendered := out.String()
	if !strings.Contains(rendered, "UI Tree") || !strings.Contains(rendered, "Submit Order") {
		t.Fatalf("expected rendered TUI output with header and inspector details, got:\n%s", rendered)
	}
	if !refreshed {
		t.Fatalf("expected refresh callback to be invoked")
	}
	if len(highlighted) < 3 || highlighted[len(highlighted)-1] != 0 {
		t.Fatalf("expected highlight calls ending with 0 (off) on quit, got %v", highlighted)
	}
}

func TestInteractiveTreeNarrowViewport(t *testing.T) {
	t.Parallel()
	const width, height = 38, 10
	nodes := []ctlTreeNode{{ID: 1, Kind: "Button", Visible: true, TestID: "保存", Label: strings.Repeat("长标签", 20), Text: "multiple\nlines"}}
	render := func(enabled bool) string {
		var out bytes.Buffer
		tb := newTreeBrowser(strings.NewReader("q"), &out, term.Styler{Enabled: enabled}, width, height, nodes, nil, nil)
		tb.run()
		return strings.TrimPrefix(out.String(), "\x1b[H\x1b[2J")
	}
	plain := render(false)
	if ansiStyle.ReplaceAllString(render(true), "") != plain || !strings.Contains(plain, "› ") || !strings.Contains(plain, "保存") || !strings.Contains(plain, "q quit") {
		t.Fatalf("missing selection or shortcuts in narrow tree:\n%s", plain)
	}
	lines := strings.Split(plain, "\n")
	if len(lines) != height {
		t.Fatalf("got %d rows, want %d:\n%s", len(lines), height, plain)
	}
	for _, line := range lines {
		if term.Width(line) >= width {
			t.Fatalf("tree would wrap at column %d: %q", width, line)
		}
	}
}

func TestCtlSummaryCadenceAndAliasNormalization(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"TotalFrames":120,"Wakeups":120,"RootRebuilds":1,"JankCount":0,"Buffered":120,"TotalP50":600000,"TotalP95":900000,"TotalMax":1200000,"ActiveIntervals":100,"DtP50":8333333,"DtP90":8400000,"DtP95":16666667,"DtMax":16700000,"MissedVSyncCnt":10,"EffectiveFPS":110.2}`)
	out := FormatSummaryHuman(raw, term.NewStyler(io.Discard, true), 80)
	if !strings.Contains(out, "cadence:") || !strings.Contains(out, "fps=110.2") || !strings.Contains(out, "missed_vsync=10/100") {
		t.Fatalf("expected cadence summary line in formatted output, got:\n%s", out)
	}
}

func TestCtlStreamCleanEOFVsCorruptErrorAndDiagL1(t *testing.T) {
	t.Parallel()

	// 1. A clean stream EOF exits 0 after emitting the unwrapped NDJSON tick.
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	go func() {
		conn, aerr := ln1.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 256)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte(`{"ok":true,"data":{"epoch":1,"last_seq":2,"summary":{"TotalFrames":5}}}` + "\n"))
		// Close cleanly right after sending 1 tick -> clean EOF.
	}()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--addr", ln1.Addr().String(), "--json", "stream", "50"}, nil, &stdout, &stderr, nil)
	if code != 0 || stderr.Len() != 0 || stdout.String() != `{"epoch":1,"last_seq":2,"summary":{"TotalFrames":5}}`+"\n" {
		t.Fatalf("clean stream EOF: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// Verify ReadNext directly wraps io.EOF on clean close.
	lnEOF, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnEOF.Close()
	go func() {
		if c, aerr := lnEOF.Accept(); aerr == nil {
			_ = c.Close()
		}
	}()
	clEOF, err := ctl.DialTimeout(lnEOF.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer clEOF.Close()
	if _, rerr := clEOF.ReadNext(); !errors.Is(rerr, io.EOF) {
		t.Fatalf("ReadNext clean close err = %v, want errors.Is(err, io.EOF)", rerr)
	}

	// 2. Malformed stream payload must return non-zero exit code 1 (not silent 0).
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	go func() {
		conn, aerr := ln2.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 256)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("{not-valid-json\n"))
	}()
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"--addr", ln2.Addr().String(), "--json", "stream", "50"}, nil, &stdout, &stderr, nil); code != 1 || stderr.Len() == 0 {
		t.Fatalf("malformed stream should exit 1 with stderr, got code=%d stderr=%q", code, stderr.String())
	}

	// 3. `diag` queries L1 and exits 1 when all sections fail.
	rec := probe.NewRecorderMask(probe.MaskAll)
	srv, err := ctl.ListenWithOptions("127.0.0.1:0", rec, ctl.ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"--addr", srv.Addr(), "--json", "diag"}, nil, &stdout, &stderr, nil)
	if code != 0 {
		t.Fatalf("diag on live server exited %d: stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	var diagResp struct {
		OK   bool          `json:"ok"`
		Data ctlDiagBundle `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &diagResp); err != nil || !diagResp.OK || len(diagResp.Data.L1) == 0 {
		t.Fatalf("expected diag JSON to include l1 section: err=%v out=%s", err, stdout.String())
	}

	// Empty server with no rec and no diag handlers -> all sections fail -> exit 1 & ok:false.
	emptySrv, err := ctl.ListenWithOptions("127.0.0.1:0", nil, ctl.ServerOptions{DisableGlobals: true})
	if err != nil {
		t.Fatal(err)
	}
	defer emptySrv.Close()
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"--addr", emptySrv.Addr(), "--json", "diag"}, nil, &stdout, &stderr, nil)
	if code != 1 {
		t.Fatalf("expected diag exit 1 when all sections fail, got %d (out=%q)", code, stdout.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &diagResp); err != nil || diagResp.OK {
		t.Fatalf("expected ok:false when all diag sections fail: err=%v out=%s", err, stdout.String())
	}
}

func TestFormatWindowsVirtualFocused(t *testing.T) {
	t.Parallel()
	st := term.Styler{Enabled: false}
	raw := []byte(`[
		{"id":1,"title":"Workspace","x":10,"y":20,"width":1200,"height":800,"focused":true,"virtual_focused":true,"selected":true},
		{"id":2,"title":"Welcome","x":40,"y":50,"width":740,"height":480,"hidden":true}
	]`)
	out := formatWindowsHuman(raw, st)
	if !strings.Contains(out, "focused (virtual)") || !strings.Contains(out, "selected") || !strings.Contains(out, "hidden") {
		t.Fatalf("unexpected formatWindowsHuman output:\n%s", out)
	}
}
