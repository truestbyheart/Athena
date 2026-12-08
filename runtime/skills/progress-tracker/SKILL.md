---
name: progress-tracker
description: >-
  Runtime longitudinal skill for Athena's per-language silo. Evaluates exam
  results, skill tests, and friction logs against @reports/progress_report.json
  and @input/silo_context.md to track developer proficiency ratings (0-100) and
  surface weak spots without re-deriving settled mastery.
---

# Progress Tracker (Runtime)

Use this skill whenever updating or interpreting a developer's longitudinal progress inside their persistent language silo.

## Inputs
- `@input/silo_context.md`: Current overall rating, concept mastery table, and top FTS5-retrieved memories.
- `@reports/progress_report.json`: Canonical JSON progress snapshot for this `(user, target_language)` silo.
- Latest turn inputs (`@input/exam_submission.json`, `@input/submission.json`, `@input/friction.json`).

## Rules
1. **Evidence over self-report**: Raise a concept's rating (`>= 80`, `mastered`) only when verified by a graded exam or passing skill test.
2. **Track regression & friction**: Lower confidence or keep a concept in `weak_spots` when a developer fails a skill test or logs repeated friction on it.
3. **Zero transcript bloat**: Record crisp 1-2 sentence summaries of *what* the developer mastered or missed, never raw dumps.
4. **Stay inside writable paths**: Only write updated reports under `./reports/` and turn artifacts under `./output/`.
