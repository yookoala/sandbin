# Plan 0036 — Markdown/ANSI preview shells in the bin, raw opt-out

## What the user asked

1. A bin file with extension `.md` or `.ansi` answers GET as a rendered HTML page inside the
   sandbin branded shell (the docs-page header/footer family), not bare bytes/bare `<pre>`.
2. Each preview page carries a toolbar: a **Download** link to the same path with `?raw=1`
   (for both kinds), and, for markdown, a **View Raw** button that swaps the rendered view for
   the escaped markdown source (same button toggles back to View Rendered).
3. `?raw=1` or `?raw=true` on the GET serves the stored bytes untouched with
   `Content-Disposition: attachment` — the Download link's target. `?raw`, `?raw=0`, `?raw=false`
   and any other value do NOT opt out (unlike the PUT-side archive flag, which the GET-side
   check deliberately does not copy).

## Changes

### cmd/sandbin/docs.go

Next to `renderUsageDoc`, add:

```go
// renderMarkdownPreview renders one bin file's markdown with the docs' engine but none of
// the docs' passes: no H1 requirement, no heading ids, no link rewriting — a relative link
// inside a bin file belongs to the bin, and inline HTML is the author's, same as their .html.
func renderMarkdownPreview(raw []byte) string {
	p := parser.NewWithExtensions(docExtensions)
	return string(markdown.Render(p.Parse(raw), mdhtml.NewRenderer(mdhtml.RendererOptions{Flags: mdhtml.FlagsNone})))
}
```

brandCSS gains (near the `.copy` rules):

```css
.preview-bar{display:flex;gap:0.6rem;margin:1.2rem 0 0.8rem}
.preview-bar a{text-decoration:none}
```

`docCopyJS`'s wrapping selector becomes `main pre:not(.preview-raw)` — the View Raw pane stays
out of the copy-button pass (its rect is unmeasurable while hidden). Update any test pinning
that selector.

### cmd/sandbin/handlers.go

In `getFile`, replace the `.ansi` branch with a preview branch:

```go
// A .md or .ansi file is a preview: rendered into the branded shell (no breadcrumb — a bin
// page is not under the Documentation), with a Download link to the raw bytes and, for
// markdown, a View Raw toggle. ?raw=1 or ?raw=true answers the stored bytes untouched
// instead — that link's target. shortcut: only these two extensions preview; a log-shaped
// .txt with escape codes stays plain.
```

Behavior:
- Compute `sub`'s base name once (`path.Base(sub)`); title it (docShell escapes it).
- Raw case (`r.URL.Query().Get("raw")` equals `"1"`, case-Insensitive `"true"`):
  `Content-Type: text/plain; charset=utf-8` (via `contentType` for .md; .ansi falls through
  contentType's no-NUL branch to text/plain) plus
  `Content-Disposition: attachment; filename*=UTF-8''<url.PathEscape(path.Base(sub))>` and the
  raw bytes. No NUL-byte `.ansi` special-casing beyond what contentType already does.
- Rendered case, markdown: toolbar
  `<div class="preview-bar"><button type="button" class="copy preview-toggle" onclick="sandbinTogglePreview()">View Raw</button><a class="copy" href="?raw=1" download>Download</a></div>`
  then `<div class="preview-rendered">` + renderMarkdownPreview(content) + `</div>` then
  `<pre class="preview-raw" hidden>` + `html.EscapeString(string(content))` + `</pre>`, all
  through `docShell(name, bodyHTML, "")`.
- Rendered case, ANSI: the same bar minus the toggle button, body = the bar + a
  `<div class="preview-rendered">` wrapping the existing `ansiToHTML(string(content))`,
  through `docShell(name, bodyHTML, "")`.
- A tiny inline script on the markdown page only (appended to the body HTML before the shell's
  copy script is fine since docShell puts its own script last):

```html
<script>function sandbinTogglePreview(){var r=document.querySelector(".preview-rendered"),w=document.querySelector(".preview-raw"),b=document.querySelector(".preview-toggle");r.hidden=!r.hidden;w.hidden=!w.hidden;b.textContent=r.hidden?"View Rendered":"View Raw"}</script>
```

Keep the existing `.ansi` Content-Type/rendering shortcut comments truthful (ansi.go itself is
untouched).

### Docs

- `docs/usages/sandbin-api.md`: the GET-a-file section currently says text shapes are
  `text/plain` and only `.ansi` is rendered. Reword: `.md` and `.ansi` answer a rendered
  `text/html` preview shell with Download (and View Raw for markdown); `?raw=1`/`?raw=true`
  answers the stored bytes with `Content-Disposition: attachment`. Keep the curl examples
  working (add a `?raw=1` example).
- Grep `apispec.yaml` / `openapi.json` and their tests for `.ansi`/`.md` GET descriptions and
  update them consistently; regenerate openapi.json from apispec.yaml the way the repo does
  (`openapi-fix.jq` pipeline) if that's how it is built.
- `skills/sandbin-preview/SKILL.md`: "a `.ansi` file comes back rendered as HTML" stays true;
  extend the sentence to mention markdown and `?raw` only if the skill text already promises
  per-extension detail — otherwise leave (name the choice in the verification record).

### Tests (cmd/sandbin)

- Update every existing pin of the bare `<pre class="ansi">` GET response (handlers_test.go and
  any API test) to the shell: status 200, `text/html`, contains the shell head (`<!doctype
  html>`, the brandCSS marker), the Download link `href="?raw=1"`, and the same rendered
  `<pre class="ansi">` body inside the shell. HEAD behavior stays as pinned today.
- New pins:
  - `.md` GET: 200 text/html shell, the rendered markdown present (e.g. `#` → `<h1`),
    `preview-toggle` + `View Raw`, `preview-raw` with the escaped source, `?raw=1` link.
  - `.md?raw=1` and `.md?raw=true`: 200, `text/plain`, body byte-equal to the upload,
    `Content-Disposition: attachment; filename*=UTF-8''<name>`.
  - `.ansi?raw=1`: same shape. `?raw=0` / `?raw=false` / `?raw` bare: still the rendered shell
    for both extensions.
  - A markdown body containing `<script>alert(1)</script>`-style inline HTML passes through
    (author-owns policy) and a `?raw` value check cannot make the shell inject the raw file
    unescaped into the View Raw pane (assert the escaped form).
  - The `.md` relative-link case: a markdown link `other.md` renders to `href="other.md"` —
    not rewritten to GitHub.
- Pin that the preview pages carry NO breadcrumb nav (consistent with the 404 pin).

## Verification

`go test ./...` green, `go vet` clean; live check: upload `notes.md` and `build.ansi`, GET each
(shell + toolbar), GET each with `?raw=1` (attachment), screenshot the markdown page showing
rendered view and View Raw toggling, confirm the ANSI page renders its colors inside the shell.

## Verification

- `go test -count=1 ./...` green (all packages); `go vet ./...` clean; `gofmt -l cmd/sandbin/`
  empty.
- Reviewer subagent: no blocking findings. Checked: the preview branch sits after bin auth and
  the 404 fallback (raw cannot bypass either); HEAD on bin paths was and stays a plain 405;
  the View Raw pane and title are the only places raw bytes enter the shell, both escaped,
  pinned with an inline-`<script>` passthrough test; `cleanPath`'s control-char ban plus
  `url.PathEscape` rule out Content-Disposition header injection; no re-pointed test was
  weakened to vacuous (byte-identity, GET-while-blocked, and delete-survivor claims all
  survive via `?raw=1`); `renderMarkdownPreview` shares only `docExtensions` with the usage-doc
  pass — no heading-id or link-rewrite leak.
- Live browser proof (chromium): `notes.md` in the shell shows rendered markdown with a
  working View Raw → View Rendered swap (escaped source pane) and a Download button;
  `build.ansi` renders 16-color spans in the shell with Download; `?raw=1` byte-equal via
  `cmp` with `Content-Disposition: attachment; filename*=UTF-8''notes.md`; no breadcrumb nav
  on either page.
- Reviewer nits, one fixed: `sandbin-api.md` said "every other `raw` spelling" stays the
  preview — too broad, since `?raw=True`/`?raw=TRUE` also opt out (case-folded); reworded to
  "every other value" with `true` named as case-insensitive. Kept as-is: the unquoted
  `filename*` value leaves `=`, `:`, `@` unescaped (strictly non-`attr-char`, parsed
  leniently by browsers; cosmetic).
- Deviations (implementer's, upheld): the OpenAPI surface was untouched — `apispec.yaml` never
  described bin-content GETs (bin paths are out of its scope per decision 0030), so there is
  no staleness; and more pre-existing pins than the plan enumerated needed re-pointing to
  `?raw=1` (every test that GETs a `.md` expecting raw bytes), each keeping its original
  claim.
