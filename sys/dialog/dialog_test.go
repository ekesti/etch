package dialog

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
)

// TestDialogFiltersByType passes a filter's MIME types, wildcards too, to
// the system's picker with its extensions.
func TestDialogFiltersByType(t *testing.T) {
	var got []driver.FileFilter
	host.OnMain(func() {
		fb.OnOpenDialog = func(o *driver.OpenDialogOptions) []string {
			got = o.Filters
			return nil
		}
	})
	defer host.OnMain(func() { fb.OnOpenDialog = nil })
	_, _ = Open(OpenOptions{Filters: []FileFilter{
		{Name: "Images", MIMETypes: []string{"image/*"}},
		{Name: "Documents", Extensions: []string{"md"}, MIMETypes: []string{"application/pdf"}},
	}})
	if len(got) != 2 || got[0].Name != "Images" || !slices.Equal(got[0].MIMETypes, []string{"image/*"}) ||
		!slices.Equal(got[1].Extensions, []string{"md"}) || !slices.Equal(got[1].MIMETypes, []string{"application/pdf"}) {
		t.Errorf("the picker gets %+v", got)
	}
}

// TestDialogSaveCopy copies a file to the path the save dialog chooses,
// suggests the given name, and reports cancellations and I/O errors.
func TestDialogSaveCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "export.txt")
	want := []byte("exported bytes")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatal(err)
	}

	var defaultPath string
	var chosen string
	host.OnMain(func() {
		fb.OnSaveDialog = func(o *driver.SaveDialogOptions) string {
			defaultPath = o.DefaultPath
			return chosen
		}
	})
	t.Cleanup(func() { host.OnMain(func() { fb.OnSaveDialog = nil }) })

	dst := filepath.Join(dir, "copy.txt")
	host.OnMain(func() { chosen = dst })
	got, err := SaveCopy(src, "suggested.txt")
	if err != nil {
		t.Fatalf("SaveCopy: %v", err)
	}
	if got != dst {
		t.Errorf("SaveCopy returned %q, want %q", got, dst)
	}
	if defaultPath != "suggested.txt" {
		t.Errorf("save dialog default path = %q, want %q", defaultPath, "suggested.txt")
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read copy: %v", err)
	}
	if string(data) != string(want) {
		t.Errorf("copy holds %q, want %q", data, want)
	}

	// Canceling the dialog returns empty without reading the source.
	host.OnMain(func() { chosen = "" })
	got, err = SaveCopy(filepath.Join(dir, "missing.txt"), "report.txt")
	if err != nil || got != "" {
		t.Errorf("canceled SaveCopy = (%q, %v), want (\"\", nil)", got, err)
	}

	// A missing source fails and leaves no destination file behind.
	missingDst := filepath.Join(dir, "never.txt")
	host.OnMain(func() { chosen = missingDst })
	if got, err := SaveCopy(filepath.Join(dir, "missing.txt"), "report.txt"); err == nil || got != "" {
		t.Errorf("SaveCopy of missing source = (%q, %v), want error", got, err)
	}
	if _, err := os.Stat(missingDst); !os.IsNotExist(err) {
		t.Errorf("destination %q should not exist after source error", missingDst)
	}

	// An unwritable destination returns an error.
	badDst := filepath.Join(dir, "no-such-dir", "copy.txt")
	host.OnMain(func() { chosen = badDst })
	if got, err := SaveCopy(src, "report.txt"); err == nil || got != "" {
		t.Errorf("SaveCopy to missing directory = (%q, %v), want error", got, err)
	}

	// SYS-19: Read-only source produces a writable copy.
	roSrc := filepath.Join(dir, "readonly.txt")
	if err := os.WriteFile(roSrc, []byte("ro-data"), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roSrc, 0o644) })
	roDst := filepath.Join(dir, "ro-copy.txt")
	host.OnMain(func() { chosen = roDst })
	if got, err := SaveCopy(roSrc, "ro-copy.txt"); err != nil || got != roDst {
		t.Fatalf("SaveCopy(read-only) = (%q, %v), want (%q, nil)", got, err, roDst)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(roDst)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			t.Errorf("SaveCopy of read-only source left copy non-writable: mode %o", info.Mode().Perm())
		}
	}

	// SYS-19: Mid-copy failure preserves existing destination intact (atomic swap).
	existing := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(existing, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeCopyAtomic(existing, failingReader{first: []byte("partial")}, 0o644); err == nil {
		t.Fatal("writeCopyAtomic with failingReader succeeded, want error")
	}
	if got, err := os.ReadFile(existing); err != nil || string(got) != "precious" {
		t.Fatalf("existing destination corrupted after failed atomic copy: %q (%v)", got, err)
	}
}

type failingReader struct {
	first []byte
	done  bool
}

func (r failingReader) Read(p []byte) (int, error) {
	if !r.done && len(r.first) > 0 {
		n := copy(p, r.first)
		return n, errors.New("simulated read error")
	}
	return 0, io.ErrUnexpectedEOF
}

// TestDialogMessageCancel infers the cancel button from "Cancel" or "No"
// when unset, keeps explicit choices including -1, and maps out-of-range
// dismissals back to it.
func TestDialogMessageCancel(t *testing.T) {
	var seen driver.MessageBoxOptions
	var reply int
	host.OnMain(func() {
		fb.OnMessageBox = func(o *driver.MessageBoxOptions) driver.MessageBoxResult {
			seen = *o
			return driver.MessageBoxResult{Response: reply}
		}
	})
	t.Cleanup(func() { host.OnMain(func() { fb.OnMessageBox = nil }) })

	for _, tc := range []struct {
		name         string
		opts         MessageOptions
		reply        int
		wantCancelID int
		wantButton   int
	}{
		{
			name:         "infers Cancel",
			opts:         MessageOptions{Buttons: []string{"Save", "Discard", "Cancel"}},
			reply:        99,
			wantCancelID: 2,
			wantButton:   2,
		},
		{
			name:         "infers No case-insensitively",
			opts:         MessageOptions{Buttons: []string{"Yes", "no"}},
			reply:        -1,
			wantCancelID: 1,
			wantButton:   1,
		},
		{
			name:         "falls back to first button when none match",
			opts:         MessageOptions{Buttons: []string{"Delete", "Keep"}},
			reply:        -1,
			wantCancelID: 0,
			wantButton:   0,
		},
		{
			name:         "preserves explicit -1",
			opts:         MessageOptions{Buttons: []string{"Save", "Cancel"}, CancelButton: -1},
			reply:        -1,
			wantCancelID: -1,
			wantButton:   -1,
		},
		{
			name:         "preserves explicit index",
			opts:         MessageOptions{Buttons: []string{"Save", "Later", "Cancel"}, CancelButton: 1},
			reply:        5,
			wantCancelID: 1,
			wantButton:   1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host.OnMain(func() { reply = tc.reply })
			res, err := Message(tc.opts)
			if err != nil {
				t.Fatalf("dialog.Message: %v", err)
			}
			if seen.CancelID != tc.wantCancelID {
				t.Errorf("CancelID = %d, want %d", seen.CancelID, tc.wantCancelID)
			}
			if res.Button != tc.wantButton {
				t.Errorf("Button = %d, want %d", res.Button, tc.wantButton)
			}
		})
	}
}

func TestDialogOpenAndMessage(t *testing.T) {
	w, _ := testWindow(t, etch.WindowOptions{Hidden: true})
	host.OnMain(func() {
		fb.OpenResult = []string{"/a.txt"}
		fb.MessageResult = driver.MessageBoxResult{Response: 1, CheckboxChecked: true}
	})
	t.Cleanup(func() {
		host.OnMain(func() {
			fb.OpenResult = nil
			fb.MessageResult = driver.MessageBoxResult{}
		})
	})

	paths, err := Open(OpenOptions{Parent: w})
	if err != nil || !slices.Equal(paths, []string{"/a.txt"}) {
		t.Errorf("dialog.Open = %v, %v", paths, err)
	}
	res, err := Message(MessageOptions{Parent: w, Buttons: []string{"OK", "Cancel"}})
	if err != nil || res.Button != 1 || !res.CheckboxChecked {
		t.Errorf("dialog.Message = %+v, %v", res, err)
	}
}

func TestDialogLocalizedDefaultsAndError(t *testing.T) {
	origLocale := host.LocaleCurrent
	host.LocaleCurrent = func() string { return "ja" }
	t.Cleanup(func() { host.LocaleCurrent = origLocale })

	var seen []driver.MessageBoxOptions
	host.OnMain(func() {
		fb.OnMessageBox = func(o *driver.MessageBoxOptions) driver.MessageBoxResult {
			seen = append(seen, *o)
			return driver.MessageBoxResult{Response: 0}
		}
	})
	t.Cleanup(func() { host.OnMain(func() { fb.OnMessageBox = nil }) })

	Error("Oops", "Something went wrong")
	if len(seen) != 1 || seen[0].Type != string(MessageError) || seen[0].Message != "Oops" || seen[0].Detail != "Something went wrong" {
		t.Fatalf("Error dialog opts = %+v", seen)
	}
	if !slices.Equal(seen[0].Buttons, []string{"OK"}) {
		t.Errorf("localized default button = %v", seen[0].Buttons)
	}

	_, err := Message(MessageOptions{Buttons: []string{"保存", "キャンセル"}})
	if err != nil {
		t.Fatal(err)
	}
	if seen[1].CancelID != 1 {
		t.Errorf("CancelID for localized Cancel = %d, want 1", seen[1].CancelID)
	}

	_, err = Message(MessageOptions{Buttons: []string{"Abort", "Cancel"}, CancelButton: 0, HasCancelButton: true})
	if err != nil {
		t.Fatal(err)
	}
	if seen[2].CancelID != 0 {
		t.Errorf("CancelID with HasCancelButton=true = %d, want 0", seen[2].CancelID)
	}
}

// TestDialogFromMainThread verifies that Open, Save, and Message complete
// without deadlocking when invoked directly on the main thread.
func TestDialogFromMainThread(t *testing.T) {
	host.OnMain(func() {
		fb.OpenResult = []string{"/main-open.txt"}
		fb.SaveResult = "/main-save.txt"
		fb.MessageResult = driver.MessageBoxResult{Response: 1, CheckboxChecked: true}
	})
	t.Cleanup(func() {
		host.OnMain(func() {
			fb.OpenResult = nil
			fb.SaveResult = ""
			fb.MessageResult = driver.MessageBoxResult{}
		})
	})

	var (
		paths  []string
		saved  string
		msgRes MessageResult
		err1   error
		err2   error
		err3   error
	)
	host.OnMain(func() {
		paths, err1 = Open(OpenOptions{Title: "Main Open"})
		saved, err2 = Save(SaveOptions{Title: "Main Save"})
		msgRes, err3 = Message(MessageOptions{Message: "Main Msg", Buttons: []string{"OK", "Cancel"}})
	})
	if err1 != nil || !slices.Equal(paths, []string{"/main-open.txt"}) {
		t.Errorf("main-thread Open = (%v, %v), want ([/main-open.txt], nil)", paths, err1)
	}
	if err2 != nil || saved != "/main-save.txt" {
		t.Errorf("main-thread Save = (%q, %v), want (\"/main-save.txt\", nil)", saved, err2)
	}
	if err3 != nil || msgRes.Button != 1 || !msgRes.CheckboxChecked {
		t.Errorf("main-thread Message = (%+v, %v), want ({Button:1 CheckboxChecked:true}, nil)", msgRes, err3)
	}
}
