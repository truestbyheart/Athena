#!/usr/bin/env bash
# PostToolUse guard for Athena's isolated agy runtime workspace.
# Verifies that any JSON file written under ./output/*.json is raw valid JSON
# without markdown code fences.
set -euo pipefail

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ]; then
  exit 0
fi

TARGET_PATH=""
if command -v jq >/dev/null 2>&1; then
  TARGET_PATH="$(printf '%s' "$PAYLOAD" | jq -r '.tool_input.Path // .tool_input.path // .parameters.Path // .parameters.path // ""' 2>/dev/null || true)"
fi

if [ -z "$TARGET_PATH" ] || [ ! -f "$TARGET_PATH" ]; then
  exit 0
fi

case "$TARGET_PATH" in
  *.json)
    if grep -q '```' "$TARGET_PATH"; then
      echo "BLOCKED by runtime-json-guard: $TARGET_PATH contains markdown fences. Write raw JSON starting with { and ending with }." >&2
      exit 2
    fi
    if command -v jq >/dev/null 2>&1; then
      if ! jq empty "$TARGET_PATH" >/dev/null 2>&1; then
        ERR_MSG="$(jq empty "$TARGET_PATH" 2>&1 || true)"
        echo "BLOCKED by runtime-json-guard: $TARGET_PATH is invalid JSON: $ERR_MSG" >&2
        exit 2
      fi
    fi
    ;;
esac

exit 0
