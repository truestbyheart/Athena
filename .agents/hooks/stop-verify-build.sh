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
dirty_go = False
dirty_templ = False
if git:
    st = subprocess.run([git, "-C", cwd, "status", "--porcelain"], capture_output=True, text=True)
    for line in st.stdout.splitlines():
        fname = line[3:].strip()
        if fname.endswith(".go"):
            dirty_go = True
        if fname.endswith(".templ"):
            dirty_templ = True

if not dirty_go and not dirty_templ:
    allow()

def run_check(cmd, label):
    res = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True)
    if res.returncode != 0:
        out = (res.stdout + "\n" + res.stderr).strip()
        if len(out) > 1500:
            out = out[:1500] + "\n...[truncated]"
        cont(f"Verification failed during {label}. Fix the issue before finishing:\n{out}")

if dirty_templ:
    templ_bin = shutil.which("templ")
    if templ_bin:
        run_check([templ_bin, "generate"], "templ generate")

go_bin = shutil.which("go")
if go_bin:
    run_check([go_bin, "vet", "./..."], "go vet ./...")
    run_check([go_bin, "test", "-race", "./..."], "go test -race ./...")

allow()
'
