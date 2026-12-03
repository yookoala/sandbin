# Client Response Body Cap Fix — Plan

## Status

Implemented, reviewed, and closed 2026-12-03. Fix landed in commit `26618e7`
("fix(client): lift 4 KiB response cap on 2xx API bodies"). Review: approved first pass with
no findings. Gates green (`gofmt -l .` empty, `go vet ./cmd/sandbin-client ./internal/...`,
`go build ./...`, `go test -count=1 ./cmd/sandbin-client ./internal/...`,
`go test -race -count=1 ./cmd/sandbin-client ./internal/...`); `cmd/sandbin-client` test count
grew from 132 → 136 (+4 regression tests).

## Background

Bug report: `sandbin-client describe --bin=some_hash` is expected to return formatted text
output, but instead prints raw JSON from the server.

### Root Cause

`cmd/sandbin-client/client.go` (`(*client).do`, line 465) reads every HTTP response body through
`io.LimitReader(resp.Body, 4<<10)` (4 KiB):

```go
// The server's error bodies are one short line; 4 KiB is generous and keeps a
// broken server from spending the client's memory.
body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
```

That 4 KiB cap was written before the JSON API existed, when 2xx responses were either empty or
a short plain-text `/abc1234/` line. After the JSON API landed, `do()` began serving 2xx JSON
responses whose legitimate size easily exceeds 4 KiB:

- `GET /api/bins/{hash}` (`inspectBin`, used by `describe`): returns the bin metadata plus the
  entire `files` array with no pagination (a bin with ~40–50+ files, or fewer files plus a
  description, exceeds 4 KiB).
- `GET /api/bins` (`listBins`, used by `list`): returns up to 30 bins per default page (~3.8 KiB
  even with empty titles/descriptions, exceeding 4 KiB as soon as titles/descriptions are
  present).
- `DELETE /{bin}/{folder}/` (`deletePaths`, used by `delete --folder`): returns every deleted
  file path in `{"deleted":[...]}`.
- `POST /api/bins` / `PATCH /api/bins/{bin}` (`createBin`, `patchBinMeta`): a 2000-byte
  description with JSON-escaped characters (`<`, `>`, `&`, `"`, `\`) can expand past 4 KiB.

When a 2xx JSON body exceeds 4096 bytes, `io.LimitReader` silently truncates it mid-JSON.
`json.Unmarshal` then fails, and `inspectBin` (as well as `listBins` and `deletePaths`) returns:

```go
fmt.Errorf("%s: server answered %q", req.URL, strings.TrimSpace(string(body)))
```

which prints the truncated raw JSON from the server on stderr instead of the formatted text
output on stdout. Under `--json`, `c.note` also sees invalid JSON and records the truncated raw
JSON as a quoted string inside an `"error"` report.

### Fix Design

1. Split the response cap in `cmd/sandbin-client/client.go`:
   - Keep `maxErrorResponseBytes = 4 << 10` (4 KiB) for non-2xx responses (error envelopes are
     one short line; capping avoids spending memory or flooding stderr with a proxy error page).
     Reuse the constant in `verifyKey` too.
   - Add `maxResponseBytes = 16 << 20` (16 MiB) for 2xx JSON responses, with an optional
     unexported `maxRespBytes int64` override on `client` (defaulting to `maxResponseBytes`
     when `<= 0`) so unit tests can exercise the over-cap refusal cleanly without allocating
     16 MiB.
2. On 2xx responses, read `io.LimitReader(resp.Body, limit+1)` instead of silently truncating:
   if `int64(len(body)) > limit`, return `(resp.StatusCode, nil, nil, fmt.Errorf("%s %s: response body too large (over %d bytes)", req.Method, req.URL, limit))`.
   Returning a `nil` body prevents `c.note` from recording a corrupted truncated payload in
   `--json` mode and prevents callers from dumping raw JSON via `server answered %q`.

## Global Constraints

- Scope: `cmd/sandbin-client/client.go` and `cmd/sandbin-client/main_test.go` only (no server
  changes, no doc changes required).
- Gates: `gofmt -l .` empty, `go vet ./cmd/sandbin-client ./internal/...`, `go build ./...`,
  `go test -count=1 ./cmd/sandbin-client ./internal/...`,
  `go test -race -count=1 ./cmd/sandbin-client ./internal/...`.
  (Note: `cmd/sandbin/openapi_test.go` imports `github.com/getkin/kin-openapi`, which may not be
  cached offline; verify `go test -count=1 ./...` if available, and always run the full
  `cmd/sandbin-client` + `internal/...` + `go build ./...` gates.)
- `cmd/sandbin-client` test count grows from 132 baseline; no existing test deleted or weakened.
- Atomic commit for the fix; never push, never tag.

## Review Focus

1. **Root cause eliminated**: 2xx JSON responses over 4 KiB are read in full by `do()` for
   `describe` (both text and `--json` modes, including `--bin=<hash>` form), `list`, and
   `delete --folder`.
2. **Error response cap preserved**: non-2xx responses remain capped at 4 KiB (`maxErrorResponseBytes`),
   preserving existing refusal and `--json` error-envelope behavior.
3. **No silent truncation above cap**: a 2xx response exceeding the cap returns a clear error
   with `nil` body instead of truncating JSON and dumping raw JSON via `server answered %q`.
4. **Tests are thorough and non-flaky**: RED-verified against the bug, covering `describe`
   (`--bin=<hash>` and `--json`), `list`, `delete --folder`, and the over-cap refusal.

## File Structure

- `cmd/sandbin-client/client.go` — split error/success response body limits in `do()`, detect
  over-cap 2xx bodies explicitly, reuse `maxErrorResponseBytes` in `verifyKey`.
- `cmd/sandbin-client/main_test.go` — regression tests for >4 KiB responses across `describe`
  (text + `--bin=<hash>` + `--json`), `list`, `delete --folder`, and over-cap 2xx refusal.

---

## Implementer Plan

### Implementer TODO

- [x] RED: Add regression tests in `cmd/sandbin-client/main_test.go`:
  - `TestDescribeLargeBinOver4KiB`: seed a bin whose `GET /api/bins/{hash}` JSON exceeds 4 KiB
    (e.g. 80 files), run `describe --bin=<hash>` (with `=`), assert formatted text output on
    stdout with all 80 files, empty stderr, exit 0; also run `describe --json --bin=<hash>` and
    assert `status == "ok"` and valid JSON with all 80 files in `actions[0].result`.
  - `TestListLargePageOver4KiB`: seed enough bins (e.g. 30 bins with titles/descriptions) on a
    single page so `GET /api/bins` exceeds 4 KiB, run `list`, assert all 30 lines on stdout and
    empty stderr.
  - `TestDeleteFolderLargeResponseOver4KiB`: seed a folder with enough files (e.g. 200 files) so
    `DELETE /{bin}/{folder}/` JSON exceeds 4 KiB, run `delete --folder <folder>`, assert all
    200 `deleted` lines plus bin URL on stdout and empty stderr.
  - `TestClientDoRefusesOversizedSuccessBody`: construct a `client` with a small `maxRespBytes`
    against a local `httptest.Server` returning a 200 JSON body larger than `maxRespBytes`,
    call `inspectBin`, assert error mentions response body too large (not `server answered`)
    and `cl.actions` stays empty (no truncated action recorded).
- [x] Run `go test -count=1 ./cmd/sandbin-client` before changing `client.go` to confirm the
  new >4 KiB tests FAIL with the exact truncated raw-JSON error (`server answered "{\"bin\":...`).
- [x] GREEN: Update `cmd/sandbin-client/client.go`:
  - Define `maxErrorResponseBytes = 4 << 10` and `maxResponseBytes = 16 << 20`.
  - Add `maxRespBytes int64` field to `client` (defaults to `maxResponseBytes` when `<= 0`).
  - In `(*client).do`, check non-2xx first with `io.LimitReader(resp.Body, maxErrorResponseBytes)`
    and return `newAPIError(resp, body)` alongside `body`; for 2xx, read `limit+1` bytes via
    `io.LimitReader` and fail cleanly with `nil` body if `int64(len(body)) > limit`.
  - Use `maxErrorResponseBytes` in `verifyKey`.
- [x] Run gates:
  - `gofmt -l .` (must be empty)
  - `go vet ./cmd/sandbin-client ./internal/...`
  - `go build ./...`
  - `go test -count=1 ./cmd/sandbin-client ./internal/...`
  - `go test -race -count=1 ./cmd/sandbin-client ./internal/...`
- [x] Make one atomic commit: `fix(client): lift 4 KiB response cap on 2xx API bodies`

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git diff` against the plan's File Structure: confirm only
  `cmd/sandbin-client/client.go` and `cmd/sandbin-client/main_test.go` were modified in the fix
  commit, and no unintended files or formatting drift exist.
- [x] Audit `cmd/sandbin-client/client.go`:
  - Non-2xx path preserves exact existing behavior (4 KiB cap, `body` returned with `*apiError`
    so `--json` records the refusal envelope).
  - 2xx path reads up to `limit` bytes without truncating, returns an explicit error with `nil`
    body when exceeding `limit`, and handles `limit <= 0` safely.
  - No integer overflow on `limit + 1` or unhandled `io.ReadAll` errors.
  - `verifyKey` still enforces `maxErrorResponseBytes`.
  - Check all callers of `do()` (`createBin`, `putFile`, `deletePaths`, `patchBinMeta`,
    `inspectBin`, `listBins`) for any remaining size assumptions or truncation bugs.
- [x] Audit `cmd/sandbin-client/main_test.go`:
  - Verify the new tests actually generate response bodies > 4096 bytes (not accidentally
    under 4 KiB).
  - Verify `--bin=<hash>` form, text output format, `--json` mode, `list`, `delete --folder`,
    and the over-cap refusal are all genuinely asserted.
  - Verify no existing tests were deleted, skipped, or weakened (count grew from 132).
- [x] Independently run all verification gates:
  - `gofmt -l .`
  - `go vet ./cmd/sandbin-client ./internal/...`
  - `go build ./...`
  - `go test -v -count=1 ./cmd/sandbin-client` (verify pass count > 132)
  - `go test -race -count=1 ./cmd/sandbin-client ./internal/...`
- [x] Report verdict: Approved or Needs work, with concrete findings if any.
