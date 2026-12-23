package transfer

import (
	"runtime"
	"slices"
	"testing"
)

// TestSYS21FilesUppercaseLocalhostAndPOSIXColonPath verifies SYS-21:
// file://LOCALHOST/... is accepted case-insensitively, remote hosts are still
// rejected, and POSIX paths containing a colon in position 2 (e.g. /a:b/doc.txt)
// are not corrupted by Windows drive-letter stripping on Unix.
func TestSYS21FilesUppercaseLocalhostAndPOSIXColonPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		d := New(NewItem(Bytes(FileList, []byte("file://LOCALHOST/C:/temp/doc.txt\nfile://remote.host/C:/evil.txt\n"))))
		got, err := d.Files()
		if err != nil {
			t.Fatalf("Files: %v", err)
		}
		want := []string{`C:\temp\doc.txt`}
		if !slices.Equal(got, want) {
			t.Fatalf("Files() = %q, want %q", got, want)
		}
		return
	}

	d := New(NewItem(Bytes(FileList, []byte("file://LOCALHOST/tmp/doc.txt\nfile:///a:b/doc.txt\nfile://remote.host/tmp/evil.txt\n"))))
	got, err := d.Files()
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	want := []string{"/tmp/doc.txt", "/a:b/doc.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("Files() = %q, want %q", got, want)
	}
}
