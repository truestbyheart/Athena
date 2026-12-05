# Environment & Secrets Control (`zfleak` — `athena`)

Athena uses `zfleak` for local environment and secret management under the project environment name **`athena`**.

## Mandatory Rules

1. **Always load via `zfleak` (`athena`)**:
   - Interactive shell:
     ```bash
     use-project athena
     ```
   - Agent / non-interactive shell commands requiring runtime env vars (e.g., `GEMINI_API_KEY`, `PORT`, `AGY_TIMEOUT`):
     ```bash
     zsh -lic "use-project athena && <command>"
     ```
   - Example (running Athena in Docker Compose with `zfleak`-managed secrets):
     ```bash
     zsh -lic "use-project athena && docker compose up --build"
     ```
2. **Never leak secrets**:
   - Never commit `.env` files or inline API keys in code, Dockerfiles, compose files, or docs.
   - Never run `zfleak show athena` or `env` / `printenv` in ways that dump secret values into logs, transcripts, PR descriptions, or commits.
3. **Project registration & management**:
   - First-time setup: `zfleak new-project athena .` (or `zfleak register-path athena .`)
   - Edit variables safely: `zfleak edit athena`
4. **Containerized checks still apply**:
   - Offline sanity checks (`./scripts/check.sh all`) do not require secrets and must continue running inside Docker.
   - Live container runs (`docker compose up`, `./scripts/smoke_docker.sh`) and live `agy` invocations should run through `zsh -lic "use-project athena && ..."`.
