// Package i18n provides compiled multi-locale message support, lazy localized
// text values, CLDR plural rules, pseudo-localization, and deterministic
// date, relative-time, and number formatters.
package i18n

import (
	"slices"
	"sync"

	"ekesti.dev/etch/internal/localeutil"
	"ekesti.dev/etch/internal/os/host"
	syslocale "ekesti.dev/etch/sys/locale"
)

// Dir is the layout/reading direction of a locale.
type Dir uint8

const (
	// DirLTR lays content out left to right.
	DirLTR Dir = iota
	// DirRTL lays content out right to left.
	DirRTL
)

func (d Dir) String() string {
	if d == DirRTL {
		return "rtl"
	}
	return "ltr"
}

// CatalogInfo describes a registered compiled catalog for tooling and DevTools.
type CatalogInfo struct {
	Name      string   `json:"name"`
	Source    string   `json:"source"`
	Languages []string `json:"languages"`
	Messages  int      `json:"messages"`
}

var (
	catalogMu   sync.Mutex
	catalogList []CatalogInfo
	appLangs    []string
)

func init() {
	host.I18nStats = func() any {
		return Catalogs()
	}
}

// RegisterCatalog records metadata for a compiled message catalog and announces
// its supported languages to sys/locale. The source language of the first
// registered catalog becomes the fallback primary language.
func RegisterCatalog(name, source string, languages []string, messages int) {
	langs := make([]string, 0, len(languages)+1)
	if s := Normalize(source); s != "" {
		langs = append(langs, s)
	}
	for _, l := range languages {
		if n := Normalize(l); n != "" && !slices.Contains(langs, n) {
			langs = append(langs, n)
		}
	}

	catalogMu.Lock()
	replaced := false
	for i := range catalogList {
		if catalogList[i].Name == name {
			catalogList[i] = CatalogInfo{
				Name:      name,
				Source:    Normalize(source),
				Languages: slices.Clone(langs),
				Messages:  messages,
			}
			replaced = true
			break
		}
	}
	if !replaced {
		catalogList = append(catalogList, CatalogInfo{
			Name:      name,
			Source:    Normalize(source),
			Languages: slices.Clone(langs),
			Messages:  messages,
		})
	}
	appLangs = appLangs[:0]
	for _, cat := range catalogList {
		for _, l := range cat.Languages {
			if !slices.Contains(appLangs, l) {
				appLangs = append(appLangs, l)
			}
		}
	}
	merged := slices.Clone(appLangs)
	catalogMu.Unlock()

	if len(merged) > 0 {
		_ = syslocale.SetLanguages(merged...)
	}
}

// Catalogs returns metadata for all registered compiled catalogs.
func Catalogs() []CatalogInfo {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	out := make([]CatalogInfo, len(catalogList))
	for i, c := range catalogList {
		c.Languages = slices.Clone(c.Languages)
		out[i] = c
	}
	return out
}

// Languages returns the registered application languages in priority order.
func Languages() []string {
	catalogMu.Lock()
	if len(appLangs) > 0 {
		out := slices.Clone(appLangs)
		catalogMu.Unlock()
		return out
	}
	catalogMu.Unlock()
	return syslocale.Languages()
}

// Locale returns the active application locale from sys/locale.
func Locale() string {
	return syslocale.Locale()
}

// Normalize canonicalizes a locale string (including POSIX tags like
// "zh_CN.UTF-8", legacy ISO aliases "iw"/"in", and pseudo locales en-XA/ar-XB)
// to a normalized BCP 47 tag, or "" if invalid or POSIX/C.
func Normalize(locale string) string {
	return localeutil.Normalize(locale)
}

// Base returns the normalized base language subtag (e.g. "zh" for "zh-Hant-TW").
func Base(locale string) string {
	return localeutil.Base(locale)
}

// stripExtensions drops BCP 47 "-u-" / "-t-" / "-x-" extensions without allocating.
func stripExtensions(tag string) string {
	return localeutil.StripExtensions(tag)
}

// Parent returns the CLDR parent locale of tag, or "" when tag is at root.
func Parent(tag string) string {
	return localeutil.Parent(tag)
}

// Direction reports the layout direction for locale.
func Direction(locale string) Dir {
	if IsRTL(locale) {
		return DirRTL
	}
	return DirLTR
}

// IsRTL reports whether locale is written right-to-left (including ar-XB).
func IsRTL(locale string) bool {
	return localeutil.IsRTL(locale)
}

// Match returns the best matching locale from supported for preferred tags,
// or "" if none matches cleanly.
func Match(preferred, supported []string) string {
	return localeutil.Match(preferred, supported)
}

// ResolveIndex returns the best index in supported for locale, falling back to
// 0 (the source language) when no closer locale matches or for empty/pseudo tags.
func ResolveIndex(locale string, supported []string) int {
	if len(supported) <= 1 || locale == "" || locale == supported[0] {
		return 0
	}
	if IsPseudo(locale) {
		return 0
	}
	if idx := localeutil.MatchIndex(locale, supported); idx >= 0 {
		return idx
	}
	return 0
}

var autonyms = map[string]string{
	"en":       "English",
	"en-US":    "English (United States)",
	"en-GB":    "English (United Kingdom)",
	"en-AU":    "English (Australia)",
	"en-CA":    "English (Canada)",
	"en-XA":    "English (Pseudo-Accents)",
	"ar":       "العربية",
	"ar-XB":    "العربية (Pseudo-Bidi)",
	"bg":       "Български",
	"bn":       "বাংলা",
	"ca":       "Català",
	"cs":       "Čeština",
	"da":       "Dansk",
	"de":       "Deutsch",
	"de-AT":    "Österreichisches Deutsch",
	"de-CH":    "Schweizer Hochdeutsch",
	"el":       "Ελληνικά",
	"es":       "Español",
	"es-419":   "Español (Latinoamérica)",
	"es-MX":    "Español (México)",
	"et":       "Eesti",
	"fa":       "فارسی",
	"fi":       "Suomi",
	"fr":       "Français",
	"fr-CA":    "Français (Canada)",
	"he":       "עברית",
	"hi":       "हिन्दी",
	"hr":       "Hrvatski",
	"hu":       "Magyar",
	"id":       "Bahasa Indonesia",
	"it":       "Italiano",
	"ja":       "日本語",
	"ko":       "한국어",
	"lt":       "Lietuvių",
	"lv":       "Latviešu",
	"ms":       "Bahasa Melayu",
	"nb":       "Norsk bokmål",
	"nl":       "Nederlands",
	"nn":       "Norsk nynorsk",
	"no":       "Norsk",
	"pl":       "Polski",
	"pt":       "Português",
	"pt-BR":    "Português (Brasil)",
	"pt-PT":    "Português (Portugal)",
	"ro":       "Română",
	"ru":       "Русский",
	"sk":       "Slovenčina",
	"sl":       "Slovenščina",
	"sr":       "Српски",
	"sv":       "Svenska",
	"th":       "ไทย",
	"tr":       "Türkçe",
	"uk":       "Українська",
	"ur":       "اردو",
	"vi":       "Tiếng Việt",
	"zh":       "中文",
	"zh-Hans":  "简体中文",
	"zh-CN":    "简体中文",
	"zh-SG":    "简体中文（新加坡）",
	"zh-Hant":  "繁體中文",
	"zh-TW":    "繁體中文（台灣）",
	"zh-HK":    "繁體中文（香港）",
	"zh-Hant-TW": "繁體中文（台灣）",
	"zh-Hant-HK": "繁體中文（香港）",
}

// Autonym returns the native display name of locale (e.g. "日本語", "简体中文").
func Autonym(locale string) string {
	if s, ok := autonyms[locale]; ok {
		return s
	}
	n := stripExtensions(Normalize(locale))
	if n == "" {
		return locale
	}
	if s, ok := autonyms[n]; ok {
		return s
	}
	if p := Parent(n); p != "" {
		if s, ok := autonyms[p]; ok {
			return s
		}
	}
	if b := Base(n); b != "" {
		if s, ok := autonyms[b]; ok {
			return s
		}
	}
	return n
}
