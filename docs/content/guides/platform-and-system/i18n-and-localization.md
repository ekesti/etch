+++
title = "Internationalization and Localization"
nav_title = "i18n and Localization"
description = "Compiled zero-allocation message catalogs (etch i18n), CLDR plurals, number/date/relative-time formatting, pseudo-localization, OS locale detection (sys/locale), and live RTL switching."
+++

# Internationalization and Localization

Etch ships a zero-allocation localization pipeline :badge[i18n]{variant="tip"} :badge[RTL / BiDi]{variant="info"} (`i18n`, `sys/locale`): compile-time Go message catalogs (`go tool etch i18n`), CLDR pluralization, deterministic pure-Go formatters, OS locale tracking (`sys/locale`), pseudo-localization (`en-XA`, `ar-XB`), and live RTL mirroring.

```lineform
title "Zero-Allocation Localization & Live RTL Pipeline"

col gap=2.4 align=stretch {
  group build "Build Time (etch i18n gen)" badge="AOT" {
    row gap=2.2 align=center {
      json: box "locales/*.json" detail="ICU message source catalogs"
      gen: box "etch i18n gen" fill=solid detail="Parses ICU templates and trims unused plural forms"
      cat: box "catalog_gen.go" accent detail="Static Go tables registered via RegisterCatalog"
    }
  }
  group run "Runtime (Zero Allocation)" badge="LIVE CASCADE" {
    row gap=2 align=center {
      loc: box "sys/locale" detail="OS locale tracking or live etch ctl i18n override"
      pick: box "Catalog Lookup" detail="BCP 47 tag matching and fallback chain"
      plur: box "CLDR Plural" detail="Deterministic pure-Go plural, number, and date formatters"
      rtl: box "RTL Layout" accent detail="Re-cascades live via onEnvChanged on SetLocale"
    }
  }
}

build.json -> build.gen
build.gen -> build.cat style=signal
build.cat -> run.pick "RegisterCatalog" style=dashed
run.loc -> run.pick style=signal
run.pick -> run.plur style=signal
run.plur -> run.rtl style=signal
```

## 1. Compiled Message Catalogs (`etch i18n` + `i18n`)

Etch compiles `locales/*.json` into static Go tables so rendering never parses JSON or ICU templates per frame.

### Project Configuration (`etch.json`)

```json [etch.json]
{
  "name": "MyNotes",
  "i18n": {
    "dir": "locales",
    "source": "en",
    "lookup": true
  }
}
```

::param-field{name="i18n.dir" type="string" default="locales"}
Project-relative directory containing `<tag>.json` catalogs (e.g. `en.json`, `ja.json`, `ar.json`).
::
::param-field{name="i18n.source" type="string" required="true"}
Canonical, non-pseudo BCP 47 source language tag (e.g. `"en"`, `"zh-Hans"`).
::
::param-field{name="i18n.lookup" type="bool" default="false"}
Also generates dynamic key-lookup helpers (`FormatWith`) alongside typed message functions.
::

### CLI Workflow

| Command | Mode | Behavior |
| :--- | :--- | :--- |
| `go tool etch i18n gen` | Automatic in `dev`/`build` | Compiles `<dir>/*.json` into `<dir>/catalog_gen.go` (skip with `--no-i18n`). |
| `go tool etch i18n sync` | Manual | Syncs new/updated source keys into target files, tracks drift in `.i18n-state.json`, trims unused CLDR plural branches. |
| `go tool etch i18n check` | `--strict` for CI | Validates ICU MessageFormat placeholders, plural categories, and missing/drifted translations. |
| `go tool etch i18n extract` | `--scan ./internal` | Extracts inline `i18n.T("...", "comment")` calls into the source catalog. |

::callout
+++
type = "warning"
title = "Raw go build / go test do not regenerate catalogs"
+++
After editing `locales/*.json`, run `go tool etch i18n gen` (or `go generate ./...` with `//go:generate go tool etch i18n gen` in `locales/doc.go`) before invoking `go build`, `go run`, or `go test` directly.
::

### Generated API, `i18n.Text` and `i18n.T`

For each key in `locales/en.json` (ICU placeholders, `{count, plural, ...}`, `{kind, select, ...}`), codegen emits:
- `init()` calling `i18n.RegisterCatalog(pkg, source, langs, count)` (registers supported languages with `sys/locale`).
- `Languages() []string` and `In(locale string) Messages`.
- Per-key `SaveButton()`, `In(loc).SaveButton()`, and lazy `SaveButtonText() i18n.Text`.

Store `i18n.Text` in static metadata (menus, command registries, settings) so labels follow live locale switches:

```go [commands.go]
type Command struct {
	ID    string
	Title i18n.Text
}

var commands = []Command{
	{ID: "save", Title: locales.SaveButtonText()},
	{ID: "brand", Title: i18n.Literal("Etch")}, // still pseudo-localized in en-XA/ar-XB
	{ID: "status", Title: i18n.Dynamic(func(loc string) string {
		return locales.In(loc).NoteCount(currentCount())
	})},
}

label := cmd.Title.String()   // active locale
deLabel := cmd.Title.In("de") // explicit locale
isEmpty := cmd.Title.IsZero()
```

For prototyping before moving strings to JSON, wrap inline text with `i18n.T(source, comment...)`—it returns `source` (or its pseudo-localized form) and is picked up by `etch i18n extract`:

```go [extract_marker.go]
ui.Text(c, i18n.T("Archive selected notes", "Button in toolbar"))
```

## 2. Locale Utilities and Catalog Inspection

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `i18n.Locale` | `Locale() string` | Active app locale (delegates to `sys/locale.Locale()`). |
| `i18n.Languages` | `Languages() []string` | Registered catalog languages in priority order (else `sys/locale.Languages()`). |
| `i18n.Catalogs` | `Catalogs() []CatalogInfo` | Metadata (`Name`, `Source`, `Languages`, `Messages`) for registered catalogs. |
| `i18n.RegisterCatalog` | `RegisterCatalog(name, source string, languages []string, messages int)` | Registers metadata and merges languages into `sys/locale.SetLanguages`. |
| `i18n.Normalize` | `Normalize(locale string) string` | Canonicalizes BCP 47/POSIX tags (`"zh_CN.UTF-8"` -> `"zh-CN"`, `"iw"` -> `"he"`, preserves `en-XA`/`ar-XB`); `""` for invalid/`C`. |
| `i18n.Base` | `Base(locale string) string` | Extracts base language subtag (`"zh-Hant-TW"` -> `"zh"`). |
| `i18n.Parent` | `Parent(tag string) string` | Returns CLDR parent locale, or `""` at root. |
| `i18n.Direction` | `Direction(locale string) Dir` | Returns `i18n.DirLTR` or `i18n.DirRTL`. |
| `i18n.IsRTL` | `IsRTL(locale string) bool` | Reports RTL direction (including `"ar-XB"`). |
| `i18n.Match` | `Match(preferred, supported []string) string` | Best match from `supported` for `preferred`, or `""`. |
| `i18n.ResolveIndex` | `ResolveIndex(locale string, supported []string) int` | Best index in `supported`, falling back to `0`. |
| `i18n.Autonym` | `Autonym(locale string) string` | Native display name (`"ja"` -> `"日本語"`, `"ar"` -> `"العربية"`). |

## 3. CLDR Pluralization

Pure-Go CLDR cardinal plural rules with zero external dependencies (`PluralOther`, `PluralZero`, `PluralOne`, `PluralTwo`, `PluralFew`, `PluralMany`):

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `i18n.ParsePlural` | `ParsePlural(s string) (Plural, bool)` | Parses a canonical plural category name. |
| `i18n.PluralCategories` | `PluralCategories(locale string) []Plural` | Categories used by `locale` (e.g. `[PluralOther]` for `ja`/`zh`/`ko`, all 6 for `ar`/`cy`). |
| `i18n.PluralCategoryInt` | `PluralCategoryInt(locale string, n int) Plural` | Fast integer classification (uses `abs(n)`). |
| `i18n.PluralCategory` | `PluralCategory(locale string, n float64) Plural` | Float classification (handles rules like French `< 2` -> `PluralOne`). |

```go [plural.go]
switch i18n.PluralCategoryInt(loc, count) {
case i18n.PluralZero:
	return "No items"
case i18n.PluralOne:
	return "1 item"
default:
	return fmt.Sprintf("%s items", i18n.FormatInt(loc, int64(count)))
}
```

## 4. Number, Date and Relative-Time Formatting

All formatters are pure Go, deterministic across OSes, and use stack-allocated byte buffers.

### Number Formatting

::param-field{name="MinFractionDigits" type="int" default="0"}
Minimum decimal digits emitted.
::
::param-field{name="MaxFractionDigits" type="int" default="3 (unset)"}
Maximum decimal digits; defaults to up to 3 with trailing zeros trimmed when unset.
::
::param-field{name="HasMaxFractionDigits" type="bool" default="false"}
Required so `MaxFractionDigits: 0` means "0 decimals" rather than "use default".
::
::param-field{name="UseGrouping" type="*bool" default="nil (locale default)"}
Set to pointer-to-`false` to disable thousands separators (e.g. years).
::
::param-field{name="Compact" type="bool" default="false"}
Compact notation (`K`/`M`/`B`; `万`/`億` in `ja`/`zh-Hant`; `万`/`亿` in `zh-Hans`).
::

Non-finite floats format as `"NaN"`, `"∞"`, and `"-∞"`.

```go [format_number.go]
i18n.FormatInt("en-US", 1234567) // "1,234,567"
i18n.FormatInt("de-DE", 1234567) // "1.234.567"
i18n.FormatInt("fr-FR", 1234567) // "1\u202f234\u202f567"

noGroup := false
i18n.FormatNumber("de-DE", 1234.5, i18n.NumberOptions{
	MinFractionDigits: 2, MaxFractionDigits: 2, HasMaxFractionDigits: true,
}) // "1.234,50"
i18n.FormatNumber("en-US", 2026, i18n.NumberOptions{
	MaxFractionDigits: 0, HasMaxFractionDigits: true, UseGrouping: &noGroup,
}) // "2026"
i18n.FormatNumber("ja-JP", 25000, i18n.NumberOptions{Compact: true}) // "2.5万"
```

### Date and Time Formatting

Built-in localized tables cover `en`, `ja`, `zh-Hans`, `zh-Hant`, `ko`, `de`, `fr`, and `es` (falling back to English conventions for unlisted scripts).

::param-field{name="Date / Time" type="DateStyle" default="StyleMedium (if all zero)"}
Presets: `StyleNone`, `StyleShort`, `StyleMedium`, `StyleLong`, `StyleFull`.
::
::param-field{name="Skeleton" type="string" default=""}
CLDR skeleton (e.g. `"Hm"`, `"jm"`, `"EEEE"`, `"MMMd"`, `"yMMMEdHm"`).
::
::param-field{name="HourCycle" type="int" default="0"}
`12` or `24`; `0` uses `sys/locale.CurrentRegion().HourCycle`, else locale convention.
::

```go [format_date.go]
now := time.Date(2026, 4, 15, 14, 30, 0, 0, time.Local)
i18n.FormatDate("en-US", now, i18n.DateOptions{Date: i18n.StyleMedium, Time: i18n.StyleShort}) // "Apr 15, 2026, 2:30 PM"
i18n.FormatDate("ja-JP", now, i18n.DateOptions{Date: i18n.StyleFull})                          // "2026年4月15日水曜日"
i18n.FormatDate("de-DE", now, i18n.DateOptions{Skeleton: "yMMMEdHm"})                         // "Mi, 15. Apr 2026, 14:30"
```

### Relative Time Formatting

`i18n.FormatRelativeTime(locale, value, unit, opts)` accepts past (`< 0`) and future (`>= 0`) offsets across `RelativeSecond`, `Minute`, `Hour`, `Day`, `Week`, `Month`, and `Year`.

::param-field{name="Auto" type="bool" default="false"}
Natural phrasing for `-1`, `0`, `+1` (e.g. `"yesterday"`, `"今"`, `"la semaine prochaine"`).
::
::param-field{name="Style" type="RelativeTimeStyle" default="RelativeLong"}
Verbosity: `RelativeLong`, `RelativeShort`, or `RelativeNarrow`.
::

```go [format_relative.go]
i18n.FormatRelativeTime("en", -1, i18n.RelativeDay, i18n.RelativeTimeOptions{Auto: true})                 // "yesterday"
i18n.FormatRelativeTime("en", -5, i18n.RelativeMinute, i18n.RelativeTimeOptions{Style: i18n.RelativeShort}) // "5 min. ago"
i18n.FormatRelativeTime("de", -3, i18n.RelativeDay, i18n.RelativeTimeOptions{})                           // "vor 3 Tagen"
```

## 5. Pseudo-Localization (`en-XA` / `ar-XB`)

Accepted by `sys/locale.SetLocale` and `go tool etch ctl i18n locale` even when omitted from `SetLanguages`.

| Constant | Tag | Transformation and What It Catches |
| :--- | :--- | :--- |
| `i18n.PseudoAccents` | `"en-XA"` | Wraps in `[...]`, accents ASCII, pads ~40% length—catches hardcoded strings, clipping, and missing glyphs. |
| `i18n.PseudoBidi` | `"ar-XB"` | Wraps words in Unicode bidi markers (`RLM`/`RLO`...`PDF`/`RLM`), sets `IsRTL == true`—catches physical `PadTRBL` and unmirrored layouts. |

```go [pseudo.go]
i18n.IsPseudo("en-XA")                  // true
i18n.Pseudo(i18n.PseudoAccents, "Save") // "[Šåṽé one]"
```

## 6. OS Locale Detection and Persistence (`sys/locale`)

```go [locale.go]
_ = locale.SetLanguages("en", "de", "ja", "zh-Hans", "ar") // first tag is fallback

active := locale.Locale()                // resolved from Languages()
chosen := locale.ChosenLocale()          // explicit override, or "" (follow OS)
preferred := locale.PreferredLanguages() // OS user preference list
isRTL := locale.IsRTL()                  // true for RTL locales or ETCH_DIRECTION=rtl
region := locale.CurrentRegion()         // Region{Locale, FirstWeekday, HourCycle}

// Persisted automatically across launches (pass "" to follow OS again):
_ = locale.SetLocale("zh-Hans")

offLoc := locale.OnLocaleChanged(func(newLocale string) {
	log.Printf("locale=%s RTL=%v", newLocale, locale.IsRTL())
})
offReg := locale.OnRegionChanged(func(r locale.Region) {
	log.Printf("region=%s firstWeekday=%v hourCycle=%d", r.Locale, r.FirstWeekday, r.HourCycle)
})
defer func() { offLoc(); offReg() }()
```

:::tabs{group="os" label="Platform"}
::tab{label="macOS" value="macos"}
Reads System Settings preferred languages and regional formats (including `@rg=` overrides such as `en_US@rg=gbzzzz` -> `en-GB`); live-notifies language and region changes; persists `SetLocale` in `NSUserDefaults`.
::
::tab{label="Windows" value="windows"}
Reads Windows display languages and regional formats; live-notifies both language and region changes; persists `SetLocale` in `paths.UserData/locale`.
::
::tab{label="Linux" value="linux"}
Reads `LANGUAGE`, `LC_ALL`, `LC_MESSAGES`, `LANG` (and `LC_TIME` for region) once at startup; persists `SetLocale` in `paths.UserData/locale`.
::
:::

| Environment Variable | Behavior |
| :--- | :--- |
| `ETCH_LOCALE=<tag>` | Single-run override without persisting; wins over startup `SetLocale` calls before `App` is ready. |
| `ETCH_DIRECTION=rtl\|ltr` | Forces `locale.IsRTL()` and UI layout direction regardless of active locale. |

## 7. Live Locale and RTL Switching

When `sys/locale` changes (via `SetLocale`, OS settings, or `go tool etch ctl i18n`):

:::steps
::step{title="Menus and Dialogs"}
Updates built-in dialog buttons (`OK`, `Cancel`, `Open`, `Save`, `Select Folder`) and relabels [`sys/menu`](./menus-dialogs-and-clipboard.md) role items without a custom `Label`.
::
::step{title="ui Environment Cascade"}
Delivers `onEnvChanged` to every attached `ui.Root` with updated `c.Env().Locale` and `c.Env().RightToLeft`, invalidating the root and any clean child scopes (`ui.Memo` / `ui.For`) that read `c.Env()`.
::
::step{title="Logical Layout and Mirroring"}
`ui.Row`, [`ui.Grid`](../core/layout.md), horizontal [`ui.For`](../core/roots-scopes-and-state.md), [`Node.Portal`](../core/flyouts-and-portals.md) / [`kit/overlay`](../kit/overlays-and-focus.md), and text shaping mirror automatically. Use `PadStart` / `PadEnd` instead of `PadTRBL`, and override subtrees via `.Dir(ui.DirLTR|DirRTL|DirAuto)`.
::
:::

`go tool etch ctl i18n` applies a **transient** override (not written to disk; beats `SetLocale` and `ETCH_LOCALE`):

```bash [i18n-dev.sh]
go tool etch ctl i18n               # inspect locale, RTL, languages, catalogs
go tool etch ctl i18n locale ja     # switch live
go tool etch ctl i18n locale en-XA  # pseudo-accents
go tool etch ctl i18n locale ar-XB  # pseudo-bidi (RTL)
go tool etch ctl i18n locale reset  # clear override (reset | clear | system)
```

In `go tool etch dev`, press :kbd[L] to cycle supported languages plus `en-XA`/`ar-XB`. In [`ui/uitest`](../tooling-and-testing/testing-with-uitest.md), call `tv.SetRTL(true)`.
