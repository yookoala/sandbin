# Hosted Docs Dynamic Version Alignment — Plan

## Status

Proposed (2026-12-04).

## Background

The hosted usage documentation in `docs/usages/` (embedded into `sandbin-server` and served at `/docs/`) still contains hardcoded `v0.4.3` and `v0.4.4` version references, while `internal/version/release.txt` is `v0.7.8` and the built binary reports `version.String()`.

Hardcoded versions drift on every release. At the same time, tool commands like `go install ...@<version>`, `git checkout <ref>`, and `podman pull ...:<tag>` require a clean semver tag (e.g. `v0.7.8` or `latest`/`main` when untagged) rather than a dirty/commit-suffixed build string like `v0.7.8+ (abcdef1)`.

This plan wires `docInstance` in `cmd/sandbin-server/docs.go` to `internal/version` and replaces all residual `v0.4.3` / `v0.4.4` references in `docs/usages/` with template variables, plus fixes a stale `sandbin --version` reference in `docs/usages/sandbin-podman.md`.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` (`gofmt -l .` empty, `go vet ./...`, `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`) and `make build`.
- `go install` / `go get` references must always use a valid Go module version (`installPin()` semver tag `vX.Y.Z` when set, otherwise `latest`).
- Atomic commits; never push, never tag.
- Implementer and Reviewer are spawned as separate subagents with their own TODO lists.

---

## Implementer Plan & TODO List

- [x] **1. Extend `docInstance` in `cmd/sandbin-server/docs.go`:**
  - Add `Version string`, `Tag string`, and `CheckoutRef string` to `docInstance`:
    - `Version`: `version.String()` (matches `--version` of the built binary).
    - `Tag`: `installPin()` (e.g. `v0.7.8` from `internal/version/release.txt`), falling back to `"latest"` when `installPin()` is empty (valid for `go install ...@latest` and container `:latest`).
    - `CheckoutRef`: `installPin()`, falling back to `"main"` when `installPin()` is empty (valid for `git checkout`).
  - Update `sampleDocData()` and `expandDoc()` to populate `Version`, `Tag`, and `CheckoutRef`.
- [x] **2. Update `docs/usages/` templates:**
  - `docs/usages/sandbin-serve.md`: replace `v0.4.3` with `{{ .Instance.Tag }}` (for `go install`, `make release`) and `{{ .Instance.CheckoutRef }}` (for `git checkout`).
  - `docs/usages/sandbin-client-init.md`: replace `v0.4.3` with `{{ .Instance.Tag }}` (`go install`), `{{ .Instance.CheckoutRef }}` (`git checkout`), and `{{ .Instance.Version }}` (`sandbin --version` output).
  - `docs/usages/sandbin-podman.md`: replace `v0.4.3` with `{{ .Instance.Tag }}` and fix `sandbin --version` → `sandbin-server --version` on line 61.
  - `docs/usages/sandbin-api.md`: replace `"version":"v0.4.4"` with `"version":"{{ .Instance.Version }}"`.
- [x] **3. Update tests in `cmd/sandbin-server/docs_test.go`:**
  - Replace hardcoded `v0.4.3` assertions with dynamic expectations (`installPin()`, `version.String()`, etc.).
  - Add assertions verifying no residual `v0.4.3` or `v0.4.4` strings appear in `/docs/sandbin-serve.html`, `/docs/sandbin-client-init.html`, `/docs/sandbin-podman.html`, or `/docs/sandbin-api.html`.
- [x] **4. Verify & Commit:**
  - Run `env -u SANDBIN_API_KEY make test` and `make build`.
  - Make an atomic commit for the changes.

---

## Reviewer Plan & TODO List

- [ ] **R1.** Verify `docInstance` in `cmd/sandbin-server/docs.go` populates `Version`, `Tag`, and `CheckoutRef` cleanly, and `Tag` is always a valid `go install` / `go get` target (`vX.Y.Z` or `latest`).
- [ ] **R2.** Verify `rg -n "v0\.4\." docs/usages/ cmd/sandbin-server/docs_test.go` returns no residual `v0.4.3` / `v0.4.4` version references.
- [ ] **R3.** Verify `docs/usages/sandbin-podman.md` uses `sandbin-server --version`.
- [ ] **R4.** Run `env -u SANDBIN_API_KEY make test` and `make build` independently and confirm all tests pass.
