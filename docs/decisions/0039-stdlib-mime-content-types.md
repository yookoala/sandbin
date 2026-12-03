# Decisions: standard-library `mime.TypeByExtension` with sandbin overrides

Supersedes `docs/decisions/0037-image-content-types.md`. Planned in
`docs/plans/0043-stdlib-mime-content-types.md`.

Maintaining a hand-rolled MIME table in `cmd/sandbin/handlers.go` does not scale across web
content types (images, fonts, JSON, WASM, PDF, audio/video).

| Point | Decision | Rationale |
|---|---|---|
| Primary lookup | Delegate extension-to-MIME mapping to Go's standard library `mime.TypeByExtension` (after sandbin's overrides). | Zero external dependencies and clean BSD-3-Clause licensing. Go 1.26's built-in table (curated from Chrome, Firefox, and IANA) already covers ~65 common web types (`.html`, `.css`, `.js`, `.mjs`, `.json`, `.svg`, `.png`, `.apng`, `.jpg`/`.jpeg`/`.jfif`, `.gif`, `.webp`, `.avif`, `.ico`, `.bmp`, `.tif`/`.tiff`, `.wasm`, `.pdf`, audio/video) even when no OS MIME files exist, and automatically augments with system MIME databases when present. |
| Why not `minio/pkg/v3/mimedb` | Rejected. | Inspected `github.com/minio/pkg/v3@v3.11.0/mimedb`: although its data derives from MIT-licensed `mime-db`, the Go wrapper files (`db.go`, `resolve-db.go`) are licensed under GNU AGPLv3, which is incompatible with sandbin's MIT license. |
| Sandbin special overrides | Keep explicit handling for `.md` (`text/plain; charset=utf-8` on `?raw=1`) and `.ansi` (skip `mime.TypeByExtension`, use the NUL-byte fallback on `?raw=1`). | On normal `GET`, `.md` and `.ansi` render in sandbin's HTML preview shell; on `?raw=1`/`?raw=true`, explicit overrides ensure raw markdown always downloads as `text/plain; charset=utf-8` (never hijacked by OS `text/markdown`) and raw ANSI keeps its NUL-byte `application/octet-stream` / `text/plain` contract. |
| Container MIME database | Install `mailcap` (`apk add --no-cache mailcap`) in `Containerfile`'s `alpine:3.22` runtime stage. | Provides `/etc/mime.types` inside the minimal container image so `mime.TypeByExtension` also resolves web fonts (`.woff`, `.woff2`, `.ttf`, `.otf`) and newer types (e.g. `.jxl`) at negligible image cost. |
| Unknown-extension fallback | Keep the existing NUL-byte check (`application/octet-stream` if `\x00` is present, else `text/plain; charset=utf-8`) whenever `ext == ""` or `mime.TypeByExtension` returns `""`. | Preserves sandbin's safe fallback for extensionless files and arbitrary binary/text blobs. |
