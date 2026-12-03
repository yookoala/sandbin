# Image `Content-Type` Headers (SVG & Web Images) — Plan

## Status

Implemented, reviewed, and closed 2026-12-03. Decision record:
`docs/decisions/0037-image-content-types.md`. Fix and tests landed in commit `9fca72d`
("fix: serve images including SVG with proper Content-Type") and API usage docs in commit
`7f0e6f2` ("docs: document image Content-Type headers"). Review: approved first pass with no
findings. Full gate `env -u SANDBIN_API_KEY make test` green (`gofmt -l .` empty,
`go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`);
`cmd/sandbin` test count grew from 285 → 286 (+1 comprehensive `TestImageContentTypes`).

## Background

In `cmd/sandbin/handlers.go`, `contentType(subPath string, content []byte)` currently only maps
six extensions:

- `.html` → `text/html; charset=utf-8`
- `.md`, `.txt` → `text/plain; charset=utf-8`
- `.js`, `.mjs` → `text/javascript; charset=utf-8`
- `.css` → `text/css; charset=utf-8`

Every other file falls through to a NUL-byte check: `application/octet-stream` if `content`
contains a `\x00` byte, or `text/plain; charset=utf-8` otherwise.

Because of this:
- `.svg` files (UTF-8 XML text containing no NUL bytes) are served with
  `Content-Type: text/plain; charset=utf-8`, so browsers display raw XML source or refuse to
  render them in `<img>` tags.
- Binary web images (`.png`, `.jpg`/`.jpeg`/`.jfif`, `.gif`, `.webp`, `.avif`, `.ico`, `.bmp`,
  `.tif`/`.tiff`, `.apng`, `.jxl`) are served as `application/octet-stream` (or
  `text/plain; charset=utf-8` when small/NUL-free), preventing browsers from displaying them
  inline reliably.

Meanwhile, `cmd/sandbin/docs.go` already serves the built-in SVG logos as `image/svg+xml`.

Per decision `0037-image-content-types.md`:
- Extend `contentType`'s explicit extension switch (case-insensitive via
  `strings.ToLower(path.Ext(subPath))`, evaluated **before** the NUL-byte fallback) with
  standard web image MIME types:
  - `.svg` → `image/svg+xml`
  - `.png` → `image/png`
  - `.apng` → `image/apng`
  - `.jpg`, `.jpeg`, `.jfif` → `image/jpeg`
  - `.gif` → `image/gif`
  - `.webp` → `image/webp`
  - `.avif` → `image/avif`
  - `.ico` → `image/x-icon`
  - `.bmp` → `image/bmp`
  - `.tif`, `.tiff` → `image/tiff`
  - `.jxl` → `image/jxl`
- Do **not** depend on `mime.TypeByExtension`, because the container image (`alpine:3.22`) has
  no `/etc/mime.types` and host OS MIME tables vary across machines and would change unrequested
  extensions (such as `.json`, which `TestJavaScriptAndCSSContentTypes` pins to
  `text/plain; charset=utf-8`).
- Do **not** map `.svgz` to `image/svg+xml` (gzip-compressed SVG requires
  `Content-Encoding: gzip` to render in browsers).

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`.
- `cmd/sandbin` baseline test count is 285; count grows, never shrinks; no test deleted or
  weakened.
- Non-image unmapped extensions keep existing behavior: `data.json` and other NUL-free unknown
  extensions stay `text/plain; charset=utf-8`; `blob.dat` and other NUL-bearing unknown
  extensions stay `application/octet-stream`.
- `.md` and `.ansi` preview shell and `?raw=1` behavior stay unchanged.
- `openapi.json` and `cmd/sandbin-client/` are untouched.
- Atomic commits; never push, never tag.

## Review Focus

1. **SVG Content-Type**: `GET /{hash}/logo.svg` (and nested/uppercase `assets/ICON.SVG`) returns
   `200` with `Content-Type: image/svg+xml` and exact stored bytes.
2. **All web image formats**: `.png`, `.apng`, `.jpg`, `.jpeg`, `.jfif`, `.gif`, `.webp`,
   `.avif`, `.ico`, `.bmp`, `.tif`, `.tiff`, `.jxl` return their exact `image/*` MIME types,
   case-insensitively and in nested subfolders.
3. **NUL-byte binary images**: Real binary image payloads containing `\x00` bytes return their
   `image/*` Content-Type (the extension switch runs before the NUL-byte fallback).
4. **Unmapped boundary preserved**: `data.json` and unknown text files stay
   `text/plain; charset=utf-8`; `blob.dat` and `.svgz` (gzipped binary) stay
   `application/octet-stream`.
5. **Existing tests & comments accurate**: `TestJavaScriptAndCSSContentTypes` no longer claims
   `icon.png` should be `text/plain; charset=utf-8` and its comment accurately reflects how
   known extensions take precedence over the NUL-byte fallback.
6. **Docs match code**: `docs/usages/sandbin-api.md` accurately documents `Content-Type`
   handling for files served under `GET /{hash}/{path}`, and `docs_test.go` stays green.

## File Structure

- `cmd/sandbin/handlers.go` — add image extension cases to `contentType`.
- `cmd/sandbin/handlers_test.go` — update `TestJavaScriptAndCSSContentTypes` (replace `icon.png`
  with an unmapped text extension and fix the stale comment) and add `TestImageContentTypes`
  covering SVG, all mapped image extensions, uppercase/nested paths, NUL-containing binary
  bodies, and `.svgz`/unmapped fallbacks.
- `docs/usages/sandbin-api.md` — document served `Content-Type` mapping under `/{hash}/{path}`
  `GET`.
- `docs/decisions/0037-image-content-types.md` — decision record.

---

## Implementer Plan

### Implementer TODO

- [x] RED: Add `TestImageContentTypes` in `cmd/sandbin/handlers_test.go` covering:
  - `.svg` (realistic `<svg xmlns="http://www.w3.org/2000/svg">...</svg>` text with no NUL
    bytes) → `image/svg+xml`
  - `.png` (payload with PNG signature and `\x00` bytes) → `image/png`
  - `.apng` (payload with `\x00` bytes) → `image/apng`
  - `.jpg`, `.jpeg`, `.jfif` (payloads with JPEG SOI `\xff\xd8\xff\xe0\x00` bytes) → `image/jpeg`
  - `.gif` (payload with `GIF89a\x00` bytes) → `image/gif`
  - `.webp` (payload with `RIFF\x00\x00\x00\x00WEBP` bytes) → `image/webp`
  - `.avif` (payload with `\x00\x00\x00\x1cftypavif` bytes) → `image/avif`
  - `.ico` (payload with `\x00\x00\x01\x00` bytes) → `image/x-icon`
  - `.bmp` (payload with `BM\x00\x00` bytes) → `image/bmp`
  - `.tif`, `.tiff` (payloads with `II*\x00` bytes) → `image/tiff`
  - `.jxl` (payload with `\xff\x0a\x00` bytes) → `image/jxl`
  - Case-insensitivity and nested paths (e.g. `assets/LOGO.SVG`, `img/sub/Photo.PNG`,
    `PIC.JPEG`)
  - Body bytes returned untouched for each upload
  - Negative/fallback boundaries: `.svgz` with gzip bytes containing `\x00` →
    `application/octet-stream` (not `image/svg+xml`), unknown binary `.dat` with `\x00` →
    `application/octet-stream`, unknown text `.yaml` without `\x00` → `text/plain; charset=utf-8`.
- [x] Run `go test -count=1 -run TestImageContentTypes ./cmd/sandbin` before editing
  `handlers.go` to confirm RED.
- [x] GREEN: Update `contentType` in `cmd/sandbin/handlers.go` with the explicit image
  extension switch cases before the NUL-byte fallback.
- [x] Update `TestJavaScriptAndCSSContentTypes` in `cmd/sandbin/handlers_test.go`:
  - Replace the `icon.png` case (which previously asserted `text/plain; charset=utf-8` as an
    unmapped extension) with an unmapped text extension (e.g. `notes.log`), keeping
    `data.json` → `text/plain; charset=utf-8`.
  - Fix the comment above `TestJavaScriptAndCSSContentTypes` so it accurately states that
    unmapped extensions fall back to `application/octet-stream` when carrying a NUL byte
    (as `TestPostPutGetRoundTrip` asserts for `blob.dat`) or `text/plain; charset=utf-8`.
- [x] Update `docs/usages/sandbin-api.md` under `### GET — read a file` to describe the
  `Content-Type` behavior accurately (HTML, CSS, JS, common web images including SVG, and
  `application/octet-stream` / `text/plain` fallbacks for other files).
- [x] Run full gate: `env -u SANDBIN_API_KEY make test` (`gofmt`, `go vet`, `go build`,
  `go test -count=1 ./...`, `go test -race -count=1 ./...`). Confirm `cmd/sandbin` test count
  grew from 285 to 286+.
- [x] Do NOT run `git commit` (coordinator commits atomically after review).

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git status` and `git diff` against File Structure: only
  `cmd/sandbin/handlers.go`, `cmd/sandbin/handlers_test.go`, and `docs/usages/sandbin-api.md`
  (plus plan/decision docs) changed; `openapi.json` and `cmd/sandbin-client/` untouched.
- [x] Audit `cmd/sandbin/handlers.go`:
  - All image MIME types are standard, exact, and free of typos (`image/svg+xml`, `image/png`,
    `image/apng`, `image/jpeg`, `image/gif`, `image/webp`, `image/avif`, `image/x-icon`,
    `image/bmp`, `image/tiff`, `image/jxl`).
  - Extension lookup is case-insensitive (`strings.ToLower(path.Ext(subPath))`) and runs
    **before** the NUL-byte fallback so binary images containing `\x00` are never downgraded to
    `application/octet-stream`.
  - Does not rely on `mime.TypeByExtension` / host `/etc/mime.types`.
  - `.svgz` is not mapped to `image/svg+xml`.
  - Existing `.html`, `.md`, `.txt`, `.js`, `.mjs`, `.css`, `.ansi` preview, and fallback
    behaviors are completely intact.
- [x] Audit `cmd/sandbin/handlers_test.go`:
  - `TestImageContentTypes` tests SVG (no NUL), every mapped binary image format (with `\x00`
    bytes), uppercase extensions, nested paths, exact body round-trip, and `.svgz`/unmapped
    boundaries.
  - `TestJavaScriptAndCSSContentTypes` still pins `.js`, `.mjs`, `.css`, uppercase `.JS`,
    `data.json` → `text/plain; charset=utf-8`, and another unmapped extension, with accurate
    comments.
  - Test count grew from 285 to 286+ with no skipped or weakened tests.
- [x] Audit `docs/usages/sandbin-api.md`:
  - Accurately reflects the implemented `Content-Type` behavior; `docs_test.go` passes.
- [x] Independently run the full gate: `env -u SANDBIN_API_KEY make test` and verify
  `cmd/sandbin` passing test count is >= 286.
- [x] Report verdict: Approved or Needs work, with concrete findings if any.
