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
- `@input/kb_context.md` (optional) — distilled official documentation chunks (`Core APIs`, `Idioms`, `Gotchas`, `Kata Hook`, and canonical `Source` URLs) from Athena's knowledge base.
- `@input/exam_result.json` (optional) — graded diagnostic exam (`domain.ExamResult`) containing `known_concepts`, `missing_concepts`, `concept_mastery`, `question_feedback`, and `recommended_focus`.

## Design Rules
1. **Exclude `skip` items**: Do not generate steps for concepts classified as `skip` (including `known_concepts` / `mastered` concepts verified in `@input/exam_result.json`). Focus strictly on `diff` and `learn` items.
2. **Ground in Diagnostic Exam (When `@input/exam_result.json` Is Present)**:
   - Prioritize `missing_concepts` (`level: "missing"`) as early, high-priority `learn` steps (`kata` / `test`) with concrete drills that directly remediate the failed exam questions.
   - Address `level: "partial"` concepts with focused `diff` / `refresh` steps that target the specific misconception cited in `concept_mastery[].evidence` and `question_feedback`.
   - Do not re-teach `known_concepts` (`level: "mastered"`); assume mastery and build directly on top of them in later steps and the capstone.
3. **One Cohesive Capstone**: Frame `capstone_project` as one concrete, realistic micro-project aligned to `target_goal` where each step builds a real slice toward the final deliverable.
4. **Sequential Micro-Sprints (`<= 20 mins` target, hard bound `1..25`)**:
   - Order steps so every dependency appears before the step that relies on it.
   - Populate `prerequisites` with the exact `id`s of prior steps required (or `[]` for entry steps).
   - Assign `id`s cleanly (`"step-1"`, `"step-2"`, ...) and sequential `order` integers starting at `1`.
   - Choose accurate `type`: `"diff"`, `"kata"`, `"test"`, `"capstone"`, or `"refresh"`.
   - Set initial `status` to `"pending"` for every step.
5. **Mental Model Note**: Every step must use the comparative format from `anti-fluff-curator`:
   `In [Known_Stack], you write X. In [Target_Stack], you write Y because [specific runtime/compiler reason].`
   When `@input/kb_context.md` is present, ground `Y` in real official APIs/gotchas and append the relevant canonical official doc URL from `@input/kb_context.md` (e.g., `Ref: https://...`). Never fabricate URLs.
6. **Kata Prompt (`<= 15 lines`)**: Write a concrete coding task solvable in `<= 15` lines of core logic (excluding boilerplate imports/package declarations) with a clear pass/fail verification criterion. When `@input/kb_context.md` is present, reference exact official APIs and include the relevant official doc URL so the learner can verify signatures directly. If `@input/kb_context.md` is absent, degrade cleanly using `@output/01_gaps.json`, `@input/profile.json`, and `@output/target_context.md` (if present).
7. **Feynman Question (2-sentence check)**: Ask one sharp diagnostic question the learner must answer in 2 sentences to prove they grasp the underlying mechanism (not rote syntax).
8. **Accurate Totals**: Set `total_mins` to the exact integer sum of `duration_mins` across all steps.
9. **20-Minute Chapter Study Sections (`study_sections`) & Timed Mastery Test (`mastery_questions`)**:
   - Structure each step as a focused **20-minute chapter** (`duration_mins: 20` whenever appropriate) containing 2–4 `study_sections` (`id`, `title`, `estimated_mins`, `body`, optional `source_lang`/`source_code` vs `target_lang`/`target_code` side-by-side comparison, and `pitfall`).
   - Include 3–4 `mastery_questions` per chapter for the full-screen timed end-of-chapter test:
     - **2–3 rapid MCQs** (`"type": "mcq"`, `"time_limit_secs": 30` — strictly 30 seconds max, with 4 concise `choices` `A..D`, `"correct_choice": "A|B|C|D"`, and `"explanation"`).
     - **1 coding task** (`"type": "coding"`, adaptive `"time_limit_secs"` between `180` and `480` depending on implementation scope, with `starter_code`, `code_lang`, and `constraints`).
   - Keep question stems crisp (1–3 sentences) and use backticks / fenced code blocks for code snippets.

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
      "duration_mins": 20,
      "type": "diff | kata | test | capstone | refresh",
      "prerequisites": [],
      "mental_model_note": "In [Known_Stack], you write X. In [Target_Stack], you write Y because [reason].",
      "kata_prompt": "string (<= 15 lines of code)",
      "feynman_question": "string (2-sentence conceptual check)",
      "status": "pending",
      "study_sections": [
        {
          "id": "sec-1",
          "title": "Mental-Model Delta",
          "estimated_mins": 7,
          "body": "Concise explanation with `inline code`.",
          "source_lang": "python",
          "source_code": "# Previous stack pattern",
          "target_lang": "go",
          "target_code": "// Idiomatic target pattern",
          "pitfall": "Common mistake to avoid."
        }
      ],
      "mastery_questions": [
        {
          "id": "step-1-q1",
          "type": "mcq",
          "concept": "string",
          "prompt": "Concise 30-second conceptual question.",
          "code_snippet": "optional 2-5 line snippet",
          "code_lang": "go",
          "choices": [
            {"id": "a", "label": "A", "text": "Option A"},
            {"id": "b", "label": "B", "text": "Option B"},
            {"id": "c", "label": "C", "text": "Option C"},
            {"id": "d", "label": "D", "text": "Option D"}
          ],
          "correct_choice": "B",
          "time_limit_secs": 30,
          "explanation": "Why B is correct."
        },
        {
          "id": "step-1-q2",
          "type": "coding",
          "concept": "string",
          "prompt": "Focused coding task aligned with kata_prompt.",
          "code_lang": "go",
          "starter_code": "func solve() {\n\t// TODO\n}",
          "constraints": ["Standard library only"],
          "time_limit_secs": 300,
          "explanation": "Key verification criterion."
        }
      ]
    }
  ]
}
```
