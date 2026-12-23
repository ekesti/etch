package etch

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/mock"
)

var fb *mock.Backend

// TestMain runs the application on the main goroutine with the fake backend,
// like a real program, and runs the test suite on a worker goroutine.
func TestMain(m *testing.M) {
	if os.Getenv("ETCH_TEST_INSTANCE_CHILD") == "1" {
		// Child process used by cross-process launch tests.
		fmt.Println("child started")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	fb = mock.New()
	backendOnce.Do(func() { theBackend = fb })
	if os.Getenv("ETCH_TEST_STUCK_QUIT") == "1" {
		stuckQuit()
	}
	if dir := os.Getenv("ETCH_TEST_CLEAR_WINDOW_STATES"); dir != "" {
		clearWindowStatesOnQuit(dir)
	}
	if mode := os.Getenv("ETCH_TEST_END_SESSION"); mode != "" {
		endSession(mode)
	}
	if mode := os.Getenv("ETCH_TEST_EXIT"); mode != "" {
		exitTestMode(mode)
	}
	// A quit that a test lets through must not end the tests.
	stopGrace = 0
	if os.Getenv("ETCH_TEST_BEFORE_RUN") == "1" {
		beforeRun()
	}
	App.SetName("EtchTest")
	// Keep running when tests close their windows.
	App.OnWindowAllClosed(func() {})
	App.WhenReady(func() {
		go func() { os.Exit(m.Run()) }()
	})
	if err := App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// testWindow creates a window and returns it with its fake native window.
func testWindow(t *testing.T, opts WindowOptions) (*Window, *mock.Window) {
	t.Helper()
	w, err := NewWindow(opts)
	if err != nil {
		t.Fatalf("NewWindow: %v", err)
	}
	t.Cleanup(w.Destroy)
	wins := fb.Windows()
	return w, wins[len(wins)-1]
}

// needsAppCalls lists the calls that require a running application loop.
var needsAppCalls = []struct {
	name string
	call func()
}{
	{"App.Focus", func() { App.Focus() }},
	{"App.Hide", func() { App.Hide() }},
	{"App.Show", func() { App.Show() }},
	{"App.IsHidden", func() { App.IsHidden() }},
	{"App.SetBadge", func() { App.SetBadge("1") }},
	{"App.Badge", func() { _ = App.Badge() }},
	{"App.SetBadgeCount", func() { App.SetBadgeCount(1) }},
	{"App.ShowAboutPanel", func() { App.ShowAboutPanel(AboutPanelOptions{}) }},
	{"Screen.Displays", func() { Screen.Displays() }},
	{"Screen.PrimaryDisplay", func() { Screen.PrimaryDisplay() }},
	{"Screen.CursorScreenPoint", func() { Screen.CursorScreenPoint() }},
	{"Screen.DisplayNearestPoint", func() { Screen.DisplayNearestPoint(Point{}) }},
	{"Screen.DisplayMatching", func() { Screen.DisplayMatching(Rectangle{}) }},
}

// beforeRun runs in a helper process for TestBeforeRun before App.Run initializes
// the backend, testing pre-Run guards cleanly.
func beforeRun() {
	for _, c := range needsAppCalls {
		func() {
			defer func() { fmt.Printf("%s: %v\n", c.name, recover()) }()
			c.call()
		}()
	}
	App.WhenReady(func() {
		fmt.Println("ready: true")
		App.Quit()
	})
	if err := App.Run(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	os.Exit(0)
}

// TestBeforeRun checks that calls requiring a running loop panic with consistent errors before Run.
func TestBeforeRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ETCH_TEST_BEFORE_RUN=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	text := string(out)
	wants := []string{"ready: true\n"}
	for _, c := range needsAppCalls {
		wants = append(wants, c.name+": etch: "+c.name+" called before ")
	}
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in the output:\n%s", want, text)
		}
	}
}

func TestPackageInfo(t *testing.T) {
	defer func(n, v, id string) { packageName, packageVersion, packageIdentifier = n, v, id }(packageName, packageVersion, packageIdentifier)
	if _, ok := packageInfo(); ok {
		t.Fatal("the test binary is not packaged")
	}
	packageName, packageVersion, packageIdentifier = "My App", "1.2.3", "com.example.app"
	if info, ok := packageInfo(); !ok || info.Name != "My App" || info.Version != "1.2.3" || info.Identifier != "com.example.app" || !App.IsPackaged() {
		t.Errorf("linked package info = %+v %v", info, ok)
	}
}

func TestFileArgs(t *testing.T) {
	defer func(s string) { packageFileExtensions = s }(packageFileExtensions)
	packageFileExtensions = " .MD , txt "
	dir := t.TempDir()
	for _, f := range []string{"a.md", "b.TXT", "c.png"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(dir, "b.TXT"))}).String()
	localhostURL := (&url.URL{Scheme: "file", Host: "LOCALHOST", Path: filepath.ToSlash(filepath.Join(dir, "a.md"))}).String()
	remoteURL := (&url.URL{Scheme: "file", Host: "evil.example", Path: filepath.ToSlash(filepath.Join(dir, "a.md"))}).String()
	if runtime.GOOS == "windows" {
		fileURL = "file:///" + filepath.ToSlash(filepath.Join(dir, "b.TXT"))
		localhostURL = "file://LOCALHOST/" + filepath.ToSlash(filepath.Join(dir, "a.md"))
		remoteURL = "file://evil.example/" + filepath.ToSlash(filepath.Join(dir, "a.md"))
	}
	got := fileArgs([]string{"--flag", "a.md", fileURL, localhostURL, remoteURL, "c.png", "missing.md", dir}, dir)
	want := []string{filepath.Join(dir, "a.md"), filepath.Join(dir, "b.TXT"), filepath.Join(dir, "a.md")}
	if !slices.Equal(got, want) {
		t.Errorf("fileArgs = %q, want %q", got, want)
	}
	var opened []string
	off := App.OnOpenFile(func(p string) { opened = append(opened, p) })
	onMain(func() { deliverArgs([]string{"a.md"}, dir) })
	off()
	if len(opened) != 1 {
		t.Errorf("OnOpenFile got %q", opened)
	}
}

func TestAppBadge(t *testing.T) {
	t.Cleanup(func() { App.SetBadge("") })

	App.SetBadge("3")
	if got := App.Badge(); got != "3" {
		t.Fatalf("Badge() = %q, want %q", got, "3")
	}
	App.SetBadgeCount(12)
	if got := App.Badge(); got != "12" {
		t.Fatalf("after SetBadgeCount(12), Badge() = %q, want %q", got, "12")
	}
	App.SetBadgeCount(0)
	if got := App.Badge(); got != "" {
		t.Fatalf("after SetBadgeCount(0), Badge() = %q, want empty", got)
	}
}
