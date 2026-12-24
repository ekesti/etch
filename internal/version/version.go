// Package version holds the shared Etch framework version and runtime build
// version resolution used by root package etch, cmd/etch, and CLI subcommands.
package version

import (
	"runtime/debug"
	"strings"
	"sync"
)

// ModulePath is the canonical Go module path for Etch.
const ModulePath = "ekesti.dev/etch"

// Version is the fallback Etch framework version for local/untagged builds.
const Version = "1.0.0-alpha.6"

var (
	resolvedOnce sync.Once
	resolvedVal  string
)

// Resolved returns the canonical Etch version without a leading "v".
// When built as a tagged module (e.g. via `go tool etch` or `go install @vX.Y.Z`),
// it prefers Go build info; Go pseudo-versions are compacted to `<base>+<short>`.
func Resolved() string {
	resolvedOnce.Do(func() {
		resolvedVal = resolveFromBuildInfo()
	})
	return resolvedVal
}

// String returns Resolved prefixed with "v" (e.g. "v1.0.0-alpha.6").
func String() string {
	return "v" + Resolved()
}

func resolveFromBuildInfo() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok || bi == nil {
		return Version
	}
	if bi.Main.Path == ModulePath {
		if v := formatBuildVersion(bi.Main.Version); v != "" {
			return v
		}
	}
	for _, dep := range bi.Deps {
		if dep == nil || dep.Path != ModulePath {
			continue
		}
		if dep.Replace != nil && dep.Replace.Version != "" {
			if v := formatBuildVersion(dep.Replace.Version); v != "" {
				return v
			}
		}
		if v := formatBuildVersion(dep.Version); v != "" {
			return v
		}
	}
	// Local VCS checkout fallback: keep base Version clean (and append short revision if available).
	if bi.Main.Path == ModulePath {
		if rev := vcsShortRev(bi.Settings); rev != "" {
			return Version + "+" + rev
		}
	}
	return Version
}

// formatBuildVersion normalizes a Go module version string into a concise display
// version without leading "v", returning "" for untagged/devel versions.
func formatBuildVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || v == "(devel)" || v == "v0.0.0" {
		return ""
	}
	v = strings.TrimPrefix(v, "v")
	// Compact Go pseudo-versions:
	//   0.0.0-20261223192210-cfa4d292b0b5            -> <Version>+cfa4d29
	//   1.0.0-alpha.6.0.20261223192210-cfa4d292b0b5  -> 1.0.0-alpha.6+cfa4d29
	//   1.0.1-0.20261223192210-cfa4d292b0b5          -> 1.0.1+cfa4d29
	core, metadata, _ := strings.Cut(v, "+")
	if base, hash, ok := splitPseudoVersion(core); ok {
		if base == "" || base == "0.0.0" {
			base = Version
		}
		short := base + "+" + hash[:7]
		if metadata != "" {
			short += "." + metadata
		}
		return short
	}
	return v
}

func splitPseudoVersion(v string) (base, hash string, ok bool) {
	dash := strings.LastIndexByte(v, '-')
	if dash <= 0 || dash+1 >= len(v) {
		return "", "", false
	}
	hash = v[dash+1:]
	if len(hash) < 12 || !isHexLower(hash) {
		return "", "", false
	}
	prefix := v[:dash]
	// Expect 14-digit UTC timestamp immediately preceding "-<hash>".
	if len(prefix) < 15 {
		return "", "", false
	}
	ts := prefix[len(prefix)-14:]
	if !isDigits(ts) {
		return "", "", false
	}
	rest := prefix[:len(prefix)-14]
	switch {
	case strings.HasSuffix(rest, ".0."):
		base = strings.TrimSuffix(rest, ".0.")
	case strings.HasSuffix(rest, "-0."):
		base = strings.TrimSuffix(rest, "-0.")
	case strings.HasSuffix(rest, "-"):
		base = strings.TrimSuffix(rest, "-")
	default:
		return "", "", false
	}
	return base, hash, true
}

func vcsShortRev(settings []debug.BuildSetting) string {
	for _, s := range settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			return s.Value[:7]
		}
	}
	return ""
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func isHexLower(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}
