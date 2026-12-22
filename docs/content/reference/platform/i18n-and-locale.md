+++
title = "i18n & Locale Reference"
nav_title = "i18n & Locale"
description = "Exhaustive API reference for ekesti.dev/etch/i18n, ekesti.dev/etch/sys/locale, etch.json i18n schema, CLDR plurals, pure-Go formatters, pseudo-localization, and ETCH_LOCALE / ETCH_DIRECTION."
+++

# i18n & Locale Reference

Zero-allocation compiled localization (`i18n` :badge[i18n]{variant="tip"} :badge[Pure Go]{variant="tip"}) and live OS locale/RTL tracking (`sys/locale` :badge[System]{variant="info"} :badge[RTL / BiDi]{variant="info"} :badge[Goroutine-Safe]{variant="tip"}) :badge[CGO_ENABLED=0]{variant="accent"}.

For workflows, ICU catalog authoring, and live RTL recipes, see [Internationalization and Localization Guide](/guides/platform-and-system/i18n-and-localization).

## Choosing the Right Localization Primitive

| Need | Use | Why |
| :--- | :--- | :--- |
| Static UI text rendered inside a `ui.Root` builder | Compiled catalog functions (`locales.SaveButton()`, `locales.NoteCount(n)`) | Zero runtime JSON/ICU parsing; reactive rebuild via `c.Env().Locale` on live locale switch. |
| Labels stored in package `var`s, command registries, menus, or settings | `i18n.Text` (`locales.SaveButtonText()`, `i18n.Literal`, `i18n.Dynamic`) | Resolves lazily via `.String()` or `.In(loc)` instead of freezing the startup locale. |
| Rapid prototyping of inline strings before moving to JSON | `i18n.T("Archive note", "Toolbar button")` | Returns source (or pseudo-localized form in `en-XA`/`ar-XB`); harvested by `go tool etch i18n extract`. |
| Reading active locale or RTL inside `ui.Root` | `c.Env().Locale` and `c.Env().RightToLeft` | Registers reactive scope dependency so `ui.Memo`/`ui.For` invalidate automatically on `SetLocale` or `ctl i18n`. |
| Reading/switching locale outside `ui.Root` (menus, background logic, settings UI) | `sys/locale` (`Locale`, `ChosenLocale`, `SetLocale`, `OnLocaleChanged`) | Tracks OS preferences, persists user overrides, and drives the live app-wide cascade. |
| Locale-aware integers, decimals, compact numbers, dates, and relative times | `i18n.FormatInt`, `FormatNumber`, `FormatDate`, `FormatRelativeTime` | Deterministic pure-Go formatters with stack-allocated buffers and identical output across macOS/Windows/Linux. |

---

## `etch.json` i18n Schema & Codegen Contract

`go tool etch dev` and `go tool etch build` automatically compile `<i18n.dir>/*.json` into `<i18n.dir>/catalog_gen.go` unless `--no-i18n` is passed. Raw `go build` / `go test` does **not** invoke codegen — run `go tool etch i18n gen` (or `//go:generate go tool etch i18n gen`) after editing catalog JSON files.

```json [etch.json]
{
  "i18n": {
    "dir": "locales",
    "source": "en",
    "lookup": false
  }
}
```

::param-field
+++
name = "i18n.dir"
type = "string"
lang = "go"
default = '"locales"'
+++
Project-relative subdirectory containing `<tag>.json` ICU MessageFormat catalogs (e.g. `en.json`, `ja.json`, `ar.json`). Must not be absolute, `"."`, or escape the project root (`".."`).
::

::param-field
+++
name = "i18n.source"
type = "string"
lang = "go"
required = true
+++
Canonical, non-pseudo BCP 47 source language tag (e.g. `"en"`, `"zh-Hans"`). Must equal `i18n.Normalize(source)` and must not be `en-XA` or `ar-XB`.
::

::param-field
+++
name = "i18n.lookup"
type = "bool"
lang = "go"
default = "false"
+++
When `true`, emits dynamic key-lookup helpers (`FormatWith`) alongside typed message functions.
::

### `etch i18n` Subcommands & Generated Symbols

| Command | Purpose |
| :--- | :--- |
| `go tool etch i18n gen [--dir locales] [--source en] [--pkg] [-o catalog_gen.go] [--lookup]` | Compiles `<dir>/*.json` into static Go tables (`init()` calls `i18n.RegisterCatalog`, plus `Languages()`, `In(locale) Messages`, `<Key>()`, `<Key>Text() i18n.Text`, and optional `FormatWith`). |
| `go tool etch i18n sync [--dir] [--source] [--state .i18n-state.json]` | Propagates added/changed source keys to target catalogs, records drift hashes, and trims unused CLDR plural branches. |
| `go tool etch i18n check [--dir] [--source] [--state] [--scan] [--strict]` | Validates ICU syntax, placeholder types, plural categories, missing/drifted translations, and unused keys (`--strict` fails CI). |
| `go tool etch i18n extract [--dir] [--source] [--scan .] [--state]` | Extracts inline `i18n.T("...", "comment")` calls into the source JSON catalog. |

See [`etch` CLI Reference](/reference/tooling/cli) for full CLI flags.

---

## `i18n`

`ekesti.dev/etch/i18n` · :badge[i18n]{variant="tip"} :badge[Pure Go]{variant="tip"} :badge[Goroutine-Safe]{variant="tip"}

### Full API Surface (`i18n`)

```go [i18n.go]
// Direction
type Dir uint8 // String() string -> "ltr" | "rtl"
const (
	DirLTR Dir = iota
	DirRTL
)

// Catalog registration & inspection
type CatalogInfo struct {
	Name      string   `json:"name"`
	Source    string   `json:"source"`
	Languages []string `json:"languages"`
	Messages  int      `json:"messages"`
}
func RegisterCatalog(name, source string, languages []string, messages int)
func Catalogs() []CatalogInfo

// BCP 47 locale utilities
func Locale() string                                     // delegates to sys/locale.Locale()
func Languages() []string                                // registered catalog languages (else sys/locale.Languages())
func Normalize(locale string) string                     // "zh_CN.UTF-8" -> "zh-CN", "iw" -> "he", keeps en-XA/ar-XB, "" on invalid/C
func Base(locale string) string                          // "zh-Hant-TW" -> "zh"
func Parent(tag string) string                           // CLDR parent locale, or "" at root
func Autonym(locale string) string                       // native display name ("ja" -> "日本語", "ar" -> "العربية")
func Direction(locale string) Dir                        // DirLTR or DirRTL
func IsRTL(locale string) bool                           // true for RTL scripts and ar-XB
func Match(preferred, supported []string) string         // best tag from supported, or ""
func ResolveIndex(locale string, supported []string) int // best index in supported, fallback 0

// Lazy text & inline extraction marker
func T(source string, comment ...string) string          // returns source (or pseudo form in en-XA/ar-XB)
type Text struct { /* unexported */ }
func Literal(s string) Text
func Dynamic(fn func(locale string) string) Text
func (t Text) IsZero() bool
func (t Text) String() string                            // resolves in active Locale()
func (t Text) In(locale string) string                   // resolves in explicit BCP 47 locale

// Pseudo-localization
const (
	PseudoAccents = "en-XA" // [accented + ~40% padding] -> catches hardcoded strings & clipping
	PseudoBidi    = "ar-XB" // RLM/RLO word reversal + IsRTL() == true -> catches unmirrored layouts
)
func IsPseudo(locale string) bool
func Pseudo(locale, s string) string

// CLDR cardinal plural rules
type Plural uint8 // String() -> "other" | "zero" | "one" | "two" | "few" | "many"
const (
	PluralOther Plural = iota
	PluralZero
	PluralOne
	PluralTwo
	PluralFew
	PluralMany
)
func ParsePlural(s string) (Plural, bool)
func PluralCategories(locale string) []Plural
func PluralCategoryInt(locale string, n int) Plural
func PluralCategory(locale string, n float64) Plural

// Pure-Go formatters (stack-allocated, deterministic across OSes)
func FormatInt(locale string, n int64) string
func FormatNumber(locale string, v float64, opts NumberOptions) string
func FormatDate(locale string, t time.Time, opts DateOptions) string
func FormatRelativeTime(locale string, value float64, unit RelativeTimeUnit, opts RelativeTimeOptions) string
```

### Formatter Options & Constants

#### `i18n.NumberOptions`

Non-finite floats format deterministically as `"NaN"`, `"∞"`, and `"-∞"`.

::param-field
+++
name = "MinFractionDigits"
type = "int"
lang = "go"
default = "0"
+++
Minimum fractional digits emitted.
::

::param-field
+++
name = "MaxFractionDigits"
type = "int"
lang = "go"
default = "3 (when HasMaxFractionDigits is false)"
+++
Maximum fractional digits; trailing fractional zeros are trimmed when unset.
::

::param-field
+++
name = "HasMaxFractionDigits"
type = "bool"
lang = "go"
default = "false"
+++
Must be set to `true` when `MaxFractionDigits == 0` so zero decimals is distinguished from the unset default (up to 3).
::

::param-field
+++
name = "UseGrouping"
type = "*bool"
lang = "go"
default = "nil (locale default)"
+++
Pass pointer-to-`false` to disable thousands separators (for years, IDs, port numbers).
::

::param-field
+++
name = "Compact"
type = "bool"
lang = "go"
default = "false"
+++
Enables compact notation (`K`/`M`/`B`; `万`/`億` in `ja`/`zh-Hant`; `万`/`亿` in `zh-Hans`).
::

#### `i18n.DateStyle` & `i18n.DateOptions`

Built-in localized month, weekday, and AM/PM tables cover **`en`**, **`ja`**, **`zh-Hans`**, **`zh-Hant`**, **`ko`**, **`de`**, **`fr`**, and **`es`** (unlisted locales fall back to English conventions).

```go [i18n_date_consts.go]
type DateStyle uint8
const (
	StyleNone DateStyle = iota
	StyleShort
	StyleMedium
	StyleLong
	StyleFull
)
```

::param-field
+++
name = "Date / Time"
type = "DateStyle"
lang = "go"
default = "StyleMedium (if Date, Time, and Skeleton are all zero)"
+++
Standard localized date and/or time preset (`StyleNone`, `StyleShort`, `StyleMedium`, `StyleLong`, `StyleFull`).
::

::param-field
+++
name = "Skeleton"
type = "string"
lang = "go"
default = '""'
+++
CLDR skeleton string (e.g. `"Hm"`, `"jm"`, `"EEEE"`, `"MMMd"`, `"yMMMd"`, `"yMMMEdHm"`). Takes precedence over `Date`/`Time` presets when non-empty.
::

::param-field
+++
name = "HourCycle"
type = "int"
lang = "go"
default = "0 (region / locale default)"
+++
Overrides 12-hour (`12`) or 24-hour (`24`) clock. `0` uses `sys/locale.CurrentRegion().HourCycle` when set, else the locale's built-in convention.
::

#### `i18n.RelativeTimeUnit`, `i18n.RelativeTimeStyle` & `i18n.RelativeTimeOptions`

`FormatRelativeTime` accepts negative values (past) and non-negative values (future) across the same 8 built-in locales (`en`, `ja`, `zh-Hans`, `zh-Hant`, `ko`, `de`, `fr`, `es`).

```go [i18n_relative_consts.go]
type RelativeTimeUnit uint8
const (
	RelativeSecond RelativeTimeUnit = iota
	RelativeMinute
	RelativeHour
	RelativeDay
	RelativeWeek
	RelativeMonth
	RelativeYear
)

type RelativeTimeStyle uint8
const (
	RelativeLong RelativeTimeStyle = iota
	RelativeShort
	RelativeNarrow
)
```

::param-field
+++
name = "Auto"
type = "bool"
lang = "go"
default = "false"
+++
When `true`, integer offsets `-1`, `0`, `+1` emit natural phrasing where defined (e.g. `"now"`, `"yesterday"`, `"today"`, `"tomorrow"`, `"last week"`, `"next month"`, `"昨日"`, `"la semaine prochaine"`).
::

::param-field
+++
name = "Style"
type = "RelativeTimeStyle"
lang = "go"
default = "RelativeLong"
+++
Verbosity level: `RelativeLong`, `RelativeShort`, or `RelativeNarrow`.
::

---

## `sys/locale`

`ekesti.dev/etch/sys/locale` · :badge[System]{variant="info"} :badge[Goroutine-Safe]{variant="tip"} :badge[RTL / BiDi]{variant="info"}

Tracks OS display languages, user regional format preferences, persisted app-level language overrides, and live RTL state.

### Full API Surface (`sys/locale`)

```go [sys_locale.go]
type Region struct {
	Locale       string       // regional format locale (may differ from app UI locale)
	FirstWeekday time.Weekday // user's first day of week
	HourCycle    int          // 12 or 24 (0 if unspecified)
}

func SetLanguages(tags ...string) error                // Pre-Run safe; first tag is fallback (default ["en"])
func Languages() []string                              // Pre-Run safe; app's supported tags
func Locale() string                                   // resolved tag shown by app (from Languages() or pseudo)
func ChosenLocale() string                             // explicit override tag, or "" when following OS
func PreferredLanguages() []string                     // OS user preference list (unaffected by SetLocale)
func IsRTL() bool                                      // true for RTL locale or ETCH_DIRECTION=rtl
func CurrentRegion() Region                            // OS regional formatting preferences
func SetLocale(tag string) error                       // "" restores OS follow; persists across runs; accepts en-XA/ar-XB
func OnLocaleChanged(fn func(locale string)) (off func()) // main thread
func OnRegionChanged(fn func(Region)) (off func())     // main thread
```

### OS Backend Behavior

| Platform | Preferred Languages Source | Regional Formats (`CurrentRegion`) | Live OS Change Notifications | `SetLocale` Persistence |
| :--- | :--- | :--- | :---: | :--- |
| **macOS** | System Settings preferred languages | System Settings regional formats (supports `@rg=` subtags, e.g. `en_US@rg=gbzzzz` → `en-GB`) | Yes (language + region) | `NSUserDefaults` (visible in System Settings) |
| **Windows** | Windows display languages | Windows regional formats | Yes (language + region) | `<paths.UserData>/locale` |
| **Linux** | `LANGUAGE`, then `LC_ALL`, `LC_MESSAGES`, `LANG` | `LC_TIME`, `LC_ALL`, `LANG` (read once at startup) | App-initiated (`SetLocale` / `ctl`) only | `<paths.UserData>/locale` |

### Live Cascade When Locale Changes

Whenever the active locale changes (`SetLocale`, OS preference change, or `etch ctl i18n locale`):
1. Built-in `sys/dialog` labels (`OK`, `Cancel`, `Open`, `Save`, `Select Folder`) update automatically.
2. All `sys/menu` items with a `Role` (and no custom `Label`) relabel live.
3. Every attached `ui.Root` receives `onEnvChanged` with updated `c.Env().Locale` and `c.Env().RightToLeft`, invalidating root and clean `ui.Memo`/`ui.For` scopes that read `c.Env()`.
4. Logical layout (`ui.Row`, `ui.Grid`, horizontal `ui.For`, `PadStart`/`PadEnd`, `Node.Portal`, `kit/overlay`, and text alignment/shaping) mirrors automatically unless overridden with `.Dir(ui.DirLTR|ui.DirRTL)`.

---

## Environment Variables & Override Precedence

| Variable | Valid Values | Contract |
| :--- | :--- | :--- |
| `ETCH_LOCALE` | Any valid BCP 47 tag, `en-XA`, or `ar-XB` | Single-run override; **never persisted** to `NSUserDefaults` or `paths.UserData/locale`. While set, `SetLocale` calls made **before `App.IsReady()`** are ignored (so startup code cannot clobber `ETCH_LOCALE`); post-ready `SetLocale` calls take effect for the current run only without saving. |
| `ETCH_DIRECTION` | `"rtl"` or `"ltr"` | Forces `locale.IsRTL()` and `c.Env().RightToLeft` regardless of the active locale. |

**Effective locale resolution precedence (highest to lowest):**
1. **`go tool etch ctl i18n locale <tag>`** — transient dev override (not saved to disk; cleared with `reset`).
2. **Post-ready `locale.SetLocale(tag)`** — applied immediately; persisted unless `ETCH_LOCALE` was active at launch.
3. **`ETCH_LOCALE`** — single-run override; wins over pre-ready `SetLocale` and saved preferences.
4. **Persisted `SetLocale` choice** — saved in `NSUserDefaults` (macOS) or `<paths.UserData>/locale` (Windows/Linux).
5. **OS `PreferredLanguages()`** matched against `Languages()` via `i18n.Match`.
6. **Fallback** — `Languages()[0]` (defaults to `"en"` when `SetLanguages` / `RegisterCatalog` was never called).

---

## Invariants & Anti-Patterns

- **Never forget `HasMaxFractionDigits: true` for integer-rounded decimals:** Setting `NumberOptions{MaxFractionDigits: 0}` without `HasMaxFractionDigits: true` uses the default of up to 3 decimals.
- **Never freeze translated strings in package globals:** Calling `locales.SaveButton()` in a package `var` freezes the startup locale; store `locales.SaveButtonText()` (`i18n.Text`) and call `.String()` inside builders or callbacks.
- **Never use physical `PadTRBL` for directional UI margins/insets:** Physical left/right padding does not mirror under `ar-XB` or RTL locales — use `PadStart` / `PadEnd` ([Layout Reference](/reference/core/layout)).
- **Do not pass pseudo-locales as `i18n.source` in `etch.json`:** `en-XA` and `ar-XB` are runtime test locales only (`etch.json` validation rejects them as `source`); they are always accepted by `locale.SetLocale` and `ctl i18n locale` even when omitted from `SetLanguages`.
- **Beware calling `locale.Locale()` / `ChosenLocale()` from a background goroutine before `App.Run()`:** Off the main thread, `ChosenLocale` and `Locale` synchronize with the main thread and wait for `Run` when initialized. Call `SetLanguages` before `Run` (pre-`Run` safe) and read active locale inside `WhenReady` or `c.Env()`.

## Verification Hooks (`etch ctl` & `ui/uitest`)

- **Live inspection & transient switching:**
  - `go tool etch ctl i18n` — inspects active `locale`, `dev_override`, `pseudo`, `supported_languages`, and registered `catalogs`.
  - `go tool etch ctl i18n locale ja` / `en-XA` / `ar-XB` / `reset` — switches locale live without writing to disk.
  - `go tool etch ctl env rtl on|off|reset` — toggles RTL mirroring independently of locale.
  - In `go tool etch dev`, press :kbd[L] to cycle supported locales + `en-XA`/`ar-XB` and :kbd[l] to toggle LTR/RTL. See [`etch ctl` Reference](/reference/tooling/ctl).
- **CI & headless testing:**
  - Run `go tool etch i18n check --strict` in CI to catch broken ICU placeholders, missing plural categories, and stale translations.
  - In [`ui/uitest`](/reference/tooling/uitest), test RTL layout mirroring with `tv.SetRTL(true)` (or `tv.OverrideEnv(...)`) and verify no layout clipping with `tv.AssertNoDevWarnings()`.
