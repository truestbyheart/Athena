#!/usr/bin/env bash
set -euo pipefail

MODE="${1:-all}"
IMAGE_NAME="athena-check:local"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if ! command -v docker >/dev/null 2>&1; then
  echo "error: docker CLI not found. All Athena sanity checks must run in a container." >&2
  exit 1
fi

if ! docker info >/dev/null 2>&1; then
  echo "error: Docker daemon is not running. Start Docker Desktop and re-run ./scripts/check.sh." >&2
  exit 1
fi

# Build check image once (cached by Docker layers)
if ! docker image inspect "$IMAGE_NAME" >/dev/null 2>&1; then
  echo "Building $IMAGE_NAME from Dockerfile.check..." >&2
  docker build -q -f "$ROOT_DIR/Dockerfile.check" -t "$IMAGE_NAME" "$ROOT_DIR" >/dev/null
fi

case "$MODE" in
  templ)
    CMD="templ generate"
    ;;
  vet)
    CMD="go vet ./..."
    ;;
  test)
    CMD="go test -race ./..."
    ;;
  build)
    CMD="go build ./..."
    ;;
  all)
    CMD="if find . -name '*.templ' -not -path './.git/*' -not -path './.agents/*' | grep -q .; then templ generate; fi && go vet ./... && go test -race ./..."
    ;;
  *)
    echo "Usage: $0 [all|templ|vet|test|build]" >&2
    exit 2
    ;;
esac

docker run --rm \
  -v "$ROOT_DIR:/workspace" \
  -v athena-go-mod-cache:/go/pkg/mod \
  -v athena-go-build-cache:/root/.cache/go-build \
  -w /workspace \
  "$IMAGE_NAME" \
  bash -c "$CMD"
