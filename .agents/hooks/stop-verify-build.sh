#!/usr/bin/env bash
set -euo pipefail

python3 -c '
import json
import os
import shutil
import subprocess
import sys

def allow():
    print(json.dumps({"decision": "allow"}))
    sys.exit(0)

def cont(reason: str):
    print(json.dumps({"decision": "continue", "reason": reason}))
    sys.exit(0)

try:
    payload = json.load(sys.stdin)
except Exception:
    allow()

# Prevent infinite continuation loops
if payload.get("continuationActive"):
    allow()

# Only gate normal turn completion
if payload.get("terminationReason") != "NO_TOOL_CALL":
    allow()

cwd = payload.get("cwd") or os.path.abspath(os.path.join(os.getcwd(), ".."))
if not os.path.isfile(os.path.join(cwd, "go.mod")):
    allow()

# Check if any .go or .templ files are modified/untracked
git = shutil.which("git")
dirty = False
if git:
    st = subprocess.run([git, "-C", cwd, "status", "--porcelain"], capture_output=True, text=True)
    for line in st.stdout.splitlines():
        fname = line[3:].strip()
        if fname.endswith((".go", ".templ")):
            dirty = True
            break

if not dirty:
    allow()

check_script = os.path.join(cwd, "scripts", "check.sh")
if not os.path.isfile(check_script):
    cont("Missing ./scripts/check.sh required for containerized sanity checks.")

res = subprocess.run([check_script, "all"], cwd=cwd, capture_output=True, text=True)
if res.returncode != 0:
    out = (res.stdout + "\n" + res.stderr).strip()
    if len(out) > 1500:
        out = out[:1500] + "\n...[truncated]"
    cont(f"Containerized verification failed (`./scripts/check.sh all`). Fix the issue before finishing:\n{out}")

allow()
'
