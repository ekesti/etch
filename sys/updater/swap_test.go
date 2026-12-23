package updater

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ekesti.dev/etch/internal/update"
)

func swapTree(t *testing.T, files map[string]string, list []string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if strings.HasSuffix(name, "/") {
			err = os.MkdirAll(p, 0o755)
		} else {
			err = os.WriteFile(p, []byte(content), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if list != nil {
		if err := update.WriteFileList(dir, list); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func swapState(t *testing.T, target string) (map[string]string, []string) {
	t.Helper()
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]string{}
	for _, e := range entries {
		switch {
		case e.Name() == update.FileList:
		case e.IsDir():
			state[e.Name()] = "/"
		default:
			b, _ := os.ReadFile(filepath.Join(target, e.Name()))
			state[e.Name()] = string(b)
		}
	}
	b, err := os.ReadFile(filepath.Join(target, update.FileList))
	if err != nil {
		return state, nil
	}
	return state, update.ParseFileList(b)
}

func TestSwapFiles(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed map[string]string
		list      []string
		update    map[string]string
		want      map[string]string
		wantList  []string
	}{{
		name:      "removes obsolete tracked entries",
		installed: map[string]string{"app.exe": "v1", "old.txt": "old", "resources/": "", "resources/icon.png": "icon", "keep.txt": "same"},
		list:      []string{"app.exe", "keep.txt", "old.txt", "resources", "gone.txt"},
		update:    map[string]string{"app.exe": "v2", "keep.txt": "same", "new.txt": "new"},
		want:      map[string]string{"app.exe": "v2", "keep.txt": "same", "new.txt": "new"},
		wantList:  []string{"app.exe", "keep.txt", "new.txt"},
	}, {
		name:      "preserves untracked user files and uninstaller",
		installed: map[string]string{"app.exe": "v1", "old.txt": "old", "data/": "", "data/notes": "mine", "Uninstall.exe": "u"},
		list:      []string{"app.exe", "old.txt"},
		update:    map[string]string{"app.exe": "v2"},
		want:      map[string]string{"app.exe": "v2", "data": "/", "Uninstall.exe": "u"},
		wantList:  []string{"app.exe"},
	}, {
		name:      "removes nothing without a file list",
		installed: map[string]string{"app.exe": "v1", "old.txt": "old", "data/": ""},
		update:    map[string]string{"app.exe": "v2", "new.txt": "new"},
		want:      map[string]string{"app.exe": "v2", "old.txt": "old", "data": "/", "new.txt": "new"},
		wantList:  []string{"app.exe", "new.txt"},
	}, {
		name:      "case-only rename",
		installed: map[string]string{"app.exe": "v1", "Readme.txt": "old"},
		list:      []string{"app.exe", "Readme.txt"},
		update:    map[string]string{"app.exe": "v2", "readme.txt": "new"},
		want:      map[string]string{"app.exe": "v2", "readme.txt": "new"},
		wantList:  []string{"app.exe", "readme.txt"},
	}, {
		name:      "replaces embedded file list with actual entries",
		installed: map[string]string{"app.exe": "v1", "old.txt": "old"},
		list:      []string{"app.exe", "old.txt"},
		update:    map[string]string{"app.exe": "v2", update.FileList: "app.exe\nother\n"},
		want:      map[string]string{"app.exe": "v2"},
		wantList:  []string{"app.exe"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			target := swapTree(t, tc.installed, tc.list)
			dir := swapTree(t, tc.update, nil)
			if err := swapFiles(dir, target); err != nil {
				t.Fatal(err)
			}
			got, list := swapState(t, target)
			if !maps.Equal(got, tc.want) {
				t.Errorf("after swap app holds %v, want %v", got, tc.want)
			}
			if !slices.Equal(list, tc.wantList) {
				t.Errorf("after swap list = %q, want %q", list, tc.wantList)
			}
			if leftovers, _ := filepath.Glob(filepath.Join(target, ".*.old-*")); len(leftovers) > 0 {
				t.Errorf("left behind: %q", leftovers)
			}
		})
	}
}

func TestSwapFilesRollback(t *testing.T) {
	installed := map[string]string{"app.exe": "v1", "old.txt": "old", "resources/": "", "resources/icon.png": "icon", "z.dll": "v1", "data/": ""}
	list := []string{"app.exe", "old.txt", "resources", "z.dll"}
	target := swapTree(t, installed, list)
	nextSeq := swapSeq.Load() + 1
	blocker := filepath.Join(target, fmt.Sprintf(".z.dll.old-%d-%d", os.Getpid(), nextSeq))
	if err := os.MkdirAll(filepath.Join(blocker, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := swapTree(t, map[string]string{"app.exe": "v2", "new.txt": "new", "z.dll": "v2"}, nil)
	if err := swapFiles(dir, target); err == nil {
		t.Fatal("expected swap to fail")
	}
	if err := os.RemoveAll(blocker); err != nil {
		t.Fatal(err)
	}
	got, gotList := swapState(t, target)
	want := map[string]string{"app.exe": "v1", "old.txt": "old", "resources": "/", "z.dll": "v1", "data": "/"}
	if !maps.Equal(got, want) {
		t.Errorf("after failed swap app holds %v, want %v", got, want)
	}
	if !slices.Equal(gotList, list) {
		t.Errorf("after failed swap list = %q, want %q", gotList, list)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "resources", "icon.png")); string(b) != "icon" {
		t.Errorf("resources/icon.png = %q", b)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(target, ".*.old-*")); len(leftovers) > 0 {
		t.Errorf("left behind: %q", leftovers)
	}
}

func TestSYS06SwapFilesSecondUpdateInSameSessionWithLockedOld(t *testing.T) {
	target := swapTree(t, map[string]string{"app.exe": "v1"}, []string{"app.exe"})

	// First swap uses seq1; simulate Windows keeping the old backup locked on disk
	// by leaving a leftover directory at the first backup name.
	seq1 := swapSeq.Load() + 1
	dir1 := swapTree(t, map[string]string{"app.exe": "v2"}, nil)
	if err := swapFiles(dir1, target); err != nil {
		t.Fatalf("first swapFiles: %v", err)
	}
	lockedOld := filepath.Join(target, fmt.Sprintf(".app.exe.old-%d-%d", os.Getpid(), seq1))
	if err := os.MkdirAll(filepath.Join(lockedOld, "locked"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Second swap in the same process must allocate a fresh sequence suffix and succeed!
	dir2 := swapTree(t, map[string]string{"app.exe": "v3"}, nil)
	if err := swapFiles(dir2, target); err != nil {
		t.Fatalf("second swapFiles failed despite unique suffix: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(target, "app.exe"))
	if err != nil || string(got) != "v3" {
		t.Fatalf("app.exe = %q err=%v, want v3", string(got), err)
	}
	// Verify isUpdateLeftover recognizes both .old-<pid> and .old-<pid>-<seq> while protecting own PID.
	own := os.Getpid()
	other := own + 1
	if isUpdateLeftover(fmt.Sprintf(".app.exe.old-%d", own), own) {
		t.Fatal("isUpdateLeftover must not delete own PID legacy backup")
	}
	if isUpdateLeftover(fmt.Sprintf(".app.exe.old-%d-2", own), own) {
		t.Fatal("isUpdateLeftover must not delete own PID sequenced backup")
	}
	if !isUpdateLeftover(fmt.Sprintf(".app.exe.old-%d", other), own) {
		t.Fatal("isUpdateLeftover must match other PID legacy backup")
	}
	if !isUpdateLeftover(fmt.Sprintf(".app.exe.old-%d-42", other), own) {
		t.Fatal("isUpdateLeftover must match other PID sequenced backup")
	}
	if isUpdateLeftover(".app.exe.old-abc-1", own) || isUpdateLeftover(".app.exe.old-1-bad", own) {
		t.Fatal("isUpdateLeftover matched malformed suffix")
	}
}

func TestSwapFilesKeepsRunningExecutable(t *testing.T) {
	target := swapTree(t, map[string]string{"Old Name.exe": "v1", "old.txt": "old"}, []string{"Old Name.exe", "old.txt"})
	old := startExe
	startExe = filepath.Join(target, "Old Name.exe")
	t.Cleanup(func() { startExe = old })
	dir := swapTree(t, map[string]string{"New Name.exe": "v2"}, nil)
	if err := swapFiles(dir, target); err != nil {
		t.Fatal(err)
	}
	got, list := swapState(t, target)
	if want := map[string]string{"Old Name.exe": "v1", "New Name.exe": "v2"}; !maps.Equal(got, want) {
		t.Errorf("after swap app holds %v, want %v", got, want)
	}
	if want := []string{"New Name.exe"}; !slices.Equal(list, want) {
		t.Errorf("after swap list = %q, want %q", list, want)
	}
}
