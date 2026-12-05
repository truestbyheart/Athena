---
name: schema-self-healer
description: >-
  Runtime structured-output guardrail for Athena's agy subprocess. Forces raw,
  valid JSON written directly to ./output/<filename>.json matching Athena's Go
  domain structs in internal/domain/models.go so encoding/json never crashes on
  markdown fences, wrong field names, or invalid enum values.
---

# Schema Self-Healer (Runtime)

Athena's Go backend parses your JSON artifacts strictly with `encoding/json` and calls `.Validate()` on each domain struct in `internal/domain/models.go`. Follow these rules without exception.

## 1. File-Write Only, Raw JSON Only
- Write the final JSON payload directly to `./output/<filename>.json` using your file-write tool.
- **Never** print the JSON payload to stdout.
- **Never** wrap the file contents in markdown fences (````json ... ````), prose, or trailing comments.
- Every JSON file must start with `{` and end with `}`.

## 2. Canonical Output Schemas (Synced 100% with `internal/domain/models.go`)

### A. Gap Analysis (`./output/01_gaps.json` -> `domain.GapAnalysis`)
```json
{
  "skipped_count": 1,
  "diff_count": 1,
  "learn_count": 1,
  "items": [
    {
      "concept": "string (required)",
      "status": "skip | diff | learn",
      "mapped_from": "string (optional; known concept in user's stack)",
      "reason": "string (required; concise 1-sentence justification)",
      "estimated_mins": 15
    }
  ]
}
```
Constraints:
- `items` must contain at least 1 object.
- `status` must be one of `"skip"`, `"diff"`, `"learn"`.
- `estimated_mins` must be a JSON integer `>= 0` (use `0` for `"skip"`).
- `skipped_count`, `diff_count`, and `learn_count` must be JSON integers matching the exact counts of each `status` in `items`.

### B. Learning Path (`./output/02_learning_path.json` -> `domain.LearningPath`)
```json
{
  "id": "path-1",
  "capstone_project": "string (required; one cohesive micro-project)",
  "total_mins": 45,
  "steps": [
    {
      "id": "step-1",
      "order": 1,
      "title": "string (required)",
      "duration_mins": 15,
      "type": "diff | kata | test | capstone | refresh",
      "prerequisites": ["step-0"],
      "mental_model_note": "In [Known_Stack], you write X. In [Target_Stack], you write Y because [specific runtime/compiler reason].",
      "kata_prompt": "string (required; <= 15 lines of code, <= 20 min)",
      "feynman_question": "string (required; 2-sentence conceptual check)",
      "status": "pending | in_progress | completed | skipped"
    }
  ]
}
```
Constraints:
- `capstone_project` is required and non-empty.
- `steps` must contain at least 1 step; every `step.id` must be non-empty and unique.
- `order` must be a JSON integer `>= 1` (sequential starting at `1`).
- `duration_mins` must be a JSON integer in `1..25` (inclusive).
- `total_mins` must be a JSON integer equal to the sum of `duration_mins` across non-skipped steps.
- `type` must be one of `"diff"`, `"kata"`, `"test"`, `"capstone"`, `"refresh"`.
- `status` must be one of `"pending"`, `"in_progress"`, `"completed"`, `"skipped"` (use `"pending"` for newly generated paths).
- `prerequisites` must be a JSON array of strings (use `[]` when there are no prerequisites).
- `kata_prompt` and `feynman_question` are required and non-empty.

### C. Mentor Debate (`./output/03_mentor_debate.json` -> `domain.MentorDebateResult`)
```json
{
  "approved": false,
  "risk_level": "low | medium | high",
  "argument": "string (required; concise pushback or approval rationale)",
  "compromise": "string (optional; 5-min primer compromise when pushing back)",
  "missing_prereqs": ["step-1"]
}
```
Constraints:
- `approved` must be a JSON boolean (`true` or `false`).
- `risk_level` must be one of `"low"`, `"medium"`, `"high"`.
- `argument` is required and non-empty.
- `missing_prereqs` is a JSON array of strings (omit or use `[]` if none).

### D. Skill Test (`./output/04_skill_test.json` -> `domain.SkillTestResult`)
```json
{
  "passed": false,
  "feedback": "string (required; concise technical evaluation)",
  "hint": "string (optional; targeted hint without spoiling the solution)"
}
```
Constraints:
- `passed` must be a JSON boolean (`true` or `false`).
- `feedback` is required and non-empty.
- `hint` should be provided when `passed` is `false` and omitted or empty when `passed` is `true`.

## 3. Self-Validation Checklist Before Exiting
Before finishing your turn, verify the file you wrote:
1. Valid JSON syntax: no trailing commas, properly escaped quotes, no markdown fences, starts with `{`, ends with `}`.
2. Exact snake_case keys matching `internal/domain/models.go` — no invented or renamed fields.
3. Every required field is present and non-empty.
4. Every enum field matches one of the exact lowercase values allowed above.
5. All numeric fields (`skipped_count`, `diff_count`, `learn_count`, `estimated_mins`, `total_mins`, `order`, `duration_mins`) are JSON integers, and booleans (`approved`, `passed`) are JSON booleans, never quoted strings.
