# Athena — 3-Minute Demo Recording Script

**Target length:** 2:45–3:00 (strictly under 3:00, screen recording only)
**Format:** Browser (left/main) + Terminal (briefly at start & end) at 1080p, 125% browser zoom for crisp readability.

---

## Pre-Recording Setup

1. Ensure Docker Desktop is running and clean any stale state if desired:
   ```bash
   docker compose down -v
   ```
2. Start Athena with your key (or without `GEMINI_API_KEY` / with `AGY_TIMEOUT=1ms` to test deterministic fallback):
   ```bash
   GEMINI_API_KEY="$GEMINI_API_KEY" docker compose up --build
   ```
3. Verify `curl -s http://localhost:8080/healthz` returns `{"agy":...,"db":"ok","status":"ok"}`.
4. Open **http://localhost:8080** in a clean browser window (no bookmarks bar, no personal info/emails visible) and sign in via Demo Login (or Google OAuth).
5. Keep a second terminal tab ready to demonstrate forced LLM failure & graceful deterministic fallback via `AGY_TIMEOUT=1ms docker compose up` (or without `GEMINI_API_KEY`).

---

## Timestamped Script (0:00 – 3:00)

### 0:00 – 0:20 | Intro, Stack & Local Launch
- **On Screen:**
  - Terminal showing `docker compose up --build` running and `curl -s http://localhost:8080/healthz` returning `status: "ok"`, `db: "ok"`.
  - Switch to browser at `http://localhost:8080` (**Build Your Delta Learning Path**).
- **Voiceover / Callout:**
  - "This is **Athena**, an adaptive delta learning path engine built in **Go** using stdlib `net/http`, pure-Go `modernc.org/sqlite`, `templ`, and HTMX v2 Server-Sent Events—running in a single multi-stage non-root Docker container."

---

### 0:20 – 0:50 | Core Capability 1: Skill Profile & Core Capability 5: Live Agent SSE Streaming
- **On Screen:**
  - Under **Current Stack**, select `Python`, `PostgreSQL`, `Docker` and add per-language experience (`Python`, `5` yrs).
  - Enter **Target Language:** `Go` and **Target Goal:** `Build a production Go HTTP service with concurrency`.
  - Click **Skip Exam & Generate Path Directly** (mention the optional timed diagnostic exam is available for evidence-based skipping).
  - Watch the live **HTMX v2 SSE** panel stream `thought` lines and progressive `artifact` cards (`Skill Gap Analysis` and `Learning Timeline`), then open the dashboard (`/dashboard/{path_id}`).
- **Voiceover / Callout:**
  - "Athena saves the skill profile to SQLite and launches a sandboxed `agy` session loading runtime skills from `runtime/skills/`. Go validates structured JSON artifacts—including prerequisite order and learn-gap coverage—triggers a 1x self-healing repair retry if validation fails, and streams live thoughts and `templ` HTML cards over SSE."

---

### 0:50 – 1:20 | Core Capability 2: Gap Analysis (Editable + Roadmap Sync)
- **On Screen:**
  - Point to **Skill Gap Analysis** on the dashboard: highlight one skill that transfers (`Diff`, with `from Python` mental-model bridge) and one gap (`Learn`) that became a timed kata in the roadmap.
  - In the inline form, add `context.Context`, status `learn`, reason `Cancellation across HTTP & goroutines` → click **Add Skill**.
  - Point to the **Roadmap out of sync** banner, then click **Sync Unfinished Roadmap** → watch the new `context.Context` micro-sprint appear in `#learning-timeline` while completed steps stay untouched and the banner clears.
- **Voiceover / Callout:**
  - "Starting from `skills.json`, Athena classifies what to skip, what transfers via mental-model diffs, and what to learn. Editing gaps flags the roadmap as out of sync and lets you sync unfinished steps in one click without losing completed work."

---

### 1:20 – 2:00 | Core Capability 3 & 4: Timed Kata, Sequential Progression & Mentor Debate
- **On Screen:**
  - Show **Pre-Standup Focus — Next 20-Minute Sprint Queue** at the top of the dashboard (click **Start Sprint** for 2 seconds, then **Pause Sprint**).
  - On **Step 1** (unlocked), paste a concise 2-sentence explanation in **Verify Kata / Feynman Answer** and click **Check Understanding** → show the `Passed` feedback card.
  - Click **Mark Complete** on **Step 1** → watch the completion progress bar increment and **Step 2 unlock** (replacing its lock badge with live controls).
  - Now on **unlocked Step 2**, click **↑ Up** to propose moving it ahead of Step 1 → **Mentor Counsel — Prerequisite Warning** drawer opens with `Pushback`, `Risk` badge, **Missing Prerequisites**, and **Accept Risk & Apply Reorder**.
  - Optionally show **I'm Stuck (Log Friction)** on Step 2 and **Missed days: `4` → Recalibrate** in the header (compressing low-priority diffs to 5m skims without blocking progression).
- **Voiceover / Callout:**
  - "Each chapter is an atomic micro-sprint with a mental-model bridge, hands-on kata, and 2-sentence Feynman check. Completing Step 1 persists progress and unlocks Step 2. Proposing a prerequisite violation triggers **Mentor Counsel** pushback, and **Missed-Day Recalibration** compresses remaining diffs deterministically in pure Go without blocking the progression gate."

---

### 2:00 – 2:50 | Core Capability 5 (Continued): Forced LLM Failure & Deterministic Recovery
- **On Screen:**
  - Trigger a real agent failure through the standard launch (e.g., server started with `AGY_TIMEOUT=1ms` or without `GEMINI_API_KEY`).
  - Submit the same Python → Go HTTP service profile and click **Skip Exam & Generate Path Directly**.
  - Open the resulting dashboard and point to the amber notice banner:
    > `Generated with deterministic fallback because the agy runtime was unavailable.`
  - Click **Mark Complete** on Step 1 of the fallback roadmap to prove the saved path is immediately usable end-to-end.
  - Briefly flash terminal output of `./scripts/check.sh all` passing (`templ generate`, `go vet`, `go test -race` — exit 0).
- **Voiceover / Callout:**
  - "When `agy` fails or times out, Athena never leaves the learner stranded—it saves a clearly labeled deterministic fallback roadmap from `skills.json` so every core workflow remains runnable offline. And every template build, vet, and race test runs reproducibly in Docker via `./scripts/check.sh all`."

---

### 2:50 – 3:00 | Wrap-Up
- **On Screen:** Hold on the Athena dashboard.
- **Voiceover / Callout:**
  - "That's Athena—idiomatic Go, pure-Go SQLite, `templ`, HTMX v2 SSE, and resilient agentic learning paths. Thanks for watching!"

---

## Coverage Verification Checklist

- [x] **Stack named on screen:** Go 1.22+ `net/http`, `modernc.org/sqlite`, `templ`, HTMX v2 SSE, `agy`
- [x] **Core 1 — Skill profile:** Stack checkboxes + per-language experience + target goal + Skip Exam direct path
- [x] **Core 2 — Gap analysis:** `skills.json` skip/diff/learn + inline Add/Remove + Sync Unfinished Roadmap
- [x] **Core 3 — Learning path:** Capstone + atomic micro-sprints + mental model bridges + katas + prerequisite/gap validation
- [x] **Core 4 — Progress check:** Mark Complete unlocks next step + Mentor Counsel reorder on unlocked step + gate-safe Recalibration
- [x] **Core 5 — Agent feature + LLM failure:** Live SSE thoughts/artifacts + forced failure → labeled actionable fallback roadmap
- [x] **Extensions shown:** Pre-Standup 20m mode, Missed-Day Recalibration, Mentor Counsel pushback, Feynman verifier, Friction unblock hints, HTMX v2 SSE streaming
