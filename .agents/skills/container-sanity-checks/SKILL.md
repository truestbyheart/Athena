---
name: container-sanity-checks
description: >-
  Runs all Athena build, template generation, vet, and race-test sanity checks
  inside a reproducible Docker container via ./scripts/check.sh. Use whenever
  running templ generate, go vet, go test, or go build so checks never rely on
  host Go/CGO toolchains.
---

# Containerized Sanity Checks

All Go and `templ` sanity checks in Athena **must** execute inside Docker using `./scripts/check.sh` (backed by `Dockerfile.check`). Direct host invocations of `go test`, `go vet`, `go build`, or `templ generate` are blocked by `.agents/hooks/pre-command-guard.sh`.

## Canonical Commands

- **Full verification** (`templ generate` if `.templ` exists + `go vet ./...` + `go test -race ./...`):
  ```bash
  ./scripts/check.sh all
  ```
- **Targeted modes**:
  - `./scripts/check.sh templ` — run `templ generate` in container
  - `./scripts/check.sh vet` — run `go vet ./...` in container
  - `./scripts/check.sh test` — run `go test -race ./...` in container
  - `./scripts/check.sh build` — run `go build ./...` in container

## How It Stays Fast
- `Dockerfile.check` pre-installs `templ` on `golang:1.24-bookworm` (which includes `gcc` required for `-race`).
- `./scripts/check.sh` mounts persistent named Docker volumes (`athena-go-mod-cache` and `athena-go-build-cache`) so module downloads and build caches survive across runs.

## Troubleshooting
- **Docker daemon stopped**: Do **not** fall back to host `go` commands. Report that Docker Desktop needs to be running so `./scripts/check.sh` can execute.
- **Image refresh** (if `Dockerfile.check` changes): rebuild with `docker build -f Dockerfile.check -t athena-check:local .`.
