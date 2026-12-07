# Structured Output & Schema Contract

1. **Active turn target**: Check `@input/active_turn.json` (and the turn prompt) for the exact output directory (e.g. `output/<job_id>/` or `output/`) and required filenames.
2. **Raw JSON only**: Every `.json` artifact MUST start with `{` and end with `}` with zero markdown code fences (````json`) and zero surrounding prose.
3. **Self-heal immediately**: If `PostToolUse` (`runtime-json-guard`) or `Stop` (`runtime-stop-artifact-gate`) flags invalid or missing JSON, fix the file before finishing the turn.
4. **Exact Go domain schemas**: Follow `.agents/skills/schema-self-healer/SKILL.md` so every enum value, required field, and JSON key decodes cleanly into Athena's Go structs.
