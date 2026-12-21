+++
title = "CLI Reference (etch)"
nav_title = "CLI Reference"
description = "Reference for all 13 etch CLI commands, etch.json project manifest, signed auto-updates, release shipping checklist, CI/CD runner requirements, and ETCH_* environment variables."
+++

# CLI Reference (`etch`)

`ekesti.dev/etch/cmd/etch` is Etch's pure-Go CLI for dev watching, live probing, AOT shader and i18n codegen, OS bundling, code-signing, notarization, and release packaging :badge[CGO_ENABLED=0]{variant="accent"}.

## Installing the CLI

Pin `cmd/etch` as a project-scoped tool in `go.mod`:

```bash [install.sh]
go get -tool ekesti.dev/etch/cmd/etch
go tool etch version # etch v0.10.0 (darwin/arm64)
```

::callout
+++
type = "note"
title = "Global install fallback"
+++
Outside a Go module you can run `go install ekesti.dev/etch/cmd/etch@latest`. Inside repositories, `//go:generate`, and CI, prefer `go tool etch` so the CLI stays pinned to `go.mod`.
::

### Global Flags and Exit Codes

```text
go tool etch [global-flags] <command> [command-flags] [args...]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--no-color` | `false` | Disable ANSI colors (also honors `NO_COLOR` and `TERM=dumb`). |
| `--version`, `-v` | — | Print `etch v<version>` and exit. |
| `--help`, `-h` | — | Print styled help for any command or subcommand. |

Exit codes: **`0`** success · **`1`** runtime, build, signing, or control-plane error · **`2`** CLI usage / flag error.

### Command Groups

| Group | Commands |
| :--- | :--- |
| **Development** | [`dev`](#etch-dev), [`ctl`](#etch-ctl), [`trace`](#etch-trace) |
| **Build and Release** | [`build`](#etch-build), [`keygen`](#etch-keygen), [`shaders`](#etch-shaders), [`icon`](#etch-icon), [`sign`](#etch-sign), [`notarize`](#etch-notarize), [`package`](#etch-package) |
| **Tooling** | [`i18n`](#etch-i18n), [`version`](#etch-version), [`completion`](#etch-completion) |

## Project Manifest (`etch.json`)

Read from the working directory (or `--config <path>`) by `dev`, `build`, `icon`, `sign`, `package`, `i18n`, and shell completion. Unknown fields fail validation.

```json [etch.json]
{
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
    "feedUrl": "https://updates.acme.example",
    "url": "https://dl.acme.example",
    "artifactsUrl": "https://dl.acme.example/releases/v{version}",
    "mirrors": ["https://github.com/acme/notes/releases/download/v{version}"],
    "changelog": "changelogs",
    "deltas": 3
  },
  "macos": {
    "minVersion": "13.0",
    "icon": "resources/AppIcon.icon",
    "signingIdentity": "Developer ID Application: Acme Inc. (TEAMID)",
    "entitlements": "build/entitlements.plist",
    "helperEntitlements": {},
    "dmgTitle": "Notes",
    "category": "public.app-category.productivity",
    "notarize": { "keychainProfile": "notes-notarize" },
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

**Resource collection (`build --bundle`):**
1. Files under `<root>/resources/` (excluding `*.go`, default `resources/icon.png`, and `resourcesExclude` globs).
2. Platform subdirs (`darwin`, `windows`, `linux`, `<os>-<arch>`, `darwin-universal`) are filtered to the build target and stripped of their prefix.
3. Entries in `resources` copy under their basename.

## `etch dev`

File watching, Build-Before-Swap reloads, state handover, automatic `*.etch.wgsl` and `locales/*.json` codegen, terminal shortcuts, and `--live` Scene Host + DevTools Workbench. Defaults `[package]` to `etch.json`'s `main` or `.`.

```text
go tool etch dev [flags] [package] [-- app-args...]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--watch` (`stringSlice`) | working dir | Watched directory (repeatable or comma-separated). |
| `--watch-tokens` (`stringSlice`) | `nil` | JSON design-token file to hot-patch live without recompiling (repeatable). |
| `--addr` (`string`) | auto-managed | Control socket/address (Unix socket on macOS/Linux, loopback TCP on Windows). |
| `--probe` (`string`) | `"default"` | Telemetry mask: `off`, `default`, `all`, or CSV (`frame`, `phases`, `jank`, `attribution`, `gpu`, `memory`, `input`, `spans`). |
| `--overlay` (`string`) | `"off"` | Debug overlay: `off`, `damage`, `clips`, `rebuilds`, `layout`, `hits`, `all`. |
| `--interval` (`duration`) | `120ms` | Watcher poll interval (debounced `120ms`). |
| `--tags` (`string`) | `""` | Extra `go build -tags`. |
| `--args` (`string`) | `""` | Space-separated child args (merged with `-- app-args...`). |
| `--no-reload-state` (`bool`) | `false` | Disable window/session state handover across restarts. |
| `--live` (`bool`) | `false` | Enable Always-Live Scene Host (Process A + B + DevTools Workbench). |
| `--live-diff` (`bool`) | `false` | Flash added/modified/removed regions for `1.8s` after each `--live` reload. |
| `--no-tier0` (`bool`) | `false` | Disable Tier 0 AST literal hot-patching under `--live`. |
| `--replay` (`string`) | `""` | Trace JSON replayed on launch and after every reload. |

### Interactive Terminal Shortcuts

| Key | Scope | Behavior |
| :--- | :--- | :--- |
| :kbd[r] / :kbd[R] | All | State-preserving reload (:kbd[r]) or cold reset clearing vault/handover (:kbd[R]). |
| :kbd[o] / :kbd[f] | All / `--live` | Cycle overlay (`off → damage → clips → rebuilds → layout → hits → all`); toggle Reload Diff (:kbd[f]). |
| :kbd[d] / :kbd[l] / :kbd[L] | All | Toggle Dark mode, toggle LTR/RTL, cycle locale (+ `en-XA`, `ar-XB`, `reset`). |
| :kbd[m] / :kbd[s] | All | Cycle motion speed (`1.0x → 0.25x → paused → 1.0x`); single-step `+16.67ms`. |
| :kbd[p] / :kbd[c] / :kbd[h] | All | Print 9-phase probe summary, clear and reprint header, or show help (`?`). |
| :kbd[q] / :kbd[Ctrl+C] | All | Stop child cleanly and exit. |

```bash [dev-examples.sh]
go tool etch dev
go tool etch dev --live ./cmd/myapp -- --open demo.md
go tool etch dev --live --live-diff --overlay damage --probe all
go tool etch dev --live --replay flows/onboarding.json
```

See [Live Mode and DevTools Workbench](../guides/tooling-and-testing/live-mode-and-devtools.md) for architecture and :kbd[F12] shortcuts.

## `etch build`

Builds a release Go binary or OS-native bundle from `etch.json` + flags. Automatically compiles `i18n` catalogs and `*.etch.wgsl` shaders unless skipped.

```text
go tool etch build [flags] [package]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `-o`, `--out` (`string`) | `dist/<goos>-<goarch>/` | Output binary, bundle path, or directory. |
| `--tags` (`string`) | `""` | Forwarded to `go build -tags`. |
| `--ldflags` (`string`) | `""` | Extra `-ldflags`. |
| `--strip` (`bool`) | `true` | Pass `-s -w`; use `--strip=false` to keep symbols. |
| `--bundle` (`bool`) | `false` | Build target OS bundle (`.app`, `.exe` + `.syso`, `.AppDir`); runs full release when `updates` is configured. |
| `--release` (`bool`) | `false` | Build installers (`.dmg`, NSIS `-setup-.exe`, `.deb`, `.rpm`), `install.sh`/`install.ps1`, signed `.tar.zst` (+ Linux `.tar.gz`), VCDIFF `.delta`s, `update-<target>.json`, `history-<target>.json`, `SHA256SUMS`. |
| `--name` (`string`) | manifest / dir | Display and bundle name. |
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
| `--notarize` (`bool`) | `false` | Notarize macOS `.app` and `.dmg` (auto-on if `macos.notarize` is set). |
| `--skip-notarize` (`bool`) | `false` | Skip notarization even when `macos.notarize` is set. |
| `--skip-dmg` (`bool`) | `false` | Skip macOS `.dmg` creation in `--release`. |
| `--skip-installer` (`bool`) | `false` | Skip Windows NSIS installer in `--release`. |
| `--update-key` (`string`) | `$ETCH_UPDATER_PRIVATE_KEY` | Ed25519 private key string(s) or `.key` file path. |

### Platform Bundle Layouts

::::tabs{group="os" label="Target OS"}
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
Links `-H=windowsgui` (unless `--console`), embeds multi-size `.ico`, DPI-aware manifest, and version metadata via a temporary `.syso`, and copies collected resources beside `<Name>.exe` (`windows/amd64`, `windows/arm64`).
:::

:::tab{label="Linux (.AppDir)" value="linux" badge="Wayland"}
Generates `StartupWMClass`, `Categories`, `x-scheme-handler/*`, and MIME entries (`linux/amd64`, `linux/arm64`).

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

Generates an Ed25519 key pair (`etch-update.key` `0600`, `etch-update.pub` `0644`) for [`sys/updater`](./sys-api.md#sysupdater) and prints the ready-to-paste `etch.json` `"updates"` snippet.

```text
go tool etch keygen [flags]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `-o`, `--out` (`string`) | `<UserConfigDir>/etch/update-keys` | Output directory. |
| `--force` (`bool`) | `false` | Overwrite existing key files. |

## `etch shaders`

Compiles `*.etch.wgsl` fragment shaders recursively under `[dir]` (default `.`) via pure-Go `gogpu/naga` into **SPIR-V 1.6** (Vulkan), **MSL 3.0** + optional **MTLLib** (Metal), and **HLSL SM 5.1** (D3D12).

```text
go tool etch shaders [flags] [dir]
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--no-cache` (`bool`) | `false` | Bypass `.etch/cache/shaders` content-hash cache. |
| `--force-metallib` (`bool`) | `false` | Fail if macOS `xcrun -sdk macosx metal` / `metallib` is unavailable. |
| `--no-metallib` (`bool`) | `false` | Embed MSL source on `darwin` instead of compiling `.metallib`. |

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

See [Custom Shaders (AOT WGSL)](../guides/graphics-and-shaders/shaders-wgsl-aot.md).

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
| `--no-verify` (`bool`) | `false` | Skip post-sign verification. |
| `--cert` (`string`) | `$ETCH_WINDOWS_CERT` | Windows `.pfx` certificate path. |
| `--cert-password` (`string`) | `$ETCH_WINDOWS_CERT_PASSWORD` | `.pfx` password. |
| `--timestamp-url` (`string`) | `$ETCH_WINDOWS_TIMESTAMP_URL` | RFC 3161 timestamp server URL. |
| `--config` (`string`) | `<workdir>/etch.json` | Custom manifest path. |

## `etch notarize`

Submits a macOS `.app`, `.dmg`, `.pkg`, or `.zip` via `xcrun notarytool`, staples the ticket, and prints Apple's log on failure.

```text
go tool etch notarize [flags] <.app|.dmg|.pkg|.zip>
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--key` (`string`) | `$ETCH_APPLE_API_KEY` | App Store Connect `.p8` path, PEM, or base64. |
| `--key-id` (`string`) | `$ETCH_APPLE_API_KEY_ID` | API key ID. |
| `--issuer` (`string`) | `$ETCH_APPLE_API_ISSUER` | Issuer UUID. |
| `--apple-id` (`string`) | `$ETCH_APPLE_ID` | Apple ID email (alternative to API key). |
| `--app-password` (`string`) | `$ETCH_APPLE_APP_PASSWORD` | App-specific password. |
| `--team-id` (`string`) | `$ETCH_APPLE_TEAM_ID` | Apple Developer Team ID. |
| `--keychain-profile` (`string`) | `$ETCH_APPLE_KEYCHAIN_PROFILE` | `notarytool` keychain profile. |
| `--keychain` (`string`) | `$ETCH_APPLE_KEYCHAIN` | Keychain path for profile. |
| `--no-staple` (`bool`) | `false` | Skip `xcrun stapler staple`. |

## `etch package`

Packages a built bundle or executable into distributable archives and optional `SHA256SUMS`.

```text
go tool etch package [flags] <bundle-or-exe>
```

| Flag | Default | Behavior |
| :--- | :--- | :--- |
| `--format` (`string`) | platform default | CSV formats: `dmg`, `tar.gz`, `deb`, `zip`. |
| `-o`, `--out` (`string`) | artifact parent | Output directory. |
| `--arch` (`string`) | host `GOARCH` | Label: `arm64`, `amd64`, `universal`, `386`. |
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
Define `name`, `slug`, `id` (reverse-DNS), `version`, `main`, and `out`.
::::

::::step{title="Add resources/icon.png"}
Drop a `1024×1024` PNG (or `.icon` / `.svg`); `build --bundle` converts it automatically per OS.
::::

::::step{title="Ship runtime assets"}
Prefer `//go:embed` for small static assets. Place large/inspectable files in `resources/` (or `etch.json`'s `resources`) and load via `sys/paths.Get(paths.Resources)` (override in tests with `ETCH_RESOURCES`).
::::

::::step{title="Build, sign, and package"}
:::tabs{group="os" label="Release Commands"}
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
| `package --format tar.gz,deb,zip` | :badge[Any OS]{variant="tip"} | None (pure-Go `.deb` `ar` writer — no `dpkg-deb`). |
| `shaders` (default MSL 3.0 / SPIR-V / HLSL) | :badge[Any OS]{variant="tip"} | None (`gogpu/naga`). |
| `shaders --force-metallib` | :badge[macOS]{variant="warning"} | `xcrun metal`, `xcrun metallib`. |
| `icon --format car` (`.icon → Assets.car`) | :badge[macOS]{variant="warning"} | Xcode `actool` (`.icns`/`.ico`/`.png` are pure Go). |
| `sign` (`.app` / `.dmg`) | :badge[macOS]{variant="warning"} | `codesign` (unlock keychain on headless CI). |
| `sign` (`.exe`) | :badge[Windows]{variant="warning"} | `signtool` on `PATH` (no cross-signing). |
| `notarize` | :badge[macOS]{variant="warning"} | `ditto`, `xcrun notarytool`, `xcrun stapler` (supports base64 `.p8` in `ETCH_APPLE_API_KEY`). |
| `package --format dmg` | :badge[macOS]{variant="warning"} | `hdiutil`. |

## `etch i18n`

Compiles `locales/*.json` ICU catalogs into zero-allocation Go tables (`catalog_gen.go`). Defaults read from `etch.json`'s `i18n` block.

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `gen` | `i18n gen [--dir locales] [--source en] [--pkg] [-o catalog_gen.go] [--lookup]` | Compile catalogs into static Go code. |
| `sync` | `i18n sync [--dir locales] [--source en] [--state .i18n-state.json]` | Sync targets with source, trim plurals, track drift. |
| `check` | `i18n check [--dir] [--source] [--state] [--scan] [--strict]` | Validate ICU syntax, placeholders, plurals, drift, unused keys. |
| `extract` | `i18n extract [--dir] [--source] [--scan .] [--state]` | Extract inline `i18n.T("...")` calls into source catalog. |

See [Internationalization (`i18n`)](../guides/platform-and-system/i18n-and-localization.md).

## `etch trace`

Converts recordings from `go tool etch ctl trace stop -o trace.json`:

| Symbol | Signature | Behavior |
| :--- | :--- | :--- |
| `export` | `trace export <input.json> [-o <file>]` | Chrome/Perfetto Trace Event JSON (stdout if no `-o`). |
| `gen-test` | `trace gen-test <input.json> [-o <file>] [--pkg app_test] [--name replayTrace]` | Go [`ui/uitest`](../guides/tooling-and-testing/testing-with-uitest.md) replay helper. |

## `etch ctl`

Connects to a running dev/probe session over local IPC. Persistent flags: `--addr`, `--json`, `--timeout`; utility commands: `sessions`, `raw <cmd> [args...]`. Full reference: [Automation, Control Plane, and Probing](../guides/tooling-and-testing/ctl-automation-and-probing.md).

## `etch version`

Prints `etch v<version> (<os>/<arch>)`.

## `etch completion`

Generates dynamic completions (`etch __complete`) including subcommands, flags, platforms, identities, `etch.json` locales, and live dev-session tokens/windows/locales (50ms budget).

```text
go tool etch completion [bash|zsh|fish|powershell] [--no-descriptions]
```

::::tabs{group="shell" label="Shell"}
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

### Development, Probing and Control Plane

| Variable | Values | Behavior |
| :--- | :--- | :--- |
| `ETCH_DEV` | `1` | Marks dev mode (set by `etch dev`); enables handover and dev hooks. |
| `ETCH_DEV_CTL` | socket / `127.0.0.1:PORT` | Primary control-plane address (overrides `ETCH_PROBE_ADDR`). |
| `ETCH_PROBE_ADDR` | socket / `127.0.0.1:PORT` | Standalone opt-in loopback/Unix control server (`0` overhead when unset). |
| `ETCH_PROBE` | `off`, `default`, `all`, CSV | Initial probe mask. |
| `ETCH_PROBE_OVERLAY` | `off`, `damage`, `clips`, `rebuilds`, `layout`, `hits`, `all` | Initial visual debug overlay. |
| `ETCH_DEV_HOST` | socket / `tcp://127.0.0.1:PORT` | Process A Scene Host IPC address (`--live`). |
| `ETCH_DEV_STATE` | file path | One-shot JSON state snapshot read and deleted on startup. |
| `ETCH_DEV_SESSIONS_FILE` | file path | Override active dev-session discovery registry path. |
| `ETCH_DEV_SUPERVISED` | non-empty | Suppresses standalone session auto-registration under `etch dev`. |

### GPU, Frame Pacing and Rendering

| Variable | Scope | Behavior |
| :--- | :--- | :--- |
| `ETCH_UNCAPPED` | All (`1`/`0`) | Disables VSync pacing for throughput benchmarking. |
| `ETCH_D3D12_DEBUG` | Windows (`1`) | Enables `ID3D12Debug` validation layer. |
| `ETCH_D3D12_ROV` | Windows (`1`) | Opts into D3D12 Rasterizer Ordered Views. |
| `ETCH_D3D12_SCISSORED_PER_GROUP` | Windows (`1`) | Per-group scissor binning diagnostic mode. |
| `ETCH_NO_GPU_PREWARM` | Win / Linux (`1`) | Disables background startup GPU pre-warming. |
| `ETCH_VK_VALIDATION` | Linux (`1`) | Enables Khronos Vulkan validation layers. |
| `ETCH_SHADER_SOURCE` | macOS (`1`) | Compiles built-in Metal shaders from embedded MSL instead of `.metallib`. |
| `ETCH_METAL_STAGED_BLIT` | macOS (`1`) | Forces staged blit uploads instead of UMA direct uploads. |

### Localization, Paths and Testing

| Variable | Values | Behavior |
| :--- | :--- | :--- |
| `ETCH_LOCALE` | BCP 47 tag | Overrides launch OS locale (`zh-Hans`, `en-XA`, `ar-XB`). |
| `ETCH_DIRECTION` | `ltr` / `rtl` | Overrides launch layout direction. |
| `ETCH_RESOURCES` | dir path | Overrides `sys/paths.Get(paths.Resources)`. |
| `ETCH_UPDATE_GOLDENS` | `1` | `uitest.AssertGolden` writes/updates reference PNGs. |
| `ETCH_GOLDEN_DIFF_DIR` | dir path | Writes `.actual.png`, `.expected.png`, `.diff.png` on golden mismatch. |

### Signing, Notarization and Updates

| Variable | Used By | Behavior |
| :--- | :--- | :--- |
| `ETCH_APPLE_SIGN_IDENTITY` | `sign` | Default macOS `codesign` identity (fallback `"-"`). |
| `ETCH_APPLE_API_KEY` | `notarize` | `.p8` path, PEM, or base64 key. |
| `ETCH_APPLE_API_KEY_ID` | `notarize` | App Store Connect API Key ID. |
| `ETCH_APPLE_API_ISSUER` | `notarize` | App Store Connect Issuer UUID. |
| `ETCH_APPLE_ID` | `notarize` | Apple ID email. |
| `ETCH_APPLE_APP_PASSWORD` | `notarize` | App-specific password. |
| `ETCH_APPLE_TEAM_ID` | `notarize` | Apple Developer Team ID. |
| `ETCH_APPLE_KEYCHAIN_PROFILE` | `notarize` | Stored `notarytool` keychain profile. |
| `ETCH_APPLE_KEYCHAIN` | `notarize` | Custom keychain file for profile. |
| `ETCH_WINDOWS_CERT` | `sign` | Default `.pfx` certificate path. |
| `ETCH_WINDOWS_CERT_PASSWORD` | `sign` | `.pfx` password. |
| `ETCH_WINDOWS_TIMESTAMP_URL` | `sign` | RFC 3161 timestamp server URL. |
| `ETCH_UPDATER_PRIVATE_KEY` | `build` | Ed25519 key(s) or file path for signed archives, manifests, and deltas. |
| `ETCH_UPDATER_ALLOW_HTTP` | `build` (`1`) | Permits non-loopback `http://` update URLs (loopback always allowed). |
