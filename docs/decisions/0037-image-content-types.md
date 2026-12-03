# Decisions: image `Content-Type` headers

Images uploaded to a bin were previously served with `text/plain; charset=utf-8` (for text-based
formats like `.svg`) or `application/octet-stream` (for binary formats containing NUL bytes like
`.png`, `.jpg`, `.gif`, `.webp`), preventing browsers from rendering them properly. Planned in
`docs/plans/0041-image-content-types.md`.

| Point | Decision | Rationale |
|---|---|---|
| Detection mechanism | Add explicit, case-insensitive extension cases to `contentType(subPath, content)` in `cmd/sandbin/handlers.go` rather than calling `mime.TypeByExtension`. | The container runs on minimal `alpine:3.22` without `/etc/mime.types`, and host OS MIME tables vary across platforms and would silently alter unrequested extensions (such as `.json`, which stays `text/plain; charset=utf-8`). Explicit cases are deterministic everywhere. |
| Mapped image types | `.svg` → `image/svg+xml`, `.png` → `image/png`, `.apng` → `image/apng`, `.jpg`/`.jpeg`/`.jfif` → `image/jpeg`, `.gif` → `image/gif`, `.webp` → `image/webp`, `.avif` → `image/avif`, `.ico` → `image/x-icon`, `.bmp` → `image/bmp`, `.tif`/`.tiff` → `image/tiff`, `.jxl` → `image/jxl`. | Covers the standard raster and vector image formats browsers display inline. `image/svg+xml` matches the existing docs logo routes in `cmd/sandbin/docs.go`. |
| Precedence over NUL check | Extension switch continues to run **before** the NUL-byte `application/octet-stream` fallback. | Real binary image files routinely contain `\x00` bytes; checking extensions first ensures binary images are served as `image/*` while unknown binary files (e.g. `blob.dat`) keep `application/octet-stream`. |
| `.svgz` excluded | Do not map `.svgz` to `image/svg+xml`. | Gzip-compressed SVG requires a `Content-Encoding: gzip` header to render in browsers; without it, serving `image/svg+xml` fails to render. Keeping it as `application/octet-stream` is truthful. |
