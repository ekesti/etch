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

Run the relevant checks before opening a pull request:

```sh [verify.sh]
# Regenerate AOT shaders and i18n catalogs when *.etch.wgsl or locales/*.json changed
go tool etch shaders && go tool etch i18n gen

# Pure-Go zero-CGO compile and static analysis
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...

# Headless ui/uitest suite and package boundary checks
CGO_ENABLED=0 go test -count=1 ./...

# Race detector (requires a C toolchain)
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
```

## Repository Conventions

- **Package DAG:** Keep `examples/` and `kit/*` free of `internal/*` imports (enforced by `TestSemanticTierImportDAG` and `TestNoExportedInternalTypeLeaks` in [`imports_test.go`](https://github.com/ekesti/etch/blob/main/imports_test.go)).
- **Formatting:** Preserve `gofmt` formatting on touched Go files.
- **Software backend:** Keep `internal/gpu/software` sampling and rendering deterministic and slot-invariant.
- **Dev runner:** Keep `cmd/etch/internal/devcmd` child builds pure Go (`CGO_ENABLED=0`) with `PWD` aligned to `cmd.Dir`.
- **Platform parity:** When changing OS bindings, check `*_darwin.go`, `*_windows.go`, and `*_linux.go` counterparts.
