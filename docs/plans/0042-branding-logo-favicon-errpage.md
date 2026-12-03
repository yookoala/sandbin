# Generic Branding: CSS-Themed Logo, SVG Favicon, and `internal/errpage` — Plan

## Status

Implemented, reviewed, and closed 2026-12-03. Decision record:
`docs/decisions/0038-branding-logo-favicon-errpage.md`. `internal/errpage` landed in commit
`fd68407` ("feat(errpage): add embedded CSS-classed error icons and 404 templates"), and logo CSS
theming, `/favicon.svg`, and server wiring landed in commit `e0fa9c8` ("feat(branding): CSS-themed
logo, SVG favicon, and errpage 404 wiring"). Independent review: Approved first pass with zero
findings. Full gate `env -u SANDBIN_API_KEY make test` green (`gofmt -l .` empty, `go vet ./...`,
`go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`).
Top-level test counts:
- `cmd/sandbin`: 286 → 287 (+1 `TestFaviconRoute`)
- `cmd/sandbin-client`: 136 (unchanged)
- `internal/errpage`: 5 (new)
- `internal/frontpage`: 18 (unchanged)
- `internal/robots`: 2 (unchanged)
- `internal/version`: 6 (unchanged)

## Goal

Unify Sandbin's visual branding across its own pages (landing, documentation, `.md`/`.ansi`
preview shells, and 404 error pages) in three cohesive pieces:

1. **Class-based CSS theming for the brand logo & retire `sandbin-logo-dark.svg` from rendered
   pages**:
   - `docs/assets/sandbin-logo.svg` binds `.brand-purple` and `.brand-amber` to CSS custom
     properties with light-mode fallbacks (`var(--sandbin-purple, #4E1680)` and
     `var(--sandbin-amber, #EA9B25)`), so standalone SVG viewing stays identical while inlined
     SVGs adapt automatically to `:root[data-theme="dark"]`.
   - Retire the duplicated dark-logo twin (`LogoDark`, `logoDarkInline`, `prefixLogoIDs`,
     `.logo-dark` CSS rules) from all rendered HTML pages (landing, docs, previews).
   - Keep `docs/assets/sandbin-logo-dark.svg`, `sandbin.LogoDarkSVG`, and the
     `/docs/assets/sandbin-logo-dark.svg` static asset route intact for external/standalone dark
     contexts (e.g., READMEs or direct links).

2. **Square SVG favicon configured for Sandbin's own pages**:
   - Add `docs/assets/sandbin-favicon.svg`: a 1:1 square (`viewBox="216 220 558 558"`) crop of
     Sandbin's bucket/sand/browser/shovel mark without the `"Sandbin"` wordmark text, with
     `.brand-purple` / `.brand-amber` CSS custom properties plus
     `@media (prefers-color-scheme: dark)` (`#E2C2FF`) so browser tabs adapt automatically to
     light and dark chrome.
   - Embed it as `sandbin.FaviconSVG` in `skill.go`.
   - Serve `GET` and `HEAD` `/favicon.svg` from `cmd/sandbin/handlers.go` with
     `Content-Type: image/svg+xml` (and `405 Method Not Allowed` for other methods, matching
     `/robots.txt` — `"favicon.svg"` contains a dot and can never shadow an eight-hex bin hash).
   - Add `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` to `<head>` on Sandbin's
     own pages: landing (`internal/frontpage/front.html`), docs & `.md`/`.ansi` previews
     (`cmd/sandbin/docs.go` `docShell`), and the 404 error pages (`internal/errpage/404-*.html`).
   - Keep bin directory listings (`renderListing`) and author-uploaded bin HTML untouched.

3. **Dedicated `internal/errpage` package with 5 CSS-classed SVG icons and 3 simplified 404
   templates**:
   - Embed all 5 cute 2-color SVG icons under `internal/errpage/`:
     - `icon-dug-hole.svg`
     - `icon-empty-bucket.svg`
     - `icon-tipped-bucket.svg`
     - `icon-hiding-mascot.svg`
     - `icon-melted-sandcastle.svg`
   - Every icon uses pure color-only CSS classes with `var(--sandbin-*, fallback)` defaults
     (`.icon-purple`, `.icon-amber`, `.icon-purple-stroke`, `.icon-amber-stroke`), keeping
     geometry attributes (`stroke-width`, `stroke-dasharray`, `stroke-linecap`, `stroke-linejoin`)
     on the SVG elements themselves, and uniquely prefixed mask/clip/group IDs (`icon-<name>-*`).
   - Embed 3 simplified, self-contained HTML templates (no `<header>`, no `<footer>`, no external
     CDN/font requests — clean full-viewport centered hero sharing `BrandCSS` variables,
     `ThemeJS`, and the `/favicon.svg` link):
     - `internal/errpage/404-bin-not-found.html` — uses `icon-dug-hole.svg`,
       `<h1>404 Not Found</h1>`, `<p class="tagline">bin not found</p>`, helpful note, actions:
       **Back to the home page** (`/`) + **Browse documentation** (`/docs`).
     - `internal/errpage/404-bin-content-not-found.html` — uses `icon-empty-bucket.svg`,
       `<h1>404 Not Found</h1>`, `<p class="tagline">bin content not found</p>`, helpful note,
       actions: **Open bin home** (`/{{.BinHash}}/` when `BinHash != ""`) + **Back to the home
       page** (`/`).
     - `internal/errpage/404-page-not-found.html` — uses `icon-tipped-bucket.svg`,
       `<h1>404 Not Found</h1>`, `<p class="tagline">page not found</p>`, helpful note, actions:
       **Back to the home page** (`/`) + **Browse documentation** (`/docs`).
   - Wire `cmd/sandbin/handlers.go` and `cmd/sandbin/docs.go` to render 404s through
     `internal/errpage` (passing `BinHash: hash` on `bin content not found`), replacing the old
     `notFoundPage` / `nf*` `docShell` wrappers.

## Global Constraints

- Gate: `env -u SANDBIN_API_KEY make test` — `gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`.
- No new external dependencies; no external CDN requests (e.g., no `fonts.googleapis.com` links)
  in any HTML template.
- Existing 404 dispatch matrix unchanged:
  - Missing 8-lowercase-hex bin (`/{hash}` or `/{hash}/{sub}`) → 404 `bin not found`
  - Missing path inside an existing bin (when bin has no `404.html`) → 404 `bin content not found`
  - Bin's own root `404.html` still beats the pretty page byte-for-byte
  - Anything else (including near-miss hashes 7/9/upper/non-hex and unknown `/docs/...`) → 404
    `page not found`
  - `PUT`/`DELETE` keep JSON envelopes; non-GET methods outside `/api` keep plain 404/405/400;
    301 trailing-slash redirect on existing bins untouched.
- `renderListing`, `/api/` routes, `openapi.json`, `cmd/sandbin-client/`, `internal/robots`,
  `internal/version`, and stored user HTML remain untouched.
- `docs/assets/sandbin-logo-dark.svg` and `/docs/assets/sandbin-logo-dark.svg` remain intact for
  standalone/external callers; only rendered HTML pages stop using the dark twin.
- Atomic commits; never push, never tag.

## File Structure

### New files
- `docs/assets/sandbin-favicon.svg` — 1:1 square SVG favicon mark with light/dark `@media` and
  CSS variable support.
- `internal/errpage/icon-dug-hole.svg`
- `internal/errpage/icon-empty-bucket.svg`
- `internal/errpage/icon-tipped-bucket.svg`
- `internal/errpage/icon-hiding-mascot.svg`
- `internal/errpage/icon-melted-sandcastle.svg`
- `internal/errpage/404-bin-not-found.html`
- `internal/errpage/404-bin-content-not-found.html`
- `internal/errpage/404-page-not-found.html`
- `internal/errpage/errpage.go`
- `internal/errpage/errpage_test.go`
- `docs/decisions/0038-branding-logo-favicon-errpage.md` (recorded on close)

### Modified files
- `docs/assets/sandbin-logo.svg` — use `var(--sandbin-purple, #4E1680)` and
  `var(--sandbin-amber, #EA9B25)` in `<style>`.
- `skill.go` — add `//go:embed docs/assets/sandbin-favicon.svg` `var FaviconSVG string`.
- `internal/frontpage/frontpage.go` — remove `LogoDark` from `Data` and doc comments.
- `internal/frontpage/front.html` — remove dark logo twin wrapper; add
  `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` in `<head>`.
- `internal/frontpage/frontpage_test.go` — update logo/dark-theme tests (single logo wrapper, no
  `logo-dark`) and add favicon link assertion.
- `cmd/sandbin/docs.go` — remove `logoDarkInline`, `prefixLogoIDs`, `.logo-dark` CSS rules, and
  old `notFoundPage` / `nf*` vars; simplify `logoBlock` to emit only `sandbin.LogoSVG`; add
  `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` in `docShell`; update unknown
  `/docs/...` tail to use `s.writePageNotFound`.
- `cmd/sandbin/handlers.go` — serve `GET`/`HEAD` `/favicon.svg` (`image/svg+xml`, `405` on other
  methods); remove `LogoDark` from `renderFrontPage`; replace `writeNotFoundPage` /
  `notFoundPageForSegment` with `internal/errpage` helpers passing `BinHash: hash` for
  `bin content not found`.
- `cmd/sandbin/docs_test.go` — update wordmark/dark-theme/404 tests and add favicon assertions on
  docs pages.
- `cmd/sandbin/handlers_test.go` — update front page & pretty-404 assertions (no `logo-dark`, no
  header/footer on 404s, inline SVG icon + favicon + theme script + `"Open bin home"` link on
  `bin content not found`), and add `TestFaviconRoute` covering `GET`, `HEAD`, `Content-Type`,
  byte equality with repo file, and `405` on non-GET/HEAD methods.

## Reference Source for the 5 Approved SVG Icons

The 5 pre-verified, user-approved SVG icon files (with exact `.icon-purple`, `.icon-amber`,
`.icon-purple-stroke`, `.icon-amber-stroke` classes and unique `icon-<name>-*` IDs) already exist
in scratch space at:
`/home/koala/.gemini/antigravity-cli/brain/bc83c13f-4f9a-49ab-8cb6-884f8f0594aa/scratch/errpage-preview/icon-*.svg`
Copy them verbatim into `internal/errpage/` so the implemented icons match the approved Sandbin
preview byte-for-byte.

---

## Implementer Plan

### Implementer TODO

- [x] **Part 1 — Class-based CSS logo theming & retire `sandbin-logo-dark.svg` from rendered pages**:
  - [x] Update `docs/assets/sandbin-logo.svg` `<style>` to use
    `.brand-purple { fill: var(--sandbin-purple, #4E1680); }` and
    `.brand-amber { fill: var(--sandbin-amber, #EA9B25); }`.
  - [x] Remove `LogoDark` from `internal/frontpage/frontpage.go` (`Data` struct and doc comments)
    and remove `<div class="wordmark wordmark-hero logo-dark">{{.LogoDark}}</div>` from
    `internal/frontpage/front.html`.
  - [x] Update `internal/frontpage/frontpage_test.go` so tests verify a single hero logo wrapper,
    no `logo-dark` twin, and keep dark-theme script + footer toggle checks intact.
  - [x] Update `cmd/sandbin/docs.go`: remove `logoDarkInline`, `prefixLogoIDs`, and `.logo-dark`
    CSS rules from `brandCSS`; simplify `logoBlock(class)` to emit only
    `"<div class=\"" + class + "\">" + sandbin.LogoSVG + "</div>"`.
  - [x] Update `cmd/sandbin/handlers.go`: remove `LogoDark` from `renderFrontPage`.
  - [x] Update `cmd/sandbin/docs_test.go` and `cmd/sandbin/handlers_test.go`: assert single inline
    `sandbin.LogoSVG` using `var(--sandbin-purple, #4E1680)`, assert rendered pages do NOT carry
    `logo-dark` or `sandbin.LogoDarkSVG`, while keeping `TestDocsLogoRouteServesEmbeddedBytes`'s
    route check for `/docs/assets/sandbin-logo-dark.svg`.
- [x] **Part 2 — Square SVG favicon**:
  - [x] Create `docs/assets/sandbin-favicon.svg` from `docs/assets/sandbin-logo.svg` with
    `viewBox="216 220 558 558"`, removing `#brand-wordmark`, and using:
    ```css
    .brand-purple { fill: var(--sandbin-purple, #4E1680); }
    .brand-amber { fill: var(--sandbin-amber, #EA9B25); }
    @media (prefers-color-scheme: dark) {
      .brand-purple { fill: var(--sandbin-purple, #E2C2FF); }
    }
    ```
  - [x] Embed `FaviconSVG` in `skill.go` (`//go:embed docs/assets/sandbin-favicon.svg`).
  - [x] Serve `GET` and `HEAD` `/favicon.svg` in `cmd/sandbin/handlers.go` (`Content-Type:
    image/svg+xml`, `405 Method Not Allowed` for other methods, beside `/robots.txt`).
  - [x] Add `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` in `<head>` of
    `internal/frontpage/front.html` and `cmd/sandbin/docs.go` (`docShell`).
  - [x] Add tests:
    - `TestFaviconRoute` in `cmd/sandbin/handlers_test.go` (GET 200, `image/svg+xml`, byte-equal
      to `docs/assets/sandbin-favicon.svg`, `sandbin.FaviconSVG` matches repo file, HEAD 200,
      POST/PUT/DELETE/PATCH/OPTIONS 405).
    - Favicon `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` assertions in
      `internal/frontpage/frontpage_test.go`, `cmd/sandbin/handlers_test.go` (`TestFrontPageAtRoot`),
      and `cmd/sandbin/docs_test.go` (docs hub, member pages, and `.md`/`.ansi` previews).
- [x] **Part 3 — `internal/errpage` package & wiring**:
  - [x] Copy all 5 approved SVG icons verbatim from
    `/home/koala/.gemini/antigravity-cli/brain/bc83c13f-4f9a-49ab-8cb6-884f8f0594aa/scratch/errpage-preview/icon-*.svg`
    into `internal/errpage/`.
  - [x] Create the 3 self-contained embedded HTML templates in `internal/errpage/`:
    - `404-bin-not-found.html`
    - `404-bin-content-not-found.html`
    - `404-page-not-found.html`
    Each has:
    - `<!doctype html>`, `<meta charset="utf-8">`, viewport, `<title>404 Not Found</title>`,
      `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`, `<style>{{.BrandCSS}}…</style>`
      (with centered headerless/footerless error-hero CSS), `<script>{{.ThemeJS}}</script>`.
    - **No** `<header>`, **no** `<footer>`, **no** external Google Fonts or CDN links.
    - Inline cute SVG icon (`.Icon`), `<h1>404 Not Found</h1>`, `<p class="tagline">…</p>`,
      concise friendly note, and action buttons:
      - `bin not found`: **Back to the home page** (`/`) + **Browse documentation** (`/docs`)
      - `bin content not found`: **Open bin home** (`/{{.BinHash}}/` when `{{.BinHash}}` is
        non-empty) + **Back to the home page** (`/`)
      - `page not found`: **Back to the home page** (`/`) + **Browse documentation** (`/docs`)
  - [x] Create `internal/errpage/errpage.go` embedding all 5 SVGs and 3 HTML templates with
    `template.Must` init parsing, exporting the 5 SVG vars, `Data{BrandCSS, ThemeJS, BinHash}`,
    and `RenderBinNotFound`, `RenderBinContentNotFound`, `RenderPageNotFound`.
  - [x] Create `internal/errpage/errpage_test.go` covering:
    - All 5 embedded SVG icons exist, have `<svg`, use `var(--sandbin-purple, #4E1680)` /
      `var(--sandbin-amber, #EA9B25)` via `.icon-purple`/`.icon-amber` (and stroke classes where
      used), and have disjoint/prefixed `id="` values.
    - All 3 renderers produce valid standalone HTML with doctype, favicon link, `BrandCSS`,
      `ThemeJS`, exact paired SVG icon, `<h1>404 Not Found</h1>`, exact `<p class="tagline">`,
      no `<header`, no `<footer`, no `{{` leftover tokens, and no external `fonts.googleapis.com`
      URLs.
    - `RenderBinContentNotFound` with `BinHash: "a1b2c3d4"` renders
      `href="/a1b2c3d4/">Open bin home</a>`, and with `BinHash: ""` omits the bin-home button
      cleanly without a broken link.
  - [x] Wire `internal/errpage` into `cmd/sandbin/handlers.go` and `cmd/sandbin/docs.go`:
    - Remove old `notFoundPage`, `nfBinNotFound`, `nfBinContentNotFound`, `nfPageNotFound` from
      `cmd/sandbin/docs.go`.
    - Add clean render helpers on `*server` (`writeBinNotFound`, `writeBinContentNotFound`,
      `writePageNotFound`, `writeNotFoundForSegment`) writing `404` + `text/html; charset=utf-8`
      from `internal/errpage` with `BrandCSS: brandCSS`, `ThemeJS: themeScript`, and `BinHash`
      for `bin content not found`.
  - [x] Update `cmd/sandbin/handlers_test.go` (`checkPrettyNotFoundPage`, `TestPrettyNotFoundPages`)
    and `cmd/sandbin/docs_test.go` (`TestNotFoundPages...`):
    - Verify simplified headerless/footerless 404 pages (no `<header`, no `<footer`, no
      breadcrumb), favicon link, `BrandCSS`, `ThemeJS`, distinct inline SVG icons per cause, and
      `href="/<hash>/">Open bin home</a>` on `bin content not found`.
    - Verify bin's own `404.html` fallback still beats the pretty page.
- [x] Run full gate: `env -u SANDBIN_API_KEY make test` (`gofmt -l .` empty, `go vet ./...`,
  `go build ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...`).
- [x] Do NOT run `git commit` (coordinator will inspect and make atomic commits after review).

---

## Reviewer Plan

### Reviewer TODO

- [x] Inspect `git status` and `git diff` against File Structure: verify no unintended files were
  modified (`openapi.json`, `cmd/sandbin-client/`, `renderListing`, `internal/robots`,
  `internal/version` untouched; `docs/assets/sandbin-logo-dark.svg` still intact).
- [x] Audit `docs/assets/sandbin-logo.svg` and rendered pages:
  - `.brand-purple` uses `var(--sandbin-purple, #4E1680)` and `.brand-amber` uses
    `var(--sandbin-amber, #EA9B25)`.
  - Zero rendered pages (`/` landing, `/docs/*`, `.md`/`.ansi` previews, 404s) emit `logo-dark`
    or `sandbin.LogoDarkSVG`.
  - `docs/assets/sandbin-logo-dark.svg` and `/docs/assets/sandbin-logo-dark.svg` still serve
    intact.
- [x] Audit `docs/assets/sandbin-favicon.svg` and favicon wiring:
  - Square `viewBox="216 220 558 558"`, no wordmark text, supports both CSS variables and
    `@media (prefers-color-scheme: dark)` (`#E2C2FF`).
  - `GET` and `HEAD` `/favicon.svg` return `200` + `image/svg+xml` + exact repo bytes; other
    methods return `405`.
  - Landing, docs, `.md`/`.ansi` previews, and all 3 404 pages include
    `<link rel="icon" type="image/svg+xml" href="/favicon.svg">` in `<head>`.
- [x] Audit `internal/errpage`:
  - All 5 SVG files match the approved designs, use pure color-only classes (`.icon-purple`,
    `.icon-amber`, `.icon-purple-stroke`, `.icon-amber-stroke`) with `var(--sandbin-*, fallback)`,
    keep stroke geometry on elements, and have collision-free `id="` prefixes.
  - All 3 HTML templates have NO `<header>`, NO `<footer>`, NO external CDN/font URLs, carry
    favicon + `BrandCSS` + `ThemeJS` + inline SVG icon + `<h1>404 Not Found</h1>` + exact
    `<p class="tagline">`.
  - `404-bin-content-not-found.html` renders `"Open bin home"` pointing to `/<hash>/` (escaped/safe
    8-hex hash) and omits the button gracefully if `BinHash == ""`.
  - `cmd/sandbin` passes the real bin hash in `serveBinNotFound` and preserves the entire 404
    matrix (including bin `404.html` fallback precedence, near-miss hashes, PUT/DELETE JSON
    envelopes, and plain non-GET answers).
- [x] Independently run the full gate: `env -u SANDBIN_API_KEY make test` and confirm all packages
  (including new `internal/errpage`) pass with zero warnings, zero race issues, and clean `gofmt`.
- [x] Report verdict: Approved or Needs work, with concrete findings if any.
