#!/usr/bin/env bash
set -euo pipefail

# Run Athena's fixed real-goal evaluation suite inside the Docker runtime
# container (which bundles the static athena-eval binary and agy CLI) and save
# timestamped JSON scorecards under eval/results/.
#
# Usage:
#   zsh -lic "use-project athena && ./scripts/eval_agent.sh"
#   zsh -lic "use-project athena && ./scripts/eval_agent.sh --filter python-to-go"

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if ! command -v docker >/dev/null 2>&1; then
  echo "error: docker CLI not found. Athena eval runs inside Docker." >&2
  exit 1
fi

if ! docker info >/dev/null 2>&1; then
  echo "error: Docker daemon is not running. Start Docker Desktop and re-run ./scripts/eval_agent.sh." >&2
  exit 1
fi

mkdir -p eval/results

docker compose build athena >/dev/null
exec docker compose run --rm \
  --entrypoint /app/athena-eval \
  -v "$ROOT_DIR/eval:/app/eval" \
  athena "$@"
