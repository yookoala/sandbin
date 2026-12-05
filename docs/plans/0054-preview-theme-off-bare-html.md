# Plan 0054: Return Bare Rendered HTML for `?theme=false` / `?theme=0` Previews

## Goal

Refine `?theme=false` / `?theme=0` on `.md` and `.ansi` previews so that **all** Sandbin wrappers, theme styles, scripts, header, footer, `<main>`, `.preview-rendered`, `.preview-raw`, and `.preview-bar` (`Download` / `View Raw`) buttons are removed, returning only a minimal HTML5 document containing the rendered Markdown or ANSI HTML directly in `<body>`.

## Design

1. **Minimal HTML helper (`cmd/sandbin-server/docs.go`)**:
   - Restore `docShell(title, bodyHTML, breadcrumb string) string` to its simple single-purpose form (removing `renderShell` / `docShellChromeless`).
   - Add `bareHTML(title, body string) string`:
     ```go
     func bareHTML(title, body string) string {
         return "<!doctype html>\n<html lang=\"en\">\n<head>\n" +
             "<meta charset=\"utf-8\">\n" +
             "<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
             "<title>" + html.EscapeString(title) + "</title>\n" +
             "</head>\n<body>\n" +
             body +
             "</body>\n</html>\n"
     }
     ```
   - Contains no `<style>`, no `<script>`, no `<link>`, no `<header>`, no `<footer>`, no `<main>`, and no Sandbin wrapper divs or buttons.
2. **Handler (`cmd/sandbin-server/handlers.go`)**:
   - In `getFile`'s `.md` / `.ansi` branch (after the `?raw=1` / `?raw=true` check):
     - If `theme := r.URL.Query().Get("theme"); theme == "0" || strings.EqualFold(theme, "false")`:
       - For `.md`: `rendered = bareHTML(name, renderMarkdownPreview(content))`
       - For `.ansi`: `rendered = bareHTML(name, ansiToHTML(string(content))+"\n")`
     - Otherwise: keep the exact existing branded `docShell` with `.preview-bar`, `.preview-rendered`, and (for `.md`) `.preview-raw` + toggle script.
3. **Tests (`cmd/sandbin-server/handlers_test.go`)**:
   - Update `TestPreviewThemeOff` to assert:
     - Exact bare HTML structure (`<!doctype html>`, `<meta charset="utf-8">`, `<title>`, `<body>`, rendered markdown/ANSI output).
     - Complete absence of Sandbin wrappers/chrome/assets: `<style>`, `<script>`, `<header`, `<footer`, `<main>`, `preview-bar`, `preview-rendered`, `preview-raw`, `href="?raw=1"`, `Download`, `View Raw`, `Powered by Sandbin`, `favicon.svg`.
     - Normal previews (no `?theme`, `?theme`, `?theme=1`, `?theme=true`) still include the full branded shell and `.preview-bar`.
     - `?raw=1&theme=false` precedence and `HEAD` `Content-Length` parity remain verified.
4. **Documentation**:
   - Update `skills/sandbin-preview/SKILL.md` and `docs/usages/server-api.md` to state clearly that `?theme=false` / `?theme=0` strips all Sandbin theme wrappers, styles, scripts, and buttons (`Download` / `View Raw`), returning only the bare rendered HTML document for direct `<iframe>` embedding.

---

## Implementer Plan & TODO List

- [x] Update `TestPreviewThemeOff` in `cmd/sandbin-server/handlers_test.go` to require bare rendered HTML with no wrappers, styles, scripts, or buttons, and confirm it fails before implementation.
- [x] Update `cmd/sandbin-server/docs.go` (restore `docShell`, replace `docShellChromeless`/`renderShell` with `bareHTML`) and `cmd/sandbin-server/handlers.go` to return `bareHTML` on `?theme=false` / `?theme=0`.
- [x] Update `skills/sandbin-preview/SKILL.md` and `docs/usages/server-api.md` to document the bare HTML behavior accurately.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` to confirm all tests pass without regressions.
- [x] Update Implementer TODO checkboxes in `docs/plans/0054-preview-theme-off-bare-html.md`.

---

## Reviewer Plan & TODO List

- [x] Inspect `git diff` across `cmd/sandbin-server/docs.go`, `cmd/sandbin-server/handlers.go`, `cmd/sandbin-server/handlers_test.go`, `skills/sandbin-preview/SKILL.md`, and `docs/usages/server-api.md`.
- [x] Verify `?theme=false` / `?theme=0` on both `.md` and `.ansi` returns only the minimal HTML5 document with the rendered content in `<body>` — no `<style>`, `<script>`, `<header>`, `<footer>`, `<main>`, `.preview-bar`, `.preview-rendered`, `.preview-raw`, or buttons.
- [x] Verify normal previews, docs pages, `?raw=1` precedence, and `HEAD` `Content-Length` remain intact.
- [x] Verify `skills/sandbin-preview/SKILL.md` accurately documents the bare HTML iframe behavior and renders cleanly as a Go `text/template`.
- [x] Independently run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` and confirm all pass.
- [x] Update Reviewer TODO checkboxes in `docs/plans/0054-preview-theme-off-bare-html.md`.
