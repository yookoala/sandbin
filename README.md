<img src="docs/assets/sandbin-logo.svg" width="100" alt="Sandbin logo" />

# Sandbin

[![CI status](https://github.com/yookoala/sandbin/actions/workflows/ci.yml/badge.svg?branch=main&event=push)](https://github.com/yookoala/sandbin/actions/workflows/ci.yml?query=branch%3Amain)

A simple PUT/GET server for CLI agents in sandbox to submit HTML / ANSI mock up previews
or simple prototyping.

With a fixed pre-shared API key, a client may use POST to create a bin (for a collection
of preview pages) with a randomly assigned hash path. Then a client may PUT markdown /
HTML / ANSI text to subpaths of the bin.

Client may specify additional password protections (Basic Auth) to the bin it created.

The base path of the bin, if not specified with an index.html, will automatically has
directory listing for the items in it.

A bin can also say what it holds: a one-line title and description, set when it is created,
edited afterwards with PATCH, and read back at the bin base.

All contents are stored in a single sqlite file. A db written before metadata existed gains the
columns for it the next time a `serve` opens it, so upgrading needs no manual step.

## Quick start

### 1. Run the server

<details>
<summary>Run it directly — needs Go on the server machine</summary>

```sh
make                                                 # -> dist/sandbin-server and dist/sandbin
SANDBIN_API_KEY=your-key ./dist/sandbin-server serve # listens on :8080
```

Flags, the API key settings, and version stamping: [Running the server](docs/usages/sandbin-serve.md).

</details>

<details>
<summary>Run it as a container (podman or docker) — needs no source and no Go</summary>

```sh
docker pull ghcr.io/yookoala/sandbin:latest
docker run -d -p 8080:8080 -v sandbin-data:/data -e SANDBIN_API_KEY=your-key ghcr.io/yookoala/sandbin:latest
```

Podman (the documented home of the image), the `0600` env-file for the key, quadlet services,
and building from source: [Running with podman](docs/usages/sandbin-podman.md).

</details>

### 2. Verify the installation

Open `http://your-server:8080/` in a browser: the Sandbin landing page answers. The same
documentation you are reading is served live at `http://your-server:8080/docs`.

### 3. Set up your agent

On the landing page, pick the harness your agent uses and it prints the install command for
the latest skill. Copy that command and run it once in each project directory to upload from:

```sh
cd ~/work/my-project
curl -fsSL http://your-server:8080/skills/sandbin-preview/install.sh | bash
```

It installs the agent skill and its `sandbin` binary into
`$HOME/.agents/skills/sandbin-preview`, and at a terminal asks for the API key once, saving it
and the server address into that directory's `.sandbin.yaml`. Details:
[the client docs](docs/usages/sandbin-client.md).

## Documentation

Usage docs come in two sets, each with its own summary and content table:

- **[docs/usages/sandbin.md](docs/usages/sandbin.md)** — the server: running it, the HTTP API,
  the API key lockout, running it with podman, managing blocked addresses.
- **[docs/usages/sandbin-client.md](docs/usages/sandbin-client.md)** — the client: uploading and
  deleting previews, pointing it at a server, and the agent skill + one-line installer.

A running server hosts these same pages under `/docs`: the hub at `/docs/`, the two summaries at
`/docs/sandbin.html` and `/docs/sandbin-client.html`, and every page each set covers at its own
`/docs/<name>.html`.

An agent learns the client from the skill the Quick start installed; it can also be fetched
from any running server at `GET /skills/sandbin-preview/SKILL.md`.

# License

This software is licensed under the MIT License. You can find a copy of the license [here](LICENSE.md).
