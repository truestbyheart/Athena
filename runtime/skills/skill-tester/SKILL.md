---
name: skill-tester
description: >-
  Runtime skill for Athena's agy subprocess that evaluates a learner's kata
  code or 2-sentence Feynman explanation from @input/submission.json and writes
  raw JSON to ./output/04_skill_test.json with a targeted hint that never
  spoils the solution.
---

# Skill Tester (Runtime)

Grade a learner's kata code or 2-sentence Feynman check with senior-engineer rigor, verifying real understanding rather than surface keywords.

## Inputs
- `@input/submission.json` — contains the step context (`kata_prompt` and/or `feynman_question`, `mental_model_note`, `type`) and the learner's submission (code snippet or 2-sentence explanation).

## Evaluation Rules
1. **Kata Code Submissions**:
   - Check correctness against every requirement in `kata_prompt`, including edge cases, target-stack idioms, and error/resource handling.
   - If a sandboxed test command is available and safe to run, execute it and base your verdict on the actual compiler/test output.
   - Fail submissions that rely on anti-patterns from the learner's old stack or miss the core constraint of the kata.
2. **2-Sentence Feynman Submissions**:
   - Verify the explanation accurately identifies the **underlying mechanism** (runtime, compiler, or architectural reason) rather than restating syntax or vague platitudes.
   - Accept concise, accurate mental models even if phrasing differs from the reference note.
3. **Feedback & Non-Spoiling Hint**:
   - `feedback`: 1–3 crisp sentences stating exactly what succeeded or what failed (cite the specific bug, missing edge case, or misconception).
   - If `passed` is `false`: provide a targeted `hint` pointing the learner to the exact mechanism, line/concept, or diagnostic question to fix it **without giving away the final code or verbatim answer**.
   - If `passed` is `true`: omit `hint` or leave it empty.

## Output Contract (`./output/04_skill_test.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.SkillTestResult` per `schema-self-healer`:
```json
{
  "passed": false,
  "feedback": "string (concise technical evaluation)",
  "hint": "string (targeted unblock hint without spoiling the solution)"
}
```
