# Plan 0050: Rename `docs/usages/` files to `server*` and `client*`

## Goal

Rename all usage documentation files in `docs/usages/` to match the new binary names (`sandbin-server` -> `server*`, `sandbin` client -> `client*`):

- Server docs (`sandbin*` -> `server*`):
  - `docs/usages/sandbin.md` -> `docs/usages/server.md`
  - `docs/usages/sandbin-serve.md` -> `docs/usages/server-serve.md`
  - `docs/usages/sandbin-podman.md` -> `docs/usages/server-podman.md`
  - `docs/usages/sandbin-api.md` -> `docs/usages/server-api.md`
  - `docs/usages/sandbin-ip-blocking.md` -> `docs/usages/server-ip-blocking.md`
- Client docs (`sandbin-client*` -> `client*`):
  - `docs/usages/sandbin-client.md` -> `docs/usages/client.md`
  - `docs/usages/sandbin-client-init.md` -> `docs/usages/client-init.md`
  - `docs/usages/sandbin-client-upload.md` -> `docs/usages/client-upload.md`
  - `docs/usages/sandbin-client-skill.md` -> `docs/usages/client-skill.md`

Update all internal links, hosted `/docs/` route tables, tests, and active repository references (`README.md`, `AGENTS.md`, `Containerfile`) accordingly. Historical `docs/plans/` and `docs/decisions/` files remain untouched.

---

## Implementer Plan & TODO List

- [x] Rename the 9 files in `docs/usages/` using `git mv` (5 `server*.md`, 4 `client*.md`).
- [x] Update all relative `.md` links inside `docs/usages/*.md` to point to the new `server*.md` and `client*.md` filenames.
- [x] Update `cmd/sandbin-server/docs.go` (`docSets` `summary` and `pages` slices, plus comments naming `sandbin.html`).
- [x] Update `cmd/sandbin-server/docs_test.go` (`wantDocPages`, `wantTitles`, route assertions, and negative/test strings where appropriate).
- [x] Update active repository references in `README.md`, `AGENTS.md`, and `Containerfile`.
- [x] Run `go test ./...` to verify all tests pass, including `docs_test.go` link/crawl/hub checks.

---

## Reviewer Plan & TODO List

- [x] Verify all 9 files in `docs/usages/` are renamed to `server*.md` and `client*.md` with no leftover `sandbin*.md` files in `docs/usages/`.
- [x] Grep active files (excluding `docs/plans/` and `docs/decisions/`) for any remaining stale references to `sandbin.md`, `sandbin-serve`, `sandbin-podman`, `sandbin-api`, `sandbin-ip-blocking`, `sandbin-client.md`, `sandbin-client-init`, `sandbin-client-upload`, `sandbin-client-skill`, or their `.html` counterparts.
- [x] Inspect `cmd/sandbin-server/docs.go` and `cmd/sandbin-server/docs_test.go` diffs to confirm `docSets` and all tests match the new filenames without skipped or weakened assertions.
- [x] Run `go test ./...` independently and confirm exit code 0 with all tests passing.
