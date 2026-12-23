package watch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by package watch.
var (
	// ErrWatchLimit is returned when the OS rejects a watch because a system
	// watch or file-descriptor limit was reached (for example, Linux's
	// fs.inotify.max_user_watches or EMFILE).
	ErrWatchLimit = errors.New("watch: OS watch limit reached")

	// ErrUnsupported is returned on platforms without a native file-watch
	// backend.
	ErrUnsupported = errors.New("watch: unsupported platform")
)

const (
	defaultBufferSize    = 256
	defaultDarwinLatency = 50 * time.Millisecond
)

// Op is a bitmask describing the filesystem operations observed for an [Event].
// Multiple bits may be set when the OS or watcher coalesces changes to the same
// path.
type Op uint32

const (
	OpCreate   Op = 1 << iota // entry created
	OpWrite                   // file content written or modified
	OpRemove                  // entry removed
	OpRename                  // entry renamed or moved
	OpChmod                   // metadata, attributes, or permissions changed
	OpOverflow                // notifications were dropped; rescan Path
)

// Has reports whether all bits in other are set in o.
func (o Op) Has(other Op) bool {
	return other != 0 && o&other == other
}

// String returns a pipe-separated representation of the operations in o.
func (o Op) String() string {
	if o == 0 {
		return "none"
	}
	var parts [6]string
	n := 0
	if o&OpCreate != 0 {
		parts[n] = "create"
		n++
	}
	if o&OpWrite != 0 {
		parts[n] = "write"
		n++
	}
	if o&OpRemove != 0 {
		parts[n] = "remove"
		n++
	}
	if o&OpRename != 0 {
		parts[n] = "rename"
		n++
	}
	if o&OpChmod != 0 {
		parts[n] = "chmod"
		n++
	}
	if o&OpOverflow != 0 {
		parts[n] = "overflow"
		n++
	}
	return strings.Join(parts[:n], "|")
}

// Event describes a filesystem change under a watched root.
type Event struct {
	// Path is the absolute, cleaned path of the affected entry, or the
	// affected directory/root when Overflow is true.
	Path string
	// Op is the bitmask of operations observed for Path.
	Op Op
	// IsDir reports whether the OS identified Path as a directory.
	// Backends populate this from native event metadata when available.
	IsDir bool
	// Overflow is true when notifications were dropped (Op also has
	// OpOverflow set). Consumers should rescan Path.
	Overflow bool
}

// Option configures a [Watcher] opened by [Open].
type Option func(*config)

type config struct {
	latency    time.Duration
	bufferSize int
	ignore     func(path string, isDir bool) bool
}

// WithLatency sets the coalescing latency hint for event delivery.
// On macOS this configures the FSEvents stream latency directly (default 50ms);
// on Linux and Windows a positive duration coalesces events for identical paths
// within that window while remaining idle when no events arrive.
func WithLatency(d time.Duration) Option {
	return func(c *config) {
		if d < 0 {
			d = 0
		}
		c.latency = d
	}
}

// WithBufferSize sets the capacity of the [Watcher.Events] buffer (default 256).
// When the buffer fills faster than the consumer drains it, dropped events are
// folded into an [OpOverflow] event for the affected root rather than blocking
// OS notification threads.
func WithBufferSize(n int) Option {
	return func(c *config) {
		if n > 0 {
			c.bufferSize = n
		}
	}
}

// WithIgnore registers a predicate that skips matching paths. Returning true
// for a directory (isDir == true) suppresses events for that directory and its
// descendants; on Linux it also avoids allocating inotify watches for the
// skipped subtree.
//
// The predicate may be invoked from a background goroutine or OS callback
// thread, so it must be safe for concurrent use and must return promptly.
func WithIgnore(fn func(path string, isDir bool) bool) Option {
	return func(c *config) {
		c.ignore = fn
	}
}

type watchedRoot struct {
	abs  string // caller-facing cleaned absolute path
	real string // symlink-resolved canonical path
}

type backend interface {
	close() error
}

// Watcher observes one or more directory trees recursively.
// Methods on Watcher are safe for concurrent use.
type Watcher struct {
	roots    []watchedRoot // watch roots, sorted longest-real-first for remapping
	ignore   func(path string, isDir bool) bool
	bufCap   int
	coalesce time.Duration

	events   chan Event
	notifyCh chan struct{}
	stopCh   chan struct{}
	fatalCh  chan struct{}
	pumpDone chan struct{}

	mu        sync.Mutex
	queue     []Event
	overflows map[string]struct{}
	closed    bool

	errMu     sync.Mutex
	fatalErr  error
	fatalOnce sync.Once

	be        backend
	stopMu    sync.Mutex
	stopAfter func() bool

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// Open starts a recursive watcher on roots and stops automatically when ctx is
// canceled or [Watcher.Close] is called. Each root must be an existing
// directory. If ctx is nil, [context.Background] is used.
func Open(ctx context.Context, roots []string, opts ...Option) (*Watcher, error) {
	if !backendSupported() {
		return nil, ErrUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg := config{
		bufferSize: defaultBufferSize,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	watched, err := normalizeRoots(roots, cfg.ignore == nil)
	if err != nil {
		return nil, err
	}

	w := &Watcher{
		roots:     watched,
		ignore:    cfg.ignore,
		bufCap:    cfg.bufferSize,
		events:    make(chan Event, cfg.bufferSize),
		notifyCh:  make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		fatalCh:   make(chan struct{}),
		pumpDone:  make(chan struct{}),
		overflows: make(map[string]struct{}),
		closeDone: make(chan struct{}),
	}
	if !backendNativeCoalesce() && cfg.latency > 0 {
		w.coalesce = cfg.latency
	}

	be, err := startBackend(w, cfg)
	if err != nil {
		return nil, err
	}
	w.be = be

	go w.pump()

	if ctx.Done() != nil {
		w.stopMu.Lock()
		w.stopAfter = context.AfterFunc(ctx, func() {
			_ = w.Close()
		})
		w.stopMu.Unlock()
	}
	return w, nil
}

// Events returns the channel on which filesystem events are delivered.
// The channel is closed once the watcher stops via [Watcher.Close], context
// cancellation, or a fatal backend error.
func (w *Watcher) Events() <-chan Event {
	return w.events
}

// Err returns the fatal backend error that terminated the watcher, if any.
// It returns nil when the watcher stopped cleanly via [Watcher.Close] or
// context cancellation.
func (w *Watcher) Err() error {
	w.errMu.Lock()
	defer w.errMu.Unlock()
	return w.fatalErr
}

// Close stops watching, releases all OS resources, and waits for all internal
// goroutines to exit and [Watcher.Events] to close. Close is safe to call
// multiple times and concurrently with context cancellation.
func (w *Watcher) Close() error {
	w.closeOnce.Do(func() {
		defer close(w.closeDone)
		w.stopMu.Lock()
		stop := w.stopAfter
		w.stopAfter = nil
		w.stopMu.Unlock()
		if stop != nil {
			stop()
		}
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()

		if w.be != nil {
			w.closeErr = w.be.close()
		}
		close(w.stopCh)
		<-w.pumpDone
	})
	<-w.closeDone
	return w.closeErr
}

// push enqueues an event without blocking the caller (safe from OS callbacks).
func (w *Watcher) push(ev Event) {
	if ev.Path == "" {
		return
	}
	if ev.Overflow {
		ev.Op |= OpOverflow
	}
	if ev.Op == 0 {
		return
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if ev.Overflow {
		w.recordOverflowLocked(ev.Path)
	} else if len(w.queue) < w.bufCap {
		w.queue = append(w.queue, ev)
	} else {
		w.recordOverflowLocked(w.rootForPath(ev.Path))
	}
	w.mu.Unlock()

	select {
	case w.notifyCh <- struct{}{}:
	default:
	}
}

func (w *Watcher) recordOverflowLocked(path string) {
	if path == "" {
		path = w.roots[0].abs
	}
	// Cap distinct overflow paths so a burst cannot grow memory unboundedly.
	if len(w.overflows) >= max(len(w.roots)*4, 16) {
		path = w.rootForPath(path)
	}
	w.overflows[path] = struct{}{}
}

func (w *Watcher) fail(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	closing := w.closed
	w.mu.Unlock()
	if closing {
		return
	}
	w.errMu.Lock()
	if w.fatalErr == nil {
		w.fatalErr = err
	}
	w.errMu.Unlock()
	w.fatalOnce.Do(func() {
		close(w.fatalCh)
	})
}

func (w *Watcher) drainQueue() ([]Event, []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var evs []Event
	if len(w.queue) > 0 {
		evs = w.queue
		w.queue = nil
	}
	var ovs []string
	if len(w.overflows) > 0 {
		ovs = make([]string, 0, len(w.overflows))
		for p := range w.overflows {
			ovs = append(ovs, p)
		}
		clear(w.overflows)
	}
	return evs, ovs
}

func (w *Watcher) pump() {
	defer close(w.pumpDone)
	defer close(w.events)

	if w.coalesce <= 0 {
		w.pumpImmediate()
		return
	}
	w.pumpCoalesced()
}

func (w *Watcher) pumpImmediate() {
	send := func(ev Event) bool {
		select {
		case w.events <- ev:
			return true
		case <-w.stopCh:
			return false
		}
	}
	flush := func() bool {
		evs, ovs := w.drainQueue()
		for _, ev := range evs {
			if !send(ev) {
				return false
			}
		}
		for _, p := range ovs {
			if !send(Event{Path: p, Op: OpOverflow, IsDir: true, Overflow: true}) {
				return false
			}
		}
		return true
	}

	for {
		if !flush() {
			return
		}
		select {
		case <-w.stopCh:
			return
		case <-w.fatalCh:
			_ = flush()
			return
		case <-w.notifyCh:
		}
	}
}

func (w *Watcher) pumpCoalesced() {
	var (
		order   []string
		pending = make(map[string]Event)
		timer   *time.Timer
		timerCh <-chan time.Time
	)
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()

	maxPending := max(w.bufCap, 1)
	shrinkThreshold := max(w.bufCap*2, 512)

	merge := func(ev Event) {
		if prev, ok := pending[ev.Path]; ok {
			prev.Op |= ev.Op
			prev.IsDir = prev.IsDir || ev.IsDir
			prev.Overflow = prev.Overflow || ev.Overflow
			pending[ev.Path] = prev
			return
		}
		// Enforce the buffer cap inside the coalescing window too, while always
		// admitting overflow events (and folding excess paths into their root's
		// overflow event) so overflow notifications can never be dropped.
		if !ev.Overflow && len(pending) >= maxPending {
			root := w.rootForPath(ev.Path)
			if prev, ok := pending[root]; ok {
				prev.Op |= OpOverflow
				prev.IsDir = true
				prev.Overflow = true
				pending[root] = prev
				return
			}
			order = append(order, root)
			pending[root] = Event{Path: root, Op: OpOverflow, IsDir: true, Overflow: true}
			return
		}
		order = append(order, ev.Path)
		pending[ev.Path] = ev
	}

	ingest := func() {
		evs, ovs := w.drainQueue()
		for _, ev := range evs {
			merge(ev)
		}
		for _, p := range ovs {
			merge(Event{Path: p, Op: OpOverflow, IsDir: true, Overflow: true})
		}
		if len(order) > 0 && timer == nil {
			timer = time.NewTimer(w.coalesce)
			timerCh = timer.C
		}
	}

	flushPending := func() bool {
		stopTimer()
		for _, p := range order {
			ev := pending[p]
			select {
			case w.events <- ev:
			case <-w.stopCh:
				return false
			}
		}
		if len(pending) > shrinkThreshold || cap(order) > shrinkThreshold {
			order = nil
			pending = make(map[string]Event)
		} else {
			order = order[:0]
			clear(pending)
		}
		return true
	}

	for {
		ingest()
		select {
		case <-w.stopCh:
			return
		case <-w.fatalCh:
			ingest()
			_ = flushPending()
			return
		case <-w.notifyCh:
		case <-timerCh:
			ingest()
			if !flushPending() {
				return
			}
		}
	}
}

// remapPath maps a canonical OS path back to the caller-provided root prefix.
func (w *Watcher) remapPath(p string) string {
	p = filepath.Clean(p)
	for _, r := range w.roots {
		if p == r.real {
			return r.abs
		}
		if hasPathPrefix(p, r.real) {
			return r.abs + p[len(r.real):]
		}
	}
	return p
}

// rootForPath returns the caller-facing root owning p (or the first root).
func (w *Watcher) rootForPath(p string) string {
	for _, r := range w.roots {
		if p == r.abs || hasPathPrefix(p, r.abs) {
			return r.abs
		}
	}
	if len(w.roots) > 0 {
		return w.roots[0].abs
	}
	return p
}

// isAncestorIgnored reports whether any ancestor directory strictly below p's
// watched root matches the configured ignore predicate (without evaluating p
// itself, allowing callers to skip os.Lstat on entries inside ignored subtrees).
func (w *Watcher) isAncestorIgnored(p string) bool {
	if w.ignore == nil {
		return false
	}
	root := ""
	for _, r := range w.roots {
		if p == r.abs {
			return false
		}
		if hasPathPrefix(p, r.abs) {
			root = r.abs
			break
		}
	}
	if root == "" {
		return false
	}
	for dir := filepath.Dir(p); dir != root && len(dir) > len(root); dir = filepath.Dir(dir) {
		if w.ignore(dir, true) {
			return true
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
	}
	return false
}

// isIgnored reports whether p or any ancestor directory strictly below its
// watched root matches the configured ignore predicate.
func (w *Watcher) isIgnored(p string, isDir bool) bool {
	if w.ignore == nil {
		return false
	}
	if w.ignore(p, isDir) {
		return true
	}
	return w.isAncestorIgnored(p)
}

func normalizeRoots(roots []string, pruneDescendants bool) ([]watchedRoot, error) {
	if len(roots) == 0 {
		return nil, errors.New("watch: no roots specified")
	}
	seen := make(map[string]struct{}, len(roots))
	out := make([]watchedRoot, 0, len(roots))
	for _, raw := range roots {
		if raw == "" {
			return nil, errors.New("watch: empty root path")
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("watch: %w", err)
		}
		abs = filepath.Clean(abs)
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("watch: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("watch: %q is not a directory", abs)
		}
		realPath := abs
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			realPath = filepath.Clean(resolved)
		}
		if _, dup := seen[realPath]; dup {
			continue
		}
		seen[realPath] = struct{}{}
		out = append(out, watchedRoot{abs: abs, real: realPath})
	}
	if pruneDescendants && len(out) > 1 {
		// Sort shortest-real-first to drop strict descendants already covered by
		// a parent root, avoiding duplicate OS streams/events.
		slices.SortFunc(out, func(a, b watchedRoot) int {
			return cmp.Or(cmp.Compare(len(a.real), len(b.real)), strings.Compare(a.real, b.real))
		})
		pruned := out[:0]
		for _, cand := range out {
			covered := false
			for _, parent := range pruned {
				if hasPathPrefix(cand.real, parent.real) {
					covered = true
					break
				}
			}
			if !covered {
				pruned = append(pruned, cand)
			}
		}
		out = pruned
	}
	// Sort longest-real-first so remapPath and rootForPath match the most
	// specific root first.
	slices.SortFunc(out, func(a, b watchedRoot) int {
		return cmp.Or(cmp.Compare(len(b.real), len(a.real)), strings.Compare(a.real, b.real))
	})
	return out, nil
}

func hasPathPrefix(p, prefix string) bool {
	if len(p) <= len(prefix) || !strings.HasPrefix(p, prefix) {
		return false
	}
	if prefix == string(filepath.Separator) || strings.HasSuffix(prefix, string(filepath.Separator)) {
		return true
	}
	return p[len(prefix)] == filepath.Separator
}
