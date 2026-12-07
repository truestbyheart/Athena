#!/usr/bin/env bash
# Deterministic artifact verifier for Athena runtime hooks and tests.
# Usage: verify_artifact.sh <path>
set -euo pipefail

if [ "$#" -lt 1 ] || [ -z "$1" ]; then
  echo "usage: verify_artifact.sh <path>" >&2
  exit 2
fi

TARGET="$1"
if [ ! -f "$TARGET" ]; then
  echo "file does not exist" >&2
  exit 1
fi
if [ ! -s "$TARGET" ]; then
  echo "file is empty" >&2
  exit 1
fi

case "$TARGET" in
  *.json)
    if head -c 64 "$TARGET" | grep -Eq '^[[:space:]]*```'; then
      echo "starts with markdown code fence" >&2
      exit 1
    fi
    if command -v jq >/dev/null 2>&1; then
      if ! jq empty "$TARGET" >/dev/null 2>&1; then
        echo "invalid JSON syntax" >&2
        exit 1
      fi
    fi
    ;;
esac

exit 0
