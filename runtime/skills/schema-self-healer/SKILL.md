---
name: schema-self-healer
description: >-
  Runtime structured-output guardrail for Athena's agy subprocess. Forces raw,
  valid JSON written directly to ./output/<filename>.json matching Athena's Go
  domain structs so encoding/json never crashes on markdown fences or missing
  required fields.
---

# Schema Self-Healer (Runtime)

Athena's Go backend parses your output strictly with `encoding/json`. Follow these rules without exception.

## 1. File-Write Only, Raw JSON Only
- Write the final JSON payload directly to `./output/<filename>.json` using your file-write tool.
- **Never** print the JSON payload to stdout.
- **Never** wrap the file contents in markdown fences (````json ... ````), prose, or trailing comments.
- The file must start with `{` and end with `}`.

## 2. Canonical Output Schemas (Keep Synced with `internal/domain/`)

### A. Gap Analysis (`./output/gap_analysis.json`)
```json
{
  "goal": "string (required)",
  "known_stack": "string (required)",
  "target_stack": "string (required)",
  "missing_skills": [
    {
      "skill_id": 52,
      "name": "string (required)",
      "priority": "critical | high | medium",
      "reason": "string (required, 1 concise sentence)"
    }
  ]
}
```

### B. Learning Path (`./output/learning_path.json`)
```json
{
  "title": "string (required)",
  "estimated_minutes": 60,
  "steps": [
    {
      "id": "step-1",
      "skill_name": "string (required)",
      "title": "string (required)",
      "status": "pending | in_progress | done | skipped",
      "estimated_minutes": 15,
      "mental_model_note": "In [Known_Stack], you write X. In [Target_Stack], you write Y because [reason].",
      "kata_prompt": "string (required, <= 15 lines of code, <= 20 min)",
      "verification_hint": "string (required)"
    }
  ]
}
```

### C. Mentor Debate (`./output/mentor_debate.json`)
```json
{
  "step_id": "string (required)",
  "verdict": "approve | revise | split",
  "critiques": [
    {
      "persona": "pragmatist | idiomatic_purist",
      "point": "string (required)",
      "suggested_change": "string (required)"
    }
  ]
}
```

## 3. Self-Validation Checklist Before Exiting
Before finishing your turn, verify the file you wrote:
1. Valid JSON syntax (no trailing commas, properly escaped quotes, no markdown fences).
2. Every required field is present and non-empty.
3. Every enum field matches one of the exact allowed lowercase values (`priority`, `status`, `verdict`, `persona`).
4. `estimated_minutes` and `skill_id` are JSON integers, not quoted strings.
