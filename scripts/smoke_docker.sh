#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

BASE_URL="${ATHENA_SMOKE_URL:-http://localhost:8080}"
COOKIE_JAR="$(mktemp)"

cleanup() {
  rm -f "$COOKIE_JAR"
  echo "[smoke] Tearing down docker compose stack..."
  docker compose down --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

wait_for_healthz() {
  local attempts=30
  local i=1
  while [ "$i" -le "$attempts" ]; do
    if curl -fsS "${BASE_URL}/healthz" >/dev/null 2>&1; then
      echo "[smoke] /healthz is healthy (attempt ${i}/${attempts})"
      return 0
    fi
    sleep 1
    i=$((i + 1))
  done
  echo "[smoke] ERROR: ${BASE_URL}/healthz did not become ready within ${attempts}s" >&2
  docker compose logs athena >&2 || true
  return 1
}

echo "[smoke] Starting Athena with docker compose up -d --build..."
docker compose up -d --build

wait_for_healthz

echo "[smoke] Verifying agy CLI is installed and healthy in /healthz..."
HEALTHZ_JSON="$(curl -fsS "${BASE_URL}/healthz")"
if ! grep -q '"agy":"ok"' <<<"$HEALTHZ_JSON"; then
  echo "[smoke] ERROR: /healthz did not report agy=ok: ${HEALTHZ_JSON}" >&2
  exit 1
fi
echo "[smoke] /healthz reports agy=ok: ${HEALTHZ_JSON}"

echo "[smoke] Signing in via demo login POST ${BASE_URL}/auth/demo ..."
curl -fsS -c "$COOKIE_JAR" -X POST "${BASE_URL}/auth/demo" \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "name=Smoke Tester" \
  --data-urlencode "email=smoke@athena.local" >/dev/null

echo "[smoke] Checking authenticated GET ${BASE_URL}/ ..."
ONBOARD_HTML="$(curl -fsS -b "$COOKIE_JAR" "${BASE_URL}/")"
if ! grep -q "Athena" <<<"$ONBOARD_HTML"; then
  echo "[smoke] ERROR: GET / response did not contain 'Athena'" >&2
  exit 1
fi
echo "[smoke] GET / returned 200 and contains Athena."

echo "[smoke] Verifying global runtime harness in /data/workspaces ..."
docker compose exec -T athena test -f /data/workspaces/GEMINI.md
docker compose exec -T athena test -f /data/workspaces/.agents/hooks.json

echo "[smoke] Posting sample onboarding form to POST ${BASE_URL}/api/paths/generate ..."
GEN_HTML="$(curl -fsS -b "$COOKIE_JAR" -X POST "${BASE_URL}/api/paths/generate" \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "target_language=Go" \
  --data-urlencode "current_stack=Python" \
  --data-urlencode "experience=Senior Engineer (5+ yrs)" \
  --data-urlencode "target_goal=Go Concurrency")"
if ! grep -q "sse-connect" <<<"$GEN_HTML"; then
  echo "[smoke] ERROR: POST /api/paths/generate response did not contain 'sse-connect'" >&2
  exit 1
fi
echo "[smoke] POST /api/paths/generate returned SSE stream panel."

echo "[smoke] Restarting athena container to verify clean restart..."
docker compose restart athena

wait_for_healthz

echo "[smoke] Verifying agy CLI is installed and healthy in /healthz..."
HEALTHZ_JSON="$(curl -fsS "${BASE_URL}/healthz")"
if ! grep -q '"agy":"ok"' <<<"$HEALTHZ_JSON"; then
  echo "[smoke] ERROR: /healthz did not report agy=ok: ${HEALTHZ_JSON}" >&2
  exit 1
fi
echo "[smoke] /healthz reports agy=ok: ${HEALTHZ_JSON}"

echo "[smoke] All Docker Compose smoke checks passed!"
