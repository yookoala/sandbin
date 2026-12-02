# The container's working directory is /data — Decision

Decided 2026-12-02 with the partner. Plan:
[0037-container-workdir-data](../plans/0037-container-workdir-data.md). Amends
[0002-container-defaults](0002-container-defaults.md) and
[0008-ip-control-socket](0008-ip-control-socket.md).

## Why

The `ip` verbs locate the control socket as `<db>.sock`, where `--db` defaults to
`sandbin.db` resolved against the working directory. `podman exec` inherits the image's
`WORKDIR`, which the image never sets, so an exec lands in `/`. A server started by the
image's `CMD` (`serve --db /data/sandbin.db`) listens on `/data/sandbin.db.sock`, so a
bare `podman exec sandbin ip list` fails with `no sandbin serve listening on
sandbin.db.sock`, and every management run had to pass `--db /data/sandbin.db`. The
partner's goal: manage the block table from the container with no flag and no variable.

## The decisions

| Topic | Decision | Why |
|---|---|---|
| The image's `WORKDIR` | `WORKDIR /data` in the runtime stage, next to the line that creates and owns `/data`. | `podman exec` lands where the db lives, so the verbs' default `sandbin.db` resolves to `/data/sandbin.db` inside the volume. Zero flags, zero variables, no new code. |
| The `serve` CMD stays | `serve --db /data/sandbin.db` keeps its absolute path. | The CMD is already explicit; `WORKDIR` only moves exec'd sessions and relative invocations. |
| The docs | `docs/usages/sandbin-ip-blocking.md`'s "In the container" drops the "the image's working directory is `/`, so name that db" sentence and makes the bare `podman exec sandbin ip list` the shown example; `--db` stays named as the route for a db somewhere else. | The page documents the default that now works, and keeps the escape route for non-default db paths. |

## What this does not change

- Host-side behavior: a bare `sandbin ip list` outside the container still asks for
  `sandbin.db.sock` in its own working directory.
- The socket's placement rule (next to `--db`, [0008](0008-ip-control-socket.md)) and
  its HTTP shape.
- The `podman run` one-shot form, the quadlet unit and the env-file flow, which already
  passed absolute paths.
