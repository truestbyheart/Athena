#!/usr/bin/env bash
# PreToolUse guard for Athena's agy runtime workspace (write_file|edit_file).
# Parses Antigravity's camelCase stdin payload (.toolCall.args.Path, .cwd),
# resolves symlinks/traversal via realpath, fails closed on missing jq or
# unparseable payloads, and returns {"decision":"allow"|"deny","reason":"..."}.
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
if [ -z "$PAYLOAD" ]; then
  allow
fi
if ! command -v jq >/dev/null 2>&1; then
  deny "BLOCKED by runtime-scope-guard: jq is required to validate write targets."
fi

if ! printf '%s' "$PAYLOAD" | jq empty >/dev/null 2>&1; then
  deny "BLOCKED by runtime-scope-guard: malformed hook payload."
fi

TARGET_PATH="$(printf '%s' "$PAYLOAD" | jq -r '.toolCall.args.Path // .toolCall.args.path // .toolCall.args.TargetFile // .toolCall.args.file_path // .tool_input.Path // .tool_input.path // .parameters.Path // .parameters.path // ""')"
CWD="$(printf '%s' "$PAYLOAD" | jq -r '.cwd // ""')"

if [ -z "$TARGET_PATH" ]; then
  deny "BLOCKED by runtime-scope-guard: missing target path in write/edit tool call."
fi

# Block any explicit parent-directory traversal immediately.
case "$TARGET_PATH" in
  *".."*)
    deny "BLOCKED by runtime-scope-guard: path traversal is forbidden (attempted: $TARGET_PATH)"
    ;;
esac

if [ -z "$CWD" ]; then
  deny "BLOCKED by runtime-scope-guard: missing workspace cwd."
fi

# Canonicalize CWD and target path to defeat symlink escapes (e.g. ln -s AGENTS.md output/pwn).
CANON_CWD="${CWD%/}"
if command -v realpath >/dev/null 2>&1; then
  CANON_CWD="$(realpath "$CANON_CWD" 2>/dev/null || printf '%s' "$CANON_CWD")"
fi

CANDIDATE="$TARGET_PATH"
if [[ "$TARGET_PATH" != /* ]]; then
  CANDIDATE="${CANON_CWD}/${TARGET_PATH#./}"
fi

RESOLVED="$CANDIDATE"
if command -v realpath >/dev/null 2>&1; then
  if realpath -m "$CANDIDATE" >/dev/null 2>&1; then
    RESOLVED="$(realpath -m "$CANDIDATE")"
  else
    # macOS BSD realpath lacks -m; resolve existing parent dir + basename.
    PARENT_DIR="$(dirname "$CANDIDATE")"
    BASE_NAME="$(basename "$CANDIDATE")"
    if [ -e "$CANDIDATE" ] || [ -L "$CANDIDATE" ]; then
      RESOLVED="$(realpath "$CANDIDATE" 2>/dev/null || printf '%s' "$CANDIDATE")"
    elif [ -d "$PARENT_DIR" ]; then
      RESOLVED="$(realpath "$PARENT_DIR" 2>/dev/null || printf '%s' "$PARENT_DIR")/${BASE_NAME}"
    fi
  fi
fi

# Ensure resolved path is strictly inside CANON_CWD.
if [[ "$RESOLVED" != "$CANON_CWD"/* ]]; then
  deny "BLOCKED by runtime-scope-guard: writes outside the active language silo are forbidden (attempted: $TARGET_PATH)"
fi

REL_PATH="${RESOLVED#"$CANON_CWD"/}"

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
