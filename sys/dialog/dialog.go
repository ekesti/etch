// Package dialog displays native file open, file save, and message dialogs.
// Its functions block until the dialog is dismissed and are safe to call from
// any goroutine. When called on the main thread, Etch pumps native events
// while waiting for the dialog to close; call from a background goroutine if
// re-entrant event delivery is undesirable.
package dialog

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"ekesti.dev/etch"
	"ekesti.dev/etch/internal/os/appfile"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/os/l10n"
)

// FileFilter limits the files a file dialog shows, e.g.
// {Name: "Images", Extensions: []string{"png", "jpg"}}, or by type, as
// HTML's accept: {Name: "Images", MIMETypes: []string{"image/*"}} takes
// every picture the system knows.
type FileFilter struct {
	Name string
	// Extensions are file name extensions, with or without the dot, or
	// "*" for every file.
	Extensions []string
	// MIMETypes are media types, as "image/png", or all of one kind, as
	// "image/*", which the system's picker takes as its own: types
	// (UTType) on macOS 11 and later, which knows image/*, audio/*,
	// video/*, text/* and font/* (earlier versions only those kinds), GTK's
	// MIME patterns, and on Windows the extensions the registry gives the
	// type, or of the kind (its PerceivedType too). The filter takes the
	// files of its extensions and of its types.
	MIMETypes []string
}

// OpenOptions configures Open.
type OpenOptions struct {
	// Parent attaches the dialog to a window (a sheet on macOS).
	Parent      *etch.Window
	Title       string
	DefaultPath string
	// ButtonLabel replaces the label of the confirm button.
	ButtonLabel string
	// Message is shown above the file list (macOS).
	Message string
	Filters []FileFilter
	// Directory selects directories instead of files. On Windows,
	// choosing a library, such as Documents, selects the folder it saves
	// to.
	Directory bool
	// Multiple allows selecting several entries.
	Multiple        bool
	ShowHiddenFiles bool
	// CreateDirectories shows a "New Folder" button (macOS).
	CreateDirectories bool
	// TreatPackagesAsDirectories lets the user browse into packages such as
	// .app bundles (macOS).
	TreatPackagesAsDirectories bool
}

// SaveOptions configures Save.
type SaveOptions struct {
	Parent      *etch.Window
	Title       string
	DefaultPath string
	ButtonLabel string
	Message     string
	// NameFieldLabel replaces the label in front of the file name field
	// (macOS).
	NameFieldLabel             string
	Filters                    []FileFilter
	ShowHiddenFiles            bool
	CreateDirectories          bool
	TreatPackagesAsDirectories bool
}

// MessageKind selects the icon of a message dialog.
type MessageKind string

// Message dialog kinds.
const (
	MessageNone     MessageKind = "none"
	MessageInfo     MessageKind = "info"
	MessageWarning  MessageKind = "warning"
	MessageError    MessageKind = "error"
	MessageQuestion MessageKind = "question"
)

// MessageOptions configures Message.
type MessageOptions struct {
	Parent  *etch.Window
	Type    MessageKind
	Title   string
	Message string
	// Detail is shown below Message in a smaller font.
	Detail string
	// Buttons defaults to a single "OK" button.
	Buttons []string
	// DefaultButton is the index of the button activated with Enter, or -1
	// for none (macOS only). Windows uses the first button for -1;
	// GTK gives Enter to the focused control.
	DefaultButton int
	// CancelButton is the index of the button activated with Escape (and
	// Cmd+. on macOS), also when it is the default button. When zero and
	// HasCancelButton is false, the first button labeled "Cancel" or "No"
	// is used, else the first button, even a destructive one. Set
	// HasCancelButton to true to explicitly select button 0 as Cancel.
	// -1 is none: Escape then does nothing on macOS, and dismissing the
	// dialog reports Button -1 on Linux, in Windows task dialogs and in
	// browsers' confirm dialogs.
	CancelButton    int
	HasCancelButton bool
	// DestructiveButtons are the indexes of buttons whose actions delete
	// data or can't be undone. macOS 11 and later and Linux set them apart;
	// macOS may keep Enter from activating them, even as the default.
	DestructiveButtons []int
	CheckboxLabel      string
	CheckboxChecked    bool
}

// MessageResult is the outcome of Message.
type MessageResult struct {
	// Button is the index of the clicked button.
	Button int
	// CheckboxChecked is the final state of the checkbox.
	CheckboxChecked bool
}

func dialogMessages() l10n.Messages {
	loc := ""
	if host.LocaleCurrent != nil {
		loc = host.LocaleCurrent()
	}
	return l10n.In(loc)
}

func toFilters(fs []FileFilter) []driver.FileFilter {
	out := make([]driver.FileFilter, len(fs))
	for i, f := range fs {
		out[i] = driver.FileFilter(f)
	}
	return out
}

// dispatchOnMain runs fn directly when already on the main thread (avoiding a
// re-entrant PostMain round-trip and potential stall on synchronous/mock
// backends), otherwise posts it to the main loop.
func dispatchOnMain(fn func()) bool {
	if host.IsMainThread != nil && host.IsMainThread() {
		if host.Stopped != nil && host.Stopped() {
			return false
		}
		fn()
		return true
	}
	return host.PostMain(fn)
}

// Open shows a dialog to pick files or directories and returns the chosen
// paths, or nil when canceled.
func Open(opts OpenOptions) ([]string, error) {
	host.NeedsApp("dialog.Open")
	type result struct {
		paths []string
		err   error
	}
	ch := make(chan result, 1)
	popts := &driver.OpenDialogOptions{
		Title:                      opts.Title,
		DefaultPath:                opts.DefaultPath,
		ButtonLabel:                opts.ButtonLabel,
		Message:                    opts.Message,
		Filters:                    toFilters(opts.Filters),
		OpenFiles:                  !opts.Directory,
		OpenDirectories:            opts.Directory,
		Multiple:                   opts.Multiple,
		ShowHiddenFiles:            opts.ShowHiddenFiles,
		CreateDirectories:          opts.CreateDirectories,
		TreatPackagesAsDirectories: opts.TreatPackagesAsDirectories,
	}
	if !dispatchOnMain(func() {
		host.Backend().Dialogs().ShowOpenDialog(host.WindowNative(opts.Parent), popts, func(paths []string, err error) {
			host.Deliver(ch, result{paths, err})
		})
	}) {
		return nil, host.ErrLoopStopped
	}
	r, ok := host.AwaitOK(ch)
	if !ok {
		return nil, host.ErrLoopStopped
	}
	return r.paths, r.err
}

// SaveCopyOptions optionally configures SaveCopy.
type SaveCopyOptions struct {
	Parent *etch.Window
	Title  string
}

// SaveCopy saves a copy of the file at path under a user-chosen destination
// suggested as name, returning the destination path or "" when canceled.
func SaveCopy(path, name string, opts ...SaveCopyOptions) (string, error) {
	host.NeedsApp("dialog.SaveCopy")
	saveOpts := SaveOptions{DefaultPath: name}
	for _, o := range opts {
		if o.Parent != nil {
			saveOpts.Parent = o.Parent
		}
		if o.Title != "" {
			saveOpts.Title = o.Title
		}
	}
	to, err := Save(saveOpts)
	if err != nil || to == "" {
		return "", err
	}
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", err
	}
	if dstInfo, err := os.Stat(to); err == nil && os.SameFile(info, dstInfo) {
		return to, nil
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	mode |= 0o200 // exported copies must remain writable even when src is read-only
	if err := writeCopyAtomic(to, src, mode); err != nil {
		return "", err
	}
	return to, nil
}

// writeCopyAtomic writes src to a temporary sibling file and atomically
// replaces to so a mid-copy failure never truncates an existing destination.
// If creating the sibling temp file is denied by a sandbox/document portal,
// it falls back to direct writing on fs.ErrPermission only.
func writeCopyAtomic(to string, src io.Reader, mode fs.FileMode) error {
	dir, base := filepath.Split(to)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, "."+base+".*.tmp")
	if err != nil {
		if !errors.Is(err, fs.ErrPermission) {
			return err
		}
		dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			_ = dst.Close()
			return err
		}
		if err := dst.Close(); err != nil {
			return err
		}
		_ = os.Chmod(to, mode)
		return nil
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return err
	}
	chmodErr := tmp.Chmod(mode)
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if chmodErr != nil {
		_ = os.Chmod(tmpName, mode)
	}
	if err := appfile.Replace(tmpName, to); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Save shows a dialog to choose where to save a file and returns the path,
// or "" when canceled.
func Save(opts SaveOptions) (string, error) {
	host.NeedsApp("dialog.Save")
	type result struct {
		path string
		err  error
	}
	ch := make(chan result, 1)
	popts := &driver.SaveDialogOptions{
		Title:                      opts.Title,
		DefaultPath:                opts.DefaultPath,
		ButtonLabel:                opts.ButtonLabel,
		Message:                    opts.Message,
		NameFieldLabel:             opts.NameFieldLabel,
		Filters:                    toFilters(opts.Filters),
		ShowHiddenFiles:            opts.ShowHiddenFiles,
		CreateDirectories:          opts.CreateDirectories,
		TreatPackagesAsDirectories: opts.TreatPackagesAsDirectories,
	}
	if !dispatchOnMain(func() {
		host.Backend().Dialogs().ShowSaveDialog(host.WindowNative(opts.Parent), popts, func(path string, err error) {
			host.Deliver(ch, result{path, err})
		})
	}) {
		return "", host.ErrLoopStopped
	}
	r, ok := host.AwaitOK(ch)
	if !ok {
		return "", host.ErrLoopStopped
	}
	return r.path, r.err
}

// Message shows a message dialog and reports which button was clicked.
func Message(opts MessageOptions) (MessageResult, error) {
	host.NeedsApp("dialog.Message")
	type result struct {
		res MessageResult
		err error
	}
	msgs := dialogMessages()
	buttons := opts.Buttons
	if len(buttons) == 0 {
		buttons = []string{msgs.Ok()}
	}
	cancel := opts.CancelButton
	if cancel == 0 && !opts.HasCancelButton {
		for i, b := range buttons {
			if l := strings.ToLower(b); l == "cancel" || l == "no" || b == msgs.Cancel() {
				cancel = i
				break
			}
		}
	}
	popts := &driver.MessageBoxOptions{
		Type:            string(opts.Type),
		Title:           opts.Title,
		Message:         opts.Message,
		Detail:          opts.Detail,
		Buttons:         buttons,
		DefaultID:       opts.DefaultButton,
		CancelID:        cancel,
		DestructiveIDs:  opts.DestructiveButtons,
		CheckboxLabel:   opts.CheckboxLabel,
		CheckboxChecked: opts.CheckboxChecked,
	}
	ch := make(chan result, 1)
	if !dispatchOnMain(func() {
		host.Backend().Dialogs().ShowMessageBox(host.WindowNative(opts.Parent), popts, func(r driver.MessageBoxResult, err error) {
			button := r.Response
			if button < 0 || button >= len(buttons) {
				button = cancel // dismissed without a button, e.g. when quitting
			}
			host.Deliver(ch, result{MessageResult{Button: button, CheckboxChecked: r.CheckboxChecked}, err})
		})
	}) {
		return MessageResult{}, host.ErrLoopStopped
	}
	r, ok := host.AwaitOK(ch)
	if !ok {
		return MessageResult{}, host.ErrLoopStopped
	}
	return r.res, r.err
}

// ErrorOptions optionally configures Error.
type ErrorOptions struct {
	Parent *etch.Window
}

// Error shows a modal error dialog.
func Error(title, content string, opts ...ErrorOptions) {
	host.NeedsApp("dialog.Error")
	msgOpts := MessageOptions{Type: MessageError, Message: title, Detail: content}
	for _, o := range opts {
		if o.Parent != nil {
			msgOpts.Parent = o.Parent
		}
	}
	_, _ = Message(msgOpts)
}
