package shell

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/sys/menu"
	"ekesti.dev/etch/sys/paths"
)

// testRecent gives the test empty recent documents in its own user data,
// and the system's list in the fake backend.
func testRecent(t *testing.T) {
	paths.Set(paths.UserData, t.TempDir())
	reset := func() {
		recentDocs.Lock()
		recentDocs.loaded, recentDocs.paths = false, nil
		recentDocs.Unlock()
	}
	reset()
	t.Cleanup(func() { paths.Set(paths.UserData, ""); reset() })
	host.OnMain(func() { fb.RecentDocuments = nil; fb.RecentCleared = 0 })
}

func TestAddRecentDocument(t *testing.T) {
	testRecent(t)
	system := func() []string { return host.OnMainValue(func() []string { return slices.Clone(fb.RecentDocuments) }) }

	// A relative path is recorded as an absolute one, there and with the
	// system.
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("todo.txt", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddRecentDocument("todo.txt"); err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.Abs("todo.txt")
	if got := RecentDocuments(); !slices.Equal(got, []string{want}) {
		t.Errorf("RecentDocuments = %q, want [%q]", got, want)
	}
	if got := system(); !slices.Equal(got, []string{want}) {
		t.Errorf("the system's recent documents = %q, want [%q]", got, want)
	}
	// The newest comes first, once, and the list keeps ten.
	var docPaths []string
	for i := range 12 {
		p := filepath.Join(dir, fmt.Sprintf("%d.txt", i))
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		docPaths = append(docPaths, p)
		if err := AddRecentDocument(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddRecentDocument(docPaths[5]); err != nil {
		t.Fatal(err)
	}
	got := RecentDocuments()
	if len(got) != maxRecentDocuments || got[0] != docPaths[5] || got[1] != docPaths[11] || slices.Contains(got[1:], docPaths[5]) {
		t.Errorf("RecentDocuments = %q", got)
	}
	// Files that no longer exist are left out.
	if err := os.Remove(docPaths[11]); err != nil {
		t.Fatal(err)
	}
	if got := RecentDocuments(); slices.Contains(got, docPaths[11]) || len(got) != maxRecentDocuments-1 {
		t.Errorf("RecentDocuments = %q, want no %s", got, docPaths[11])
	}
	// The list outlives the run.
	recentDocs.Lock()
	recentDocs.loaded, recentDocs.paths = false, nil
	recentDocs.Unlock()
	if got := RecentDocuments(); len(got) != maxRecentDocuments-1 || got[0] != docPaths[5] {
		t.Errorf("RecentDocuments read again = %q", got)
	}
	// An empty path is not recorded.
	if err := AddRecentDocument(""); err == nil {
		t.Error("AddRecentDocument(\"\") succeeded")
	}
}

func TestClearRecentDocuments(t *testing.T) {
	testRecent(t)
	p := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddRecentDocument(p); err != nil {
		t.Fatal(err)
	}
	if err := ClearRecentDocuments(); err != nil {
		t.Fatal(err)
	}
	if got := RecentDocuments(); len(got) != 0 {
		t.Errorf("RecentDocuments after clear = %q, want none", got)
	}
	if got := host.OnMainValue(func() []string { return fb.RecentDocuments }); got != nil {
		t.Errorf("the system's recent documents after clear = %q, want none", got)
	}
	if n := host.OnMainValue(func() int { return fb.RecentCleared }); n != 1 {
		t.Errorf("RecentCleared = %d, want 1", n)
	}
}

// TestOpenRecentWithoutDocuments checks that the Open Recent menu of an
// app without documents lists what it recorded, and gives the file it
// chooses to OnOpenFile.
func TestOpenRecentWithoutDocuments(t *testing.T) {
	testRecent(t)
	p := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AddRecentDocument(p); err != nil {
		t.Fatal(err)
	}
	var opened []string
	off := etch.App.OnOpenFile(func(path string) { opened = append(opened, path) })
	defer off()
	items := menu.NewMenu([]*menu.MenuItem{{Role: menu.RoleOpenRecent}}).Items()[0].Submenu
	if len(items) != 3 || items[0].Label != "folder" || items[2].Label != "Clear Menu" {
		t.Fatalf("Open Recent = %v", items)
	}
	host.OnMain(func() { items[0].Click(items[0], nil) })
	if !slices.Equal(opened, []string{p}) {
		t.Errorf("OnOpenFile got %q, want [%q]", opened, p)
	}
}

// A recent-documents.json that is there and cannot be read is not one that
// holds nothing: an add says so and leaves the list it held, though the
// system still records the document. A clear, which drops the list
// anyway, writes over it.
func TestRecentDocumentsFileThatCannotBeReadIsNotReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode is no bar on Windows, and root reads every file")
	}
	testRecent(t)
	dir, err := paths.Get(paths.UserData)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "recent-documents.json")
	if err := os.WriteFile(f, []byte(`["/a","/b"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(f, 0o600) })

	if err := AddRecentDocument("/c"); err == nil {
		t.Fatal("an add over a list that could not be read said nothing")
	}
	if got := host.OnMainValue(func() []string { return slices.Clone(fb.RecentDocuments) }); !slices.Equal(got, []string{"/c"}) {
		t.Errorf("the system's recent documents = %q, want [/c]", got)
	}
	if err := os.Chmod(f, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(f); err != nil || string(got) != `["/a","/b"]` {
		t.Errorf("the file was replaced: %q (%v)", got, err)
	}
	// Readable again, the list is back.
	if err := AddRecentDocument("/c"); err != nil {
		t.Fatal(err)
	}
	recentDocs.Lock()
	got := slices.Clone(recentDocs.paths)
	recentDocs.Unlock()
	if !slices.Equal(got, []string{"/c", "/a", "/b"}) {
		t.Errorf("the list once readable = %q, want [/c /a /b]", got)
	}

	if err := os.Chmod(f, 0o000); err != nil {
		t.Fatal(err)
	}
	recentDocs.Lock()
	recentDocs.loaded, recentDocs.paths = false, nil
	recentDocs.Unlock()
	if err := ClearRecentDocuments(); err != nil {
		t.Fatal(err)
	}
	if n := host.OnMainValue(func() int { return fb.RecentCleared }); n != 1 {
		t.Errorf("the system's list was cleared %d times, want once", n)
	}
	if got, err := os.ReadFile(f); err != nil || (string(got) != "[]" && string(got) != "null") {
		t.Errorf("the file after a clear = %q (%v), want an empty list", got, err)
	}
}

func TestRecentDocsWithoutHostAppPath(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", cfg)
	origAppPath := host.AppPath
	host.AppPath = nil
	recentDocs.Lock()
	recentDocs.loaded, recentDocs.paths = false, nil
	recentDocs.Unlock()
	t.Cleanup(func() {
		host.AppPath = origAppPath
		recentDocs.Lock()
		recentDocs.loaded, recentDocs.paths = false, nil
		recentDocs.Unlock()
	})

	p, err := recentFile()
	if err != nil {
		t.Fatalf("recentFile without host.AppPath: %v", err)
	}
	if filepath.Base(p) != "recent-documents.json" {
		t.Fatalf("recentFile = %q, want recent-documents.json", p)
	}
	// Must not panic when sys/paths was never imported.
	if docs := RecentDocuments(); len(docs) != 0 {
		t.Fatalf("RecentDocuments = %v, want empty", docs)
	}
}

// TestRecentDocsConcurrentAddAndClearMatchesFinalState verifies SYS-14:
// concurrent AddRecentDocument and ClearRecentDocuments serialize disk writes
// against final in-memory state so cleared/older lists are never resurrected.
func TestRecentDocsConcurrentAddAndClearMatchesFinalState(t *testing.T) {
	testRecent(t)
	dir := t.TempDir()
	var docPaths []string
	for i := range 8 {
		p := filepath.Join(dir, fmt.Sprintf("doc-%d.txt", i))
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		docPaths = append(docPaths, p)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%3 == 0 {
				_ = ClearRecentDocuments()
			} else {
				_ = AddRecentDocument(docPaths[n%len(docPaths)])
			}
		}(i)
	}
	wg.Wait()

	recentDocs.Lock()
	mem := slices.Clone(recentDocs.paths)
	recentDocs.Unlock()

	f, err := recentFile()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk []string
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(onDisk, mem) {
		t.Fatalf("on-disk recent docs %q diverged from final in-memory state %q", onDisk, mem)
	}
}
