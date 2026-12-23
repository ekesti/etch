// Package appconfig loads and validates declarative etch.json project
// manifests for build, icon, i18n, packaging, and dev workflows.
package appconfig

import (
	"cmp"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"ekesti.dev/etch/i18n"
)

// FileName is the standard project manifest filename looked up in the working directory.
const FileName = "etch.json"

// Config holds static application metadata read from etch.json.
type Config struct {
	Schema           string            `json:"$schema,omitempty"`
	Name             string            `json:"name,omitempty"`
	Slug             string            `json:"slug,omitempty"`
	ID               string            `json:"id,omitempty"`
	Version          string            `json:"version,omitempty"`
	Copyright        string            `json:"copyright,omitempty"`
	Publisher        string            `json:"publisher,omitempty"`
	License          string            `json:"license,omitempty"`
	Main             string            `json:"main,omitempty"`
	Out              string            `json:"out,omitempty"`
	Icon             string            `json:"icon,omitempty"`
	Resources        []string          `json:"resources,omitempty"`
	ResourcesExclude []string          `json:"resourcesExclude,omitempty"`
	URLSchemes       []string          `json:"urlSchemes,omitempty"`
	FileAssociations []FileAssociation `json:"fileAssociations,omitempty"`
	I18n             *I18nConfig       `json:"i18n,omitzero"`
	Updates          *UpdatesConfig    `json:"updates,omitzero"`
	MacOS            MacOSConfig       `json:"macos,omitzero"`
	Windows          WindowsConfig     `json:"windows,omitzero"`
	Linux            LinuxConfig       `json:"linux,omitzero"`

	root string
	file string
}

// FileAssociation describes a document file type associated with the app.
type FileAssociation struct {
	Ext      []string `json:"ext"`
	Name     string   `json:"name,omitempty"`
	MimeType string   `json:"mimeType,omitempty"`
	Role     string   `json:"role,omitempty"`
}

// I18nConfig configures message catalog compilation and localization.
type I18nConfig struct {
	Dir    string `json:"dir,omitempty"`
	Source string `json:"source,omitempty"`
	Lookup bool   `json:"lookup,omitzero"`
}

// UpdatesConfig configures signed application updates.
type UpdatesConfig struct {
	PublicKey    string   `json:"publicKey,omitempty"`
	PublicKeys   []string `json:"publicKeys,omitempty"`
	GitHub       string   `json:"github,omitempty"`
	TagPrefix    string   `json:"tagPrefix,omitempty"`
	FeedURL      string   `json:"feedUrl,omitempty"`
	URL          string   `json:"url,omitempty"`
	ArtifactsURL string   `json:"artifactsUrl,omitempty"`
	Mirrors      []string `json:"mirrors,omitempty"`
	Channel      string   `json:"channel,omitempty"`
	PrivateKey   string   `json:"privateKey,omitempty"`
	Changelog    string   `json:"changelog,omitempty"`
	Deltas       *int     `json:"deltas,omitzero"`
}

// DeltasCount returns how many earlier versions receive delta updates (default 3).
func (u *UpdatesConfig) DeltasCount() int {
	if u == nil || u.Deltas == nil {
		return 3
	}
	return *u.Deltas
}

// Tagged reports whether updates use a non-"v" GitHub release tag prefix.
func (u *UpdatesConfig) Tagged() bool {
	return u != nil && u.GitHub != "" && u.TagPrefix != "" && u.TagPrefix != "v"
}

// EffectiveFeed returns the configured manifest feed base URL.
func (u *UpdatesConfig) EffectiveFeed() string {
	if u == nil {
		return ""
	}
	return cmp.Or(u.FeedURL, u.URL)
}

// EffectiveArtifacts returns the configured artifact base URL template.
func (u *UpdatesConfig) EffectiveArtifacts() string {
	if u == nil {
		return ""
	}
	return cmp.Or(u.ArtifactsURL, u.URL, u.FeedURL)
}

// RawPublicKeys returns the configured base64 Ed25519 public key strings.
func (u *UpdatesConfig) RawPublicKeys() []string {
	if u == nil {
		return nil
	}
	var raw []string
	if k := strings.TrimSpace(u.PublicKey); k != "" {
		raw = append(raw, k)
	}
	for _, k := range u.PublicKeys {
		if k = strings.TrimSpace(k); k != "" {
			raw = append(raw, k)
		}
	}
	return raw
}

// NotarizeConfig configures Apple notarization credentials in etch.json.
type NotarizeConfig struct {
	KeychainProfile string `json:"keychainProfile,omitempty"`
	Keychain        string `json:"keychain,omitempty"`
}

// MacOSConfig configures macOS bundle metadata and packaging.
type MacOSConfig struct {
	MinVersion         string            `json:"minVersion,omitempty"`
	Icon               string            `json:"icon,omitempty"`
	SigningIdentity    string            `json:"signingIdentity,omitempty"`
	SignCommand        string            `json:"signCommand,omitempty"`
	Entitlements       string            `json:"entitlements,omitempty"`
	HelperEntitlements map[string]string `json:"helperEntitlements,omitempty"`
	InfoPlist          map[string]any    `json:"infoPlist,omitempty"`
	DMGTitle           string            `json:"dmgTitle,omitempty"`
	Category           string            `json:"category,omitempty"`
	Notarize           *NotarizeConfig   `json:"notarize,omitzero"`
}

// WindowsConfig configures Windows executable and package metadata.
type WindowsConfig struct {
	DisplayName      string `json:"displayName,omitempty"`
	InstallDirName   string `json:"installDirName,omitempty"`
	Console          bool   `json:"console,omitzero"`
	InstallerInclude string `json:"installerInclude,omitempty"`
}

// LinuxConfig configures Linux desktop entry and package metadata.
type LinuxConfig struct {
	Maintainer string   `json:"maintainer,omitempty"`
	Comment    string   `json:"comment,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Command    []string `json:"command,omitempty"`
	Formats    []string `json:"formats,omitempty"`
}

// Resource is a resolved file to copy into the packaged application bundle.
type Resource struct {
	Src     string
	RelPath string
	Mode    fs.FileMode
}

var (
	slugRe    = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	schemeRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	extRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*$`)
	commandRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

	copyrightNoise = regexp.MustCompile(`(?i)\bcopyright\b|©|\(c\)|\b\d{4}\b(\s*[-–]\s*(\d{4}\b|present\b))?|\ball rights reserved\b\.?`)
)

// Load loads etch.json from dir if present, or returns defaults when absent.
func Load(dir string) (*Config, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(abs, FileName)
	st, err := os.Stat(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			c := &Config{root: abs}
			c.ApplyDefaults()
			return c, nil
		}
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s: expected file, found directory", cfgPath)
	}
	return LoadFile(cfgPath)
}

// LoadFile loads and validates a specific etch.json manifest file.
func LoadFile(filePath string) (*Config, error) {
	absFile, err := filepath.Abs(filePath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(absFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(absFile), err)
	}
	c := &Config{
		root: filepath.Dir(absFile),
		file: absFile,
	}
	if err := json.Unmarshal(data, c, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(absFile), err)
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(absFile), err)
	}
	return c, nil
}

// HasFile reports whether an etch.json file was loaded from disk.
func (c *Config) HasFile() bool { return c != nil && c.file != "" }

// File returns the loaded manifest path, or "" if defaults were synthesized.
func (c *Config) File() string { return c.file }

// Root returns the project root directory.
func (c *Config) Root() string { return c.root }

// Path resolves a project-relative path against Root (or returns p if already abs).
func (c *Config) Path(p string) string {
	if p == "" || filepath.IsAbs(p) || c.root == "" {
		return p
	}
	return filepath.Join(c.root, filepath.FromSlash(p))
}

// ResolvePath is an alias for Path, resolving empty paths to "".
func (c *Config) ResolvePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return c.Path(p)
}

// ApplyDefaults populates missing optional fields from conventions.
func (c *Config) ApplyDefaults() {
	if strings.TrimSpace(c.Name) == "" {
		base := filepath.Base(c.root)
		if base == "" || base == "." || base == string(filepath.Separator) {
			base = "App"
		}
		c.Name = base
	}
	if strings.TrimSpace(c.Slug) == "" {
		c.Slug = Slugify(c.Name)
	}
	if strings.TrimSpace(c.ID) == "" {
		c.ID = "com.example." + strings.ReplaceAll(c.Slug, "-", "")
	}
	if strings.TrimSpace(c.Version) == "" {
		c.Version = "0.1.0"
	}
	if strings.TrimSpace(c.Main) == "" {
		c.Main = "."
	}
	if strings.TrimSpace(c.Out) == "" {
		c.Out = "dist"
	}
	if strings.TrimSpace(c.Icon) == "" {
		defIcon := filepath.Join(c.root, "resources", "icon.png")
		if st, err := os.Stat(defIcon); err == nil && !st.IsDir() {
			c.Icon = "resources/icon.png"
		}
	}
	if c.I18n != nil {
		if strings.TrimSpace(c.I18n.Dir) == "" {
			c.I18n.Dir = "locales"
		}
		if strings.TrimSpace(c.I18n.Source) == "" {
			c.I18n.Source = "en"
		}
	}
	if strings.TrimSpace(c.MacOS.MinVersion) == "" {
		c.MacOS.MinVersion = "13.0"
	}
	if strings.TrimSpace(c.MacOS.DMGTitle) == "" {
		c.MacOS.DMGTitle = c.Name
	}
	if c.Windows.DisplayName == "" {
		c.Windows.DisplayName = c.Name
	}
	if c.Updates != nil && c.Updates.TagPrefix == "" {
		c.Updates.TagPrefix = "v"
	}
}

// Validate checks manifest fields for structural and platform correctness.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("name must not be empty")
	}
	if c.Slug != "" && !slugRe.MatchString(c.Slug) {
		return fmt.Errorf("slug %q must contain lowercase ASCII letters, digits, and single hyphens", c.Slug)
	}
	for _, s := range c.URLSchemes {
		s = strings.TrimSuffix(strings.TrimSpace(s), "://")
		if !schemeRe.MatchString(s) {
			return fmt.Errorf("urlSchemes: invalid scheme %q", s)
		}
	}
	for i, fa := range c.FileAssociations {
		if len(fa.Ext) == 0 {
			return fmt.Errorf("fileAssociations[%d]: ext must not be empty", i)
		}
		for _, ext := range fa.Ext {
			if !extRe.MatchString(ext) {
				return fmt.Errorf("fileAssociations[%d]: invalid extension %q (omit leading dot)", i, ext)
			}
		}
		if fa.MimeType != "" {
			mt, params, err := mime.ParseMediaType(fa.MimeType)
			if err != nil || !strings.Contains(mt, "/") || len(params) != 0 {
				return fmt.Errorf("fileAssociations[%d].mimeType %q is not a clean type/subtype MIME type", i, fa.MimeType)
			}
			c.FileAssociations[i].MimeType = mt
		}
		if fa.Role != "" && fa.Role != "Editor" && fa.Role != "Viewer" {
			return fmt.Errorf("fileAssociations[%d].role %q must be Editor or Viewer", i, fa.Role)
		}
	}
	if c.I18n != nil {
		norm := i18n.Normalize(c.I18n.Source)
		if norm == "" || i18n.IsPseudo(norm) || norm != c.I18n.Source {
			return fmt.Errorf("i18n.source %q must be a canonical non-pseudo BCP 47 tag (e.g. en, zh-Hans)", c.I18n.Source)
		}
		cleanDir := filepath.Clean(c.I18n.Dir)
		if filepath.IsAbs(c.I18n.Dir) || cleanDir == "." || cleanDir == ".." || strings.HasPrefix(cleanDir, ".."+string(filepath.Separator)) {
			return fmt.Errorf("i18n.dir %q must be a relative subdirectory inside the project (e.g. locales)", c.I18n.Dir)
		}
	}
	if c.MacOS.Icon != "" {
		if ext := strings.ToLower(filepath.Ext(filepath.Clean(c.MacOS.Icon))); ext != ".icon" && ext != ".car" && ext != ".icns" && ext != ".png" {
			return fmt.Errorf("macos.icon %q must have extension .icon, .car, .icns, or .png", c.MacOS.Icon)
		}
	}
	for k, v := range c.MacOS.HelperEntitlements {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return fmt.Errorf("macos.helperEntitlements cannot map empty path %q to %q", k, v)
		}
	}
	for _, cmd := range c.Linux.Command {
		if !commandRe.MatchString(cmd) {
			return fmt.Errorf("linux.command %q contains invalid characters", cmd)
		}
	}
	for _, f := range c.Linux.Formats {
		if f != "tar.gz" && f != "deb" && f != "rpm" {
			return fmt.Errorf("linux.formats: unsupported format %q (supported: tar.gz, deb, rpm)", f)
		}
	}
	if c.Updates != nil {
		if err := c.Updates.Validate(); err != nil {
			return err
		}
	}
	for _, p := range c.ResourcesExclude {
		if !validExcludePattern(p) {
			return fmt.Errorf("resourcesExclude: invalid pattern %q", p)
		}
	}
	return nil
}

// PublisherName returns Publisher, or a cleaned version of Copyright, or Name.
func (c *Config) PublisherName() string {
	if p := strings.TrimSpace(c.Publisher); p != "" {
		return p
	}
	p := copyrightNoise.ReplaceAllString(c.Copyright, " ")
	p = strings.Trim(strings.Join(strings.Fields(p), " "), " ,;:-–")
	if p != "" {
		return p
	}
	return c.Name
}

// ExecutableName returns the platform executable base name derived from Name.
func (c *Config) ExecutableName() string {
	return c.Name
}

// WindowsDisplayName returns Windows.DisplayName or Name.
func (c *Config) WindowsDisplayName() string {
	if s := strings.TrimSpace(c.Windows.DisplayName); s != "" {
		return s
	}
	return c.Name
}

// InstallDirName returns Windows.InstallDirName, WindowsDisplayName, or Name.
func (c *Config) InstallDirName() string {
	if s := strings.TrimSpace(c.Windows.InstallDirName); s != "" {
		return s
	}
	return c.WindowsDisplayName()
}

// BuildsFormat reports whether Linux packaging should produce format ("deb" or "rpm").
func (l *LinuxConfig) BuildsFormat(format string) bool {
	return l.Formats == nil || slices.Contains(l.Formats, format)
}

// MimeType returns the MIME type for fa and whether it is an app-defined x- type.
func (c *Config) MimeType(fa FileAssociation) (string, bool) {
	if fa.MimeType != "" {
		_, sub, _ := strings.Cut(fa.MimeType, "/")
		return fa.MimeType, strings.HasPrefix(sub, "x-")
	}
	slug := c.Slug
	if slug == "" {
		slug = Slugify(c.Name)
	}
	if len(fa.Ext) == 0 {
		return "", false
	}
	return "application/x-" + slug + "-" + strings.ToLower(fa.Ext[0]), true
}

// Validate validates the updates configuration block.
func (u *UpdatesConfig) Validate() error {
	rawKeys := u.RawPublicKeys()
	if len(rawKeys) == 0 {
		return errors.New("updates requires publicKey or publicKeys (generate one with `etch keygen`)")
	}
	for _, raw := range rawKeys {
		tokens := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
		})
		if len(tokens) == 0 {
			return errors.New("updates publicKey must not be empty")
		}
		for _, tok := range tokens {
			b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(tok))
			if err != nil || len(b) != ed25519.PublicKeySize {
				return fmt.Errorf("updates keyring: invalid Ed25519 public key %q", tok)
			}
		}
	}
	hasFeed := u.URL != "" || u.FeedURL != ""
	hasCustom := hasFeed || u.ArtifactsURL != ""
	switch {
	case u.GitHub == "" && u.ArtifactsURL != "" && !hasFeed:
		return errors.New("updates.artifactsUrl requires updates.feedUrl or updates.url")
	case (u.GitHub == "") == !hasCustom:
		return errors.New("updates requires either github (owner/name) or url/feedUrl")
	case u.GitHub != "" && (strings.Count(u.GitHub, "/") != 1 || strings.HasPrefix(u.GitHub, "/") || strings.HasSuffix(u.GitHub, "/")):
		return fmt.Errorf("updates.github %q must be owner/name", u.GitHub)
	}
	if u.URL != "" {
		if err := validateUpdateURL("updates.url", u.URL, false); err != nil {
			return err
		}
	}
	if u.ArtifactsURL != "" {
		if err := validateUpdateURL("updates.artifactsUrl", u.ArtifactsURL, false); err != nil {
			return err
		}
	}
	if u.FeedURL != "" {
		if err := validateUpdateURL("updates.feedUrl", u.FeedURL, true); err != nil {
			return err
		}
	}
	for _, m := range u.Mirrors {
		if err := validateUpdateURL("updates.mirrors", m, false); err != nil {
			return err
		}
	}
	if u.Deltas != nil && *u.Deltas < 0 {
		return fmt.Errorf("updates.deltas %d must be non-negative", *u.Deltas)
	}
	if u.TagPrefix == "" {
		u.TagPrefix = "v"
	}
	return nil
}

func validateUpdateURL(field, raw string, allowQueryTemplate bool) error {
	p, err := url.Parse(raw)
	if err != nil || p.Host == "" {
		return fmt.Errorf("%s %q is not a valid URL", field, raw)
	}
	isHTTPS := p.Scheme == "https"
	isLocalHTTP := p.Scheme == "http" && (isLoopbackHost(p.Hostname()) || os.Getenv("ETCH_UPDATER_ALLOW_HTTP") == "1")
	if !isHTTPS && !isLocalHTTP {
		return fmt.Errorf("%s %q must use https (http is allowed only for loopback hosts)", field, raw)
	}
	if !allowQueryTemplate && strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("%s %q must not contain a query or fragment", field, raw)
	}
	if allowQueryTemplate && strings.Contains(raw, "?") && !strings.Contains(raw, "{") {
		return fmt.Errorf("%s %q has a query without template placeholders", field, raw)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DiscoverLanguages returns the catalog's configured languages (source first,
// then sorted target language tags from *.json files in i18n.dir).
func (c *Config) DiscoverLanguages() ([]string, error) {
	if c == nil || c.I18n == nil {
		return nil, nil
	}
	dir := c.Path(c.I18n.Dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	src := c.I18n.Source
	if src == "" {
		src = "en"
	}
	var targets []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		tag := strings.TrimSuffix(name, ".json")
		if tag == src || i18n.Normalize(tag) == i18n.Normalize(src) {
			continue
		}
		targets = append(targets, tag)
	}
	slices.Sort(targets)
	return append([]string{src}, targets...), nil
}

// CollectResources collects files from the convention resources/ directory
// (filtering OS/arch subdirectories for goos/goarch, .go files, and
// ResourcesExclude globs) plus explicit c.Resources entries.
func (c *Config) CollectResources(goos, goarch string) ([]Resource, error) {
	if c == nil || c.root == "" {
		return nil, nil
	}
	seen := make(map[string]Resource)
	seenArch := make(map[string]string)
	var order []string

	resRoot := filepath.Join(c.root, "resources")
	if st, err := os.Stat(resRoot); err == nil && st.IsDir() {
		err := filepath.WalkDir(resRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if p == resRoot {
				return nil
			}
			rel, err := filepath.Rel(resRoot, p)
			if err != nil {
				return err
			}
			slashRel := filepath.ToSlash(rel)

			// Handle top-level platform-scoped folders (e.g. resources/darwin, resources/linux-amd64).
			var matchedArch string
			top, rest, _ := strings.Cut(slashRel, "/")
			if platOS, platArch, isPlat := parsePlatformFolder(top); isPlat {
				if !platformMatches(platOS, platArch, goos, goarch) {
					if d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				if rest == "" {
					return nil
				}
				slashRel = rest
				matchedArch = platArch
			}

			if d.IsDir() {
				if c.isExcluded(slashRel) {
					return fs.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".go") || c.isExcluded(slashRel) {
				return nil
			}
			// Skip the default resources/icon.png if it's purely the app icon source.
			if c.Icon == "resources/icon.png" && slashRel == "icon.png" {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if goos == "darwin" && goarch == "universal" && (matchedArch == "amd64" || matchedArch == "arm64") {
				if prevArch := seenArch[slashRel]; prevArch != "" && prevArch != matchedArch && (prevArch == "amd64" || prevArch == "arm64") {
					return fmt.Errorf("darwin/universal resource collision for %q between darwin-%s and darwin-%s (place a universal artifact in resources/darwin-universal/ or use distinct filenames)", slashRel, prevArch, matchedArch)
				}
			}
			if _, ok := seen[slashRel]; !ok {
				order = append(order, slashRel)
			}
			seen[slashRel] = Resource{Src: p, RelPath: slashRel, Mode: info.Mode().Perm()}
			if matchedArch != "" {
				seenArch[slashRel] = matchedArch
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	// Explicit Resources entries are shipped whole under their base name.
	for _, entry := range c.Resources {
		src := c.Path(entry)
		info, err := os.Stat(src)
		if err != nil {
			return nil, fmt.Errorf("resource %q: %w", entry, err)
		}
		base := filepath.Base(src)
		if !info.IsDir() {
			if _, ok := seen[base]; !ok {
				order = append(order, base)
			}
			seen[base] = Resource{Src: src, RelPath: base, Mode: info.Mode().Perm()}
			continue
		}
		err = filepath.WalkDir(src, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return werr
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			destRel := path.Join(base, filepath.ToSlash(rel))
			finfo, err := d.Info()
			if err != nil {
				return err
			}
			if _, ok := seen[destRel]; !ok {
				order = append(order, destRel)
			}
			seen[destRel] = Resource{Src: p, RelPath: destRel, Mode: finfo.Mode().Perm()}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	out := make([]Resource, 0, len(order))
	for _, k := range order {
		out = append(out, seen[k])
	}
	return out, nil
}

func (c *Config) isExcluded(rel string) bool {
	for _, pat := range c.ResourcesExclude {
		if matchGlob(pat, rel) {
			return true
		}
	}
	return false
}

func validExcludePattern(pat string) bool {
	if strings.TrimSpace(pat) == "" || strings.HasPrefix(pat, "/") || strings.HasSuffix(pat, "/") || strings.Contains(pat, `\`) || strings.Contains(pat, "//") {
		return false
	}
	for _, seg := range strings.Split(pat, "/") {
		if seg == "" {
			return false
		}
		if seg == "**" {
			continue
		}
		if strings.Contains(seg, "**") {
			return false
		}
		if _, err := path.Match(seg, "x"); err != nil {
			return false
		}
	}
	return true
}

func matchGlob(pat, target string) bool {
	return matchSegments(strings.Split(pat, "/"), strings.Split(target, "/"))
}

func matchSegments(pats, segs []string) bool {
	if len(pats) == 0 {
		return len(segs) == 0
	}
	if pats[0] == "**" {
		if matchSegments(pats[1:], segs) {
			return true
		}
		return len(segs) > 0 && matchSegments(pats, segs[1:])
	}
	if len(segs) == 0 {
		return false
	}
	ok, _ := path.Match(pats[0], segs[0])
	return ok && matchSegments(pats[1:], segs[1:])
}

func parsePlatformFolder(name string) (osName, archName string, ok bool) {
	parts := strings.Split(name, "-")
	switch parts[0] {
	case "darwin", "windows", "linux":
		osName = parts[0]
	default:
		return "", "", false
	}
	if len(parts) == 1 {
		return osName, "", true
	}
	if len(parts) == 2 && (parts[1] == "amd64" || parts[1] == "arm64" || parts[1] == "universal" || parts[1] == "386") {
		return osName, parts[1], true
	}
	return "", "", false
}

func platformMatches(platOS, platArch, goos, goarch string) bool {
	if platOS != goos {
		return false
	}
	if platArch == "" {
		return true
	}
	if goos == "darwin" && goarch == "universal" {
		return platArch == "arm64" || platArch == "amd64" || platArch == "universal"
	}
	return platArch == goarch
}

// Slugify turns a display name into a lowercase ASCII hyphenated slug.
func Slugify(s string) string {
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case unicode.IsSpace(r) || r == '-' || r == '_' || r == '.':
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "app"
	}
	return out
}
