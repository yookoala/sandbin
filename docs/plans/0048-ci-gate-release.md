# Plan 0048 — Gate Container Release Workflow on CI Tests

## Status

Implemented (2026-12-04).

## Background

`.github/workflows/ci.yml` and `.github/workflows/release.yml` currently run independently on `push` to `main`, and `ci.yml` does not run on `v*` tag pushes. As a result, a container image could be built and pushed to `ghcr.io` even if tests fail.

## Design

- Add `workflow_call:` trigger to `.github/workflows/ci.yml` while keeping `push: branches: [main]` and `pull_request: branches: [main]`.
- In `.github/workflows/release.yml`:
  - Add a `test` job (`uses: ./.github/workflows/ci.yml`).
  - Add `needs: test` to the `container` job so container build/push only runs if `test` passes.
  - Scope top-level `permissions` to `contents: read` and give `container` `contents: read` + `packages: write`.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` passes (no regressions) and YAML syntax is valid.
- Atomic commits; never push, never tag.
- Implementer and Reviewer are spawned as separate subagents with their own TODO lists.

---

## Implementer Plan & TODO List

- [x] **1. Update `.github/workflows/ci.yml`:**
  - Add `workflow_call:` under `on:`.
- [x] **2. Update `.github/workflows/release.yml`:**
  - Add `test` job calling `./.github/workflows/ci.yml`.
  - Add `needs: test` to `container` job.
  - Scope top-level `permissions` to `contents: read` and move `packages: write` to `container` job (`contents: read` + `packages: write`).
- [x] **3. Validate YAML & run tests:**
  - Validate YAML syntax of both workflow files and run `env -u SANDBIN_API_KEY make test`.

---

## Reviewer Plan & TODO List

- [x] **R1. Review `.github/workflows/ci.yml`:**
  - Confirm `push` (`main`), `pull_request` (`main`), and `workflow_call` triggers are present and existing test steps are unchanged.
- [x] **R2. Review `.github/workflows/release.yml`:**
  - Confirm `test` job calls `./.github/workflows/ci.yml`, `container` has `needs: test`, permissions allow `ci.yml` (`contents: read`) and `container` (`contents: read`, `packages: write`), and `tags:` / `labels:` / `concurrency:` remain intact.
- [x] **R3. Independent Verification:**
  - Validate YAML syntax and run `env -u SANDBIN_API_KEY make test`.
