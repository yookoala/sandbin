# Plan 0053: Add `?theme=false` / `?theme=0` Theme-Off Mode for Markdown and ANSI Previews

## Goal

Add a `?theme=false` / `?theme=0` query parameter to `.md` and `.ansi` preview pages so that when theme-off mode is requested, the Sandbin header (`<header class="page-head">`) and footer (`<footer class="site-footer">`) chrome are omitted. This enables embedding multiple ANSI or Markdown previews cleanly inside an HTML page using `<iframe>` elements. Document the feature in `skills/sandbin-preview/SKILL.md` (and `docs/usages/server-api.md`).

## Design

1. **Shell helper in `cmd/sandbin-server/docs.go`**:
   - Extract a shared internal helper `renderShell(title, bodyHTML, breadcrumb string, chrome bool) string` (or add `docShellChromeless(title, bodyHTML string) string` delegating to it).
   - Keep `docShell(title, bodyHTML, breadcrumb string) string` returning the exact byte-identical HTML it returns today (`chrome = true`).
   - When `chrome == false`:
     - Keep `<!doctype html>`, `<html lang="en">`, `<head>` (`meta`, `<title>`, favicon, `brandCSS`, `themeScript`), `<main>bodyHTML</main>`, and `docCopyJS`.
     - Omit `<header class="page-head">...</header>`, breadcrumb, and `<footer class="site-footer">...</footer>`.
2. **Handler query parameter in `cmd/sandbin-server/handlers.go`**:
   - In the `.md` / `.ansi` preview branch of `getFile` (after the `?raw=1` / `?raw=true` check, so `?raw=1` continues to take precedence):
     - Check `theme := r.URL.Query().Get("theme")`.
     - Treat `theme == "0" || strings.EqualFold(theme, "false")` as theme-off mode (`?theme=0`, `?theme=false`, `?theme=False`, `?theme=FALSE`).
     - Any other value (absent, `?theme=1`, `?theme=true`, `?theme`, `?theme=yes`) renders the normal branded `docShell`.
     - When theme-off mode is active, render via the chromeless shell so header and footer are removed while `<main>` (including `.preview-rendered` and preview controls) stays intact.
     - Works identically for both `GET` and `HEAD` (with accurate `Content-Length`).
3. **Documentation**:
   - **`skills/sandbin-preview/SKILL.md`**: Under `## Previewing the three main cases`, document `?theme=false` / `?theme=0` on `.ansi` and `.md` preview URLs (removes the Sandbin header and footer chrome, ideal for embedding multiple ANSI or markdown previews inside an HTML page with `<iframe>`s), with a concise example (e.g. `<iframe src="option-a.ansi?theme=false"></iframe>`). Be careful not to introduce invalid `text/template` tokens.
   - **`docs/usages/server-api.md`**: Briefly note `?theme=false` / `?theme=0` alongside `?raw=1` / `?raw=true` in the `.md`/`.ansi` preview section.
4. **Tests in `cmd/sandbin-server/handlers_test.go`**:
   - Add `TestPreviewThemeOff` testing both `.md` and `.ansi`:
     - `?theme=false`, `?theme=False`, `?theme=FALSE`, `?theme=0` return `200 text/html; charset=utf-8` with `<main>`, `.preview-rendered`, rendered markdown/ANSI content, and **without** `<header class="page-head">` or `<footer class="site-footer">` or `Powered by Sandbin`.
     - `?theme`, `?theme=1`, `?theme=true`, and no query param still include `<header class="page-head">` and `<footer class="site-footer">`.
     - `?raw=1&theme=false` still returns raw bytes (`?raw=1` takes precedence).
     - `HEAD` with `?theme=false` returns `200` and matches `Content-Length` of the `GET` response.
   - Existing `TestSKILLMD*` and `docs_test.go` tests continue to pass.

---

## Implementer Plan & TODO List

- [x] Add TDD tests (`TestPreviewThemeOff`) in `cmd/sandbin-server/handlers_test.go` covering `?theme=false`, `?theme=False`, `?theme=FALSE`, `?theme=0`, non-opt-out values (`?theme`, `?theme=1`, `?theme=true`), `?raw=1&theme=false` precedence, and `HEAD` `Content-Length` for both `.md` and `.ansi`.
- [x] Run `go test ./cmd/sandbin-server -run TestPreviewThemeOff` to confirm the new test fails before implementation.
- [x] Update `cmd/sandbin-server/docs.go` to support rendering without header/footer chrome while keeping `docShell` byte-identical.
- [x] Update `cmd/sandbin-server/handlers.go` to check `?theme=false` / `?theme=0` (case-insensitive `false`) on `.md` and `.ansi` previews and render via the chromeless shell.
- [x] Document `?theme=false` / `?theme=0` (including iframe embedding for multiple ANSI/markdown previews) in `skills/sandbin-preview/SKILL.md` and note it in `docs/usages/server-api.md`.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` to confirm all tests pass without regressions.
- [x] Update Implementer TODO checkboxes in `docs/plans/0053-preview-theme-off-query.md`.

---

## Reviewer Plan & TODO List

- [x] Inspect `git diff` across `cmd/sandbin-server/docs.go`, `cmd/sandbin-server/handlers.go`, `cmd/sandbin-server/handlers_test.go`, `skills/sandbin-preview/SKILL.md`, and `docs/usages/server-api.md`.
- [x] Verify `?theme=false` / `?theme=0` (case-insensitive) removes `<header class="page-head">` and `<footer class="site-footer">` on both `.md` and `.ansi` previews while preserving rendered HTML, styling, and `?raw=1` precedence.
- [x] Verify normal previews and docs pages remain byte-identical to before, and non-matching `?theme=...` values stay themed.
- [x] Verify `skills/sandbin-preview/SKILL.md` clearly documents `?theme=false` / `?theme=0` for iframe embedding and renders cleanly as a Go `text/template`.
- [x] Independently run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` and confirm all pass.
- [x] Update Reviewer TODO checkboxes in `docs/plans/0053-preview-theme-off-query.md`.
