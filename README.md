<div align="center">

<img src="web/public/favicon.svg" alt="" width="96">

<h1>Docktrine</h1>

<p>Deploy apps to your own Docker nodes from the command line.</p>

[![License: MIT](https://img.shields.io/github/license/Zeptile/docktrine?color=c99a45)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)
![Svelte](https://img.shields.io/badge/UI-Svelte_5-FF3E00?logo=svelte&logoColor=white)
![Docker](https://img.shields.io/badge/runs_on-Docker-2496ED?logo=docker&logoColor=white)

[Quick start](#quick-start) · [Run locally](#run-locally) · [docktrine.yaml](docs/manifest.md) · [CLI](docs/cli.md) · [Access](docs/access.md) · [Gateway setup](deploy/README.md)

</div>

Describe an app in a `docktrine.yaml`, and one command builds its image, pushes
it to Docktrine's built-in registry, starts it on the right node and points its hostnames at
it through its own load balancer (or Nginx Proxy Manager).

A **node** is a compute node: a machine with Docker where your apps' code
actually runs, as containers. Docktrine itself runs on a gateway and reaches
each node over SSH.

```sh
docktrine deploy dev           # build, push, deploy, route hostnames
docktrine deploy preview       # a temporary copy of the current branch
docktrine logs prod -f
docktrine rollback prod
```

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/apps-dark.png">
    <img src="docs/assets/screenshots/apps-light.png" alt="The web UI listing every environment with its release, hostname, node and recent deploys" width="760">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/environment-dark.png">
    <img src="docs/assets/screenshots/environment-light.png" alt="Deployment history of an environment beside the log of a deploy" width="376">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/launch-dark.png">
    <img src="docs/assets/screenshots/launch-light.png" alt="Known apps ready to launch, such as Uptime Kuma, Plausible and Sentry" width="376">
  </picture>
</p>

<p align="center">
  <sub>Every environment at a glance, the log of each deploy, and ready-made setups for known apps.</sub>
</p>

## Features

- **Zero-downtime deploys** for single-image apps: if the new container
  isn't healthy and routed, the old one keeps serving.
  [Compose apps](docs/manifest.md#compose-apps) restart changed services.
- **One-command nodes**: run the command from Nodes → Add node on a
  fresh machine; it installs Docker and joins it over SSH, with nothing to
  edit on the gateway.
- **Preview environments** for any branch, with an optional expiry.
- **Built-in image registry** at your server's own address, behind its TLS, with
  per-app access and cleanup; or bring your own.
- **Encrypted secrets** that never live in your repository.
- **Volume backups** before setup commands, or before every upgrade if you
  choose, with [restore](docs/operations.md#backups).
- **App launcher** for Sentry, Plausible, Uptime Kuma and
  [more](docs/launching.md), or any container image or compose file.
- **Update checks** for new commits and image tags.
- **[Portainer import](docs/import-portainer.md)** that takes over running
  stacks and containers in place, keeping their volumes.
- **Web UI** with history, logs, rollbacks, [scoped access, teams and an audit log](docs/access.md), and logged shells
  into containers and nodes.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.svg">
    <img src="docs/assets/architecture.svg" alt="The CLI pushes images to a registry and calls the Docktrine server on the gateway. Docktrine deploys to each node over SSH, and Nginx Proxy Manager forwards visitors to the node's Traefik ingress, which routes by hostname to app containers." width="860">
  </picture>
</p>

A node reached over SSH needs only Docker and an SSH user: no agent and no
exposed Docker port. Each node runs one Traefik ingress that routes by hostname,
so adding an app never needs a new tunnel or port.
[More on how deploys work](docs/operations.md#how-deploys-work).

## Quick start

You need a Docktrine server on your gateway ([setup guide](deploy/README.md)),
and Go 1.23+ and Docker with `buildx` on your machine.

1. **Install the CLI.** Your Docktrine server hands out its own CLI, the same
   version as the server, for macOS, Linux and Windows. The command is also
   on your Account page in the web UI:

   ```sh
   curl -fsSL https://docktrine.example.com/cli.sh | sh
   ```

   On Windows that works in Git Bash; in PowerShell, run
   `irm https://docktrine.example.com/cli.ps1 | iex`.

   It installs `docktrine`, adds it to your `PATH` if needed, and offers to log
   in, which is the next step ([more on installing](docs/cli.md#install)). When
   the server is upgraded, `docktrine update` brings the CLI along. To build it
   from source instead:

   ```sh
   git clone https://github.com/Zeptile/docktrine.git && cd docktrine
   ./build.sh cli
   sudo install dist/docktrine-linux-amd64 /usr/local/bin/docktrine  # pick your platform
   ```

2. **Connect to your server.** Create an API key on your Account page in the web
   UI (ask an admin for an invite if you can't sign in), then log in and paste
   it. You do this once; see [Logging in](docs/cli.md#logging-in) for several
   servers and CI.

   ```sh
   docktrine login https://docktrine.example.com
   ```

3. **Nothing to set up for images.** `docktrine deploy` pushes to the
   [built-in registry](docs/server.md#built-in-registry) at your server's address and logs
   Docker in the first time.

4. **Write a manifest.** In your app's repository, run `docktrine init`. It
   finds your Dockerfile or compose file, the port, your node and your
   domain, and says what it assumed. A small one looks like this:

   ```yaml
   app: invoicer
   build:
     dockerfile: Dockerfile
   environments:
     prod:
       node: node1                      # a node name in Docktrine
       hostnames: [invoicer.example.com]
       port: 8080
       secrets: [DATABASE_URL]
       healthcheck: /healthz
   ```

5. **Set secrets and deploy.**

   ```sh
   docktrine secrets set prod DATABASE_URL=postgres://...
   docktrine deploy prod
   ```

## Run locally

To try Docktrine on your own machine, you need Go 1.23+ with a C compiler (for
SQLite), Node.js 18+ and Docker. From a clone of this repository:

```sh
(cd web && npm install && npm run build) && go run ./cmd/api
```

Open <http://localhost:3000> and sign in with the API key from
`data/initial-api-key`, created on first start. To work on the UI with hot
reload, see [Development](docs/development.md).

## Roadmap

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/roadmap-dark.svg">
    <img src="docs/assets/roadmap.svg" alt="Roadmap: shipped today, then a built-in load balancer replacing Nginx Proxy Manager, managed databases with replicas and snapshots, blob storage spread across nodes, static hosting with a CDN, and a compute queue" width="100%">
  </picture>
</p>

1. **[Load balancer](docs/roadmap/load-balancer.md).** TCP, UDP and HTTP
   routing from rules, mapped from your apps automatically, with replicas
   across nodes, failover and a WireGuard network. Replaces Nginx Proxy
   Manager.
2. **[Managed databases](docs/roadmap/managed-databases.md).** Like RDS on
   your own nodes: replicas across nodes, snapshots, hostnames and a UI to
   configure them.
3. **[Blob storage](docs/roadmap/blob-storage.md).** An object storage API
   spread across nodes, with sharding and protection against data loss.
4. **[Static hosting and CDN](docs/roadmap/static-hosting.md).** Sites and
   assets served from blob storage and cached on your nodes, like
   CloudFront.
5. **[Compute queue](docs/roadmap/compute-queue.md).** Jobs placed on any
   node with room, spare machines included, and retried elsewhere when a
   node goes away.

See the [roadmap](docs/roadmap.md) for why they come in this order.

## Documentation

| Guide | What's in it |
| --- | --- |
| [docktrine.yaml](docs/manifest.md) | Every field, images, Compose apps, previews, secrets |
| [Launching apps](docs/launching.md) | Known apps, Git stacks, preflight checks, setup commands, updates |
| [Dashboard](docs/dashboard.md) | What needs attention, node usage history and disk projections |
| [Operations](docs/operations.md) | How deploys work, backups and restores, shells |
| [Importing from Portainer](docs/import-portainer.md) | Taking over Portainer's stacks and containers, data included |
| [CLI reference](docs/cli.md) | Commands and their main flags |
| [MCP server](docs/mcp.md) | Controlling Docktrine from Claude Code and other AI assistants |
| [Releasing](docs/releasing.md) | Cutting a release, versioning, the release workflow |
| [Gateway setup](deploy/README.md) | Installing the server, users and API keys |
| [Migrating an existing install](docs/migrating.md) | Moving from NPM, SSH tunnels or published ports to the load balancer and private network |
| [Routes and the load balancer](docs/routes.md) | Custom routes, TCP and UDP, certificates, playbooks |
| [Private network](docs/network.md) | WireGuard between the gateway and nodes |
| [Server configuration](docs/server.md) | Environment variables |
| [Development](docs/development.md) | Running locally, tests, project layout |
| [Roadmap](docs/roadmap.md) | Upcoming milestones and their design notes |

## License

[MIT](LICENSE)
