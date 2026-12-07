#!/usr/bin/env bash
# PreToolUse guard for Athena's agy runtime workspace (run_command).
# Blocks secret/env inspection, path escapes, and mutations to protected directories.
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
    printf '{"decision":"deny","reason":"BLOCKED by runtime-command-guard"}\n'
  fi
  exit 0
}

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ] || ! command -v jq >/dev/null 2>&1; then
  allow
fi

CMD="$(printf '%s' "$PAYLOAD" | jq -r '.toolCall.args.CommandLine // .toolCall.args.commandLine // .tool_input.CommandLine // ""' 2>/dev/null || true)"
if [ -z "$CMD" ]; then
  allow
fi

# 1. Block secret/environment inspection.
if printf '%s' "$CMD" | grep -Eq '(^|[;&|[:space:]])(env|printenv|zfleak)([[:space:]]|$)|/proc/self/environ|GEMINI_API_KEY|SESSION_SECRET|GOOGLE_CLIENT_SECRET'; then
  deny "BLOCKED by runtime-command-guard: inspecting environment variables or secrets is forbidden."
fi

# 2. Block parent-directory traversal or host/DB access outside the silo.
if printf '%s' "$CMD" | grep -Eq '(\.\./|/etc/|/data/athena\.db|~/\.gemini|/home/athena/\.gemini)'; then
  deny "BLOCKED by runtime-command-guard: accessing paths outside the active language silo is forbidden."
fi

# 3. Block mutating protected runtime guardrails or archived exams.
if printf '%s' "$CMD" | grep -Eq '(rm|mv|cp|chmod|chown|sed[[:space:]]+-i|tee|>)[[:space:]].*(\.agents|\.gemini|AGENTS\.md|GEMINI\.md|(^|[[:space:]])(\./)?(input|exams)/)'; then
  deny "BLOCKED by runtime-command-guard: modifying read-only guardrails, inputs, or archived exams is forbidden."
fi

allow
