package ui

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func TestUIDevCtlAndOverrides(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.SetMask(probe.MaskAll)
	defer rec.SetMask(prevMask)

	t.Setenv("ETCH_PROBE_ADDR", "127.0.0.1:0")
	srv, err := ctl.StartEnv(rec)
	if err != nil || srv == nil {
		t.Fatalf("ctl.StartEnv: %v", err)
	}
	defer func() { _ = ctl.CloseActive() }()

	sr, err := rt.NewOffscreenRenderer("software", 320, 200, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	rootFn := func(c *Ctx) {
		Col(c).W(Px(320)).H(Px(200)).Bg(Hex(0x1b1b19)).PadAll(12).Gap(8).Body(func() {
			Box(c).W(Px(160)).H(Px(44)).Bg(Hex(0x2d2c3b)).TestID("target-card").Focus(FocusNode{}).Body(func() {
				Text(c, "Hello Etch", TextStyle{Size: 13}).Fg(Hex(0xd9d7cd))
			})
			Task(c, "bg-task", func(ctx context.Context) {
				<-ctx.Done()
			})
		})
	}

	v := newHeadlessView(sr, 320, 200, 1, rootFn, RootOpts{})
	defer v.Detach()
	v.Dev().SetDiagnostics(true)
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("ctl.Dial: %v", err)
	}
	defer func() { _ = cl.Close() }()

	var nodes []DevNodeInfo
	if err := cl.DoJSON("tree", &nodes); err != nil {
		t.Fatalf("ctl tree: %v", err)
	}
	var candidates []ctl.NodeTargetCandidate
	if err := cl.DoJSON("tree", &candidates); err != nil {
		t.Fatalf("ctl tree -> NodeTargetCandidate: %v", err)
	}
	var cardID NodeID
	for _, n := range nodes {
		if n.TestID == "target-card" {
			cardID = n.ID
			break
		}
	}
	if cardID == 0 {
		t.Fatalf("target-card missing from tree snapshot (%d nodes)", len(nodes))
	}
	var candFound bool
	for _, cand := range candidates {
		if cand.TestID == "target-card" {
			candFound = true
			if cand.Bounds.W != 160 || cand.Bounds.H != 44 || cand.Bounds.X != 12 || cand.Bounds.Y != 12 {
				t.Fatalf("NodeTargetCandidate bounds = %+v, want 160x44@12,12", cand.Bounds)
			}
		}
	}
	if !candFound {
		t.Fatalf("target-card missing from NodeTargetCandidate snapshot (%d nodes)", len(candidates))
	}

	var pickRes struct {
		Hit    bool   `json:"hit"`
		NodeID NodeID `json:"node_id"`
	}
	if err := cl.DoJSON("pick 30 30", &pickRes); err != nil {
		t.Fatalf("ctl pick: %v", err)
	}

	var ovRes ctl.NodeOverrideResult
	if err := cl.DoJSON("node override get", &ovRes); err != nil {
		t.Fatalf("ctl node override get: %v", err)
	}
	if len(ovRes.Active) != 0 {
		t.Fatalf("expected 0 active overrides initially, got %+v", ovRes.Active)
	}
	if err := cl.DoJSON(fmt.Sprintf(`node override set {"node_id":%d,"bg":"#DC8789","gap":16}`, cardID), &ovRes); err != nil {
		t.Fatalf("ctl node override set: %v", err)
	}
	if len(ovRes.Active) != 1 || ovRes.Active[0].NodeID != uint64(cardID) {
		t.Fatalf("unexpected override set result: %+v", ovRes.Active)
	}
	if err := cl.DoJSON(fmt.Sprintf("node override get %d", cardID), &ovRes); err != nil {
		t.Fatalf("ctl node override get <id>: %v", err)
	}
	if len(ovRes.Active) != 1 || ovRes.Active[0].Gap == nil || *ovRes.Active[0].Gap != 16 {
		t.Fatalf("unexpected override get <id> result: %+v", ovRes.Active)
	}
	if err := cl.DoJSON(fmt.Sprintf(`node override {"node_id":%d,"opacity":0.5}`, cardID), &ovRes); err != nil {
		t.Fatalf("ctl node override <json>: %v", err)
	}
	snapAfter := v.Dev().TreeSnapshot()
	var sawOverride bool
	for _, n := range snapAfter {
		if n.ID == cardID && n.OverrideActive && n.BgHex == "#DC8789FF" {
			sawOverride = true
		}
	}
	if !sawOverride {
		t.Fatalf("expected override_active + #DC8789FF on card #%d", cardID)
	}
	if err := cl.DoJSON(fmt.Sprintf("node override clear %d", cardID), &ovRes); err != nil {
		t.Fatalf("ctl node override clear <id>: %v", err)
	}
	if len(ovRes.Active) != 0 {
		t.Fatalf("expected empty overrides after clear <id>, got %+v", ovRes.Active)
	}
	if err := cl.DoJSON(fmt.Sprintf(`node override set {"node_id":%d,"w":120}`, cardID), &ovRes); err != nil {
		t.Fatalf("ctl node override set before clear all: %v", err)
	}
	if err := cl.DoJSON("node override clear", &ovRes); err != nil {
		t.Fatalf("ctl node override clear: %v", err)
	}
	if len(ovRes.Active) != 0 {
		t.Fatalf("expected empty overrides after clear, got %+v", ovRes.Active)
	}

	var focusNodeRes ctl.FocusStateResult
	if err := cl.DoJSON(fmt.Sprintf("node focus %d", cardID), &focusNodeRes); err != nil {
		t.Fatalf("ctl node focus: %v", err)
	}
	if focusNodeRes.FocusedNodeID != uint64(cardID) {
		t.Fatalf("expected focused_node_id=%d after node focus, got %+v", cardID, focusNodeRes)
	}

	var auditRes ctl.AuditAllResult
	if err := cl.DoJSON("audit all", &auditRes); err != nil {
		t.Fatalf("ctl audit all: %v", err)
	}
	if auditRes.Layout == nil || auditRes.Idle == nil || auditRes.Parity == nil {
		t.Fatalf("expected audit all to populate layout, idle, and parity: %+v", auditRes)
	}
	if !auditRes.Parity.OK {
		t.Fatalf("expected audit parity OK in audit all, got %+v", auditRes.Parity)
	}
	var shotRes ctl.ScreenshotResult
	if err := cl.DoJSON(fmt.Sprintf("screenshot --node %d --pad 4 --inline", cardID), &shotRes); err != nil {
		t.Fatalf("ctl screenshot --node: %v", err)
	}
	if shotRes.NodeID != uint64(cardID) || shotRes.Width <= 0 || shotRes.Height <= 0 || shotRes.PNGBase64 == "" {
		t.Fatalf("unexpected non-live screenshot --node result: %+v", shotRes)
	}
	var moveRes ctl.InputActionResult
	if err := cl.DoJSON("input move 50 50", &moveRes); err != nil {
		t.Fatalf("ctl input move: %v", err)
	}
	if moveRes.Action != "move" || moveRes.Events != 1 {
		t.Fatalf("unexpected input move result: %+v", moveRes)
	}
	var tasksRes ctl.TasksResult
	if err := cl.DoJSON("tasks --limit 1", &tasksRes); err != nil {
		t.Fatalf("ctl tasks --limit 1: %v", err)
	}
	if tasksRes.ActiveCount == 0 {
		t.Fatalf("expected >= 1 active ui.Task recorded, got %+v", tasksRes)
	}
	var focusRes ctl.FocusStateResult
	if err := cl.DoJSON("focus", &focusRes); err != nil {
		t.Fatalf("ctl focus: %v", err)
	}
	if focusRes.FocusedNodeID != uint64(cardID) {
		t.Fatalf("expected focus command to report card #%d, got %+v", cardID, focusRes)
	}
	var warnRes ctl.DevWarningsResult
	if err := cl.DoJSON("warnings", &warnRes); err != nil {
		t.Fatalf("ctl warnings: %v", err)
	}
	if err := v.Dev().AuditParity(2); err != nil {
		t.Fatalf("AuditParity: %v", err)
	}
}

func TestUIDevZeroOverheadOffPathAndCtlRace(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.SetMask(probe.MaskOff)
	defer rec.SetMask(prevMask)

	sr, err := rt.NewOffscreenRenderer("software", 320, 200, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	v := newHeadlessView(sr, 320, 200, 1, func(c *Ctx) {
		Col(c).W(Px(320)).H(Px(200)).TestID("root-col").Body(func() {
			Scope(c, func(sc *Ctx) {
				Text(sc, "item", TextStyle{Size: 13})
			})
		})
	}, RootOpts{})

	if v.dev == nil {
		t.Fatalf("expected v.dev initialized")
	}
	if v.dev.callsites != nil || v.dev.scopeTriggers != nil || v.dev.scopeRebuildsMap != nil ||
		v.dev.scopeMeta != nil || v.dev.warnSeen != nil || v.dev.drivenStreaks != nil || v.dev.tasks != nil {
		t.Fatalf("expected lazy nil dev maps when devtools/ctl disabled")
	}
	allocs := testing.AllocsPerRun(50, func() {
		v.devSetScopeTrigger(1, "state")
		v.devRecordScopeRebuild(1, 40, time.Millisecond, false)
		v.devRecordDrivenRebuild(1, 40, time.Millisecond, "test.go:1")
	})
	if allocs != 0 {
		t.Fatalf("off-path devRecordScopeRebuild/devRecordDrivenRebuild/devSetScopeTrigger allocs = %v, want 0", allocs)
	}
	if v.dev.scopeTriggers != nil || v.dev.scopeRebuildsMap != nil || v.dev.scopeMeta != nil || v.dev.drivenStreaks != nil {
		t.Fatalf("off-path calls must keep lazy dev maps nil")
	}
	v.Detach()

	// Verify concurrent SetDiagnostics, scope rebuilds, and ctl ScopeMetaLookup/memory/l1/xray under -race.
	t.Setenv("ETCH_PROBE_ADDR", "127.0.0.1:0")
	srv, err := ctl.StartEnv(rec)
	if err != nil || srv == nil {
		t.Fatalf("ctl.StartEnv: %v", err)
	}
	defer func() { _ = ctl.CloseActive() }()

	cl, err := ctl.Dial(srv.Addr())
	if err != nil {
		t.Fatalf("ctl.Dial: %v", err)
	}
	defer func() { _ = cl.Close() }()

	var tick *State[int]
	vCtl := newHeadlessView(sr, 320, 200, 1, func(c *Ctx) {
		if tick == nil {
			tick = UseState(c, 0)
		}
		Col(c).W(Px(320)).H(Px(200)).Body(func() {
			Scope(c, func(sc *Ctx) {
				Text(sc, "sync-tick", TextStyle{Size: 13})
				_ = tick.Get(sc)
			})
		})
	}, RootOpts{})
	defer vCtl.Detach()
	if _, err := vCtl.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("initial StepFrame: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 15; i++ {
			vCtl.Dev().SetDiagnostics(i%2 == 0)
			if tick != nil {
				tick.Set(i)
			}
			_, _ = ctl.LookupScopeMeta(1)
			_, _ = ctl.LookupScopeMeta(2)
			var l1 ctl.L1Bundle
			_ = cl.DoJSON(ctl.CmdL1, &l1)
			var xb ctl.XrayBundle
			_ = cl.DoJSON(ctl.CmdXray, &xb)
			time.Sleep(time.Millisecond)
		}
	}()
	for i := 0; i < 10; i++ {
		if _, err := vCtl.stepFrame(16*time.Millisecond, time.Duration(i+1)*16*time.Millisecond); err != nil {
			t.Fatalf("StepFrame: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	<-done
}

func strPtr(s string) *string { return &s }

func assertRectClose(t *testing.T, label string, got, want geom.RectF, eps float64) {
	t.Helper()
	if math.Abs(got.X-want.X) > eps || math.Abs(got.Y-want.Y) > eps ||
		math.Abs(got.W-want.W) > eps || math.Abs(got.H-want.H) > eps {
		t.Fatalf("%s = %+v, want %+v (eps=%v)", label, got, want, eps)
	}
}

func TestDevTreeSnapshotVisibleRectAndTransformBounds(t *testing.T) {
	sr, err := rt.NewOffscreenRenderer("software", 800, 600, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	scrollSt := &ScrollState{}

	rootFn := func(c *Ctx) {
		Box(c).W(Px(800)).H(Px(600)).Body(func() {
			// 1. Element positioned far from origin where X >= W && Y >= H.
			Box(c).Absolute().Pos(400, 300).W(Px(80)).H(Px(24)).Bg(Hex(0x336699)).TestID("offset-btn")

			// 2. Element inside a bordered ClipRect container (partially clipped + completely clipped sibling).
			Box(c).Absolute().Pos(100, 80).W(Px(120)).H(Px(60)).Border(Stroke(2, Hex(0xffffff))).Clip(ClipRect).Body(func() {
				Box(c).Absolute().Pos(10, 40).W(Px(80)).H(Px(50)).Bg(Hex(0x4488aa)).TestID("clipped-partial")
				Box(c).Absolute().Pos(10, 90).W(Px(80)).H(Px(30)).Bg(Hex(0xaa4444)).TestID("clipped-offscreen")
			})

			// 3. Scrollable container with child that moves under pure-L1 scroll.
			Col(c).Absolute().Pos(20, 200).W(Px(160)).H(Px(80)).Scroll(ScrollOpts{State: scrollSt}).Border(Stroke(1, Hex(0x555555))).TestID("scroll-host").Body(func() {
				Box(c).W(Px(140)).H(Px(60)).Bg(Hex(0x223344)).TestID("scroll-item-0")
				Box(c).W(Px(140)).H(Px(60)).Bg(Hex(0x334455)).TestID("scroll-item-1")
				Box(c).W(Px(140)).H(Px(60)).Bg(Hex(0x445566)).TestID("scroll-item-2")
			})

			// 4. Non-interactive/non-accessible nodes with Translate and Scale inside a hit-tested ancestor.
			Box(c).Absolute().Pos(300, 100).W(Px(200)).H(Px(120)).OnClick(func(*InputEvent) {}).Body(func() {
				Box(c).Absolute().Pos(20, 10).W(Px(50)).H(Px(20)).Translate(35, 15).Bg(Hex(0x22aa66)).TestID("xf-translate")
				Box(c).Absolute().Pos(10, 40).W(Px(40)).H(Px(20)).Scale(2).TransformOrigin(0.5, 0.5).Bg(Hex(0xaa6622)).TestID("xf-scale")
			})
		})
	}

	v := newHeadlessView(sr, 800, 600, 1, rootFn, RootOpts{})
	defer v.Detach()
	v.Dev().SetDiagnostics(true)
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	findNode := func(testID string) DevNodeInfo {
		t.Helper()
		for _, n := range v.Dev().TreeSnapshot() {
			if n.TestID == testID {
				return n
			}
		}
		t.Fatalf("node %q not found in TreeSnapshot", testID)
		return DevNodeInfo{}
	}

	// 1. Surface-space VisibleRect for (400, 300, 80, 24) where X >= W && Y >= H.
	btn := findNode("offset-btn")
	wantBtn := geom.RectF{X: 400, Y: 300, W: 80, H: 24}
	assertRectClose(t, "offset-btn.Bounds", btn.Bounds, wantBtn, 0.5)
	assertRectClose(t, "offset-btn.ScreenBounds", btn.ScreenBounds, wantBtn, 0.5)
	assertRectClose(t, "offset-btn.VisibleRect", btn.VisibleRect, wantBtn, 0.5)

	// 2. Bordered ClipRect parent at (100, 80, 120, 60) with 2px border -> clip rect (102, 82, 116, 56), bottom=138.
	part := findNode("clipped-partial")
	// Child at parent + (10, 40) = (110, 120, 80, 50) -> clipped bottom at 138 -> H = 18.
	assertRectClose(t, "clipped-partial.ScreenBounds", part.ScreenBounds, geom.RectF{X: 110, Y: 120, W: 80, H: 50}, 0.5)
	assertRectClose(t, "clipped-partial.VisibleRect", part.VisibleRect, geom.RectF{X: 110, Y: 120, W: 80, H: 18}, 0.5)

	off := findNode("clipped-offscreen")
	assertRectClose(t, "clipped-offscreen.VisibleRect", off.VisibleRect, geom.RectF{}, 0.01)

	// 3. Scrollable container at (20, 200, 160, 80) with 1px border -> clip rect (21, 201, 158, 78).
	item1Before := findNode("scroll-item-1")
	assertRectClose(t, "scroll-item-1.Bounds before scroll", item1Before.Bounds, geom.RectF{X: 21, Y: 261, W: 140, H: 60}, 1.5)
	if item1Before.VisibleRect.H >= 59 || item1Before.VisibleRect.H <= 0 {
		t.Fatalf("expected scroll-item-1 partially clipped before scroll, got VisibleRect=%+v", item1Before.VisibleRect)
	}

	// Scroll down via pointer wheel (L1 ChannelBank scroll) and verify live surface bounds + VisibleRect shift up.
	v.dispatchEvent(input.SurfaceEvent{
		Kind:        input.PointerScroll,
		X:           100,
		Y:           240,
		DY:          40,
		Precise:     true,
		ScrollPhase: input.ScrollPhaseChanged,
		Timestamp:   32 * time.Millisecond,
	})
	if _, err := v.stepFrame(16*time.Millisecond, 48*time.Millisecond); err != nil {
		t.Fatalf("StepFrame after scroll: %v", err)
	}
	item1After := findNode("scroll-item-1")
	if item1After.ScreenBounds.Y >= item1Before.ScreenBounds.Y-10 {
		t.Fatalf("expected scroll-item-1 ScreenBounds.Y to shift up after L1 scroll: before=%+v after=%+v", item1Before.ScreenBounds, item1After.ScreenBounds)
	}
	if item1After.VisibleRect.H <= item1Before.VisibleRect.H+10 {
		t.Fatalf("expected scroll-item-1 VisibleRect.H to grow after scrolling into view: before=%+v after=%+v", item1Before.VisibleRect, item1After.VisibleRect)
	}
	if item1After.VisibleRect.Y < 200 || item1After.VisibleRect.Y+item1After.VisibleRect.H > 280 {
		t.Fatalf("expected scroll-item-1 VisibleRect within scroll container [200..280], got %+v", item1After.VisibleRect)
	}

	// 4. Non-interactive Translate and Scale nodes inside a hit-tested ancestor must NOT be shadowed.
	// Parent at (300, 100):
	// xf-translate layout at (320, 110, 50, 20) + Translate(35, 15) => (355, 125, 50, 20).
	xfT := findNode("xf-translate")
	wantT := geom.RectF{X: 355, Y: 125, W: 50, H: 20}
	assertRectClose(t, "xf-translate.ScreenBounds", xfT.ScreenBounds, wantT, 0.5)
	assertRectClose(t, "xf-translate.VisibleRect", xfT.VisibleRect, wantT, 0.5)

	// xf-scale layout at (310, 140, 40, 20), origin=(0.5, 0.5) => center (330, 150), Scale(2) => (290, 130, 80, 40).
	xfS := findNode("xf-scale")
	wantS := geom.RectF{X: 290, Y: 130, W: 80, H: 40}
	assertRectClose(t, "xf-scale.ScreenBounds", xfS.ScreenBounds, wantS, 0.5)
	assertRectClose(t, "xf-scale.VisibleRect", xfS.VisibleRect, wantS, 0.5)
}

func TestDevNodeInfoHitTargetPassThroughAndScopeID(t *testing.T) {
	rec := probe.Default()
	prevMask := rec.Mask()
	rec.Reset()
	rec.SetMask(probe.MaskAll)
	defer rec.SetMask(prevMask)

	sr, err := rt.NewOffscreenRenderer("software", 400, 300, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	var counter *State[int]
	rootFn := func(c *Ctx) {
		if counter == nil {
			counter = UseState(c, 0)
		}
		Col(c).W(Px(400)).H(Px(300)).Body(func() {
			Box(c).W(Px(100)).H(Px(24)).Bg(Hex(0x222222)).TestID("plain-box")
			Box(c).W(Px(100)).H(Px(24)).OnClick(func(*InputEvent) {}).TestID("click-box")
			Box(c).W(Px(100)).H(Px(24)).Opaque().TestID("opaque-box")
			Box(c).W(Px(100)).H(Px(40)).Scroll().TestID("scroll-box").Body(func() {
				Box(c).W(Px(100)).H(Px(80))
			})
			Box(c).W(Px(100)).H(Px(24)).OnClick(func(*InputEvent) {}).PassThrough().TestID("pass-box")
			Box(c).W(Px(100)).H(Px(24)).PassThroughSubtree().TestID("pass-subtree").Body(func() {
				Box(c).W(Px(80)).H(Px(20)).OnClick(func(*InputEvent) {}).TestID("pass-subtree-child")
			})
			Scope(c, func(sc *Ctx) {
				_ = counter.Get(sc)
				Box(sc).W(Px(120)).H(Px(24)).TestID("scoped-child")
			})
		})
	}

	v := newHeadlessView(sr, 400, 300, 1, rootFn, RootOpts{})
	defer v.Detach()
	v.Dev().SetDiagnostics(true)
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}

	// Trigger a scope-only rebuild so probe records the ScopeID.
	counter.Set(1)
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}

	snap := v.Dev().TreeSnapshot()
	byTestID := make(map[string]DevNodeInfo, len(snap))
	byID := make(map[NodeID]DevNodeInfo, len(snap))
	for _, n := range snap {
		byID[n.ID] = n
		if n.TestID != "" {
			byTestID[n.TestID] = n
		}
	}

	checkHit := func(testID string, wantHit, wantPass bool) {
		t.Helper()
		n, ok := byTestID[testID]
		if !ok {
			t.Fatalf("missing node %q in TreeSnapshot", testID)
		}
		if n.HitTarget != wantHit || n.PassThrough != wantPass {
			t.Fatalf("%s: HitTarget=%v PassThrough=%v, want HitTarget=%v PassThrough=%v",
				testID, n.HitTarget, n.PassThrough, wantHit, wantPass)
		}
	}
	checkHit("plain-box", false, false)
	checkHit("click-box", true, false)
	checkHit("opaque-box", true, false)
	checkHit("scroll-box", true, false)
	checkHit("pass-box", false, true)
	checkHit("pass-subtree", false, true)
	checkHit("pass-subtree-child", false, true)

	// Verify omitzero keeps JSON compact for non-hit / non-pass-through nodes.
	rawPlain, err := json.Marshal(byTestID["plain-box"])
	if err != nil {
		t.Fatalf("marshal plain-box: %v", err)
	}
	if strings.Contains(string(rawPlain), "hit_target") || strings.Contains(string(rawPlain), "pass_through") {
		t.Fatalf("expected omitzero to omit false hit_target/pass_through, got %s", rawPlain)
	}

	// Verify Scope node and its child share the rebuilt ScopeID recorded by probe.
	scopedChild, ok := byTestID["scoped-child"]
	if !ok || scopedChild.ScopeID < 2 {
		t.Fatalf("expected scoped-child with ScopeID >= 2, got %+v", scopedChild)
	}
	scopeNode, ok := byID[scopedChild.Parent]
	if !ok || scopeNode.Kind != "Scope" || scopeNode.ScopeID != scopedChild.ScopeID {
		t.Fatalf("expected parent Scope node to expose owned ScopeID=%d, got %+v", scopedChild.ScopeID, scopeNode)
	}
	attrs := rec.RecentAttributions(nil)
	var matchedAttr bool
	for _, a := range attrs {
		if a.ScopeID == scopedChild.ScopeID && a.Seq > 0 {
			matchedAttr = true
			break
		}
	}
	if !matchedAttr {
		t.Fatalf("expected probe.RecentAttributions to contain ScopeID=%d with Seq>0, got %+v", scopedChild.ScopeID, attrs)
	}
}

func TestCtlInputEnsuresVirtualFocusHookAndSkipsLog(t *testing.T) {
	sr, err := rt.NewOffscreenRenderer("software", 200, 120, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer sr.Destroy()

	v := newHeadlessView(sr, 200, 120, 1, func(c *Ctx) {
		Box(c).W(Px(200)).H(Px(120)).TestID("target").OnClick(func(*InputEvent) {})
	}, RootOpts{})
	defer v.Detach()
	v.rebuildFrame()
	if _, err := v.stepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("stepFrame: %v", err)
	}

	var calls []int
	unreg := ctl.RegisterInputFocusHook(func(windowID int) {
		calls = append(calls, windowID)
	})
	defer unreg()

	// Headless surface has WindowID()==0 so EnsureInputFocus ignores <=0; verify
	// hook directly via EnsureInputFocus(7) and verify input log skips it.
	ctl.EnsureInputFocus(0)
	if len(calls) != 0 {
		t.Fatalf("EnsureInputFocus(0) unexpectedly called hook: %v", calls)
	}
	if _, err := v.handleCtlInput([]string{"log"}, "log"); err != nil {
		t.Fatalf("handleCtlInput(log): %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("input log unexpectedly called input focus hook: %v", calls)
	}
	ctl.EnsureInputFocus(7)
	if len(calls) != 1 || calls[0] != 7 {
		t.Fatalf("EnsureInputFocus(7) calls = %v, want [7]", calls)
	}
}
