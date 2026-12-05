#!/usr/bin/env bash
set -euo pipefail

python3 -c '
import json
import os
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
path = args.get("Path") or args.get("path") or ""
base = os.path.basename(path)

# Collect all text being written or inserted
chunks = []
for key in ("Content", "content", "Replacement", "replacement"):
    val = args.get(key)
    if isinstance(val, str):
        chunks.append(val)
edits = args.get("Edits") or args.get("edits") or []
if isinstance(edits, list):
    for e in edits:
        if isinstance(e, dict):
            rep = e.get("Replacement") or e.get("replacement")
            if isinstance(rep, str):
                chunks.append(rep)
text = "\n".join(chunks)

# 1. Block writing real .env files (allow .env.example / .env.template)
if base == ".env" or (base.startswith(".env.") and base not in (".env.example", ".env.template", ".env.sample")):
    deny(f"Hackathon rule violation: do not write secret file {base} inside the repository.")

# 2. Block direct edits to generated *_templ.go files
if base.endswith("_templ.go"):
    deny(f"Do not edit generated file {base} directly. Edit the corresponding .templ file and run templ generate.")

# 3. Block accidental hardcoded secrets in any file
secret_patterns = [
    (r"AIza[0-9A-Za-z_-]{35}", "Detected possible Google/Gemini API key literal. Use environment variables instead."),
    (r"\bsk-[A-Za-z0-9_-]{20,}\b", "Detected possible API secret key (sk-...). Use environment variables instead."),
    (r"\bghp_[A-Za-z0-9]{30,}\b", "Detected possible GitHub personal access token. Never commit secrets."),
    (r"\bAKIA[0-9A-Z]{16}\b", "Detected possible AWS access key ID. Never commit secrets."),
]
for pat, msg in secret_patterns:
    if re.search(pat, text):
        deny(msg)

# 4. Enforce pure-Go sqlite and stdlib router in Go files and go.mod
if base == "go.mod" or base.endswith(".go"):
    if "mattn/go-sqlite3" in text:
        deny("Forbidden import: use modernc.org/sqlite instead of github.com/mattn/go-sqlite3.")
    for router in ("gin-gonic/gin", "labstack/echo", "gofiber/fiber", "go-chi/chi", "gorilla/mux"):
        if router in text:
            deny(f"Forbidden router {router}: use Go 1.22+ stdlib net/http ServeMux.")

# 5. Forbid raw HTML strings inside Go handler files
if base.endswith(".go") and "handler" in base.lower() and not base.endswith("_test.go"):
    if re.search(r"<(div|span|form|html|body|table|section|ul|li|h[1-6])\b", text, re.IGNORECASE):
        deny(f"Raw HTML detected in {base}. Put all HTML markup in .templ files and render via templ components.")

allow()
'
