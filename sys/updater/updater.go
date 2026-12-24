// Package updater implements signed, resumable, delta-capable self-updates for
// packaged Etch applications.
//
// Builds configured with an "updates" block in etch.json inject the default
// feed, Ed25519 keyring, target, channel, version, and identifier via linker
// flags. Call [Default] to use the build-configured client (which automatically
// wires into [etch.App] relaunch and quit hooks), or construct an isolated
// client with [New] for custom feeds or tests.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/logging"
	"ekesti.dev/etch/internal/os/host"
	"ekesti.dev/etch/internal/update"
	"ekesti.dev/etch/sys/paths"
)

var log = logging.New("Updater")

// Build-time metadata injected via `etch build -ldflags -X`.
var (
	buildFeed       string
	buildKeys       string
	buildTarget     string
	buildChannel    string
	buildVersion    string
	buildIdentifier string
)

// Standard release channel names.
const (
	DefaultChannel    = "release"
	PrereleaseChannel = "prerelease"
)

// Sentinel errors returned by updater operations.
var (
	// ErrDisabled is returned by Check when self-updates are not available for
	// the running build (see Client.Availability).
	ErrDisabled = errors.New("updater: self-updates are not available for this build")
	// ErrManualUpdateRequired is returned by Update.Install when the manifest
	// declares a minimum version newer than the currently running build.
	ErrManualUpdateRequired = errors.New("updater: this update requires a manual reinstall")
	// ErrRollback is returned by Check when a signed manifest reports a lower
	// sequence number than a manifest previously verified for the same feed,
	// target, and channel.
	ErrRollback = errors.New("updater: manifest sequence rollback rejected")
)

// Availability describes whether the running build can self-update and, if not,
// why self-updates are disabled.
type Availability uint8

const (
	Available Availability = iota + 1
	UnavailableUnconfigured
	UnavailableDev
	UnavailableTranslocated
	UnavailableNotBundle
	UnavailableAppImage
	UnavailableNotInstalled
	UnavailableReadOnly
)

// String returns a short human-readable name for a.
func (a Availability) String() string {
	switch a {
	case Available:
		return "available"
	case UnavailableUnconfigured:
		return "unconfigured"
	case UnavailableDev:
		return "dev"
	case UnavailableTranslocated:
		return "translocated"
	case UnavailableNotBundle:
		return "not-bundle"
	case UnavailableAppImage:
		return "appimage"
	case UnavailableNotInstalled:
		return "not-installed"
	case UnavailableReadOnly:
		return "read-only"
	default:
		return "unknown"
	}
}

// ManifestQuery describes the manifest requested by Check.
type ManifestQuery struct {
	Target  string
	Channel string
	Current string
	Locale  string
	ETag    string
}

// ManifestResult is returned by Source.Manifest.
type ManifestResult struct {
	Body        io.ReadCloser
	ETag        string
	NotModified bool
}

// CheckOptions configures an update check via Client.Check.
type CheckOptions struct {
	Channel string
	Locale  string
}

// Source supplies update manifests and asset streams to a Client.
// Every manifest is still verified against the configured Ed25519 keyring, and
// every downloaded asset is verified against its signed SHA-256 and size.
type Source interface {
	Manifest(ctx context.Context, q ManifestQuery) (ManifestResult, error)
	// Open opens url starting at offset bytes when offset > 0. partial must be
	// true only when the stream begins at offset (e.g. HTTP 206); false means
	// the stream starts at byte 0 and any partial file must be truncated.
	Open(ctx context.Context, url string, offset int64) (body io.ReadCloser, partial bool, err error)
}

// Options configures a Client created via New.
type Options struct {
	Feed           string
	PublicKeys     string
	Target         string
	DefaultChannel string
	CurrentVersion string
	Identifier     string
	CacheDir       string
	InstallTarget  string
	HTTPClient     *http.Client
	Source         Source
	IsDev          bool
}

// Client checks for, downloads, verifies, and installs application updates.
// All methods on Client are safe for concurrent use.
type Client struct {
	opts           Options
	useDefaultMeta bool

	channel atomic.Pointer[string]
	source  atomic.Pointer[Source]

	httpOnce   sync.Once
	httpClient *http.Client

	stateMu     sync.Mutex
	stateLoaded bool
	state       persistedState

	installSemOnce sync.Once
	installSem     chan struct{}

	pendingMu   sync.Mutex
	pending     *stagedUpdate
	lastSwapper *execCmdHandle

	// pidOverride lets tests substitute a dummy child PID for the macOS
	// post-exit swap helper without killing the test process.
	pidOverride atomic.Int64
}

var (
	defaultOnce sync.Once
	defaultPtr  atomic.Pointer[Client]
)

// startExe captures the executable path at startup before any in-place update
// replaces the file on Linux/Windows.
var startExe, _ = os.Executable()

func init() {
	host.UpdaterRelaunch = func(args []string) bool {
		if c := defaultPtr.Load(); c != nil {
			return c.ApplyPendingOnRelaunch(args)
		}
		return false
	}
	host.UpdaterQuit = func() {
		if c := defaultPtr.Load(); c != nil {
			c.ApplyPendingOnQuit()
		}
	}
	host.UpdaterReady = func() {
		if buildFeed == "" || buildKeys == "" {
			return
		}
		go Default().CleanLeftovers()
	}
}

// New constructs an isolated updater Client configured by opts.
func New(opts Options) *Client {
	c := &Client{opts: opts}
	if opts.Source != nil {
		s := opts.Source
		c.source.Store(&s)
	}
	return c
}

// Default returns the lazily initialized updater Client configured from the
// build's injected linker flags, etch.App metadata, and sys/paths cache dir.
// Pending updates installed via Default are automatically finalized when
// etch.App.Relaunch or etch.App.Quit runs.
func Default() *Client {
	defaultOnce.Do(func() {
		c := &Client{
			useDefaultMeta: true,
			opts: Options{
				Feed:           buildFeed,
				PublicKeys:     buildKeys,
				Target:         buildTarget,
				DefaultChannel: buildChannel,
			},
		}
		defaultPtr.Store(c)
	})
	return defaultPtr.Load()
}

// Target returns the build's update target (e.g. "darwin-arm64", "darwin-universal").
func (c *Client) Target() string {
	if c.opts.Target != "" {
		return c.opts.Target
	}
	return runtime.GOOS + "-" + runtime.GOARCH
}

// CurrentVersion returns the running application's version string.
func (c *Client) CurrentVersion() string {
	if c.opts.CurrentVersion != "" {
		return c.opts.CurrentVersion
	}
	if c.useDefaultMeta {
		if host.AppVersion != nil {
			if v := host.AppVersion(); v != "" {
				return v
			}
		}
		return buildVersion
	}
	return ""
}

func (c *Client) identifier() string {
	if c.opts.Identifier != "" {
		return c.opts.Identifier
	}
	if c.useDefaultMeta {
		if host.AppIdentifier != nil {
			if id := host.AppIdentifier(); id != "" {
				return id
			}
		}
		return buildIdentifier
	}
	return ""
}

func (c *Client) isDev() bool {
	if c.opts.IsDev {
		return true
	}
	if c.useDefaultMeta {
		if host.IsDev != nil {
			return host.IsDev()
		}
		return envIsDev()
	}
	return false
}

func envIsDev() bool {
	if os.Getenv("ETCH_DEV") == "1" {
		return true
	}
	for _, k := range []string{"ETCH_DEV_CTL", "ETCH_DEV_STATE", "ETCH_DEV_HOST"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}

// DefaultChannel returns the release channel configured for this client.
func (c *Client) DefaultChannel() string {
	if c.opts.DefaultChannel != "" {
		return c.opts.DefaultChannel
	}
	return DefaultChannel
}

// Channel returns the active update channel.
func (c *Client) Channel() string {
	if ch := c.channel.Load(); ch != nil && *ch != "" {
		return *ch
	}
	return c.DefaultChannel()
}

// SetChannel sets the active update channel (e.g. "release", "prerelease").
// An empty string restores DefaultChannel().
func (c *Client) SetChannel(ch string) {
	if ch == "" {
		c.channel.Store(nil)
		return
	}
	s := ch
	c.channel.Store(&s)
}

// SetSource replaces the client's update source with src, or restores the
// default HTTPS feed when src is nil.
func (c *Client) SetSource(src Source) {
	if src == nil {
		c.source.Store(nil)
		return
	}
	s := src
	c.source.Store(&s)
}

func (c *Client) hasSource() bool {
	return c.source.Load() != nil
}

func (c *Client) activeSource() (Source, string) {
	if s := c.source.Load(); s != nil {
		if c.opts.Feed != "" {
			return *s, fmt.Sprintf("custom:%T:%s", *s, c.opts.Feed)
		}
		return *s, fmt.Sprintf("custom:%T", *s)
	}
	return &feedSource{client: c, feed: c.opts.Feed}, "feed:" + c.opts.Feed
}

func (c *Client) acquireInstall(ctx context.Context) (func(), error) {
	c.installSemOnce.Do(func() {
		c.installSem = make(chan struct{}, 1)
	})
	select {
	case c.installSem <- struct{}{}:
		return func() { <-c.installSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Client) fallbackCacheDir() string {
	key := c.identifier()
	if key == "" {
		key = c.opts.Feed + "|" + c.Target()
	}
	sum := sha256.Sum256([]byte(key))
	tag := hex.EncodeToString(sum[:6])
	return fallbackCacheDirPath(tag)
}

func (c *Client) cacheDirPath() string {
	if c.opts.CacheDir != "" {
		return filepath.Join(c.opts.CacheDir, "updates")
	}
	if base, err := paths.Get(paths.Cache); err == nil && base != "" {
		return filepath.Join(base, "updates")
	}
	return c.fallbackCacheDir()
}

func (c *Client) cacheDir() string {
	if c.opts.CacheDir != "" {
		dir := filepath.Join(c.opts.CacheDir, "updates")
		_ = os.MkdirAll(dir, 0o755)
		return dir
	}
	if base, err := paths.Get(paths.Cache); err == nil && base != "" {
		dir := filepath.Join(base, "updates")
		if os.MkdirAll(dir, 0o755) == nil {
			return dir
		}
	}
	return ensureSecureFallbackDir(c.fallbackCacheDir())
}

func (c *Client) lastInstallErrorPath() string {
	dir := c.cacheDirPath()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "last-install-error.txt")
}

// Enabled reports whether this client can currently self-update.
func (c *Client) Enabled() bool {
	return c.Availability() == Available
}

// TakeLastInstallError returns and clears any error recorded by the post-exit
// bundle swap helper (macOS) from a previous launch attempt.
func (c *Client) TakeLastInstallError() error {
	candidates := []string{c.lastInstallErrorPath()}
	if c.opts.CacheDir == "" {
		fb := filepath.Join(c.fallbackCacheDir(), "last-install-error.txt")
		if fb != candidates[0] {
			candidates = append(candidates, fb)
		}
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		_ = os.Remove(p)
		if msg := strings.TrimSpace(string(data)); msg != "" {
			return errors.New(msg)
		}
	}
	return nil
}

// Update is a verified newer version returned by Client.Check.
type Update struct {
	Version              string
	Channel              string
	Sequence             uint64
	Notes                string
	Date                 time.Time
	RequiresManualUpdate bool
	Sources              []string

	client   *Client
	manifest update.Manifest
	keyring  update.Keyring
	source   Source
	current  string
}

// NotesFor returns localized release notes best matching locale, falling back
// to Notes.
func (up *Update) NotesFor(locale string) string {
	if up == nil {
		return ""
	}
	return up.manifest.ResolveNotes(locale)
}

// Check queries the configured feed or custom Source for an update newer than
// CurrentVersion. It persists ETags and monotonic sequence high-water marks in
// <CacheDir>/updates/state.json for conditional 304 fetches and anti-rollback
// protection. Returns (nil, nil) when the running build is already up to date
// or does not satisfy the manifest's minimum OS requirement.
func (c *Client) Check(ctx context.Context, opts CheckOptions) (*Update, error) {
	if !c.Enabled() {
		return nil, ErrDisabled
	}
	ctx, cancel := withDefaultDeadline(ctx, checkTimeout)
	defer cancel()

	src, srcKey := c.activeSource()
	ch := opts.Channel
	if ch == "" {
		ch = c.Channel()
	}
	target := c.Target()
	current := c.CurrentVersion()

	ring, err := update.ParseKeyring(c.opts.PublicKeys)
	if err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}

	cacheKey := srcKey + "|" + target + "|" + ch
	cached, hasCached := c.getStateEntry(cacheKey)

	q := ManifestQuery{
		Target:  target,
		Channel: ch,
		Current: current,
		Locale:  opts.Locale,
	}
	if hasCached && cached.ETag != "" && len(cached.RawManifest) > 0 {
		q.ETag = cached.ETag
	}

	res, err := src.Manifest(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}

	var raw []byte
	switch {
	case res.NotModified && len(cached.RawManifest) > 0:
		raw = cached.RawManifest
	case res.NotModified:
		return nil, errors.New("updater: checking for updates: server returned 304 without cached manifest")
	default:
		if res.Body == nil {
			return nil, errors.New("updater: checking for updates: empty manifest body")
		}
		raw, err = io.ReadAll(io.LimitReader(res.Body, update.MaxManifestSize+1))
		res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("updater: checking for updates: %w", err)
		}
		if len(raw) > update.MaxManifestSize {
			return nil, errors.New("updater: checking for updates: manifest too large")
		}
	}

	m, err := update.VerifyManifest(ring, raw)
	if err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}
	if target != "" && m.Target != target {
		return nil, fmt.Errorf("updater: checking for updates: manifest target %q does not match %q", m.Target, target)
	}
	if !manifestChannelAllowed(ch, m.Channel) {
		return nil, fmt.Errorf("updater: checking for updates: manifest channel %q does not match requested channel %q", m.Channel, ch)
	}

	// Anti-rollback check: once a non-zero sequence has been observed for this
	// (feed, target, channel), reject any manifest with a lower sequence.
	// Feeds that omit Sequence (0) continue to work while MaxSequence is 0.
	if err := c.checkAndRecordState(cacheKey, m.Sequence, res.ETag, raw, res.NotModified); err != nil {
		return nil, fmt.Errorf("updater: checking for updates: %w", err)
	}

	if !update.SystemSatisfied(m.MinSystem, currentOSVersion()) {
		return nil, nil
	}
	if update.Compare(m.Version, current) <= 0 {
		return nil, nil
	}

	up := &Update{
		Version:              m.Version,
		Channel:              m.Channel,
		Sequence:             m.Sequence,
		Notes:                m.ResolveNotes(opts.Locale),
		RequiresManualUpdate: m.MinVersion != "" && update.Compare(current, m.MinVersion) < 0,
		Sources:              m.Artifact.CandidateURLs(m.Mirrors, m.Version),
		client:               c,
		manifest:             *m,
		keyring:              ring,
		source:               src,
		current:              current,
	}
	up.Date, _ = time.Parse(time.RFC3339, m.Date)
	return up, nil
}

// Install downloads the delta or full archive for up across its candidate
// mirrors with HTTP Range resume, verifies its SHA-256 and size (and optional
// standalone artifact signature), and installs or stages it.
//
// On macOS, Install extracts and stages the new .app bundle next to the
// running bundle without spawning any background process; the swap occurs when
// ApplyPendingOnRelaunch or ApplyPendingOnQuit runs on exit. On Windows and
// Linux, Install swaps the application files in place and refreshes OS
// metadata.
func (up *Update) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	if up == nil || up.client == nil {
		return errors.New("updater: nil update")
	}
	if up.RequiresManualUpdate {
		return ErrManualUpdateRequired
	}
	c := up.client
	release, err := c.acquireInstall(ctx)
	if err != nil {
		return fmt.Errorf("updater: installing update: %w", err)
	}
	defer release()
	target, err := c.installTarget()
	if err != nil {
		return err
	}
	open := c.httpGetRange
	if up.source != nil {
		open = up.source.Open
	}
	if err := c.installUpdate(ctx, open, up.manifest, up.keyring, up.current, target, progress); err != nil {
		return fmt.Errorf("updater: installing update: %w", err)
	}
	// Only refresh OS-global registrations for real installations (not explicit
	// test sandbox targets).
	if c.opts.InstallTarget == "" {
		switch runtime.GOOS {
		case "linux":
			if err := update.RefreshDesktopEntry(target, filepath.Base(startExe)); err != nil {
				log.WarnContext(ctx, "could not refresh the desktop entry", "error", err)
			}
		case "windows":
			if err := update.RefreshUninstallEntry(target, c.identifier(), up.Version); err != nil {
				log.WarnContext(ctx, "could not refresh the uninstall entry", "error", err)
			}
		}
	}
	return nil
}

var checkTimeout = 30 * time.Second

func withDefaultDeadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func manifestChannelAllowed(requested, manifestChannel string) bool {
	if manifestChannel == "" || requested == "" || manifestChannel == requested {
		return true
	}
	return requested == PrereleaseChannel && manifestChannel == DefaultChannel
}

type feedSource struct {
	client *Client
	feed   string
}

func (f *feedSource) Manifest(ctx context.Context, q ManifestQuery) (ManifestResult, error) {
	feedURL, err := update.ResolveChannelFeed(ctx, f.feed, q.Target, q.Channel, f.client.httpGetPlain)
	if err != nil {
		return ManifestResult{}, err
	}
	u, err := parseHTTPSURL(feedURL)
	if err != nil {
		return ManifestResult{}, err
	}
	reqHeaders := http.Header{
		"Accept":        {"application/json"},
		"Cache-Control": {"no-cache"},
	}
	if q.ETag != "" {
		reqHeaders.Set("If-None-Match", q.ETag)
	}
	if q.Current != "" {
		reqHeaders.Set("X-Update-Current", q.Current)
	}
	if q.Target != "" {
		reqHeaders.Set("X-Update-Target", q.Target)
	}
	if q.Channel != "" {
		reqHeaders.Set("X-Update-Channel", q.Channel)
	}
	if q.Locale != "" {
		reqHeaders.Set("X-Update-Locale", q.Locale)
	}
	resp, err := f.client.httpDoWithRetries(ctx, u.String(), reqHeaders)
	if err != nil {
		return ManifestResult{}, err
	}
	if resp.StatusCode == http.StatusNotModified {
		resp.Body.Close()
		return ManifestResult{NotModified: true, ETag: resp.Header.Get("ETag")}, nil
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return ManifestResult{}, fmt.Errorf("GET %s: %s", u.Redacted(), resp.Status)
	}
	return ManifestResult{Body: resp.Body, ETag: resp.Header.Get("ETag")}, nil
}

func (f *feedSource) Open(ctx context.Context, rawURL string, offset int64) (io.ReadCloser, bool, error) {
	return f.client.httpGetRange(ctx, rawURL, offset)
}
