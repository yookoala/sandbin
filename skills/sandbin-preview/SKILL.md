---
name: sandbin-preview
description: Upload files or whole folders to the sandbin server at {{.Base}} so a human can open preview URLs; use when asked to publish or preview HTML pages, markdown, ANSI output or prototype files.
---

# Sandbin preview

`"$SKILL/sandbin"` is the CLI client for the sandbin server at {{.Base}}. It uses noun-verb subcommands: `ping` checks connectivity, `init` configures `.sandbin.yaml`, `bins` manages bins (`create`, `list`, `info`, `edit`, `delete`), and `bin` manages files inside a bin (`upload`, `list`, `info`, `delete`). `$SKILL` is this skill's directory — the folder holding this `SKILL.md`; start every shell command for this skill by setting `SKILL=<that directory>`. Replace `your-key` with the real API key; `/<bin>/` is a created bin. Adding `--json` to any command prints a machine-readable JSON report (`{"status","bin","url","actions":[...]}`) to stdout and disables ANSI color.

A bin holding a `404.html` answers every unmatched path under the bin with that file, so a one-page app can serve its own routes.

## The client binary lives in this skill's directory

`sandbin` belongs next to this file — the installer put it there when Go was available. If it is missing, build it there (needs Go; an older Go fetches the module's toolchain itself):

```sh
GOBIN="$SKILL" go install github.com/yookoala/sandbin/cmd/sandbin@latest
```

Always invoke `"$SKILL/sandbin"` by that full path — never a bare `sandbin` found on PATH.

## First-time setup and `.sandbin.yaml` inheritance

Check server connectivity (no API key required):

```sh
"$SKILL/sandbin" ping --url {{.Base}}
```

If `SANDBIN_URL` and `SANDBIN_API_KEY` are already in the environment, you can create bins and upload directly — `init` is unnecessary there; `init` is how a project saves its `.sandbin.yaml` (mode `0600`, covered by `.gitignore`):

```sh
"$SKILL/sandbin" init --url {{.Base}} --api-key your-key
# initialized {{.Base}}
```

`sandbin` also supports `.sandbin.yaml` folder inheritance: it walks parent directories up to `/` (stopping at `root: true`), taking the closest value per field (`sandbin_url`, `api_key`, `bin`, `protected`). `bin` and `protected` are never inherited across a `sandbin_url` override.

## Creating and managing bins

Create a bin before uploading (uploads require an existing bin from `--bin` or `.sandbin.yaml`):

```sh
"$SKILL/sandbin" bins create --title 'My Preview' --desc 'Draft layout'
# created <bin> ({{.Base}}/<bin>/)
```

`bins create` saves `bin:` (and `protected:` when `--password` or `SANDBIN_BIN_PASSWORD` is set) in the working directory's `.sandbin.yaml` without clobbering other local fields.

Other `bins` commands:
- `"$SKILL/sandbin" bins list` — list every bin on the server
- `"$SKILL/sandbin" bins info [--bin=<hash>]` — show bin metadata and files
- `"$SKILL/sandbin" bins edit [--bin=<hash>] [--title=...] [--desc=...] [--password=...|--no-password]` — update metadata or password
- `"$SKILL/sandbin" bins delete [--bin=<hash>]` — delete a bin (and clear matching local `bin:`)

## Uploading files

```sh
"$SKILL/sandbin" bin upload page.html style.css
# created {{.Base}}/<bin>/page.html
# created {{.Base}}/<bin>/style.css
```

Single-file uploads discard original relative directory paths (using the file's basename) and reject duplicate target basenames. Use `--path "sub/dir"` to place files under a bin directory prefix, and `--rename "new.html"` when uploading a single file.

## Uploading a whole folder

```sh
"$SKILL/sandbin" bin upload --archive --path site --exclude 'node_modules' --exclude '**/*.log' ./dist
# extracted 2 files into {{.Base}}/<bin>/site/
```

`--archive` packages a single folder into `.tar.gz` and uploads it so the server extracts into `--path` (or the bin root if `--path` is omitted). `--exclude` uses glob matching where `*` matches any character except `/` and `**` also matches `/`.

## Piping stdin, keeping an archive raw

```sh
make 2>&1 | "$SKILL/sandbin" bin upload --name build.ansi
# created {{.Base}}/<bin>/build.ansi
"$SKILL/sandbin" bin upload --no-extract bundle.tar.gz
# created {{.Base}}/<bin>/bundle.tar.gz
```

Piped stdin requires `--name` or `--rename`; `--no-extract` stores archive files raw instead of unpacking them.

## Previewing the three main cases

What a bin file URL answers is decided by its **extension**: `.ansi` is rendered as a terminal capture, `.md` as rendered markdown, `.html` is served exactly as stored; every other extension serves plain bytes. Finish every preview by showing the human the URL.

### 1. ANSI terminal output

```sh
make 2>&1 | "$SKILL/sandbin" bin upload --name build.ansi
# created {{.Base}}/<bin>/build.ansi
```

### 2. Markdown

```sh
"$SKILL/sandbin" bin upload notes.md
```

### 3. HTML, CSS and JavaScript

```sh
"$SKILL/sandbin" bin upload index.html style.css app.js
```

`index.html` at the bin root makes `{{.Base}}/<bin>/` serve the page directly, and `404.html` serves unmatched SPA routes.

### Embedding bare HTML previews (`?theme=false` / `?theme=0`)

Append `?theme=false` (or `?theme=0`) to any `.ansi` or `.md` preview URL to strip all Sandbin theme elements, styles, scripts, wrappers, and buttons (header, footer, Download, View Raw), outputting only the bare rendered HTML. This is useful when embedding multiple ANSI or markdown previews directly inside an HTML page with `<iframe>`s:

```html
<iframe src="option-a.ansi?theme=false"></iframe>
<iframe src="notes.md?theme=false"></iframe>
```

## Listing, inspecting, and deleting files

```sh
"$SKILL/sandbin" bin list [--bin=<hash>]
"$SKILL/sandbin" bin info notes.md
"$SKILL/sandbin" bin delete build.ansi old.html
"$SKILL/sandbin" bin delete -r drafts
```

`bin list` lists every file in the bin with its size, update timestamp, and URL. `bin info` shows `path`, `url`, `size`, `content_type`, and `updated_at`. `bin delete` deletes multiple files or, with `-r`/`--recursive`, whole folders.

## Caps and what a refusal looks like

- `--archive` checks the folder locally first: `is over 100 MiB` (per entry), `folder has over 1000 files`, `folder unpacks over 512 MiB`, `archive is over 100 MiB`, `folder contains no files`.
- A wrong API key blocks this address from key-checked requests for 30 minutes, every further failure adds 30 more, and an attempt while already blocked counts as one too. Never rerun a failing `sandbin` command in a loop; `ping` (`GET /api/health`) and key-less bin `GET`/`HEAD` requests are charge-free.
