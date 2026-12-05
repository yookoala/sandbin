# Plan 0052: Fix ANSI Preview CSI Parsing and Truecolor SGR Support

## Root Cause

In v0.8.3, `.ansi` files such as `option-b.ansi` using 24-bit truecolor sequences (e.g. `\x1b[1;38;2;94,234,212m`, `\x1b[48;2;28,30,36m`) rendered broken raw escape fragments (`234,212m`, `30,36m`, ...) inside `<pre class="ansi">` with no colors applied.

Three interacting bugs in `cmd/sandbin-server/ansi.go` caused this:

1. **Incomplete CSI scanning in `parseANSI`**: `parseANSI` only scanned digits (`0-9`) and `;` after `ESC [`. Any CSI sequence containing other valid parameter/intermediate bytes (`0x20..0x3F`, such as `,` in comma-separated RGB, `:` in ITU T.416 colon-separated SGR, or `?` in private-mode sequences like `\x1b[?25l`) stopped early, skipped only one byte, and leaked the remainder of the sequence as literal text in the `<pre>`.
2. **Missing 24-bit truecolor SGR support (`38;2` / `48;2`)**: `applySGR` only handled 256-color `38;5;N` / `48;5;N`. Standard truecolor (`38;2;R;G;B` / `48;2;R;G;B`), comma-separated RGB (`38;2;R,G,B` / `48;2;R,G,B`), and colon-separated ITU T.416 forms (`38:5:N`, `38:2:R:G:B`, `38:2::R:G:B`, and `48:...` equivalents) were not parsed. Worse, unconsumed `38;2;R;G;B` parameters fell through to the main loop where `2` was misread as `faint` and `0` as `reset`.
3. **Over-broad reset on non-integer SGR parameters and missing bright backgrounds (`100..107`)**: `applySGR` reset the entire style on any `strconv.Atoi` error instead of only empty parameters (`""`), and omitted bright background colors `100..107`.

## Design

1. **`parseANSI` (ECMA-48 CSI scanning)**:
   - After `ESC [`, scan parameter/intermediate bytes in `0x20..0x3F`.
   - If the following byte is a final byte in `0x40..0x7E`, apply SGR when it is `'m'` and consume the final byte.
   - If truncated or interrupted by a non-final byte (e.g. EOF, `\n`, or another `ESC`), do not swallow that byte.
2. **`applySGR` (Truecolor, colon/comma subparams, bright backgrounds, safe error handling)**:
   - Treat empty parameter (`""`) as reset (`0`), and ignore unrecognized non-integer parameters instead of resetting style.
   - Support bright background colors `100..107` (`xtermColor(n - 100 + 8)`).
   - Support 24-bit truecolor foreground (`38`) and background (`48`) in all common forms:
     - Semicolon-separated: `38;2;R;G;B` / `48;2;R;G;B`
     - Comma-separated RGB: `38;2;R,G,B` / `48;2;R,G,B`
     - Colon-separated ITU T.416: `38:5:N`, `38:2:R:G:B`, `38:2:CS:R:G:B` (including empty colorspace `38:2::R:G:B`) and `48:...` equivalents.
   - Validate RGB channel values are within `0..255` and always consume the `38;2` / `48;2` sub-parameters so malformed/truncated sequences never leak into subsequent SGR interpretation.
3. **TDD**:
   - Write failing unit tests in `cmd/sandbin-server/ansi_test.go` covering truecolor (semicolon, comma, colon with and without colorspace ID), combined attributes + truecolor (`\x1b[1;38;2;94,234,212m`), bright backgrounds (`100..107`), private-mode CSI sequences (`\x1b[?25l`), malformed/out-of-range/truncated CSI and truecolor sequences, and a regression test matching `option-b.ansi`'s exact escape patterns.
   - Implement the fix in `cmd/sandbin-server/ansi.go` until all tests pass.

---

## Implementer Plan & TODO List

- [x] Write failing TDD tests in `cmd/sandbin-server/ansi_test.go` covering:
  - Truecolor fg/bg: semicolon (`38;2;R;G;B`, `48;2;R;G;B`), comma (`38;2;R,G,B`, `48;2;R,G,B`), colon (`38:2:R:G:B`, `38:2::R:G:B`, `38:5:N`, `48:...`).
  - Combined bold + truecolor (`\x1b[1;38;2;94,234,212m`) and multi-line `option-b.ansi`-style snippet.
  - Bright background colors (`100..107`).
  - Non-SGR CSI sequences with private/intermediate bytes (`\x1b[?25l`, `\x1b[?1049h`) and malformed/truncated CSI sequences (`\x1b[31`, `\x1b[31\nnext`, `\x1b[38;2;300;0;1m`).
- [x] Run `go test ./cmd/sandbin-server -run TestANSI` and confirm the new tests fail as expected.
- [x] Update `parseANSI` and `applySGR` in `cmd/sandbin-server/ansi.go` to fix CSI scanning, add truecolor & colon/comma subparameter support, add bright backgrounds `100..107`, and only reset on empty parameters.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` to verify all tests pass without regressions.
- [x] Update Implementer TODO checkboxes in `docs/plans/0052-ansi-truecolor-and-csi-parsing.md`.

---

## Reviewer Plan & TODO List

- [x] Inspect the diff in `cmd/sandbin-server/ansi.go` and `cmd/sandbin-server/ansi_test.go` for correctness, edge cases, and adherence to repo conventions.
- [x] Verify CSI parsing handles parameter/intermediate/final bytes safely without panics, infinite loops, or swallowing newlines/subsequent escapes on malformed input.
- [x] Verify truecolor (`38;2`, `48;2` with `;`, `,`, and `:` separators), 256-color (`38;5`, `48;5`, `38:5`, `48:5`), bright backgrounds (`100..107`), HTML escaping, and linear-time performance are all preserved and tested.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` independently and confirm all pass.
- [x] Update Reviewer TODO checkboxes in `docs/plans/0052-ansi-truecolor-and-csi-parsing.md`.
