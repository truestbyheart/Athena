---
name: verify-before-done
description: >-
  Mandatory pre-completion containerized build, vet, and race-test checklist for
  Athena. Use before concluding any task that creates or modifies Go or templ
  files so no uncompiled templates, hallucinated imports, or data races ship.
---

# Verify Before Done

Never claim a feature, fix, or refactor is complete until the containerized verification suite passes with exit code `0`.

## Required Verification Command

Run all sanity checks inside Docker (never directly on the host):

```bash
./scripts/check.sh all
```

This executes in order inside `athena-check:local`:
1. `templ generate` (if any `.templ` files exist)
2. `go vet ./...`
3. `go test -race ./...`

## Failure Handling
- If **any** step fails, read the exact compiler/vet/race output, fix the root cause, and re-run `./scripts/check.sh all`.
- Do **not** skip `-race`, weaken assertions, or bypass the container to run bare host `go` commands.
- Isolate external LLM/`agy` calls behind a fake/stub runner in unit tests so `./scripts/check.sh test` always runs deterministically offline and exercises failure/timeout fallback paths.
