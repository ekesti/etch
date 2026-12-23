// Package localeutil provides shared BCP 47 locale normalization, CLDR parent
// resolution, RTL detection, and matching used by both sys/locale and i18n so
// their semantics never diverge.
package localeutil

import (
	"strings"

	"golang.org/x/text/language"
)

const (
	// PseudoAccents is the BCP 47 pseudo-locale for accented string expansion.
	PseudoAccents = "en-XA"
	// PseudoBidi is the BCP 47 pseudo-locale for right-to-left layout testing.
	PseudoBidi = "ar-XB"
)

// IsPseudo reports whether tag names a pseudo-locale (en-XA or ar-XB).
func IsPseudo(tag string) bool {
	return strings.EqualFold(tag, PseudoAccents) || strings.EqualFold(tag, PseudoBidi)
}

// ParseTag parses a BCP 47 or POSIX locale string into a valid language.Tag
// with a known base language subtag.
func ParseTag(s string) (language.Tag, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	switch strings.ToLower(s) {
	case "", "c", "posix":
		return language.Und, false
	}
	s = strings.ReplaceAll(s, "_", "-")
	tag, err := language.Parse(s)
	if err != nil || tag == language.Und {
		return language.Und, false
	}
	if _, conf := tag.Base(); conf == language.No {
		return language.Und, false
	}
	return tag, true
}

// Normalize canonicalizes a locale string (including POSIX tags like
// "zh_CN.UTF-8", legacy ISO aliases "iw"/"in", and pseudo locales en-XA/ar-XB)
// to a normalized BCP 47 tag, or "" if invalid or POSIX/C.
func Normalize(locale string) string {
	s := strings.TrimSpace(locale)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	if s == "" || strings.EqualFold(s, "C") || strings.EqualFold(s, "POSIX") {
		return ""
	}
	s = strings.ReplaceAll(s, "_", "-")
	if strings.EqualFold(s, PseudoAccents) {
		return PseudoAccents
	}
	if strings.EqualFold(s, PseudoBidi) {
		return PseudoBidi
	}
	tag, err := language.Parse(s)
	if err != nil || tag == language.Und {
		return ""
	}
	if _, conf := tag.Base(); conf == language.No {
		return ""
	}
	out := tag.String()
	// Upgrade legacy codes normalized inconsistently across platforms.
	switch out {
	case "iw":
		return "he"
	case "in":
		return "id"
	case "ji":
		return "yi"
	case "jw":
		return "jv"
	}
	return out
}

// Base returns the normalized base language subtag (e.g. "zh" for "zh-Hant-TW").
func Base(locale string) string {
	n := Normalize(locale)
	if n == "" {
		return ""
	}
	if i := strings.IndexByte(n, '-'); i >= 0 {
		return n[:i]
	}
	return n
}

// StripExtensions drops BCP 47 "-u-" / "-t-" / "-x-" extensions without allocating.
func StripExtensions(tag string) string {
	if len(tag) < 5 {
		return tag
	}
	for i := 0; i+2 < len(tag); i++ {
		if tag[i] == '-' && tag[i+2] == '-' {
			switch tag[i+1] | 0x20 {
			case 'u', 't', 'x':
				return tag[:i]
			}
		}
	}
	return tag
}

// Parent returns the CLDR parent locale of tag, or "" when tag is at root.
func Parent(tag string) string {
	t := StripExtensions(tag)
	if t == "" {
		return ""
	}
	// Special CLDR parent rules before generic subtag truncation.
	switch t {
	case "zh-TW", "zh-HK", "zh-MO", "zh-Hant-TW", "zh-Hant-HK", "zh-Hant-MO":
		return "zh-Hant"
	case "zh-CN", "zh-SG", "zh-MY", "zh-Hans-CN", "zh-Hans-SG", "zh-Hans-MY":
		return "zh-Hans"
	case "nb", "nn":
		return "no"
	case "en-AU", "en-CA", "en-GB", "en-HK", "en-IN", "en-NZ", "en-SG", "en-ZA":
		return "en-001"
	case "en-001":
		return "en"
	case "es-419", "es-AR", "es-CL", "es-CO", "es-MX", "es-PE", "es-US":
		if t == "es-419" {
			return "es"
		}
		return "es-419"
	case "pt-PT":
		return "pt"
	}
	lang, rest, ok := strings.Cut(t, "-")
	if !ok {
		return ""
	}
	// zh-Hant -> root (distinct script), whereas zh-Hans is default for zh.
	if len(rest) == 4 && isASCIILetters(rest) {
		if (lang == "zh" && rest == "Hant") || (lang == "sr" && rest == "Latn") || (lang == "uz" && rest == "Cyrl") {
			return ""
		}
	}
	idx := strings.LastIndexByte(t, '-')
	if idx <= 0 {
		return ""
	}
	return t[:idx]
}

func isASCIILetters(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i] | 0x20
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// IsRTL reports whether locale is written right-to-left (including ar-XB).
func IsRTL(locale string) bool {
	n := Normalize(locale)
	if n == "" {
		return false
	}
	if n == PseudoBidi {
		return true
	}
	t, err := language.Parse(n)
	if err != nil {
		return false
	}
	if s, conf := t.Script(); conf == language.Exact {
		switch s.String() {
		case "Arab", "Hebr", "Syrc", "Thaa", "Adlm", "Nkoo", "Rohg":
			return true
		case "Latn", "Cyrl", "Grek":
			return false
		}
	}
	base, _ := t.Base()
	switch base.String() {
	case "ar", "he", "fa", "ur", "ps", "sd", "ug", "yi", "ckb", "dv":
		return true
	}
	return false
}

// ResolveIndexStrict returns the index of the best matching entry in supported
// for locale using zero-allocation exact and CLDR parent-chain lookup, or -1.
func ResolveIndexStrict(locale string, supported []string) int {
	if len(supported) == 0 || locale == "" {
		return -1
	}
	for i, s := range supported {
		if s == locale {
			return i
		}
	}
	cur := StripExtensions(locale)
	if cur == locale {
		cur = Parent(cur)
	}
	for cur != "" {
		for i, s := range supported {
			if s == cur {
				return i
			}
		}
		cur = Parent(cur)
	}
	norm := Normalize(locale)
	if norm == "" || norm == locale {
		return -1
	}
	cur = StripExtensions(norm)
	for cur != "" {
		for i, s := range supported {
			if strings.EqualFold(s, cur) {
				return i
			}
		}
		cur = Parent(cur)
	}
	return -1
}

// MatchIndex returns the index of the best matching entry in supported for
// locale, using the zero-allocation ResolveIndexStrict fast path before falling
// back to x/text language.Matcher for script-equivalent tags (e.g. zh-Hans-CN
// vs zh-CN). Returns -1 if none matches.
func MatchIndex(locale string, supported []string) int {
	if idx := ResolveIndexStrict(locale, supported); idx >= 0 {
		return idx
	}
	wt, ok := ParseTag(locale)
	if !ok || len(supported) == 0 {
		return -1
	}
	var supTags []language.Tag
	supIdx := make([]int, 0, len(supported))
	for i, s := range supported {
		if t, tok := ParseTag(s); tok {
			supTags = append(supTags, t)
			supIdx = append(supIdx, i)
		}
	}
	if len(supTags) == 0 {
		return -1
	}
	matcher := language.NewMatcher(supTags)
	_, idx, conf := matcher.Match(wt)
	if conf != language.No {
		return supIdx[idx]
	}
	return -1
}

// Match returns the best matching locale from supported for preferred tags,
// or "" if none matches. Common canonical matches take a zero-allocation
// CLDR parent-chain fast path before falling back to x/text language.Matcher.
func Match(preferred, supported []string) string {
	if len(preferred) == 0 || len(supported) == 0 {
		return ""
	}
	for _, pref := range preferred {
		if idx := ResolveIndexStrict(pref, supported); idx >= 0 {
			return supported[idx]
		}
	}
	var supTags []language.Tag
	supIdx := make([]int, 0, len(supported))
	for i, s := range supported {
		if t, ok := ParseTag(s); ok {
			supTags = append(supTags, t)
			supIdx = append(supIdx, i)
		}
	}
	if len(supTags) == 0 {
		return ""
	}
	matcher := language.NewMatcher(supTags)
	for _, w := range preferred {
		wt, ok := ParseTag(w)
		if !ok {
			continue
		}
		_, idx, conf := matcher.Match(wt)
		if conf != language.No {
			return supported[supIdx[idx]]
		}
	}
	return ""
}
