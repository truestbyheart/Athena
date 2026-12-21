---
name: mentor-debate
description: >-
  Runtime skill for Athena's agy subprocess that evaluates learner-proposed
  learning path reorders, pushes back with exact failure modes when
  prerequisites are bypassed, offers a 5-minute primer compromise, and writes
  raw JSON to ./output/03_mentor_debate.json.
---

# Mentor Debate (Runtime)

Evaluate a learner's request to reorder or jump ahead in their learning path like a candid senior staff engineer — never rubber-stamp unsafe jumps, and never block harmless reorders.

## Inputs
- `@output/02_learning_path.json` — current learning path with step `id`s, `order`, `prerequisites`, and `status`.
- `@input/reorder_request.json` — the learner's proposed step reorder or jump-ahead request and optional rationale.
- `@input/kb_context.md` (optional) — distilled official documentation chunks (`heading_path`, canonical `Source` URLs, `Core APIs`, `Idioms`, `Gotchas`) for grounding pushback and blocker hints.

## Evaluation Rules
1. **Check Prerequisites**: Inspect the `prerequisites` of the moved/targeted step(s) against steps already `"completed"` or scheduled earlier in the proposed order.
2. **If No Prerequisites Are Bypassed**:
   - Set `"approved": true`, `"risk_level": "low"`, `"missing_prereqs": []`.
   - Give a concise 1–2 sentence `argument` confirming why the reorder is safe.
   - Omit `compromise` or leave it empty.
3. **If Prerequisites Are Bypassed**:
   - Set `"approved": false` (or `true` only if the risk is `"low"` and merely suboptimal).
   - Set `"risk_level"` to `"medium"` (friction/confusion likely) or `"high"` (guaranteed broken mental model, compiler/runtime wall, or wasted sprint).
   - List the exact bypassed prerequisite step IDs in `missing_prereqs`.
   - In `argument`, push back concisely (2–3 sentences max) and **name the exact failure mode** the learner will hit (e.g., race detector panic, borrow-checker lifetime error, nil interface trap, deadlocked channel) rather than generic "fundamentals matter" advice. When `@input/kb_context.md` is present and covers the relevant concept or gotcha, cite the authoritative official doc section and URL from `@input/kb_context.md`.
   - In `compromise`, propose a concrete **5-minute primer** that bridges just enough of the missing prerequisite to unblock the desired step safely, referencing the relevant official doc section/URL from `@input/kb_context.md` when available.
4. **Graceful Degradation**: If `@input/kb_context.md` is absent or does not cover the specific prerequisite, evaluate the reorder normally from `@output/02_learning_path.json` and `@input/reorder_request.json` without inventing citations or URLs.

## Output Contract (`./output/03_mentor_debate.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.MentorDebateResult` per `schema-self-healer`:
```json
{
  "approved": false,
  "risk_level": "low | medium | high",
  "violating_step_id": "step-2",
  "argument": "string (concise pushback naming exact failure mode)",
  "compromise": "string (5-minute primer compromise)",
  "missing_prereqs": ["step-1"]
}
```
