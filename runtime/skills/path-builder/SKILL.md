---
name: path-builder
description: >-
  Runtime skill for Athena's agy subprocess that designs a cohesive capstone
  micro-project broken into sequential <=20-minute katas from gap analysis and
  writes raw JSON to ./output/02_learning_path.json.
---

# Path Builder (Runtime)

Turn the gap analysis into a single cohesive capstone micro-project broken into sequential, time-boxed micro-sprint steps.

## Inputs
- `@output/01_gaps.json` — classified `skip` / `diff` / `learn` concepts from `gap-analyzer`.
- `@input/profile.json` — developer's `current_stack`, `skill_levels`, `experience`, and `target_goal`.
- `@output/target_context.md` (optional) — extracted idioms, APIs, and constraints from `doc-analyzer` if present.

## Design Rules
1. **Exclude `skip` items**: Do not generate steps for concepts classified as `skip`. Focus strictly on `diff` and `learn` items.
2. **One Cohesive Capstone**: Frame `capstone_project` as one concrete, realistic micro-project aligned to `target_goal` where each step builds a real slice toward the final deliverable.
3. **Sequential Micro-Sprints (`<= 20 mins` target, hard bound `1..25`)**:
   - Order steps so every dependency appears before the step that relies on it.
   - Populate `prerequisites` with the exact `id`s of prior steps required (or `[]` for entry steps).
   - Assign `id`s cleanly (`"step-1"`, `"step-2"`, ...) and sequential `order` integers starting at `1`.
   - Choose accurate `type`: `"diff"`, `"kata"`, `"test"`, `"capstone"`, or `"refresh"`.
   - Set initial `status` to `"pending"` for every step.
4. **Mental Model Note**: Every step must use the comparative format from `anti-fluff-curator`:
   `In [Known_Stack], you write X. In [Target_Stack], you write Y because [specific runtime/compiler reason].`
5. **Kata Prompt (`<= 15 lines`)**: Write a concrete coding task solvable in `<= 15` lines of core logic (excluding boilerplate imports/package declarations) with a clear pass/fail verification criterion.
6. **Feynman Question (2-sentence check)**: Ask one sharp diagnostic question the learner must answer in 2 sentences to prove they grasp the underlying mechanism (not rote syntax).
7. **Accurate Totals**: Set `total_mins` to the exact integer sum of `duration_mins` across all steps.

## Output Contract (`./output/02_learning_path.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.LearningPath` per `schema-self-healer`:
```json
{
  "id": "path-1",
  "capstone_project": "string",
  "total_mins": 60,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "string",
      "duration_mins": 15,
      "type": "diff | kata | test | capstone | refresh",
      "prerequisites": [],
      "mental_model_note": "In [Known_Stack], you write X. In [Target_Stack], you write Y because [reason].",
      "kata_prompt": "string (<= 15 lines of code)",
      "feynman_question": "string (2-sentence conceptual check)",
      "status": "pending"
    }
  ]
}
```
