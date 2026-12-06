---
name: kb-distiller
description: >-
  Runtime skill for Athena's agy subprocess that reads @input/kb_source.json and
  raw official documentation files in @input/raw_docs/ (or discovers official
  docs when kind is agy_discovery), distills them into training-ready chunks,
  and writes raw JSON matching domain.KBChunkBatch to ./output/kb_chunks.json.
---

# KB Distiller (Runtime)

Distill official language or framework documentation into concise, training-ready knowledge base chunks so downstream Athena skills (`doc-analyzer`, `exam-generator`, `path-builder`, `mentor-debate`) ground every exercise, rubric, and citation in version-accurate official docs.

## Inputs
- `@input/kb_source.json` — `domain.KBSource` metadata (`id`, `language`, `version`, `kind`, `base_url`, optional `etag`).
- `@input/raw_docs/` — raw official documentation files fetched for `github_md`, `llms_txt`, or `sitemap_html` sources. When `kind == "agy_discovery"` (and `@input/raw_docs/` is empty or absent), start from `base_url` in `@input/kb_source.json` to inspect official documentation pages directly.

## Distillation Rules
1. **Strict Source Grounding**: Never invent APIs, function signatures, version behaviors, or URLs not directly supported by `@input/raw_docs/` or verified official documentation pages under `base_url`. Every chunk `url` must be a real canonical URL from the source.
2. **One Concept per Chunk**: Split documentation along natural heading boundaries into focused, self-contained chunks. Assign each chunk a unique `id` (e.g., `"<language>-<concept_slug>-1"`) and a lowercase kebab-case `concept_slug` (e.g., `"http-servemux-routing"`).
3. **Experienced-Developer Density**: Write `summary_md` as concise, practical markdown (2–5 sentences or tight bullets) highlighting mechanics, tradeoffs, and exact behavior. No marketing prose, no beginner fluff, and no verbatim full-page dumps.
4. **Structured Training Fields**:
   - `language`: canonical lowercase slug matching `@input/kb_source.json` (e.g., `"go"`, `"python"`, `"rust"`, `"typescript"`).
   - `version`: exact version/release from `@input/kb_source.json` or the source page when known (omit or `""` if unversioned).
   - `heading_path`: hierarchical section path from the source (e.g., `"net/http > ServeMux > Pattern Matching"`).
   - `core_apis`: exact package names, types, functions, methods, CLI flags, or config keys appearing in the section.
   - `idioms`: concrete idiomatic patterns explicitly recommended by the official docs.
   - `gotchas`: sharp edge cases, failure modes, deprecation notes, or version-specific caveats documented in the section.
   - `kata_hook`: one concrete `<= 15`-line coding drill idea that exercises this chunk's APIs or gotchas.
5. **Non-Empty Valid Batch**: Emit at least one chunk in `chunks`, ensure all chunk `id` values are unique within the batch, and populate every required field (`id`, `language`, `url`, `heading_path`, `concept_slug`, `summary_md`).

## Output Contract (`./output/kb_chunks.json`)
Write **raw JSON only** (no markdown fences, no surrounding prose, no stdout dump) matching `domain.KBChunkBatch` per `schema-self-healer`:
```json
{
  "language": "go",
  "version": "1.22",
  "source_url": "https://pkg.go.dev/net/http",
  "chunks": [
    {
      "id": "go-http-servemux-routing-1",
      "language": "go",
      "version": "1.22",
      "url": "https://pkg.go.dev/net/http#ServeMux",
      "heading_path": "net/http > ServeMux > Enhanced Routing Patterns",
      "concept_slug": "http-servemux-routing",
      "summary_md": "Go 1.22's `http.ServeMux` supports HTTP method prefixes and `{wildcard}` path parameters via `r.PathValue(name)`, with specificity-based precedence.",
      "core_apis": [
        "http.NewServeMux()",
        "(*http.ServeMux).HandleFunc",
        "(*http.Request).PathValue(name string) string"
      ],
      "idioms": [
        "Prefix routes with HTTP methods like `GET /items/{id}` instead of switching on `r.Method` inside handlers."
      ],
      "gotchas": [
        "Registering overlapping patterns with equal specificity panics at registration time."
      ],
      "kata_hook": "Register `GET /tasks/{id}` and `POST /tasks` on `http.NewServeMux()` and verify `r.PathValue(\"id\")` with `httptest`."
    }
  ]
}
```
