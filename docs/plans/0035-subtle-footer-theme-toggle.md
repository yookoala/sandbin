# Plan 0035 — Subtle footer theme toggle, 3-way cycle, dark logo fix

## What the user asked

1. The theme toggle in the top icon nav is too prominent. Move it to the right-most corner of the footer.
2. The toggle should cycle three states: auto → light → dark → auto. Default is auto.
3. The highlighted toggle reads light-purple on light-grey (it renders with the browser's default
   `<button>` face, which stays light grey in dark mode). It must look fine in both themes.
4. The dark-theme logo renders wrong in dark mode. Reproduced: with both logo twins inline (as every
   page serves them), the dark twin's `mask="url(#…)"` / `clip-path="url(#…)"` references resolve to
   the *first* matching id in the document — the hidden light logo's defs — so its cutout masks are
   dropped and the browser-window area renders as a solid amber blob. The dark logo file itself is
   correct and byte-exactly embedded; the id collision between the two inline copies is the bug.

## Changes

### cmd/sandbin/docs.go

**brandCSS:**
- In the `:root{…}` rule add `color-scheme:light`; in the `:root[data-theme="dark"]{…}` rule add
  `color-scheme:dark`, so native button/input/scrollbar painting follows the theme.
- On `.icon-link{…}` add `background:none;` (kills the UA ButtonFace chip on the button).
- On `.site-footer{…}` append `position:relative` (keeps the pinned center-aligned text).
- Replace the two theme icon rules with choice-based ones:
  ```
  .theme-sun,.theme-moon{display:none}
  :root[data-theme-choice="light"] .theme-sun{display:block}
  :root[data-theme-choice="dark"] .theme-moon{display:block}
  ```
  (`.theme-auto` is visible by default.)
- After them, style the footer toggle, subtle by construction:
  ```
  .site-footer .theme-toggle{position:absolute;right:0;top:50%;transform:translateY(-50%);
  width:1.6rem;height:1.6rem;color:var(--sb-faint)}
  .site-footer .theme-toggle:hover,.site-footer .theme-toggle:focus-visible{color:var(--sandbin-amber)}
  ```

**themeScript:** three-state cycle, `data-theme-choice` on the document element names the choice
(auto/light/dark), `data-theme` keeps naming the resolved theme so all existing dark rules stay.
```js
(function () {
  var c = null;
  try { c = localStorage.getItem("sandbin-theme"); } catch (e) {}
  applyThemeChoice(c === "light" || c === "dark" ? c : "auto");
})();
function applyThemeChoice(choice) {
  var dark = choice === "dark" || (choice === "auto" && window.matchMedia &&
    window.matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
  document.documentElement.setAttribute("data-theme-choice", choice);
}
function sandbinToggleTheme() {
  var next = document.documentElement.getAttribute("data-theme-choice") === "light" ? "dark" :
    document.documentElement.getAttribute("data-theme-choice") === "dark" ? "auto" : "light";
  applyThemeChoice(next);
  try { localStorage.setItem("sandbin-theme", next); } catch (e) {}
}
```
Values already stored as "light"/"dark" keep working; anything else (including old servers'
"auto") resolves to auto.

**themeToggleButton:** one button, three icons — monitor (auto, visible by default), sun, moon:
`<button type="button" class="icon-link theme-toggle" title="cycle theme: auto, light, dark"
aria-label="Cycle theme: auto, light, or dark" onclick="sandbinToggleTheme()">` plus
`<svg class="theme-auto" …monitor: rect 20x14 x2 y3 rx2 + stand lines 8,21–16,21 and 12,17–12,21 …>`
and the existing sun and moon svgs (classes `theme-sun`, `theme-moon`, same viewBox/stroke attrs).

**docHead:** drop `themeToggleButton` from the nav (last WriteString of the nav).

**docShell:** footer line becomes
`"<footer class=\"site-footer\">Powered by Sandbin | version: " + version.String() + themeToggleButton + "</footer>\n"`.

**Dark logo id collision:** add near `logoBlock`:
```go
// logoDarkInline is the dark wordmark with every id in it — and every url(#…) that points at
// one — prefixed: every page inlines the light logo first and the dark twin beside it, and the
// two files name their masks, clips, and groups alike, so url(#…) binds the visible dark twin to
// the hidden light logo's defs and its cutout masks are dropped. The prefix gives the twin its
// own names; the /docs/assets route still serves the repo file raw.
var logoDarkInline = prefixLogoIDs(sandbin.LogoDarkSVG)

func prefixLogoIDs(svg string) string {
	svg = strings.ReplaceAll(svg, `id="`, `id="logo-dark-`)
	return strings.ReplaceAll(svg, `url(#`, `url(#logo-dark-`)
}
```
`logoBlock`'s dark twin uses `logoDarkInline`. (The dark SVG has no `href="#…"` references — only
the five `url(#…)` mask/clip references, all covered by the two replacements.)

### cmd/sandbin/handlers.go

`renderFrontPage` passes `LogoDark: logoDarkInline` (was `sandbin.LogoDarkSVG`). The
`/docs/assets/sandbin-logo-dark.svg` route keeps serving `sandbin.LogoDarkSVG` raw.

### internal/frontpage/front.html

- Delete the toggle `<button …>` line from the `<nav class="icon-nav">`.
- The footer line becomes `<footer class="site-footer">Powered by Sandbin | version: {{.Version}}`
  followed by the same three-icon button markup as `themeToggleButton`, then `</footer>`.

### Tests

- cmd/sandbin/docs_test.go
  - TestDocsPagesCarryTheDarkTheme: the toggle check becomes "the footer carries the toggle
    button" — require `theme-toggle` to appear after `<footer class="site-footer">`; update the
    comment.
  - The inline-logo test (~line 187) checks the dark twin against `logoDarkInline`, not
    `sandbin.LogoDarkSVG` (still same package). Keep the byte-equal checks of the
    `/docs/assets/sandbin-logo-dark.svg` route and `sandbin.LogoDarkSVG` unchanged.
  - TestDocsPagesFillTheViewportAndEndInFooter: pinned `.site-footer{…}` string gains
    `;position:relative`; the pinned footer string drops its trailing `</footer>\n` (the button now
    sits between the version text and the closer), so pin it up to `version: " + version.String()`.
- cmd/sandbin/handlers_test.go: update the comment at ~line 301 ("in the nav" → "in the footer");
  the string checks pass as they are.
- internal/frontpage/frontpage_test.go:
  - The toggle check moves from the header block to the footer: require `theme-toggle` after
    `<footer class="site-footer">` (keep the dark-twin-in-header count check).
  - `TestRenderCarriesThePoweredByFooter`: the exact footer string drops its trailing `</footer>`
    (pin `</main>\n<footer class="site-footer">Powered by Sandbin | version: v9.9.9-test`).

## Verification

`go test ./...` green; then serve the landing and a docs page, screenshot in dark mode: the footer
carries a small muted toggle, clicking cycles the footer icon monitor → sun → moon, the logo swaps
between the calibrated twins with intact window cutouts, and the toggle chip is never a light-grey
box in dark mode.

## Verification

- `go test ./...` green (all packages), `go vet` clean.
- Reviewer subagent: no blocking findings. Implementer deviations both upheld: an extra rule
  hides `.theme-auto` once a choice is set (the plan's own rules left the monitor stacked with
  the sun/moon), and the footer-toggle checks search from the footer opener because brandCSS
  itself names `theme-toggle` in the `<head>`.
- Found by live-browser verification beyond the plan:
  - F1 (pre-existing): `.icon-link svg{display:block}` outranked the plain-class hide rules,
    so every toggle showed all its icons at once. The hide rule became `svg.theme-sun,
    svg.theme-moon` (equal specificity, later in the sheet); browser check now shows exactly
    one icon per state — monitor in auto, sun in light, moon in dark.
  - F2 (reviewer nit): at a 360px viewport the centered footer text ran under the toggle
    (text edge 344 vs button left 318). `.site-footer` padding is now `1.2rem 2rem 0 1rem`;
    re-measured 282.7 vs 318.4, clear.
- Browser proof (chromium, landing + docs, 360px and desktop): cycle auto→light→dark→auto with
  localStorage persistence; old stored "light"/"dark" still resolve; dark logo twin renders with
  intact browser-window cutouts, matching the dark SVG alone; no light-grey UA button chip in
  dark mode; footer toggle on landing, docs, and 404 shells; no toggle left in the top nav
  (negative assertions added to both suites after review).
- Cleanup: scratch servers on ports 8894–8899 stopped and refusing; stray `front.html` and
  `.page-head` droppings removed from the repo root.
