# Increase Upload Size Limit to 100 MiB — Plan

## Status

Implemented, reviewed, and closed 2026-12-04. Decision record:
`docs/decisions/0040-upload-size-limit-100mib.md`. Server limits and tests landed in commit
`a41b38f` ("feat(server): raise upload limit to 100 MiB and archive unpack cap to 512 MiB"),
client limits, 5m timeout, and tests in commit `b0d9008` ("feat(client): raise upload limit to
100 MiB, archive cap to 512 MiB, and timeout to 5m"), and usage docs + embedded skill in
commit `4e266ff` ("docs: update upload size caps to 100 MiB / 512 MiB"). Review: approved first
pass with no findings. Full gate `env -u SANDBIN_API_KEY make test` green (`gofmt -l .` empty,
`go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`);
test counts grew `cmd/sandbin` 288 → 289 and `cmd/sandbin-client` 136 → 137.

## Background

Both the sandbin server (`cmd/sandbin`) and client (`cmd/sandbin-client`) currently enforce a
hardcoded **1 MiB** per-PUT body cap (`maxBodyBytes = 1 << 20`) and a **32 MiB** total archive
unpacked cap (`maxExtractTotal = 32 << 20`). In practice, real web prototypes containing
images, fonts, or bundled folders routinely exceed 1 MiB — especially `--archive` folders of
already-compressed assets (PNG/JPEG/WebP/WOFF2), which cannot compress under 1 MiB.

Per user direction and decision `0040-upload-size-limit-100mib.md`:
- Raise `maxBodyBytes` (single file PUT, stdin, compressed archive body, and per-entry
  extracted file) from **1 MiB** to **100 MiB** (`100 << 20`) on both server and client.
- Raise `maxExtractTotal` (total uncompressed bytes per archive) from **32 MiB** to
  **512 MiB** (`512 << 20`) on both server and client, while keeping `maxArchiveEntries = 1000`.
- Raise `sandbin-client`'s HTTP request timeout (`cmd/sandbin-client/client.go`) from
  **30 seconds** to **5 minutes** (`5 * time.Minute`) so 100 MiB uploads do not time out on
  typical uplinks.
- Update all refusal messages, tests, usage docs (`docs/usages/sandbin-api.md`,
  `docs/usages/sandbin-client-upload.md`), and the embedded agent skill
  (`skills/sandbin-preview/SKILL.md`) to match the new 100 MiB / 512 MiB caps.
- Keep `maxBodyBytes` and `maxExtractTotal` as package-level `var`s (defaulting to `100 << 20`
  and `512 << 20`) so oversize/bomb/exact-boundary tests can scale limits temporarily via a
  `t.Cleanup` test helper without allocating gigabytes under `go test -race`, while dedicated
  tests verify the real production defaults (100 MiB / 512 MiB / 5m) and upload real `> 1 MiB`
  payloads end-to-end without any override.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`.
- Baseline test counts: `cmd/sandbin` = **288**, `cmd/sandbin-client` = **136**; counts grow,
  never shrink; no test deleted or weakened.
- `go test -race -count=1 ./...` must stay fast and memory-safe (no multi-hundred-MiB
  allocations per boundary/bomb test).
- JSON API body cap (`maxJSONBodyBytes = 64 << 10` in `cmd/sandbin/api.go`) stays **64 KiB**
  (only its comment referencing the file PUT limit updates from 1 MiB to 100 MiB).
- `openapi.json`, `go.mod`, and `go.sum` are untouched.
- Atomic commits; never push, never tag.

## Review Focus

1. **Server limits & error messages**:
   - `maxBodyBytes = 100 << 20` (`int64`) in `cmd/sandbin/handlers.go`, `413` envelope message
     `"body over 100 MiB"`.
   - `maxExtractTotal = 512 << 20` (`int64`) and `maxArchiveEntries = 1000` in
     `cmd/sandbin/archive.go`; `413` envelope messages `"extracted file over 100 MiB"` (in both
     `tarRawEntryNames` and `extractCollector.add`), `"archive unpacks over 512 MiB"`, and
     `"archive has over 1000 files"`.
2. **Client preflight limits & timeout**:
   - `maxBodyBytes = 100 << 20` (`int64`), `maxExtractTotal = 512 << 20` (`int64`),
     `maxArchiveEntries = 1000` in `cmd/sandbin-client/main.go`.
   - Refusal messages: `"%s: body over 100 MiB"`, `"%s is over 100 MiB"`,
     `"folder unpacks over 512 MiB"`, `"archive is over 100 MiB"`, `"stdin over 100 MiB"`,
     `"folder has over 1000 files"`.
   - HTTP client timeout in `cmd/sandbin-client/client.go` raised from `30 * time.Second` to
     `5 * time.Minute`.
3. **Production defaults & real `> 1 MiB` upload verification**:
   - Server test asserts `maxBodyBytes == 100<<20` and `maxExtractTotal == 512<<20` and uploads
     a real `> 1 MiB` (e.g. 2 MiB) file cleanly with the real defaults.
   - Client test asserts `maxBodyBytes == 100<<20`, `maxExtractTotal == 512<<20`, and
     `c.http.Timeout == 5*time.Minute`, and uploads a real `> 1 MiB` (e.g. 2 MiB) file cleanly
     with the real defaults.
4. **Fast, race-safe boundary & bomb tests**:
   - Boundary/bomb tests in `cmd/sandbin` and `cmd/sandbin-client` use a `t.Cleanup`-backed
     limit-scaling helper so they exercise the exact `maxBodyBytes`, `maxBodyBytes+1`,
     `maxExtractTotal+1`, tar base-256, sparse, and incompressible-archive paths cleanly without
     allocating 100–512 MiB per test, while still asserting the exact production refusal strings.
5. **Docs & embedded skill consistency**:
   - `docs/usages/sandbin-api.md`, `docs/usages/sandbin-client-upload.md`, and
     `skills/sandbin-preview/SKILL.md` all reflect 100 MiB / 512 MiB / 1000 files with exact
     refusal strings, and `docs_test.go` stays green.
   - Zero stale `1 MiB` or `32 MiB` references remain in production code, usage docs, or skill
     (leaving unrelated perf comment in `cmd/sandbin/ansi_test.go` untouched).

## File Structure

- `cmd/sandbin/handlers.go` — change `maxBodyBytes` to `var maxBodyBytes int64 = 100 << 20`;
  update `putFile` 413 message to `"body over 100 MiB"`.
- `cmd/sandbin/archive.go` — change `maxExtractTotal` to `var maxExtractTotal int64 = 512 << 20`;
  update `int64(len(content)) > maxBodyBytes` check and 413 messages (`"extracted file over 100 MiB"`,
  `"archive unpacks over 512 MiB"`) plus comments.
- `cmd/sandbin/api.go` — update doc comment on `maxJSONBodyBytes` (`100 MiB`).
- `cmd/sandbin/handlers_test.go` — add `withBodyLimits` helper + `TestDefaultUploadLimitsAllowOverOneMiB`;
  update `TestOversizeBody` and refusal-envelope tests to use `withBodyLimits` and assert
  `"body over 100 MiB"` / `"extracted file over 100 MiB"`.
- `cmd/sandbin/archive_test.go` — update cap/bomb/base-256/sparse oversize tests to use
  `withBodyLimits` and assert `"body over 100 MiB"` / `"extracted file over 100 MiB"` /
  `"archive unpacks over 512 MiB"`.
- `cmd/sandbin-client/main.go` — change `maxBodyBytes` and `maxExtractTotal` to package `var`s
  (`100 << 20` and `512 << 20`), update `int64(len(body)) > maxBodyBytes`, update all refusal
  messages and comments.
- `cmd/sandbin-client/client.go` — raise `http.Client{Timeout: 5 * time.Minute}`.
- `cmd/sandbin-client/main_test.go` — update `fakeServer` default `bodyLimit` (`maxBodyBytes`)
  and 413 message (`"body over 100 MiB"`), add `withClientLimits` helper +
  `TestDefaultClientLimitsAndTimeout`, update oversize/exact-limit/413 tests to use
  `withClientLimits` and assert `"100 MiB"`.
- `cmd/sandbin-client/archive_test.go` — update archive cap & over-cap tests to use
  `withClientLimits` and assert `"100 MiB"` / `"512 MiB"`.
- `docs/usages/sandbin-api.md` — update 1 MiB → 100 MiB and 32 MiB → 512 MiB.
- `docs/usages/sandbin-client-upload.md` — update 1 MiB → 100 MiB and 32 MiB → 512 MiB.
- `skills/sandbin-preview/SKILL.md` — update caps section (100 MiB / 512 MiB / 1000 files).
- `docs/decisions/0040-upload-size-limit-100mib.md` — decision record.

---

## Implementer Plan

### Implementer TODO

- [x] RED: Add new tests first before changing production limits:
  - In `cmd/sandbin/handlers_test.go`: add `TestDefaultUploadLimitsAllowOverOneMiB` asserting
    `maxBodyBytes == 100<<20`, `maxExtractTotal == 512<<20`, and uploading + reading back a real
    `2 << 20` (2 MiB) file with the untouched production defaults.
  - In `cmd/sandbin-client/main_test.go`: add `TestDefaultClientLimitsAndTimeout` asserting
    `maxBodyBytes == 100<<20`, `maxExtractTotal == 512<<20`, `newClient(...)` timeout is
    `5 * time.Minute`, and uploading a real `2 << 20` (2 MiB) file cleanly with the untouched
    production defaults.
- [x] Run `go test -count=1 -run TestDefaultUploadLimitsAllowOverOneMiB ./cmd/sandbin` and
  `go test -count=1 -run TestDefaultClientLimitsAndTimeout ./cmd/sandbin-client` before editing
  production code to confirm RED.
- [x] GREEN (server):
  - `cmd/sandbin/handlers.go`: make `maxBodyBytes` a package `var maxBodyBytes int64 = 100 << 20`;
    update `"body over 1 MiB"` → `"body over 100 MiB"`.
  - `cmd/sandbin/archive.go`: make `maxExtractTotal` a package `var maxExtractTotal int64 = 512 << 20`;
    update `int64(len(content)) > maxBodyBytes`, update `"extracted file over 1 MiB"` →
    `"extracted file over 100 MiB"` (in both `tarRawEntryNames` and `extractCollector.add`),
    `"archive unpacks over 32 MiB"` → `"archive unpacks over 512 MiB"`, and comments.
  - `cmd/sandbin/api.go`: update comment on `maxJSONBodyBytes` (`100 MiB`).
- [x] GREEN (client):
  - `cmd/sandbin-client/main.go`: make `maxBodyBytes` (`int64 = 100 << 20`) and
    `maxExtractTotal` (`int64 = 512 << 20`) package `var`s; update `int64(len(body)) > maxBodyBytes`;
    update all refusal messages (`"%s: body over 100 MiB"`, `"%s is over 100 MiB"`,
    `"folder unpacks over 512 MiB"`, `"archive is over 100 MiB"`, `"stdin over 100 MiB"`) and
    comments.
  - `cmd/sandbin-client/client.go`: raise `http.Client{Timeout: 5 * time.Minute}`.
- [x] Update existing tests for speed, memory safety under `-race`, and new refusal messages:
  - `cmd/sandbin/handlers_test.go`: add `withBodyLimits(t, body, extract int64)` using
    `t.Cleanup`; update `TestOversizeBody` and the 413 checks in `TestWriteRoutesAnswerJSONRefusalEnvelopes`
    (around line 3403) to call `withBodyLimits(t, 1<<20, 4<<20)` (or similar small MiB values)
    and assert `"body over 100 MiB"` / `"extracted file over 100 MiB"`.
  - `cmd/sandbin/archive_test.go`: update `TestArchiveCapRefusals`, `TestBombTarStopsAtTheCap`,
    `TestArchiveBodyOverTheBodyCap`, the base-256 over-cap test (around line 1149), and the
    sparse over-cap test (around line 1262) to call `withBodyLimits(t, 1<<20, 4<<20)` (ensuring
    `bombZipBody` / tar bomb entry count uses `int(maxExtractTotal/(1<<20))+2` and entry size
    fits `maxBodyBytes`) and assert `"body over 100 MiB"`, `"extracted file over 100 MiB"`,
    `"archive unpacks over 512 MiB"`.
  - `cmd/sandbin-client/main_test.go`: update `fakeServer` default `bodyLimit` to `maxBodyBytes`
    (`int64`) and its 413 response string to `"body over 100 MiB"`; add
    `withClientLimits(t, body, extract int64)` using `t.Cleanup`; update
    `TestServerSide413NamesTheSizeLimit`, `TestRefusesALargeFileLocallyWithNoRequest`,
    `TestAcceptsAFileAtTheSizeLimit`, and `TestRefusesOversizedStdinLocallyWithNoRequest` to use
    `withClientLimits(t, 1<<20, 4<<20)` (and `f.setBodyLimit(1<<20)` where needed) and assert
    `"100 MiB"`.
  - `cmd/sandbin-client/archive_test.go`: update the table test (`file over 100 MiB`,
    `over 512 MiB total`) and `TestArchiveOverOneMiBRefusesBeforeAnyRequest` (keep test name or
    rename cleanly while keeping total count >= 137) to use `withClientLimits(t, 1<<20, 4<<20)`
    and assert `"is over 100 MiB"`, `"folder unpacks over 512 MiB"`, `"archive is over 100 MiB"`.
- [x] Update docs & skill:
  - `docs/usages/sandbin-api.md`
  - `docs/usages/sandbin-client-upload.md`
  - `skills/sandbin-preview/SKILL.md`
- [x] Grep `cmd/ docs/usages/ skills/` for `1 MiB\|32 MiB` to confirm no stale limit references
  remain (except unrelated perf comment in `cmd/sandbin/ansi_test.go`).
- [x] Run full gate: `env -u SANDBIN_API_KEY make test` (`gofmt`, `go vet`, `go build`,
  `go test -count=1 ./...`, `go test -race -count=1 ./...`). Confirm `cmd/sandbin` test count
  grew from 288 → 289 and `cmd/sandbin-client` grew from 136 → 137.
- [x] Check off the Implementer TODO items in this plan. Do NOT run `git commit` (coordinator
  commits atomically after review).

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git status` and `git diff` against File Structure: `go.mod`, `go.sum`, and
  `cmd/sandbin/openapi.json` are untouched.
- [x] Grep `cmd/ docs/usages/ skills/` for `1 MiB` and `32 MiB` to verify no stale cap strings
  or comments were missed anywhere (other than `cmd/sandbin/ansi_test.go`'s unrelated benchmark
  comment).
- [x] Audit server (`cmd/sandbin/handlers.go`, `cmd/sandbin/archive.go`, `cmd/sandbin/api.go`):
  - `maxBodyBytes == 100 << 20`, `maxExtractTotal == 512 << 20`, `maxArchiveEntries == 1000`.
  - Every `int64` comparison (`http.MaxBytesReader`, `tarRawEntryNames`, `extractCollector.add`,
    `io.LimitReader`) has no overflow or type mismatch.
  - All 413 messages match `"body over 100 MiB"`, `"extracted file over 100 MiB"`,
    `"archive unpacks over 512 MiB"`, `"archive has over 1000 files"`.
  - `maxJSONBodyBytes` remains `64 << 10`.
- [x] Audit client (`cmd/sandbin-client/main.go`, `cmd/sandbin-client/client.go`):
  - `maxBodyBytes == 100 << 20`, `maxExtractTotal == 512 << 20`, `maxArchiveEntries == 1000`.
  - `http.Client{Timeout: 5 * time.Minute}`.
  - Preflight refusals match server caps and wording (`body over 100 MiB`, `is over 100 MiB`,
    `folder unpacks over 512 MiB`, `archive is over 100 MiB`, `stdin over 100 MiB`).
- [x] Audit tests (`cmd/sandbin/*_test.go`, `cmd/sandbin-client/*_test.go`):
  - Dedicated tests verify real production defaults (`100 << 20`, `512 << 20`, `5 * time.Minute`)
    and actually upload a `> 1 MiB` payload without limit overrides.
  - `withBodyLimits` / `withClientLimits` always restore original values via `t.Cleanup` and
    no tests run `t.Parallel()` concurrently with mutated globals.
  - Test counts grew (`cmd/sandbin` 288 → 289+, `cmd/sandbin-client` 136 → 137+) with no
    skipped or weakened tests.
- [x] Audit docs (`docs/usages/sandbin-api.md`, `docs/usages/sandbin-client-upload.md`,
  `skills/sandbin-preview/SKILL.md`): all cap figures and refusal messages match code.
- [x] Independently run the full gate: `env -u SANDBIN_API_KEY make test` and verify test
  counts and reasonable runtime under `-race`.
- [x] Check off Reviewer TODO boxes if approved and report verdict: Approved or Needs work,
  with concrete findings if any.
