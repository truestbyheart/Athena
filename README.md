# Athena

**Adaptive Delta Learning Path Engine — Go Beyond Your Stack Hackathon**

Athena maps an engineer's existing stack and experience level to a target goal, skips concepts they already know, highlights conceptual diffs, and generates atomic micro-sprints (≤25 minutes each) with hands-on katas and 2-sentence Feynman checks.

## Tech Stack

- **Language & HTTP:** **Go** (1.22+ standard library `net/http` with method/path `http.ServeMux`, zero third-party routers)
- **Database:** `modernc.org/sqlite` (pure-Go SQLite with WAL mode and foreign keys, `CGO_ENABLED=0`)
- **UI & Live Streaming:** `templ` (compile-time type-safe HTML) + **HTMX v2 SSE** (`hx-ext="sse"`, `sse-connect`, `sse-swap`)
- **Runtime Agent:** `agy` CLI subprocess invoked by Athena's Go runner, loading runtime skills from `runtime/skills/`
- **Container Runtime:** Multi-stage non-root Docker image (`golang:1.26-bookworm` builder → `debian:bookworm-slim` runtime)

---

## Quick Start (Local Run)

### Docker Compose (Recommended)

Create a `.env` file from `.env.example` (`cp .env.example .env`) with the minimal required environment variables:

```env
AGY_AUTH_MODE="google_subscription"
ALLOW_DEMO_LOGIN=true
DISABLE_DEVELOPER_LOGIN=false
```

Then start Athena:

```bash
docker compose up --build
```

Open **http://localhost:8080** in your browser (sign in via Local / Demo Developer Sign-In, then connect your Antigravity subscription once on **http://localhost:8080/settings/agy-auth**). Health check endpoint: **http://localhost:8080/healthz**.

> **Alternative — Gemini API Key Mode:**
> Set `AGY_AUTH_MODE=api_key` and `GEMINI_API_KEY="your-api-key"` in `.env` to authenticate `agy` automatically without the in-app Google Subscription handshake.

> **Graceful Degradation (No Key / No `agy` Required):**
> If `GEMINI_API_KEY` is unset or the `agy` binary is unavailable, times out, or fails, Athena does **not** crash. It emits a clear fallback notice and degrades cleanly to its deterministic `skills.json` gap analyzer and micro-sprint generator, so every core workflow remains runnable offline.
>
> ```bash
> # Run immediately in deterministic fallback mode (no API key needed)
> docker compose up --build
> ```

Stop and remove the container:

```bash
docker compose down
```

### Containerized Verification & Smoke Checks

All Go builds, `templ` code generation, static analysis, and race-detector tests run inside a reproducible Docker container — never relying on host Go or CGO toolchains:

```bash
# Full check suite: templ generate, go vet, go test -race, go build
./scripts/check.sh all
# or via Makefile:
make check

# End-to-end Docker runtime smoke test (/healthz + live HTTP flow)
./scripts/smoke_docker.sh
# or quick /healthz container smoke via Makefile:
make docker-smoke
```

---

## Core Capabilities

| # | Core Capability | How Athena Implements It |
|---|---|---|
| 1 | **Skill Profile** | Onboarding form (`GET /`) captures current stack (searchable `skills.json` taxonomy checkboxes + custom comma-separated skills), experience level, target goal, and optional docs/RFC URLs, persisted in SQLite (`profiles`). |
| 2 | **Gap Analysis** | Compares current stack against the target goal starting from `skills.json`, classifying concepts into `skip`, `diff` (with `mapped_from` mental-model bridges), and `learn`. Users can add (`POST /api/profiles/{profile_id}/gaps`) or remove (`DELETE /api/profiles/{profile_id}/gaps`) skills inline via HTMX and sync the unfinished roadmap (`POST /api/paths/{id}/sync-gaps`) while preserving completed steps. |
| 3 | **Learning Path** | Generates a capstone-oriented sequence of atomic micro-sprints (`GET /dashboard/{path_id}`), each with duration, prerequisites, mental-model bridge, hands-on kata, and 2-sentence Feynman verification prompt—validated for prerequisite ordering and full `learn`-concept coverage. |
| 4 | **Progress Check** | Enforces strict sequential chapter progression (`POST /api/paths/{id}/steps/{step_id}/status`), updates completion counters and the next 20-minute sprint queue, unlocks the next chapter on completion, and handles path changes via prerequisite-aware reordering and gate-safe missed-day recalibration. |
| 5 | **Agent Feature & LLM Failure Handling** | Spawns a sandboxed `agy` session that streams live thoughts and validated JSON artifacts over HTMX v2 SSE (`GET /api/jobs/{id}/stream`). If an artifact fails Go `Validate()` (including prerequisite order or learn-gap coverage), Athena triggers **1x self-healing repair retry** (`schema-self-healer`). If `agy` is missing, errors, or times out (`AGY_TIMEOUT`, default `0` / indefinite; set e.g. `AGY_TIMEOUT=120s` or `AGY_TIMEOUT=1ms` to enforce a deadline), Athena falls back deterministically to `skills.json`, persists the actionable roadmap, and surfaces a non-blocking banner on the dashboard. |

---

## Extensions Built

1. **20-Minute Pre-Standup Mode:** Auto-selects the next pending micro-sprint steps that fit within a 20-minute window (`domain.NextPreStandupSteps`) alongside a built-in `20:00` countdown timer (`Start` / `Pause` / `Reset`).
2. **Missed-Day Recalibration:** Pure-Go deterministic schedule compression (`POST /api/paths/{id}/recalibrate`) that recalculates remaining step durations without guilt or waiting on an LLM call.
3. **Mentor Debate Pushback:** Attempting to move a step before its prerequisites (`POST /api/paths/{id}/reorder`) opens the **Athena Mentor Debate** drawer with risk level, missing prerequisites, and a suggested compromise—plus an explicit **Accept Risk & Apply Reorder** override.
4. **Skill Tester / 2-Sentence Feynman Gate:** Inline kata and 2-sentence Feynman explanation verifier (`POST /api/paths/{id}/steps/{step_id}/verify`) returning structured `Pass`/`Fail` feedback and targeted hints.
5. **Friction Log & Unblock Hints:** Per-step **"I'm Stuck"** logger (`POST /api/paths/{id}/steps/{step_id}/friction`) that records blockers in SQLite and returns targeted unblock hints.
6. **Live HTMX v2 SSE Streaming:** Streams real-time agent thoughts (`thought`), progressive validated artifact cards (`artifact`), error notices (`error`), and completion banners (`done`) directly as `templ`-rendered HTML fragments.

---

## Architecture Overview

```text
Browser (templ + HTMX v2 SSE)
        │
        ▼
internal/http (Go 1.22+ net/http ServeMux)
   ├── internal/ui      ──► Type-safe templ views & SSE HTML fragments
   ├── internal/repo    ──► Pure-Go SQLite (modernc.org/sqlite, WAL, FK)
   ├── internal/domain  ──► Concrete structs, Validate(), SkillGraph, Scheduler
   └── internal/agent   ──► Sandboxed agy runner + fsnotify watcher + SSE Broker
                                │
                                ├── Loads runtime/skills/* (end-user prompts)
                                ├── Watches output/gaps.json & output/learning_path.json
                                ├── Validates via Go Validate() + 1x schema-self-healer retry
                                └── Falls back deterministically to skills.json on failure/timeout
```

### Strict Layer Separation

- **`.agents/` & `.githooks/` (Build-Time Only):** Coding-agent constitution (`AGENTS.md`), builder skills (`idiomatic-go-guardrail`, `templ-htmx-sse-patterns`, `container-sanity-checks`, `verify-before-done`, `worklog-decision-sync`), and lifecycle hooks that enforce containerized checks and prevent stack drift.
- **`runtime/skills/` (Runtime Only):** End-user prompt skills passed exclusively to Athena's `agy` subprocess (`doc-analyzer`, `gap-analyzer`, `path-builder`, `anti-fluff-curator`, `schema-self-healer`, `mentor-debate`, `skill-tester`).

### Key Routes

| Method & Path | Purpose |
|---|---|
| `GET /healthz` | JSON health check (`status`, `db`, `agy`) |
| `GET /` | Skill profile onboarding & saved paths list |
| `POST /api/paths/generate` | Persist profile, launch background generation job, return SSE stream panel |
| `GET /api/jobs/{id}/stream` | HTMX v2 SSE stream (`thought`, `artifact`, `error`, `done`) |
| `GET /dashboard/{path_id}` | Full dashboard (Pre-Standup queue, Gap Analysis, Timeline, Friction Log) |
| `POST /api/profiles/{profile_id}/gaps` | Add custom skill to gap analysis (flags roadmap out of sync) |
| `DELETE /api/profiles/{profile_id}/gaps` | Remove skill from gap analysis (flags roadmap out of sync) |
| `POST /api/paths/{id}/sync-gaps` | Sync unfinished roadmap steps to updated gaps (preserves completed steps) |
| `POST /api/paths/{id}/steps/{step_id}/status` | Update unlocked step status (`pending` / `in_progress` / `completed`) |
| `POST /api/paths/{id}/reorder` | Propose step reorder (triggers Mentor Counsel on prerequisite violation) |
| `POST /api/paths/{id}/steps/{step_id}/verify` | Evaluate kata or 2-sentence Feynman answer |
| `POST /api/paths/{id}/recalibrate` | Compress schedule after missed days (gate-safe fast-tracking) |
| `POST /api/paths/{id}/steps/{step_id}/friction` | Log a blocker and generate an unblock hint |
| `POST /api/paths/{id}/final-exam` | Launch Final Certification Exam after 100% chapter completion |
| `GET /certificates/{code}` | Publicly verifiable Before vs. After Mastery Certificate |

---

## Submission Artifacts

- **Decision Log:** [.worklog/README.md](.worklog/README.md) (decisions `D1`–`D19` linked to git commit trailers)
- **3-Minute Demo Script:** [docs/DEMO_SCRIPT.md](docs/DEMO_SCRIPT.md)
- **Agent Configuration:** [AGENTS.md](AGENTS.md), `.agents/`, and `runtime/skills/`
