# The HTTP API

Sandbin's HTTP surface is one server and a handful of routes. Bins are created, inspected,
edited, listed and removed through the JSON API under `/api/`, and their pages and file bytes
live under paths built from the bin's hash. This page documents the API, grouped by path first
— each path is a section — and by method under each path, each with its purpose, the headers
and bodies it reads, what it answers, and an example; where one method serves several usages,
those split into subheadings. The examples are rendered for **this instance**: every address
below is this server's own address, so the requests can be copied and run as they stand. The
non-API routes — the hosted docs under `/docs` and the `robots.txt` file — are answered by the
same server and belong to running it: see [the serve page](server-serve.md).

## Conventions

**Key-checked requests.** `POST /api/bins`, `GET /api/bins`, `PATCH /api/bins/{hash}`,
`DELETE /api/bins/{hash}`, `POST /api/key`, and file `PUT` and `DELETE` take the API key in
`X-API-Key` — the API's only custom header. A wrong key answers `403 invalid API key` and
charges a lockout failure for the address (see [IP Address Blocking](server-ip-blocking.md)).
`GET` never needs a key and never charges — except the listing `GET /api/bins`, which is a
key-checked read. In the examples the key is always written `$API_KEY`: export it once before
running them, with the key this instance was configured with — `export API_KEY=your-key`.

**JSON in, JSON out.** Every `/api/` request that carries data carries it as one JSON object,
and every success under `/api/` answers a JSON object with snake_case fields, leading with
`"status":"ok"`. A nested row is data, not a response: bins listed inside `GET /api/bins`
and files listed inside a bin's file list carry no `status` of their own. A JSON body is
capped at 64 KiB, and malformed JSON is a `400`. The bin object names the bin's `bin` hash,
its base path `url`, its `title` and `description`, whether it `has_password`, and its
`created_at` (RFC 3339); a bin password is never in any answer.

**Refusals answer JSON wherever successes do.** Every refusal on a JSON-answering route —
everything the `/api` dispatch serves, and the file `PUT` and `DELETE` pair — answers its
status with a JSON body naming that status again:

```text
{"status":"error","code":403,"message":"invalid API key"}
```

`status` says which half of the contract the body is, `code` is the HTTP status the response
carries — the two can never disagree — and `message` is the same human sentence the plain
refusals always used (`invalid API key`, `too many bad API keys`, `bin password required`,
`method not allowed`, `empty path`, `could not read the request`). A 404 on this surface is
named by its cause: a path the route table does not name — a trailing-slash spelling, a
segment that is no eight-hex hash — answers `API endpoint not found`; a named route whose
`{hash}` resolves to no bin answers `bin not found`; on the `DELETE` file route, a path
nothing lives under answers `path not found`. Outside the JSON surface, a `GET` that finds
no bin or no file now answers a branded HTML `404 Not Found` page, named by cause:
`bin not found` when the first path segment is an eight-hex hash that names no bin,
`bin content not found` for a path inside an existing bin the bin does not hold, and
`page not found` for a path that cannot name a bin — the near-miss paths that never reach
the API dispatch (`/openapi.json/` and `/openapix.json`) answer it the same way. The other
methods keep their plain refusals: `PUT` and `DELETE` keep the envelope's `bin not found`,
and the front page, `/robots.txt`, `/docs`, the skill and installer files, and `PATCH` on a
bin path stay plain text.

**Protected bins.** A bin created with a `password` in its create body requires that password
as Basic Auth — user name the bin's hash, e.g. `curl -u "abc1234:sesame"` — on every `GET`,
`PUT` and `DELETE` under it and on the `GET`, `PATCH` and `DELETE` of its `/api/bins/{hash}`
route. A missing or wrong password is a `401` that charges nothing — the JSON envelope with
its `WWW-Authenticate` header on the `/api` and `PUT`/`DELETE` routes, plain text on the
plain `GET` file side. No bin is ever protected
by an empty password: an empty `password`, given or not, leaves the bin open.

**Bin paths.** The create answer's `url` field already ends in `/`, so append the file name
directly to it (`{{ .Instance.URL }}/abc1234/notes.md`) and never double the slash: a `//`
path is a `400` — the plain text on a `GET`, the JSON envelope on a `PUT` or `DELETE`.

**Status codes.** `200` and `201` answer success (`201` when something new was created,
and every success under `/api` now carries a body — the emptiest ones just
`{"status":"ok"}`); `301` is the trailing-slash redirect on a bin base or a subfolder holding
`index.html`; `400` a
rejected path or metadata value; `401` a missing or wrong bin password; `403` a bad API key;
`404` an unknown bin or path; `405` a method the route does not answer; `413` an oversized
body; `429` an address blocked for bad API keys. `HEAD` is a `405` everywhere except
`/api/health`, `/api`, and `/robots.txt`; to read a `GET`'s headers instead, use `curl -s -D -
-o /dev/null <url>`.

The examples below chain: first create a public bin — its hash comes out as `abc1234` — and a
protected one — `def5678`; every later example works against those, apart from the bin
`DELETE`, which makes its own throwaway bin.

## `/` — the instance root

The root answers `GET` alone: the branded landing page, which is not part of this API
([the serve page](server-serve.md) covers it). Creating a bin lives at `POST /api/bins`
below, and every method the root does not answer — `POST` included — is a `405`.

## `/api` — the API index

The bare route answers `GET` and `HEAD`; `POST`, `PUT`, `PATCH` and `DELETE` against it are
the `405` envelope `method not allowed`, and the trailing-slash spelling `/api/` — a path
the route table does not name — is the `404` envelope `API endpoint not found` whatever the
key.

`GET` answers `200` `application/json` with the live map of this instance's published JSON
API, its own body leading with `"status":"ok"`: every published endpoint, each with its methods and a one-line description; an
`openapi` sibling pointing at the machine-readable `/openapi.json` document and a `version`
stamp naming the server answering it; `HEAD` answers the same `200` with no body. The index
needs no API key, charges nothing, and answers even while the requesting address is blocked.
Every `url` in it is a full URL built from the request's own host and scheme — a direct read
names this server's own address, a read through a trusted proxy names the public address that
proxy fronts — so every entry reads as a URL its reader can fetch as it stands. The per-bin
entry keeps its hash slot as the literal `{hash}` template, the same spelling the OpenAPI
document uses. The map is built from the same route table the dispatch itself runs on, so it
can never disagree with the server, and it does not list itself: the index *is* `/api`.

```sh
curl -s {{ .Instance.URL }}/api
```

It answers the index — here its opening, the surface's first and last endpoint rows with the
ones between them elided, and the document pointer, the elided parts marked with `…`:

```text
{"status":"ok","version":"{{ .Instance.Version }}","endpoints":[{"url":"{{ .Instance.URL }}/api/key","methods":[ … ]}, …, {"url":"{{ .Instance.URL }}/api/bins/{hash}","methods":[ … ]}],"openapi":{"url":"{{ .Instance.URL }}/openapi.json", … }}
```

## `/api/bins` — create and list bins

The collection answers `POST` and `GET`, both key-checked; every other method against it —
`HEAD` and `DELETE` included — answers the `405` envelope `method not allowed`, and the
trailing-slash spelling `/api/bins/` — a path the table names nothing under — answers the
`404` envelope `API endpoint not found`.

### `POST` — create a bin

Creates a new bin from a JSON body naming any or all of `title`, `description` and `password`,
and answers `201` with the new bin's JSON object plus a `Location` naming it. Key-checked: a
wrong key is `403` and a lockout failure.

| Field | Purpose |
| --- | --- |
| `title` | optional one-line title stored with the bin (at most 200 bytes, no tab, newline or control character) |
| `description` | optional description (at most 2000 bytes, same character rule) |
| `password` | optional; protects the bin — every read and write under it then needs this password as Basic Auth (at most 72 bytes) |

An absent field, a `null` and an `""` all make the empty value, so a request with no body at
all is a plain bin with nothing to say.

```sh
curl -s \
  -X POST \
  -H "X-API-Key: $API_KEY" \
  {{ .Instance.URL }}/api/bins
```

It answers `201` with the new bin's object — here hash `abc1234` — and `Location:
/api/bins/abc1234`:

```text
{"status":"ok","bin":"abc1234","url":"/abc1234/","title":"","description":"","has_password":false,"created_at":"2026-11-17T09:14:02Z"}
```

```sh
curl -s \
  -X POST \
  -H "X-API-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"title":"Button grid","description":"A grid of pressable buttons","password":"sesame"}' \
  {{ .Instance.URL }}/api/bins
```

This one answers `201` with the object of a protected bin — here hash `def5678`:

```text
{"status":"ok","bin":"def5678","url":"/def5678/","title":"Button grid","description":"A grid of pressable buttons","has_password":true,"created_at":"2026-11-17T09:14:03Z"}
```

An over-long or control-character-bearing title or description, or a password over 72 bytes,
is a `400` and creates nothing.

### `GET` — list bins

Lists the instance's bins newest-first as JSON. Key-checked — a wrong key charges exactly like
a write — because the listing is the owner's view: every bin on the instance, protected ones
included, is listed with its full metadata in plain view.

| Parameter | Purpose |
| --- | --- |
| `limit` | page size: default 30, capped at 100; a non-integer or a limit below `1` is `400 invalid limit` |
| `cursor` | the `next_cursor` a previous page answered; a malformed one is `400 invalid cursor` |

```sh
curl -s \
  -H "X-API-Key: $API_KEY" \
  "{{ .Instance.URL }}/api/bins?limit=1"
```

It answers `200` with the page of bin objects and, because an older bin follows, the
`next_cursor` naming the walk's position after the page's last one:

```text
{"status":"ok","bins":[{"bin":"def5678","url":"/def5678/","title":"Button grid","description":"A grid of pressable buttons","has_password":true,"created_at":"2026-11-17T09:14:03Z"}],"next_cursor":"MjAyNi0xMS0xN1QwOToxNDowM1ofZGVmNTY3OA"}
```

Pass that value back as `?cursor=` to read the next page:

```sh
curl -s \
  -H "X-API-Key: $API_KEY" \
  "{{ .Instance.URL }}/api/bins?limit=1&cursor=MjAyNi0xMS0xN1QwOToxNDowM1ofZGVmNTY3OA"
```

```text
{"status":"ok","bins":[{"bin":"abc1234","url":"/abc1234/","title":"","description":"","has_password":false,"created_at":"2026-11-17T09:14:02Z"}]}
```

An answer with no `next_cursor` is the end of the walk. A cursor is the unpadded URL-safe
base64 of the last row's `created_at` and hash, so pages stay stable while bins are created
mid-walk.

## `/api/bins/{hash}` — inspect, update, delete

The per-bin route answers `GET`, `PATCH` and `DELETE`. An unknown hash answers `404` in the
envelope — `bin not found`, naming the resource the hash was meant to select; the
trailing-slash spelling `/api/bins/abc1234/` is a path the route table does not name, so it
answers `404` `API endpoint not found` whatever the method; and `HEAD` answers the `405`
envelope `method not allowed`.

### `GET` — inspect the bin

Answers the bin's object plus its full file listing — each file's `path`, `size` and
`updated_at`, sorted by path — as JSON. Needs no key on a public bin, because an open bin's
words and paths are public; a protected bin needs its Basic Auth, and that `401` charges
nothing. The listing covers every open bin, even one whose base is covered by a stored
`index.html`: the HTML listing hides the file list, the inspect answer never does.

```sh
curl {{ .Instance.URL }}/api/bins/abc1234
```

It answers `200` with the bin object and its `files` array — empty for the freshly created
bin; run it again after the uploads below and it names each landed file:

```text
{"status":"ok","bin":"abc1234","url":"/abc1234/","title":"","description":"","has_password":false,"created_at":"2026-11-17T09:14:02Z","files":[]}
```

```sh
curl -u "def5678:sesame" {{ .Instance.URL }}/api/bins/def5678
```

It answers `200` for the protected bin with its password given; without it the answer is the
`401` envelope, the challenge header included:

```text
{"status":"error","code":401,"message":"bin password required"}
```

### `PATCH` — edit title, description, and password

Edits the stored metadata and the bin's password, and answers `200` with the bin object as it
now reads. Key-checked: a wrong API key costs a lockout failure; on a protected bin a wrong
bin password is a `401` that charges nothing.

`PATCH` merges. A field present in the body replaces that field — a field given as `null` or
`""` clears it — and a field absent from the body leaves it as it was, so one request can set,
keep or drop any of the three. `{}` answers `200` with the unchanged bin. The same length and
character rules as at create apply; a rejected value is a `400` and leaves the bin exactly as
it was. A protected bin carries its current password as Basic Auth on every change — rotating
or clearing its password requires presenting the current one.

```sh
curl -s \
  -X PATCH \
  -H "X-API-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -u "def5678:sesame" \
  -d '{"description":"A grid, keyboard, and pointer"}' \
  {{ .Instance.URL }}/api/bins/def5678
```

It answers `200` with the bin object as it now reads:

```text
{"status":"ok","bin":"def5678","url":"/def5678/","title":"Button grid","description":"A grid, keyboard, and pointer","has_password":true,"created_at":"2026-11-17T09:14:03Z"}
```

Rotating the password is the same route with a `password` field — the current one in Basic
Auth, the new one in the body:

```sh
curl -s \
  -X PATCH \
  -H "X-API-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -u "def5678:sesame" \
  -d '{"password":"mustard"}' \
  {{ .Instance.URL }}/api/bins/def5678
```

It answers `200` with the same object — still `has_password: true`, opened by `mustard` from
then on. Clearing the password is `"password":null` (or `""`), and the answered object reads
`has_password: false`.

### `DELETE` — remove the bin

Removes a bin and every file in it. Key-checked — plus the current bin password as Basic Auth
on a protected bin — carries no body, and answers `200` with `{"status":"ok"}`: the empty
body this route used to answer is retired by decision, traded on purpose for the one success
shape every JSON answer on the API carries. An unknown hash answers `404` `bin not found` in
the envelope. The example makes its own throwaway bin so the ones above stay readable:

```sh
curl -s \
  -X POST \
  -H "X-API-Key: $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"title":"Throwaway"}' \
  {{ .Instance.URL }}/api/bins
```

It answers `201` with a new bin — here hash `9c0ffee0`:

```text
{"status":"ok","bin":"9c0ffee0","url":"/9c0ffee0/","title":"Throwaway","description":"","has_password":false,"created_at":"2026-11-17T09:14:40Z"}
```

```sh
curl -X DELETE \
  -H "X-API-Key: $API_KEY" \
  {{ .Instance.URL }}/api/bins/9c0ffee0
```

It answers `200` with `{"status":"ok"}`: the bin and its files are gone, and every path under
`{{ .Instance.URL }}/9c0ffee0/` is a `404` from then on — the `bin not found` page to a
`GET`, the envelope's `bin not found` to a `PUT` or `DELETE`. A protected bin takes the same
`DELETE` with its current password — for `def5678`, add `-u "def5678:sesame"`. Removing files
one by one stays on the file route below.

## `/api/key` — check the API key

The key-check route answers `POST` alone and every other method with the `405` envelope.
Key-checked: a working key answers `200` with `{"status":"ok"}` — like the bin `DELETE`, it
traded its empty body on purpose for the success body every JSON answer carries — and a wrong
one answers `403 invalid API key` in the envelope and is charged
exactly like a failed `POST /api/bins` — same lockout accounting — and nothing is created. The
check stays a `POST` because `GET` never charges: a key check on `GET` would let anyone probe
keys for free. `sandbin init` uses it to check a key before saving it (see [Building
and Config](client-init.md)).

```sh
curl -s \
  -X POST \
  -H "X-API-Key: $API_KEY" \
  {{ .Instance.URL }}/api/key
```

For a key that works:

```text
{"status":"ok"}
```

A wrong key answers `403 invalid API key` in the envelope and costs one lockout failure.

## `/api/health` — the liveness probe

The liveness route answers `GET` and `HEAD` and every other method `405`.

Answers `200` `application/json` with `{"status":"ok"}`. Unauthenticated on purpose for
container health checks (see [Running with podman](server-podman.md)); it charges nothing and
answers even while its address is blocked, because it needs no key. It says nothing
about bins.

```sh
curl {{ .Instance.URL }}/api/health
```

It answers `{"status":"ok"}`.

## `/openapi.json` — the machine-readable API document

The document route answers `GET` alone; `HEAD` and every other method — `POST` included —
answer the `405` envelope `method not allowed`, from the same table dispatch that guards the
`/api` routes. The trailing-slash spelling `/openapi.json/` never reaches that table: it
falls through to the bin path and answers the `404 Not Found` page `page not found`,
like `/openapix.json` — neither spelling can name a bin.

Answers `200` `application/json` with the OpenAPI 3.1 document: the machine-readable
description of the `/api` JSON surface — the `/api` index, `/api/bins`, `/api/bins/{hash}`,
`/api/key`, `/api/health`, and this route itself. It needs no API key and charges nothing, so
it answers even while its address is blocked. The document is generated from the server's own
route table and committed with the source; a self-builder regenerates it with `make openapi`.

Bin-content paths — every path under `/{hash}/` — are not in the document: a path of
arbitrary depth cannot be described in conformant OpenAPI, so the sections below document
that surface by hand.

```sh
curl -s {{ .Instance.URL }}/openapi.json
```

It answers the whole document — here its opening and the paths it names, in the document's
own order, the elided parts marked with `…`:

```text
{
  "openapi": "3.1.1",
  "info": {
    "title": "sandbin HTTP API",
    "version": "1.0.0",
    …
  },
  "paths": {
    "/api": { … },
    "/api/bins": { … },
    "/api/bins/{hash}": { … },
    "/api/health": { … },
    "/api/key": { … },
    "/openapi.json": { … }
  }
}
```

## `/{hash}/` — the bin base

The bin base answers `GET`. An unknown hash is `404` — the `404 Not Found` page to a `GET`,
named `bin not found` for an eight-hex segment and `page not found` for any other, the
envelope's `bin not found` to a `PUT` or `DELETE`. A method against the base without a path:
`DELETE` answers the `405` envelope `method not allowed` — a bin is never deleted at its base,
`DELETE /api/bins/{hash}` above is for that — a `PUT` is the `400` envelope `empty path`,
because a file `PUT` must name a path, and `POST` and `PATCH` stay the plain `405`; the bin's
metadata is edited at `PATCH /api/bins/{hash}` above.

### `GET` — the cover page or listing

The bin base serves its `index.html` byte for byte when the bin holds one; otherwise it
answers a directory listing page. Needs no key on a public bin; a protected bin needs its
Basic Auth.

```sh
curl {{ .Instance.URL }}/abc1234/
```

It answers `200` with the public bin's `index.html` or, lacking one, its directory listing.

The bin's stored title and description show on that listing — a `<p class="bin-meta">` line
above the file list — and in the JSON inspect answer above. Metadata reaches a reader through
the listing body and the JSON only: a raw `index.html` cover is untouched by it. A public
bin's metadata is public: anyone who can read the bin can read what it says it holds.

A `GET` of the bin base without its trailing slash is a `301` redirect to the slashed path,
so relative links inside the bin resolve:

```sh
curl -s \
  -o /dev/null \
  -w "%{http_code} %{redirect_url}\n" \
  {{ .Instance.URL }}/abc1234
```

It prints `301` and the redirect target `{{ .Instance.URL }}/abc1234/`.

A protected bin's base takes its password as Basic Auth, user name the hash:

```sh
curl -u "def5678:sesame" {{ .Instance.URL }}/def5678/
```

It answers `200` with the protected bin's cover or listing.

## `/{hash}/{path}` — a file in a bin

Under the bin base, each stored file lives at its own path, answered by `GET`, `PUT` and
`DELETE`.

### `GET` — read a file

Serves the stored bytes with a `Content-Type` resolved case-insensitively from the file
extension via Go's standard library `mime.TypeByExtension` — covering Go's built-in web
types (HTML, CSS, JavaScript, JSON, SVG and standard raster images, WASM, PDF, audio/video,
and more) augmented by the host's MIME database when present (the container image ships
`mailcap` for `/etc/mime.types`). Extensionless files and unmapped extensions fall back to
`application/octet-stream` if the stored bytes contain a NUL byte, or
`text/plain; charset=utf-8` otherwise.

Two extensions carry sandbin overrides: `.md` and `.ansi` normally answer a rendered
`text/html` preview page inside the site's branded shell — the markdown rendered, or the
ANSI colors rendered — always with a `Download` link that fetches the stored bytes.
`?raw=1` or `?raw=true` on the `GET` is that link's target and the opt-out: the stored bytes
with `Content-Disposition: attachment`, naming the file; `true` is case-insensitive, and
every other value — `?raw`, `?raw=0`, `?raw=false` — stays the preview. Under that opt-out,
`.md` is always served as `text/plain; charset=utf-8` (never overridden by an OS
`text/markdown` entry), and `.ansi` skips MIME lookup to use the NUL-byte fallback
(`application/octet-stream` if a NUL byte is present, `text/plain; charset=utf-8`
otherwise). The markdown preview also carries a `View Raw` button that swaps the rendered
page for the escaped markdown source. Append `?theme=false` (case-insensitive) or
`?theme=0` to a `.md` or `.ansi` preview URL to strip all Sandbin theme elements, styles,
scripts, wrappers, and buttons (header, footer, Download, View Raw) and output only the
bare rendered HTML — useful for direct `<iframe>` embedding (`?raw=1` / `?raw=true` still
takes precedence if both are given). And
`text/html` for the bin's own `404.html` treatment
described below. An unknown path is the `404 Not Found` page `bin content not found`; the
`PUT` and `DELETE` refusals below answer the JSON envelope. Needs no key on a public bin.

```sh
curl {{ .Instance.URL }}/abc1234/notes.md
```

It answers `200` `text/html` with the markdown rendered in the preview shell.

```sh
curl {{ .Instance.URL }}/abc1234/notes.md?raw=1
```

It answers `200` `text/plain` with the stored bytes and the attachment disposition.

```sh
curl {{ .Instance.URL }}/abc1234/build.ansi
```

It answers `200` `text/html` with the ANSI rendered in the same shell.

**Subfolder `index.html` (GitHub Pages style).** A subfolder holding `{dir}/index.html` is
servable at `GET /{hash}/{dir}/`, which serves `{dir}/index.html` raw (`200`,
`text/html; charset=utf-8`) and never serves a plain file named `{dir}`. An unslashed
`GET /{hash}/{dir}` serves an exact file `{dir}` when one exists; otherwise, if
`{dir}/index.html` exists, it answers `301` to `/{hash}/{dir}/` (preserving any query string
and percent-encoding) so relative links resolve under `{dir}/`. A subfolder without an
`index.html` — even one holding other files — falls through to the bin's `404` handling below
rather than redirecting or listing its files. On a protected bin, Basic Auth (`401`) runs
before any subfolder lookup or `301` redirect so folder existence does not leak. Malformed
slash shapes (`/{hash}//`, `/{hash}/./`, `/{hash}/a//`, `/{hash}/a/./`, `/{hash}/a/../`,
`/{hash}/../`) remain `400`.

A bin whose files include a `404.html` answers every `GET` of an unmatched path under it with
that file and a `404` status, which lets a single-page app serve its own error page from the
bin; a bin without one answers the `404 Not Found` page `bin content not found`. Only a
`GET` gets that treatment: a `DELETE` of a path nothing lives under answers the envelope's
`path not found` and never consults the fallback.

### `PUT` — upload a file

Key-checked; a protected bin also needs its Basic Auth. Every `PUT` body is capped at 100 MiB —
over it is the `413` envelope `body over 100 MiB`. A rejected path (an escaping or malformed
name) is the `400` envelope, and a `PUT` at the bare bin base is the `400` envelope `empty
path`. An upload lands
as a plain file, except one named as an archive, which unpacks instead: two usages, split
below. Both answer JSON, refusals included.

#### Plain uploads

Stores the body under the path and answers `201` (`200` when the path already existed) with
the file's JSON object — its `path`, `size` and `updated_at` — plus a `Location` naming the
path when the file was new.

```sh
curl -X PUT \
  -H "X-API-Key: $API_KEY" \
  -d '<h1>Hello</h1>' \
  {{ .Instance.URL }}/abc1234/index.html
```

It answers `201` with `Location: /abc1234/index.html` and the file's object:

```text
{"status":"ok","path":"index.html","size":13,"updated_at":"2026-11-17T09:15:00Z"}
```

From then on the bin base serves that file as its cover page.

```sh
curl -X PUT \
  -H "X-API-Key: $API_KEY" \
  -d '# Notes' \
  {{ .Instance.URL }}/abc1234/notes.md
```

It answers `201` with the object of `/abc1234/notes.md`. Repeating the same upload answers
`200` with the object of the replaced file and no `Location`.

```sh
curl -X PUT \
  -H "X-API-Key: $API_KEY" \
  --data-binary "$(make 2>&1)" \
  {{ .Instance.URL }}/abc1234/build.ansi
```

It answers `201` with the file's object.

#### Archive uploads unpack themselves

An upload whose cleaned path ends in `.zip`, `.tar`, `.tar.gz` or `.tgz` (either case) **and**
whose body starts with the matching archive magic is unpacked into the bin instead of stored
as one file. The format is taken from the body's magic rather than the extension, so a `.tgz`
holding a zip is unzipped, while an archive-looking name holding no archive magic is a
`400 not a zip, tar or tar.gz archive`. An archive body under an ordinary name stays just a
file. To keep an archive-named body raw regardless, append `?raw=1` to the upload URL — the
parameter's presence is what the server reads, so a bare `?raw`, an empty `?raw=` or any
value opts out the same way — and the bytes are stored and served unchanged.

The entries land under the upload name's parent directory: `PUT {{ .Instance.URL }}/abc1234/site/bundle.tar.gz`
with entries `index.html` and `css/app.css` creates `site/index.html` and `site/css/app.css`,
and an archive at the bin root unpacks to the root. The archive name itself is not stored and
no directory is created for it; every extracted file is an ordinary bin file from then on,
listed, served and rendered like any upload, and an `index.html` among the entries becomes
the bin's cover page.

Entry names are checked before anything is stored, on the name the archive itself wrote:

- A `.` or `..` segment anywhere, a name starting with `/`, a control character, a backslash
  (tar keeps them), or an over-long or over-deep name is refused by the same rules an
  ordinary upload name obeys. One leading `./` is stripped, because that is how `tar czf - .`
  names its files, and the entry naming the folder itself is checked and skipped.
- A regular file with no name at all is `400 archive contains an unnamed entry`. A tar
  header whose name field carries bytes past its NUL terminator is `400 archive contains an
  entry name with a NUL byte <name>`, because the archive reader would otherwise store that
  entry under the shortened name it stops at; the walk that reads those name fields reaches
  every header it can count, a size written the base-256 way included.
- Two shapes are judged by what the archive reader reads instead of by the raw bytes: an
  entry following a GNU sparse entry, whose extra blocks the walk cannot count past, and an
  entry whose name arrives in a GNU long name record. There the entry lands under that
  reader's shortened name, judged by the same rules.
- So an entry can never move a file out of the folder the archive lands in: `sub/../up.txt`
  under `site/bundle.zip` is a refusal, not `site/up.txt`, and `deep/../../evil.txt` never
  reaches the bin root. Every refusal answers `400` in the envelope naming the rule (`path
  must not escape
  the bin` and friends) and the bin stays exactly as it was.
- Symlink, hardlink, device and fifo entries (`archive contains a symlink <path>`) and
  entries a zip claims to have encrypted (`archive contains an encrypted entry <path>`) are
  refused the same loud way, as are duplicate paths (`archive contains duplicate path
  <path>`), an archive holding no files (`archive contains no files`) and bodies that are
  broken archives (`corrupt zip archive`, `corrupt tar archive`, `corrupt tar.gz archive`).
- A GNU sparse entry — what `tar --sparse` writes — is a regular file with holes and
  extracts as one: the holes fill out to the size the entry claims, and the caps below count
  the bytes it fills out to.

Inside the 100 MiB body cap, each entry unpacks to at most 100 MiB, one archive holds
at most 1000 entries and unpacks at most 512 MiB in total — checked while streaming, so a
decompression bomb stops at its caps instead of at the server's memory: a breach is `413
extracted file over 100 MiB`, `archive has over 1000 files` or `archive unpacks over 512 MiB`,
and nothing is stored.

A successful extraction stores all entries or none, replaces the paths it names and never
deletes anything the archive did not mention. It answers `201` when at least one path was new
and `200` when every path was a replacement, with a JSON object naming the counts; the
archive name itself was never stored, so there is no `Location`.

```sh
tar czf /tmp/bundle.tgz index.html css/app.css
```

```sh
curl -X PUT \
  -H "X-API-Key: $API_KEY" \
  --data-binary @/tmp/bundle.tgz \
  {{ .Instance.URL }}/abc1234/site/bundle.tgz
```

It answers `201` with the counts of the two landed files:

```text
{"status":"ok","created":2,"replaced":0}
```

Re-running the same upload answers `200` with `{"status":"ok","created":0,"replaced":2}`.

### `DELETE` — remove a file

Removes one file. Key-checked like `PUT`, carries no body. A path the bin does not hold
answers `404` in the envelope — `path not found`, the sentence that replaces the old plain
`unknown path` on this half of the surface.

```sh
curl -X DELETE \
  -H "X-API-Key: $API_KEY" \
  {{ .Instance.URL }}/abc1234/build.ansi
```

It answers `200` `application/json` listing what was removed — here
`{"status":"ok","deleted":["build.ansi"]}`.

## `/{hash}/{folder}/` — a folder in a bin

A path ending in a folder and a slash is the same routes over a whole subtree.

### `DELETE` — remove a folder

The trailing slash marks a folder and takes everything under it. Key-checked, carries no
body, and answers the same JSON as a file `DELETE`, listing every removed path.

```sh
curl -X DELETE \
  -H "X-API-Key: $API_KEY" \
  {{ .Instance.URL }}/abc1234/drafts/
```

It answers `200` with `{"status":"ok","deleted":["drafts/one.md","drafts/two.md"]}`.
