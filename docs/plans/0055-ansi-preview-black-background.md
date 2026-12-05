# Plan 0055: Set Black Terminal Background for `.ansi` Previews

## Goal

Give `.ansi` previews a black terminal background (`#000`) with legible default light foreground (`#e5e5e5`) in both the bare `?theme=false` / `?theme=0` mode (`bareANSICSS`) and the normal branded preview shell (`brandCSS`), so terminal colors designed for dark terminal backgrounds render clearly.

## Design

1. **`cmd/sandbin-server/docs.go`**:
   - Update `bareANSICSS` to set black background and light default foreground on `body` (and inherited by `pre.ansi`):
     ```go
     const bareANSICSS = "body{margin:0;background:#000;color:#e5e5e5}\npre.ansi{margin:0;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;line-height:1.25}\n"
     ```
   - Add `pre.ansi{background:#000;color:#e5e5e5}` in `brandCSS` (right after the `pre{...}` rule) so normal `.ansi` previews also render on a black background regardless of light/dark site theme.
2. **Tests (`cmd/sandbin-server/handlers_test.go`)**:
   - In `TestANSIFileIsRendered`, assert that the rendered page includes `pre.ansi{background:#000;color:#e5e5e5}`.
   - In `TestPreviewThemeOff`, `bareANSICSS` is already pinned for `report.ansi`, and explicitly assert `background:#000;color:#e5e5e5` is present in bare `.ansi` output while `.md` bare output remains `<style>`-free.

---

## Implementer Plan & TODO List

- [x] Update `TestANSIFileIsRendered` and `TestPreviewThemeOff` in `cmd/sandbin-server/handlers_test.go` to require `background:#000;color:#e5e5e5` on both normal and bare `.ansi` previews; run `go test ./cmd/sandbin-server -run "TestANSIFileIsRendered|TestPreviewThemeOff"` to confirm red phase.
- [x] Update `bareANSICSS` and `brandCSS` in `cmd/sandbin-server/docs.go` to set `background:#000;color:#e5e5e5` for `.ansi` previews.
- [x] Run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` and confirm all tests pass.
- [x] Check off Implementer TODO items in `docs/plans/0055-ansi-preview-black-background.md`.

---

## Reviewer Plan & TODO List

- [x] Inspect `git diff` across `cmd/sandbin-server/docs.go` and `cmd/sandbin-server/handlers_test.go`.
- [x] Verify both normal (`brandCSS`) and bare (`bareANSICSS`) `.ansi` previews have black background (`#000`) and light default foreground (`#e5e5e5`), while `.md` bare previews remain `<style>`-free and regular `<pre>` blocks in docs/markdown keep their existing styling.
- [x] Independently run `gofmt -l .`, `go vet ./...`, and `go test -count=1 ./...` and confirm all pass.
- [x] Check off Reviewer TODO items in `docs/plans/0055-ansi-preview-black-background.md`.
