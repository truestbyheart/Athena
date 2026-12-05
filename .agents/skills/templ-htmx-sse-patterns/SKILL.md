---
name: templ-htmx-sse-patterns
description: >-
  Enforces canonical templ + HTMX v2 Server-Sent Events (SSE) patterns for
  Athena's UI and live streaming endpoints. Use whenever creating or editing
  .templ files, HTMX attributes, or Go SSE HTTP handlers.
---

# templ + HTMX v2 SSE Patterns

## 1. Zero Raw HTML in Go Handlers
- All HTML markup must live in `.templ` files and compile cleanly via `templ generate`.
- **Never** build HTML strings (`"<div>..."`, `fmt.Fprintf(w, "<p>...")`) inside `handlers*.go`.
- Render components directly to `http.ResponseWriter` or a `bytes.Buffer` (for SSE frames) via `component.Render(r.Context(), w)`.

## 2. Canonical HTMX v2 SSE Pattern
HTMX v2 uses the official `sse` extension (`hx-ext="sse"` with `sse-connect` and `sse-swap`), **not** legacy HTMX v1 `hx-sse="connect:..."`.

Copy the exact structure in [examples/sse-stream.templ](./examples/sse-stream.templ):
- Load HTMX v2 and `htmx-ext-sse` in the base layout `<head>`.
- Put `hx-ext="sse"`, `sse-connect="/runs/{id}/events"`, and `sse-close="done"` on the stream container.
- Put `sse-swap="<event-name>"` on target child elements.

## 3. Mandatory Go SSE Handler Contract
Every SSE endpoint **must**:
1. Assert `flusher, ok := w.(http.Flusher)`; return `http.StatusInternalServerError` if unsupported.
2. Set required headers before writing:
   ```go
   w.Header().Set("Content-Type", "text/event-stream")
   w.Header().Set("Cache-Control", "no-cache")
   w.Header().Set("Connection", "keep-alive")
   w.Header().Set("X-Accel-Buffering", "no")
   ```
3. Format multi-line HTML payloads from `templ` by prefixing **every line** with `data: ` (SSE breaks on bare newlines), followed by `\n\n`, then `flusher.Flush()`.
4. Always `select` on `<-r.Context().Done()` so client disconnects immediately exit the loop without leaking goroutines:
   ```go
   for {
       select {
       case <-r.Context().Done():
           return
       case ev, ok := <-events:
           if !ok {
               fmt.Fprintf(w, "event: done\ndata: complete\n\n")
               flusher.Flush()
               return
           }
           if err := writeSSEComponent(r.Context(), w, flusher, ev.Name, ev.Component); err != nil {
               return
           }
       }
   }
   ```

## 4. After Editing `.templ` Files
Always run `templ generate` before `go vet ./...` and `go test -race ./...`. Never manually edit generated `*_templ.go` files.
