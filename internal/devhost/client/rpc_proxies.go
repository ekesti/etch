package client

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"time"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/os/driver"
)

var (
	_ driver.SpellingProvider  = (*Backend)(nil)
	_ driver.DefinitionSurface = (*remoteWindow)(nil)
)

type asyncRPCWaiter struct {
	onMain bool
	fn     func(proto.HostRPCReply, error)
}

func (b *Backend) failPendingRPCs() {
	b.rpcMu.Lock()
	for id, ch := range b.rpcWait {
		delete(b.rpcWait, id)
		close(ch)
	}
	var async []asyncRPCWaiter
	for id, w := range b.rpcAsync {
		delete(b.rpcAsync, id)
		async = append(async, w)
	}
	b.rpcMu.Unlock()
	for _, w := range async {
		if w.fn == nil {
			continue
		}
		if w.onMain && b.h != nil && !b.IsMainThread() {
			fn := w.fn
			if b.h.Post(func() { fn(proto.HostRPCReply{}, errClosed) }) {
				continue
			}
		}
		w.fn(proto.HostRPCReply{}, errClosed)
	}
}

func (b *Backend) deliverHostRPCReply(payload []byte) bool {
	rep, err := proto.DecodeJSON[proto.HostRPCReply](payload)
	if err != nil {
		return true
	}
	b.rpcMu.Lock()
	ch := b.rpcWait[rep.ReqID]
	delete(b.rpcWait, rep.ReqID)
	w, hasAsync := b.rpcAsync[rep.ReqID]
	if hasAsync && !w.onMain {
		delete(b.rpcAsync, rep.ReqID)
	}
	b.rpcMu.Unlock()
	if ch != nil {
		ch <- rep
		return true
	}
	if !hasAsync {
		return true
	}
	if !w.onMain {
		if w.fn != nil {
			go w.fn(rep, nil)
		}
		return true
	}
	cp := append([]byte(nil), payload...)
	return b.pushIncoming(incomingMsg{kind: proto.MsgHostRPCReply, payload: cp})
}

func (b *Backend) dispatchAsyncHostRPCReply(payload []byte) {
	rep, err := proto.DecodeJSON[proto.HostRPCReply](payload)
	if err != nil {
		return
	}
	b.rpcMu.Lock()
	w := b.rpcAsync[rep.ReqID]
	delete(b.rpcAsync, rep.ReqID)
	b.rpcMu.Unlock()
	if w.fn != nil {
		w.fn(rep, nil)
	}
}

func (b *Backend) callRPC(req proto.HostRPCReq) (proto.HostRPCReply, error) {
	if b == nil || b.closed.Load() {
		return proto.HostRPCReply{}, errClosed
	}
	ch := make(chan proto.HostRPCReply, 1)
	b.rpcMu.Lock()
	if b.rpcWait == nil {
		b.rpcWait = make(map[uint64]chan proto.HostRPCReply)
	}
	b.nextRPCReq++
	req.ReqID = b.nextRPCReq
	b.rpcWait[req.ReqID] = ch
	b.rpcMu.Unlock()
	drop := func() {
		b.rpcMu.Lock()
		delete(b.rpcWait, req.ReqID)
		b.rpcMu.Unlock()
	}
	if err := b.writeJSON(proto.MsgHostRPCReq, req); err != nil {
		drop()
		return proto.HostRPCReply{}, err
	}
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	select {
	case rep, ok := <-ch:
		if !ok {
			return proto.HostRPCReply{}, errClosed
		}
		return rep, nil
	case <-b.quitCh:
		drop()
		return proto.HostRPCReply{}, errClosed
	case <-t.C:
		drop()
		return proto.HostRPCReply{}, errors.New("devhost/client: host RPC timed out")
	}
}

func (b *Backend) callRPCAsync(req proto.HostRPCReq, onMain bool, fn func(proto.HostRPCReply, error)) {
	if fn == nil {
		return
	}
	if b == nil || b.closed.Load() {
		fn(proto.HostRPCReply{}, errClosed)
		return
	}
	b.rpcMu.Lock()
	if b.rpcAsync == nil {
		b.rpcAsync = make(map[uint64]asyncRPCWaiter)
	}
	b.nextRPCReq++
	req.ReqID = b.nextRPCReq
	b.rpcAsync[req.ReqID] = asyncRPCWaiter{onMain: onMain, fn: fn}
	b.rpcMu.Unlock()
	if err := b.writeJSON(proto.MsgHostRPCReq, req); err != nil {
		b.rpcMu.Lock()
		delete(b.rpcAsync, req.ReqID)
		b.rpcMu.Unlock()
		fn(proto.HostRPCReply{}, err)
	}
}

func rpcErrFrom(rep proto.HostRPCReply, err error) error {
	if err != nil {
		return err
	}
	if rep.Unsupported {
		if rep.Err != "" && rep.Err != driver.ErrUnsupported.Error() {
			return driver.Unsupported(rep.Err)
		}
		return driver.ErrUnsupported
	}
	if rep.Err != "" {
		return errors.New(rep.Err)
	}
	return nil
}

func mustRawJSON(v any) jsontext.Value { b, _ := json.Marshal(v); return jsontext.Value(b) }
func winIDOf(w driver.Window) uint32 {
	if rw, ok := w.(*remoteWindow); ok && rw != nil {
		return rw.id
	}
	return 0
}

func (b *Backend) rpcVoid(op string, r proto.HostRPCReq) { r.Op = op; _, _ = b.callRPC(r) }
func (b *Backend) rpcErr(op string, r proto.HostRPCReq) error {
	r.Op = op
	rep, err := b.callRPC(r)
	return rpcErrFrom(rep, err)
}
func (b *Backend) rpcBool(op string, r proto.HostRPCReq) bool {
	r.Op = op
	rep, _ := b.callRPC(r)
	return rep.Bool
}
func (b *Backend) rpcStr(op string, r proto.HostRPCReq) string {
	r.Op = op
	rep, _ := b.callRPC(r)
	return rep.Text
}
func (b *Backend) rpcInt(op string, r proto.HostRPCReq) int {
	r.Op = op
	rep, _ := b.callRPC(r)
	return rep.Int
}
func (b *Backend) rpcStrs(op string, r proto.HostRPCReq) []string {
	r.Op = op
	rep, _ := b.callRPC(r)
	return rep.Strings
}

func (b *Backend) Dialogs() driver.Dialogs   { return remoteDialogs{b} }
func (b *Backend) Shell() driver.Shell       { return remoteShell{b} }
func (b *Backend) App() driver.AppController { return remoteApp{b} }
func (b *Backend) Spelling() driver.Spelling {
	if !b.snapshotAck().Spelling {
		return nil
	}
	return remoteSpelling{b}
}

func (w *remoteWindow) ShowDefinition(text string, x, y float64, font driver.DefinitionFont) bool {
	if w == nil || w.b == nil || text == "" {
		return false
	}
	return w.b.rpcBool("def.show", proto.HostRPCReq{WinID: w.id, Text: text, X: x, Y: y, Arg: mustRawJSON(font)})
}

type remoteDialogs struct{ b *Backend }

func (d remoteDialogs) ShowOpenDialog(p driver.Window, opts *driver.OpenDialogOptions, cb func([]string, error)) {
	d.b.callRPCAsync(proto.HostRPCReq{Op: "dialog.open", WinID: winIDOf(p), Arg: mustRawJSON(opts)}, true, func(rep proto.HostRPCReply, err error) {
		cb(rep.Strings, rpcErrFrom(rep, err))
	})
}
func (d remoteDialogs) ShowSaveDialog(p driver.Window, opts *driver.SaveDialogOptions, cb func(string, error)) {
	d.b.callRPCAsync(proto.HostRPCReq{Op: "dialog.save", WinID: winIDOf(p), Arg: mustRawJSON(opts)}, true, func(rep proto.HostRPCReply, err error) {
		cb(rep.Text, rpcErrFrom(rep, err))
	})
}
func (d remoteDialogs) ShowMessageBox(p driver.Window, opts *driver.MessageBoxOptions, cb func(driver.MessageBoxResult, error)) {
	d.b.callRPCAsync(proto.HostRPCReq{Op: "dialog.message", WinID: winIDOf(p), Arg: mustRawJSON(opts)}, true, func(rep proto.HostRPCReply, err error) {
		var res driver.MessageBoxResult
		_ = json.Unmarshal(rep.Data, &res)
		cb(res, rpcErrFrom(rep, err))
	})
}

type remoteShell struct{ b *Backend }

func (s remoteShell) OpenExternal(u string) error {
	return s.b.rpcErr("shell.open_external", proto.HostRPCReq{Text: u})
}
func (s remoteShell) OpenPath(p string) error {
	return s.b.rpcErr("shell.open_path", proto.HostRPCReq{Text: p})
}
func (s remoteShell) ShowItemInFolder(p string) error {
	return s.b.rpcErr("shell.show_in_folder", proto.HostRPCReq{Text: p})
}
func (s remoteShell) TrashItem(p string) error {
	return s.b.rpcErr("shell.trash", proto.HostRPCReq{Text: p})
}
func (s remoteShell) TrashItemResult(p string) (string, error) {
	rep, err := s.b.callRPC(proto.HostRPCReq{Op: "shell.trash_result", Text: p})
	return rep.Text, rpcErrFrom(rep, err)
}
func (s remoteShell) PreviewItem(p string) error {
	return s.b.rpcErr("shell.preview", proto.HostRPCReq{Text: p})
}
func (s remoteShell) Beep() { s.b.rpcVoid("shell.beep", proto.HostRPCReq{}) }
func (s remoteShell) FileIcon(p string, sz int) ([]byte, error) {
	rep, err := s.b.callRPC(proto.HostRPCReq{Op: "shell.file_icon", Text: p, Int: sz})
	return rep.Bytes, rpcErrFrom(rep, err)
}
func (s remoteShell) TypeIcon(ext string, sz int) ([]byte, error) {
	rep, err := s.b.callRPC(proto.HostRPCReq{Op: "shell.type_icon", Text: ext, Int: sz})
	return rep.Bytes, rpcErrFrom(rep, err)
}
func (s remoteShell) OpenApplication(p string) error {
	return s.b.rpcErr("shell.open_app", proto.HostRPCReq{Text: p})
}
func (s remoteShell) DefaultApp(u string) (driver.Application, error) {
	rep, err := s.b.callRPC(proto.HostRPCReq{Op: "shell.default_app", Text: u})
	var app driver.Application
	_ = json.Unmarshal(rep.Data, &app)
	return app, rpcErrFrom(rep, err)
}

type remoteApp struct{ b *Backend }

func (a remoteApp) SetActivationPolicy(p string) {
	a.b.rpcVoid("app.set_policy", proto.HostRPCReq{Text: p})
}
func (a remoteApp) Activate()                               { a.b.rpcVoid("app.activate", proto.HostRPCReq{}) }
func (a remoteApp) AllowForeground()                        { a.b.rpcVoid("app.allow_fg", proto.HostRPCReq{}) }
func (a remoteApp) WithActivationToken(_ string, fn func()) { fn() }
func (a remoteApp) Hide()                                   { a.b.rpcVoid("app.hide", proto.HostRPCReq{}) }
func (a remoteApp) Unhide()                                 { a.b.rpcVoid("app.unhide", proto.HostRPCReq{}) }
func (a remoteApp) IsHidden() bool                          { return a.b.rpcBool("app.is_hidden", proto.HostRPCReq{}) }
func (a remoteApp) IsActive() bool                          { return a.b.rpcBool("app.is_active", proto.HostRPCReq{}) }
func (a remoteApp) SetBadge(l string)                       { a.b.rpcVoid("app.set_badge", proto.HostRPCReq{Text: l}) }
func (a remoteApp) Badge() string                           { return a.b.rpcStr("app.badge", proto.HostRPCReq{}) }
func (a remoteApp) Bounce(crit bool) int {
	return a.b.rpcInt("app.bounce", proto.HostRPCReq{Bool: crit})
}
func (a remoteApp) CancelBounce(id int) { a.b.rpcVoid("app.cancel_bounce", proto.HostRPCReq{Int: id}) }
func (a remoteApp) SetDockIcon(png []byte) error {
	return a.b.rpcErr("app.set_dock_icon", proto.HostRPCReq{Bytes: png})
}
func (a remoteApp) SetDockMenu(m *driver.Menu) {
	a.b.rpcVoid("app.set_dock_menu", proto.HostRPCReq{Arg: mustRawJSON(m)})
}
func (a remoteApp) ShowAboutPanel(o driver.AboutPanelOptions) {
	a.b.rpcVoid("app.show_about", proto.HostRPCReq{Arg: mustRawJSON(o)})
}
func (a remoteApp) PreferredLanguages() []string {
	if s := a.b.rpcStrs("app.pref_langs", proto.HostRPCReq{}); len(s) > 0 {
		return s
	}
	return []string{"en-US"}
}
func (a remoteApp) Region() driver.Region {
	r := driver.Region{FirstWeekday: -1}
	if rep, err := a.b.callRPC(proto.HostRPCReq{Op: "app.region"}); err == nil && len(rep.Data) > 0 {
		_ = json.Unmarshal(rep.Data, &r)
	}
	return r
}
func (a remoteApp) SavedLocale() (string, bool) {
	rep, err := a.b.callRPC(proto.HostRPCReq{Op: "app.saved_locale"})
	return rep.Text, err == nil && rep.Bool
}
func (a remoteApp) SaveLocale(tag string) bool {
	return a.b.rpcBool("app.save_locale", proto.HostRPCReq{Text: tag})
}
func (a remoteApp) SetLanguages(tags []string, rtl bool) {
	a.b.rpcVoid("app.set_langs", proto.HostRPCReq{Strings: tags, Bool: rtl})
}
func (a remoteApp) RegisterURLScheme(s, id, n string) error {
	return a.b.rpcErr("app.reg_scheme", proto.HostRPCReq{Text: s, Text2: id, Text3: n})
}
func (a remoteApp) UnregisterURLScheme(s, id, n string) error {
	return a.b.rpcErr("app.unreg_scheme", proto.HostRPCReq{Text: s, Text2: id, Text3: n})
}
func (a remoteApp) IsURLSchemeRegistered(s, id, n string) bool {
	return a.b.rpcBool("app.is_scheme", proto.HostRPCReq{Text: s, Text2: id, Text3: n})
}
func (a remoteApp) SetOpenAtLogin(o bool, id, n, arg string) error {
	return a.b.rpcErr("app.set_login", proto.HostRPCReq{Bool: o, Text: id, Text2: n, Text3: arg})
}
func (a remoteApp) OpenAtLogin(id, n, arg string) bool {
	return a.b.rpcBool("app.open_login", proto.HostRPCReq{Text: id, Text2: n, Text3: arg})
}
func (a remoteApp) OpenedAtLogin() bool { return a.b.rpcBool("app.opened_login", proto.HostRPCReq{}) }
func (a remoteApp) Package() (driver.PackageInfo, bool) {
	rep, err := a.b.callRPC(proto.HostRPCReq{Op: "app.package"})
	var info driver.PackageInfo
	if err == nil && rep.Bool {
		_ = json.Unmarshal(rep.Data, &info)
		return info, true
	}
	return info, false
}
func (a remoteApp) AddRecentDocument(p string) error {
	return a.b.rpcErr("app.add_recent", proto.HostRPCReq{Text: p})
}
func (a remoteApp) ClearRecentDocuments() error {
	return a.b.rpcErr("app.clear_recent", proto.HostRPCReq{})
}
func (a remoteApp) SetJumpList(l driver.JumpList) error {
	return a.b.rpcErr("app.set_jumplist", proto.HostRPCReq{Arg: mustRawJSON(l)})
}

type remoteSpelling struct{ b *Backend }

func (s remoteSpelling) CheckText(text string, grammar bool) []driver.TextIssue {
	rep, err := s.b.callRPC(proto.HostRPCReq{Op: "spell.check", Text: text, Bool: grammar})
	if err != nil || len(rep.Data) == 0 {
		return nil
	}
	var out []driver.TextIssue
	_ = json.Unmarshal(rep.Data, &out)
	return out
}
func (s remoteSpelling) Guesses(text string, from, to int) []string {
	return s.b.rpcStrs("spell.guesses", proto.HostRPCReq{Text: text, Int: from, Int2: to})
}
func (s remoteSpelling) Correction(text string, from, to int) string {
	return s.b.rpcStr("spell.correction", proto.HostRPCReq{Text: text, Int: from, Int2: to})
}
func (s remoteSpelling) LearnWord(w string) { s.b.rpcVoid("spell.learn", proto.HostRPCReq{Text: w}) }
func (s remoteSpelling) UnlearnWord(w string) {
	s.b.rpcVoid("spell.unlearn", proto.HostRPCReq{Text: w})
}
func (s remoteSpelling) HasLearnedWord(w string) bool {
	return s.b.rpcBool("spell.has_learned", proto.HostRPCReq{Text: w})
}
func (s remoteSpelling) CorrectsAutomatically() bool {
	return s.b.rpcBool("spell.auto_correct", proto.HostRPCReq{})
}
func (s remoteSpelling) PredictsInline() bool {
	return s.b.rpcBool("spell.predicts_inline", proto.HostRPCReq{})
}
func (s remoteSpelling) Predict(text string, at int, cb func(string)) {
	if cb == nil {
		return
	}
	s.b.callRPCAsync(proto.HostRPCReq{Op: "spell.predict", Text: text, Int: at}, true, func(rep proto.HostRPCReply, _ error) {
		cb(rep.Text)
	})
}
