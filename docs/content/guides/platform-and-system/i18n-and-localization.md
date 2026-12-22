+++
title = "Internationalization and Localization"
nav_title = "i18n and Localization"
description = "Compile-time go tool etch i18n catalogs, lazy i18n.Text and i18n.T, CLDR plurals, pure-Go formatters, pseudo-localization (en-XA, ar-XB), OS locale detection (sys/locale), and live RTL mirroring."
+++

# Internationalization and Localization

Etch ships a zero-allocation localization pipeline :badge[i18n]{variant="tip"} :badge[RTL / BiDi]{variant="info"} :badge[CGO_ENABLED=0]{variant="accent"} split across two packages: **`i18n`** for compile-time message catalogs, CLDR plurals, and pure-Go formatters, and **`sys/locale`** for OS language tracking, regional formats, and live RTL switching.

For exhaustive symbol signatures, `etch.json` i18n schema validation, formatter option fields, and `ETCH_LOCALE`/`ETCH_DIRECTION` precedence rules, see the [i18n & Locale Reference](/reference/platform/i18n-and-locale).

```lineform inspector
@title "Zero-Allocation Localization & Live RTL Pipeline"
@port_labels

@style aot { color=blue }
@style live { color=green }

col gap=2.0 align=stretch {
  build: group "Build Time (etch i18n gen)" badge="AOT" {
    row gap=1.8 align=center {
      json: box "locales/*.json" sub="ICU catalogs" use=aot detail="ICU MessageFormat source catalogs validated by etch i18n check"
      gen: box "etch i18n gen" sub="Trim plurals" fill=solid use=aot detail="Parses ICU templates at build time and strips unused CLDR plural branches"
      cat: box "catalog_gen.go" sub="Static Go tables" accent detail="Zero-alloc compiled Go functions registered via i18n.RegisterCatalog"
    }
  }
  run: group "Runtime (Zero Allocation)" badge="LIVE CASCADE" {
    row gap=1.8 align=center {
      loc: box "sys/locale" sub="OS · SetLocale · ctl" color=cyan detail="Precedence: ctl i18n > SetLocale > ETCH_LOCALE > saved > OS PreferredLanguages"
      pick: box "Catalog Lookup" sub="BCP 47 · en-XA/ar-XB" size=[9.6, 4.2] ports=[
        { id="loc", side=w, label="locale", along=0.5 },
        { id="fmt", side=e, label="msg", along=0.5 }
      ] detail="Resolves active locale, fallback chain, and built-in pseudo-locales without heap allocs"
      plur: box "CLDR Formatters" sub="Pure-Go stack buf" use=live detail="Deterministic plurals, numbers, dates, and relative time across macOS/Windows/Linux"
      rtl: box "RTL & Menus" sub="onEnvChanged" accent detail="Relabels native Role menus and mirrors Row, Grid, For, Portal, and text live"
    }
  }
}

build.json#e -> build.gen#w style=signal use=aot
build.gen#e -> build.cat#w style=signal use=aot
build.cat#s --> run.pick#n "RegisterCatalog"
run.loc#e -> run.pick.loc style=signal color=cyan
run.pick.fmt -> run.plur#w style=signal use=live
run.plur#e -> run.rtl#w style=signal use=live

@step "1. Build-time AOT compilation" focus=[build.json, build.gen, build.cat] wires=[build.json->build.gen, build.gen->build.cat] caption="etch i18n gen compiles ICU JSON catalogs into static Go tables with unused CLDR branches trimmed."
@step "2. Runtime zero-alloc lookup & live RTL" focus=[build.cat, run.loc, run.pick, run.plur, run.rtl] wires=[build.cat->run.pick, run.loc->run.pick.loc, run.pick.fmt->run.plur, run.plur->run.rtl] caption="SetLocale, OS changes, or ctl i18n resolve BCP 47 / pseudo-locales, format on the stack, and mirror RTL live."
```

## 1. Compiled Message Catalog Workflow (`etch i18n`)

Instead of parsing JSON or ICU MessageFormat strings at render time, Etch compiles `locales/*.json` into static Go functions (`catalog_gen.go`) with zero per-frame allocations.

Add an `"i18n"` block to `etch.json` (source must be a canonical non-pseudo BCP 47 tag such as `"en"` or `"zh-Hans"`, and `dir` must be a project-relative subdirectory):

```json [etch.json]
{
  "name": "MyNotes",
  "i18n": {
    "dir": "locales",
    "source": "en",
    "lookup": false
  }
}
```

- **`go tool etch dev` and `go tool etch build`** run `i18n gen` automatically unless `--no-i18n` is passed.
- **`go tool etch i18n sync`** propagates new/changed source keys to target files, tracks drift hashes in `.i18n-state.json`, and trims unused CLDR plural branches.
- **`go tool etch i18n check --strict`** validates ICU placeholders, plural categories, missing translations, and unused keys in CI.
- **`go tool etch i18n extract --scan ./internal`** harvests inline `i18n.T("...", "comment")` calls into your source JSON catalog.

::callout
+++
type = "warning"
title = "Raw go build and go test do not regenerate catalogs"
+++
After editing `locales/*.json`, run `go tool etch i18n gen` (or put `//go:generate go tool etch i18n gen` in `locales/doc.go` and run `go generate ./...`) before invoking raw `go build`, `go run`, or `go test`.
::

## 2. Typed Messages, Lazy `i18n.Text`, Plurals, and Formatters

For every key in `locales/en.json`, codegen emits a typed function (`locales.SaveButton()`), a locale-explicit accessor (`locales.In("de").SaveButton()`), and a lazy `i18n.Text` constructor (`locales.SaveButtonText()`).

**Never freeze translated strings in package-level globals or static command registries.** Store `i18n.Text` values instead so labels resolve live via `.String()` (or `.In(loc)`) whenever the user switches languages:

::code-group

```go [commands_and_extract.go]
type Command struct {
	ID    string
	Title i18n.Text
}

var commands = []Command{
	{ID: "save", Title: locales.SaveButtonText()},
	{ID: "brand", Title: i18n.Literal("Etch")}, // still pseudo-localized in en-XA / ar-XB
	{ID: "status", Title: i18n.Dynamic(func(loc string) string {
		return locales.In(loc).NoteCount(currentCount())
	})},
}

// Inside a ui.Root builder (re-evaluates automatically when c.Env().Locale changes):
ui.Text(c, commands[0].Title.String())

// Rapid prototyping before moving strings into locales/en.json:
ui.Text(c, i18n.T("Archive selected notes", "Toolbar button"))
```

```go [plurals_and_formatters.go]
// CLDR cardinal plurals (zero external deps):
switch i18n.PluralCategoryInt(loc, count) {
case i18n.PluralZero:
	label = "No items"
case i18n.PluralOne:
	label = "1 item"
default:
	label = fmt.Sprintf("%s items", i18n.FormatInt(loc, int64(count)))
}

// Deterministic pure-Go formatters (identical on macOS, Windows, Linux):
noGroup := false
year := i18n.FormatNumber("en-US", 2026, i18n.NumberOptions{
	MaxFractionDigits: 0, HasMaxFractionDigits: true, UseGrouping: &noGroup, // "2026"
})
compact := i18n.FormatNumber("ja-JP", 25000, i18n.NumberOptions{Compact: true}) // "2.5万"
stamp := i18n.FormatDate("de-DE", now, i18n.DateOptions{Skeleton: "yMMMEdHm"})  // "Mi, 15. Apr 2026, 14:30"
rel := i18n.FormatRelativeTime("en", -1, i18n.RelativeDay, i18n.RelativeTimeOptions{Auto: true}) // "yesterday"
```

::

Notice `HasMaxFractionDigits: true` when formatting zero decimal places—without it, `MaxFractionDigits: 0` falls back to the default of up to 3 decimals. Built-in date and relative-time tables cover `en`, `ja`, `zh-Hans`, `zh-Hant`, `ko`, `de`, `fr`, and `es` (falling back to English conventions for unlisted locales). See the [i18n & Locale Reference](/reference/platform/i18n-and-locale) for every formatter option and locale helper.

## 3. Live Locale Switching, RTL Mirroring, and Pseudo-Localization

Generated `catalog_gen.go` files automatically register your supported languages via `i18n.RegisterCatalog`, which updates `sys/locale`. When the user switches languages in settings, changes OS System Settings, or runs `go tool etch ctl i18n locale`, Etch cascades the change live across native chrome and every attached `ui.Root`.

### Controlling App Locale and Testing Pseudo-Locales

`locale.Locale()` reports the resolved language the app displays, while `locale.ChosenLocale()` reports the user's explicit override (or `""` when following the OS—useful to distinguish a `"System"` radio item in a language picker). `locale.SetLocale("")` restores OS following, and `locale.CurrentRegion()` exposes independent regional date/hour-cycle preferences (`FirstWeekday`, `HourCycle`).

```go [locale_switch.go]
// Follow OS preferences or persist an explicit user choice:
_ = locale.SetLocale("zh-Hans") // persisted in NSUserDefaults (macOS) or UserData/locale (Win/Linux)
_ = locale.SetLocale("")        // follow OS again

off := locale.OnLocaleChanged(func(newLocale string) {
	log.Printf("locale=%s chosen=%q rtl=%v", newLocale, locale.ChosenLocale(), locale.IsRTL())
})
defer off()
```

Verify layout resilience before hiring translators using Etch's two built-in pseudo-locales (always accepted by `SetLocale`, `ETCH_LOCALE`, and `etch ctl i18n locale` even when omitted from `SetLanguages`):

- **`en-XA` (`i18n.PseudoAccents`)** — Wraps text in `[...]`, accents ASCII characters, and expands length ~40% to immediately expose hardcoded strings, clipped labels, and missing font fallback.
- **`ar-XB` (`i18n.PseudoBidi`)** — Wraps words in Unicode bidi override markers and flips `IsRTL() == true` to expose unmirrored physical margins (`PadTRBL`) and directional icons.

```bash [i18n_dev_loop.sh]
# Live transient switching (never written to disk; beats SetLocale and ETCH_LOCALE):
go tool etch ctl i18n               # inspect active locale, RTL, languages, and catalogs
go tool etch ctl i18n locale en-XA  # test ~40% string expansion
go tool etch ctl i18n locale ar-XB  # test live RTL mirroring
go tool etch ctl i18n locale reset  # clear dev override

# Single-run environment overrides without persisting:
ETCH_LOCALE=ja ETCH_DIRECTION=rtl go run ./cmd/myapp
```

In `go tool etch dev`, press :kbd[L] to cycle supported languages plus `en-XA`/`ar-XB` and :kbd[l] to toggle LTR/RTL. In [`ui/uitest`](/guides/tooling-and-testing/testing-with-uitest), call `tv.SetRTL(true)` to verify mirrored geometry headlessly.

## Common Pitfalls

- **Freezing translated text in package variables:** Calling `locales.SaveButton()` at package init locks in the startup locale; store `locales.SaveButtonText()` (`i18n.Text`) instead.
- **Using physical `PadTRBL` for directional margins or icons:** Physical left/right padding does not mirror in RTL; use logical `PadStart`/`PadEnd` ([Layout Guide](/guides/core/layout)) and override code blocks or URLs with `.Dir(ui.DirLTR)`.
- **Omitting `HasMaxFractionDigits: true` for whole-number formatting:** `NumberOptions{MaxFractionDigits: 0}` still prints up to 3 decimals unless `HasMaxFractionDigits` is `true`.
- **Reading `sys/locale.Locale()` inside `ui.Root` instead of `c.Env().Locale`:** Direct `sys/locale` calls do not subscribe clean `ui.Memo` or `ui.For` scopes; read `c.Env()` inside UI builders.
- **Forgetting `etch i18n gen` before `go test`:** Raw Go commands compile whatever `catalog_gen.go` is currently on disk.
