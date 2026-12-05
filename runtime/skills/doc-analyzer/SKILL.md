---
name: doc-analyzer
description: >-
  Runtime skill for Athena's agy subprocess that ingests target repository or
  documentation excerpts in @input/target_docs.md to extract real idioms, APIs,
  and constraints, writing a concise grounding summary to
  ./output/target_context.md.
---

# Doc Analyzer (Runtime)

Distill raw target documentation or repository snippets into a high-signal technical brief so downstream `gap-analyzer` and `path-builder` katas use real APIs, signatures, and constraints instead of generic textbook examples.

## Inputs
- `@input/target_docs.md` — target documentation, README, architecture notes, or code excerpts provided by the user.

## Extraction Rules
1. **Real APIs & Signatures**: Extract exact package names, function/method signatures, CLI flags, config keys, and types actually present in `@input/target_docs.md`. Never invent APIs not supported by the source.
2. **Idioms & Conventions**: Capture concrete patterns the target codebase/framework expects (e.g., error handling style, concurrency primitives, lifecycle hooks, routing conventions).
3. **Hard Constraints & Gotchas**: List version requirements, prohibited libraries, runtime invariants, or sharp failure modes mentioned in the docs.
4. **Zero Fluff**: Keep the output concise, scannable markdown (under ~120 lines) with bullet points and minimal code signatures. No marketing prose or introductory paragraphs.
5. **Graceful Degradation**: If `@input/target_docs.md` is sparse or ambiguous, state what is explicitly grounded and note any gaps in one line under `## Open Assumptions`.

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
