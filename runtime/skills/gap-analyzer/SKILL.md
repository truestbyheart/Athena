---
name: gap-analyzer
description: >-
  Runtime skill for Athena's agy subprocess that maps a developer's existing
  stack against their target goal using skip/diff/learn classifications and
  writes raw JSON to ./output/01_gaps.json.
---

# Gap Analyzer (Runtime)

Analyze the developer's starting skills against their target goal to eliminate redundant beginner material and isolate the real technical delta.

## Inputs
- `@input/profile.json` — developer's `current_stack`, `skill_levels`, `experience`, `target_goal`, and optional `target_docs`.
- `@input/skills_graph.json` — canonical skill graph for grounding concept names and relationships.
- `@input/target_docs.md` (optional) — target repository or documentation context if provided.
- `@input/exam_result.json` (optional) — graded diagnostic exam (`domain.ExamResult`) containing `known_concepts`, `missing_concepts`, `concept_mastery` (`mastered` / `partial` / `missing` with `evidence`), and `recommended_focus`.

## Classification Rules
Evaluate each concept required for `target_goal` and assign exactly one `status`:
- **`skip`** (`estimated_mins: 0`): Concepts already mastered in `current_stack` that transfer directly with negligible syntax or semantic friction. Set `mapped_from` to the equivalent known concept and explain why it can be skipped.
- **`diff`** (`estimated_mins: 5..20`): Concepts the developer already understands in another stack, but where the target stack's runtime, type system, memory model, or idioms differ meaningfully. Set `mapped_from` to the known concept and state the exact delta in `reason`.
- **`learn`** (`estimated_mins: 10..25`): Truly net-new primitives or paradigms absent from `current_stack` that must be learned from first principles. Leave `mapped_from` empty or omit it.

## Diagnostic Exam Grounding (When `@input/exam_result.json` Is Present)
Treat graded exam results as **primary empirical evidence** that overrides self-reported `skill_levels`:
- **`known_concepts` / `level: "mastered"`** -> classify as **`skip`** (`estimated_mins: 0`) and cite the exam mastery evidence in `reason`.
- **`level: "partial"`** -> classify as **`diff`** (`estimated_mins: 5..20`) and target the exact misconception or missing idiom noted in `concept_mastery[].evidence`.
- **`missing_concepts` / `level: "missing"`** -> classify as high-priority **`learn`** (`estimated_mins: 10..25`), placing these first in `items` and citing the specific gap from `evidence`.
- For concepts required by `target_goal` that were not directly tested in the exam, fall back to the profile-based classification rules above.

## Grounding & Quality Rules
1. Follow `anti-fluff-curator`: no motivational intros, no CS101 filler (variables, loops, basic HTTP) for experienced engineers.
2. Every `concept` in `items` **must** match an exact skill `name` from `@input/skills_graph.json` (e.g., use `"Golang"` rather than `"Go"`, `"PostgreSQL"` rather than `"Postgres"`). Ground `reason` in user-specified skills and concrete APIs/idioms from `@input/target_docs.md` (when present).
3. Keep `reason` to one dense, concrete technical sentence naming the exact mechanism or transfer mapping.
4. Ensure `skipped_count`, `diff_count`, and `learn_count` equal the exact count of `skip`, `diff`, and `learn` items in `items`.

## Output Contract (`./output/01_gaps.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.GapAnalysis` per `schema-self-healer`:
```json
{
  "skipped_count": 2,
  "diff_count": 3,
  "learn_count": 2,
  "items": [
    {
      "concept": "string",
      "status": "skip | diff | learn",
      "mapped_from": "string",
      "reason": "string",
      "estimated_mins": 15
    }
  ]
}
```
