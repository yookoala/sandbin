# Upload previews with sandbin

`sandbin` is [the API](sandbin-api.md) shaped into noun-verb subcommands for an agent or
developer: `ping` checks server health, `bins` manages bins (`create`, `list`, `info`, `edit`,
`delete`), and `bin` manages files inside a bin (`upload`, `list`, `info`, `delete`). `init` settles
the directory's connection settings and is covered on [Building and Config](sandbin-client-init.md).

A bare `sandbin`, `--help`, `-h`, `help`, or `h` prints the command list on stdout and exits 0.
Every command accepts `--json` (machine-readable `{"status","bin","url","actions":[...]}` report
on stdout, disabling color), `--color=[always|auto|no]` (`yes` aliases `always`; `auto` checks
`$TERM`, TTY, and `NO_COLOR`), and `--help`.

## ping

```sh
sandbin ping
# ok {{ .Instance.URL }} (2ms)
```

`ping` calls `GET /api/health` without requiring an API key or risking IP lockout.

## bins

`bins` manages bin lifecycles:

### Create a bin

```sh
sandbin bins create --title 'Button grid' --desc 'A grid of pressable buttons'
# created abc12345 ({{ .Instance.URL }}/abc12345/)
```

`bins create` calls `POST /api/bins` and saves `bin:` (and `protected:` when `--password` or
`SANDBIN_BIN_PASSWORD` is set) into the working directory's `.sandbin.yaml` without clobbering
other local fields, and ensures `.gitignore` lists `.sandbin.yaml`.

### List, inspect, edit, and delete bins

```sh
sandbin bins list
sandbin bins info [--bin=abc12345]
sandbin bins edit [--bin=abc12345] --title 'Updated title' --no-password
sandbin bins delete [--bin=abc12345]
```

- `bins list` calls `GET /api/bins` (paginated).
- `bins info` calls `GET /api/bins/{hash}` and displays metadata (never the password, only `protected: yes/no`) and stored files.
- `bins edit` calls `PATCH /api/bins/{hash}` with `--title`, `--desc`, `--password`, or `--no-password`, updating `protected:` in local `.sandbin.yaml` when applicable.
- `bins delete` calls `DELETE /api/bins/{hash}` and clears matching `bin:` / `protected:` from local `.sandbin.yaml`.

## bin

`bin` manages files inside an existing bin (resolved from `--bin` or inherited `.sandbin.yaml`):

### Upload files

```sh
sandbin bin upload prototype/index.html prototype/app.js prototype/style.css
```

Single-file mode discards original relative directory paths (using `filepath.Base`) and rejects
duplicate target basenames in preflight. Use `--path "sub/dir"` to place files under a directory
prefix in the bin, and `--rename "new.html"` when uploading a single file.

### Pipe stdin

```sh
make 2>&1 | sandbin bin upload --name build.ansi
```

Piped stdin requires `--name` or `--rename` (and honors `--path`).

### Upload a whole folder as one archive

```sh
sandbin bin upload --archive --path site --exclude 'node_modules' --exclude '**/*.log' ./dist
```

`--archive` packages a single folder into `.tar.gz` and uploads it so the server extracts into
`--path` (or the bin root when `--path` is omitted). `--exclude` uses a glob matcher where `*`
matches any character except `/` and `**` also matches `/`. Use `--no-extract` on single-file
archive uploads to store `.tar.gz` or `.zip` bytes raw.

### List files

```sh
sandbin bin list [--bin=abc12345]
```

`bin list` calls `GET /api/bins/{hash}` and prints each stored file's path, size, update
timestamp, and URL (or `(no files)` when empty).

### Inspect a file

```sh
sandbin bin info docs/notes.md
```

`bin info` fetches `size` and `updated_at` from `GET /api/bins/{hash}` and `content_type` from
`HEAD /{bin}/{path}?raw=1`.

### Delete files and folders

```sh
sandbin bin delete build.ansi old.html
sandbin bin delete -r drafts
```

`bin delete` accepts multiple file paths and `-r` / `--recursive` for recursive folder deletion.

## Rules that hold for every run

### Do not retry a failing run from a script

A wrong API key blocks this address from key-checked requests for 30 minutes, and every further
failure adds 30 more. Never rerun a failing `sandbin` command in a loop.

### A prototype needs index.html at the bin root

When `index.html` is at the bin root, `{{ .Instance.URL }}/<bin>/` serves it directly;
otherwise the bin base serves a directory listing. A root `404.html` serves unmatched routes for
single-page apps.
