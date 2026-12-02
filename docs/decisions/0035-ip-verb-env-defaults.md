# The `ip` verbs read `SANDBIN_DB` and `SANDBIN_SOCKET` — Decision

Decided 2026-12-02 with the partner. Plan:
[0038-ip-verb-env-defaults](../plans/0038-ip-verb-env-defaults.md). Amends
[0008-ip-control-socket](0008-ip-control-socket.md).

## Why

The `ip` verbs located the control socket from `--db`/`--socket` alone, with the
built-in default (`sandbin.db` in the working directory) as the only fallback.
`serve` reads its settings from environment variables through urfave's `EnvVars`;
the container sets its settings that way. The management verbs were the one half
without that route, so every containerized management run had to pass `--db` by
hand. The partner wants `podman exec sandbin ip list` to work with no flag and no
variable, and wants the deployment to be able to steer the verbs without editing
any command line.

## The decisions

| Topic | Decision | Why |
|---|---|---|
| `--db` reads `SANDBIN_DB` | Precedence: flag, then `$SANDBIN_DB`, then `sandbin.db`. | Mirrors `serve`'s env-var pattern; a deployment places its db wherever it wants and the verbs follow without a flag. |
| `--socket` reads `SANDBIN_SOCKET` | Precedence: flag, then `$SANDBIN_SOCKET`, then the `--db` path plus `.sock`. | The same variable name `serve`'s own `--socket` already reads, so one variable names the same socket on both sides of the family. |
| The image sets `ENV SANDBIN_DB=/data/sandbin.db` | In the runtime stage, next to the `WORKDIR /data` of decision 0034. | A bare `podman exec` reaches the default db from any working directory, including one overridden with `-w`; the env file can override per deployment. |
| `serve`'s `--db` stays flag-only | `serve` reads no `SANDBIN_DB`. | The image pins `serve` to its absolute db path through its `CMD`; widening `serve`'s env surface is a separate decision. The variables are the management side's convenience. |
| The env example | `deploy/sandbin.env.example` gains a commented `SANDBIN_DB` line. | Discoverable without changing any default. |
| The docs | `docs/usages/sandbin-ip-blocking.md`: the verb section names the variables and their precedence; "In the container" names the image's `WORKDIR` and `ENV`. | The page that owns the `ip` family owns its configuration. |

## What this does not change

- Host behavior with no variables set: a bare `sandbin ip list` still asks for
  `sandbin.db.sock` in its working directory.
- The socket's placement rule and its HTTP shape (0008).
- `serve`'s flags and its environment variables.
