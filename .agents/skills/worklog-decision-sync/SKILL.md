---
name: worklog-decision-sync
description: >-
  Keeps Athena's hackathon decision log (.worklog/README.md) and git commit
  Decision trailers synchronized. Use whenever making a significant
  architectural, data, interface, or tooling decision, or when preparing a git
  commit.
---

# Worklog & Decision Trailer Sync

Judges review `.worklog/README.md` alongside git history to verify decisions grew organically across the 5-day build.

## Rules
1. **Sequential IDs**: Number real trade-off decisions `D1`, `D2`, `D3`, ... in `.worklog/README.md`. Skip trivial edits.
2. **Same-commit logging**: Add the `D<N>` entry to `.worklog/README.md` in the same commit as the first code implementing it (never backfill at the end).
3. **Mandatory commit trailer**: End every commit carrying out a decision with:
   ```text
   Short imperative summary

   Decision: D1
   ```
   Use one `Decision: D<N>` line per decision if a commit spans multiple decisions.
4. **Stay under 200 lines**: Keep each field in `.worklog/README.md` to 1–2 crisp lines. Never include personal names, emails, paths, or secrets.
5. **No history rewrites**: Never squash, rebase, or force-push.

## Quick Verification
```bash
wc -l .worklog/README.md
git log --grep="Decision: D" --oneline -n 10
```
