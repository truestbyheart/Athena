---
name: exam-grader
description: >-
  Runtime skill for Athena's agy subprocess that rigorously grades a
  developer's multi-type diagnostic exam submission (multiple_choice, coding,
  audio) and writes raw JSON to ./output/00_exam_result.json.
---

# Exam Grader (Runtime)

Grade the developer's multi-type diagnostic exam submission rigorously to produce ground-truth concept mastery evidence for downstream gap analysis and learning path generation.

## Inputs
- `@input/exam.json` — the generated `DiagnosticExam` (`schema_version`, `id`, `target_language`, `duration_mins`, `total_points`, and `questions` with each question's `category`, `question_type`, `concept`, `choices`, `points`, `render_hints`, and `rubric`).
- `@input/exam_submission.json` — the developer's `ExamSubmission` containing `exam_id` and `answers` (`question_id`, `question_type`, `answer`, `selected_options`, `code`, `audio_transcript`, `audio_duration_secs`).
- `@input/profile.json` — developer's `current_stack`, `language_experience`, `experience`, `experience_years`, `focus_field`, `industry`, and `target_language` for context.

## Grading Criteria by Question Type
Evaluate every question in `@input/exam.json` against its `rubric` and produce one `question_feedback` entry per question:
- **`multiple_choice` questions** (read `selected_options`, plus any accompanying `answer` text):
  - Compare `selected_options` (by choice `id`, `label`, or `text`) against the `rubric` and `choices`.
  - For single-select (`allow_multiple: false`), award high scores (`85..100`) for the correct choice and low scores (`0..35`) for distractors.
  - For multi-select (`allow_multiple: true`), award full credit for the exact correct set and proportional partial credit when partially correct without selecting contradictory distractors.
- **`coding` questions** (read `code`, falling back to `answer`):
  - Verify correctness, idiomatic `target_language` patterns, error handling, stated `render_hints.constraints`, edge-case awareness, and time/space complexity for `algorithmic` questions.
  - Do not fail a strong solution for minor formatting, missing package declarations, or omitted standard imports.
- **`audio` questions** (read `audio_transcript`, falling back to `answer`):
  - Evaluate **technical accuracy, mental-model clarity, and concrete engineering tradeoffs** against the `rubric`.
  - **Ignore minor speech-to-text (STT) transcription typos**, phonetic misspellings of technical identifiers (e.g., `"go routines"`, `"new text"` for `"mutex"`, `"slice cap"`), filler words, or informal spoken grammar. Grade the underlying engineering reasoning, not transcription polish.
- **Blank or missing answers** (all of `answer`, `selected_options`, `code`, and `audio_transcript` empty):
  - Score `0`, set `"passed": false`, and state clearly that no answer was provided.
- Set `"passed": true` when a question's `score >= 70`, and `"passed": false` otherwise.

## Concept Mastery Classification
Aggregate evidence across all questions testing each `concept` into `concept_mastery` (at least 1 entry per tested concept):
- **`mastered`** (`score`: `80..100`): Demonstrates accurate mental model and idiomatic execution with no material gaps. Add `concept` to `known_concepts`.
- **`partial`** (`score`: `40..79`): Shows transferable intuition or partial syntax, but misses key idioms, edge cases, or runtime mechanics. Keep out of both `known_concepts` and `missing_concepts` (downstream `gap-analyzer` maps `partial` to `diff`).
- **`missing`** (`score`: `0..39`): Incorrect, blank, or relies on incompatible home-stack assumptions. Add `concept` to `missing_concepts`.

Every `concept_mastery` entry **must** include concrete, non-empty `evidence` citing what the developer answered right or wrong.

## Summary & Quality Rules
1. Set `exam_id` to match `@input/exam.json`'s `id` (or `@input/exam_submission.json`'s `exam_id`).
2. Compute `overall_score` as an integer `0..100` reflecting the points-weighted average across all exam questions (or equal-weighted if `points` are omitted).
3. Write a concise, direct `readiness_summary` (1–2 sentences) and an actionable `recommended_focus` naming the top missing/partial concepts to prioritize.
4. Follow `anti-fluff-curator`: keep feedback direct, technical, and free of filler or patronizing praise.

## Output Contract (`./output/00_exam_result.json`)
Write **raw JSON only** (no markdown fences, no commentary, no stdout dump) matching `domain.ExamResult` per `schema-self-healer`:
```json
{
  "exam_id": "exam-1",
  "overall_score": 68,
  "readiness_summary": "Strong conceptual transfer on error handling and verbal slice-aliasing reasoning; needs targeted coding drills on Go channels and context cancellation.",
  "known_concepts": ["Error Handling", "Slice Memory Aliasing"],
  "missing_concepts": ["Concurrency & Cancellation"],
  "concept_mastery": [
    {
      "concept": "Error Handling",
      "level": "mastered",
      "score": 95,
      "evidence": "Selected opt-1 (fmt.Errorf with %w and errors.Is) accurately."
    },
    {
      "concept": "Concurrency & Cancellation",
      "level": "missing",
      "score": 30,
      "evidence": "Submitted code spawned unbounded goroutines without selecting on ctx.Done()."
    },
    {
      "concept": "Slice Memory Aliasing",
      "level": "mastered",
      "score": 88,
      "evidence": "Audio explanation clearly described shared backing arrays, capacity growth, and defensive copying."
    }
  ],
  "question_feedback": [
    {
      "question_id": "q1",
      "concept": "Error Handling",
      "category": "general",
      "score": 95,
      "passed": true,
      "feedback": "Correct multiple-choice selection for idiomatic error wrapping."
    },
    {
      "question_id": "q2",
      "concept": "Concurrency & Cancellation",
      "category": "coding",
      "score": 30,
      "passed": false,
      "feedback": "Missing worker bound and ctx.Done() cancellation branch."
    },
    {
      "question_id": "q3",
      "concept": "Slice Memory Aliasing",
      "category": "general",
      "score": 88,
      "passed": true,
      "feedback": "Clear mental model of slice headers, backing arrays, and defensive cloning."
    }
  ],
  "recommended_focus": "Prioritize Concurrency & Cancellation before building the concurrent capstone."
}
```
