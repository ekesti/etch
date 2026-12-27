//go:build darwin && !ios

package devcmd

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"ekesti.dev/etch/internal/rt/probe/ctl"
)

var (
	macosWorkspaceOnce syncOnceFlag
	macosAppKitLoaded  bool
)

type syncOnceFlag struct {
	done bool
}

func macosFrontmostApp() (pid int, bundleID string, ok bool) {
	if !macosWorkspaceOnce.done {
		macosWorkspaceOnce.done = true
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err == nil {
			macosAppKitLoaded = true
		}
	}
	if !macosAppKitLoaded {
		return 0, "", false
	}
	wsCls := objc.GetClass("NSWorkspace")
	if wsCls == 0 {
		return 0, "", false
	}
	ws := objc.ID(wsCls).Send(objc.RegisterName("sharedWorkspace"))
	if ws == 0 {
		return 0, "", false
	}
	app := ws.Send(objc.RegisterName("frontmostApplication"))
	if app == 0 {
		return 0, "", false
	}
	pid = int(int32(app.Send(objc.RegisterName("processIdentifier"))))
	if bid := app.Send(objc.RegisterName("bundleIdentifier")); bid != 0 {
		var buf [256]byte
		const nsUTF8StringEncoding = 4
		if bid.Send(objc.RegisterName("getCString:maxLength:encoding:"), &buf[0], uintptr(len(buf)), nsUTF8StringEncoding) != 0 {
			if i := bytes.IndexByte(buf[:], 0); i >= 0 {
				bundleID = string(buf[:i])
			}
		}
	}
	return pid, bundleID, pid > 0
}

// TestMacOSBackgroundModeZeroFocusStealLive launches a real macOS Etch window
// under ETCH_BACKGROUND=1 and verifies end-to-end that:
//  1. Launch & window show NEVER steal NSWorkspace.frontmostApplication.
//  2. The first non-flyout window starts with simulated focus (focused=true, virtual_focused=true)
//     and renders focused pixels in `etch ctl screenshot`.
//  3. `etch ctl windows focus <id>` switches simulated focus to a second (initially hidden)
//     window without touching macOS foreground activation, and renders focused pixels for it.
//  4. `etch ctl input click` interacts with the virtually focused window and updates rendered
//     pixels + tree while macOS frontmostApplication stays 100% unchanged.
//  5. `etch ctl windows focus off` releases simulated focus cleanly.
func TestMacOSBackgroundModeZeroFocusStealLive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real macOS live GUI verification in -short mode")
	}

	beforePID, beforeBundle, ok := macosFrontmostApp()
	if !ok {
		t.Skip("NSWorkspace frontmostApplication unavailable (no active macOS GUI session)")
	}
	if beforePID == os.Getpid() {
		t.Skip("test runner itself is frontmostApplication")
	}
	t.Logf("macOS frontmostApplication before launch: pid=%d bundle=%q", beforePID, beforeBundle)

	repoRoot := repoRootDir(t)
	appDir := t.TempDir()
	initLiveTestModule(t, appDir, repoRoot)

	appSrc := `package main

import (
	"fmt"
	"os"

	"ekesti.dev/etch"
	"ekesti.dev/etch/ui"
)

func main() {
	etch.App.SetName("EtchBgProbe")
	etch.App.WhenReady(func() {
		clicks := 0
		var w1 *etch.Window
		r1 := ui.New(func(c *ui.Ctx) {
			env := c.Env()
			bg := ui.Hex(0xEF4444) // unfocused red
			if env.Focused && env.Active {
				if clicks > 0 {
					bg = ui.Hex(0xF59E0B) // focused + clicked gold
				} else {
					bg = ui.Hex(0x22C55E) // focused green
				}
			}
			ui.Col(c).W(ui.Px(360)).H(ui.Px(240)).Bg(bg).Body(func() {
				ui.Box(c).W(ui.Px(160)).H(ui.Px(60)).Bg(ui.Hex(0x111827)).TestID("action-btn").OnClick(func(*ui.InputEvent) {
					clicks++
					if w1 != nil {
						w1.Invalidate()
					}
				}).Body(func() {
					ui.Text(c, fmt.Sprintf("clicks:%d focused:%v", clicks, env.Focused), ui.TextStyle{Size: 16})
				})
			})
		})
		var err error
		w1, err = etch.NewWindow(etch.WindowOptions{
			Title:   "BgPrimary",
			Width:   360,
			Height:  240,
			Content: r1.Content(),
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			etch.App.Exit(1)
		}

		r2 := ui.New(func(c *ui.Ctx) {
			env := c.Env()
			bg := ui.Hex(0xEF4444) // unfocused red
			if env.Focused && env.Active {
				bg = ui.Hex(0x3B82F6) // focused blue
			}
			ui.Box(c).W(ui.Px(320)).H(ui.Px(200)).Bg(bg).TestID("secondary-root").Body(func() {
				ui.Text(c, fmt.Sprintf("secondary focused:%v", env.Focused), ui.TextStyle{Size: 16})
			})
		})
		if _, err := etch.NewWindow(etch.WindowOptions{
			Title:   "BgSecondary",
			Width:   320,
			Height:  200,
			Hidden:  true,
			Content: r2.Content(),
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			etch.App.Exit(1)
		}
	})
	if err := etch.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`
	if err := os.WriteFile(filepath.Join(appDir, "main.go"), []byte(appSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	binPath := filepath.Join(appDir, "bgprobe")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Dir = appDir
	buildCmd.Env = devBuildEnv(os.Environ(), appDir)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build bgprobe failed: %v\n%s", err, out)
	}

	sockPath := fmt.Sprintf("/tmp/etch-bg-live-%d.sock", os.Getpid())
	_ = os.Remove(sockPath)
	t.Cleanup(func() { _ = os.Remove(sockPath) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Env = setEnvVar(setEnvVar(setEnvVar(os.Environ(), "ETCH_BACKGROUND", "1"), "ETCH_DEV_CTL", sockPath), "ETCH_DEV", "1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start bgprobe: %v", err)
	}
	childPID := cmd.Process.Pid
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	assertFrontmostUnchanged := func(step string) {
		t.Helper()
		gotPID, gotBundle, gotOK := macosFrontmostApp()
		if !gotOK {
			t.Fatalf("%s: frontmostApplication became unavailable", step)
		}
		if gotPID == childPID {
			t.Fatalf("%s: FOCUS STEAL DETECTED! frontmostApplication switched to bgprobe pid=%d (was pid=%d bundle=%q)",
				step, childPID, beforePID, beforeBundle)
		}
		if gotPID != beforePID {
			t.Fatalf("%s: frontmostApplication changed from pid=%d (%q) to pid=%d (%q)",
				step, beforePID, beforeBundle, gotPID, gotBundle)
		}
	}

	// Wait for ctl socket to come online.
	var cl *ctl.Client
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := ctl.Dial(sockPath)
		if err == nil {
			if resp, perr := c.Command("ping"); perr == nil && resp.OK {
				cl = c
				break
			}
			_ = c.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cl == nil {
		t.Fatalf("timed out waiting for bgprobe ctl socket %s; stderr:\n%s", sockPath, stderr.String())
	}
	defer cl.Close()

	type winInfo struct {
		ID             int    `json:"id"`
		Title          string `json:"title"`
		Focused        bool   `json:"focused"`
		VirtualFocused bool   `json:"virtual_focused"`
		Hidden         bool   `json:"hidden"`
		Selected       bool   `json:"selected"`
	}
	getWindows := func() []winInfo {
		t.Helper()
		resp, err := cl.Command("windows")
		if err != nil || !resp.OK {
			t.Fatalf("ctl windows failed: err=%v resp=%+v", err, resp)
		}
		var out []winInfo
		if err := json.Unmarshal(resp.Data, &out); err != nil {
			t.Fatalf("unmarshal windows: %v", err)
		}
		return out
	}

	// Wait for primary window to show and auto-engage virtual focus.
	var w1ID, w2ID int
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		wins := getWindows()
		var p1, p2 *winInfo
		for i := range wins {
			switch wins[i].Title {
			case "BgPrimary":
				p1 = &wins[i]
			case "BgSecondary":
				p2 = &wins[i]
			}
		}
		if p1 != nil && p2 != nil && !p1.Hidden && p1.Focused && p1.VirtualFocused {
			w1ID, w2ID = p1.ID, p2.ID
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if w1ID == 0 || w2ID == 0 {
		t.Fatalf("windows did not reach expected startup virtual focus state: %+v", getWindows())
	}
	assertFrontmostUnchanged("after launch & startup virtual focus")

	sampleCornerRGB := func(label string) (r, g, b uint8) {
		t.Helper()
		shotPath := filepath.Join(appDir, label+".png")
		resp, err := cl.Command("screenshot --out " + shotPath)
		if err != nil || !resp.OK {
			t.Fatalf("screenshot %s failed: err=%v resp=%+v", label, err, resp)
		}
		f, err := os.Open(shotPath)
		if err != nil {
			t.Fatalf("open screenshot %s: %v", label, err)
		}
		defer f.Close()
		img, err := png.Decode(f)
		if err != nil {
			t.Fatalf("decode screenshot %s: %v", label, err)
		}
		bounds := img.Bounds()
		if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
			t.Fatalf("empty screenshot %s: %v", label, bounds)
		}
		// Sample bottom-right background pixel well clear of the top-left button.
		c := img.At(bounds.Max.X-10, bounds.Max.Y-10)
		rr, gg, bb, _ := c.RGBA()
		return uint8(rr >> 8), uint8(gg >> 8), uint8(bb >> 8)
	}

	waitRGB := func(label string, wantR, wantG, wantB uint8) {
		t.Helper()
		var r, g, b uint8
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			r, g, b = sampleCornerRGB(label)
			if absDiff(r, wantR) <= 12 && absDiff(g, wantG) <= 12 && absDiff(b, wantB) <= 12 {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("%s pixel RGB=(%d,%d,%d), want ~(%d,%d,%d)", label, r, g, b, wantR, wantG, wantB)
	}

	// 1. Primary window renders focused green (#22C55E -> 34, 197, 94) and runs at active residency.
	waitRGB("primary-focused", 0x22, 0xC5, 0x5E)
	l1Resp, err := cl.Command("l1")
	if err != nil || !l1Resp.OK {
		t.Fatalf("ctl l1 failed: err=%v resp=%+v", err, l1Resp)
	}
	var l1 ctl.L1Bundle
	if err := json.Unmarshal(l1Resp.Data, &l1); err != nil {
		t.Fatalf("unmarshal l1: %v", err)
	}
	if !strings.EqualFold(l1.Surface.ResidencyTier, "active") {
		t.Fatalf("virtually focused background window residency_tier = %q, want active", l1.Surface.ResidencyTier)
	}
	assertFrontmostUnchanged("after primary screenshot & l1 residency check")

	// 2. Switch virtual focus to hidden Secondary window -> shows quietly, becomes virtually focused,
	//    renders focused blue (#3B82F6 -> 59, 130, 246), ZERO OS focus steal!
	resp, err := cl.Command(fmt.Sprintf("windows focus %d", w2ID))
	if err != nil || !resp.OK {
		t.Fatalf("windows focus %d failed: err=%v resp=%+v", w2ID, err, resp)
	}
	assertFrontmostUnchanged("after windows focus secondary")
	waitRGB("secondary-focused", 0x3B, 0x82, 0xF6)
	assertFrontmostUnchanged("after secondary screenshot")

	// 3. Switch virtual focus back to Primary, inject `ctl input click --test-id action-btn`,
	//    verify tree text + gold focused pixels (#F59E0B -> 245, 158, 11), ZERO OS focus steal!
	if resp, err := cl.Command(fmt.Sprintf("windows focus %d", w1ID)); err != nil || !resp.OK {
		t.Fatalf("windows focus %d failed: err=%v resp=%+v", w1ID, err, resp)
	}
	assertFrontmostUnchanged("after windows focus primary")
	if resp, err := cl.Command("input click --test-id action-btn"); err != nil || !resp.OK {
		t.Fatalf("input click failed: err=%v resp=%+v", err, resp)
	}
	if resp, err := cl.Command("input key tab"); err != nil || !resp.OK {
		t.Fatalf("input key failed: err=%v resp=%+v", err, resp)
	}
	assertFrontmostUnchanged("after ctl input click + key")
	waitRGB("primary-clicked-focused", 0xF5, 0x9E, 0x0B)
	assertFrontmostUnchanged("after post-click screenshot")

	treeResp, err := cl.Command("tree")
	if err != nil || !treeResp.OK || !strings.Contains(string(treeResp.Data), "clicks:1 focused:true") {
		t.Fatalf("expected updated focused tree after click, err=%v data=%s", err, string(treeResp.Data))
	}

	// 4. `windows focus off` releases simulated focus cleanly without OS focus steal.
	if resp, err := cl.Command("windows focus off"); err != nil || !resp.OK {
		t.Fatalf("windows focus off failed: err=%v resp=%+v", err, resp)
	}
	assertFrontmostUnchanged("after windows focus off")
	for _, w := range getWindows() {
		if w.Focused || w.VirtualFocused {
			t.Fatalf("expected all windows unfocused after windows focus off, got %+v", w)
		}
	}

	_, _ = cl.Command("session quit")
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
	assertFrontmostUnchanged("after clean quit")
}

func absDiff(a, b uint8) int {
	d := int(a) - int(b)
	if d < 0 {
		return -d
	}
	return d
}
