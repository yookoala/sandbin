---
name: sandbin-preview
description: Upload files or whole folders to the sandbin server at {{.Base}} so a human can open preview URLs; use when asked to publish or preview HTML pages, markdown, ANSI output or prototype files.
---

# Sandbin preview

`"$SKILL/sandbin-client"` always names its verb — `upload` sends files and folders to the sandbin
server at {{.Base}}, `delete` takes them back out again, `describe` prints the full inspection of one bin, `list` prints every bin on the server, and `init` settles this directory's settings — and prints preview URLs. `$SKILL` is this skill's directory — the folder holding this SKILL.md, which OpenCode names when it loads the skill; start every shell command for this skill by setting `SKILL=<that directory>`. Replace `your-key` with the real API key; `/<bin>/` is a created bin. Adding `--json` to an `upload`, `delete`, `describe`, or `list` run makes the client print a machine-readable JSON report of the run to stdout instead of the human lines.
A bin holding a `404.html` answers every unmatched path under the bin with that file, so a
one-page app can serve its own routes.

## The client binary lives in this skill's directory

`sandbin-client` belongs next to this file — the installer put it there when Go was available. If it is missing, build it there (needs Go; an older Go fetches the module's toolchain itself):

```sh
GOBIN="$SKILL" go install github.com/yookoala/sandbin/cmd/sandbin-client@latest
```

Always invoke `"$SKILL/sandbin-client"` by that full path — never a bare `sandbin-client` found on PATH.

## First-time setup in this directory

If `SANDBIN_URL` and `SANDBIN_API_KEY` are already in the environment, upload directly — `init` is unnecessary there; `init` is how a human's own machine saves a key. Where they are not, run:

```sh
"$SKILL/sandbin-client" init --url {{.Base}} --api-key your-key
# initialized {{.Base}}
```

Get `your-key` from the human; `--api-key` may be left out at an interactive terminal, where `init` prompts instead, but a non-terminal session must pass it or set `SANDBIN_API_KEY` — otherwise the run stops with `no API key: pass --api-key, set SANDBIN_API_KEY or answer the init prompt` and writes nothing.

`init` checks the key against the server first: a wrong key answers `server rejected this API key` and writes nothing. It saves the url and key this run was given — a flag, a typed answer, or a field the file already had — in a mode-`0600` `.sandbin.yaml` the `.gitignore` covers; a value carried only by the environment is used and never written, so an `init` fed only by the environment leaves an empty mapping and re-runs cleanly, and its first upload fills in `sandbin_url` and `bin` — `protected` too when the bin has a password — never a new `api_key`. A verb run with no url from flag, environment or file answers `no server URL: pass --url, set SANDBIN_URL or run sandbin-client init` and makes no request; a refusal is answered by doing what it names. Resolution order is flag > environment > file: `--url` > `SANDBIN_URL` > `sandbin_url`, `--api-key` > `SANDBIN_API_KEY` > `api_key`. An already initialized directory (the file holds both `sandbin_url` and `api_key`) refuses a plain `init` with `.sandbin.yaml is already initialized for <url>: pass --reinit to overwrite it, or delete the file to start over` — pass `--reinit` when the overwrite is intended, or delete `.sandbin.yaml` to start over; at an interactive terminal `init` asks `re-initialize? [y/N]: ` instead. A stdin redirected from `/dev/null` still reads as a terminal but answers that question with nothing: the run cancels as `no` and leaves the file untouched, so a script that means to re-initialize must pass `--reinit` deliberately.

## Uploading files

```sh
"$SKILL/sandbin-client" upload page.html style.css
# created {{.Base}}/<bin>/page.html
# created {{.Base}}/<bin>/style.css
# {{.Base}}/<bin>/
```

New paths answer `created`, replaced ones `updated`, and the bin base URL comes last — hand that line to a human. Later runs here reuse the bin in `.sandbin.yaml`; `--new` forces a fresh one, `--bin <hash>` names one.

## Uploading a whole folder

```sh
"$SKILL/sandbin-client" upload --archive hello
# extracted 2 files into {{.Base}}/<bin>/hello.tar.gz
# {{.Base}}/<bin>/
```

The folder uploads as one tar.gz the server unpacks: `hello/index.html` lands as `/<bin>/hello/index.html`, an ordinary listed bin file from then on; the `extracted` line names the upload, not the landed files. Hand the human `{{.Base}}/<bin>/` (the bin's listing) or a file such as `{{.Base}}/<bin>/hello/index.html`; the bin base serves a page only when an `index.html` sits at its root.

## Piping stdin, keeping an archive raw

```sh
make 2>&1 | "$SKILL/sandbin-client" upload --name build.ansi
# created {{.Base}}/<bin>/build.ansi
"$SKILL/sandbin-client" upload --no-extract --archive hello
# created {{.Base}}/<bin>/hello.tar.gz
```

Piped stdin needs `--name` to say what it uploads; `--no-extract` stores archive-shaped bodies as one file instead of unpacking them.

## Previewing the three main cases

What a bin file URL answers is decided by its **extension**: `.ansi` is rendered as a terminal
capture, `.md` as rendered markdown, `.html` is served exactly as stored; every other
extension serves plain bytes. So the file's name is the choice — pick the extension that
matches what you want the human to see. You cannot open a browser yourself: finish every
preview by showing the human the URL. The file names below are examples; any name with the
same extension works.

### 1. ANSI terminal output

Capture a command's real output, escape codes and all, under a `.ansi` name — say `build.ansi`:

```sh
make 2>&1 | "$SKILL/sandbin-client" upload --name build.ansi
# created {{.Base}}/<bin>/build.ansi
```

Show the human that URL: opened in their browser it shows the capture's colors, bold and
inverse painted from its SGR sequences (the 16 base colors and the 256-color palette; a
truecolor program loses its exact hues). The page carries a `Download` button for the untouched
capture. A capture whose output was mostly progress-bar redraws arrives glued together —
carriage-return overwrites are not modelled, so prefer capturing a final state over a live
animation.

### 2. Markdown

Write the notes as an ordinary markdown file — say `notes.md` — and upload it:

```sh
"$SKILL/sandbin-client" upload notes.md
```

Show the human the URL: opened in their browser the markdown arrives rendered to HTML inside a
sandbin page — headings, lists, fenced code (each block with a copy button), links to other bin
files left relative so they resolve inside the bin, and inline HTML honored, so you may embed a
styled `<span>` in the markdown. The page carries `View Raw`, which swaps to the markdown
source (same button swaps back), and `Download`.

### 3. HTML, CSS and JavaScript

Upload every file of the page flat and plain — say `index.html`, `style.css`, `app.js` — each
served exactly as stored, with relative references between them resolving inside the bin:

```sh
"$SKILL/sandbin-client" upload index.html style.css app.js
# created {{.Base}}/<bin>/index.html
# ...
# {{.Base}}/<bin>/
```

Here the names are not all examples: `index.html` at the bin root is the mechanism that makes
the bin base URL itself the page — show the human `{{.Base}}/<bin>/` — and a root `404.html`
is the mechanism a one-page app uses to serve its own routes: every unmatched path under the
bin answers with it. A whole folder works the same one level down: `upload --archive site`
unpacks to `/<bin>/site/…`, so hand over `{{.Base}}/<bin>/site/index.html`. Scripts, `fetch`
of sibling files, and client-side routing all run.

Shared across the rendered pages: appending `?raw=1` to a `.md` or `.ansi` URL answers the
stored bytes untouched — the same request the `Download` button makes. Hand the human the
plain URL; they switch views on the page itself.

## Deleting files and folders

```sh
"$SKILL/sandbin-client" delete build.ansi --folder drafts
# deleted {{.Base}}/<bin>/build.ansi
# deleted {{.Base}}/<bin>/drafts/one.md
# deleted {{.Base}}/<bin>/drafts/two.md
# {{.Base}}/<bin>/
```

File arguments name files and a repeatable `--folder` names a folder and takes everything under it; flags may be written before or after the file arguments. A delete run reuses this directory's bin and never makes one, and it never uploads: `--name`, `--archive`, `--new` and `--no-extract` are not delete flags, so a run written with them is a usage error that makes no request. A path the bin does not hold is refused with `delete "missing.txt": 404 path not found`.

## Saying what the bin holds

```sh
"$SKILL/sandbin-client" upload --title 'Button grid' --description 'A grid of pressable buttons'
# updated /<bin>/
# {{.Base}}/<bin>/
"$SKILL/sandbin-client" describe
# bin: <bin>
# title: Button grid
# description: A grid of pressable buttons
# password: no
# created: 2026-11-17T09:14:02Z
# files:
#   page.html  13 bytes  2026-11-17T09:15:00Z
"$SKILL/sandbin-client" list
#   <bin>  2026-11-17T09:14:02Z  Button grid
```

An `upload` with only the metadata flags uploads nothing. `describe` only reads and needs no API
key; `list` prints every bin on the instance, newest first — hash, created time and title per
line, `no bins` when there are none — and needs the API key.

## Caps and what a refusal looks like

- A file over 100 MiB is refused locally before any request: `sandbin-client: big.html: body over 100 MiB`; piped stdin over 100 MiB is `stdin over 100 MiB`.
- `--archive` checks the folder locally first: `hello/big.bin is over 100 MiB` (per entry), `folder has over 1000 files`, `folder unpacks over 512 MiB`, `archive is over 100 MiB`, `folder contains no files`.
- Hand-built archive uploads obey the server's caps: `413 extracted file over 100 MiB`, `413 archive has over 1000 files`, `413 archive unpacks over 512 MiB`, `413 body over 100 MiB`; each refusal leaves the bin exactly as it was.
- A wrong API key blocks this address from key-checked requests — the uploads, deletes and `list` behind it — for 30 minutes, every further failure adds 30 more, and an attempt while already blocked counts as one too. Never rerun a failing `sandbin-client` in a loop; only key-less bin `GET`s are charge-free, and `list` is key-checked, so a bad key charges it.
