# Decisions: increase upload size limit to 100 MiB

Amends `docs/decisions/0001-server-defaults.md` and `docs/decisions/0010-archive-upload.md`.
Planned in `docs/plans/0044-upload-size-limit-100mib.md`.

The original 1 MiB per-PUT cap (and 32 MiB archive unpacked cap) was designed for text-only
HTML/Markdown/ANSI previews and proved too small for prototypes containing images, fonts, or
multi-file archives of already-compressed assets.

| Point | Decision | Rationale |
|---|---|---|
| Per-PUT / per-file / compressed archive cap (`maxBodyBytes`) | Raise from **1 MiB** (`1 << 20`) to **100 MiB** (`100 << 20`) on both `sandbin` server and `sandbin-client`. | User ruling. Allows large single assets and `--archive` uploads of folders with incompressible media while staying well within SQLite's default 1 GB BLOB limit. |
| Archive total unpacked cap (`maxExtractTotal`) | Raise from **32 MiB** (`32 << 20`) to **512 MiB** (`512 << 20`) on both server and client; keep `maxArchiveEntries = 1000`. | User ruling. Must exceed `maxBodyBytes` (100 MiB) so compressed archives up to 100 MiB can unpack cleanly while still bounding decompression bombs. |
| Client HTTP timeout | Raise `sandbin-client`'s `http.Client.Timeout` from **30 seconds** to **5 minutes** (`5 * time.Minute`). | User ruling. Uploading 100 MiB over typical broadband/VPN uplinks easily exceeds 30 seconds. |
| JSON API body cap (`maxJSONBodyBytes`) | Unchanged (**64 KiB**). | JSON metadata requests under `/api/*` never carry file payloads. |
| Test strategy for large caps | Keep `maxBodyBytes` and `maxExtractTotal` as package-level `var`s defaulting to `100 << 20` and `512 << 20`; boundary/bomb tests scale limits down with `t.Cleanup` while dedicated tests pin the real defaults and upload real `> 1 MiB` payloads end-to-end. | Keeps `go test -race ./...` fast and memory-safe without weakening boundary coverage or changing production defaults. |
