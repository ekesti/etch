+++
title = "Contributing to Etch"
nav_title = "Contributing"
description = "Development shell setup (Nix/direnv), pure-Go build and test verification gates, docs site preview, and repository invariants for Etch contributors."
+++

# Contributing to Etch

Application developers do **not** need Nix or anything below to use `ekesti.dev/etch`. This page covers working directly on the [Etch repository](https://github.com/ekesti/etch).

## Development Environment

The repository ships a reproducible [`flake.nix`](https://github.com/ekesti/etch/blob/main/flake.nix) dev shell pinning Go 1.27 (`CGO_ENABLED=0`), `golangci-lint`, `gopls`, Vulkan loader/validation layers, and `bun` (for the docs site):

```sh [terminal]
nix develop
# or, with direnv installed:
direnv allow
```

## Verification Gates

Run the full verification gate pipeline before opening a pull request — Linux testing is Wayland-only (use headless `ui/uitest` in `go test`, never `Xvfb`):

```lineform
@title "Contributor Verification Gate Pipeline"

grid cols=2 col_gap=2.0 row_gap=1.4 align=center {
  g1: box "1. Codegen" row=1 col=1 sub="shaders · i18n gen" detail="Regenerate AOT *.etch.wgsl shaders and i18n catalogs when sources change"
  g2: box "2. Build & Vet" row=1 col=2 sub="CGO_ENABLED=0" fill=hatch detail="Pure-Go compile and static analysis across all packages"
  g4: box "4. Race Detector" row=2 col=1 sub="CGO_ENABLED=1 -race" color=blue detail="Concurrent safety across ui, kit, internal/rt, sys, examples, cmd/etch"
  g3: box "3. ui/uitest & DAG" row=2 col=2 sub="go test -count=1" accent detail="Headless Noop/Software tests plus TestSemanticTierImportDAG"
  g5: box "5. Cross-Compile" row=3 col=1 sub="darwin · win · linux" color=cyan detail="CGO_ENABLED=0 go build and go vet across all three target OSes"
  g6: chip "6. Docs Check" row=3 col=2 sub="prophecy check + build" color=green detail="bun run check (prophecy check --strict) and bun run build"
}

g1#e -> g2#w style=signal
g2#s -> g3#n style=signal
g3#w -> g4#e style=signal accent
g4#s -> g5#n style=signal
g5#e -> g6#w style=signal color=green
```

```sh [verify.sh]
# 1. Regenerate AOT shaders and i18n catalogs when *.etch.wgsl or locales/*.json changed
go tool etch shaders && go tool etch i18n gen

# 2. Pure-Go zero-CGO compile and static analysis
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...

# 3. Headless ui/uitest suite and package boundary checks (imports_test.go)
CGO_ENABLED=0 go test -count=1 ./...

# 4. Race detector (requires a C toolchain)
CGO_ENABLED=1 go test -race -count=1 ./ui/... ./kit/... ./internal/rt/... ./internal/update/... ./sys/... ./examples/... ./cmd/etch/...
```

For cross-platform changes, verify `GOOS=linux`, `GOOS=darwin`, and `GOOS=windows` with `CGO_ENABLED=0 go build ./... && go vet ./...` (matching [`.github/workflows/ci.yml`](https://github.com/ekesti/etch/blob/main/.github/workflows/ci.yml)).

## Documentation Site

The docs live under [`docs/`](https://github.com/ekesti/etch/tree/main/docs) and build with Prophecy (`bun`):

```sh [terminal]
cd docs
bun install --frozen-lockfile
bun run dev            # local preview
bun run check          # prophecy check --strict
bun run build          # production SSR/static build
```

## Repository Conventions

- **Package DAG and zero leaks:** Keep `examples/` and `kit/*` free of `internal/*` imports (and keep `kit/*` and `ui/uitest` free of root `etch` imports), enforced by `TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go).
- **Formatting:** Preserve `gofmt` formatting on touched Go files.
- **Software backend:** Keep `internal/gpu/software` sampling and rendering deterministic and slot-invariant; preserve TBDR nested offscreen RT non-memoryless lowering invariants in `internal/gfx/gpu/rdg.go`.
- **Dev runner:** Keep `cmd/etch/internal/devcmd` child builds pure Go (`CGO_ENABLED=0`) with `PWD` aligned to `cmd.Dir`.
- **Platform parity:** When changing OS bindings, check `*_darwin.go`, `*_windows.go`, and `*_linux.go` counterparts (Linux is Wayland-only via `wlx` + `godbus/dbus`; never add X11 dependencies).
- **Docs hygiene:** Keep human mental models in `/guides/*`, exhaustive agent-first API tables in `/reference/*`, avoid ` & ` or ` / ` in headings that may be `#anchor`-linked, and verify Lineform SVGs stay within `W/H <= 3.0` and width `<= 960px`.
