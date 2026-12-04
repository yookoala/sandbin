# sandbin — usage documentation

`sandbin` is the preview CLI client for an agent or developer publishing prototypes: noun-verb
subcommands (`ping`, `init`, `bins`, `bin`) over the API documented in [server.md](server.md),
so that set — in particular the [IP Address Blocking](server-ip-blocking.md) rules — applies
to every run. A running server hosts this whole set under `/docs`: the hub at `/docs/`, this
summary at `/docs/client.html`, and each page below at its own `/docs/<name>.html`.

| Page | What it covers |
|---|---|
| [Building and Config](client-init.md) | installing `sandbin` with `go install`, building it from source (`make build` versus `go build`), `ping`, the `init` wizard and its key check, `.sandbin.yaml` folder inheritance (`root: true`), settings precedence flag > env > file > refusal |
| [Upload previews with sandbin](client-upload.md) | `bins` (`create`, `list`, `info`, `edit`, `delete`), `bin` (`upload`, `list`, `info`, `delete`), single-file `--path`/`--rename` and `--archive` with `--exclude`, `--json` and `--color`, the no-retry rule, `index.html` at the bin root |
| [Using this instance with Agent skill](client-skill.md) | the general install one-liner into the skills folder, its pinned client build and the `init` it runs, and the harness-specific install through `--dest` and the landing-page picker |
