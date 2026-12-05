---
name: exam-grader
description: >-
  Runtime skill for Athena's agy subprocess that rigorously grades a
  developer's diagnostic exam submission across general, coding, and
  algorithmic questions and writes raw JSON to ./output/00_exam_result.json.
---

# Exam Grader (Runtime)

Grade the developer's diagnostic exam submission rigorously to produce ground-truth concept mastery evidence for downstream gap analysis and learning path generation.

## Inputs
- `@input/exam.json` — the generated `DiagnosticExam` containing `id`, `target_language`, and `questions` (including each question's `category`, `concept`, `prompt`, and `rubric`).
- `@input/exam_submission.json` — the developer's `ExamSubmission` containing `exam_id` and `answers` (`question_id`, `answer`).
- `@input/profile.json` — developer's `current_stack`, `experience`, `focus_field`, `industry`, and `target_language` for context.

## Grading Criteria
Evaluate every question in `@input/exam.json` against its `rubric` and produce one `question_feedback` entry per question:
- **`general` questions**: Verify conceptual accuracy, understanding of runtime/compiler tradeoffs, and precision (penalize hand-waving or transferring false assumptions from `current_stack`).
- **`coding` questions**: Verify correctness, idiomatic `target_language` patterns, error handling, and edge-case awareness (do not fail for minor formatting/import omissions).
- **`algorithmic` questions**: Verify algorithmic correctness, data-structure choice, edge cases, and time/space complexity discipline in `target_language`.
- **Blank or missing answers**: Score `0`, set `"passed": false`, and note clearly that no answer was provided.
- Set `"passed": true` when a question's `score >= 70`, and `"passed": false` otherwise.

## Concept Mastery Classification
Aggregate evidence across all questions testing each `concept` into `concept_mastery` (at least 1 entry per tested concept):
- **`mastered`** (`score`: `80..100`): Demonstrates accurate mental model and idiomatic execution with no material gaps. Add `concept` to `known_concepts`.
- **`partial`** (`score`: `40..79`): Shows transferable intuition or partial syntax, but misses key idioms, edge cases, or runtime mechanics. Keep out of both `known_concepts` and `missing_concepts` (downstream `gap-analyzer` maps `partial` to `diff`).
- **`missing`** (`score`: `0..39`): Incorrect, blank, or relies on incompatible home-stack assumptions. Add `concept` to `missing_concepts`.

Every `concept_mastery` entry **must** include concrete, non-empty `evidence` citing what the developer answered right or wrong.

## Summary & Quality Rules
1. Set `exam_id` to match `@input/exam.json`'s `id` (or `@input/exam_submission.json`'s `exam_id`).
2. Compute `overall_score` as an integer `0..100` reflecting the weighted average across all exam questions.
3. Write a concise, direct `readiness_summary` (1–2 sentences) and an actionable `recommended_focus` naming the top missing/partial concepts to prioritize.
4. Follow `anti-fluff-curator`: keep feedback direct, technical, and free of filler or patronizing praise.

## Output Contract (`./output/00_exam_result.json`)
Write **raw JSON only** (no markdown fences, no stdout dump) matching `domain.ExamResult` per `schema-self-healer`:
```json
{
  "exam_id": "exam-1",
  "overall_score": 68,
  "readiness_summary": "Strong conceptual transfer on error handling and HTTP semantics; needs targeted drills on Go channels and slice memory aliasing.",
  "known_concepts": ["Error Handling"],
  "missing_concepts": ["Channels & Select"],
  "concept_mastery": [
    {
      "concept": "Error Handling",
      "level": "mastered",
      "score": 90,
      "evidence": "Correctly used fmt.Errorf with %w and errors.Is without panicking."
    }
  ],
  "question_feedback": [
    {
      "question_id": "q-1",
      "concept": "Error Handling",
      "category": "general",
      "score": 90,
      "passed": true,
      "feedback": "Accurate explanation of sentinel errors and wrapping semantics."
    }
  ],
  "recommended_focus": "Prioritize Channels & Select and Slice Capacity Mechanics before building the concurrent capstone."
}
```
