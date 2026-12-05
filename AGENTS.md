# Athena — Project Agent Constitution

Athena is a Go-based learning path engine built for the **Go Beyond Your Stack** hackathon.

## Locked Stack
- **Language & HTTP**: Go 1.22+ standard library `net/http` (`http.ServeMux` with method/path routing). No third-party routers (`gin`, `echo`, `fiber`, `chi`, `gorilla/mux`).
- **Database**: `modernc.org/sqlite` (pure Go). Never use `github.com/mattn/go-sqlite3` or CGO drivers.
- **UI & Streaming**: `templ` + HTMX v2 SSE (`hx-ext="sse"`, `sse-connect`, `sse-swap`). Never embed raw HTML strings in Go handlers.
- **Runtime Agent**: `agy` invoked by Athena's Go runner, loading runtime skills from `runtime/skills/`.

## Strict Layer Separation
- `.agents/` — Build-time rules, hooks, and skills for **you** (the coding agent).
- `runtime/skills/` — Runtime skills passed to **Athena's `agy` subprocess** for end-user learning path generation. Never move runtime skills into `.agents/skills/`.

## Hackathon Non-Negotiables
1. **Zero secrets**: Never commit API keys, tokens, or `.env` files. Never log secrets.
2. **Preserve git history**: Never squash, rebase, `reset --hard`, `commit --amend` pushed commits, or force-push.
3. **Decision log**: Record real architectural/tooling decisions in `.worklog/README.md` (`D1`, `D2`, ...) under 200 lines total, and tag corresponding commits with a trailing `Decision: D<N>` line.
4. **Resilient agent UX**: Every LLM/`agy` integration must degrade gracefully when calls fail or time out.
5. **Containerized sanity checks only**: Always run `templ generate`, `go vet`, `go test -race`, and `go build` inside Docker via `./scripts/check.sh` — never directly on the host.

## Environment & Secrets Control (`zfleak`)
1. Local environment variables and secrets (e.g., `GEMINI_API_KEY`) are managed via `zfleak` under the environment name **`athena`** — never store real keys in `.env` committed to git.
2. In interactive shells, activate with:
   ```bash
   use-project athena
   ```
3. In non-interactive / agent shell commands that need project environment variables (such as `docker compose up --build`, `./scripts/smoke_docker.sh`, or `agy` runs), wrap the command in a login shell:
   ```bash
   zsh -lic "use-project athena && <command>"
   ```
4. Never print or log resolved secret values (do not paste `zfleak show athena` output into logs, PRs, or commits). See `.agents/rules/zfleak-env.md` for full rules.

## When to Activate Builder Skills
- Writing/editing Go code or `go.mod` → `.agents/skills/idiomatic-go-guardrail/SKILL.md`
- Writing/editing `.templ` files or SSE/HTMX routes → `.agents/skills/templ-htmx-sse-patterns/SKILL.md`
- Running sanity checks in containers → `.agents/skills/container-sanity-checks/SKILL.md`
- Finishing any code change → `.agents/skills/verify-before-done/SKILL.md`
- Logging decisions or committing work → `.agents/skills/worklog-decision-sync/SKILL.md`
