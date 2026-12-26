// Package ctl implements an opt-in, loopback/Unix-only live control plane for
// querying and toggling internal/probe telemetry while an Etch app runs.
// When ETCH_PROBE_ADDR is unset, ListenEnv does nothing (0 goroutines, 0 B).
package ctl

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/rt/probe"
)

var ctlJSONOptions = json.JoinOptions(
	json.WithMarshalers(json.MarshalToFunc(func(enc *jsontext.Encoder, d time.Duration) error {
		return enc.WriteToken(jsontext.Int(int64(d)))
	})),
	json.WithUnmarshalers(json.UnmarshalFromFunc(func(dec *jsontext.Decoder, d *time.Duration) error {
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		switch tok.Kind() {
		case 'n':
			*d = 0
			return nil
		case '0':
			n, err := tok.Int()
			if err != nil {
				return err
			}
			*d = time.Duration(n)
			return nil
		default:
			return fmt.Errorf("ctl: cannot unmarshal JSON %v into time.Duration", tok.Kind())
		}
	})),
)

// JSONOptions returns the shared encoding/json/v2 options used by the ctl wire
// protocol, encoding and decoding time.Duration values in probe telemetry
// records as integer nanoseconds.
func JSONOptions() json.Options {
	return ctlJSONOptions
}

const (
	defaultStreamInterval = 250 * time.Millisecond
	minStreamInterval     = 50 * time.Millisecond
	maxStreamInterval     = 5 * time.Second
	streamWriteTimeout    = 5 * time.Second
)

// RuntimeInfo describes high-level runtime state exposed on `status`.
type RuntimeInfo struct {
	Backend  string `json:"backend"`
	Surfaces int    `json:"surfaces"`
}

// Hooks connects optional engine/runtime callbacks to the live control server.
type Hooks struct {
	Info           func() RuntimeInfo
	SnapshotMemory func(includeGoMemStats bool) probe.MemSample
	L1             func() L1Bundle
	Xray           func() XrayBundle
	Pixel          func(x, y float32) (ExplainPixelResult, error)
	Jank           func(limit int) JankBundleResult
	EnrichJank     func(bundle *JankBundleResult)
	Warnings       func() DevWarningsResult
}

// Response is the single-line JSON envelope returned for every control command.
type Response struct {
	OK    bool           `json:"ok"`
	Error string         `json:"error,omitempty"`
	Data  jsontext.Value `json:"data,omitzero"`
}

type statusView struct {
	Mask          uint32           `json:"mask"`
	MaskNames     string           `json:"mask_names"`
	Overlay       string           `json:"overlay"`
	HasStorage    bool             `json:"has_storage"`
	Epoch         uint64           `json:"epoch"`
	Frames        uint64           `json:"frames"`
	Wakeups       uint64           `json:"wakeups"`
	RootRebuild   uint64           `json:"root_rebuilds"`
	JankCount     uint64           `json:"jank_count"`
	WarningsCount uint64           `json:"warnings_count"`
	WarningCodes  []string         `json:"warning_codes,omitempty"`
	TopWarning    string           `json:"top_warning,omitempty"`
	Trigger       triggerView      `json:"trigger"`
	Capture       captureView      `json:"capture"`
	Runtime       *RuntimeInfo     `json:"runtime,omitempty"`
	Telemetry     *RenderTelemetry `json:"telemetry,omitempty"`
}

type triggerView struct {
	State       string `json:"state"`
	Mask        uint8  `json:"mask"`
	PostFrames  uint16 `json:"post_frames"`
	BudgetNS    int64  `json:"budget_ns"`
	OneShot     bool   `json:"one_shot"`
	HasIncident bool   `json:"has_incident"`
}

type captureView struct {
	Active   bool `json:"active"`
	Count    int  `json:"count"`
	Capacity int  `json:"capacity"`
	Wrap     bool `json:"wrap"`
}

type spanBundle struct {
	Stats   []probe.SpanTagStats `json:"stats"`
	Records []probe.SpanRecord   `json:"records"`
}

type memoryBundle struct {
	Snapshot probe.MemSample   `json:"snapshot"`
	Recent   []probe.MemSample `json:"recent"`
}

type streamTick struct {
	Epoch   uint64                   `json:"epoch"`
	LastSeq uint64                   `json:"last_seq"`
	Summary probe.Summary            `json:"summary"`
	Frames  []probe.FrameRecord      `json:"frames,omitempty"`
	Janks   []probe.FrameRecord      `json:"janks,omitempty"`
	Buckets []probe.SecondBucket     `json:"buckets,omitempty"`
	Inputs  []probe.InputRecord      `json:"inputs,omitempty"`
	Scopes  []probe.ScopeAttribution `json:"scopes,omitempty"`
	Spans   []probe.SpanRecord       `json:"spans,omitempty"`
	Memory  []probe.MemSample        `json:"memory,omitempty"`
}

// FallbackHandler handles or proxies raw command lines that are neither local
// builtins nor instance-registered commands.
type FallbackHandler func(rawLine string) (Response, bool, error)

// CommandEvent describes a completed command issued by an external ctl client
// (over TCP/Unix socket, including individual command steps inside an external
// `chain` or triggered rule). In-process Server.ExecCommand calls do not emit
// CommandEvents so DevTools background polling stays silent.
type CommandEvent struct {
	RawLine  string
	Command  string
	Args     []string
	RawArgs  string
	Response Response
	Started  time.Time
	Duration time.Duration
}

// ServerOptions configures ListenWithOptions for standalone or aggregating ctl hosts.
type ServerOptions struct {
	Hooks             Hooks
	Commands          map[string]RawCommandHandler
	Fallback          FallbackHandler
	Capabilities      func() Capabilities
	DisableGlobals    bool
	OnRulesChanged    func(active bool, needMask probe.Mask)
	OnExternalCommand func(CommandEvent)
}

// Server serves local JSON line commands & NDJSON telemetry streams over Unix socket or loopback TCP.
type Server struct {
	rec               *probe.Recorder
	hooks             Hooks
	localCmds         map[string]RawCommandHandler
	fallback          FallbackHandler
	capFn             func() Capabilities
	onRulesChanged    func(active bool, needMask probe.Mask)
	onExternalCommand func(CommandEvent)
	disableGlobals    bool
	network           string
	addr              string
	unixPath          string
	ln                net.Listener

	closed atomic.Bool
	done   chan struct{}
	wg     sync.WaitGroup

	mu    sync.Mutex
	conns map[net.Conn]struct{}

	hostFrameSeq    atomic.Uint64
	hasFrameWaiters atomic.Bool
	frameWaitMu     sync.Mutex
	frameWaiters    []chan struct{}

	rulesMu        sync.Mutex
	rules          *ruleEngine
	hasActiveRules atomic.Bool

	inputLogMu    sync.Mutex
	inputLogFloor uint64
	injectedSeq   uint64
	injectedRing  []InputEventRecord
}

// ListenEnv starts a control Server if ETCH_PROBE_ADDR is non-empty; otherwise returns (nil, nil).
func ListenEnv(rec *probe.Recorder, hooks Hooks) (*Server, error) {
	addr := strings.TrimSpace(os.Getenv("ETCH_PROBE_ADDR"))
	if addr == "" {
		return nil, nil
	}
	return Listen(addr, rec, hooks)
}

// Listen binds a local-only probe control server at addr ("/path/to.sock",
// "unix:///path/to.sock", "127.0.0.1:PORT", or "localhost:PORT").
func Listen(addr string, rec *probe.Recorder, hooks Hooks) (*Server, error) {
	if rec == nil {
		rec = probe.Default()
	}
	return ListenWithOptions(addr, rec, ServerOptions{Hooks: hooks})
}

// ListenWithOptions binds a configurable local control server supporting instance-scoped
// commands, global isolation (DisableGlobals), and upstream proxying (Fallback).
func ListenWithOptions(addr string, rec *probe.Recorder, opts ServerOptions) (*Server, error) {
	if rec == nil && !opts.DisableGlobals {
		rec = probe.Default()
	}
	network, target, err := parseLocalAddr(addr)
	if err != nil {
		return nil, err
	}
	if network == "unix" {
		if fi, lerr := os.Lstat(target); lerr == nil {
			if fi.Mode()&os.ModeSocket == 0 {
				return nil, fmt.Errorf("ctl: %q exists and is not a socket", target)
			}
			if rerr := os.Remove(target); rerr != nil {
				return nil, fmt.Errorf("ctl: remove stale socket %q: %w", target, rerr)
			}
		}
	}
	ln, err := net.Listen(network, target)
	if err != nil {
		return nil, err
	}
	var unixPath string
	if network == "unix" {
		unixPath = target
		_ = os.Chmod(target, 0o600)
	}
	var localCmds map[string]RawCommandHandler
	if len(opts.Commands) > 0 {
		localCmds = make(map[string]RawCommandHandler, len(opts.Commands))
		for k, fn := range opts.Commands {
			key := strings.ToLower(strings.TrimSpace(k))
			if key != "" && fn != nil {
				localCmds[key] = fn
			}
		}
	}
	s := &Server{
		rec:               rec,
		hooks:             opts.Hooks,
		localCmds:         localCmds,
		fallback:          opts.Fallback,
		capFn:             opts.Capabilities,
		onRulesChanged:    opts.OnRulesChanged,
		onExternalCommand: opts.OnExternalCommand,
		disableGlobals:    opts.DisableGlobals,
		network:           network,
		addr:              ln.Addr().String(),
		unixPath:          unixPath,
		ln:                ln,
		done:              make(chan struct{}),
		conns:             make(map[net.Conn]struct{}, 4),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

// Addr returns the resolved bound listener address (e.g. "127.0.0.1:54321" or socket path).
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// ExecCommand dispatches rawLine directly in-process without dialing TCP or Unix sockets.
func (s *Server) ExecCommand(rawLine string) Response {
	if s == nil || s.closed.Load() {
		return Response{OK: false, Error: "ctl server closed"}
	}
	return s.execLine(rawLine, 0)
}

// Close shuts down the listener and active connections cleanly and removes owned Unix socket files.
func (s *Server) Close() error {
	if s == nil || s.closed.Swap(true) {
		return nil
	}
	close(s.done)
	err := s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.closeRules()
	if s.unixPath != "" {
		_ = os.Remove(s.unixPath)
	}
	return err
}

func parseLocalAddr(raw string) (network, addr string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("ctl: empty probe address")
	}
	switch {
	case strings.HasPrefix(raw, "unix://"):
		p := strings.TrimPrefix(raw, "unix://")
		if p == "" {
			return "", "", errors.New("ctl: empty unix socket path")
		}
		return "unix", p, nil
	case strings.HasPrefix(raw, "/"), strings.HasPrefix(raw, "."), strings.HasSuffix(raw, ".sock"):
		return "unix", raw, nil
	case strings.HasPrefix(raw, "tcp://"):
		raw = strings.TrimPrefix(raw, "tcp://")
	}

	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", "", fmt.Errorf("ctl: invalid probe address %q: %w", raw, err)
	}
	if !isLoopbackHost(host) {
		return "", "", fmt.Errorf("ctl: non-loopback probe host %q refused for safety", host)
	}
	return "tcp", net.JoinHostPort(host, port), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	backoff := 5 * time.Millisecond
	const maxBackoff = 250 * time.Millisecond
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if s.closed.Load() || errors.Is(err, net.ErrClosed) {
				return
			}
			timer := time.NewTimer(backoff)
			select {
			case <-s.done:
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = 5 * time.Millisecond
		s.mu.Lock()
		if s.closed.Load() {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serveConn(conn)
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		s.wg.Done()
	}()

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), 8*1024*1024)
	enc := jsontext.NewEncoder(conn)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		cmd := strings.ToLower(fields[0])
		args := fields[1:]

		if cmd == "quit" || cmd == "exit" {
			_ = writeOK(enc, map[string]bool{"bye": true})
			return
		}
		if cmd == "stream" {
			s.handleStream(conn, enc, args)
			return
		}
		if err := s.dispatchLine(enc, line); err != nil {
			_ = writeErr(enc, err.Error())
		}
	}
}

// NotifyHostFrame advances the host frame counter and wakes any waiting
// wait_frames steps on servers without a local probe.Recorder.
func (s *Server) NotifyHostFrame() {
	if s == nil {
		return
	}
	s.hostFrameSeq.Add(1)
	if !s.hasFrameWaiters.Load() {
		return
	}
	s.frameWaitMu.Lock()
	for _, ch := range s.frameWaiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.frameWaitMu.Unlock()
}

func (s *Server) registerFrameWaiter(ch chan struct{}) func() {
	s.frameWaitMu.Lock()
	s.frameWaiters = append(s.frameWaiters, ch)
	s.hasFrameWaiters.Store(true)
	s.frameWaitMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.frameWaitMu.Lock()
			for i, w := range s.frameWaiters {
				if w == ch {
					s.frameWaiters = slices.Delete(s.frameWaiters, i, i+1)
					break
				}
			}
			s.hasFrameWaiters.Store(len(s.frameWaiters) > 0)
			s.frameWaitMu.Unlock()
		})
	}
}

func (s *Server) listCommands() []string {
	var out []string
	if s.disableGlobals {
		out = []string{"ping", "commands", CmdCapabilities, CmdComplete, CmdChain, CmdRule}
	} else {
		out = listAllCommands()
	}
	if s.rec != nil && s.disableGlobals {
		for _, name := range builtinCommandNames {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	for name := range s.localCmds {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Server) dispatchLine(enc *jsontext.Encoder, rawLine string) error {
	resp := s.execLineObserved(rawLine, 0, true)
	return json.MarshalEncode(enc, resp, ctlJSONOptions)
}

func responseOK(v any) Response {
	if v == nil {
		return Response{OK: true}
	}
	b, err := json.Marshal(v, ctlJSONOptions)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	return Response{OK: true, Data: jsontext.Value(b)}
}

func responseErr(err error) Response {
	return Response{OK: false, Error: err.Error()}
}

func (s *Server) execLine(rawLine string, depth int) Response {
	return s.execLineWithOrigin(rawLine, depth, false, execOriginDirect)
}

func (s *Server) execLineObserved(rawLine string, depth int, observe bool) Response {
	return s.execLineWithOrigin(rawLine, depth, observe, execOriginDirect)
}

func (s *Server) execLineWithOrigin(rawLine string, depth int, observe bool, origin execOrigin) Response {
	started := time.Now()
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return responseErr(errors.New("empty command"))
	}
	fields := strings.Fields(trimmed)
	cmd := strings.ToLower(fields[0])
	args := fields[1:]

	rest := ""
	if idx := strings.IndexAny(trimmed, " \t"); idx >= 0 {
		rest = strings.TrimSpace(trimmed[idx+1:])
	}

	resp := s.execLineCore(cmd, args, rest, trimmed, depth, observe, origin)
	if observe && s.onExternalCommand != nil {
		// Valid external chains notify each executed command step in real time;
		// only emit the top-level chain event if parsing/setup failed before steps ran.
		if cmd != CmdChain || !resp.OK {
			s.onExternalCommand(CommandEvent{
				RawLine:  trimmed,
				Command:  cmd,
				Args:     append([]string(nil), args...),
				RawArgs:  rest,
				Response: resp,
				Started:  started,
				Duration: time.Since(started),
			})
		}
	}
	return resp
}

func (s *Server) execLineCore(cmd string, args []string, rest, trimmed string, depth int, observe bool, origin execOrigin) Response {
	if fn := s.localCmds[cmd]; fn != nil {
		v, err := fn(args, rest)
		if err != nil {
			return responseErr(err)
		}
		return responseOK(v)
	}

	switch cmd {
	case "ping":
		return responseOK(map[string]bool{"pong": true})

	case "commands":
		return responseOK(s.listCommands())

	case CmdComplete:
		return responseOK(s.handleComplete(args, rest))

	case CmdCapabilities:
		cmds := s.listCommands()
		hasCapture := slices.Contains(cmds, CmdCapture)
		hasPixel := s.hasRegisteredPixelHandler()
		hasShot := slices.Contains(cmds, CmdScreenshot)
		if s.capFn != nil {
			caps := s.capFn()
			if len(caps.Commands) == 0 {
				caps.Commands = cmds
			}
			if !caps.FrameCapture && hasCapture {
				caps.FrameCapture = true
			}
			if !caps.ExplainPixel && hasPixel {
				caps.ExplainPixel = true
			}
			if !caps.Screenshot && hasShot {
				caps.Screenshot = true
			}
			caps.Chain = true
			caps.Rules = true
			return responseOK(caps)
		}
		return responseOK(Capabilities{
			FrameCapture: hasCapture,
			ExplainPixel: hasPixel,
			Screenshot:   hasShot,
			Chain:        true,
			Rules:        true,
			Commands:     cmds,
		})

	case CmdChain:
		v, err := s.handleChain(args, rest, depth, observe, origin)
		if err != nil {
			return responseErr(err)
		}
		return responseOK(v)

	case CmdRule:
		v, err := s.handleRule(args, rest, origin)
		if err != nil {
			return responseErr(err)
		}
		return responseOK(v)
	}

	if s.rec != nil {
		switch cmd {
		case "status":
			return responseOK(s.buildStatus())

		case CmdL1:
			if !s.disableGlobals {
				if v, handled, err := dispatchRegisteredCommand(cmd, args, rest); handled {
					if err != nil {
						return responseErr(err)
					}
					return responseOK(v)
				}
			}
			if s.hooks.L1 != nil {
				return responseOK(s.hooks.L1())
			}
			if !s.disableGlobals {
				if b, ok := lookupDynamicL1(); ok {
					return responseOK(b)
				}
			}
			return responseOK(s.buildL1Bundle())

		case CmdXray:
			if !s.disableGlobals {
				if v, handled, err := dispatchRegisteredCommand(cmd, args, rest); handled {
					if err != nil {
						return responseErr(err)
					}
					return responseOK(v)
				}
			}
			if s.hooks.Xray != nil {
				return responseOK(s.hooks.Xray())
			}
			if !s.disableGlobals {
				if xb, ok := lookupDynamicXray(); ok {
					return responseOK(xb)
				}
			}
			return responseOK(s.buildXrayBundle())

		case CmdPerf, "summary":
			out := s.buildPerfSummary()
			if len(args) > 0 && strings.EqualFold(args[0], "reset") {
				s.rec.Reset()
			}
			return responseOK(out)

		case "buckets":
			since, limit, err := parseSignedSinceLimitArgs(args, -1)
			if err != nil {
				return responseErr(err)
			}
			return responseOK(tailSlice(s.rec.RecentBuckets(nil, since), limit))

		case "frames":
			since, limit, err := parseSeqLimitArgs(args)
			if err != nil {
				return responseErr(err)
			}
			return responseOK(tailSlice(s.rec.RecentSince(nil, since), limit))

		case CmdJank:
			if len(args) > 0 && strings.EqualFold(args[0], "bundle") {
				since, limit, err := parseSeqLimitArgs(args[1:])
				if err != nil {
					return responseErr(err)
				}
				if s.hooks.Jank != nil {
					return responseOK(s.hooks.Jank(limit))
				}
				if !s.disableGlobals {
					if jb, ok := lookupDynamicJank(limit); ok {
						return responseOK(jb)
					}
				}
				jb := s.buildJankBundle(since, limit)
				if s.hooks.EnrichJank != nil {
					s.hooks.EnrichJank(&jb)
				} else if !s.disableGlobals {
					applyDynamicEnrichJank(&jb)
				}
				return responseOK(jb)
			}
			since, limit, err := parseSeqLimitArgs(args)
			if err != nil {
				return responseErr(err)
			}
			return responseOK(tailSlice(s.rec.RecentJank(nil, since), limit))

		case "scopes":
			since, limit, err := parseSeqLimitArgs(args)
			if err != nil {
				return responseErr(err)
			}
			attrs := s.rec.RecentAttributionsSince(nil, since)
			if limit > 0 && len(attrs) > limit {
				attrs = attrs[len(attrs)-limit:]
			}
			out := make([]ScopeAttributionOut, len(attrs))
			var metaCache map[uint32]ScopeMeta
			for i, a := range attrs {
				item := ScopeAttributionOut{
					Seq:     a.Seq,
					Frame:   a.Frame,
					ScopeID: a.ScopeID,
					Reason:  a.Reason,
				}
				if a.ScopeID != 0 {
					var meta ScopeMeta
					var ok bool
					if metaCache != nil {
						meta, ok = metaCache[a.ScopeID]
					}
					if !ok {
						if meta, ok = LookupScopeMeta(a.ScopeID); ok {
							if metaCache == nil {
								metaCache = make(map[uint32]ScopeMeta, 8)
							}
							metaCache[a.ScopeID] = meta
						}
					}
					if ok {
						item.Label = meta.Label
						item.Callsite = meta.Callsite
						item.Trigger = meta.Trigger
					}
				}
				out[i] = item
			}
			return responseOK(out)

		case "spans":
			since, limit, err := parseSeqLimitArgs(args)
			if err != nil {
				return responseErr(err)
			}
			recs := s.rec.RecentSpans(nil, since)
			if limit > 0 && len(recs) > limit {
				recs = recs[len(recs)-limit:]
			}
			return responseOK(spanBundle{
				Stats:   s.rec.SpanStats(nil),
				Records: recs,
			})

		case "memory":
			forceGC := false
			for _, a := range args {
				if strings.EqualFold(a, "gc") || strings.EqualFold(a, "--gc") {
					forceGC = true
				} else {
					return responseErr(fmt.Errorf("unknown memory argument %q (usage: memory [--gc|gc])", a))
				}
			}
			if forceGC {
				runtime.GC()
			}
			var snap probe.MemSample
			if s.hooks.SnapshotMemory != nil {
				snap = s.hooks.SnapshotMemory(true)
			} else if !s.disableGlobals {
				if ms, ok := lookupDynamicSnapshotMemory(true); ok {
					snap = ms
				} else {
					probe.FillGoMemStats(&snap)
				}
			} else {
				probe.FillGoMemStats(&snap)
			}
			if nc, nl, tc, ab, ok := LookupArenaStats(); ok {
				snap.ArenaNodeCap = nc
				snap.ArenaNodeLive = nl
				snap.ArenaTextCap = tc
				snap.ArenaBytes = ab
			}
			return responseOK(memoryBundle{
				Snapshot: snap,
				Recent:   s.rec.RecentMemory(nil, 0),
			})

		case CmdProbe:
			v, err := s.execProbe(args)
			if err != nil {
				return responseErr(err)
			}
			return responseOK(v)
		}
	}

	if !s.disableGlobals {
		if v, handled, err := dispatchRegisteredCommand(cmd, args, rest); handled {
			if err != nil {
				return responseErr(err)
			}
			return responseOK(v)
		}
	}
	if cmd == CmdPixel {
		if resp, handled := s.dispatchPixelHook(args); handled {
			return resp
		}
	}
	if s.fallback != nil {
		resp, handled, err := s.fallback(trimmed)
		if err != nil {
			return responseErr(err)
		}
		if handled {
			return resp
		}
	}
	if cmd == CmdInput && (len(args) == 0 || strings.EqualFold(args[0], "log") || strings.HasPrefix(args[0], "--limit")) {
		v, err := s.HandleInputLog(args)
		if err != nil {
			return responseErr(err)
		}
		return responseOK(v)
	}
	if hint := SuggestCommand(cmd, s.listCommands()); hint != "" {
		return responseErr(fmt.Errorf("unknown command %q — did you mean %q? (run 'commands' to list)", cmd, hint))
	}
	return responseErr(fmt.Errorf("unknown command %q (run 'commands' to list)", cmd))
}

func (s *Server) execProbe(args []string) (any, error) {
	if len(args) == 0 || strings.EqualFold(args[0], "status") {
		return s.buildStatus(), nil
	}
	sub := strings.ToLower(args[0])
	rest := args[1:]
	switch sub {
	case "mask":
		if len(rest) == 0 || strings.EqualFold(rest[0], "get") {
			return s.buildStatus(), nil
		}
		op := strings.ToLower(rest[0])
		if len(rest) < 2 {
			return nil, errors.New("usage: probe mask [get|set <spec>|add <spec>|clear <spec>]")
		}
		spec := strings.Join(rest[1:], ",")
		switch op {
		case "set":
			m := probe.ParseMask(spec)
			s.rec.SetMask(m)
			if s.rec == probe.Default() {
				probe.ClearGlobalMask(^m)
			}
		case "add":
			s.rec.EnableMask(probe.ParseMask(spec))
		case "clear":
			m := probe.ParseMaskExact(spec)
			s.rec.DisableMask(m)
			if s.rec == probe.Default() {
				probe.ClearGlobalMask(m)
			}
		default:
			return nil, fmt.Errorf("unknown probe mask op %q", op)
		}
		return s.buildStatus(), nil

	case "overlay":
		if len(rest) == 0 || strings.EqualFold(rest[0], "get") {
			return map[string]string{"overlay": overlayName(s.rec.Overlay())}, nil
		}
		val := rest[0]
		if strings.EqualFold(val, "set") {
			if len(rest) < 2 {
				return nil, errors.New("usage: probe overlay set <off|damage|layout|hits|rebuilds|all>")
			}
			val = rest[1]
		}
		mode := probe.ParseOverlayMode(val)
		s.rec.SetOverlay(mode)
		return map[string]string{"overlay": overlayName(mode)}, nil

	case "inputs":
		since, limit, err := parseSeqLimitArgs(rest)
		if err != nil {
			return nil, err
		}
		recs := s.rec.RecentInputs(nil, since)
		if limit > 0 && len(recs) > limit {
			recs = recs[len(recs)-limit:]
		}
		return recs, nil

	case "trigger":
		return s.execTrigger(rest)

	case "capture":
		return s.execCapture(rest)

	case "reset":
		s.rec.Reset()
		return s.buildStatus(), nil

	case "release":
		s.rec.Release()
		return s.buildStatus(), nil

	default:
		return nil, fmt.Errorf("unknown probe subcommand %q (usage: probe <status|mask|overlay|trigger|capture|inputs|reset|release>)", sub)
	}
}

func (s *Server) execTrigger(args []string) (any, error) {
	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "status":
		return s.buildStatus().Trigger, nil
	case "arm":
		spec := probe.DefaultTriggerSpec()
		if len(args) > 1 {
			spec.Mask = probe.ParseTriggerMask(args[1])
		}
		if len(args) > 2 {
			pf, err := strconv.ParseUint(args[2], 10, 16)
			if err != nil {
				return nil, fmt.Errorf("invalid postFrames %q: %w", args[2], err)
			}
			spec.PostFrames = uint16(pf)
		}
		if len(args) > 3 {
			ms, err := strconv.ParseFloat(args[3], 64)
			if err != nil || ms < 0 {
				return nil, fmt.Errorf("invalid budgetMs %q", args[3])
			}
			spec.Budget = time.Duration(ms * float64(time.Millisecond))
		}
		if len(args) > 4 && strings.EqualFold(args[4], "repeat") {
			spec.OneShot = false
		}
		s.rec.ArmTrigger(spec)
		return s.buildStatus().Trigger, nil
	case "disarm":
		s.rec.DisarmTrigger()
		return s.buildStatus().Trigger, nil
	case "now":
		s.rec.TriggerNow()
		return s.buildStatus().Trigger, nil
	case "dump":
		inc, ok := s.rec.Incident()
		if !ok {
			return nil, nil
		}
		return inc, nil
	case "clear":
		s.rec.ClearIncident()
		return s.buildStatus().Trigger, nil
	default:
		return nil, fmt.Errorf("unknown trigger subcommand %q", sub)
	}
}

func (s *Server) execCapture(args []string) (any, error) {
	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "status":
		return s.buildStatus().Capture, nil
	case "start":
		maxFrames := 4096
		wrap := true
		for _, a := range args[1:] {
			if strings.EqualFold(a, "nowrap") {
				wrap = false
				continue
			}
			if strings.EqualFold(a, "wrap") {
				wrap = true
				continue
			}
			v, err := strconv.Atoi(a)
			if err != nil {
				return nil, fmt.Errorf("invalid maxFrames %q: %w", a, err)
			}
			maxFrames = v
		}
		s.rec.StartCapture(maxFrames, wrap)
		return s.buildStatus().Capture, nil
	case "stop":
		s.rec.StopCapture()
		return s.buildStatus().Capture, nil
	case "release":
		s.rec.ReleaseCapture()
		return s.buildStatus().Capture, nil
	case "dump":
		since, limit, err := parseSeqLimitArgs(args[1:])
		if err != nil {
			return nil, err
		}
		recs := s.rec.CapturedFrames(nil, since)
		if limit > 0 && len(recs) > limit {
			recs = recs[len(recs)-limit:]
		}
		return recs, nil
	default:
		return nil, fmt.Errorf("unknown capture subcommand %q", sub)
	}
}

func (s *Server) handleStream(conn net.Conn, enc *jsontext.Encoder, args []string) {
	interval := defaultStreamInterval
	if len(args) > 0 {
		if ms, err := strconv.Atoi(args[0]); err == nil {
			d := time.Duration(ms) * time.Millisecond
			if d < minStreamInterval {
				d = minStreamInterval
			}
			if d > maxStreamInterval {
				d = maxStreamInterval
			}
			interval = d
		}
	}
	var sinceSeq uint64
	if len(args) > 1 {
		if v, err := strconv.ParseUint(args[1], 10, 64); err == nil {
			sinceSeq = v
		}
	}
	sinceBucket := int64(-1)

	// Detect client EOF cleanly while streaming. Always close conn before
	// joining eofCh so the reader goroutine never outlives handleStream/s.wg.
	eofCh := make(chan struct{})
	go func() {
		defer close(eofCh)
		var b [64]byte
		for {
			if _, err := conn.Read(b[:]); err != nil {
				return
			}
		}
	}()
	defer func() {
		_ = conn.Close()
		<-eofCh
	}()

	var (
		snap       probe.StreamSnapshot
		lastMemSeq uint64
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		s.rec.SnapshotSince(&snap, sinceSeq, lastMemSeq, sinceBucket)
		lastMemSeq = snap.LastMemSeq
		if n := len(snap.Buckets); n > 1 {
			// Keep the currently open second bucket re-readable on the next tick.
			sinceBucket = snap.Buckets[n-2].SecIndex
		}

		tick := streamTick{
			Epoch:   snap.Epoch,
			LastSeq: snap.LastSeq,
			Summary: snap.Summary,
			Frames:  snap.Frames,
			Janks:   snap.Janks,
			Buckets: snap.Buckets,
			Inputs:  snap.Inputs,
			Scopes:  snap.Scopes,
			Spans:   snap.Spans,
			Memory:  snap.Memory,
		}
		sinceSeq = snap.LastSeq

		// Bound blocked writes strictly with SetWriteDeadline (never SetDeadline,
		// which would arm a read timeout and kill healthy idle streams in eofCh).
		_ = conn.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		if err := json.MarshalEncode(enc, Response{OK: true, Data: mustMarshalRaw(tick)}, ctlJSONOptions); err != nil {
			return
		}
		_ = conn.SetWriteDeadline(time.Time{})
		select {
		case <-s.done:
			return
		case <-eofCh:
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) hasRegisteredPixelHandler() bool {
	if s.localCmds[CmdPixel] != nil || s.hooks.Pixel != nil {
		return true
	}
	if s.disableGlobals {
		return false
	}
	if hasRegisteredCommand(CmdPixel) {
		return true
	}
	for _, h := range regHookList.snapshotRev() {
		if h.Pixel != nil {
			return true
		}
	}
	return false
}

func (s *Server) dispatchPixelHook(args []string) (Response, bool) {
	hasHook := s.hooks.Pixel != nil
	if !hasHook && !s.disableGlobals {
		for _, h := range regHookList.snapshotRev() {
			if h.Pixel != nil {
				hasHook = true
				break
			}
		}
	}
	if !hasHook {
		return Response{}, false
	}
	if len(args) < 2 {
		return responseErr(errors.New("usage: pixel <x> <y>")), true
	}
	xf, err := strconv.ParseFloat(args[0], 32)
	if err != nil {
		return responseErr(fmt.Errorf("invalid x %q: %w", args[0], err)), true
	}
	yf, err := strconv.ParseFloat(args[1], 32)
	if err != nil {
		return responseErr(fmt.Errorf("invalid y %q: %w", args[1], err)), true
	}
	if s.hooks.Pixel != nil {
		res, err := s.hooks.Pixel(float32(xf), float32(yf))
		if err != nil {
			return responseErr(err), true
		}
		return responseOK(res), true
	}
	if res, ok, err := lookupDynamicPixel(float32(xf), float32(yf)); ok {
		if err != nil {
			return responseErr(err), true
		}
		return responseOK(res), true
	}
	return Response{}, false
}

func (s *Server) lookupWarningsSummary() (count uint64, codes []string, top string) {
	var res DevWarningsResult
	switch {
	case s.hooks.Warnings != nil:
		res = s.hooks.Warnings()
	case s.localCmds[CmdWarnings] != nil:
		if v, err := s.localCmds[CmdWarnings](nil, ""); err == nil {
			if wr, ok := v.(DevWarningsResult); ok {
				res = wr
			}
		}
	case !s.disableGlobals:
		if wr, ok := lookupDynamicWarnings(); ok {
			res = wr
		} else if wr, ok := LookupWarnings(); ok {
			res = wr
		}
	}
	count = max(res.Total, uint64(len(res.Warnings)))
	if len(res.Warnings) == 0 {
		return count, nil, ""
	}
	const maxTopCodes = 8
	for _, w := range res.Warnings {
		if w.Code != "" && !slices.Contains(codes, w.Code) && len(codes) < maxTopCodes {
			codes = append(codes, w.Code)
		}
	}
	first := res.Warnings[0]
	if first.Callsite != "" {
		top = fmt.Sprintf("%s (%s): %s", first.Code, first.Callsite, first.Message)
	} else if first.Code != "" {
		top = fmt.Sprintf("%s: %s", first.Code, first.Message)
	} else {
		top = first.Message
	}
	return count, codes, top
}

func (s *Server) buildPerfSummary() PerfSummaryResult {
	wCount, wCodes, wTop := s.lookupWarningsSummary()
	return PerfSummaryResult{
		Summary:       s.rec.Summary(),
		WarningsCount: wCount,
		WarningCodes:  wCodes,
		TopWarning:    wTop,
	}
}

func (s *Server) buildStatus() statusView {
	m := s.rec.Mask()
	st, spec, hasInc := s.rec.TriggerStatus()
	cAct, cCnt, cCap, cWrap := s.rec.CaptureStatus()
	wCount, wCodes, wTop := s.lookupWarningsSummary()
	var rtPtr *RuntimeInfo
	if s.hooks.Info != nil {
		ri := s.hooks.Info()
		rtPtr = &ri
	} else if !s.disableGlobals {
		if ri, ok := lookupDynamicInfo(); ok {
			rtPtr = &ri
		}
	}
	var telPtr *RenderTelemetry
	if last, ok := s.rec.LastFrame(); ok {
		t := RenderTelemetryFromFrame(last)
		telPtr = &t
	}
	return statusView{
		Mask:          uint32(m),
		MaskNames:     formatMask(m),
		Overlay:       overlayName(s.rec.Overlay()),
		HasStorage:    s.rec.HasStorage(),
		Epoch:         s.rec.Epoch(),
		Frames:        s.rec.Frames(),
		Wakeups:       s.rec.Wakeups(),
		RootRebuild:   s.rec.RootRebuilds(),
		JankCount:     s.rec.JankCount(),
		WarningsCount: wCount,
		WarningCodes:  wCodes,
		TopWarning:    wTop,
		Trigger: triggerView{
			State:       st.String(),
			Mask:        uint8(spec.Mask),
			PostFrames:  spec.PostFrames,
			BudgetNS:    spec.Budget.Nanoseconds(),
			OneShot:     spec.OneShot,
			HasIncident: hasInc,
		},
		Capture: captureView{
			Active:   cAct,
			Count:    cCnt,
			Capacity: cCap,
			Wrap:     cWrap,
		},
		Runtime:   rtPtr,
		Telemetry: telPtr,
	}
}

func (s *Server) buildL1Bundle() L1Bundle {
	var telPtr *RenderTelemetry
	var lastFrame uint64
	if last, ok := s.rec.LastFrame(); ok {
		t := RenderTelemetryFromFrame(last)
		telPtr = &t
		lastFrame = last.Seq
	}
	sum := s.rec.Summary()
	return L1Bundle{
		Surface: L1SurfaceInfo{
			FrameSeq: lastFrame,
		},
		Pacer: L1PacerInfo{
			Frames: sum.TotalFrames,
			P95NS:  sum.TotalP95.Nanoseconds(),
		},
		Probe: L1ProbeInfo{
			Enabled:      s.rec.Enabled(),
			Mask:         uint32(s.rec.Mask()),
			TotalFrames:  sum.TotalFrames,
			Wakeups:      sum.Wakeups,
			RootRebuilds: sum.RootRebuilds,
			JankCount:    sum.JankCount,
			TotalP50NS:   sum.TotalP50.Nanoseconds(),
			TotalP95NS:   sum.TotalP95.Nanoseconds(),
			TotalMaxNS:   sum.TotalMax.Nanoseconds(),
		},
		Telemetry: telPtr,
	}
}

func (s *Server) buildXrayBundle() XrayBundle {
	var xb XrayBundle
	if s.hooks.Info != nil {
		ri := s.hooks.Info()
		xb.Backend = ri.Backend
		xb.Surfaces = ri.Surfaces
	} else if !s.disableGlobals {
		if ri, ok := lookupDynamicInfo(); ok {
			xb.Backend = ri.Backend
			xb.Surfaces = ri.Surfaces
		}
	}
	if last, ok := s.rec.LastFrame(); ok {
		xb.Telemetry = RenderTelemetryFromFrame(last)
	}
	for _, r := range tailSlice(s.rec.RecentInputs(nil, 0), 16) {
		xb.RecentInputs = append(xb.RecentInputs, InputEventRecordFromProbe(r))
	}
	for _, a := range tailSlice(s.rec.RecentAttributionsSince(nil, 0), 16) {
		out := ScopeAttributionOut{
			Seq:     a.Seq,
			Frame:   a.Frame,
			ScopeID: a.ScopeID,
			Reason:  a.Reason,
		}
		if meta, ok := LookupScopeMeta(a.ScopeID); ok {
			out.Label, out.Callsite, out.Trigger = meta.Label, meta.Callsite, meta.Trigger
		}
		xb.RecentScopes = append(xb.RecentScopes, out)
	}
	return xb
}

// RecordInjectedInput records a ctl-synthesized SurfaceEvent so `ctl input log`
// always reflects injected interactions even when MaskInput was not pre-enabled.
func (s *Server) RecordInjectedInput(ev driver.SurfaceEvent, out driver.EventOutcome, dur time.Duration) {
	if s == nil {
		return
	}
	const maxInjectedLog = 256
	s.inputLogMu.Lock()
	s.injectedSeq++
	keyLabel := ev.Text
	if keyLabel == "" && ev.Key != 0 {
		if name, ok := ev.Key.Name(); ok {
			keyLabel = name
		}
	}
	rec := InputEventRecord{
		Seq:         s.injectedSeq,
		TimestampNS: ev.Timestamp.Nanoseconds(),
		Kind:        SurfaceEventKindLabel(ev.Kind),
		Key:         keyLabel,
		Outcome:     OutcomeLabel(out),
		X:           float32(ev.X),
		Y:           float32(ev.Y),
	}
	if len(s.injectedRing) >= maxInjectedLog {
		copy(s.injectedRing, s.injectedRing[1:])
		s.injectedRing[len(s.injectedRing)-1] = rec
	} else {
		s.injectedRing = append(s.injectedRing, rec)
	}
	s.inputLogMu.Unlock()
}

// HandleInputLog handles `input [log [--limit N|clear]]` against this server's
// probe.Recorder (falling back to ctl-injected records if probe input recording is off).
func (s *Server) HandleInputLog(args []string) (ExplainInputResult, error) {
	limit, clearLog, err := ParseInputLogArgs(args)
	if err != nil {
		return ExplainInputResult{}, err
	}
	if s == nil {
		return ExplainInputResult{Events: []InputEventRecord{}}, nil
	}
	if clearLog {
		s.inputLogMu.Lock()
		if s.rec != nil {
			if recs := s.rec.RecentInputs(nil, 0); len(recs) > 0 {
				s.inputLogFloor = recs[len(recs)-1].Seq
			}
		}
		s.injectedRing = s.injectedRing[:0]
		s.inputLogMu.Unlock()
		return ExplainInputResult{Events: []InputEventRecord{}}, nil
	}
	s.inputLogMu.Lock()
	floor := s.inputLogFloor
	injected := append([]InputEventRecord(nil), s.injectedRing...)
	s.inputLogMu.Unlock()

	if s.rec != nil {
		res := BuildExplainInputResult(s.rec, floor, limit)
		if len(res.Events) > 0 {
			return res, nil
		}
	}
	if limit > 0 && len(injected) > limit {
		injected = injected[len(injected)-limit:]
	}
	if injected == nil {
		injected = []InputEventRecord{}
	}
	return ExplainInputResult{Events: injected}, nil
}

func (s *Server) buildJankBundle(sinceSeq uint64, limit int) JankBundleResult {
	janks := tailSlice(s.rec.RecentJank(nil, sinceSeq), limit)
	out := make([]JankFrameEntry, 0, len(janks))
	attrs := s.rec.RecentAttributionsSince(nil, 0)
	for _, f := range janks {
		var dirtyScopes []string
		var scopeIDs []uint32
		seen := make(map[uint32]struct{}, 4)
		for _, a := range attrs {
			if a.Frame != f.Frame && a.Frame != f.Seq {
				continue
			}
			if _, ok := seen[a.ScopeID]; ok {
				continue
			}
			seen[a.ScopeID] = struct{}{}
			scopeIDs = append(scopeIDs, a.ScopeID)
			lbl := fmt.Sprintf("scope#%d", a.ScopeID)
			if meta, ok := LookupScopeMeta(a.ScopeID); ok && meta.Label != "" {
				lbl = meta.Label
			}
			dirtyScopes = append(dirtyScopes, lbl)
		}
		out = append(out, JankFrameEntry{
			Seq:           f.Seq,
			Frame:         f.Frame,
			TimestampNS:   f.Timestamp.Nanoseconds(),
			TotalNS:       f.Total.Nanoseconds(),
			InputNS:       f.Phases[probe.PhaseInput].Nanoseconds(),
			AnimateNS:     f.Phases[probe.PhaseAnimate].Nanoseconds(),
			BuildNS:       f.Phases[probe.PhaseBuild].Nanoseconds(),
			LayoutNS:      f.Phases[probe.PhaseLayout].Nanoseconds(),
			CompileNS:     f.Phases[probe.PhaseCompile].Nanoseconds(),
			RenderNS:      (f.Phases[probe.PhaseGPUEncode] + f.Phases[probe.PhaseGPUPresent]).Nanoseconds(),
			AccessNS:      f.Phases[probe.PhaseAccess].Nanoseconds(),
			WakeReason:    f.Wake.String(),
			WakeSource:    probe.SpanTagName(f.WakeSourceTag),
			RebuiltScopes: f.RebuiltScopes,
			RootRebuild:   f.RootRebuild,
			UploadedBytes: f.UploadedBytes,
			DamageRects:   f.DamageRects,
			BlurPasses:    f.BlurPasses,
			FullDamage:    f.FullDamage,
			DirtyScopes:   dirtyScopes,
			ScopeIDs:      scopeIDs,
			PrimCount:     int(f.ItemCount),
			GCCycles:      f.GCCycles,
			GCPauseNS:     f.GCPauseNS,
		})
	}
	return JankBundleResult{
		ThresholdMS: 16.6,
		Frames:      out,
	}
}

func tailSlice[T any](s []T, limit int) []T {
	if limit > 0 && len(s) > limit {
		return s[len(s)-limit:]
	}
	return s
}

func parseSignedSinceLimitArgs(args []string, defSince int64) (since int64, limit int, err error) {
	since = defSince
	for i := 0; i < len(args); i++ {
		a := args[i]
		if val, ok := strings.CutPrefix(a, "--limit="); ok {
			if limit, err = parseNonNegInt(val, "--limit"); err != nil {
				return 0, 0, err
			}
			continue
		}
		if a == "--limit" {
			if i+1 >= len(args) {
				return 0, 0, errors.New("--limit requires a value")
			}
			i++
			if limit, err = parseNonNegInt(args[i], "--limit"); err != nil {
				return 0, 0, err
			}
			continue
		}
		v, perr := strconv.ParseInt(a, 10, 64)
		if perr != nil {
			return 0, 0, fmt.Errorf("invalid sinceSec %q: %w", a, perr)
		}
		since = v
	}
	return since, limit, nil
}

func parseNonNegInt(raw, flagName string) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid %s %q", flagName, raw)
	}
	return v, nil
}

func parseSeqLimitArgs(args []string) (sinceSeq uint64, limit int, err error) {
	seenPos := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		var val string
		switch {
		case strings.HasPrefix(a, "--since="):
			val = strings.TrimPrefix(a, "--since=")
		case a == "--since":
			if i+1 >= len(args) {
				return 0, 0, errors.New("--since requires a value")
			}
			i++
			val = args[i]
		case strings.HasPrefix(a, "--limit="):
			if limit, err = parseNonNegInt(strings.TrimPrefix(a, "--limit="), "--limit"); err != nil {
				return 0, 0, err
			}
			continue
		case a == "--limit":
			if i+1 >= len(args) {
				return 0, 0, errors.New("--limit requires a value")
			}
			i++
			if limit, err = parseNonNegInt(args[i], "--limit"); err != nil {
				return 0, 0, err
			}
			continue
		case strings.HasPrefix(a, "--"):
			return 0, 0, fmt.Errorf("unknown flag %q", a)
		case seenPos:
			return 0, 0, fmt.Errorf("unexpected extra argument %q", a)
		default:
			val, seenPos = a, true
		}
		v, perr := strconv.ParseUint(val, 10, 64)
		if perr != nil {
			return 0, 0, fmt.Errorf("invalid sinceSeq %q: %w", val, perr)
		}
		sinceSeq = v
	}
	return sinceSeq, limit, nil
}

var maskNames = []struct {
	bit  probe.Mask
	name string
}{
	{probe.MaskFrame, "frame"}, {probe.MaskPhases, "phases"}, {probe.MaskJank, "jank"},
	{probe.MaskAttribution, "attribution"}, {probe.MaskGPU, "gpu"}, {probe.MaskMemory, "memory"},
	{probe.MaskInput, "input"}, {probe.MaskSpans, "spans"},
}

func formatMask(m probe.Mask) string {
	if m == probe.MaskOff {
		return "off"
	}
	if m == probe.MaskAll {
		return "all"
	}
	var parts []string
	for _, entry := range maskNames {
		if m&entry.bit != 0 {
			parts = append(parts, entry.name)
		}
	}
	return strings.Join(parts, ",")
}

func overlayName(o probe.OverlayMode) string {
	return o.String()
}

func writeOK(enc *jsontext.Encoder, v any) error {
	var raw jsontext.Value
	if v != nil {
		b, err := json.Marshal(v, ctlJSONOptions)
		if err != nil {
			return writeErr(enc, err.Error())
		}
		raw = jsontext.Value(b)
	}
	return json.MarshalEncode(enc, Response{OK: true, Data: raw}, ctlJSONOptions)
}

func writeErr(enc *jsontext.Encoder, msg string) error {
	return json.MarshalEncode(enc, Response{OK: false, Error: msg}, ctlJSONOptions)
}

func mustMarshalRaw(v any) jsontext.Value {
	b, _ := json.Marshal(v, ctlJSONOptions)
	return jsontext.Value(b)
}

// Keep io referenced across all builds cleanly if only scanner/conn reads are used.
var _ = io.EOF
