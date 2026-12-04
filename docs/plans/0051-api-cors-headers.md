# Plan 0051: CORS Headers for `/openapi.json` and `/api/*`

## Goal

Allow external browser-based JavaScript clients (such as Swagger UI or Scalar) to fetch `/openapi.json` and call `/api` and `/api/*` endpoints, while keeping all non-API paths (`/`, `/docs/*`, `/robots.txt`, `/favicon.svg`, `/{hash}/*`, `/openapi.json/`, `/openapix.json`) free of CORS headers.

### Design

1. In `cmd/sandbin-server/api.go` (`(*server).apiRoutes`), set `Access-Control-Allow-Origin: *` on every response dispatched through `apiRoutes` (covering `/openapi.json`, `/api`, and `/api/*`, including error envelopes).
2. Handle `OPTIONS` preflight requests inside `apiRoutes` before route/method rejection:
   - Set `Access-Control-Allow-Origin: *`
   - Set `Access-Control-Allow-Methods: GET, HEAD, POST, PATCH, DELETE, OPTIONS`
   - Set `Access-Control-Allow-Headers: X-API-Key, Content-Type, Authorization`
   - Set `Access-Control-Max-Age: 86400`
   - Respond with `204 No Content` (`w.WriteHeader(http.StatusNoContent)`).
3. Keep `newAPIRoutes()`'s route table and `openapi.json` unchanged (`OPTIONS` is CORS preflight infrastructure handled by `apiRoutes`, not a published API operation).
4. Add unit tests in `cmd/sandbin-server/api_test.go` verifying:
   - `GET /openapi.json` and `/api` / `/api/*` responses (including 4xx error envelopes) include `Access-Control-Allow-Origin: *`.
   - `OPTIONS` preflight requests to `/openapi.json` and `/api/*` return `204` with `Access-Control-Allow-Origin`, `Access-Control-Allow-Methods`, and `Access-Control-Allow-Headers`, and do not charge auth/IP-block counters.
   - Non-API paths (`/`, `/robots.txt`, `/favicon.svg`, `/openapi.json/`, `/openapix.json`, and bin paths) do **not** include `Access-Control-Allow-Origin`.

---

## Implementer Plan & TODO List

- [x] Update `(*server).apiRoutes` in `cmd/sandbin-server/api.go` to set `Access-Control-Allow-Origin: *` on all `/openapi.json` and `/api` / `/api/*` responses and handle `OPTIONS` preflight requests with `204 No Content` and `Access-Control-Allow-Methods`, `Access-Control-Allow-Headers`, and `Access-Control-Max-Age`.
- [x] Add tests in `cmd/sandbin-server/api_test.go` covering CORS headers on `/openapi.json` and `/api/*`, `OPTIONS` preflight responses, and absence of CORS headers on non-API paths.
- [x] Run `gofmt` check and `go test ./...` to verify all tests pass without regression.
- [x] Update the Implementer TODO checkboxes in `docs/plans/0051-api-cors-headers.md` as completed.

---

## Reviewer Plan & TODO List

- [x] Inspect the diff in `cmd/sandbin-server/api.go` and `cmd/sandbin-server/api_test.go` for correctness, conciseness, and adherence to repo conventions.
- [x] Verify CORS headers are present on `/openapi.json`, `/api`, and `/api/*` (including `OPTIONS` preflight and error responses) and absent on all non-API paths (`/`, `/robots.txt`, `/favicon.svg`, `/openapi.json/`, `/openapix.json`, `/{hash}`).
- [x] Verify `TestAPIRouteTableIsPublishedSurface` and `openapi_test.go` remain intact without weakened assertions.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` independently and confirm all pass.
- [x] Update the Reviewer TODO checkboxes in `docs/plans/0051-api-cors-headers.md` as completed.
