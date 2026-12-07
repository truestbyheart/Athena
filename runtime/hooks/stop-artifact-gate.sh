#!/usr/bin/env bash
# Stop hook for Athena's agy runtime workspace.
# Checks input/active_turn.json to ensure every expected artifact exists and
# passes verification before allowing the agent loop to stop.
set -euo pipefail

allow() {
  printf '{"decision":"allow"}\n'
  exit 0
}

cont() {
  local reason="$1"
  if command -v jq >/dev/null 2>&1; then
    jq -nc --arg r "$reason" '{"decision":"continue","reason":$r}'
  else
    printf '{"decision":"continue","reason":"Required output artifact is missing or invalid."}\n'
  fi
  exit 0
}

PAYLOAD="$(cat || true)"
if [ -z "$PAYLOAD" ] || ! command -v jq >/dev/null 2>&1; then
  allow
fi

CONTINUATION_ACTIVE="$(printf '%s' "$PAYLOAD" | jq -r '.continuationActive // false' 2>/dev/null || echo "false")"
TERM_REASON="$(printf '%s' "$PAYLOAD" | jq -r '.terminationReason // ""' 2>/dev/null || true)"
CWD="$(printf '%s' "$PAYLOAD" | jq -r '.cwd // ""' 2>/dev/null || true)"

# Avoid infinite loops and respect hard termination conditions.
if [ "$CONTINUATION_ACTIVE" = "true" ]; then
  allow
fi
case "$TERM_REASON" in
  ERROR|USER_CANCELED|MAX_INVOCATIONS|MAX_FORCED_INVOCATIONS|MAX_TOKEN_BUDGET_EXCEEDED|TERMINAL_CUSTOM_HOOK)
    allow
    ;;
esac

if [ -z "$CWD" ] || [ ! -f "$CWD/input/active_turn.json" ]; then
  allow
fi

OUT_DIR="$(jq -r '.output_dir // "output"' "$CWD/input/active_turn.json" 2>/dev/null || echo "output")"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
VERIFIER="$SCRIPT_DIR/../kit/verify_artifact.sh"

MISSING=""
while IFS= read -r fname; do
  [ -z "$fname" ] && continue
  TARGET="${CWD%/}/${OUT_DIR#./}/${fname}"
  if [ -x "$VERIFIER" ]; then
    if ! ERR="$("$VERIFIER" "$TARGET" 2>&1)"; then
      MISSING="${MISSING}${fname} (${ERR}); "
    fi
  else
    if [ ! -s "$TARGET" ]; then
      MISSING="${MISSING}${fname} (missing or empty); "
    elif [[ "$TARGET" == *.json ]] && ! jq empty "$TARGET" >/dev/null 2>&1; then
      MISSING="${MISSING}${fname} (invalid JSON); "
    fi
  fi
done < <(jq -r '.expected_files[]? // empty' "$CWD/input/active_turn.json" 2>/dev/null || true)

if [ -n "$MISSING" ]; then
  cont "Required output artifact check failed in ${OUT_DIR}/: ${MISSING}Write raw valid artifact(s) matching schema-self-healer before finishing."
fi

allow
