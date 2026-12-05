# Athena — 3-Minute Demo Recording Script

**Target length:** 2:45–3:00 (strictly under 3:00, screen recording only)
**Format:** Browser (left/main) + Terminal (briefly at start & end) at 1080p, 125% browser zoom for crisp readability.

---

## Pre-Recording Setup

1. Ensure Docker Desktop is running and clean any stale state if desired:
   ```bash
   docker compose down -v
   ```
2. Start Athena with your key (or without `GEMINI_API_KEY` if recording the deterministic fallback scene first):
   ```bash
   GEMINI_API_KEY="$GEMINI_API_KEY" docker compose up --build
   ```
3. Verify `curl -s http://localhost:8080/healthz` returns `{"agy":...,"db":"ok","status":"ok"}`.
4. Open **http://localhost:8080** in a clean browser window (no bookmarks bar, no personal info/emails visible).
5. Keep a second terminal tab ready to demonstrate graceful LLM fallback (either by running without `GEMINI_API_KEY` / with `AGY_TIMEOUT=1ms` or showing the fallback notice banner).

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
  - Under **Current Stack**, check 3–4 skills from the `skills.json` taxonomy (e.g., `Python`, `PostgreSQL`, `Docker`) and type `FastAPI` in the custom stack input.
  - Select **Experience Level:** `Senior Engineer (5+ yrs)`.
  - Enter **Target Goal:** `Production Go concurrency & net/http services`.
  - Click **Generate Learning Path**.
  - Watch the live **HTMX v2 SSE** panel stream `thought` lines and progressive `artifact` cards (`Skill Gap Analysis` and `Learning Timeline`), then click through to the dashboard (`/dashboard/{path_id}`).
- **Voiceover / Callout:**
  - "Athena saves the skill profile to SQLite and launches a sandboxed `agy` session loading runtime skills from `runtime/skills/`. Using `fsnotify`, Go validates structured JSON artifacts on disk—with a 1x self-healing repair retry if schema validation fails—and streams live thoughts and `templ` HTML cards over SSE."

---

### 0:50 – 1:15 | Core Capability 2: Gap Analysis (Editable)
- **On Screen:**
  - Scroll to **Skill Gap Analysis** on the dashboard.
  - Point out the `Skipped`, `Diff` (with `from ...` mental-model bridges), and `Learn` counters and badges.
  - In the inline form, add a concept: `context.Context`, status `learn`, reason `Cancellation across HTTP & goroutines` → click **Add Skill**.
  - Click **Remove** on one concept to show immediate HTMX swap and live counter recalculation.
- **Voiceover / Callout:**
  - "Starting from `skills.json`, Athena classifies what you can skip, what maps via mental-model diffs, and what you must learn from scratch. Learners can add or remove skills directly in place."

---

### 1:15 – 1:45 | Core Capability 3: Learning Path & Extensions (Pre-Standup + Recalibration)
- **On Screen:**
  - Show **Pre-Standup Focus — Next 20-Minute Sprint Queue** at the top of the dashboard. Click **Start** on the `20:00` countdown timer for 2 seconds, then **Pause**.
  - Scroll through the **Learning Timeline**: highlight the **Capstone Project**, atomic step durations, **Mental Model Bridge**, **Hands-On Kata**, and **2-Sentence Feynman Check**.
  - In the header bar, set **Missed days:** `2` and click **Recalibrate** → watch the timeline durations compress deterministically without an LLM call.
- **Voiceover / Callout:**
  - "The learning path breaks the capstone into atomic micro-sprints. **Pre-Standup Mode** queues the next 20 minutes with a built-in timer, and **Missed-Day Recalibration** compresses the remaining schedule deterministically in pure Go."

---

### 1:45 – 2:30 | Core Capability 4: Progress Check & Interactive Agent Extensions
- **On Screen:**
  - **Mentor Debate (Path Change Pushback):** On Step 2 or Step 3 (one with prerequisites), click **↑ Up** to move it ahead of its prerequisite.
    - The **Athena Mentor Debate** drawer opens with `Pushback`, `Risk` badge, **Missing Prerequisites**, and **Suggested Compromise**.
    - Click **Accept Risk & Apply Reorder** → timeline reorders and persists.
  - **Skill Tester / 2-Sentence Feynman Gate:** In Step 1's **Verify Kata / Feynman Answer** box, paste a concise 2-sentence explanation and click **Check Understanding** → show the `Passed` / `Fail` feedback card with hint.
  - **Friction Unblock Hint:** In **I'm Stuck (Log Friction)**, enter `Unsure when to close a channel with multiple senders` and click **Get Unblock Hint** → scroll briefly to **Friction Log & Unblock Hints** showing the saved blocker and `Athena Hint`.
  - **Progress Check:** Click **Mark Complete** on Step 1 (and optionally **Skip** on another step) → show the `done` counter increment and the step badge update.
- **Voiceover / Callout:**
  - "Progress checks track completed and skipped steps—and when you change the path order, **Mentor Debate** pushes back on missing prerequisites before letting you explicitly accept the risk. Each step also includes a **2-sentence Feynman verifier** and an **I'm Stuck** friction log that persists blockers with targeted unblock hints."

---

### 2:30 – 2:55 | Core Capability 5 (Continued): Graceful LLM Failure Fallback & Container Checks
- **On Screen:**
  - Show the fallback path: run generation with `agy` unavailable / `GEMINI_API_KEY` unset (or switch to a pre-opened tab started without a key).
  - Point to the amber banner on the dashboard:
    > `Generated with deterministic fallback because the agy runtime was unavailable.`
  - Show that the gap analysis, learning timeline, pre-standup queue, and progress controls all still work seamlessly.
  - Briefly flash terminal output of `./scripts/check.sh all` passing (`templ generate`, `go vet`, `go test -race`, `go build` — exit 0).
- **Voiceover / Callout:**
  - "When the LLM or `agy` runtime is unavailable or times out, Athena never crashes—it degrades cleanly to its deterministic `skills.json` fallback with a clear banner, keeping every workflow usable. And all builds, `templ` generation, `go vet`, and race tests run reproducibly inside Docker via `./scripts/check.sh all`."

---

### 2:55 – 3:00 | Wrap-Up
- **On Screen:** Hold on the Athena dashboard.
- **Voiceover / Callout:**
  - "That's Athena—idiomatic Go, pure-Go SQLite, `templ`, HTMX v2 SSE, and resilient agentic learning paths. Thanks for watching!"

---

## Coverage Verification Checklist

- [x] **Stack named on screen:** Go 1.22+ `net/http`, `modernc.org/sqlite`, `templ`, HTMX v2 SSE, `agy`
- [x] **Core 1 — Skill profile:** Stack checkboxes + custom skills + experience + goal
- [x] **Core 2 — Gap analysis:** `skills.json` skip/diff/learn + inline Add & Remove
- [x] **Core 3 — Learning path:** Capstone + atomic micro-sprints + mental model bridges + katas
- [x] **Core 4 — Progress check:** Mark Complete / Skip + path change (Reorder + Recalibrate)
- [x] **Core 5 — Agent feature + LLM failure:** Live SSE thoughts/artifacts + deterministic fallback banner
- [x] **Extensions shown:** Pre-Standup 20m mode, Missed-Day Recalibration, Mentor Debate pushback, Skill Tester / Feynman gate, Friction unblock hints, HTMX v2 SSE streaming
