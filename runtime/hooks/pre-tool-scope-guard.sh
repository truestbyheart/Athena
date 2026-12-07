#!/usr/bin/env bash
# PreToolUse guard for Athena's agy runtime workspace (write_file|edit_file).
# Parses Antigravity's camelCase stdin payload (.toolCall.args.Path, .cwd) and
# returns {"decision":"allow"|"deny","reason":"..."} on stdout.
set -euo pipefail

allow() {
  printf '{"decision":"allow"}\n'
  exit 0
}

deny() {
  local reason="$1"
  if command -v jq >/dev/null 2>&1; then
    jq -nc --arg r "$reason" '{"decision":"deny","reason":$r}'
  else
    printf '{"decision":"deny","reason":"BLOCKED by runtime-scope-guard"}\n'
  fi
  exit 0
}

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ] || ! command -v jq >/dev/null 2>&1; then
  allow
fi

TARGET_PATH="$(printf '%s' "$PAYLOAD" | jq -r '.toolCall.args.Path // .toolCall.args.path // .tool_input.Path // .tool_input.path // .parameters.Path // .parameters.path // ""' 2>/dev/null || true)"
CWD="$(printf '%s' "$PAYLOAD" | jq -r '.cwd // ""' 2>/dev/null || true)"

if [ -z "$TARGET_PATH" ]; then
  allow
fi

# Block any parent-directory traversal immediately.
case "$TARGET_PATH" in
  *".."*)
    deny "BLOCKED by runtime-scope-guard: path traversal is forbidden (attempted: $TARGET_PATH)"
    ;;
esac

# Normalize absolute path inside CWD to a relative path; block absolute paths outside CWD.
REL_PATH="$TARGET_PATH"
if [[ "$TARGET_PATH" == /* ]]; then
  if [ -n "$CWD" ]; then
    CLEAN_CWD="${CWD%/}"
    if [[ "$TARGET_PATH" == "$CLEAN_CWD"/* ]]; then
      REL_PATH="${TARGET_PATH#"$CLEAN_CWD"/}"
    else
      deny "BLOCKED by runtime-scope-guard: writes outside the active language silo are forbidden (attempted: $TARGET_PATH)"
    fi
  else
    deny "BLOCKED by runtime-scope-guard: absolute path outside workspace is forbidden (attempted: $TARGET_PATH)"
  fi
fi

# Strip leading ./ if present.
while [[ "$REL_PATH" == ./* ]]; do
  REL_PATH="${REL_PATH#./}"
done

# Block protected runtime directories and constitution files.
case "$REL_PATH" in
  ".agents"|".agents/"*|*"/.agents/"*|".gemini"|".gemini/"*|*"/.gemini/"*|"input"|"input/"*|*"/input/"*|"exams"|"exams/"*|*"/exams/"*|"AGENTS.md"|*"/AGENTS.md"|"GEMINI.md"|*"/GEMINI.md")
    deny "BLOCKED by runtime-scope-guard: protected path is read-only (attempted: $TARGET_PATH)"
    ;;
esac

# Allow writes ONLY under output/ or reports/.
case "$REL_PATH" in
  "output/"*|"reports/"*)
    allow
    ;;
  *)
    deny "BLOCKED by runtime-scope-guard: writes are only permitted under ./output/ or ./reports/ (attempted: $TARGET_PATH)"
    ;;
esac
