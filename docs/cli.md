# CLI reference

## Install

Your Docktrine server hands out its own CLI, built from the same release, so
the two always match. On macOS or Linux:

```sh
curl -fsSL https://docktrine.example.com/cli.sh | sh
```

The command, with your server's address, is also on the Account page in the
web UI. The script picks the build for your OS and processor, checks it
against the server's checksums, and installs it to `/usr/local/bin` (asking
for your password if that needs `sudo`), or to `~/.local/bin` when there's no
`sudo`. To choose the directory:

```sh
curl -fsSL https://docktrine.example.com/cli.sh | DOCKTRINE_INSTALL_DIR=~/bin sh
```

The binaries themselves are at `/cli/docktrine-<os>-<arch>` (`darwin` or
`linux`, `amd64` or `arm64`), with their SHA-256 sums at `/cli/checksums.txt`.
A server run from source serves what `./build.sh cli` put in `dist/`.

## Versions and updates

`docktrine version` shows the CLI's version and, when `DOCKTRINE_API_URL` is
set, the server's, and whether they match. It needs no API key.

When the server is upgraded, update the CLI from it:

```sh
docktrine update          # replace this binary with the server's CLI
docktrine update --check  # only say whether they differ
```

`update` downloads next to the current binary and swaps it in at once. If the
binary's directory isn't writable (`/usr/local/bin`, say), it tells you to
run it with `sudo`.

Every API response carries the server's version in an `X-Docktrine-Version`
header, and `GET /api/version` returns it with the oldest CLI the server
still supports. When a released CLI and server differ, commands print one
warning:

```
warning: server is v0.4.0, this CLI is v0.3.2. Run "docktrine update".
```

A CLI older than the server supports stops with an error until you run
`docktrine update`. Development builds (`dev`, or a version like
`v0.4.0-3-gabc1234` between releases) aren't compared.

## Commands

Every command talks to the server named by `DOCKTRINE_API_URL`, using
`DOCKTRINE_API_KEY`. You can also pass `--api-url` and `--api-key`.

App commands read the app name from `docktrine.yaml` in the current
directory, or take `--app`. Preview commands target the current git branch,
or `--branch`.

| Command | What it does |
| --- | --- |
| `init [name]` | Write a starting `docktrine.yaml`. |
| `deploy <env>` | Build, push and deploy. Flags: `--tag`, `--no-build`, `--branch`, `--detach`. |
| `status` | What runs where, for this app. `--all` shows every app. |
| `history <env>` | Deployments of an environment, newest first. |
| `logs <env>` | Container logs. `-f` follows, `--tail N` limits lines. |
| `rollback <env>` | Redeploy the previous successful version, or the deployment given by `--to <id>`. |
| `destroy <env>` | Remove containers and hostnames. `--purge` also deletes volumes, except ones taken over from an import, which it lists. |
| `secrets list\|set\|unset <env>` | See [Secrets](manifest.md#secrets). |
| `nodes list\|add\|update\|remove` | Manage nodes, the compute machines your apps run on. `servers` still works as an alias. |
| `nodes join [name]` | Print a one-time command that turns a new machine into a node. `--ingress-port` (default 8880), `--address`. |
| `nodes health <name>` | Check that a node is reachable, and its Docker and ingress status. |
| `nodes ingress <name>` | Install or update the node's Traefik. `--port` (default 8880), `--bind`. |
| `nodes prune <name>` | Remove dangling images. `--all` removes every image no container uses, including ones Docktrine didn't create. |
| `keys list\|create\|rename\|revoke` | Manage API keys. See [Users and API keys](../deploy/README.md#users-and-api-keys). |
| `registry` | Where the [built-in registry](server.md#built-in-registry) is, how much it holds, and how to push to it. |
| `registry login` | Run `docker login` against the built-in registry with your API key, so `docker push` and `docker pull` work. `--new-key` makes a separate key for Docker. `deploy` does this by itself the first time. |
| `registry ls` | Repositories, with their size and last push. |
| `registry tags <repo>` | Tags of a repository: digest, size, platforms, who pushed it, and which environments run it. |
| `registry rm <repo>:<tag>` | Delete a tag. Asks first, and says if an environment runs it; `-y` doesn't ask. |
| `registry gc` | Free the space of layers no image uses, unfinished uploads, and untagged images. `--keep-untagged` keeps those. |
| `registry copy <image> [<name>[:<tag>]]` | Copy an image from another registry into the built-in one, with `docker pull`, `tag` and `push`. |
| `containers list\|start\|stop\|restart` | Act on individual containers of a node directly. |
| `import portainer --url <url>` | Show what would be imported from Portainer; `--apply` imports. Token in `PORTAINER_TOKEN`. See [Importing from Portainer](import-portainer.md#from-the-cli). |
| `version` | The CLI's version and the server's. See [Versions and updates](#versions-and-updates). |
| `update` | Replace the CLI with the server's. `--check` only reports. |
