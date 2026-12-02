# `ip` verbs env defaults — Implementation Plan

## Status

Implemented and closed 2026-12-02. Two tasks on top of the plan/decision commit
`fbcb84b` (which itself sat on 0037's `ec93c4c`): Task 1 `016dce9` ("feat: the ip
verbs read SANDBIN_DB and SANDBIN_SOCKET"), Task 2 `ad101e8` ("feat: the image sets
SANDBIN_DB and the docs name the ip verbs' variables"), plus fix wave `400fad3`
("test: the ip env tests skip on an ambient variable that would steer them").
Review: both tasks approved first pass; one low finding (F1, Task 1) — three of
the four new tests were ambient-env-fragile, red-never-false-green: a developer
shell exporting `SANDBIN_DB`/`SANDBIN_SOCKET` would fail
`TestIPNoEnvFallsBackToCwdDefault` (both variables) and
`TestIPDbEnvNamesTheDb`/`TestIPDbFlagBeatsDbEnv` (the socket variable). The fix
wave landed `os.LookupEnv`/`t.Skip` guards on exactly those three (verified:
poisoned-env runs skip, `TestIPSocketEnvNamesTheSocket` keeps passing because the
socket comes from its own `t.Setenv` and the ambient db is irrelevant to it).
Final gate `env -u SANDBIN_API_KEY make test` green (gofmt empty, `go vet`,
`go build`, `go test -count=1 ./...`, `go test -race -count=1 ./...`);
`cmd/sandbin` 276 → 280, the +4 exactly the new tests. Image check:
`localhost/sandbin:latest` rebuilt from `ad101e8`; one image session on a
scratch volume (chowned 1000:1000 — the container runs as uid 1000) ran
`ip list` from `/data`, from `/`, and with explicit `--db` — all three
`no blocked addresses`, the middle one proving the `SANDBIN_DB` env path, and a
poisoned-env fourth run (`-e SANDBIN_DB=/data/other.db` plus
`--db /data/sandbin.db`) proving the flag beats the variable in the actual
image.

## Background

The `ip` verbs locate the control socket from `--db`/`--socket` alone, with the
built-in defaults (`sandbin.db` in the working directory) as the only fallback —
`cmd/sandbin/ipcmd.go:26-28`. `serve` already reads its settings from environment
variables through urfave's `EnvVars` (`cmd/sandbin/main.go:85-95`), and the container
sets its settings that way; the management verbs are the one half without that route.
The partner wants `podman exec sandbin ip list` to work with no flag and no variable,
and to be able to steer the verbs per deployment without editing any command line.

## Global Constraints

- Gate at every task end: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty,
  `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1
  ./...`.
- Never push; never tag. Commit per task with the house prefixes.
- `cmd/sandbin` test count grows, never shrinks: 276 at start (the 271 in this plan's
  first draft is stale — five tests landed after the plan was written); no test
  deleted or renamed.
- Variable names exactly `SANDBIN_DB` and `SANDBIN_SOCKET`, spelled the same in code,
  image, docs and env example.
- Precedence everywhere: explicit flag, then the variable, then the built-in default
  (urfave/cli v2 `EnvVars` semantics on a `StringFlag` with a `Value`).
- `serve` is untouched: `cmd/sandbin/main.go` reads no `SANDBIN_DB` after this plan.
- The `SANDBIN_SOCKET` name is the one `serve`'s own `--socket` already reads
  (`main.go:89`) — one variable names the same socket on both sides.

## Review Focus

1. **Precedence pinned** (Task 1): an explicit `--db` beats a live `SANDBIN_DB`; the
  variable beats the `sandbin.db` default.
2. **No-env behavior unchanged** (Task 1): with no variable set, a bare run asks for
  `sandbin.db.sock` in the working directory, as today.
3. **Shared name honesty** (Task 1): `SANDBIN_SOCKET` matches `main.go`'s spelling
  byte-for-byte.
4. **Docs and image match the code** (Task 2): the variables and their precedence are
  named on the page that owns the `ip` family; the image's `ENV` value is
  `/data/sandbin.db` in the runtime stage.

## File Structure

- `cmd/sandbin/ipcmd.go` — `EnvVars` on `--db` and `--socket`; Usage text and the
  family `Description` name the variables.
- `cmd/sandbin/ipcmd_test.go` — the new precedence/fallback tests.
- `Containerfile` — `ENV SANDBIN_DB=/data/sandbin.db` in the runtime stage (after
  0037's `WORKDIR /data`).
- `deploy/sandbin.env.example` — commented `SANDBIN_DB` line.
- `docs/usages/sandbin-ip-blocking.md` — "The `ip` commands" section names the
  variables; "In the container" names both `WORKDIR` and the `ENV`.
- `docs/decisions/0035-ip-verb-env-defaults.md` — decision record (committed with
  this plan).

---

### Task 1: The verbs read `SANDBIN_DB` and `SANDBIN_SOCKET`

**Files:**
- Modify: `cmd/sandbin/ipcmd.go` (the `verb()` flag block at :24-36, the family
  `Description` at :41)
- Test: `cmd/sandbin/ipcmd_test.go`

**Implementer TODO:**

- [ ] RED first — add to `ipcmd_test.go` (reuse `newIPControlServer`; `t.Setenv`
  restores automatically):
  - `TestIPDbEnvNamesTheDb`: seed a row; `t.Setenv("SANDBIN_DB", dbPath)`; run
    `runIP(["list"])` with no `--db` → succeeds and prints the row.
  - `TestIPSocketEnvNamesTheSocket`: seed a row; `t.Setenv("SANDBIN_SOCKET",
    dbPath+".sock")`; run `runIP(["list"])` bare → succeeds.
  - `TestIPDbFlagBeatsDbEnv`: `t.Setenv("SANDBIN_DB", <fresh temp dir path, no
    server there>)`; `runIP(["list", "--db", dbPath])` → succeeds.
  - `TestIPNoEnvFallsBackToCwdDefault`: `t.Chdir(t.TempDir())` (no env, no
    `--db`); `runIP(["list"])` → the `no sandbin serve listening on sandbin.db.sock`
    refusal.
- [ ] Run to verify the three env tests FAIL and the fallback test passes.
- [ ] GREEN: `EnvVars: []string{"SANDBIN_DB"}` on the `--db` StringFlag,
  `EnvVars: []string{"SANDBIN_SOCKET"}` on the `--socket` StringFlag; the two Usage
  strings name the variables and the fallback order; the family `Description`
  (`ipCommand`, `ipcmd.go:41`) states the same precedence in one sentence.
- [ ] Gate: `env -u SANDBIN_API_KEY make test` green; `cmd/sandbin` count 280.
- [ ] Commit (one): `feat: the ip verbs read SANDBIN_DB and SANDBIN_SOCKET`

### Task 2: The image and the docs name the variables

**Files:**
- Modify: `Containerfile` (runtime stage, after 0037's `WORKDIR /data`)
- Modify: `deploy/sandbin.env.example`
- Modify: `docs/usages/sandbin-ip-blocking.md`

**Implementer TODO:**

- [ ] `ENV SANDBIN_DB=/data/sandbin.db` in the runtime stage, directly after
  `WORKDIR /data`.
- [ ] `deploy/sandbin.env.example`: one commented line, `# SANDBIN_DB=/data/sandbin.db`,
  with a short comment that the image sets the value and an override steers the `ip`
  verbs to a db elsewhere.
- [ ] Docs, "The `ip` commands" section: each verb takes `--db` (flag, then
  `$SANDBIN_DB`, then `sandbin.db`) and `--socket` (flag, then `$SANDBIN_SOCKET`,
  then the `--db` path plus `.sock`).
- [ ] Docs, "In the container" section: the image's working directory is `/data` and
  it sets `SANDBIN_DB=/data/sandbin.db`, so a bare `podman exec sandbin ip list`
  reaches the default db from any working directory; `--db`/`--socket` beat the
  variable.
- [ ] Gate: `env -u SANDBIN_API_KEY make test` green.
- [ ] Image check (podman is available): `make container`, then a live end-to-end
  on a scratch volume. `podman exec` is broken host-wide on this machine (conmon
  protocol error, reproduced with a plain `podman exec … pwd`), so run the whole
  check inside one image session:
  `podman run --rm -v <scratch>:/data -e SANDBIN_API_KEY=test --entrypoint=/bin/sh localhost/sandbin:latest -c '(/usr/local/bin/sandbin serve --db /data/sandbin.db &); sleep 2; cd /data && /usr/local/bin/sandbin ip list && cd / && /usr/local/bin/sandbin ip list && /usr/local/bin/sandbin ip list --db /data/sandbin.db'`
  — all three `ip list` runs print `no blocked addresses`; the middle one runs
  from `/`, which is the `SANDBIN_DB` env-var path working, since the working
  directory no longer supplies the db name. On a host where `podman exec` works,
  the equivalent is a detached serve container plus bare `ip list`, `ip list`
  with `-w /` and `ip list --db /data/sandbin.db` via `podman exec`. Clean up
  the volume.
- [ ] Commit (one): `feat: the image sets SANDBIN_DB and the docs name the ip verbs' variables`

**Reviewer TODO (both tasks):**

- [ ] Per-task scope check against the file lists; `cmd/sandbin/main.go` and
  `internal/` untouched; `grep -rn SANDBIN_DB` and `grep -rn SANDBIN_SOCKET` across
  `cmd/`, `Containerfile`, `deploy/`, `docs/` show one spelling and no surprises
  (`serve` reads no `SANDBIN_DB`).
- [ ] The four new tests exist, cover Review Focus 1 and 2 exactly, and use
  `t.Setenv`/`t.Chdir` (auto-restored, no leaked env).
- [ ] `ipCommand`'s `Description` and both Usage strings match the code's precedence.
- [ ] Containerfile: `ENV` in the runtime stage after `WORKDIR /data`; `CMD`
  unchanged.
- [ ] Docs: variable names, precedence order and the `ENV` value match the code on
  every page; the pinned page strings survive.
- [ ] Gate green: `env -u SANDBIN_API_KEY make test`; `cmd/sandbin` count 280.
- [ ] Live image check if podman available (Task 2's recipe, reviewer's own run —
  the in-image single-session form, since `podman exec` is broken host-wide on
  this machine).
- [ ] Verdict per task: Approved / Needs work, with findings.
