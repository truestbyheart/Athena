#!/usr/bin/env bash
# PostToolUse guard for Athena's agy runtime workspace (write_file|edit_file).
# Parses Antigravity's camelCase payload (.toolCall.args.Path, .cwd), resolves
# relative paths against .cwd, verifies JSON files have no markdown fences and
# pass jq validation, and returns {"overwriteResult":"..."} on violation.
set -euo pipefail

ok() {
  printf '{}\n'
  exit 0
}

flag_error() {
  local msg="$1"
  if command -v jq >/dev/null 2>&1; then
    jq -nc --arg m "$msg" '{"overwriteResult":$m}'
  else
    printf '{"overwriteResult":"INVALID JSON detected by runtime-json-guard"}\n'
  fi
  exit 0
}

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ] || ! command -v jq >/dev/null 2>&1; then
  ok
fi

TARGET_PATH="$(printf '%s' "$PAYLOAD" | jq -r '.toolCall.args.Path // .toolCall.args.path // .toolCall.args.TargetFile // .toolCall.args.file_path // .tool_input.Path // .tool_input.path // .parameters.Path // .parameters.path // ""' 2>/dev/null || true)"
CWD="$(printf '%s' "$PAYLOAD" | jq -r '.cwd // ""' 2>/dev/null || true)"

if [ -z "$TARGET_PATH" ]; then
  ok
fi

RESOLVED_PATH="$TARGET_PATH"
if [[ "$TARGET_PATH" != /* ]] && [ -n "$CWD" ]; then
  RESOLVED_PATH="${CWD%/}/${TARGET_PATH#./}"
fi

if [ ! -f "$RESOLVED_PATH" ]; then
  ok
fi

case "$RESOLVED_PATH" in
  *.json)
    if head -c 64 "$RESOLVED_PATH" | grep -Eq '^[[:space:]]*```'; then
      flag_error "BLOCKED by runtime-json-guard: $TARGET_PATH starts with a markdown code fence. Rewrite it as raw JSON starting with { and ending with }."
    fi
    if ! jq empty "$RESOLVED_PATH" >/dev/null 2>&1; then
      ERR_MSG="$(jq empty "$RESOLVED_PATH" 2>&1 || true)"
      flag_error "BLOCKED by runtime-json-guard: $TARGET_PATH is invalid JSON ($ERR_MSG). Fix the syntax immediately."
    fi
    ;;
esac

ok
