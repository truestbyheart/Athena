# Silo Memory & Longitudinal Rating Rules

1. **Single source of truth**: `@input/silo_context.md` contains the developer's current overall rating, per-concept mastery table, and top relevant past memories retrieved from Athena's SQLite FTS5 index.
2. **Do not re-derive settled facts**: If a concept is marked `mastered` (rating >= 80) in `@input/silo_context.md` or `@reports/progress_report.json`, do not waste exam questions or learning-path steps re-testing fundamentals unless the developer recently failed or logged friction on it.
3. **Target weak spots aggressively**: Prioritize concepts with low ratings, repeated friction logs, or failed skill tests when generating exams, recalibrating paths, or giving unblock hints.
4. **Emit compact updates**: When updating progress or compacting history, store crisp, high-signal facts and deltas—never copy raw transcripts.
