package buildcmd

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"ekesti.dev/etch/cmd/etch/internal/appconfig"
	"ekesti.dev/etch/internal/update"
)

const (
	etchPkgPath    = "ekesti.dev/etch"
	updaterPkgPath = "ekesti.dev/etch/sys/updater"
	fetchAttempts  = 3
	fetchStall     = 30 * time.Second
	fetchTimeout   = 10 * time.Minute
)

var (
	errNotPublished = errors.New("not published")
	errStalled      = errors.New("no data")
	updateRetryWait = time.Sleep
)

func effectiveChannel(u *appconfig.UpdatesConfig, version string) string {
	if u != nil && strings.TrimSpace(u.Channel) != "" {
		return strings.TrimSpace(u.Channel)
	}
	if update.IsPrerelease(version) {
		return update.PrereleaseChannel
	}
	return update.DefaultChannel
}

func effectiveKeyring(u *appconfig.UpdatesConfig) (update.Keyring, string, error) {
	if u == nil {
		return nil, "", errors.New("updates not configured")
	}
	raw := u.RawPublicKeys()
	if len(raw) == 0 {
		return nil, "", errors.New("updates requires publicKey or publicKeys (generate one with `etch keygen`)")
	}
	ring, err := update.ParseKeyring(strings.Join(raw, ","))
	if err != nil {
		return nil, "", err
	}
	pubs := make([]ed25519.PublicKey, len(ring))
	for i, tk := range ring {
		pubs[i] = tk.Key
	}
	return ring, update.EncodeKeyring(pubs), nil
}

func updateFeedGetter(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	resp, err := updateGetContext(ctx, rawURL, 30*time.Second)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func updateFeedFor(cfg *appconfig.Config, target, channel string) string {
	u := cfg.Updates
	if u == nil {
		return ""
	}
	if u.GitHub == "" {
		res, err := update.ResolveChannelFeed(context.Background(), u.EffectiveFeed(), target, channel, updateFeedGetter)
		if err == nil {
			return res
		}
		return strings.TrimSuffix(u.EffectiveFeed(), "/") + "/" + url.PathEscape(channel) + "/" + update.ManifestName(target)
	}
	name := update.ManifestName(target)
	if u.Tagged() {
		return update.TaggedFeed(u.GitHub, u.TagPrefix, name)
	}
	return "https://github.com/" + u.GitHub + "/releases/latest/download/" + url.PathEscape(name)
}

func historyFeedFor(cfg *appconfig.Config, target, channel string) string {
	u := cfg.Updates
	if u == nil || u.GitHub != "" {
		return ""
	}
	base := cmp.Or(u.URL, u.EffectiveFeed())
	return strings.TrimSuffix(base, "/") + "/" + url.PathEscape(channel) + "/" + update.HistoryName(target)
}

func artifactURLs(cfg *appconfig.Config, version, name string) (primary string, extra []string) {
	u := cfg.Updates
	if u == nil {
		return "", nil
	}
	if u.GitHub != "" {
		tag := u.TagPrefix + version
		return "https://github.com/" + u.GitHub + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name), nil
	}
	primary = joinArtifactURL(u.EffectiveArtifacts(), version, name)
	for _, mirror := range u.Mirrors {
		extra = append(extra, joinArtifactURL(mirror, version, name))
	}
	return primary, extra
}

func joinArtifactURL(base, version, name string) string {
	if strings.Contains(base, update.VersionPlaceholder) {
		base = strings.ReplaceAll(base, update.VersionPlaceholder, url.PathEscape(version))
	}
	return strings.TrimSuffix(base, "/") + "/" + url.PathEscape(name)
}

// packageLDFlags builds the `-X ekesti.dev/etch.package*` ldflags
// injected into packaged binaries so unbundled targets (Linux) report package
// metadata and URL scheme / file association CLI dispatch matches etch.json.
func packageLDFlags(opts Options, cfg *appconfig.Config) string {
	name := inferAppName(opts, cfg)
	version := strings.TrimPrefix(strings.TrimSpace(opts.Version), "v")
	if version == "" && cfg != nil {
		version = strings.TrimPrefix(strings.TrimSpace(cfg.Version), "v")
	}
	identifier := strings.TrimSpace(opts.BundleID)
	if identifier == "" && cfg != nil {
		identifier = strings.TrimSpace(cfg.ID)
	}

	rawSchemes := opts.URLSchemes
	if len(rawSchemes) == 0 && cfg != nil {
		rawSchemes = cfg.URLSchemes
	}
	var schemes []string
	for _, s := range rawSchemes {
		s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "://"))
		if s != "" && !slices.Contains(schemes, s) {
			schemes = append(schemes, s)
		}
	}

	var exts []string
	if cfg != nil {
		for _, fa := range cfg.FileAssociations {
			for _, ext := range fa.Ext {
				ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
				if ext != "" && !slices.Contains(exts, ext) {
					exts = append(exts, ext)
				}
			}
		}
	}

	var b strings.Builder
	for _, kv := range [][2]string{
		{"packageName", name},
		{"packageVersion", version},
		{"packageIdentifier", identifier},
		{"packageURLSchemes", strings.Join(schemes, ",")},
		{"packageFileExtensions", strings.Join(exts, ",")},
	} {
		if kv[1] == "" {
			continue
		}
		b.WriteString(" -X ")
		b.WriteString(ldflagsQuote(etchPkgPath + "." + kv[0] + "=" + kv[1]))
	}
	return strings.TrimSpace(b.String())
}

// updateLDFlags builds the `-X ekesti.dev/etch/sys/updater.*` ldflags
// injected into binaries when etch.json configures "updates".
func updateLDFlags(cfg *appconfig.Config, target, version, bundleID string) (string, error) {
	if cfg == nil || cfg.Updates == nil {
		return "", nil
	}
	_, encodedKeys, err := effectiveKeyring(cfg.Updates)
	if err != nil {
		return "", err
	}
	channel := effectiveChannel(cfg.Updates, version)
	feed := cfg.Updates.EffectiveFeed()
	if cfg.Updates.GitHub != "" {
		feed = updateFeedFor(cfg, target, channel)
	}

	var b strings.Builder
	for _, kv := range [][2]string{
		{"buildFeed", feed},
		{"buildKeys", encodedKeys},
		{"buildTarget", target},
		{"buildChannel", channel},
		{"buildVersion", version},
		{"buildIdentifier", bundleID},
	} {
		if kv[1] == "" {
			continue
		}
		b.WriteString(" -X ")
		b.WriteString(ldflagsQuote(updaterPkgPath + "." + kv[0] + "=" + kv[1]))
	}
	return strings.TrimSpace(b.String()), nil
}

func ldflagsQuote(s string) string {
	switch {
	case !strings.ContainsAny(s, " \t'\"\\"):
		return s
	case !strings.Contains(s, "'"):
		return "'" + s + "'"
	default:
		esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
		return `"` + esc + `"`
	}
}

func resolveSigningKeys(cfg *appconfig.Config, flagKey string) ([]ed25519.PrivateKey, error) {
	if cfg == nil || cfg.Updates == nil {
		return nil, nil
	}
	var text string
	switch {
	case strings.TrimSpace(flagKey) != "":
		raw := strings.TrimSpace(flagKey)
		if _, err := update.ParsePrivateKeys(raw); err == nil {
			text = raw
		} else if b, rerr := readKeyFile(cfg, raw); rerr == nil {
			text = string(b)
		} else if looksLikeKeyPath(raw) || isExistingDir(cfg, raw) {
			return nil, fmt.Errorf("reading --update-key: %w", rerr)
		} else {
			text = raw
		}
	case strings.TrimSpace(os.Getenv("ETCH_UPDATER_PRIVATE_KEY")) != "":
		raw := strings.TrimSpace(os.Getenv("ETCH_UPDATER_PRIVATE_KEY"))
		if _, err := update.ParsePrivateKeys(raw); err == nil {
			text = raw
		} else if b, rerr := readKeyFile(cfg, raw); rerr == nil {
			text = string(b)
		} else if looksLikeKeyPath(raw) || isExistingDir(cfg, raw) {
			return nil, fmt.Errorf("reading ETCH_UPDATER_PRIVATE_KEY: %w", rerr)
		} else {
			text = raw
		}
	case strings.TrimSpace(cfg.Updates.PrivateKey) != "":
		b, err := readKeyFile(cfg, cfg.Updates.PrivateKey)
		if err != nil {
			return nil, err
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	keys, err := update.ParsePrivateKeys(text)
	if err != nil {
		return nil, err
	}
	ring, _, err := effectiveKeyring(cfg.Updates)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		kid := update.KeyID(k.Public().(ed25519.PublicKey))
		if !slices.ContainsFunc(ring, func(t update.TrustedKey) bool { return t.ID == kid }) {
			return nil, fmt.Errorf("update signing key %s does not match updates.publicKey/publicKeys in etch.json", kid)
		}
	}
	return keys, nil
}

func looksLikeKeyPath(p string) bool {
	if filepath.IsAbs(p) ||
		strings.HasPrefix(p, "~/") ||
		strings.HasPrefix(p, "./") ||
		strings.HasPrefix(p, "../") ||
		strings.ContainsRune(p, '\\') {
		return true
	}
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".pem")
}

func isExistingDir(cfg *appconfig.Config, p string) bool {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, rest)
		}
	}
	st, err := os.Stat(cfg.Path(p))
	return err == nil && st.IsDir()
}

func readKeyFile(cfg *appconfig.Config, p string) ([]byte, error) {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, rest)
		}
	}
	return os.ReadFile(cfg.Path(p))
}

func extractReleaseNotes(cfg *appconfig.Config, version string) (string, map[string]string, error) {
	if cfg == nil || cfg.Updates == nil {
		return "", nil, nil
	}
	name := strings.TrimSpace(cfg.Updates.Changelog)
	if name == "" {
		if st, err := os.Stat(cfg.Path("CHANGELOG.md")); err == nil && !st.IsDir() {
			name = "CHANGELOG.md"
		} else if st, err := os.Stat(cfg.Path("changelogs")); err == nil && st.IsDir() {
			name = "changelogs"
		} else {
			return "", nil, nil
		}
	}
	root := cfg.Path(name)
	info, err := os.Stat(root)
	if err != nil {
		return "", nil, err
	}
	if info.IsDir() {
		notes, err := readReleaseNotesFile(filepath.Join(root, "en.md"), filepath.Join(name, "en.md"), version)
		if err != nil {
			return "", nil, err
		}
		return notes, readLocalizedReleaseNotes(root, "", version), nil
	}
	notes, err := readReleaseNotesFile(root, name, version)
	if err != nil {
		return "", nil, err
	}
	stem := strings.TrimSuffix(filepath.Base(root), filepath.Ext(root)) + "."
	return notes, readLocalizedReleaseNotes(filepath.Dir(root), stem, version), nil
}

func readReleaseNotesFile(path, display, version string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	notes := update.ReleaseNotes(string(data), version)
	if notes == "" {
		return "", fmt.Errorf("%s has no notes for %s: add a \"## %s\" or \"### %s\" section", display, version, version, version)
	}
	return notes, nil
}

func readLocalizedReleaseNotes(dir, stemPrefix, version string) map[string]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var byLang map[string]string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") || (stemPrefix != "" && !strings.HasPrefix(name, stemPrefix)) {
			continue
		}
		lang := strings.TrimSuffix(strings.TrimPrefix(name, stemPrefix), ".md")
		if lang == "" || strings.EqualFold(lang, "en") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if notes := update.ReleaseNotes(string(data), version); notes != "" {
			if byLang == nil {
				byLang = make(map[string]string)
			}
			byLang[lang] = notes
		}
	}
	return byLang
}

// writeUpdateArtifacts writes the update archives (.tar.gz on Linux, signed
// .tar.zst + VCDIFF .delta + SignedManifest + history-<target>.json when
// updates and signing keys are configured).
func writeUpdateArtifacts(cfg *appconfig.Config, opts Options, stage, target string, entries []string) ([]string, error) {
	var keys []ed25519.PrivateKey
	var ring update.Keyring
	if cfg.Updates != nil {
		var err error
		keys, err = resolveSigningKeys(cfg, opts.UpdateKey)
		if err != nil {
			return nil, fmt.Errorf("updates: %w", err)
		}
		if len(keys) == 0 {
			fmt.Fprintf(os.Stderr, "etch build: warning: not signing update for %s: set ETCH_UPDATER_PRIVATE_KEY, --update-key, or updates.privateKey\n", target)
		} else {
			ring, _, _ = effectiveKeyring(cfg.Updates)
		}
	}

	isLinux := strings.HasPrefix(target, "linux-")
	if len(keys) == 0 && !isLinux {
		return nil, nil
	}

	var files []string
	var legacy *update.Artifact
	if isLinux {
		gzName := cfg.Slug + "-" + cfg.Version + "-" + target + ".tar.gz"
		gzPath := filepath.Join(stage, gzName)
		var signKey ed25519.PrivateKey
		if len(keys) > 0 {
			signKey = keys[0]
		}
		gzSize, gzSum, gzSig, err := writeSignedFile(gzPath, signKey, func(w io.Writer) error {
			return update.WriteTarGZ(w, stage, entries)
		})
		if err != nil {
			return nil, err
		}
		files = append(files, gzPath)
		if len(keys) > 0 {
			u, extra := artifactURLs(cfg, cfg.Version, gzName)
			legacy = &update.Artifact{URL: u, URLs: extra, Size: gzSize, SHA256: gzSum, Signature: gzSig}
		}
	}
	if len(keys) == 0 {
		return files, nil
	}

	notes, notesByLang, err := extractReleaseNotes(cfg, cfg.Version)
	if err != nil {
		return nil, err
	}

	zstName := cfg.Slug + "-" + cfg.Version + "-" + target + ".tar.zst"
	zstPath := filepath.Join(stage, zstName)
	size, sumHex, sig, err := writeSignedFile(zstPath, keys[0], func(w io.Writer) error {
		return update.WriteArchive(w, stage, entries)
	})
	if err != nil {
		return nil, err
	}
	files = append(files, zstPath)

	primaryURL, extraURLs := artifactURLs(cfg, cfg.Version, zstName)
	channel := effectiveChannel(cfg.Updates, cfg.Version)
	var minSys string
	if strings.HasPrefix(target, "darwin-") {
		minSys = cmp.Or(cfg.MacOS.MinVersion, "13.0")
	}

	// Fetch any previously published manifest to maintain monotonic Sequence
	// and reuse as delta base fallback. Propagate transient network/HTTP errors
	// so CI does not silently regress Sequence or wipe delta history.
	var prevManifest *update.Manifest
	var prevManifestURL string
	if pm, pmURL, ferr := fetchDeltaManifest(cfg, ring, target, channel); ferr == nil && pm != nil {
		prevManifest = pm
		prevManifestURL = pmURL
	} else if ferr != nil && !errors.Is(ferr, errNotPublished) {
		return nil, fmt.Errorf("fetching previous manifest for %s: %w", target, ferr)
	}

	now := time.Now().UTC()
	seq := uint64(now.Unix())
	if prevManifest != nil && prevManifest.Sequence >= seq {
		seq = prevManifest.Sequence + 1
	}

	m := update.Manifest{
		Schema:        update.SchemaVersion,
		Target:        target,
		Channel:       channel,
		Version:       cfg.Version,
		Sequence:      seq,
		Date:          now.Format(time.RFC3339),
		MinSystem:     minSys,
		Notes:         notes,
		NotesByLang:   notesByLang,
		Mirrors:       slices.Clone(cfg.Updates.Mirrors),
		LegacyArchive: legacy,
		Artifact: update.Artifact{
			URL:       primaryURL,
			URLs:      extraURLs,
			Size:      size,
			SHA256:    sumHex,
			Signature: sig,
		},
	}

	var history []update.Archive
	if n := cfg.Updates.DeltasCount(); n > 0 {
		deltas, prevHist, err := writeDeltas(cfg, keys[0], ring, stage, target, channel, entries, &m, n, prevManifest, prevManifestURL)
		if err != nil {
			return nil, err
		}
		files = append(files, deltas...)
		history = prevHist
	}

	manifestData, err := update.SignManifest(keys, &m)
	if err != nil {
		return nil, err
	}
	manifestPath := filepath.Join(stage, update.ManifestName(target))
	if err := os.WriteFile(manifestPath, manifestData, 0o644); err != nil {
		return nil, err
	}
	files = append(files, manifestPath)

	if n := cfg.Updates.DeltasCount(); n > 0 {
		newHist := append([]update.Archive{{
			Version:   cfg.Version,
			URL:       primaryURL,
			URLs:      extraURLs,
			Size:      size,
			SHA256:    sumHex,
			Signature: sig,
		}}, history...)
		if len(newHist) > n {
			newHist = newHist[:n]
		}
		histBytes, err := json.Marshal(
			update.ReleaseIndex{Target: target, Channel: channel, History: newHist},
			jsontext.WithIndent("  "),
		)
		if err != nil {
			return nil, err
		}
		histPath := filepath.Join(stage, update.HistoryName(target))
		if err := os.WriteFile(histPath, append(histBytes, '\n'), 0o644); err != nil {
			return nil, err
		}
		files = append(files, histPath)
	}
	return files, nil
}

func writeSignedFile(path string, key ed25519.PrivateKey, write func(io.Writer) error) (int64, string, string, error) {
	f, err := os.Create(path)
	if err != nil {
		return 0, "", "", err
	}
	sum := sha256.New()
	err = write(io.MultiWriter(f, sum))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return 0, "", "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, "", "", err
	}
	digest := sum.Sum(nil)
	hexSum := hex.EncodeToString(digest)
	if key == nil {
		return info.Size(), hexSum, "", nil
	}
	return info.Size(), hexSum, update.SignArtifact(key, digest), nil
}

type archiveGetter func(ctx context.Context, u string) (*http.Response, error)

func writeDeltas(
	cfg *appconfig.Config,
	key ed25519.PrivateKey,
	ring update.Keyring,
	stage, target, channel string,
	entries []string,
	m *update.Manifest,
	n int,
	prevManifest *update.Manifest,
	prevManifestURL string,
) ([]string, []update.Archive, error) {
	get := func(ctx context.Context, u string) (*http.Response, error) {
		return updateGetContext(ctx, u, 0)
	}
	bases, err := fetchDeltaBases(cfg, get, target, channel, prevManifest, prevManifestURL)
	if err != nil {
		if errors.Is(err, errNotPublished) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("fetching delta history for %s: %w", target, err)
	}

	var filtered []update.Archive
	for _, a := range bases {
		if update.Compare(a.Version, cfg.Version) < 0 &&
			!slices.ContainsFunc(filtered, func(b update.Archive) bool { return b.Version == a.Version }) {
			filtered = append(filtered, a)
		}
	}
	if len(filtered) == 0 {
		return nil, nil, nil
	}
	if len(filtered) > n {
		filtered = filtered[:n]
	}

	work, err := os.MkdirTemp(stage, ".delta-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(work)

	newDir, newEntries := stage, entries
	if strings.HasPrefix(target, "darwin-") {
		newDir, newEntries = filepath.Join(stage, entries[0]), nil
	}

	var files []string
	for i, base := range filtered {
		name := cfg.Slug + "-" + base.Version + "-to-" + cfg.Version + "-" + target + ".delta"
		deltaPath := filepath.Join(stage, name)
		d, err := buildSingleDelta(get, key, ring, base, filepath.Join(work, strconv.Itoa(i)), deltaPath, cfg.Version, newDir, newEntries)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "etch build: warning: no delta from %s for %s: %v\n", base.Version, target, err)
			continue
		case d.Size >= m.Artifact.Size:
			_ = os.Remove(deltaPath)
			continue
		}
		d.URL, d.URLs = artifactURLs(cfg, cfg.Version, name)
		m.Deltas = append(m.Deltas, d)
		files = append(files, deltaPath)
	}
	return files, filtered, nil
}

func fetchDeltaBases(
	cfg *appconfig.Config,
	get archiveGetter,
	target, channel string,
	prevManifest *update.Manifest,
	prevManifestURL string,
) ([]update.Archive, error) {
	if histURL := historyFeedFor(cfg, target, channel); histURL != "" {
		hist, err := fetchHistoryJSON(get, histURL)
		if err != nil && !errors.Is(err, errNotPublished) {
			return nil, err
		}
		if len(hist) > 0 {
			return hist, nil
		}
	}
	if prevManifest == nil {
		return nil, errNotPublished
	}
	if strings.HasSuffix(prevManifestURL, "/"+update.ManifestName(target)) {
		sib := strings.TrimSuffix(prevManifestURL, update.ManifestName(target)) + update.HistoryName(target)
		hist, err := fetchHistoryJSON(get, sib)
		if err != nil && !errors.Is(err, errNotPublished) {
			return nil, err
		}
		if len(hist) > 0 {
			return hist, nil
		}
	}
	return []update.Archive{{
		Version:   prevManifest.Version,
		URL:       prevManifest.Artifact.URL,
		URLs:      prevManifest.Artifact.URLs,
		Size:      prevManifest.Artifact.Size,
		SHA256:    prevManifest.Artifact.SHA256,
		Signature: prevManifest.Artifact.Signature,
	}}, nil
}

func fetchHistoryJSON(get archiveGetter, u string) ([]update.Archive, error) {
	resp, err := get(context.Background(), u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, update.MaxManifestSize+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", u, err)
	}
	if len(raw) > update.MaxManifestSize {
		return nil, fmt.Errorf("reading %s: history too large", u)
	}
	var idx update.ReleaseIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", u, err)
	}
	return idx.History, nil
}

func buildSingleDelta(
	get archiveGetter,
	key ed25519.PrivateKey,
	ring update.Keyring,
	base update.Archive,
	work, outPath, version, newDir string,
	newEntries []string,
) (update.Delta, error) {
	if err := os.MkdirAll(work, 0o755); err != nil {
		return update.Delta{}, err
	}
	archivePath := filepath.Join(work, "archive.tar")
	urls := base.CandidateURLs(nil)
	var fetchErr error
	for _, u := range urls {
		if err := fetchSignedArchive(get, u, base.Size, base.SHA256, base.Signature, ring, archivePath); err == nil {
			fetchErr = nil
			break
		} else {
			fetchErr = err
		}
	}
	if fetchErr != nil {
		return update.Delta{}, fetchErr
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return update.Delta{}, err
	}
	oldDir := filepath.Join(work, "app")
	err = update.ExtractArchive(f, oldDir)
	f.Close()
	if err != nil {
		return update.Delta{}, err
	}
	if newEntries == nil {
		all, _ := os.ReadDir(oldDir)
		if len(all) != 1 || !strings.HasSuffix(all[0].Name(), ".app") {
			return update.Delta{}, errors.New("previous archive holds no .app bundle")
		}
		oldDir = filepath.Join(oldDir, all[0].Name())
	}
	size, sumHex, sig, err := writeSignedFile(outPath, key, func(w io.Writer) error {
		return update.WriteDelta(w, base.Version, version, oldDir, newDir, newEntries)
	})
	if err != nil {
		_ = os.Remove(outPath)
		return update.Delta{}, err
	}
	return update.Delta{From: base.Version, Size: size, SHA256: sumHex, Signature: sig}, nil
}

func fetchManifest(feed string, ring update.Keyring) (*update.Manifest, string, error) {
	u, err := update.ResolveFeed(context.Background(), feed, updateFeedGetter)
	if errors.Is(err, update.ErrNotPublished) || errors.Is(err, errNotPublished) {
		return nil, "", errNotPublished
	}
	if err != nil {
		return nil, "", err
	}
	resp, err := updateGetContext(context.Background(), u, 30*time.Second)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, update.MaxManifestSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("reading %s: %w", u, err)
	}
	if len(raw) > update.MaxManifestSize {
		return nil, "", fmt.Errorf("reading %s: manifest too large", u)
	}
	m, err := update.VerifyManifest(ring, raw)
	if err != nil {
		return nil, "", fmt.Errorf("reading %s: %w", u, err)
	}
	return m, u, nil
}

func fetchDeltaManifest(cfg *appconfig.Config, ring update.Keyring, target, channel string) (*update.Manifest, string, error) {
	published, u, err := fetchManifest(updateFeedFor(cfg, target, channel), ring)
	if !errors.Is(err, errNotPublished) || cfg.Updates.GitHub == "" {
		return published, u, err
	}
	name := update.ManifestName(target)
	type asset struct {
		Name string `json:"name"`
	}
	const perPage, maxPages = 100, 10
	for page := 1; page <= maxPages; page++ {
		apiURL := fmt.Sprintf("%s/repos/%s/releases?per_page=%d&page=%d", update.GitHubAPI, cfg.Updates.GitHub, perPage, page)
		resp, err := updateGetContext(context.Background(), apiURL, 30*time.Second)
		if err != nil {
			return nil, "", err
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, "", fmt.Errorf("reading %s: %w", apiURL, readErr)
		}
		var releases []struct {
			TagName    string  `json:"tag_name"`
			Draft      bool    `json:"draft"`
			Prerelease bool    `json:"prerelease"`
			Assets     []asset `json:"assets"`
		}
		if err := json.Unmarshal(raw, &releases); err != nil {
			return nil, "", fmt.Errorf("decoding %s: %w", apiURL, err)
		}
		for _, r := range releases {
			v, ok := strings.CutPrefix(r.TagName, cfg.Updates.TagPrefix)
			wantPre := channel == update.PrereleaseChannel
			if r.Draft || (!wantPre && r.Prerelease) || !ok || v == "" || v[0] < '0' || v[0] > '9' || update.Compare(v, cfg.Version) >= 0 {
				continue
			}
			if !slices.ContainsFunc(r.Assets, func(a asset) bool { return a.Name == name }) {
				continue
			}
			feed := "https://github.com/" + cfg.Updates.GitHub + "/releases/download/" + url.PathEscape(r.TagName) + "/" + url.PathEscape(name)
			m, _, err := fetchManifest(feed, ring)
			if errors.Is(err, errNotPublished) {
				continue
			}
			if err != nil {
				return nil, "", err
			}
			if m.Version != "" && update.Compare(m.Version, cfg.Version) < 0 {
				return m, feed, nil
			}
		}
		if len(releases) < perPage {
			break
		}
	}
	return nil, "", errNotPublished
}

func fetchSignedArchive(get archiveGetter, u string, size int64, wantSHA256, signature string, ring update.Keyring, dst string) error {
	for attempt := 1; ; attempt++ {
		sum, retry, err := fetchArchiveOnce(get, u, size, dst)
		switch {
		case err == nil && wantSHA256 != "" && !strings.EqualFold(hex.EncodeToString(sum), wantSHA256):
			return fmt.Errorf("%s checksum mismatch", u)
		case err == nil && signature != "" && update.VerifyArtifactAny(ring, sum, signature) != nil:
			return fmt.Errorf("%s is not signed with a trusted updates key", u)
		case err == nil || !retry || attempt == fetchAttempts:
			return err
		}
		updateRetryWait(time.Duration(attempt) * time.Second)
	}
}

func fetchArchiveOnce(get archiveGetter, u string, size int64, dst string) ([]byte, bool, error) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	ctx, stop := context.WithTimeout(ctx, fetchTimeout)
	defer stop()
	resp, err := get(ctx, u)
	if err != nil {
		return nil, false, fmt.Errorf("downloading %s: %w", u, err)
	}
	defer resp.Body.Close()
	stall := time.AfterFunc(fetchStall, func() { cancel(errStalled) })
	defer stall.Stop()
	stalled := func() bool { return errors.Is(context.Cause(ctx), errStalled) }
	f, err := os.Create(dst)
	if err != nil {
		return nil, false, err
	}
	sum := sha256.New()
	body := &progressReader{r: io.LimitReader(resp.Body, size+1), progress: func() { stall.Reset(fetchStall) }}
	n, err := io.Copy(io.MultiWriter(f, sum), body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return nil, stalled() || isNetworkError(ctx, err), fmt.Errorf("downloading %s: %w", u, err)
	case n != size:
		return nil, false, fmt.Errorf("%s has %d bytes, want %d", u, n, size)
	}
	return sum.Sum(nil), false, nil
}

type progressReader struct {
	r        io.Reader
	progress func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.progress()
	}
	return n, err
}

func updateGetContext(ctx context.Context, rawURL string, timeout time.Duration) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "etch")
	if token := cmp.Or(os.Getenv("GH_TOKEN"), os.Getenv("GITHUB_TOKEN")); token != "" && req.URL.Host == "api.github.com" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := retryGet(client, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotPublished
	}
	return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
}

func retryGet(client *http.Client, req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := client.Do(req)
		switch {
		case err != nil && !isNetworkError(req.Context(), err):
			return nil, err
		case err == nil && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode/100 != 5:
			return resp, nil
		case attempt == 2:
			return resp, err
		}
		delay := time.Duration(attempt+1) * time.Second
		if resp != nil {
			after := resp.Header.Get("Retry-After")
			if seconds, perr := strconv.ParseInt(after, 10, 64); perr == nil && seconds > 0 {
				delay = max(delay, time.Duration(min(seconds, 30))*time.Second)
			} else if at, perr := http.ParseTime(after); perr == nil {
				delay = max(delay, min(time.Until(at), 30*time.Second))
			}
			resp.Body.Close()
		}
		updateRetryWait(delay)
	}
}

func isNetworkError(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return false
	}
	cause := err
	if e, ok := errors.AsType[*url.Error](err); ok {
		cause = e.Err
	}
	_, ok := errors.AsType[net.Error](cause)
	return ok || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
