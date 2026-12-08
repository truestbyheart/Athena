---
name: exam-generator
description: >-
  Runtime skill for Athena's agy subprocess that generates a configurable
  (up to 90-minute) multi-type diagnostic exam (multiple_choice, coding, audio)
  calibrated to a developer's profile and writes raw JSON to ./output/00_exam.json.
---

# Exam Generator (Runtime)

Generate a high-signal, duration-calibrated diagnostic exam (up to **90 minutes**) mixing **multiple-choice**, **coding**, and **audio** questions to measure what the developer genuinely knows in `target_language` before building their gap analysis and learning path.

## Inputs
- `@input/profile.json` — developer's `focus_field`, `industry`, `experience`, `experience_years`, `current_stack`, `language_experience` (array of `{language, years_used, proficiency}`), `skill_levels`, `exam_duration_mins`, `target_language`, and `target_goal`.
- `@input/skills_graph.json` — canonical skill graph for anchoring `concept` names to real skills.
- `@input/kb_context.md` (optional) — distilled official documentation chunks (`Core APIs`, `Idioms`, `Gotchas`, canonical `Source` URLs) for `target_language`.

## Duration & Question Scaling
Read `exam_duration_mins` from `@input/profile.json` and clamp it to `[15, 90]` minutes (default `60` if omitted or `<= 0`). Set top-level `duration_mins` to this exact integer and scale the question count cleanly so the sum of every question's `time_budget_mins` equals `duration_mins`:
- **`<= 30` minutes**: **6 questions** (2 `multiple_choice`, 2 `coding`, 2 `audio`)
- **`31..45` minutes**: **6–7 questions** (balanced across all 3 types)
- **`46..60` minutes**: **8–9 questions** (e.g., 3 `multiple_choice`, 3 `coding`, 3 `audio`)
- **`61..74` minutes**: **9–10 questions** (balanced across all 3 types)
- **`75..90` minutes**: **10–12 questions** (e.g., 4 `multiple_choice`, 4 `coding`, 4 `audio`)

Assign sequential unique IDs (`"q1"`, `"q2"`, ...) and test a distinct canonical `concept` per question from `@input/skills_graph.json` (or directly implied by `target_language` and `target_goal`). Balance domain `category` values across `"general"`, `"coding"`, and `"algorithmic"`.

## Required Question Types (All Three Mandatory)
Every exam **must** include a balanced mix of ALL THREE explicit `question_type` values:
1. **`"question_type": "multiple_choice"`**:
   - Provide **4 structured `choices`** (`[{"id": "opt-1", "label": "A", "text": "..."}, ...]`) with plausible, non-trivial engineering distractors.
   - Set `render_hints.allow_multiple` (`false` for single-select, `true` when multiple choices are required) and `render_hints.suggested_mins`.
   - Default `points`: `10`.
2. **`"question_type": "coding"`**:
   - Require writing or fixing an idiomatic `target_language` implementation (coding idiom or algorithmic problem).
   - Provide concise, realistic `starter_code` in `target_language`.
   - Set `render_hints.editor_language` (lowercase canonical language, e.g., `"go"`, `"python"`, `"rust"`, `"typescript"`), `render_hints.constraints` (array of concrete engineering/complexity requirements), and `render_hints.suggested_mins`.
   - Default `points`: `20`.
3. **`"question_type": "audio"`**:
   - Pose a verbal architecture, debugging, or mental-model explanation prompt that is best answered by speaking through tradeoffs (not writing syntax).
   - Set `render_hints.max_audio_secs` between `120` and `180`, and `render_hints.suggested_mins`.
   - Leave `starter_code` empty and `choices` omitted.
   - Default `points`: `15`.

## Calibration & Quality Rules
1. **Experience & Language Depth Calibration**: Use `experience_years` and per-language tenure in `language_experience` (`language`, `years_used`, `proficiency`) alongside `focus_field`, `industry`, and `current_stack` to calibrate `difficulty` (`"foundational"`, `"intermediate"`, `"advanced"`). Skip CS101 trivia for experienced engineers; target cross-stack mental-model traps.
2. **Follow `anti-fluff-curator`**: No motivational intros or filler. Frame every prompt as a realistic engineering diagnostic.
3. **Actionable Rubrics**: Include a concise `rubric` on every question stating the exact correct choice(s), idiomatic/algorithmic criteria, or verbal mental-model points required for mastery vs. partial credit.
4. **Exact Totals**: Ensure `total_points` equals the sum of all question `points`, and the sum of all question `time_budget_mins` equals `duration_mins`.
5. **Official-Docs Grounding (When `@input/kb_context.md` Is Present)**: Anchor prompts, `starter_code`, `choices`, and `rubric` criteria in version-accurate APIs, idioms, and gotchas from `@input/kb_context.md`. Never invent unsupported APIs. If `@input/kb_context.md` is absent, degrade cleanly using `@input/profile.json` and `@input/skills_graph.json`.
6. **Target Language Discipline**: Set `target_language` to the exact target language from `@input/profile.json` (if empty, infer cleanly from `target_goal`).
7. **Question & Code Formatting Rules**:
   - Keep the question stem concise (1–3 crisp sentences) and avoid dumping long comma-separated stack lists into the prompt.
   - Wrap all inline identifiers, keywords, APIs, and operators in single backticks (e.g., `` `PDO::prepare()` ``, `` `===` ``, `` `context.WithCancel` ``).
   - Put any multi-line code snippet inside `prompt` in a fenced Markdown code block with the lowercase language tag (e.g., ```` ```php ... ``` ````) so Athena renders it in a syntax-highlighted dark code panel.

## Output Contract (`./output/00_exam.json`)
Write **raw JSON only** (no markdown fences, no commentary, no stdout dump) matching `domain.DiagnosticExam` (`schema_version: "2.0"`) per `schema-self-healer`:
```json
{
  "schema_version": "2.0",
  "id": "exam-1",
  "target_language": "Go",
  "duration_mins": 90,
  "total_points": 180,
  "summary": "90-minute 12-question Go diagnostic (4 multiple-choice, 4 coding, 4 audio) calibrated for a senior Python backend engineer.",
  "questions": [
    {
      "id": "q1",
      "category": "general",
      "question_type": "multiple_choice",
      "concept": "Error Handling",
      "difficulty": "intermediate",
      "prompt": "Which approach is idiomatic in Go when propagating a database timeout up through a service layer so callers can inspect the root cause?",
      "choices": [
        {"id": "opt-1", "label": "A", "text": "Wrap with fmt.Errorf(\"load user %s: %w\", id, err) and inspect via errors.Is"},
        {"id": "opt-2", "label": "B", "text": "Panic with the error string and recover in HTTP middleware"},
        {"id": "opt-3", "label": "C", "text": "Format with %v and match substrings with strings.Contains"},
        {"id": "opt-4", "label": "D", "text": "Log the error in the repository and return nil"}
      ],
      "points": 10,
      "time_budget_mins": 4,
      "render_hints": {
        "allow_multiple": false,
        "suggested_mins": 4
      },
      "rubric": "Correct option is opt-1 (A): wrapping with %w preserves the error chain for errors.Is/errors.As without panicking or losing context."
    },
    {
      "id": "q2",
      "category": "coding",
      "question_type": "coding",
      "concept": "Concurrency & Cancellation",
      "difficulty": "intermediate",
      "prompt": "Implement a bounded-concurrency worker pool in Go that stops launching new work when ctx is canceled and never leaks goroutines.",
      "starter_code": "package exam\n\nimport \"context\"\n\nfunc ProcessBatch(ctx context.Context, items []string, maxWorkers int) ([]string, error) {\n\t// TODO\n\treturn nil, nil\n}\n",
      "points": 20,
      "time_budget_mins": 12,
      "render_hints": {
        "editor_language": "go",
        "suggested_mins": 12,
        "constraints": [
          "Bound active goroutines to maxWorkers",
          "Respect ctx.Done() without goroutine leaks",
          "Return ctx.Err() on cancellation"
        ]
      },
      "rubric": "Bounds concurrency cleanly, selects on ctx.Done(), synchronizes results without races, and waits for all workers before returning."
    },
    {
      "id": "q3",
      "category": "general",
      "question_type": "audio",
      "concept": "Slice Memory Aliasing",
      "difficulty": "intermediate",
      "prompt": "In 2 minutes, explain how Go slices share backing arrays, when append mutates a caller's slice unexpectedly, and how you prevent aliasing bugs in production code.",
      "points": 15,
      "time_budget_mins": 7,
      "render_hints": {
        "max_audio_secs": 150,
        "suggested_mins": 7
      },
      "rubric": "Explains slice header (pointer, len, cap), backing-array sharing when cap > len, full slice expression s[:n:n] or explicit copy/slices.Clone to isolate mutations."
    }
  ]
}
```
