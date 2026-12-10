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
`linux`, `amd64` or `arm64`; Windows builds end in `.exe`), with their SHA-256 sums at `/cli/checksums.txt`.
A server run from source serves what `./build.sh cli` put in `dist/`.

### Windows

In PowerShell:

```powershell
irm https://docktrine.example.com/cli.ps1 | iex
```

It installs `docktrine.exe` to `%LOCALAPPDATA%\Programs\docktrine` and adds
that to your user `PATH` (open a new terminal for other windows to see it).
To choose the directory, set `$env:DOCKTRINE_INSTALL_DIR` first. Then point
it at your server:

```powershell
$env:DOCKTRINE_API_URL = "https://docktrine.example.com"
$env:DOCKTRINE_API_KEY = "<your key>"
```

`setx` instead of `$env:` keeps them for new windows. The binaries are at
`/cli/docktrine-windows-amd64.exe` and `/cli/docktrine-windows-arm64.exe`.
Commands that build images need Docker Desktop, and `docktrine init` reads
the branch from Git, as on other systems.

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
run it with `sudo`. On Windows, which can't overwrite a running program, the
old binary is moved aside to `docktrine.exe.old` and deleted the next time
the CLI runs.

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
| `init [name]` | Write a starting `docktrine.yaml` from what's in the repo and on the server. See [init](#init). |
| `deploy <env>` | Build, push and deploy. Flags: `--tag`, `--no-build`, `--branch`, `--detach`. See [deploy](#deploy). |
| `status` | What runs where, for this app. `--all` shows every app. |
| `history <env>` | Deployments of an environment, newest first. |
| `logs <env>` | Container logs. `-f` follows, `--tail N` limits lines. |
| `rollback <env>` | Redeploy the previous successful version, or the deployment given by `--to <id>`. |
| `restart <env>` | Restart the environment's containers as they are, without deploying. |
| `destroy <env>` | Remove containers and hostnames. `--purge` also deletes volumes, except ones taken over from an import, which it lists. |
| `secrets list\|set\|unset <env>` | See [Secrets](manifest.md#secrets). |
| `nodes list\|remove` | List nodes, the machines your apps run on, or remove one from Docktrine (its containers keep running). Add or edit nodes with `nodes join` or on the Nodes page. |
| `nodes join [name]` | Print a one-time command that turns a new machine into a node. `--ingress-port` (default 8880), `--address`. |
| `nodes health <name>` | Check that a node is reachable, and its Docker and ingress status. |
| `nodes ingress <name>` | Install or update the node's Traefik. `--port` (default 8880), `--bind`. |
| `nodes prune <name>` | Remove dangling images. `--all` removes every image no container uses, including ones Docktrine didn't create. |
| `keys list\|create\|rename\|revoke` | Manage API keys. See [Users and API keys](../deploy/README.md#users-and-api-keys). |
| `registry` | Where the [built-in registry](server.md#built-in-registry) is and how much it holds. Logs Docker in to it with your API key if it isn't already, so `docker push` and `docker pull` work. |
| `registry ls` | Repositories, with their size and last push. |
| `registry tags <repo>` | Tags of a repository: digest, size, platforms, who pushed it, and which environments run it. |
| `registry rm <repo>:<tag>` | Delete a tag. Asks first, and says if an environment runs it; `-y` doesn't ask. |
| `import portainer --url <url>` | Show what would be imported from Portainer; `--apply` imports. Token in `PORTAINER_TOKEN`. See [Importing from Portainer](import-portainer.md#from-the-cli). |
| `version` | The CLI's version and the server's. See [Versions and updates](#versions-and-updates). |
| `update` | Replace the CLI with the server's. `--check` only reports. |

## init

`docktrine init` looks before it writes:

- **How the app builds.** A compose file (`compose.yaml`, `docker-compose.yml`, ...)
  makes a compose app; otherwise it builds `./Dockerfile`.
- **The port.** From `ports:` or `expose:` in the compose file, `EXPOSE` in the
  Dockerfile, or 80 for an nginx, Caddy or Apache image. For compose apps,
  hostnames route to a service named `web`, `frontend`, `app` and the like, or
  else the first with ports.
- **Secrets.** Variables the compose file uses without a default, such as
  `${POSTGRES_PASSWORD}`, are listed under `secrets`.
- **Node and domain**, when `DOCKTRINE_API_URL` is set: the default node (or
  the only one), and a hostname under the domain your other apps already use,
  so with `blog.dev.example.com` deployed, a new app gets `<app>.dev.example.com`.

It prints what it assumed. Check the file over, then `docktrine deploy dev`.

## deploy

- **Images are built for the node.** Without a `platform` in the manifest,
  the CLI asks the server what the environment's node runs (say `linux/amd64`)
  and builds for that, whatever the machine you deploy from.
- **Building on a different processor.** From an arm64 machine (an Apple
  Silicon Mac, say) to an amd64 node, `RUN` steps need Docker to emulate amd64.
  Without it they fail with `exec format error`, and the CLI says how to fix
  it: install emulation once with
  `docker run --privileged --rm tonistiigi/binfmt --install amd64`, or
  cross-compile in the Dockerfile (`FROM --platform=$BUILDPLATFORM`).
- **Compose services with `build:`** are built and pushed as
  `<registry>/<app>-<service>:<tag>`, and the node runs those images. See
  [Compose apps](manifest.md#compose-apps).
- **Registry login** happens by itself: the first time, and again if the
  registry refuses Docker's saved login.
