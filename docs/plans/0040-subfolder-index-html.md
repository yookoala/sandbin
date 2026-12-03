# Subfolder `index.html` & Trailing-Slash `GET` — Plan

## Status

Implemented, reviewed, and closed 2026-12-03. Decision record:
`docs/decisions/0036-subfolder-index-html.md`. Feature and tests landed in commit `c33193f`
("feat: serve subfolder index.html and redirect unslashed folders") and API usage docs in
commit `f6daad0` ("docs: document subfolder index.html and trailing-slash redirect"). Review:
approved first pass with no findings. Full gate `env -u SANDBIN_API_KEY make test` green
(`gofmt -l .` empty, `go vet ./...`, `go build ./...`, `go test -count=1 ./...`,
`go test -race -count=1 ./...`); `cmd/sandbin` test count grew from 280 → 285 (+5 new tests).

## Background

`cmd/sandbin/handlers.go` (`getFile`, lines 273–280) currently passes every non-empty `sub`
straight to `cleanPath(sub)`, which refuses any trailing slash with `400 Bad Request`
(`path must not contain ., .., // or a trailing slash`). Meanwhile, `GET /{hash}/{dir}` only
looks up the exact stored file `{dir}` and never checks `{dir}/index.html`.

As a result, multi-page static sites or nested folders with `index.html` (e.g.
`mypath/index.html`, `docs/guide/index.html`) fail on both `GET /{hash}/mypath/` (`400`) and
`GET /{hash}/mypath` (`404`).

Per decision `0036-subfolder-index-html.md`:
- GitHub Pages style: `{dir}/index.html` makes `{dir}` a servable folder; folders without
  `index.html` fall through to `404` (preserving SPA `404.html` routing).
- `GET /{hash}/{dir}/` serves `{dir}/index.html` raw (`200`, `text/html; charset=utf-8`), or
  falls through to `404` (never serving a plain file named `{dir}`).
- `GET /{hash}/{dir}` serves an exact file `{dir}` if present; else if `{dir}/index.html`
  exists, answers `301 Moved Permanently` to `/{hash}/{dir}/` (preserving query string and
  percent-encoding); else falls through to `404`.
- `binAuthorized` (`401`) runs before any subfolder lookup or `301` redirect on protected bins.
- Malformed slashes (`/{hash}//`, `/{hash}/./`, `/{hash}/a//`, `/{hash}/a/./`, `/{hash}/a/../`,
  `/{hash}/../`) remain `400 Bad Request`. `PUT` and `DELETE` path rules stay unchanged.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`.
- `cmd/sandbin` baseline test count is 280; count grows, never shrinks; no test deleted or
  weakened.
- `PUT /{hash}/a/` MUST stay `400 Bad Request` with the JSON error envelope
  `"path must not contain ., .., // or a trailing slash"`.
- `DELETE /{hash}/a/` MUST stay the folder-delete endpoint.
- `openapi.json` is untouched (`/api` surface does not change).
- Atomic commits; never push, never tag.

## Review Focus

1. **Trailing-slash `GET` resolution**: `GET /{hash}/mypath/` and nested
   `GET /{hash}/a/b/c/` serve `{dir}/index.html` raw (`200`, `text/html; charset=utf-8`).
2. **Unslashed `301` canonical redirect**: `GET /{hash}/mypath` (and with `?query` and
   percent-encoded names) returns `301` to `/{hash}/mypath/` when `mypath/index.html` exists
   and no exact file `mypath` exists; exact file `mypath` still wins when both exist.
3. **GitHub Pages SPA semantics**: a folder with files (e.g. `assets/app.js`) but no
   `assets/index.html` falls through to `404` (serving root `404.html` when present, or the
   pretty `bin content not found` page otherwise) for both `GET /{hash}/assets/` and
   `GET /{hash}/assets`; a trailing slash never serves a plain file `{dir}`.
4. **Protected bin auth order**: `GET /{hash}/mypath` and `GET /{hash}/mypath/` on a
   password-protected bin without Basic Auth answer `401` (`WWW-Authenticate`) and never leak
   folder existence via `301`.
5. **Malformed slash & write-path safety**: `GET /{hash}//`, `GET /{hash}/./`, `GET /{hash}/a//`,
   `GET /{hash}/a/./`, `GET /{hash}/a/../`, `GET /{hash}/../` stay `400`; `PUT /{hash}/a/` stays
   `400`; `DELETE /{hash}/a/` unchanged.
6. **Docs match code**: `docs/usages/sandbin-api.md` accurately describes subfolder
   `index.html` and trailing-slash redirects, and `docs_test.go` stays green.

## File Structure

- `cmd/sandbin/handlers.go` — update `getFile` to accept a single valid trailing slash, add
  `serveBinNotFound` helper, serve `{dir}/index.html` on trailing slash, and `301`-redirect
  unslashed `{dir}` when `{dir}/index.html` exists (after `binAuthorized`).
- `cmd/sandbin/handlers_test.go` — adjust `TestPathTraversal` so `"a/"` stays verified on `PUT`
  while adding malformed trailing-slash cases (`"a//"`, `"./"`, `"a/./"`, `"a/../"`, `"../"`,
  `"/"`) for `GET`, plus comprehensive new tests for subfolder `index.html`, `301` redirects,
  GitHub Pages 404/SPA fallback, file-vs-folder precedence, and protected-bin `401` order.
- `docs/usages/sandbin-api.md` — document subfolder `index.html` and trailing-slash `301`
  behavior under `/{hash}/{path}` `GET` and update the status-code summary sentence.
- `docs/decisions/0036-subfolder-index-html.md` — decision record.

---

## Implementer Plan

### Implementer TODO

- [x] RED: Add new tests in `cmd/sandbin/handlers_test.go`:
  - `TestSubfolderIndexHTML`:
    - `GET /{hash}/mypath/` serves `mypath/index.html` raw (`200`, `text/html; charset=utf-8`).
    - Nested `GET /{hash}/a/b/c/` serves `a/b/c/index.html` raw (`200`, `text/html; charset=utf-8`).
    - `GET /{hash}/mypath` (no slash) answers `301 Moved Permanently` with `Location: /{hash}/mypath/`.
    - `GET /{hash}/mypath?tab=1&x=2` answers `301` with `Location: /{hash}/mypath/?tab=1&x=2`.
    - Percent-encoded folder name (e.g. `my dir/index.html`): `GET /{hash}/my%20dir?q=1` answers
      `301` with `Location: /{hash}/my%20dir/?q=1` and `GET /{hash}/my%20dir/` answers `200`.
    - Direct `GET /{hash}/mypath/index.html` still serves `200`.
  - `TestSubfolderWithoutIndexFallsThroughTo404`:
    - Bin with `assets/app.js` (no `assets/index.html`) and no `404.html`: both
      `GET /{hash}/assets/` and `GET /{hash}/assets` return `404` (`bin content not found`,
      never `301`, never directory listing).
    - Bin with `assets/app.js` and root `404.html`: both `GET /{hash}/assets/` and
      `GET /{hash}/assets` return `404` with root `404.html` bytes; `GET /{hash}/mypath/` (with
      `mypath/index.html`) still returns `200` with `mypath/index.html`.
  - `TestSubfolderFileVsFolderPrecedence`:
    - Bin with plain file `item` only: `GET /{hash}/item` serves `item` (`200`),
      `GET /{hash}/item/` returns `404` (never serves the plain file).
    - Bin with both plain file `both` and `both/index.html`: `GET /{hash}/both` serves file
      `both` (`200`), `GET /{hash}/both/` serves `both/index.html` (`200`).
  - `TestSubfolderProtectedBinRequiresAuthBeforeRedirect`:
    - Password-protected bin with `secret/index.html`: unauthenticated `GET /{hash}/secret`
      and `GET /{hash}/secret/` both return `401` with `WWW-Authenticate: Basic realm="sandbin"`
      (never `301`). With Basic Auth, `GET /{hash}/secret` returns `301` to `/{hash}/secret/`
      and `GET /{hash}/secret/` returns `200` with `secret/index.html`.
  - `TestGetMalformedTrailingSlashesStay400`:
    - Verify `GET` on `/{hash}//`, `/{hash}/./`, `/{hash}/a//`, `/{hash}/a/./`, `/{hash}/a/../`,
      `/{hash}/../` all return `400 Bad Request`.
- [x] Run `go test -count=1 -run 'TestSubfolder|TestGetMalformedTrailingSlashesStay400' ./cmd/sandbin`
  before changing `handlers.go` to confirm the new subfolder tests FAIL (RED).
- [x] GREEN: Update `cmd/sandbin/handlers.go`:
  - Update `getFile` comment and implementation:
    - When `sub != ""` and `strings.HasSuffix(sub, "/")`, trim one trailing slash; if the
      remainder is `""` or `"."`, pass raw `sub` to `cleanPath` (keeping `400`); otherwise
      validate the trimmed path with `cleanPath` and set `trailingSlash = true`.
    - Keep `GetBin` and `binAuthorized` before any file/folder lookup or redirect.
    - Extract `serveBinNotFound(w, r, hash)` for the root-`404.html`-or-pretty-404 logic.
    - When `trailingSlash` is true, look up `sub + "/index.html"`: if found, serve raw with
      `Content-Type: text/html; charset=utf-8`; otherwise call `s.serveBinNotFound(w, r, hash)`.
    - When `trailingSlash` is false and `GetFile(hash, sub)` misses, check
      `GetFile(hash, sub+"/index.html")`: if found, `http.Redirect(w, r, target, http.StatusMovedPermanently)`
      where `target` is `r.URL.EscapedPath() + "/"` plus optional `"?" + r.URL.RawQuery`;
      otherwise call `s.serveBinNotFound(w, r, hash)`.
  - Update `TestPathTraversal` in `cmd/sandbin/handlers_test.go` so `"a/"` keeps its `PUT` `400`
    assertion (plus note why `GET` treats single trailing slash as a folder lookup) while all
    other bad paths keep both `PUT` and `GET` `400` assertions.
- [x] Update `docs/usages/sandbin-api.md` (status-code summary + `/{hash}/{path}` `GET`
  subfolder `index.html` & `301` redirect paragraph).
- [x] Run full gate: `env -u SANDBIN_API_KEY make test` (`gofmt`, `go vet`, `go build`,
  `go test -count=1 ./...`, `go test -race -count=1 ./...`). Confirm `cmd/sandbin` pass count
  grew from 280 to 285.
- [x] Do NOT run `git commit` (`.git` is read-only in sandbox; coordinator commits atomically
  after review).

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git status` and `git diff` against File Structure: only `cmd/sandbin/handlers.go`,
  `cmd/sandbin/handlers_test.go`, and `docs/usages/sandbin-api.md` (plus plan/decision docs)
  changed; `openapi.json` and `cmd/sandbin-client/` untouched.
- [x] Audit `cmd/sandbin/handlers.go`:
  - `cleanPath` itself is untouched; `PUT` and `DELETE` path rules are completely unchanged.
  - `GET /{hash}//` and `GET /{hash}/./` and `GET /{hash}/a//` stay `400` (never alias bin root
    or silently normalize).
  - `binAuthorized` runs before any `GetFile` or `301` redirect on subfolder paths.
  - `301` redirect preserves query string and percent-encoding (`r.URL.EscapedPath() + "/"`),
    and only fires when exact file `sub` does NOT exist and `sub+"/index.html"` DOES exist.
  - `trailingSlash` path serves `sub+"/index.html"` raw (`text/html; charset=utf-8`), never
    serves a plain file `sub`, and falls through to `serveBinNotFound` (root `404.html` or
    pretty 404) on miss.
  - All SQL/store errors are logged and return `500` cleanly.
- [x] Audit `cmd/sandbin/handlers_test.go`:
  - `TestPathTraversal` still asserts `PUT` `400` envelope for `"a/"` and both `PUT`+`GET` `400`
    for all traversal/double-slash/dot/length cases.
  - New tests thoroughly cover all 5 Review Focus items (including query preservation,
    percent-encoding, nested paths, SPA `404.html`, exact-file precedence, protected-bin `401`,
    and malformed trailing slashes).
  - Test count grew from 280 to 285 with no skipped or weakened tests.
- [x] Audit `docs/usages/sandbin-api.md`:
  - Matches implemented behavior accurately (GitHub Pages style, `301` redirect, auth order,
    `404.html` fallback).
- [x] Independently run the full gate: `env -u SANDBIN_API_KEY make test` and verify
  `cmd/sandbin` passing test count is 285.
- [x] Report verdict: Approved or Needs work, with concrete findings if any.
