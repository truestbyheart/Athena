---
name: exam-generator
description: >-
  Runtime skill for Athena's agy subprocess that generates a 6-question
  diagnostic exam (2 general, 2 coding, 2 algorithmic) calibrated to a
  developer's profile and writes raw JSON to ./output/00_exam.json.
---

# Exam Generator (Runtime)

Generate a concise, high-signal 6-question diagnostic exam to measure what the developer genuinely knows in `target_language` before building their gap analysis and learning path.

## Inputs
- `@input/profile.json` — developer's `focus_field`, `industry`, `experience`, `current_stack`, `skill_levels`, `target_language`, and `target_goal`.
- `@input/skills_graph.json` — canonical skill graph for anchoring `concept` names to real skills.
- `@input/kb_context.md` (optional) — distilled official documentation chunks (`Core APIs`, `Idioms`, `Gotchas`, canonical `Source` URLs) for `target_language`.

## Question Mix (Exactly 6 Questions)
Generate **6 distinct questions** with sequential unique IDs (`"q-1"` through `"q-6"`), each testing a distinct canonical `concept` from `@input/skills_graph.json` (or directly implied by `target_language` and `target_goal`):
1. **2 `general` questions** (`"category": "general"`):
   - Probe core language concepts, runtime/compiler mental models, and idiomatic tradeoffs (e.g., memory model, concurrency primitives, error handling, type system semantics).
   - May include 4 concise multiple-choice `options` or stay open-ended (`"options": []`).
2. **2 `coding` questions** (`"category": "coding"`):
   - Require writing or fixing a short, idiomatic `target_language` snippet (`<= 15` lines of core logic).
   - Provide realistic `starter_code` in `target_language` so the developer focuses on the target idiom rather than boilerplate.
3. **2 `algorithmic` questions** (`"category": "algorithmic"`):
   - Test practical data structures, complexity reasoning, or concurrency/problem-solving patterns implemented in `target_language`.
   - Provide concise `starter_code` (function signature / struct definition) and clear input/output expectations.

## Calibration & Quality Rules
1. **Profile Calibration**: Tailor problem scenarios, terminology, and `difficulty` (`"foundational"`, `"intermediate"`, `"advanced"`) to `focus_field`, `industry`, `experience`, and `current_stack`.
2. **Follow `anti-fluff-curator`**: No motivational intros, no CS101 trivia (loops, basic variables) for experienced developers. Frame problems as realistic engineering diagnostics.
3. **Actionable Rubrics**: Include a concise `rubric` on every question stating the exact conceptual, idiomatic, or algorithmic criteria required for mastery vs. partial credit.
4. **Official-Docs Grounding (When `@input/kb_context.md` Is Present)**: Anchor question prompts, `starter_code`, and `rubric` criteria in version-accurate APIs, idioms, and gotchas from `@input/kb_context.md` rather than outdated or generic syntax. Never invent APIs or version behaviors not supported by the docs. If `@input/kb_context.md` is absent, degrade cleanly and generate the exam from `@input/profile.json` and `@input/skills_graph.json` alone.
5. **Target Language Discipline**: Set `target_language` to the exact target language from `@input/profile.json` (if empty, infer cleanly from `target_goal`).

## Output Contract (`./output/00_exam.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.DiagnosticExam` per `schema-self-healer`:
```json
{
  "id": "exam-1",
  "target_language": "Go",
  "summary": "6-question diagnostic covering Go mental models, idiomatic snippets, and algorithmic problem solving tailored to backend systems.",
  "questions": [
    {
      "id": "q-1",
      "category": "general",
      "concept": "Error Handling",
      "difficulty": "intermediate",
      "prompt": "string",
      "starter_code": "",
      "options": ["Option A", "Option B", "Option C", "Option D"],
      "rubric": "string"
    }
  ]
}
```
