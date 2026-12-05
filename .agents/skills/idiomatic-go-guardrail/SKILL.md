---
name: idiomatic-go-guardrail
description: >-
  Enforces idiomatic Go 1.22+ engineering rules for Athena. Use whenever
  creating or modifying .go files, go.mod, HTTP routes, SQLite queries, or
  concurrency/subprocess runners to prevent over-abstraction, CGO failures,
  and leaked contexts.
---

# Idiomatic Go Guardrail

Follow these rules strictly for all Go code in Athena.

## 1. Routing: Go 1.22+ `net/http` Only
- Use standard library `http.NewServeMux()` with method and path parameters:
  ```go
  mux := http.NewServeMux()
  mux.HandleFunc("GET /paths/{id}", h.GetPath)
  mux.HandleFunc("POST /paths/{id}/steps/{stepID}/complete", h.CompleteStep)
  ```
- Read path params via `r.PathValue("id")`.
- **Forbidden**: `gin`, `echo`, `fiber`, `chi`, `gorilla/mux`, or custom regex routers.

## 2. SQLite: Pure Go Only (`modernc.org/sqlite`)
- Import `_ "modernc.org/sqlite"` and open with `sql.Open("sqlite", dsn)`.
- Enable WAL mode and foreign keys on startup (`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;`).
- **Forbidden**: `github.com/mattn/go-sqlite3` or any CGO-dependent driver.

## 3. Error Handling
- Wrap every propagated error with context using `%w`:
  ```go
  if err != nil {
      return fmt.Errorf("load skill profile %s: %w", userID, err)
  }
  ```
- **Forbidden**: `panic(...)` in request/service code, or silently discarding errors (`_ = db.Close()` without explicit justification; handle or log errors).

## 4. Context Propagation
- Every function in `runner.go`, `watcher.go`, `repo.go`, and any I/O or subprocess boundary **must** accept `ctx context.Context` as its first parameter.
- Pass `r.Context()` from HTTP handlers down into DB queries (`QueryContext`, `ExecContext`) and `exec.CommandContext(ctx, ...)`.
- Never store `context.Context` inside a struct.

## 5. Anti-Slop Simplicity
- Return concrete structs, not interfaces. Define small 1–3 method interfaces **only at the consumer site** when a real test double or second implementation is needed.
- No factory patterns, DI containers, or empty wrapper layers (`ServiceImpl`, `BaseRepository`, `AbstractHandler`).
- Keep packages flat and purposeful (`internal/domain`, `internal/repo`, `internal/agent`, `internal/http`, `internal/ui`).
