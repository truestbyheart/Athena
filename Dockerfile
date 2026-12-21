# syntax=docker/dockerfile:1

# Stage 1: Build static Go binary and generate templ views
FROM golang:1.26-bookworm AS builder

WORKDIR /src

# Install templ CLI
RUN go install github.com/a-h/templ/cmd/templ@latest

# Download Go module dependencies first for better layer caching
COPY go.mod go.sum* ./
RUN go mod download

# Copy application source
COPY . .

# Generate templ files if any exist outside .git and .agents
RUN if find . -name '*.templ' -not -path './.git/*' -not -path './.agents/*' | grep -q .; then templ generate; fi

# Build static Linux binaries (pure-Go modernc.org/sqlite, CGO disabled)
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/athena ./cmd/server \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/kb-sync ./cmd/kb-sync \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/athena-eval ./cmd/eval

# Stage 2: Minimal non-root runtime image
FROM debian:bookworm-slim AS runtime

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git curl jq \
    && rm -rf /var/lib/apt/lists/*

# Create non-root user and runtime directories
RUN groupadd --gid 10001 athena \
    && useradd --uid 10001 --gid 10001 --create-home --shell /usr/sbin/nologin athena \
    && mkdir -p /app /data /data/workspaces /home/athena/.gemini \
    && chown -R athena:athena /app /data /data/workspaces /home/athena/.gemini

WORKDIR /app

ENV PORT=8080 \
    DB_PATH=/data/athena.db \
    WORKSPACE_ROOT=/data/workspaces \
    SKILLS_GRAPH_PATH=/app/skills.json \
    RUNTIME_SKILLS_DIR=/app/runtime/skills \
    AGY_BIN=agy \
    AGY_TIMEOUT=120s \
    AGY_MODEL=gemini-4-neon-medium \
    AGY_FAST_MODEL=gemini-3.8-flash-low \
    AGY_EFFORT= \
    AGY_MODE=accept-edits \
    AGY_DETERMINISTIC_MENTOR=false \
    PATH="/home/athena/.local/bin:${PATH}"

# Install official Antigravity CLI (agy) before copying app layers so Docker caches it across code edits
USER athena
RUN (curl -fsSL https://antigravity.google/cli/install.sh | bash || (sleep 3 && curl -fsSL https://antigravity.google/cli/install.sh | bash)) \
    && agy --version

COPY --from=builder --chown=athena:athena /out/athena /app/athena
COPY --from=builder --chown=athena:athena /out/kb-sync /app/kb-sync
COPY --from=builder --chown=athena:athena /out/athena-eval /app/athena-eval
COPY --chown=athena:athena skills.json /app/skills.json
COPY --chown=athena:athena eval/ /app/eval/
COPY --chown=athena:athena runtime/ /app/runtime/

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/healthz || exit 1

ENTRYPOINT ["/app/athena"]
