# Decisions: subfolder `index.html` and trailing-slash `GET` resolution

A visitor opening `https://host/{hash}/mypath/` where `mypath/index.html` exists previously hit
`400 Bad Request` (`path must not contain ., .., // or a trailing slash`), and opening
`https://host/{hash}/mypath` hit `404`. Planned in `docs/plans/0040-subfolder-index-html.md`.

| Point | Decision | Rationale |
|---|---|---|
| Folder style | **GitHub Pages style**: only a subfolder containing `index.html` (`{dir}/index.html`) is servable as a folder. A subfolder holding other files without `index.html` falls through to the bin's `404` handling (root `404.html` if present, else `bin content not found`). | User ruling. Avoids hijacking SPA client-side routes that happen to share a prefix with an asset folder (e.g. `docs/diagram.png` with no `docs/index.html`). |
| `GET /{hash}/{dir}/` | Serve `{dir}/index.html` raw with `200 OK` and `Content-Type: text/html; charset=utf-8` (matching root `index.html`). If `{dir}/index.html` does not exist — even if a plain file named `{dir}` exists — fall through to `404` (root `404.html` or pretty 404 page). | A trailing slash always addresses a folder, never a plain file. |
| `GET /{hash}/{dir}` (no slash) | Exact file `{dir}` wins (`200 OK`). Otherwise, if `{dir}/index.html` exists, answer `301 Moved Permanently` to `/{hash}/{dir}/` (preserving any `?query` string and percent-encoding). Otherwise fall through to `404`. | Standard Apache/Nginx/GitHub Pages canonical URL behavior so relative links inside `{dir}/index.html` resolve under `{dir}/`. Matches the bin-root redirect (`GET /{hash}` → `301 /{hash}/`) from decision `0013`. |
| Auth order on protected bins | `binAuthorized` (`401`) runs **before** checking `{dir}` or `{dir}/index.html` and before issuing any `301` redirect. | User ruling. Unlike the bin root (whose existence is already public), subfolder existence inside a password-protected bin is private content and must not leak via `301` vs `404`. |
| Malformed paths & non-GET methods | `cleanPath` stays strict for `PUT`, archive entries, and `DELETE` (which continues to use a single trailing slash as the folder-delete marker). On `GET`, only a single non-empty, non-`.` trailing slash is treated as a folder lookup: `GET /{hash}//`, `GET /{hash}/./`, `GET /{hash}/a//`, `GET /{hash}/a/./`, `GET /{hash}/a/../`, and `GET /{hash}/../` stay `400 Bad Request`. Non-GET methods never redirect. | Prevents path-normalization confusion (`/{hash}//` must never alias `/{hash}/`) and preserves write-path safety. |
| Scope of `404.html` | Unchanged from decision `0013`: only the root `404.html` is consulted on a miss. Nested `{dir}/404.html` remains an ordinary file. | Keeps SPA fallback simple and predictable. |
