# Work log

Record the trade-offs that shaped the build in a few lines per entry. Omit names and personal details.

## Linking decisions to your git history

Every decision must be traceable in your commits. Follow these three rules:

1. **Give each decision an ID**: `D1`, `D2`, `D3`, and so on, in the order you make them.
2. **Log it when you make it.** Add the entry to this file in the same commit as the first code that carries the decision out, or in an earlier commit. Don't write the log at the end.
3. **Tag every commit that carries the decision out** with a trailer on the last line of the commit message:

   ```
   Add retry wrapper for outbound HTTP calls

   Decision: D4
   ```

   A commit that carries out more than one decision gets one trailer line per decision.

Don't squash, rebase or force-push your history, because that removes the link between this log and your code.

Check your links before you submit:

```
git log --grep="Decision: D4" --oneline
git log --oneline -- .worklog/README.md
```

The first command should list the commits for that decision. The second should show this file growing over the five days, not appearing in one commit at the end.

## About your build

| | |
|---|---|
| Stack you built in | Go (1.22+ `net/http`, `modernc.org/sqlite`, `templ`, HTMX v2 SSE) |
| Interface (API, CLI, UI, other) | Web UI (`templ` + HTMX SSE) |
| Coding agent(s) and model(s) | Antigravity (Gemini) |
| LLM used in the agent feature | Gemini via `agy` subprocess |
| Extensions built, if any | Two-layer `.agents/` vs `runtime/skills/` guardrails, deterministic `PreToolUse`/`Stop`/git hooks, containerized `Dockerfile.check` harness, and `scripts/smoke_docker.sh` |

## Decisions

### D1. Two-layer agent guardrails (`.agents/` + `.githooks/` vs `runtime/skills/`)

- **When:** day 1
- **Area:** agent setup
- **Context:** Needed to prevent coding-agent slop (CGO sqlite, external routers, raw HTML in handlers, unverified builds, git history rewrites) and runtime LLM slop (tutorial fluff, broken JSON) without mixing build-time and runtime instructions.
- **Options considered:** (1) Single flat `skills/` folder with prompt-only rules; (2) Split build-time `.agents/` (rules, skills, lifecycle hooks) + `.githooks/` from runtime `runtime/skills/`.
- **Choice:** Split build-time `.agents/` + `.githooks/` from runtime `runtime/skills/`.
- **Why:** Mechanical `PreToolUse`, `Stop`, and git hooks stop drift deterministically, while isolating `runtime/skills/` prevents Antigravity from loading end-user `agy` prompts as coding-agent skills. Trade-off: small upfront setup cost on day 1.
- **Agent's role:** Asked the coding agent to design and scaffold `AGENTS.md`, `.agents/` hooks/skills, `runtime/skills/`, and `.githooks/`; dry-runs caught and fixed a stdin-heredoc bug in the hook scripts before committing.
- **Commits:** `60d678a`, `20c013b`, `0a0667f`
- **Looking back:** Worth setting up before writing application code.

### D2. Containerized sanity checks (`Dockerfile.check` + `scripts/check.sh`)

- **When:** day 1
- **Area:** tooling
- **Context:** Running `templ generate`, `go vet`, and `go test -race` directly on the host risks toolchain/CGO drift across machines and agent runs.
- **Options considered:** (1) Host Go + `templ` installation; (2) Reproducible Docker container (`golang:1.24-bookworm` + `templ`) with persistent Go cache volumes enforced by agent and git hooks.
- **Choice:** Containerized checks via `./scripts/check.sh` enforced in `AGENTS.md`, `.agents/skills/container-sanity-checks`, `.agents/hooks/`, and `.githooks/`.
- **Why:** Guarantees identical Go/CGO/`-race`/`templ` behavior everywhere while named volumes keep reruns fast. Trade-off: requires Docker Desktop running locally.
- **Agent's role:** Asked the coding agent to add the container harness, skill, rule, and hook guards; verified bare host `go test`/`go vet`/`templ generate` are blocked while `./scripts/check.sh` passes.
- **Commits:** tagged `Decision: D2`
- **Looking back:** Eliminates "works on my machine" issues for judges and CI.

### D3. Stdlib domain validation & deterministic `skills.json` fallback (Wave 0)

- **When:** day 1
- **Area:** architecture / domain
- **Context:** Needed to lock shared Go domain contracts, env config, and `skills.json` queries before parallel Wave 1 branches start, while guaranteeing graceful degradation if `agy` fails or times out.
- **Options considered:** (1) Reflection-based `validator/v10` + central interfaces package; (2) Concrete structs with explicit `Validate()` methods, consumer-site interfaces, and a deterministic `SkillGraph.DeterministicGapFallback`.
- **Choice:** Pure-Go `Validate()` methods on concrete domain structs, `config.Config` excluding secrets, and deterministic `skills.json` gap fallback.
- **Why:** Zero external deps in Wave 0, idiomatic Go error messages for `schema-self-healer`, and offline-safe fallback when LLM calls fail. Trade-off: manual validation checks per struct.
- **Agent's role:** Coding agent scaffolded Wave 0 (`go.mod`, `internal/config`, `internal/domain`, `.dockerignore`, `.env.example`) and verified via `./scripts/check.sh all`.
- **Commits:** tagged `Decision: D3`
- **Looking back:** Clean contract boundary for parallel Wave 1 branches.

### D4. Pure-Go SQLite (`modernc.org/sqlite` + WAL) & deterministic scheduler

- **When:** day 1
- **Area:** data / domain
- **Context:** Needed persistent storage for profiles, paths, steps, gaps, and friction logs plus guilt-free missed-day schedule recalibration without CGO build failures.
- **Options considered:** (1) `mattn/go-sqlite3` (CGO) + LLM-driven rescheduling; (2) `modernc.org/sqlite` with WAL/FK pragmas + pure-Go deterministic `RecalibratePath`.
- **Choice:** `modernc.org/sqlite` in `internal/repo` and deterministic Go math in `internal/domain/scheduler.go`.
- **Why:** Enables `CGO_ENABLED=0` static binaries and instant, testable 20-min sprint filtering and missed-day compression even offline.
- **Agent's role:** Coding agent implemented `internal/repo` migrations/CRUD and `internal/domain/scheduler.go` with race-tested unit suites.
- **Commits:** tagged `Decision: D4`

### D5. Sandboxed `agy` runner, `fsnotify` validation + repair retry, and SSE broker

- **When:** day 1
- **Area:** agent runtime
- **Context:** Parsing JSON from LLM stdout is fragile, and `agy` calls can fail, time out, or write malformed artifacts.
- **Options considered:** (1) Parse JSON from stdout synchronously; (2) Isolated per-session workspaces with locked sandbox config, `fsnotify` artifact watcher + 1x repair retry, and pub/sub SSE broker.
- **Choice:** File-backed artifact contract (`output/*.json`) watched via `fsnotify`, 1x `agy` self-heal retry on validation failure, and graceful error/done events on failure.
- **Why:** Streams live thoughts immediately while guaranteeing validated Go structs or clean fallback without crashing the server.
- **Agent's role:** Coding agent implemented `internal/agent/` and tested success, malformed JSON repair, timeout, and failure paths using a mock executable.
- **Commits:** tagged `Decision: D5`

### D6. Multi-stage non-root Docker runtime & Compose stack

- **When:** day 1
- **Area:** infrastructure
- **Context:** Judges need a one-command reproducible local run with persistent SQLite data and isolated `/tmp/workspaces` without baking secrets.
- **Options considered:** (1) Host-only `go run`; (2) Multi-stage `Dockerfile` (`CGO_ENABLED=0` binary + slim runtime, non-root user) + `docker-compose.yml` + `Makefile`.
- **Choice:** Multi-stage `Dockerfile` with `/healthz` check, named `/data` volume, runtime `GEMINI_API_KEY` passthrough, and `Makefile` shortcuts.
- **Why:** Reproducible across machines, zero secrets in image layers, and clean parity with host Go workflow.
- **Agent's role:** Coding agent authored `Dockerfile`, `docker-compose.yml`, and `Makefile`.
- **Commits:** tagged `Decision: D6`

### D7. Type-safe `templ` + HTMX v2 SSE UI & stdlib `net/http` transport (Wave 2)

- **When:** day 1
- **Area:** UI / transport
- **Context:** Needed live streaming of `agy` thoughts and progressive artifact cards without building raw HTML strings in Go handlers or adding third-party routers.
- **Options considered:** (1) SPA frontend + JSON REST + `chi`/`gin`; (2) `templ` components in `internal/ui/` + HTMX v2 (`hx-ext="sse"`, `sse-connect`, `sse-swap`) + stdlib Go 1.22+ `http.ServeMux` in `internal/http/`.
- **Choice:** `templ` + HTMX v2 SSE + stdlib `http.ServeMux` with `/healthz` and `signal.NotifyContext` graceful shutdown.
- **Why:** Compile-time HTML safety, zero JS build step, single static binary, and clean context cancellation on client disconnect or container stop.
- **Agent's role:** Coding agent built `internal/ui/`, interactive `agy` debate/tester/friction runner methods, `internal/http/`, and `cmd/server/main.go` verified in Docker.
- **Commits:** tagged `Decision: D7`

### D8. Native `agy` CLI container install, `.agents/skills/` discovery & `stream-json` continuity

- **When:** day 1
- **Area:** agent runtime / infrastructure
- **Context:** Auditing Athena against `agy` 1.5.3 revealed `Dockerfile` lacked `agy`, workspace skills were in `skills/` instead of `.agents/skills/`, and `agy -p` used plain text without `--sandbox`, `--mode`, `--settings`, or `--conversation` continuity.
- **Options considered:** (1) Keep plain `agy -p` text mode; (2) Install official `agy` CLI in `Dockerfile`, move workspace skills to `.agents/skills/`, pass `--output-format stream-json --sandbox --mode accept-edits --settings`, and pass `--conversation <id>` on repair retries.
- **Choice:** Full native `agy` agent integration + NDJSON stream parser + `zfleak` (`athena`) environment rules.
- **Why:** Unlocks progressive-disclosure skills, live tool-call & token streaming in SSE, stateful repair retries, and live `"agy":"ok"` execution inside Docker.
- **Agent's role:** Audited `agy --help` and live Antigravity CLI docs, upgraded `Dockerfile`, `internal/agent/`, `internal/config/`, `scripts/smoke_docker.sh`, and `AGENTS.md`.
- **Commits:** tagged `Decision: D8`

### D9. Gemini API key provider (`modelProvider=gemini`), Flash-Low default & runtime hooks

- **When:** day 1
- **Area:** agent runtime / cost & safety
- **Context:** Per Antigravity CLI docs, `GEMINI_API_KEY` alone has no effect without `"modelProvider":"gemini"` in `settings.json`, and isolated workspaces lacked runtime `AGENTS.md` and `.agents/hooks.json` guardrails.
- **Options considered:** (1) Rely on interactive OAuth + Pro models without runtime hooks; (2) Auto-enable `modelProvider: "gemini"` when `GEMINI_API_KEY` is set, default to `gemini-3.8-flash-low` (`AGY_EFFORT=low`), and provision `runtime/AGENTS.md` + `runtime/hooks.json` (`PreToolUse` scope guard + `PostToolUse` JSON guard) into every workspace.
- **Choice:** `modelProvider=gemini`, `gemini-3.8-flash-low` default, and automatic runtime rules/hooks provisioning (`jq` added to runtime image).
- **Why:** Works headlessly in Docker with API-key auth, minimizes token cost/latency, and mechanically prevents `agy` from modifying `input/`/`.agents/` or emitting fenced/invalid JSON.
- **Agent's role:** Verified `agy --settings '{"modelProvider":"gemini"}' models`, added runtime rules/hooks, updated `workspace.go`/`config.go`/`Dockerfile`/`docker-compose.yml`, and verified via Docker checks.
- **Commits:** tagged `Decision: D9`

### D10. Stdlib `log/slog` end-to-end request & `agy` lifecycle tracing

- **When:** day 1
- **Area:** observability
- **Context:** `internal/agent/` had zero logs and HTTP/SSE requests lacked correlation IDs, making `agy` stderr, tool calls, repair retries, and fallbacks invisible in `docker compose logs`.
- **Options considered:** (1) Add third-party zap/zerolog + OpenTelemetry; (2) Go stdlib `log/slog` with `LOG_LEVEL`/`LOG_FORMAT`, `X-Request-ID` HTTP middleware, SSE connect/close metrics, and full `agy` workspace/exec/stderr/stream/watcher/fallback tracing.
- **Choice:** Stdlib `log/slog` across `cmd/server`, `internal/http`, and `internal/agent` (excluding secrets; only logging `gemini_api_key_set` bool).
- **Why:** Zero external dependencies, single-ID grep across HTTP → SSE → `agy` → fallback, and immediate visibility into live Gemini vs fallback runs.
- **Commits:** tagged `Decision: D10`

### D11. Google OAuth Sign-In, dual `AGY_AUTH_MODE` & diagnostic exam pipeline

- **When:** day 2
- **Area:** auth / assessment
- **Context:** Needed developer sign-up with Google OAuth + Gemini access, flexible `agy` auth (`GEMINI_API_KEY` or Google subscription), rich onboarding (field/industry), and an AI diagnostic exam before generating learning paths.
- **Options considered:** (1) Self-reported skills only with API key only; (2) Stdlib Google OAuth 2.0 (+ demo fallback), env-switchable `AGY_AUTH_MODE` (`api_key`|`google_subscription`|`auto`), and `DiagnosticExam` (`general`/`coding`/`algorithmic`) -> `ExamResult` feeding `gap-analyzer`.
- **Choice:** Full Google OAuth + dual `AGY_AUTH_MODE` + diagnostic exam grading pipeline with offline fallbacks.
- **Why:** Evidence-based gap analysis skips genuinely mastered topics, supports both API keys and Google subscriptions, and remains testable offline.
- **Commits:** tagged `Decision: D11`

### D12. Official-docs Knowledge Base built on `agy` CLI + SQLite FTS5
- **When:** day 2 | **Area:** knowledge base / agent runtime | **Commits:** tagged `Decision: D12`
- **Choice & Why:** Hybrid Go fetcher (`github_md`/`llms_txt`/`sitemap_html`) + `agy` `kb-distiller` into SQLite FTS5 (`KBSource`, `KBChunk`), staged as `@input/kb_context.md`; zero extra infra, cites official URLs, degrades offline.

### D13. Exam-style v3 assessment (up to 90 min, MCQ/coding/audio) & frontend-agnostic JSON API
- **When:** day 2 | **Area:** assessment / UI / API contract | **Commits:** tagged `Decision: D13`
- **Choice & Why:** Extended `SkillProfile` and `DiagnosticExam` (`QuestionType`, `ExamChoice`, `QuestionRenderHints`, `ExamPublicEnvelope`) with browser `MediaRecorder` audio capture for a distraction-free timed exam and reusable JSON API.

### D14. Crisp Slate Certification Runner UI (Stitch) & `/kb` Knowledge Ground
- **When:** day 2 | **Area:** UI / design system | **Commits:** tagged `Decision: D14`
- **Choice & Why:** Rebuilt templates from 8 approved Stitch EdTech screens (`StitchDocument`/`StitchTopNav`, Royal Cobalt `#2563EB`, `#0F172A` IDE) and added `GET /kb` for official-docs FTS5 search.

### D15. Pure-Go HS256 JWT auth, guarded page/API routes & HTMX `hx-boost` routing
- **When:** day 2 | **Area:** security / routing | **Commits:** tagged `Decision: D15`
- **Choice & Why:** Replaced custom token with stdlib RFC 7519 HS256 JWT (`HttpOnly` cookie or Bearer token), guarded all page + `/api/*` routes with `requireAuth`/`guestOnly`, and added `hx-boost="true"` + 401 guard.

### D16. Persistent per-language silos, enforced Go harness & fixed mechanical runtime hooks
- **When:** day 3 | **Area:** agent runtime / persistence / guardrails | **Commits:** tagged `Decision: D16`
- **Choice & Why:** Moved `WORKSPACE_ROOT` to `/data/workspaces/<user>/<lang>/`, added SQLite `language_tracks`/`concept_mastery`/`memory_entries` (FTS5), serialized `openTurn`/`execInSilo`/`commitTurn` with `--conversation` resume, fixed hooks to camelCase JSON, and added progress/recalibrator/compactor skills.

### D17. Strict sequential lesson progression gating & full-lockdown 20-min study UI
- **When:** day 3 | **Area:** domain / HTTP / UI | **Commits:** tagged `Decision: D17`
- **Choice & Why:** Added `LearningPath.IsStepIndexUnlocked`/`IsStepUnlocked` requiring every prior step to be `completed` (disabling `skipped` bypass), enforced server-side redirects (`303`) on locked chapter pages and `403 Forbidden` on locked chapter test/status/verify/friction APIs, locked subsequent cards in `LearningTimeline` + `ChapterTestResultPage`, and upgraded `ChapterStudyPage` to an exam-style full-screen lockdown workspace (no-pause timer, focus tracking, sequential section unlock, and guarded exit modal).

### D18. Post-completion Final Certification Exam & publicly verifiable Mastery Certificate
- **When:** day 3 | **Area:** domain / data / agent / HTTP / UI | **Commits:** tagged `Decision: D18`
- **Choice & Why:** Added `ExamKind` (`diagnostic`|`final`), `domain.Certificate` + `CompetencyDelta`, SQLite `certificates` table, `Runner.GenerateFinalExam` (30-min capstone/chapter-grounded exam), `POST /api/paths/{id}/final-exam` (strictly gated on `100%` chapter completion), auto-minting on `>=80%` final pass, and a Stitch-designed print-ready public verification page (`GET /certificates/{code}`) with Before vs. After transcript.

### D19. Submission hardening: default fallback, gate-safe recalibration, path validation & gap sync
- **When:** day 3 | **Area:** domain / agent / HTTP / UI | **Commits:** tagged `Decision: D19`
- **Choice & Why:** Re-enabled default deterministic fallback in `cmd/server` so `agy` failures save a labeled actionable roadmap; changed 4+ missed-day recalibration from `skipped` to 5m fast-track compression so sequential gating never deadlocks; added prerequisite-order and learn-gap coverage validation with 1x repair retry; added `POST /api/paths/{id}/sync-gaps` to sync unfinished roadmap steps after gap edits while preserving completed work.

### D20. Browser-local exam recording with isolated takes
- **Choice & Why:** Await finalization before a retake and keep each take’s encoded audio in the browser. Grade the editable transcript independently of recording and speech recognition.
