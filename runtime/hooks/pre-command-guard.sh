#!/usr/bin/env bash
# PreToolUse guard for Athena's agy runtime workspace (run_command).
# Fails closed on missing jq or malformed payloads; blocks secret/env inspection,
# cross-tenant paths, symlinks, and mutations to protected directories.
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
if [ -z "$PAYLOAD" ]; then
  allow
fi
if ! command -v jq >/dev/null 2>&1; then
  deny "BLOCKED by runtime-command-guard: jq is required to validate commands."
fi
if ! printf '%s' "$PAYLOAD" | jq empty >/dev/null 2>&1; then
  deny "BLOCKED by runtime-command-guard: malformed hook payload."
fi

CMD="$(printf '%s' "$PAYLOAD" | jq -r '.toolCall.args.CommandLine // .toolCall.args.commandLine // .toolCall.args.command // .tool_input.CommandLine // ""')"
if [ -z "$CMD" ]; then
  allow
fi

# 1. Block secret/environment inspection (including pipelines, subshells, full paths, /proc, python os.environ).
if printf '%s' "$CMD" | grep -Eq '(^|[;&|[:space:]`$(\/])(env|printenv|zfleak|export|declare|typeset|set)([[:space:];&|)]|$)|/proc/|os\.environ|GEMINI_API_KEY|SESSION_SECRET|GOOGLE_CLIENT_SECRET'; then
  deny "BLOCKED by runtime-command-guard: inspecting environment variables or secrets is forbidden."
fi

# 2. Block parent-directory traversal, cross-tenant /data access, or host/home paths.
if printf '%s' "$CMD" | grep -Eq '(^|[[:space:]/'"'"'"])\.\.([[:space:]/'"'"'"]|$)|/etc/|/data/|~/\.gemini|\$HOME/\.gemini|/home/athena/\.gemini'; then
  deny "BLOCKED by runtime-command-guard: accessing paths outside the active language silo is forbidden."
fi

# 3. Block symlink creation and low-level overwrite primitives.
if printf '%s' "$CMD" | grep -Eq '(^|[;&|[:space:]])(ln|truncate|dd)([[:space:]]|$)'; then
  deny "BLOCKED by runtime-command-guard: symlink creation and raw file overwrite tools are forbidden."
fi

# 4. Block mutating protected runtime guardrails, inputs, or archived exams (including no-space redirects like >AGENTS.md).
if printf '%s' "$CMD" | grep -Eq '(>|>>|\b(rm|mv|cp|chmod|chown|sed|tee)\b)[^\n]*(\.agents|\.gemini|AGENTS\.md|GEMINI\.md|(^|[[:space:]>/])(\./)?(input|exams)([[:space:]/]|$))'; then
  deny "BLOCKED by runtime-command-guard: modifying read-only guardrails, inputs, or archived exams is forbidden."
fi

allow
