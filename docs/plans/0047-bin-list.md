# Plan 0047 — Add `sandbin bin list` subcommand

## Status

Implemented (2026-12-04).

## Background

Plan 0045 introduced the `sandbin bins` and `sandbin bin` noun-verb CLI structure, but `sandbin bin` only implemented `upload`, `info`, and `delete`. Users need `sandbin bin list` to list all uploaded file entries in a bin (mirroring `sandbin bins list` for bins).

## Design

- **Command:** `sandbin bin list [--bin=hash] [COMMON OPTARGS]`
- **Resolution:** Resolves target bin from `--bin` or inherited `.sandbin.yaml` (`resolveExistingBin`), rejects unexpected positional arguments, warns on stderr if the local `.sandbin.yaml` marks the bin as `protected: true` and `SANDBIN_BIN_PASSWORD` is unset (when not `--json`).
- **API:** Calls `cl.inspectBin(bin)` (`GET /api/bins/{bin}`), which returns `binInfo` containing `Files []fileInfo` sorted by path (and uses `SANDBIN_BIN_PASSWORD` Basic Auth when set).
- **Output:**
  - `--json`: prints `clientReport{Status: "ok", Bin: bin, URL: cl.binURL(bin), Actions: cl.actions}` on stdout.
  - Text: prints `(no files)` if empty; otherwise prints each file's `Path`, `Size`, `UpdatedAt` (if non-empty), and `cl.fileURL(bin, f.Path)` with `--color` styling.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` (`gofmt -l .` empty, `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`) and `make build`.
- Atomic commits; never push, never tag.
- Implementer and Reviewer are spawned as separate subagents with their own TODO lists.

---

## Implementer Plan & TODO List

- [x] **1. Implement `sandbin bin list` in `cmd/sandbin/main.go`:**
  - Update `binCommand` `Usage` string to include `list`.
  - Add `binListCommand(stdout, stderr, hook)` to `binCommand.Subcommands`.
  - Implement `runBinList(c, stdout, stderr)` with `--bin`, setting flags, common flags (`--json`, `--color`, `--help`), argument validation (no positional args), protected-bin password warning, `cl.inspectBin(bin)`, JSON output, and human-readable output (including `(no files)` empty state).
- [x] **2. Add tests in `cmd/sandbin/main_test.go`:**
  - Test `sandbin bin list` with uploaded files (verifies path, size, URL in stdout).
  - Test `sandbin bin list --json` (verifies `status: "ok"`, `bin`, `url`, and `actions` containing the bin inspection response).
  - Test `sandbin bin list` on an empty bin (prints `(no files)`).
  - Test `sandbin bin list` rejecting extra positional arguments and missing bin configuration.
- [x] **3. Update documentation & skill files:**
  - `docs/usages/sandbin-client.md`: include `list` in the `bin` subcommand summary.
  - `docs/usages/sandbin-client-upload.md`: include `list` in the `bin` subcommand summary and add a `### List files` section for `sandbin bin list`.
  - `cmd/sandbin-server/docs_test.go`: add `"sandbin bin list"` check to `TestDocsClientUploadPageGroupsByVerb`.
  - `skills/sandbin-preview/SKILL.md`: document `"$SKILL/sandbin" bin list [--bin=<hash>]`.
- [x] **4. Run gates:**
  - Run `env -u SANDBIN_API_KEY make test` and `make build` and verify everything passes cleanly.

---

## Reviewer Plan & TODO List

- [x] **R1. Review `cmd/sandbin/main.go`:**
  - Verify `binListCommand` flags (`--bin`, `--url`, `--api-key`, `--json`, `--color`, `--help`) and `OnUsageError` hook match sibling commands (`binsInfoCommand`, `binInfoCommand`).
  - Verify `runBinList` handles `finishOutcome`, `newStyler`, extra-arg rejection, `resolveExistingBin`, protected-bin warning, `inspectBin`, `--json` output, and empty-bin `(no files)` output.
- [x] **R2. Review `cmd/sandbin/main_test.go`:**
  - Verify tests cover happy path, `--json`, empty bin, extra-args error, and missing bin error.
- [x] **R3. Review docs and skill updates:**
  - Verify `docs/usages/sandbin-client.md`, `docs/usages/sandbin-client-upload.md`, `cmd/sandbin-server/docs_test.go`, and `skills/sandbin-preview/SKILL.md` accurately describe `sandbin bin list`.
- [x] **R4. Independent Verification:**
  - Run `env -u SANDBIN_API_KEY make test` and `make build` directly and confirm all checks pass.
