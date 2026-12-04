# Building and Config

`sandbin` needs two things before a project can upload: the binary — `cmd/sandbin`
in this repository, one Go program — and connection settings for a server, settled in the
directory by an `init` run or carried by `SANDBIN_URL` and `SANDBIN_API_KEY` in the environment.
This page covers both: two ways to get the
binary, then `init` — it collects a url and a key, checks them against the server before
writing anything, and stores in `.sandbin.yaml` next to the work what this project actually
chose. What the client then does with them is [Upload previews with sandbin](sandbin-client-upload.md).

## Installing with `go install`

The short way needs no source code at all: the Go module proxy serves any tagged release, and
`go install` builds it for you:

```sh
go install github.com/yookoala/sandbin/cmd/sandbin@{{ .Instance.Tag }}
```

That lands as `sandbin` under `$GOPATH/bin`. Releases are tags on the repository's
`main` branch and `{{ .Instance.Tag }}` is the newest, so naming a version in that command names a release.
A proxy-downloaded module zip carries no git history to derive a version from, so the tag
itself travels inside the zip — this binary's `--version` names the tag alone, `{{ .Instance.Tag }}`. A
running server's one-line skill installer is this same way packaged up: it runs the pinned
`go install` for you ([Using this instance with Agent skill](sandbin-client-skill.md)).

## Building from Source

The source way needs Go 1.26.10 or newer (the `go` line of `go.mod`) and the source tree.

### Download from GitHub

The repository is [github.com/yookoala/sandbin](https://github.com/yookoala/sandbin):

```sh
git clone https://github.com/yookoala/sandbin
cd sandbin
```

`main` is the working branch, and every release is a tag on it (`{{ .Instance.Tag }}` is the newest), so a
named release of the source is one `git checkout {{ .Instance.CheckoutRef }}` away.

### Build from a checkout

From the clone, one command builds both binaries:

```sh
make build
```

That stamps `dist/sandbin-server` and `dist/sandbin` with the version string
`scripts/version.sh` computes from the checkout — the tag plus the commit, `{{ .Instance.Tag }} (5e12292)`
for a tagged release. `VERSION='anything' make build` overrides the stamp, and the rest of the
make workflow (`test`, `container`, `release`, `version`) is the same one
[Running the server](sandbin-serve.md) describes. A plain single-command build works too:

```sh
go build -o sandbin ./cmd/sandbin
```

Its version string reports `dev (hash)` — an honest answer, since that build never asked git
which tag it sits on.

### Check the binary

```sh
sandbin --version
```

A `make build` of the {{ .Instance.CheckoutRef }} checkout answers:

```text
sandbin version {{ .Instance.Version }}
```

and a `go install ...@{{ .Instance.Tag }}` binary answers with the tag alone, `{{ .Instance.Tag }}`.

## init

`init` settles one project. On a terminal it prompts for whatever is missing; Enter on the url
prompt keeps the shown default:

```sh
sandbin init
```

The wizard asks for the url first, then the key, and answers with the url it settled on. The
prompt shows the built-in default `http://localhost:8080` in brackets — right only when the
server you mean is listening there — so this example types the instance's own address at the
prompt, and the prompt echoes what you type, key included, the way any terminal prompt does;
no client output ever prints the key on its own. The check before writing anything is a
`POST /api/key` with the candidate key: a wrong key answers `server rejected this API key`
and a locked-out address answers `server is blocking this address: too many bad API keys`, and
either way init writes nothing — a project never holds a setup that cannot upload.

```text
sandbin_url [http://localhost:8080]: {{ .Instance.URL }}
api_key: your-key
initialized {{ .Instance.URL }}
```

### Without a terminal

In a script, a CI job or an agent nobody is there to answer, so the same verb reads flags and
variables; a url missing from both is not a fallback but a refusal — `init` answers
`no server URL: pass --url or set SANDBIN_URL`, having asked nothing and requested nothing:

```sh
sandbin init
```

```text
sandbin: no server URL: pass --url or set SANDBIN_URL
```

A missing key is refused the same way, naming `--api-key`, `SANDBIN_API_KEY` and the prompt:
`no API key: pass --api-key, set SANDBIN_API_KEY or answer the init prompt`.

With both variables exported the run works from them alone:

```sh
SANDBIN_URL={{ .Instance.URL }} SANDBIN_API_KEY=your-key sandbin init
```

```text
initialized {{ .Instance.URL }}
```

Those values are used and never stored: the file an env-only `init` leaves holds neither a url
nor a key, so the run is re-runnable without `--reinit` and the guard below never fires on
that file.

### Re-initializing a project

Re-running `init` in a project whose `.sandbin.yaml` already holds both a url and a key is an
explicit act. At the terminal it warns and asks:

```sh
sandbin init
```

```text
sandbin: warning: .sandbin.yaml is already initialized for {{ .Instance.URL }}
re-initialize? [y/N]: n
left the existing initialization for {{ .Instance.URL }} untouched
```

`y` or `yes` continues the wizard as before, and anything else — bare Enter included — prints
that `left ... untouched` line and exits 0 with nothing requested and nothing rewritten.
Without a terminal the run refuses with `sandbin: .sandbin.yaml is already initialized
for {{ .Instance.URL }}: pass --reinit to overwrite it, or delete the file to start over`.
Flags and environment are not consent: a fresh `--url` or `--api-key` is exactly the overwrite
the guard asks about. `--reinit` is the consent a script or CI job passes, and on a directory
that is not initialized it is a harmless no-op — here re-consenting the instance's own url with
a fresh key:

```sh
sandbin init --reinit --api-key your-key
```

```text
initialized {{ .Instance.URL }}
```

A confirmed re-init re-verifies and rewrites, which is how a key or a server gets changed,
keeps `bin` and `protected` while the url stays the same, and with unchanged inputs the file
comes out byte-identical.

### The `.sandbin.yaml` file

The file `init` writes, in the project's working directory, mode `0600` and renamed in from a
temp file in the same directory — here a human answered both prompts at `init`, and
`bins create` has since added its `bin`:

```yaml
root: true
sandbin_url: {{ .Instance.URL }}
api_key: your-key
bin: abc12345
```

`sandbin` also supports **folder inheritance** when reading `.sandbin.yaml`: it walks from the
working directory up toward `/` (stopping after reading a file with `root: true`), taking the
closest value per field (`sandbin_url`, `api_key`, `bin`, `protected`). `bin` and `protected`
are never inherited from a parent whose `sandbin_url` differs from a closer child's overridden
`sandbin_url`. Unreadable or invalid `.sandbin.yaml` files fail loudly at any visited level.
Writes (`init`, `bins create`, `bins edit`, `bins delete`) only ever modify the working
directory's own `.sandbin.yaml`.

The file carries only what this project actually has: `protected` appears only when the bin
has a password, and a value the project does not have is left out rather than written empty.
`init` is the only run that writes an `api_key`, and only what a human chose for it:
a flag or a typed answer; a key carried by the environment is used and never written. `init`
also ensures `.gitignore` in the working directory lists `.sandbin.yaml`.

### Settings precedence

Settings resolve flag first, environment second, inherited `.sandbin.yaml` third, and a refusal
last: `--url` > `SANDBIN_URL` > `sandbin_url` > refusal, and `--api-key` > `SANDBIN_API_KEY` >
`api_key` > refusal for the commands that need a key. A command run with no url from any of the
three answers `no server URL: pass --url, set SANDBIN_URL or run sandbin init` and makes no
request.
