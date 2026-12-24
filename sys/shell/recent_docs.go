package shell

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"ekesti.dev/etch/internal/os/appfile"
	"ekesti.dev/etch/internal/os/host"
)

var recentDocs struct {
	sync.Mutex
	ioMu   sync.Mutex
	loaded bool
	paths  []string
}

const maxRecentDocuments = 10

func recentFile() (string, error) {
	if host.AppPath != nil {
		dir, err := host.AppPath(host.PathUserData)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "recent-documents.json"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	name := "etch"
	if host.AppName != nil {
		if n := host.AppName(); n != "" {
			name = n
		}
	}
	return filepath.Join(dir, name, "recent-documents.json"), nil
}

func loadRecentLocked() error {
	if recentDocs.loaded {
		return nil
	}
	f, err := recentFile()
	if err != nil {
		return err
	}
	data, err := appfile.Read(f)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("etch: documents: cannot read %s: %w", f, err)
	}
	recentDocs.loaded = true
	if err == nil {
		_ = json.Unmarshal(data, &recentDocs.paths)
	}
	return nil
}

// AddRecentDocument records path as a recently opened document.
func AddRecentDocument(path string) error {
	host.NeedsApp("AddRecentDocument")
	if path == "" {
		return errors.New("etch: AddRecentDocument needs a path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	return addRecentDocument(abs)
}

func addRecentDocument(path string) error {
	recentDocs.Lock()
	err := loadRecentLocked()
	var paths []string
	if err == nil {
		paths = slices.DeleteFunc(slices.Clone(recentDocs.paths), func(p string) bool { return p == path })
		paths = slices.Insert(paths, 0, path)
		if len(paths) > maxRecentDocuments {
			paths = paths[:maxRecentDocuments]
		}
		recentDocs.paths = paths
	}
	recentDocs.Unlock()
	if err == nil {
		err = writeRecentPaths()
	}
	return errors.Join(err, host.OnMainValue(func() error { return host.Backend().App().AddRecentDocument(path) }))
}

// ClearRecentDocuments clears RecentDocuments, Open Recent menus, and system recent entries.
func ClearRecentDocuments() error {
	host.NeedsApp("ClearRecentDocuments")
	recentDocs.Lock()
	recentDocs.loaded = true
	recentDocs.paths = nil
	recentDocs.Unlock()
	err := writeRecentPaths()
	return errors.Join(err, host.OnMainValue(func() error { return host.Backend().App().ClearRecentDocuments() }))
}

// RecentDocuments returns recently opened documents (up to 10, newest first).
func RecentDocuments() []string {
	recentDocs.Lock()
	_ = loadRecentLocked()
	paths := slices.Clone(recentDocs.paths)
	recentDocs.Unlock()
	return slices.DeleteFunc(paths, func(p string) bool {
		_, err := os.Stat(p)
		return errors.Is(err, os.ErrNotExist)
	})
}

func writeRecentPaths() error {
	f, err := recentFile()
	if err == nil {
		// Always acquire ioMu before snapshotting recentDocs.paths under Mutex
		// so concurrent AddRecentDocument/ClearRecentDocuments writes serialize
		// in final-state order and never resurrect cleared or older lists.
		recentDocs.ioMu.Lock()
		recentDocs.Lock()
		snap := slices.Clone(recentDocs.paths)
		recentDocs.Unlock()
		if err = os.MkdirAll(filepath.Dir(f), 0o755); err == nil {
			err = appfile.Write(f, func(w io.Writer) error { return json.MarshalWrite(w, snap) })
		}
		recentDocs.ioMu.Unlock()
	}
	if host.RefreshMenus != nil {
		host.PostMain(host.RefreshMenus)
	}
	return err
}

func recentMenuEntries() []host.MenuEntry {
	var entries []host.MenuEntry
	for _, p := range RecentDocuments() {
		entries = append(entries, host.MenuEntry{
			Label:   filepath.Base(p),
			ToolTip: p,
			Click: func() {
				if host.FireOpenFile != nil {
					host.FireOpenFile(p)
				}
			},
		})
	}
	if len(entries) > 0 {
		entries = append(entries, host.MenuEntry{Label: "-"})
	}
	clearLabel := "Clear Menu"
	if host.ClearRecentLabel != nil {
		clearLabel = host.ClearRecentLabel()
	}
	return append(entries, host.MenuEntry{
		Label:    clearLabel,
		Disabled: len(entries) == 0,
		Click: func() {
			go func() {
				if err := ClearRecentDocuments(); err != nil {
					log.Error("could not clear recent documents", "error", err)
				}
			}()
		},
	})
}
