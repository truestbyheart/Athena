#!/usr/bin/env bash
# PreToolUse guard for Athena's isolated agy runtime workspace.
# Blocks writes/edits targeting read-only directories (input/, .agents/, .gemini/)
# or path traversal outside the session workspace.
set -euo pipefail

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ]; then
  exit 0
fi

TARGET_PATH=""
if command -v jq >/dev/null 2>&1; then
  TARGET_PATH="$(printf '%s' "$PAYLOAD" | jq -r '.tool_input.Path // .tool_input.path // .parameters.Path // .parameters.path // ""' 2>/dev/null || true)"
fi

if [ -z "$TARGET_PATH" ]; then
  exit 0
fi

# Block parent-directory traversal or protected runtime directories
case "$TARGET_PATH" in
  *".."*|*"/.agents/"*|".agents/"*|*"/.gemini/"*|".gemini/"*|*"/input/"*|"input/"*|*"/AGENTS.md"|"AGENTS.md")
    echo "BLOCKED by runtime-scope-guard: writes are only permitted under ./output/ (attempted: $TARGET_PATH)" >&2
    exit 2
    ;;
esac

exit 0
