---
name: verify-before-done
description: >-
  Mandatory pre-completion build, vet, and race-test checklist for Athena. Use
  before concluding any task that creates or modifies Go or templ files so no
  uncompiled templates, hallucinated imports, or data races ship.
---

# Verify Before Done

Never claim a feature, fix, or refactor is complete until every applicable step below passes with exit code `0`.

## Required Verification Sequence

1. **Regenerate templates** (whenever any `.templ` file changed):
   ```bash
   templ generate
   ```
2. **Static analysis**:
   ```bash
   go vet ./...
   ```
3. **Tests with race detector**:
   ```bash
   go test -race ./...
   ```

## Failure Handling
- If **any** command fails, read the exact compiler/vet/race output, fix the root cause, and re-run the full sequence from step 1.
- Do **not** skip `-race` or weaken assertions to make tests pass.
- If a test depends on an external LLM/`agy` binary, isolate it behind a fake/stub runner in unit tests so `go test -race ./...` always runs deterministically offline and tests failure/timeout fallback paths.
