# Client Rewrite and Binary Rename (`sandbin` / `sandbin-server`) — Plan

## Status

Proposed (2026-12-04).

## Background

The repository currently builds two binaries (`Makefile`):
- `cmd/sandbin` → `dist/sandbin` (the HTTP server + `serve` and `ip` subcommands)
- `cmd/sandbin-client` → `dist/sandbin-client` (the CLI client with flat verbs `upload`, `delete`, `describe`, `list`, `init`)

This plan covers:
1. **Renaming the binaries and packages:**
   - Original `cmd/sandbin` (`sandbin`) → `cmd/sandbin-server` (`sandbin-server`).
   - Original `cmd/sandbin-client` (`sandbin-client`) → `cmd/sandbin` (`sandbin`).
2. **Rewriting the `sandbin` client CLI** around noun-verb subcommands, `.sandbin.yaml` folder inheritance, common optargs (`--json`, `--color`, `--help`), and `ping`:
   - Folder inheritance for `.sandbin.yaml` (walking parent directories until `root: true` or filesystem root).
   - Common optargs: `--json`, `--color=[always|auto|no]` (`yes` aliased to `always`), `--help`.
   - `sandbin bins` (`create`, `list`, `info`, `edit`, `delete`) using `--title` / `--desc`.
   - `sandbin bin` (`upload` single-file with `--rename` & `--archive` single-folder with `--path`/`--exclude`, `info`, `delete` with multiple paths & `-r`/`--recursive`).
   - `sandbin init`, `sandbin ping`, `sandbin help, h`.
3. **Small server updates for `bin info` and `bins edit`:**
   - Currently `GET /api/bins/{hash}` returns `path`, `size`, `updated_at` (no `content_type`), and `binRoutes` rejects `HEAD` with `405`. Add `HEAD /{bin}/{sub}` support in `cmd/sandbin-server/handlers.go` using the server's existing `contentType(subPath, content)` sniff mechanics so `sandbin bin info` can derive MIME/content type without downloading the full body.
   - Update `PATCH /api/bins/{hash}` (`apiPatchBin`) and `DELETE /api/bins/{hash}` (`apiDeleteBin`) so they are gated by `X-API-Key` without requiring the existing bin password via Basic Auth.
4. **Updating all documentation, embedded docs, landing/frontpage, and agent skill files** (`README.md`, `docs/usages/*`, `cmd/sandbin-server/docs.go`, `skills/sandbin-preview/SKILL.md`, `skills/sandbin-preview/install.sh`, `internal/frontpage/*`, `Containerfile`, `Makefile`, `AGENTS.md`).

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` (`gofmt -l .` empty, `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`) and `make build` (`dist/sandbin-server` and `dist/sandbin`).
- Keep `sandbin-server` HTTP API backwards-compatible with existing endpoints (`/api`, `/api/health`, `/api/key`, `/api/bins`, `/api/bins/{hash}`, `/{bin}/{path}`).
- Atomic commits; never push, never tag.
- Implementer and Reviewer are spawned as separate subagents with their own TODO lists.

---

## Implementer Plan & TODO List

### Phase 1: Binary & Package Rename (`sandbin` → `sandbin-server`, `sandbin-client` → `sandbin`)
- [x] **1.1** Move `cmd/sandbin/` to `cmd/sandbin-server/` (via `git mv`), update `newServerApp` (`Name: "sandbin-server"`), comments, `cmd/sandbin-server/apispec.yaml` (package regexes & `openapi` exclusion), `cmd/sandbin-server/openapi.json` (if regenerated/paths updated), and `cmd/sandbin-server/*_test.go`.
- [x] **1.2** Move `cmd/sandbin-client/` to `cmd/sandbin/` (via `git mv`), update `newClientApp` (`Name: "sandbin"`), error prefixes (`sandbin:` instead of `sandbin-client:`), and test references.
- [x] **1.3** Update `Makefile` (`build` targets `dist/sandbin-server` from `./cmd/sandbin-server` and `dist/sandbin` from `./cmd/sandbin`; `openapi` target `-dir cmd/sandbin-server -c cmd/sandbin-server/apispec.yaml -exclude-package sandbin`).
- [x] **1.4** Update `Containerfile` (build `./cmd/sandbin-server` to `/usr/local/bin/sandbin-server`, `ENTRYPOINT ["/usr/local/bin/sandbin-server"]`).
- [x] **1.5** Verify `make build` and `env -u SANDBIN_API_KEY make test` pass cleanly after rename.

### Phase 2: Server Updates for `bin info`, `bins edit`, and `bins delete`
- [x] **2.1** In `cmd/sandbin-server/handlers.go`, support `HEAD /{bin}/{sub}` in `binRoutes` / `getFile` using the server's existing `contentType(subPath, content)` sniff mechanics and `Content-Length`, returning headers without writing the response body.
- [x] **2.2** In `cmd/sandbin-server/api.go`, update `apiPatchBin` (`PATCH /api/bins/{hash}`) and `apiDeleteBin` (`DELETE /api/bins/{hash}`) to rely on `X-API-Key` without requiring the existing bin password via `s.binAuthorized`.
- [x] **2.3** Add/update server tests in `cmd/sandbin-server/handlers_test.go` and `cmd/sandbin-server/api_test.go` (including `HEAD /{bin}/{sub}`, `PATCH /api/bins/{hash}` without bin password, and `DELETE /api/bins/{hash}` without bin password).

### Phase 3: Client Core — Config Inheritance, Common Flags, Color & JSON
- [x] **3.1** **`.sandbin.yaml` folder inheritance** (`cmd/sandbin/config.go`):
  - Add `Root bool \`yaml:"root,omitempty"\`` to `clientConfig`.
  - Implement `readInheritedConfig(startDir string)`: walk from `startDir` up to `/` (stopping after reading a file with `root: true`).
  - Merge missing fields (`sandbin_url`, `api_key`, `bin`, `protected`) from parent configs, taking the closest value per key.
  - Guard `bin` / `protected` inheritance: do not inherit `bin` / `protected` from a parent whose `sandbin_url` differs from a child's overridden `sandbin_url`.
  - Fail loudly on unreadable or invalid `.sandbin.yaml` at any visited level.
  - Keep `writeConfig(dir, cfg)` writing only to the working directory's `.sandbin.yaml`.
- [x] **3.2** **Common optargs** (`cmd/sandbin/main.go` & color helper):
  - `--json`: machine-readable `clientReport` JSON output (`{"status","bin","url","actions":[...]}`) on stdout.
  - `--color=[always|auto|no]` (with `yes` aliased to `always`):
    - `always` / `yes`: always emit ANSI color codes.
    - `auto` (default): auto-detect `$TERM` (not empty / not `"dumb"`), TTY on output stream, and `NO_COLOR` unset.
    - `no`: never emit ANSI color codes (also forced off when `--json` is active).
  - `--help`: standard `urfave/cli/v2` help on all commands and subcommands; `help, h` command at root.
  - `--url`, `--api-key` on commands that talk to the server.

### Phase 4: Client Commands Rewrite (`cmd/sandbin`)
- [x] **4.1** **`sandbin ping`**:
  - Flags: `--url`, `--json`, `--color`, `--help`.
  - Calls `GET /api/health` (no API key required, no IP-block penalty). Prints connectivity status (and latency) in text/color or JSON.
- [x] **4.2** **`sandbin init`**:
  - Preserves current `init` behavior (flag > env > local config > interactive prompt, `POST /api/key` verification, `--reinit` guard, writes `.sandbin.yaml` + `.gitignore` in working directory).
- [x] **4.3** **`sandbin bins`** subcommands:
  - `sandbin bins create [--title="TITLE"] [--desc="DESCRIPTION"] [--password="PASSWORD"] [COMMON OPTARGS]`:
    - Calls `POST /api/bins` (mapping `--title` → `title`, `--desc` → `description`, `--password` or `SANDBIN_BIN_PASSWORD` → `password`).
    - Writes/updates `bin:` (and `protected:`) in the working directory's `.sandbin.yaml` without clobbering other local fields, and calls `ensureGitignore`.
  - `sandbin bins list [COMMON OPTARGS]`:
    - Calls `GET /api/bins` (paginated), renders table/list (with optional color) or JSON.
  - `sandbin bins info [--bin=hash] [COMMON OPTARGS]`:
    - Resolves bin from `--bin` or inherited `.sandbin.yaml`, calls `GET /api/bins/{hash}`, displays bin metadata (never the password, only whether password-protected) and file list.
  - `sandbin bins edit [--bin=hash] [--title="TITLE"] [--desc="DESCRIPTION"] [--password="PASSWORD"|--no-password] [COMMON OPTARGS]`:
    - Resolves bin from `--bin` or `.sandbin.yaml`, calls `PATCH /api/bins/{hash}` (`--no-password` sends `""` to clear password; requires `SANDBIN_BIN_PASSWORD` via Basic Auth if the bin is currently password-protected). Updates `protected:` in local `.sandbin.yaml` if applicable.
  - `sandbin bins delete [--bin=hash] [COMMON OPTARGS]`:
    - Resolves bin, calls `DELETE /api/bins/{hash}`. Clears `bin:` / `protected:` from local `.sandbin.yaml` if it matches the deleted bin.
- [x] **4.4** **`sandbin bin`** subcommands:
  - `sandbin bin upload`:
    - Requires a bin via `--bin` or configured in `.sandbin.yaml` (does not auto-create a bin).
    - Single-file mode (default): `sandbin bin upload [--bin=hash] [--path="PATH/IN/BIN"] [--rename="NEW_NAME"] [FILENAME1] [FILENAME2]...` — discards original relative directory paths (uses `filepath.Base`), rejects duplicate target basenames in preflight, uploads to `--path` prefix or bin root. `--rename` is valid only when 1 file (or piped stdin) is specified (errors if multiple files or `--archive`). Supports piped stdin (named via `--rename` or `--name`, placed under `--path` or bin root).
    - Archive mode: `sandbin bin upload --archive [--bin=hash] [--path="PATH/IN/BIN"] [--exclude="PATTERN"] [FOLDER_NAME]` — supports a single folder only, packages it into `.tar.gz` using a custom glob matcher (`*` matches any character except `/`, `**` also matches `/`), uploads to `/{bin}/{--path}/...` so server extracts into `--path` or bin root.
  - `sandbin bin info [--bin=hash] PATH/TO/FILE.ext`:
    - Fetches file metadata (`size` and `updated_at` from `GET /api/bins/{hash}`, `content_type` from `HEAD /{bin}/{path}`) and renders text/table or JSON.
  - `sandbin bin delete [--bin=hash] [-r|--recursive] PATH/TO/FILE_OR_FOLDER...`:
    - Supports deleting multiple file paths and recursive folder deletion (`-r` / `--recursive`) via `DELETE /{bin}/{path}`.
- [x] **4.5** **Client tests** (`cmd/sandbin/*_test.go`):
  - Comprehensive tests for folder inheritance (closest parent, `root: true` stop, `sandbin_url` mismatch guard, invalid YAML error).
  - Tests for `--color=[always|yes|no]` and `--json`.
  - Tests for `ping`, `init`, `bins create|list|info|edit|delete`, and `bin upload|info|delete` (including `--archive`, `--path`, `--exclude`).

### Phase 5: Documentation, Skill, and Repo Metadata Updates
- [x] **5.1** Update `README.md` with new binary names (`sandbin-server`, `sandbin`) and new command examples.
- [x] **5.2** Update `docs/usages/`:
  - `sandbin.md`, `sandbin-serve.md`, `sandbin-ip-blocking.md`, `sandbin-podman.md`, `sandbin-api.md` (server binary renamed to `sandbin-server`).
  - `sandbin-client.md`, `sandbin-client-init.md`, `sandbin-client-upload.md`, `sandbin-client-skill.md` (client binary renamed to `sandbin`, updated subcommands, folder inheritance, `--color`, `--json`, `ping`, `bins`, `bin`).
- [x] **5.3** Update embedded docs & frontpage (`cmd/sandbin-server/docs.go`, `cmd/sandbin-server/docs_test.go`, `internal/frontpage/*`).
- [x] **5.4** Update agent skill (`skills/sandbin-preview/SKILL.md` and `skills/sandbin-preview/install.sh`) to install/invoke `sandbin` instead of `sandbin-client` and use the new `sandbin bins` / `sandbin bin` / `sandbin ping` commands.
- [x] **5.5** Update `AGENTS.md` folder structure note (`cmd/sandbin` = client, `cmd/sandbin-server` = server).
- [x] **5.6** Run `make build` and `env -u SANDBIN_API_KEY make test` and confirm all checks pass.

---

## Reviewer Plan & TODO List

- [ ] **R1. Verify Binary & Package Rename:**
  - Confirm `cmd/sandbin-server` builds `dist/sandbin-server` and `cmd/sandbin` builds `dist/sandbin` via `make build`.
  - Confirm `Containerfile`, `Makefile`, `apispec.yaml`, and `AGENTS.md` reference the renamed paths and binaries consistently.
  - Confirm no stale `sandbin-client` references remain in code, tests, docs, or skills (outside historical `docs/plans/` and `docs/decisions/`).
- [ ] **R2. Review Folder Inheritance (`.sandbin.yaml`):**
  - Check parent traversal stops at `root: true` and filesystem root `/`.
  - Check closest-parent precedence and field-level inheritance.
  - Check `bin` / `protected` are not inherited across a `sandbin_url` override.
  - Check unreadable/malformed `.sandbin.yaml` fails loudly rather than silently skipping.
- [ ] **R3. Review Common Optargs (`--json`, `--color`, `--help`):**
  - Check `--json` produces valid JSON on stdout for all non-interactive commands and suppresses ANSI color.
  - Check `--color=always` and `--color=yes` emit ANSI codes, `--color=no` never emits ANSI codes, and `--color=auto` (default) respects `$TERM`, TTY detection, and `NO_COLOR`.
  - Check `help` / `h` / `--help` work at root, `bins`, `bin`, and leaf subcommands.
- [ ] **R4. Review `bins`, `bin`, `init`, and `ping` Behavior:**
  - `bins create` writes `bin:` in working directory `.sandbin.yaml` without clobbering existing settings; `bins info` never leaks password; `bins edit --no-password` clears password; `bins delete` cleans up matching local `bin:`.
  - `bin upload` requires a bin, discards relative paths in single-file mode, rejects duplicate basenames, supports `--rename` for single-file uploads, and honors `--path`; `--archive` accepts a single folder, `--path`, and `--exclude` (`*` vs `**`).
  - `bin info` reports size, sniffed content type (`HEAD`), and uploaded timestamp; `bin delete` supports multiple paths and `-r`/`--recursive`.
  - `ping` checks `/api/health` without requiring an API key or triggering IP lockout.
- [ ] **R5. Review Documentation & Skill Files:**
  - Spot-check `README.md`, `docs/usages/*`, `cmd/sandbin-server/docs.go`, `skills/sandbin-preview/SKILL.md`, and `skills/sandbin-preview/install.sh` for accurate binary names and command examples.
- [ ] **R6. Independent Verification:**
  - Run `env -u SANDBIN_API_KEY make test` and `make build` directly and verify all tests pass with `-race` and zero `gofmt` / `go vet` issues.
