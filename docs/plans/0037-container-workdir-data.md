# Container WORKDIR /data — Implementation Plan

## Status

Open.

## Background

The `ip` verbs reach a running `serve` through its control socket, derived as `<db>.sock`
from `--db`, whose default is `sandbin.db` resolved against the working directory
(`cmd/sandbin/ipcmd.go`). The image's `CMD` is `serve --db /data/sandbin.db`, so the
server listens on `/data/sandbin.db.sock`. The runtime stage sets no `WORKDIR`, so
`podman exec` lands in `/`, and a bare `podman exec sandbin ip list` fails with
`no sandbin serve listening on sandbin.db.sock`.

The partner wants `podman exec sandbin ip list` to work with no flag and no variable.
Plan 0037 fixes the working directory; plan 0038 adds the env-var half
(`SANDBIN_DB`/`SANDBIN_SOCKET`). This plan must land first: 0038's Containerfile and
doc edits build on this plan's.

## Global Constraints

- Gate at every task end: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty,
  `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1
  ./...`.
- Never push; never tag. Commit per task with the house prefixes.
- No Go code changes in this plan: no test count moves, `cmd/sandbin` stays 271.
- No `deploy/` changes in this plan.
- The doc pins that must stay green include
  `TestDocsIPBlockingPageMergesBothMachineries` (title, `trusted-proxies` anchor,
  `no blocked addresses`, `the control socket`), `TestDocsPodmanPagePutsPublishedImageFirst`
  and `TestDocsServePageCarriesTheCoreSettings`.
- The `serve` CMD stays `serve --db /data/sandbin.db` — it is absolute and unaffected by
  WORKDIR.

## Review Focus

1. The `WORKDIR /data` line sits in the **runtime** stage (after the `RUN adduser …`
   line), not the build stage, and does not disturb the `USER`/`VOLUME`/`CMD` lines.
2. The rewritten "In the container" section names the new default (`/data`), shows the
  bare `podman exec sandbin ip list` example, and keeps `--db` as the route for a db
  somewhere else.
3. No host-side behavior change: nothing outside `Containerfile` +
  `docs/usages/sandbin-ip-blocking.md` moves.

## File Structure

- `Containerfile` — `WORKDIR /data` in the runtime stage.
- `docs/usages/sandbin-ip-blocking.md` — "In the container" section rewritten.
- `docs/decisions/0034-container-workdir-data.md` — decision record (committed with
  this plan).

---

### Task 1: The image's working directory is /data

**Files:**
- Modify: `Containerfile` (runtime stage, after the `RUN adduser …` line at :17)
- Modify: `docs/usages/sandbin-ip-blocking.md` ("In the container", :158-168)

**Implementer TODO:**

- [ ] Add `WORKDIR /data` to the runtime stage, directly after
  `RUN adduser -D -u 1000 sandbin && mkdir -p /data && chown sandbin:sandbin /data`.
- [ ] Rewrite "In the container": the socket rides the `sandbin-data` volume as it does
  today; the image's working directory is now `/data`, so the default `sandbin.db`
  resolves to the volume's db and no flag is needed. Examples become the bare
  `podman exec sandbin ip list` and
  `podman run --rm -v sandbin-data:/data localhost/sandbin ip list`; the old
  `--db /data/sandbin.db` and `-w /data` forms drop out (the latter is now the
  default). One line keeps `--db` as the route for a db somewhere else
  (`podman exec sandbin ip list --db /data/other.db`).
- [ ] Gate: `env -u SANDBIN_API_KEY make test` green.
- [ ] Image check (podman is available): `make container`, then
  `podman run --rm localhost/sandbin:latest sh -c pwd` prints `/data`; the CMD is
  unchanged (`podman inspect --format '{{.Config.Cmd}}'` on a started container, or
  read the Containerfile). Clean up any scratch image tag/volume created.
- [ ] Commit (one): `feat: the image's working directory is /data so exec'd ip verbs find the db`

**Reviewer TODO:**

- [ ] Read this plan and `docs/decisions/0034-container-workdir-data.md`; diff the tree
  against the task's file list — no other file moves, no Go, no `deploy/`.
- [ ] Containerfile: the line is in the runtime stage, directly after the `adduser`
  line; build stage untouched; `CMD`/`VOLUME`/`USER`/`ENTRYPOINT` byte-identical.
- [ ] Docs: "In the container" is accurate as written (names `/data`, shows the bare
  `ip list` example, keeps `--db` for custom paths); the page's pinned strings
  (`no blocked addresses`, `the control socket`, `trusted-proxies`) survived.
- [ ] Gate green: `env -u SANDBIN_API_KEY make test`; `cmd/sandbin` count still 271.
- [ ] Image check (if podman available): `make container`;
  `podman run --rm localhost/sandbin:latest sh -c pwd` == `/data`;
  `podman run --rm localhost/sandbin:latest` starts `serve` with the same
  `--db /data/sandbin.db` as before (inspect `Config.Cmd`). Clean up scratch images.
- [ ] Verdict: Approved / Needs work, with findings.
