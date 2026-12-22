+++
title = "CLI Reference (etch)"
nav_title = "CLI Reference"
description = "Complete reference for all 13 cmd/etch subcommands, etch.json project manifest schema, OS bundle layouts, signed auto-updates, CI/CD runner matrix, and every ETCH_* environment variable."
+++

# CLI Reference (`etch`)

`ekesti.dev/etch/cmd/etch` · :badge[CGO_ENABLED=0]{variant="accent"} :badge[13 Commands]{variant="info"} :badge[Stable 1.x]{variant="tip"}

Pure-Go CLI for dev watching, live control-plane probing, trace export/test generation, AOT WGSL shader and ICU i18n codegen, cross-OS app bundling, code signing, Apple notarization, and release packaging.

## Installing the CLI

Pin `cmd/etch` as a project-scoped Go tool in `go.mod` so local shells, `//go:generate`, and CI share one version:

```bash [install.sh]
go get -tool ekesti.dev/etch/cmd/etch
go tool etch version # etch v0.10.0 (darwin/arm64) — or tagged module version
```

::callout
+++
type = "note"
title = "Global install fallback"
+++
Outside a Go module, install globally with `go install ekesti.dev/etch/cmd/etch@latest`. Inside repositories, prefer `go tool etch`.
::

### Global Flags, Flag Normalization, and Exit Codes

```text
go tool etch [global-flags] <command> [command-flags] [args...]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--no-color` | `false` | Disable ANSI colors (also honors `NO_COLOR` and `TERM=dumb`). |
| `--version`, `-v` | — | Print `etch v<version>` and exit. |
| `--help`, `-h` | — | Print styled help for any command or subcommand. |

- **Single-dash long flags:** `cmd/etch` normalizes Go-style single-dash long flags (e.g. `-platform`, `-version`, `-skip-notarize`) to POSIX double-dash flags whenever the flag name matches a registered long flag on the resolved command or its persistent ancestors (stops at `--`).
- **Exit codes:** **`0`** success · **`1`** runtime, build, signing, notarization, or control-plane error · **`2`** CLI usage / unknown flag error.

### Command Chooser (13 Top-Level Commands)

| Group | Command | Primary Purpose |
| :--- | :--- | :--- |
| **Development** | [`dev`](#etch-dev) | File watcher, Build-Before-Swap reloads, `--live` Scene Host + DevTools Workbench, Tier 0 literal patching. |
| **Development** | [`ctl`](#etch-ctl) | Local JSON IPC control plane for live inspection, synthetic input, audits, screenshots, chains, and rules. |
| **Development** | [`trace`](#etch-trace) | Convert recorded trace JSON into Perfetto timelines (`export`) or `ui/uitest` replay code (`gen-test`). |
| **Build & Release** | [`build`](#etch-build) | Compile binaries, OS bundles (`.app`/`.exe`/`.AppDir`), or full signed `--release` deliverables. |
| **Build & Release** | [`keygen`](#etch-keygen) | Generate Ed25519 key pair (`etch-update.key` / `etch-update.pub`) for signed [`sys/updater`](/reference/platform/shell-and-system) releases. |
| **Build & Release** | [`shaders`](#etch-shaders) | Compile `*.etch.wgsl` fragment shaders AOT to SPIR-V 1.6, MSL 3.0 (+ optional `.metallib`), and HLSL SM 5.1. |
| **Build & Release** | [`icon`](#etch-icon) | Convert `.icon`, `.png`, `.svg`, `.icns`, `.ico`, or `.car` into target-OS icon formats. |
| **Build & Release** | [`sign`](#etch-sign) | Sign and strictly verify macOS `.app`/`.dmg` or Windows `.exe` artifacts. |
| **Build & Release** | [`notarize`](#etch-notarize) | Submit macOS `.app`/`.dmg`/`.pkg`/`.zip` via `xcrun notarytool` and staple via `xcrun stapler`. |
| **Build & Release** | [`package`](#etch-package) | Package built bundles/executables into `.dmg`, `.tar.gz`, `.deb`, or `.zip` + optional `SHA256SUMS`. |
| **Tooling** | [`i18n`](#etch-i18n) | Compile, sync, validate, and extract `locales/*.json` ICU catalogs (`gen`, `sync`, `check`, `extract`). |
| **Tooling** | [`version`](#etch-version) | Print `etch v<version> (<goos>/<goarch>)`. |
| **Tooling** | [`completion`](#etch-completion) | Generate dynamic shell completion scripts (`bash`, `zsh`, `fish`, `powershell`). |

::callout
+++
type = "note"
title = "No top-level release subcommand"
+++
Release packaging is enabled via `go tool etch build --release` (not `etch release`).
::

## Build, Sign, Notarize, and Package Artifact Flow

```lineform
@title "Build, Sign, Notarize & Package Artifact Flow"

col gap=1.6 align=center {
  row gap=1.8 align=center {
    src: box "Source & Manifest" sub="etch.json · *.go" detail="Application Go packages, *.etch.wgsl shaders, locales/*.json, and resources/"
    gen: box "AOT Codegen" sub="shaders · i18n · icon" detail="Pure-Go gogpu/naga shaders, ICU catalog_gen.go, and icon conversion"
    bld: box "etch build" accent sub="CGO_ENABLED=0" detail="Pure-Go cross-compilation and OS bundle staging from any host OS"
  }
  row gap=1.4 align=stretch {
    mac: group "macOS" badge="Metal" gap=1.0 {
      app: box ".app Bundle" sub="arm64 / universal" detail="Pure-Go Mach-O fat binary, Info.plist, Assets.car/.icns, *.lproj"
      msign: box "etch sign" color=yellow sub="codesign (macOS)" detail="Bottom-up nested signing, hardened runtime, entitlements"
      notar: box "etch notarize" color=yellow sub="notarytool + staple" detail="Apple notary submission and ticket stapling"
      dmg: box ".dmg / .tar.zst" accent sub="hdiutil (macOS)" detail="Signed disk image and signed update archive"
    }
    win: group "Windows" badge="D3D12" gap=1.0 {
      exe: box ".exe + .syso" sub="windowsgui" detail="Embedded multi-size .ico, DPI manifest, version info, resources"
      wsign: box "etch sign" color=yellow sub="signtool (Windows)" detail="Authenticode .pfx signing with RFC 3161 timestamp"
      wzip: box ".zip / NSIS" accent sub="setup.exe · install.ps1" detail="Distributable archive, NSIS installer, and PowerShell script"
    }
    lin: group "Linux" badge="Wayland" gap=1.0 {
      appdir: box ".AppDir" sub=".desktop + icons" detail="AppRun, StartupWMClass, MIME/URL handlers, hicolor icons"
      lpkg: box ".deb / .rpm / .tar.gz" color=green sub="pure Go (Any OS)" detail="Pure-Go ar/RPM/gzip writers with zero dpkg-deb dependency"
      lsh: box "install.sh" accent sub="signed .tar.zst" detail="Posix installer script and signed update payload"
    }
  }
  rel: box "Release Deliverables" accent fill=solid sub="SHA256SUMS · Ed25519 · .delta · update-<target>.json" detail="Signed manifests, history, VCDIFF deltas, and checksum verification"
}

src -> gen -> bld style=signal
bld#s -> [mac.app#n, win.exe#n, lin.appdir#n]
mac.app -> mac.msign -> mac.notar -> mac.dmg style=signal
win.exe -> win.wsign -> win.wzip style=signal
lin.appdir -> lin.lpkg -> lin.lsh style=signal
[mac.dmg#s, win.wzip#s, lin.lsh#s] -> rel#n style=signal
```

## Project Manifest (`etch.json`)

Read from the working directory (or `--config <path>`) by `dev`, `build`, `icon`, `sign`, `package`, `i18n`, and `completion`. Parsed with `json.RejectUnknownMembers(true)` — **unknown fields fail validation**.

```json [etch.json]
{
  "$schema": "https://etch.ekesti.dev/schema/etch.json",
  "name": "Notes",
  "slug": "notes",
  "id": "com.acme.notes",
  "version": "1.2.0",
  "copyright": "Copyright 2026 Acme Inc.",
  "publisher": "Acme Inc.",
  "license": "MIT",
  "main": "./cmd/notes",
  "out": "dist",
  "icon": "resources/icon.png",
  "resources": ["assets/templates"],
  "resourcesExclude": ["**/*.bak", "**/scratch/**"],
  "urlSchemes": ["notes"],
  "fileAssociations": [
    {
      "ext": ["note", "md"],
      "name": "Notes Document",
      "mimeType": "text/markdown",
      "role": "Editor"
    }
  ],
  "i18n": { "dir": "locales", "source": "en", "lookup": false },
  "updates": {
    "publicKey": "<base64-ed25519-pub-from-etch-keygen>",
    "publicKeys": [],
    "github": "",
    "tagPrefix": "v",
    "feedUrl": "https://updates.acme.example",
    "url": "https://dl.acme.example",
    "artifactsUrl": "https://dl.acme.example/releases/v{version}",
    "mirrors": ["https://github.com/acme/notes/releases/download/v{version}"],
    "channel": "stable",
    "changelog": "changelogs",
    "deltas": 3
  },
  "macos": {
    "minVersion": "13.0",
    "icon": "resources/AppIcon.icon",
    "signingIdentity": "Developer ID Application: Acme Inc. (TEAMID)",
    "signCommand": "",
    "entitlements": "build/entitlements.plist",
    "helperEntitlements": {},
    "dmgTitle": "Notes",
    "category": "public.app-category.productivity",
    "notarize": { "keychainProfile": "notes-notarize", "keychain": "" },
    "infoPlist": {}
  },
  "windows": {
    "displayName": "Notes",
    "installDirName": "Notes",
    "console": false,
    "installerInclude": ""
  },
  "linux": {
    "maintainer": "Acme Inc. <dev@acme.example>",
    "comment": "Fast desktop notes",
    "categories": ["Utility", "Office"],
    "command": ["notes"],
    "formats": ["tar.gz", "deb", "rpm"]
  }
}
```

### Manifest Defaults and Validation Rules

| Field | Default | Validation / Behavior |
| :--- | :--- | :--- |
| `name` | working dir basename (or `"App"`) | Required non-empty display and executable name. |
| `slug` | `Slugify(name)` | Must match `^[a-z0-9]+(?:-[a-z0-9]+)*$`. |
| `id` | `com.example.<slug>` (manifest) / `com.ekesti.etch.app` (no manifest) | Reverse-DNS bundle identifier. |
| `version` | `"0.1.0"` | Leading `v` is stripped automatically. |
| `main` / `out` | `"."` / `"dist"` | Default build package and output root directory. |
| `icon` | `"resources/icon.png"` (if file exists) | App icon source (`.png`, `.svg`, `.icns`, `.ico`, `.icon`, `.car`). |
| `urlSchemes` | `[]` | Valid scheme syntax (`^[A-Za-z][A-Za-z0-9+.-]*$`); trailing `://` stripped. |
| `fileAssociations[]` | `[]` | `ext` required (omit leading `.`); `mimeType` clean `type/subtype`; `role` is `"Editor"` or `"Viewer"`. |
| `i18n` | `dir: "locales"`, `source: "en"`, `lookup: false` | `source` must be canonical non-pseudo BCP 47; `dir` must be a relative subdirectory inside the project. |
| `updates` | `nil` (`tagPrefix: "v"`, `deltas: 3`) | Requires `publicKey` or `publicKeys` (base64 Ed25519) AND **either** `github` (`owner/name`) **or** custom `url`/`feedUrl`/`artifactsUrl` (HTTPS only unless loopback or `ETCH_UPDATER_ALLOW_HTTP=1`). Optional `privateKey` path/key, `channel`, `mirrors`, `changelog`. |
| `macos` | `minVersion: "13.0"`, `dmgTitle: name` | `icon` must be `.icon`, `.car`, `.icns`, or `.png`; `signCommand` runs custom shell command with `%1` replaced by `.app` path; `helperEntitlements` maps nested helper paths to plist paths; `notarize` holds `keychainProfile` and optional `keychain`. |
| `windows` | `displayName: name`, `installDirName: displayName`, `console: false` | `installerInclude` injects custom NSIS snippet in `--release`. |
| `linux` | `formats: nil` (builds all supported) | `formats` values: `"tar.gz"`, `"deb"`, `"rpm"`. `command` entries match `^[A-Za-z0-9][A-Za-z0-9._+-]*$`. |

**Resource collection (`build --bundle` and `--release`):**
1. Files under `<root>/resources/` (skipping `*.go`, default `resources/icon.png`, and `resourcesExclude` globs supporting `**` segments).
2. Top-level platform subdirs (`darwin`, `windows`, `linux`, `<os>-<arch>`, `darwin-universal`) are filtered to the target OS/arch and stripped of their platform prefix.
3. Explicit entries in `resources` copy under their basename.

## `etch dev`

File watching, Build-Before-Swap reloads, state handover, automatic `*.etch.wgsl` and `locales/*.json` codegen (with 2-second generated-file loop suppression), terminal shortcuts, and `--live` Scene Host + DevTools Workbench. Defaults `[package]` to `etch.json`'s `main` or `.`.

```text
go tool etch dev [flags] [package] [-- app-args...]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--watch` (`stringSlice`) | working dir | Watched directory (repeatable or comma-separated). |
| `--watch-tokens` (`stringSlice`) | `nil` | JSON design-token file to hot-patch live via `token apply` without recompiling (repeatable). |
| `--addr` (`string`) | auto-managed | Control socket/address (Unix socket on macOS/Linux, loopback TCP on Windows). |
| `--probe` (`string`) | `"default"` | Telemetry mask: `off`, `default`, `all`, or CSV (`frame`, `phases`, `jank`, `attribution`, `gpu`, `memory`, `input`, `spans`). |
| `--overlay` (`string`) | `"off"` | Initial debug overlay (`off`, `damage`, `rebuilds`, `layout`, `hits`, `all`). |
| `--interval` (`duration`) | `120ms` | Watcher poll interval (debounced `120ms`). |
| `--tags` (`string`) | `""` | Extra `go build -tags`. |
| `--args` (`string`) | `""` | Space-separated child args (merged with `-- app-args...`). |
| `--no-reload-state` (`bool`) | `false` | Disable window/session state handover across restarts. |
| `--live` (`bool`) | `false` | Enable Always-Live Scene Host (Process A + Process B + DevTools Workbench). |
| `--live-diff` (`bool`) | `false` | Flash added/modified/removed regions for `1.8s` after each `--live` reload. |
| `--no-tier0` (`bool`) | `false` | Disable Tier 0 AST scalar literal hot-patching under `--live`. |
| `--replay` (`string`) | `""` | Trace JSON replayed on launch and after every reload. |

### Interactive Terminal Shortcuts

| Key | Scope | Behavior |
| :--- | :--- | :--- |
| :kbd[r] / :kbd[R] | All | State-preserving reload (:kbd[r]) or cold reset clearing vault/handover (:kbd[R]). |
| :kbd[o] / :kbd[f] | All / `--live` | Cycle overlay (:kbd[o]); toggle `1.8s` Reload Diff flash (:kbd[f]). |
| :kbd[d] / :kbd[l] / :kbd[L] | All | Toggle Dark mode, toggle LTR/RTL, cycle catalog locales (+ `en-XA`, `ar-XB`, `reset`). |
| :kbd[m] / :kbd[s] | All | Cycle motion speed (`1.0x → 0.25x → paused → 1.0x`); single-step `+16.67ms`. |
| :kbd[p] / :kbd[c] / :kbd[h] | All | Print probe & memory summary, clear and reprint status header, or show help (`?`). |
| :kbd[q] / :kbd[Ctrl+C] | All | Stop child cleanly and exit. |

```bash [dev-examples.sh]
go tool etch dev
go tool etch dev --live ./cmd/myapp -- --open demo.md
go tool etch dev --live --live-diff --overlay damage --probe all
go tool etch dev --live --watch-tokens theme/tokens.json --replay flows/onboarding.json
```

See [Live Mode and DevTools Workbench](/guides/tooling-and-testing/live-mode-and-devtools) and [Diagnostics and DevTools](/reference/tooling/diagnostics).

## `etch build`

Builds a release Go binary, OS-native bundle, or full signed release deliverables from `etch.json` + flags. Automatically compiles `i18n` catalogs and `*.etch.wgsl` shaders unless skipped.

```text
go tool etch build [flags] [package]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `-o`, `--out` (`string`) | `dist/<goos>-<goarch>/` | Output binary, bundle path, or directory. |
| `--tags` (`string`) | `""` | Forwarded to `go build -tags`. |
| `--ldflags` (`string`) | `""` | Extra `-ldflags`. |
| `--strip` (`bool`) | `true` | Pass `-s -w`; use `--strip=false` to keep symbols. |
| `--bundle` (`bool`) | `false` | Build target OS bundle (`.app`, `.exe` + `.syso`, `.AppDir`); runs full release when `updates` is configured in `etch.json`. |
| `--release` (`bool`) | `false` | Build full release deliverables: installers (`.dmg`, NSIS `-setup-.exe`, `.deb`, `.rpm`), `install.sh`/`install.ps1`, signed `.tar.zst` (+ Linux `.tar.gz`), VCDIFF `.delta`s, `update-<target>.json`, `history-<target>.json`, `SHA256SUMS`. |
| `--name` (`string`) | manifest / pkg / dir | Display and bundle name. |
| `--id` (`string`) | manifest / `com.ekesti.etch.app` | Reverse-DNS bundle identifier. |
| `--version` (`string`) | manifest / `0.1.0` | Bundle short version (`v` prefix optional). |
| `--icon` (`string`) | manifest | Icon source (`.png`, `.icns`, `.ico`, `.svg`, `.icon`). |
| `--console` (`bool`) | `false` | Keep Windows console subsystem instead of `-H=windowsgui`. |
| `--url-scheme` (`string`) | manifest | Comma-separated custom URL schemes. |
| `--platform` (`string`) | host OS/arch | CSV `GOOS/GOARCH` targets (supports `darwin/universal`). |
| `--config` (`string`) | `<workdir>/etch.json` | Custom manifest path. |
| `--no-i18n` (`bool`) | `false` | Skip automatic `i18n gen`. |
| `--no-shaders` (`bool`) | `false` | Skip automatic `*.etch.wgsl` AOT compilation. |
| `--sign` (`string`) | manifest / env / `"-"` | macOS `codesign` identity (`"-"` ad-hoc). |
| `--skip-sign` (`bool`) | `false` | Skip automatic macOS `codesign`. |
| `--notarize` (`bool`) | `false` | Notarize macOS `.app` and `.dmg` (auto-on when `macos.notarize` is set). |
| `--skip-notarize` (`bool`) | `false` | Skip notarization even when `macos.notarize` is set. |
| `--skip-dmg` (`bool`) | `false` | Skip macOS `.dmg` creation in `--release`. |
| `--skip-installer` (`bool`) | `false` | Skip Windows NSIS installer creation in `--release`. |
| `--update-key` (`string`) | `$ETCH_UPDATER_PRIVATE_KEY` | Ed25519 private key string(s) or `.key` file path. |

### Platform Bundle Layouts

::::tabs{group="os" defaultValue="macos" label="Target OS"}
:::tab{label="macOS (.app)" value="macos" badge="Metal"}
Atomic staging build for `darwin/arm64`, `darwin/amd64`, or `darwin/universal` (pure-Go Mach-O fat binary). Auto ad-hoc signs on macOS hosts unless `--skip-sign`.

::file-tree
+++
title = "Notes.app"
+++
- Contents/
  - MacOS/
    - Notes *(arm64, amd64, or universal Mach-O)*
  - Info.plist
  - PkgInfo
  - Resources/
    - Assets.car *(or .icns)*
    - en.lproj/ *(`<lang>.lproj` directories)*
    - ... *(collected resources)*
::
:::

:::tab{label="Windows (.exe)" value="windows" badge="D3D12"}
Links `-H=windowsgui` (unless `--console`), embeds multi-size `.ico`, DPI-aware manifest, and version metadata via a temporary `.syso`, and copies collected resources beside `<Name>.exe` (`windows/amd64`, `windows/arm64`). In `--release`, optionally builds an NSIS installer (`makensis`) and `install.ps1`.
:::

:::tab{label="Linux (.AppDir)" value="linux" badge="Wayland"}
Generates `StartupWMClass`, `Categories`, `x-scheme-handler/*`, and MIME entries (`linux/amd64`, `linux/arm64`). In `--release`, produces flat `.deb`, `.rpm`, `.tar.gz`, signed `.tar.zst`, and `install.sh`.

::file-tree
+++
title = "Notes.AppDir"
+++
- AppRun
- Notes.desktop
- usr/
  - bin/
    - Notes
  - share/
    - icons/hicolor/ *(.svg or .png)*
    - notes/ *(collected resources under `<slug>`)*
::
:::
::::

```bash [build-examples.sh]
go tool etch build --bundle
go tool etch build --bundle --platform darwin/universal
go tool etch build --bundle --platform windows/amd64 -o dist/windows-amd64 ./cmd/notes
go tool etch build --no-shaders -o bin/notes ./cmd/notes
ETCH_UPDATER_PRIVATE_KEY=... go tool etch build --release \
  --platform darwin/arm64,darwin/amd64 --version 1.2.0 \
  --sign "Developer ID Application: Acme Inc. (TEAMID)"
```

## `etch keygen`

Generates an Ed25519 key pair (`etch-update.key` `0600`, `etch-update.pub` `0644`) for [`sys/updater`](/reference/platform/shell-and-system) and prints the ready-to-paste `etch.json` `"updates"` snippet.

```text
go tool etch keygen [flags]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `-o`, `--out` (`string`) | `<UserConfigDir>/etch/update-keys` | Output directory for key files. |
| `--force` (`bool`) | `false` | Overwrite existing key files. |

## `etch shaders`

Compiles `*.etch.wgsl` fragment shaders recursively under `[dir]` (default `.`) via pure-Go `gogpu/naga` into **SPIR-V 1.6** (Vulkan), **MSL 3.0** + optional **MTLLib** (Metal), and **HLSL SM 5.1** (D3D12).

```text
go tool etch shaders [flags] [dir]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--no-cache` (`bool`) | `false` | Bypass `.etch/cache/shaders` content-hash incremental cache. |
| `--force-metallib` (`bool`) | `false` | Fail if macOS `xcrun -sdk macosx metal` / `metallib` is unavailable. |
| `--no-metallib` (`bool`) | `false` | Embed MSL source on `darwin` instead of invoking `xcrun metal`. |

::file-tree
+++
title = "Generated per package"
highlight = ["shaders_gen.go"]
+++
- shaders_gen.go *(gpu.ShaderAsset vars, reflected `<Name>Params` packers)*
- shaders_darwin_gen.go *(//go:build darwin — MTLLib or MSL)*
- shaders_linux_gen.go *(//go:build linux — SPIR-V)*
- shaders_windows_gen.go *(//go:build windows — HLSL)*
- shaders_other_gen.go *(Fallback payload / software tests)*
::

Skips hidden dirs, `vendor`, `node_modules`, `dist`, `tmp`, `references`, and `testdata`; removes stale generated files automatically. Optional `go:generate`:

```go [theme.go]
//go:generate go tool etch shaders .
package theme
```

See [Custom Shaders Reference](/reference/graphics/shaders-wgsl) and [Custom Shaders (AOT WGSL)](/guides/graphics-and-shaders/shaders-wgsl-aot).

## `etch icon`

Converts `.icon`, `.png`, `.svg`, `.icns`, `.ico`, or `.car` inputs into target-OS icon formats.

```text
go tool etch icon [flags]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--in` (`string`) | manifest | Input icon file or `.icon` bundle. |
| `--png` (`string`) | `""` | Square PNG fallback for Windows/Linux. |
| `-o`, `--out` (`string`) | `"dist/icons"` | Output directory. |
| `--format` (`string`) | host defaults | CSV formats: `car`, `icns`, `ico`, `png`. |
| `--min-macos` (`string`) | `"13.0"` | Minimum macOS target for `actool` (`.icon → Assets.car`). |

```bash
go tool etch icon --in resources/icon.png --format icns,ico,png --out dist/icons
```

## `etch sign`

Signs and strictly verifies a macOS `.app` / `.dmg` (bottom-up nested binaries, hardened runtime, entitlements) or Windows `.exe`.

```text
go tool etch sign [flags] <artifact>
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--identity` (`string`) | `$ETCH_APPLE_SIGN_IDENTITY` / `"-"` | macOS `codesign` identity (`"-"` ad-hoc). |
| `--entitlements` (`string`) | manifest | macOS entitlements `.plist`. |
| `--verify` (`bool`) | `false` | Verify existing signature without re-signing. |
| `--no-verify` (`bool`) | `false` | Skip strict post-sign verification. |
| `--cert` (`string`) | `$ETCH_WINDOWS_CERT` | Windows `.pfx` certificate path. |
| `--cert-password` (`string`) | `$ETCH_WINDOWS_CERT_PASSWORD` | `.pfx` password. |
| `--timestamp-url` (`string`) | `$ETCH_WINDOWS_TIMESTAMP_URL` | RFC 3161 timestamp server URL. |
| `--config` (`string`) | `<workdir>/etch.json` | Custom manifest path. |

## `etch notarize`

Submits a macOS `.app`, `.dmg`, `.pkg`, or `.zip` via `xcrun notarytool`, staples the ticket via `xcrun stapler`, and prints Apple's notary log automatically on failure.

```text
go tool etch notarize [flags] <.app|.dmg|.pkg|.zip>
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--key` (`string`) | `$ETCH_APPLE_API_KEY` | App Store Connect `.p8` path, PEM, or base64. |
| `--key-id` (`string`) | `$ETCH_APPLE_API_KEY_ID` | App Store Connect API key ID. |
| `--issuer` (`string`) | `$ETCH_APPLE_API_ISSUER` | App Store Connect issuer UUID. |
| `--apple-id` (`string`) | `$ETCH_APPLE_ID` | Apple ID email (alternative to API key). |
| `--app-password` (`string`) | `$ETCH_APPLE_APP_PASSWORD` | App-specific password. |
| `--team-id` (`string`) | `$ETCH_APPLE_TEAM_ID` | Apple Developer Team ID. |
| `--keychain-profile` (`string`) | `$ETCH_APPLE_KEYCHAIN_PROFILE` | `notarytool` keychain profile. |
| `--keychain` (`string`) | `$ETCH_APPLE_KEYCHAIN` | Keychain path for `--keychain-profile`. |
| `--no-staple` (`bool`) | `false` | Skip `xcrun stapler staple` after Accepted verdict. |

## `etch package`

Packages a built bundle or executable into distributable archives and optional `SHA256SUMS`.

```text
go tool etch package [flags] <bundle-or-exe>
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--format` (`string`) | platform default | CSV formats: `dmg`, `tar.gz`, `deb`, `zip`. |
| `-o`, `--out` (`string`) | artifact parent | Output directory. |
| `--arch` (`string`) | host `GOARCH` | Target label: `arm64`, `amd64`, `universal`, `386`. |
| `--volume-name` (`string`) | `macos.dmgTitle` | macOS DMG volume title. |
| `--sign` (`string`) | `""` | Signing identity for output package. |
| `--notarize` (`bool`) | `false` | Notarize `.app` before DMG and resulting `.dmg`. |
| `--checksums` (`bool`) | `false` | Emit `SHA256SUMS`. |
| `--config` (`string`) | `<workdir>/etch.json` | Custom manifest path. |

```bash [package-examples.sh]
go tool etch package --checksums dist/darwin-universal/Notes.app
go tool etch package --format tar.gz,deb --arch amd64 --checksums dist/linux-amd64/Notes.AppDir
```

## End-to-End Shipping Checklist

:::::steps
::::step{title="Create etch.json"}
Define `name`, `slug`, `id` (reverse-DNS), `version`, `main`, and `out` (and optionally `updates` with a key from `go tool etch keygen`).
::::

::::step{title="Add resources/icon.png"}
Drop a `1024×1024` PNG (or `.icon` / `.svg`); `build --bundle` converts it automatically per target OS.
::::

::::step{title="Ship runtime assets"}
Prefer `//go:embed` for small static assets. Place large/inspectable files in `resources/` (or `etch.json`'s `resources`) and load via `sys/paths.Get(paths.Resources)` (override in tests with `ETCH_RESOURCES`).
::::

::::step{title="Build, sign, and package"}
:::tabs{group="os" defaultValue="macos" label="Release Commands"}
::tab{label="macOS" value="macos" badge=".app / .dmg"}
```bash [release-macos.sh]
go tool etch build --bundle --platform darwin/universal
go tool etch sign --identity "Developer ID Application: Acme Inc. (TEAMID)" dist/darwin-universal/Notes.app
go tool etch notarize dist/darwin-universal/Notes.app
go tool etch package --format dmg --sign "Developer ID Application: Acme Inc. (TEAMID)" --notarize --checksums dist/darwin-universal/Notes.app
```
::
::tab{label="Windows" value="windows" badge=".exe / .zip"}
```bash [release-windows.sh]
go tool etch build --bundle --platform windows/amd64
# On a Windows runner with signtool on PATH:
go tool etch sign --cert cert.pfx --cert-password "$CERT_PW" --timestamp-url http://timestamp.digicert.com dist/windows-amd64/Notes.exe
go tool etch package --format zip --arch amd64 --checksums dist/windows-amd64/Notes.exe
```
::
::tab{label="Linux" value="linux" badge=".AppDir / .deb"}
```bash [release-linux.sh]
go tool etch build --bundle --platform linux/amd64
go tool etch package --format tar.gz,deb --arch amd64 --checksums dist/linux-amd64/Notes.AppDir
```
::
:::
::::
:::::

## CI/CD Runner Matrix

| Command / Artifact | Runner OS | External Tools |
| :--- | :--- | :--- |
| `build --bundle` (`darwin/*`, `darwin/universal`, `windows/*`, `linux/*`) | :badge[Any OS]{variant="tip"} | Go toolchain only (pure-Go Mach-O fat binaries, `.syso`, `.AppDir`). |
| `package --format tar.gz,deb,zip` & `--release` Linux `.deb`/`.rpm` | :badge[Any OS]{variant="tip"} | None (pure-Go `.deb` `ar` and `.rpm` writers — no `dpkg-deb`/`rpmbuild`). |
| `shaders` (default MSL 3.0 / SPIR-V / HLSL) | :badge[Any OS]{variant="tip"} | None (`gogpu/naga`). |
| `shaders --force-metallib` | :badge[macOS]{variant="warning"} | `xcrun metal`, `xcrun metallib`. |
| `icon --format car` (`.icon → Assets.car`) | :badge[macOS]{variant="warning"} | Xcode `actool` (`.icns`/`.ico`/`.png` are pure Go). |
| `sign` (`.app` / `.dmg`) | :badge[macOS]{variant="warning"} | `codesign` (unlock keychain on headless CI). |
| `sign` (`.exe` / NSIS setup) | :badge[Windows]{variant="warning"} | `signtool` on `PATH` (no cross-signing). |
| `build --release` Windows NSIS installer | :badge[Any OS w/ NSIS]{variant="warning"} | `makensis` on `PATH` (or pass `--skip-installer`). |
| `notarize` | :badge[macOS]{variant="warning"} | `ditto`, `xcrun notarytool`, `xcrun stapler` (supports base64 `.p8` in `ETCH_APPLE_API_KEY`). |
| `package --format dmg` / `--release` DMG | :badge[macOS]{variant="warning"} | `hdiutil`. |

## `etch i18n`

Compiles `locales/*.json` ICU catalogs into zero-allocation Go tables (`catalog_gen.go`). Defaults read from `etch.json`'s `i18n` block.

| Subcommand | Signature | Behavior |
| :--- | :--- | :--- |
| `gen` | `i18n gen [--dir locales] [--source en] [--pkg] [-o catalog_gen.go] [--lookup]` | Compile catalogs into static Go code (`--lookup` adds `Has`/`Lookup`/`FormatWith`). |
| `sync` | `i18n sync [--dir locales] [--source en] [--state .i18n-state.json]` | Sync targets with source, trim unused plural forms, track translation drift. |
| `check` | `i18n check [--dir] [--source] [--state] [--scan] [--strict]` | Validate ICU syntax, placeholders, plurals, drift, and unused keys (`--strict` fails on untranslated/`needs_review`). |
| `extract` | `i18n extract [--dir] [--source] [--scan .] [--state]` | Extract inline `i18n.T("...")` calls from Go files into the source catalog. |

See [i18n and Locale Reference](/reference/platform/i18n-and-locale) and [Internationalization Guide](/guides/platform-and-system/i18n-and-localization).

## `etch trace`

Converts recordings produced by `go tool etch ctl trace stop -o trace.json`:

| Subcommand | Signature | Behavior |
| :--- | :--- | :--- |
| `export` | `trace export <input.json> [-o <file>]` | Chrome/Perfetto Trace Event JSON (writes stdout if `-o` omitted). |
| `gen-test` | `trace gen-test <input.json> [-o <file>] [--pkg app_test] [--name replayTrace]` | Generates a Go [`ui/uitest`](/reference/tooling/uitest) replay helper merging adjacent down/up clicks into `ClickAt`. |

## `etch ctl`

Connects to a running dev/probe session over local Unix socket or loopback TCP JSON IPC. Persistent flags: `--addr`, `--json`, `--timeout` (plus root `--no-color`). See the complete [Control Plane (`etch ctl`) Reference](/reference/tooling/ctl).

## `etch version`

Prints `etch v<version> (<goos>/<goarch>)`, preferring the tagged Go module version from `runtime/debug.ReadBuildInfo()` over the local development fallback (`0.10.0`).

## `etch completion`

Generates dynamic shell completions (`etch __complete`) including subcommands, flags, platforms, signing identities, `etch.json` locales, and live dev-session tokens/windows/locales (50ms live budget).

```text
go tool etch completion [bash|zsh|fish|powershell] [--no-descriptions]
```

::::tabs{group="shell" defaultValue="zsh" label="Shell"}
:::tab{label="Zsh" value="zsh"}
```bash
etch() { go tool etch "$@"; } # ~/.zshrc
source <(go tool etch completion zsh)
# or persistent: go tool etch completion zsh > "${fpath[1]}/_etch"
```
:::
:::tab{label="Bash" value="bash"}
```bash
etch() { go tool etch "$@"; } # ~/.bashrc
source <(go tool etch completion bash)
```
:::
:::tab{label="Fish" value="fish"}
```fish
function etch; go tool etch $argv; end # ~/.config/fish/config.fish
go tool etch completion fish | source
```
:::
:::tab{label="PowerShell" value="powershell"}
```text
function etch { go tool etch @args } # $PROFILE
go tool etch completion powershell | Out-String | Invoke-Expression
```
:::
::::

## Environment Variables (`ETCH_*`)

::callout
+++
type = "warning"
title = "No desktop backend override env var"
+++
There is **no** `ETCH_BACKEND` or `ETCH_SOFTWARE` environment variable for desktop windows. Desktop windows select the native GPU backend automatically (falling back to software only on init error or repeated `ErrDeviceLost`). Use `uitest.TestRootOpts.Backend` in tests or `etch ctl screenshot --backend software` in live mode.
::

### Development, Probing, and Control Plane

| Variable | Values | Behavior |
| :--- | :--- | :--- |
| `ETCH_DEV` | `1` | Marks dev mode (set by `etch dev`); enables reload handover, dev hooks, and disables `sys/updater` auto-checks. |
| `ETCH_DEV_CTL` | socket / `127.0.0.1:PORT` | Primary control-plane address (takes precedence over `ETCH_PROBE_ADDR`). |
| `ETCH_PROBE_ADDR` | socket / `127.0.0.1:PORT` | Standalone opt-in loopback/Unix control server (`0` goroutines / `0 B` when unset). |
| `ETCH_PROBE` | `off`, `default`, `all`, CSV | Initial telemetry bitmask (`frame`, `phases`, `jank`, `attribution`, `gpu`, `memory`, `input`, `spans`). |
| `ETCH_PROBE_OVERLAY` | `off`, `damage`, `rebuilds`, `layout`, `hits`, `all` | Initial in-GPU debug overlay mode. |
| `ETCH_DEV_HOST` | socket / `tcp://127.0.0.1:PORT` | Process A Scene Host IPC address (`--live`). |
| `ETCH_DEV_STATE` | file path | One-shot JSON state snapshot read and deleted on startup (`3s` restore TTL). |
| `ETCH_DEV_SESSIONS_FILE` | file path | Overrides active dev-session discovery registry path. |
| `ETCH_DEV_SUPERVISED` | non-empty | Suppresses standalone session auto-registration when supervised by `etch dev`. |
| `ETCH_CLI_INVOCATION` | command prefix | Overrides CLI help display prefix (auto-detects `go tool etch` vs `etch`). |

### GPU, Frame Pacing, and Rendering

| Variable | Scope | Behavior |
| :--- | :--- | :--- |
| `ETCH_UNCAPPED` | All (`1`/`0`) | Disables VSync pacing for throughput benchmarking. |
| `ETCH_D3D12_DEBUG` | Windows (`1`) | Enables `ID3D12Debug` validation layer. |
| `ETCH_D3D12_ROV` | Windows (`1`) | Opts into experimental D3D12 Rasterizer Ordered Views path. |
| `ETCH_D3D12_SCISSORED_PER_GROUP` | Windows (`1`) | Per-group scissor binning diagnostic mode. |
| `ETCH_NO_GPU_PREWARM` | Win / Linux (`1`) | Disables background startup GPU pre-warming (automatically disabled under `go test`). |
| `ETCH_VK_VALIDATION` | Linux (`1`) | Enables Khronos Vulkan validation layers (also honors `VK_INSTANCE_LAYERS`). |
| `ETCH_SHADER_SOURCE` | macOS (`1`) | Compiles built-in Metal shaders from embedded MSL instead of `.metallib`. |
| `ETCH_METAL_STAGED_BLIT` | macOS (`1`) | Forces staged blit uploads instead of UMA direct uploads. |

### Localization, Paths, and Testing

| Variable | Values | Behavior |
| :--- | :--- | :--- |
| `ETCH_LOCALE` | BCP 47 tag | Overrides launch OS locale (`zh-Hans`, `en-XA`, `ar-XB`). |
| `ETCH_DIRECTION` | `ltr` / `rtl` | Overrides launch layout direction. |
| `ETCH_RESOURCES` | dir path | Overrides `sys/paths.Get(paths.Resources)`. |
| `ETCH_UPDATE_GOLDENS` | `1` | `(*uitest.TestRoot).AssertGolden` / `AssertGoldenWithOpts` writes/updates reference PNGs. |
| `ETCH_GOLDEN_DIFF_DIR` | dir path | Writes `.actual.png`, `.expected.png`, `.diff.png` on golden mismatch. |

### Signing, Notarization, and Signed Updates

| Variable | Used By | Behavior |
| :--- | :--- | :--- |
| `ETCH_APPLE_SIGN_IDENTITY` | `sign`, `build` | Default macOS `codesign` identity (fallback `"-"`). |
| `ETCH_APPLE_API_KEY` | `notarize` | `.p8` file path, PEM string, or base64-encoded key. |
| `ETCH_APPLE_API_KEY_ID` | `notarize` | App Store Connect API Key ID. |
| `ETCH_APPLE_API_ISSUER` | `notarize` | App Store Connect Issuer UUID. |
| `ETCH_APPLE_ID` | `notarize` | Apple ID email. |
| `ETCH_APPLE_APP_PASSWORD` | `notarize` | App-specific password. |
| `ETCH_APPLE_TEAM_ID` | `notarize` | Apple Developer Team ID. |
| `ETCH_APPLE_KEYCHAIN_PROFILE` | `notarize` | Stored `notarytool` keychain profile. |
| `ETCH_APPLE_KEYCHAIN` | `notarize` | Custom keychain file for profile. |
| `ETCH_WINDOWS_CERT` | `sign`, `build` | Default `.pfx` certificate path. |
| `ETCH_WINDOWS_CERT_PASSWORD` | `sign` | `.pfx` password. |
| `ETCH_WINDOWS_TIMESTAMP_URL` | `sign` | RFC 3161 timestamp server URL. |
| `ETCH_UPDATER_PRIVATE_KEY` | `build` | Ed25519 private key(s) or file path for signed archives, manifests, and deltas. |
| `ETCH_UPDATER_ALLOW_HTTP` | `build` (`1`) | Permits non-loopback `http://` update URLs (loopback is always allowed). |
