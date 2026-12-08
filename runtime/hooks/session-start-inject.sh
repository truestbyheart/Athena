#!/usr/bin/env bash
# SessionStart hook for Athena's persistent per-language agy runtime silo.
# Injects a systemMessage reminding the agent of the active language track,
# protected paths, canonical memory files, and required output contract.
set -euo pipefail

PAYLOAD="$(cat || true)"
CWD=""
if [ -n "$PAYLOAD" ] && command -v jq >/dev/null 2>&1; then
  CWD="$(printf '%s' "$PAYLOAD" | jq -r '.cwd // ""' 2>/dev/null || true)"
fi

TRACK_INFO="Athena Runtime Silo active."
if [ -n "$CWD" ] && [ -f "$CWD/input/active_turn.json" ] && command -v jq >/dev/null 2>&1; then
  LANG_NAME="$(jq -r '.target_language // ""' "$CWD/input/active_turn.json" 2>/dev/null || true)"
  OP_NAME="$(jq -r '.operation // ""' "$CWD/input/active_turn.json" 2>/dev/null || true)"
  OUT_DIR="$(jq -r '.output_dir // "output"' "$CWD/input/active_turn.json" 2>/dev/null || true)"
  if [ -n "$LANG_NAME" ]; then
    TRACK_INFO="Athena Runtime Silo active for target_language=${LANG_NAME} (operation=${OP_NAME:-unknown}, output_dir=${OUT_DIR})."
  fi
fi

MSG="${TRACK_INFO} Follow AGENTS.md, GEMINI.md, and .agents/rules/*.md. Read @input/silo_context.md and @reports/progress_report.json when present instead of re-deriving settled mastery. Only write under ./output/ and ./reports/; never modify AGENTS.md, GEMINI.md, .agents/, .gemini/, ./input/, or ./exams/. Emit raw valid JSON matching schema-self-healer."

if command -v jq >/dev/null 2>&1; then
  jq -nc --arg msg "$MSG" '{"injectSteps":[{"systemMessage":{"systemMessage":$msg}}]}'
else
  printf '{"injectSteps":[{"systemMessage":{"systemMessage":"Athena Runtime Silo active. Follow AGENTS.md and .agents/rules/*.md. Only write raw valid JSON under ./output/ and ./reports/."}}]}\n'
fi
exit 0
