#!/usr/bin/env bash
set -euo pipefail

python3 -c '
import json
import os
import shutil
import subprocess
import sys

try:
    payload = json.load(sys.stdin)
except Exception:
    print("{}")
    sys.exit(0)

args = payload.get("toolCall", {}).get("args", {})
path = args.get("Path") or args.get("path") or ""

if path and path.endswith(".go") and not path.endswith("_templ.go") and os.path.isfile(path):
    gofmt = shutil.which("gofmt")
    if gofmt:
        subprocess.run([gofmt, "-w", path], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)

print("{}")
'
