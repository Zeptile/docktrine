<div align="center">

<img src="web/public/favicon.svg" alt="" width="96">

<h1>Docktrine</h1>

<p>Deploy apps to your own Docker nodes from the command line.</p>

[![License: MIT](https://img.shields.io/github/license/Zeptile/docktrine?color=c99a45)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![Svelte](https://img.shields.io/badge/UI-Svelte_5-FF3E00?logo=svelte&logoColor=white)
![Docker](https://img.shields.io/badge/runs_on-Docker-2496ED?logo=docker&logoColor=white)

[Quick start](#quick-start) · [Run locally](#run-locally) · [docktrine.yaml](docs/manifest.md) · [CLI](docs/cli.md) · [Access](docs/access.md) · [Gateway setup](deploy/README.md)

</div>

Describe an app in a `docktrine.yaml`, and one command builds its image, pushes
it to Docktrine's built-in registry, starts it on the right node and points its
hostnames at it through Docktrine's own load balancer, with certificates.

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
    <img src="docs/assets/screenshots/apps-light.png" alt="Every environment with its release, hostname, recent deploys and replicas" width="760">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/routes-dark.png">
    <img src="docs/assets/screenshots/routes-light.png" alt="The Routes page, with a diagram of where requests go from the gateway to each node" width="376">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/route-dark.png">
    <img src="docs/assets/screenshots/route-light.png" alt="One route with two healthy backends and a backup" width="376">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/dashboard-dark.png">
    <img src="docs/assets/screenshots/dashboard-light.png" alt="The dashboard: what needs attention, traffic, node usage and backups" width="376">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/environment-dark.png">
    <img src="docs/assets/screenshots/environment-light.png" alt="Deployment history beside the log of a deploy" width="376">
  </picture>
</p>

<p align="center">
  <sub>Every environment at a glance, routes and failover on the built-in load balancer, a dashboard that warns early, and the log of each deploy.</sub>
</p>

## Features

- **Zero-downtime deploys** for single-image apps: if the new container
  isn't healthy and routed, the old one keeps serving.
  [Compose apps](docs/manifest.md#compose-apps) restart changed services.
- **[Built-in load balancer](docs/routes.md)** (Caddy) for HTTP, TCP and
  UDP, with automatic certificates. Routes come from your apps; anything
  else gets a custom route.
- **[Web application firewall](docs/firewall.md)** on every HTTP route:
  the OWASP Core Rule Set in detect or block, virtual patches for known
  CVEs, an event log you can act on, and image scanning with deploy holds.
- **[Rate limits](docs/firewall.md#rate-limits) and [bans](docs/firewall.md#bans)**
  per visitor, with a preset for sign-in pages.
- **[Alerts](docs/alerts.md)** to a webhook, Discord, Slack, ntfy or email, and a
  heartbeat for when the server itself is down.
- **[Passkeys and one-time codes](docs/access.md#second-factor)**, and API keys
  that expire and [ask you](docs/access.md#approving-what-a-key-does) before a
  sensitive action.
- **[Replicas](docs/manifest.md#replicas)** across nodes, with health checks
  and failover when a node goes away.
- **[Private network](docs/network.md)** (WireGuard) between the gateway and
  nodes, so nodes can sit behind NAT with no open ports.
- **[Private services](docs/manifest.md#private-services)**: apps declare in
  `docktrine.yaml` what they offer (`private:`) and what they use (`uses:`),
  reach each other by name (`prod.shop-db.internal:5432`), and everything
  else is refused in each node's firewall.
- **[Managed databases](docs/databases.md)**: PostgreSQL in one step, linked to
  an app with its own user, with snapshots on the node and in S3, restore to any
  second, replicas on other nodes, and promotion when a node is lost.
- **Dial in** from your laptop or phone with the WireGuard app, or with
  `docktrine connect`, and reach the private services and hostnames your
  access allows.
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
    <img src="docs/assets/architecture.svg" alt="The CLI pushes images and deploys to the gateway, which runs Docktrine, its load balancer and a WireGuard hub. Nodes dial out to the hub from anywhere. Docktrine deploys to them over SSH through the tunnel, and the load balancer forwards visitors to each node's Traefik ingress or straight to a TCP or UDP app, across replicas on several nodes." width="860">
  </picture>
</p>

A node needs only Docker and an SSH user: no agent and no exposed Docker
port. The gateway's load balancer sends each hostname to the right node, where
one Traefik ingress routes it to the app's container, so adding an app never
needs a new tunnel or port.
[More on how deploys work](docs/operations.md#how-deploys-work).

## Quick start

You need a Docktrine server on your gateway ([setup guide](deploy/README.md)),
and Go 1.27+ and Docker with `buildx` on your machine.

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

To try Docktrine on your own machine, you need Go 1.27+ with a C compiler (for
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
    <img src="docs/assets/roadmap.svg" alt="Roadmap: shipped today, a built-in load balancer, a web application firewall with an event log, private services with dial-in from your devices, security with passkeys, alerts, rate limits and bans, and managed databases with snapshots, restores and replicas, then blob storage spread across nodes (next), static hosting with a CDN, and a compute queue" width="100%">
  </picture>
</p>

The [load balancer](docs/roadmap/load-balancer.md), the
[web application firewall](docs/roadmap/waf.md),
[private services with dial-in](docs/roadmap/private-network.md),
[security](docs/roadmap/security.md) and
[managed databases](docs/roadmap/managed-databases.md) have shipped. Next:
[blob storage](docs/roadmap/blob-storage.md), then
[static hosting](docs/roadmap/static-hosting.md) and a
[compute queue](docs/roadmap/compute-queue.md), each building on the ones
before it. The [roadmap](docs/roadmap.md) says why in that order.

## Documentation

The same guides are on the [website](https://zeptile.github.io/docktrine/)
and under **Docs** in the web UI.

| Start here | |
| --- | --- |
| [Install the server](deploy/README.md) | The gateway, nodes, users, upgrades |
| [docktrine.yaml](docs/manifest.md) | Every field, Compose apps, replicas, previews, secrets |
| [CLI](docs/cli.md) | Install, log in, every command |
| [Launching apps](docs/launching.md) | Known apps, Git stacks, preflight checks, updates |

| Running it | |
| --- | --- |
| [Deploys, backups and shells](docs/operations.md) | How deploys work, backups and restores |
| [Managed databases](docs/databases.md) | PostgreSQL: links, users, import, snapshots, restore, replicas, a lost node |
| [Routes and the load balancer](docs/routes.md) | Custom routes, TCP and UDP, certificates, troubleshooting |
| [The firewall](docs/firewall.md) | Detect and block, exclusions, virtual patches, rate limits, bans, image scanning |
| [Private network](docs/network.md) | WireGuard, private services, isolation, your devices, `docktrine connect` |
| [Dashboard](docs/dashboard.md) | What needs attention, usage and disk projections |
| [Alerts](docs/alerts.md) | Webhooks, Discord, Slack, ntfy and email; the heartbeat; checking signatures |
| [Access and audit log](docs/access.md) | Roles, scoped grants, teams, passkeys and codes, API keys |
| [MCP server](docs/mcp.md) | Running Docktrine from Claude Code and other assistants |
| [Server configuration](docs/server.md) | Environment variables, the built-in registry |
| [Migrating an existing install](docs/migrating.md) | From Nginx Proxy Manager or SSH tunnels |
| [Moving from Portainer](docs/import-portainer.md) | Taking over stacks and containers, data included |

Working on Docktrine itself: [Development](docs/development.md) and
[Releasing](docs/releasing.md).

## License

[MIT](LICENSE)
