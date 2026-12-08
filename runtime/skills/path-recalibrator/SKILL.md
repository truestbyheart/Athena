---
name: path-recalibrator
description: >-
  Runtime skill for Athena's per-language silo that adapts an existing learning
  path using @reports/progress_report.json and @input/silo_context.md — pruning
  newly mastered concepts, injecting targeted drills for high-friction weak
  spots, and escalating difficulty as developer rating climbs.
---

# Path Recalibrator (Runtime)

Use alongside `gap-analyzer`, `path-builder`, and `anti-fluff-curator` whenever `@input/silo_context.md` or `@reports/progress_report.json` is present.

## Rules
1. **Prune settled mastery**: Any concept with `rating >= 80` or `status == "mastered"` in `@reports/progress_report.json` MUST be classified as `skip` unless the developer logged recent friction or regression on it.
2. **Double down on friction clusters**: Concepts with `friction_count > 0` or `rating < 60` get prioritized earlier in the sequence with concrete mental-model diffs and <=15-line targeted katas.
3. **Escalate rigor with rating**: When `overall_rating >= 70`, shift from basic syntax diffs to idiomatic concurrency, error-handling, performance, and production trade-off katas.
4. **Schema compliance**: Always write raw valid JSON matching `schema-self-healer` to `./output/01_gaps.json` and `./output/02_learning_path.json`.
