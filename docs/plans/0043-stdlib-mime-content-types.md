# Standard-Library `mime.TypeByExtension` with Sandbin Overrides — Plan

## Status

Implemented, reviewed, and closed 2026-12-03. Decision record:
`docs/decisions/0039-stdlib-mime-content-types.md` (supersedes
`docs/decisions/0037-image-content-types.md`). Refactor and tests landed in commit `2f3fbc1`
("refactor: resolve Content-Type via stdlib mime.TypeByExtension"), `Containerfile` `mailcap`
addition in commit `01f42dc` ("chore(container): install mailcap for system mime.types"), and
API usage docs in commit `f1d8275` ("docs: document stdlib MIME lookup and overrides"). Review:
first pass caught an Alpine+`mailcap` `.apng` spelling difference (`image/vnd.mozilla.apng` vs
`image/apng`) in `TestImageContentTypes`; fixed and approved on second pass with no remaining
findings. Full gate `env -u SANDBIN_API_KEY make test` green (`gofmt -l .` empty,
`go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`);
`cmd/sandbin` test count grew from 287 → 288 (+1 `TestContentTypeOverridesAndWebTypes`).

## Background

Plan `0041` (`docs/plans/0041-image-content-types.md`) added a hand-maintained switch of 14
image extensions to `contentType` in `cmd/sandbin/handlers.go`. Maintaining our own extension
table for web content types does not scale as new formats appear (fonts, JSON, WASM, audio,
video, PDF, etc.).

Go 1.26's standard library `mime.TypeByExtension` already ships a curated built-in table
(derived from the intersection of Chrome, Firefox, and IANA) covering ~65 common web types
(`.html`, `.css`, `.js`, `.mjs`, `.json`, `.svg`, `.png`, `.apng`, `.jpg`/`.jpeg`/`.jfif`,
`.gif`, `.webp`, `.avif`, `.ico`, `.bmp`, `.tif`/`.tiff`, `.wasm`, `.pdf`, audio/video, etc.)
with zero external dependencies, and augments it with the host OS MIME database
(`/usr/share/mime/globs2`, `/etc/mime.types`) when available.

Per decision `0039-stdlib-mime-content-types.md`:
- Replace the hand-maintained extension switch in `contentType(subPath, content)` with Go
  stdlib `mime.TypeByExtension(ext)` after handling sandbin's explicit special overrides:
  - `.md` → `"text/plain; charset=utf-8"` (keeps raw markdown downloads via `?raw=1` as
    `text/plain; charset=utf-8` regardless of OS MIME tables that map `.md` to `text/markdown`).
  - `.ansi` → bypasses `mime.TypeByExtension` and falls through to the NUL-byte fallback
    (`application/octet-stream` if binary, `text/plain; charset=utf-8` otherwise).
  - Everything else with a non-empty extension: call `mime.TypeByExtension(ext)` (using
    lowercased `path.Ext(subPath)`); if non-empty, return it.
  - Fallback when extension is empty or unknown: `"application/octet-stream"` if `content`
    contains a NUL (`\x00`) byte, else `"text/plain; charset=utf-8"`.
- Add `apk add --no-cache mailcap` to the runtime stage of `Containerfile` so container images
  include `/etc/mime.types` (web fonts such as `.woff`/`.woff2`/`.ttf`/`.otf`, `.jxl`, etc.).
- Note on `github.com/minio/pkg/v3/mimedb`: evaluated and rejected because its Go wrapper files
  are licensed under GNU AGPLv3, which is incompatible with sandbin's MIT license.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`.
- `cmd/sandbin` baseline test count is 287; count grows, never shrinks; no test deleted or
  weakened.
- Zero new Go module dependencies (`go.mod` and `go.sum` stay untouched).
- `.md` and `.ansi` preview shell and `?raw=1` / `?raw=true` behavior stay completely intact
  (raw `.md` always `text/plain; charset=utf-8`; raw `.ansi` always `text/plain; charset=utf-8`
  or `application/octet-stream` when containing `\x00`).
- Tests must be portable across OS MIME configurations (Linux with `globs2`, Alpine with
  `mailcap`, macOS, and minimal environments with only Go's built-in table): do not assert
  OS-dependent types for extensions outside Go's built-in table (such as `.log`, `.yaml`,
  `.svgz`, or `.jxl`), and allow either `image/vnd.microsoft.icon` or `image/x-icon` for
  `.ico`.
- `openapi.json` and `cmd/sandbin-client/` are untouched.
- Atomic commits; never push, never tag.

## Review Focus

1. **Zero hand-maintained MIME table**: `contentType` in `cmd/sandbin/handlers.go` only
   contains sandbin's `.md` and `.ansi` overrides, `mime.TypeByExtension(ext)`, and the
   NUL-byte fallback.
2. **Override accuracy**: `.md?raw=1` returns `text/plain; charset=utf-8` (never overridden by
   OS `text/markdown`), and `.ansi?raw=1` returns `text/plain; charset=utf-8` for text and
   `application/octet-stream` when carrying a NUL byte.
3. **Standard web & image types**: SVG (`image/svg+xml`), raster images (`.png`, `.apng`,
   `.jpg`, `.jpeg`, `.jfif`, `.gif`, `.webp`, `.avif`, `.ico`, `.bmp`, `.tif`, `.tiff`), and
   common web types (`.html`, `.css`, `.js`, `.mjs`, `.json`, `.wasm`, `.pdf`, `.txt`) return
   their proper `Content-Type`, including with binary `\x00` bytes and uppercase/nested paths.
4. **Portable test suite**: No test relies on host-specific `/usr/share/mime/globs2` or
   `/etc/mime.types` quirks; unknown-extension tests use genuinely unmapped extensions (e.g.
   `.sandbinunknown`) and extensionless paths (e.g. `README`).
5. **Containerfile**: Runtime `alpine:3.22` stage installs `mailcap` (`apk add --no-cache mailcap`)
   cleanly before creating the `sandbin` user.
6. **Docs & module cleanliness**: `docs/usages/sandbin-api.md` matches the implementation,
   `docs_test.go` passes, and `go.mod`/`go.sum` are untouched.

## File Structure

- `cmd/sandbin/handlers.go` — import `"mime"` and replace the manual switch in `contentType`
  with `.md`/`.ansi` overrides + `mime.TypeByExtension` + NUL-byte fallback.
- `cmd/sandbin/handlers_test.go` — update `TestJavaScriptAndCSSContentTypes` and
  `TestImageContentTypes` for stdlib `mime.TypeByExtension` portability, and add
  `TestContentTypeOverridesAndWebTypes`.
- `Containerfile` — add `apk add --no-cache mailcap` in the runtime stage.
- `docs/usages/sandbin-api.md` — update `### GET — read a file` to describe stdlib
  `mime.TypeByExtension` resolution with `.md`/`.ansi` overrides and NUL-byte fallback.
- `docs/decisions/0039-stdlib-mime-content-types.md` — decision record.

---

## Implementer Plan

### Implementer TODO

- [x] RED: Add `TestContentTypeOverridesAndWebTypes` in `cmd/sandbin/handlers_test.go` testing:
  - Common web types now resolved via stdlib `mime.TypeByExtension`: `data.json` →
    `application/json`, `module.wasm` → `application/wasm`, `doc.pdf` (with `\x00`) →
    `application/pdf`.
  - Extensionless files: `README` (text, no `\x00`) → `text/plain; charset=utf-8`; `BIN`
    (with `\x00`) → `application/octet-stream`.
  - Truly unmapped extensions: `notes.sandbinunknown` (no `\x00`) → `text/plain; charset=utf-8`;
    `raw.sandbinunknown` (with `\x00`) → `application/octet-stream`.
  - Sandbin overrides: `notes.md?raw=1` → `text/plain; charset=utf-8`; `text.ansi?raw=1` →
    `text/plain; charset=utf-8`; `bin.ansi?raw=1` (with `\x00`) → `application/octet-stream`.
- [x] Run `go test -count=1 -run TestContentTypeOverridesAndWebTypes ./cmd/sandbin` before
  editing `handlers.go` to confirm RED (`data.json`, `module.wasm`, `doc.pdf` fail against the
  old manual switch).
- [x] GREEN: Update `cmd/sandbin/handlers.go`:
  - Add `"mime"` to imports.
  - Refactor `contentType(subPath string, content []byte) string` to handle `.md` and `.ansi`
    overrides, delegate other non-empty extensions to `mime.TypeByExtension(ext)`, and fall
    back to `application/octet-stream` (on NUL byte) or `text/plain; charset=utf-8`.
- [x] Update `TestJavaScriptAndCSSContentTypes` and `TestImageContentTypes` in
  `cmd/sandbin/handlers_test.go` for stdlib `mime.TypeByExtension` and cross-OS portability:
  - In `TestJavaScriptAndCSSContentTypes`: update `data.json` expectation to
    `"application/json"`, replace `notes.log` (which Linux `globs2` maps to `text/x-log`) with
    an unmapped extension such as `notes.sandbinunknown`, and update its doc comment.
  - In `TestImageContentTypes`: keep SVG, PNG, APNG, JPG/JPEG/JFIF, GIF, WebP, AVIF, BMP,
    TIF/TIFF, ICO (accepting `image/vnd.microsoft.icon` or `image/x-icon`), uppercase & nested
    paths, body byte round-trip, and portable fallback cases (`blob.dat` with `\x00` →
    `application/octet-stream`, `notes.sandbinunknown` without `\x00` →
    `text/plain; charset=utf-8`); drop OS-dependent assertions (`.jxl`, `.svgz`, `.yaml`) that
    vary between `globs2`, `mailcap`, and Go's built-in table.
- [x] Update `Containerfile`: install `mailcap` in the runtime `alpine:3.22` stage
  (`RUN apk add --no-cache mailcap && adduser -D -u 1000 sandbin && mkdir -p /data && chown sandbin:sandbin /data`).
- [x] Update `docs/usages/sandbin-api.md` under `### GET — read a file` to describe
  `mime.TypeByExtension` resolution, `.md`/`.ansi` overrides, and the NUL-byte fallback
  accurately without enumerating a manual list.
- [x] Run full gate: `env -u SANDBIN_API_KEY make test` (`gofmt`, `go vet`, `go build`,
  `go test -count=1 ./...`, `go test -race -count=1 ./...`). Confirm `cmd/sandbin` test count
  grew from 287 to 288 and `go.mod`/`go.sum` are untouched.
- [x] Check off the Implementer TODO items in this plan. Do NOT run `git commit` (coordinator
  commits atomically after review).

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git status` and `git diff` against File Structure: only
  `cmd/sandbin/handlers.go`, `cmd/sandbin/handlers_test.go`, `Containerfile`, and
  `docs/usages/sandbin-api.md` (plus plan/decision docs) changed; `go.mod`, `go.sum`,
  `openapi.json`, and `cmd/sandbin-client/` are untouched.
- [x] Audit `cmd/sandbin/handlers.go`:
  - No hand-maintained list of web/image extensions remains in `contentType`.
  - `.md` explicitly returns `"text/plain; charset=utf-8"` (shielded from OS `text/markdown`).
  - `.ansi` explicitly skips `mime.TypeByExtension` and uses the NUL-byte fallback.
  - Non-empty extensions call `mime.TypeByExtension(ext)` before the NUL-byte check so binary
    files with known extensions (PNG, JPEG, PDF, WASM, etc.) get their proper MIME type.
  - Empty or unknown extensions fall back to `application/octet-stream` (if `\x00` present) or
    `text/plain; charset=utf-8`.
- [x] Audit `cmd/sandbin/handlers_test.go`:
  - `TestContentTypeOverridesAndWebTypes`, `TestJavaScriptAndCSSContentTypes`, and
    `TestImageContentTypes` are thorough and portable across OS MIME tables (no assertions that
    depend on host `/usr/share/mime/globs2` vs minimal Alpine/macOS).
  - Test count grew from 287 to 288 with no skipped or weakened tests.
- [x] Audit `Containerfile`:
  - `apk add --no-cache mailcap` runs cleanly in the `alpine:3.22` runtime stage with no
    leftover apk cache and keeps non-root `USER 1000:1000`.
- [x] Audit `docs/usages/sandbin-api.md`:
  - Accurately describes stdlib MIME lookup, `.md`/`.ansi` special overrides, and fallbacks;
    `docs_test.go` passes.
- [x] Independently run the full gate: `env -u SANDBIN_API_KEY make test` and verify
  `cmd/sandbin` passing test count is 288.
- [x] Check off the Reviewer TODO items if approved and report verdict: Approved or Needs work,
  with concrete findings if any.
