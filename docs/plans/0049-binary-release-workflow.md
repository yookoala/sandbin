# Plan 0049 — Cross-Platform Binary Build & GitHub Release Workflow

## Status

Implemented (2026-12-04).

## Background

`.github/workflows/release.yml` currently runs `ci.yml` (`test` job) and publishes the container image (`container` job) on `main` and `v*` tag pushes. We also want to build release binaries (`sandbin` and `sandbin-server`) for Linux, macOS, and Windows (`amd64` and `arm64`) and create a GitHub Release when a `v*` tag on `main` is pushed, gated on CI tests passing.

## Design

- Extend `.github/workflows/release.yml` with a `release` job:
  - `if: github.ref_type == 'tag'`
  - `needs: test`
  - `permissions:` `contents: write` (to create the GitHub Release and upload assets).
- Steps in `release`:
  1. `actions/checkout@v4` with `fetch-depth: 0` (needed for `scripts/version.sh` and `main` ancestry check).
  2. Verify the tagged commit is an ancestor of `origin/main` (`git fetch origin main:refs/remotes/origin/main` + `git merge-base --is-ancestor HEAD refs/remotes/origin/main`).
  3. `actions/setup-go@v5` with `go-version-file: go.mod`.
  4. Cross-compile `./cmd/sandbin` and `./cmd/sandbin-server` with `CGO_ENABLED=0`, `-trimpath`, and `scripts/version.sh` ldflags for:
     - `linux/amd64`, `linux/arm64`
     - `darwin/amd64`, `darwin/arm64`
     - `windows/amd64`, `windows/arm64`
     Package each target's binaries + `LICENSE.md` into `sandbin_<tag>_<os>_<arch>.tar.gz` (`.zip` for Windows) and generate `checksums.txt` (`sha256sum`).
  5. Create the GitHub Release via `gh release create "$GITHUB_REF_NAME" --verify-tag --title "$GITHUB_REF_NAME" --generate-notes` (with `--prerelease` if the tag contains `-`) and upload all archives + `checksums.txt`.

## Global Constraints

- Gate: YAML syntax valid, cross-compilation succeeds for all 6 targets, and `env -u SANDBIN_API_KEY make test` passes.
- Atomic commits; never push, never tag.
- Implementer and Reviewer are spawned as separate subagents with their own TODO lists.

---

## Implementer Plan & TODO List

- [x] **1. Update `.github/workflows/release.yml`:**
  - Add the `release` job (`if: github.ref_type == 'tag'`, `needs: test`, `permissions: contents: write`).
  - Include `actions/checkout@v4` (`fetch-depth: 0`), `main` ancestry verification, `actions/setup-go@v5` (`go-version-file: go.mod`), cross-compilation & packaging for `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`, `windows/arm64`, `sha256sum` `checksums.txt`, and `gh release create`.
- [x] **2. Validate YAML & run tests:**
  - Validate `.github/workflows/release.yml` YAML syntax.
  - Run `env -u SANDBIN_API_KEY make test`.

---

## Reviewer Plan & TODO List

- [x] **R1. Review `.github/workflows/release.yml`:**
  - Verify `release` job only runs on `github.ref_type == 'tag'` and `needs: test`.
  - Verify `main` ancestry check fails loudly if tagged commit is not on `origin/main`.
  - Verify `scripts/version.sh` ldflags stamping, `CGO_ENABLED=0`, all 6 OS/arch targets (`linux`, `darwin`, `windows` × `amd64`, `arm64`), archive naming, `checksums.txt`, and `gh release create` (`--verify-tag`, `--prerelease` handling).
  - Verify `container` job and top-level `permissions`/`concurrency` remain intact.
- [x] **R2. Independent Verification:**
  - Validate YAML syntax and run `env -u SANDBIN_API_KEY make test`.
