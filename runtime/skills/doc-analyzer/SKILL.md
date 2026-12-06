---
name: doc-analyzer
description: >-
  Runtime skill for Athena's agy subprocess that ingests target repository or
  documentation excerpts in @input/target_docs.md and optional official-docs
  context in @input/kb_context.md to extract real idioms, APIs, constraints,
  and canonical source URLs, writing a concise grounding summary to
  ./output/target_context.md.
---

# Doc Analyzer (Runtime)

Distill raw target documentation or repository snippets into a high-signal technical brief so downstream `gap-analyzer` and `path-builder` katas use real APIs, signatures, and constraints instead of generic textbook examples.

## Inputs
- `@input/target_docs.md` — target documentation, README, architecture notes, or code excerpts provided by the user.
- `@input/kb_context.md` (optional) — distilled official documentation chunks (`heading_path`, canonical `Source` URLs, `Core APIs`, `Idioms`, `Gotchas`, `Kata Hook`) retrieved from Athena's knowledge base.

## Extraction Rules
1. **Real APIs & Signatures**: Extract exact package names, function/method signatures, CLI flags, config keys, and types actually present in `@input/target_docs.md` or `@input/kb_context.md`. Never invent APIs not supported by the inputs.
2. **Merge Official Docs & User Docs**: When `@input/kb_context.md` is present, combine project-specific requirements from `@input/target_docs.md` with version-accurate APIs, idioms, and gotchas from `@input/kb_context.md`. Preserve canonical official doc URLs inline (e.g., `[Section](https://...)`) so downstream skills can cite them verbatim. If project docs constrain or override a general language default, note both clearly.
3. **Idioms & Conventions**: Capture concrete patterns the target codebase/framework expects (e.g., error handling style, concurrency primitives, lifecycle hooks, routing conventions).
4. **Hard Constraints & Gotchas**: List version requirements, prohibited libraries, runtime invariants, or sharp failure modes mentioned in the docs.
5. **Zero Fluff**: Keep the output concise, scannable markdown (under ~120 lines) with bullet points and minimal code signatures. No marketing prose or introductory paragraphs.
6. **Graceful Degradation**: If `@input/kb_context.md` is absent, rely solely on `@input/target_docs.md` without failing or inventing official doc URLs. If `@input/target_docs.md` is sparse or ambiguous, state what is explicitly grounded and note any gaps in one line under `## Open Assumptions`.

## Output Contract (`./output/target_context.md`)
Write concise Markdown directly to `./output/target_context.md` using these sections:
```markdown
# Target Context

## Core APIs & Signatures
- ...

## Idioms & Patterns
- ...

## Constraints & Gotchas
- ...

## Kata Grounding Hooks
- ...
```
