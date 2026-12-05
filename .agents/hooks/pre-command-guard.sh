#!/usr/bin/env bash
set -euo pipefail

python3 -c '
import json
import re
import sys

def allow():
    print(json.dumps({"decision": "allow"}))
    sys.exit(0)

def deny(reason: str):
    print(json.dumps({"decision": "deny", "reason": reason}))
    sys.exit(0)

try:
    payload = json.load(sys.stdin)
except Exception:
    allow()

args = payload.get("toolCall", {}).get("args", {})
cmd = args.get("CommandLine") or args.get("commandLine") or ""
if not cmd:
    allow()

# 1. Protect hackathon git history rules (no rebase, squash, force-push, hard reset)
git_rules = [
    (r"\bgit\s+rebase\b", "Hackathon rule violation: git rebase is forbidden. Preserve linear git history."),
    (r"\bgit\s+push\b[^\n]*(\s--force\b|\s-f\b|\s--force-with-lease\b)", "Hackathon rule violation: force-pushing is forbidden. Preserve git history."),
    (r"\bgit\s+reset\s+--hard\b", "Blocked destructive git reset --hard to protect uncommitted work and history."),
    (r"\bgit\s+commit\b[^\n]*--amend\b", "Hackathon rule violation: git commit --amend rewrites history. Create a new commit instead."),
    (r"\bgit\s+merge\b[^\n]*--squash\b", "Hackathon rule violation: git merge --squash is forbidden. Preserve commit history."),
]
for pattern, msg in git_rules:
    if re.search(pattern, cmd):
        deny(msg)

# 2. Prevent adding secrets / .env files to git
if re.search(r"\bgit\s+add\b[^\n]*(^|\s)\.env(\s|$)", cmd):
    deny("Hackathon rule violation: never stage or commit .env files or secrets.")

# 3. Block forbidden Go dependencies (CGO sqlite & external routers)
forbidden_deps = [
    (r"mattn/go-sqlite3", "Forbidden dependency: use modernc.org/sqlite (pure Go) instead of mattn/go-sqlite3 (CGO)."),
    (r"gin-gonic/gin", "Forbidden router: use Go 1.22+ stdlib net/http ServeMux instead of gin."),
    (r"labstack/echo", "Forbidden router: use Go 1.22+ stdlib net/http ServeMux instead of echo."),
    (r"gofiber/fiber", "Forbidden router: use Go 1.22+ stdlib net/http ServeMux instead of fiber."),
    (r"go-chi/chi", "Forbidden router: use Go 1.22+ stdlib net/http ServeMux instead of chi."),
    (r"gorilla/mux", "Forbidden router: use Go 1.22+ stdlib net/http ServeMux instead of gorilla/mux."),
]
if re.search(r"\bgo\s+(get|mod)\b", cmd):
    for dep, msg in forbidden_deps:
        if re.search(dep, cmd):
            deny(msg)

# 4. Enforce containerized sanity checks (block bare host go test/vet/build and templ generate)
if not re.search(r"\b(docker|scripts/check\.sh)\b", cmd):
    if re.search(r"(^|[;&|]\s*)(go\s+(test|vet|build)|templ\s+generate)\b", cmd):
        deny("Container rule violation: run all sanity checks inside Docker via `./scripts/check.sh [all|templ|vet|test|build]` instead of bare host Go/templ commands.")

allow()
'
