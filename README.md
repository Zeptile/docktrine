<div align="center">

<img src="web/public/favicon.svg" alt="" width="96">

<h1>Docktrine</h1>

<p>Your own platform on your own servers: deploys, routing, a firewall,<br>a private network and managed databases, from one <code>docktrine.yaml</code>.</p>

[![Latest release](https://badgers.space/github/release/Zeptile/docktrine?icon=https://cdn.simpleicons.org/github/dcb768&color=a87b2e&label_color=3b3024&corner_radius=l&scale=1.1)](https://github.com/Zeptile/docktrine/releases/latest)
[![CI](https://badgers.space/github/checks/Zeptile/docktrine/main?label=CI&icon=https://cdn.simpleicons.org/githubactions/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)](https://github.com/Zeptile/docktrine/actions/workflows/ci.yml?query=branch%3Amain)
[![CVE scan: nightly](https://badgers.space/badge/CVE%20scan/nightly/a87b2e?icon=https://cdn.simpleicons.org/trivy/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)](https://github.com/Zeptile/docktrine/actions/workflows/security.yml)
[![License: MIT](https://badgers.space/github/license/Zeptile/docktrine?color=a87b2e&label_color=3b3024&corner_radius=l&scale=1.1)](LICENSE)<br>
![Go 1.27+](https://badgers.space/badge/_/Go%201.27%2B/3b3024?label=&icon=https://cdn.simpleicons.org/go/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)
![Svelte 5](https://badgers.space/badge/_/Svelte%205/3b3024?label=&icon=https://cdn.simpleicons.org/svelte/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)
![Docker](https://badgers.space/badge/_/Docker/3b3024?label=&icon=https://cdn.simpleicons.org/docker/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)
![Caddy](https://badgers.space/badge/_/Caddy/3b3024?label=&icon=https://cdn.simpleicons.org/caddy/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)
![WireGuard](https://badgers.space/badge/_/WireGuard/3b3024?label=&icon=https://cdn.simpleicons.org/wireguard/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)
![PostgreSQL](https://badgers.space/badge/_/PostgreSQL/3b3024?label=&icon=https://cdn.simpleicons.org/postgresql/dcb768&label_color=3b3024&corner_radius=l&scale=1.1)

**[Website](https://zeptile.github.io/docktrine/)** · [Quick start](#quick-start) · [Features](#features) · [Roadmap](#roadmap) · [docktrine.yaml](docs/manifest.md) · [CLI](docs/cli.md) · [Server setup](deploy/README.md)

</div>

Describe an app in a `docktrine.yaml`, and one command builds its image, pushes
it to Docktrine's built-in registry, starts it on the right node and points its
hostnames at it through Docktrine's own load balancer, with certificates. The
same file asks for replicas, a PostgreSQL database, or a private connection to
another app.

A **node** is a compute node: a machine with Docker where your apps' code
actually runs, as containers. Docktrine itself runs on a gateway and reaches
each node over SSH.

```sh
docktrine deploy dev           # build, push, deploy, route hostnames
docktrine deploy preview       # a temporary copy of the current branch
docktrine logs prod -f
docktrine rollback prod
docktrine db create shop-db    # a PostgreSQL server for your apps
docktrine connect              # reach private services from your laptop
```

<table>
  <tr>
    <td colspan="2" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/apps-dark.png">
        <img src="docs/assets/screenshots/apps-light.png" alt="Every environment with its release, hostname, recent deploys and replicas" width="100%">
      </picture>
      <br><sub><b><a href="docs/manifest.md">Apps</a></b>: every environment, its release and its replicas</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/routes-dark.png">
        <img src="docs/assets/screenshots/routes-light.png" alt="The Routes page, with a diagram of where requests go from the gateway to each node" width="100%">
      </picture>
      <br><sub><b><a href="docs/routes.md">Routes</a></b>: where requests go, from gateway to node</sub>
    </td>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/firewall-dark.png">
        <img src="docs/assets/screenshots/firewall-light.png" alt="The firewall: what it blocked in the last day, and the mode and rate limits of each route" width="100%">
      </picture>
      <br><sub><b><a href="docs/firewall.md">Firewall</a></b>: what was blocked, and each route's mode</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/network-links-all-dark.png">
        <img src="docs/assets/screenshots/network-links-all-light.png" alt="The private network: every app as a constellation, with the links between them" width="100%">
      </picture>
      <br><sub><b><a href="docs/network.md">Private network</a></b>: every app, and the links between them</sub>
    </td>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/database-dark.png">
        <img src="docs/assets/screenshots/database-light.png" alt="A managed database: its address, state, last snapshot, size and linked apps" width="100%">
      </picture>
      <br><sub><b><a href="docs/databases.md">Databases</a></b>: state, snapshots and linked apps</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/dashboard-dark.png">
        <img src="docs/assets/screenshots/dashboard-light.png" alt="The dashboard: what needs attention, traffic, node usage and backups" width="100%">
      </picture>
      <br><sub><b><a href="docs/dashboard.md">Dashboard</a></b>: what needs attention, before it breaks</sub>
    </td>
    <td width="50%" align="center" valign="top">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/environment-dark.png">
        <img src="docs/assets/screenshots/environment-light.png" alt="Deployment history beside the log of a deploy" width="100%">
      </picture>
      <br><sub><b><a href="docs/operations.md">Deploys</a></b>: the history, and the log of each one</sub>
    </td>
  </tr>
</table>

## Features

**Deploy**

- **Zero-downtime deploys** for single-image apps: if the new container
  isn't healthy and routed, the old one keeps serving.
  [Compose apps](docs/manifest.md#compose-apps) restart changed services.
- **[Replicas](docs/manifest.md#replicas)** across nodes, with health checks
  and failover when a node goes away.
- **[Preview environments](docs/manifest.md#preview-environments)** for any
  branch, with an optional expiry.
- **[App launcher](docs/launching.md)** for Sentry, Plausible, Uptime Kuma and
  more, or any container image or compose file.
- **[Built-in image registry](docs/server.md#built-in-registry)** behind your
  server's TLS, with per-app access and cleanup; or bring your own.
- **[Encrypted secrets](docs/manifest.md#secrets)** that never live in your
  repository, and update checks for new commits and image tags.

**Route and protect**

- **[Load balancer](docs/routes.md)** (Caddy) for HTTP, TCP and UDP, with
  automatic certificates. Routes come from your apps; anything else gets a
  custom route.
- **[Web application firewall](docs/firewall.md)** on HTTP routes: the OWASP
  Core Rule Set in detect or block, patches for known CVEs, and an event log
  you can act on.
- **[Image scanning](docs/firewall.md#vulnerable-images)** for known
  vulnerabilities, with deploy holds.
- **[Rate limits](docs/firewall.md#rate-limits) and [bans](docs/firewall.md#bans)**
  per visitor, with a preset for sign-in pages.

**Connect**

- **[Private network](docs/network.md)** (WireGuard) between the gateway and
  nodes, so nodes can sit behind NAT with no open ports.
- **[Private services](docs/manifest.md#private-services)**: apps declare what
  they offer (`private:`) and what they use (`uses:`), and reach each other by
  name. With isolation on, each node's firewall refuses everything else.
- **[Dial in](docs/network.md#your-devices)** from your laptop or phone with the
  WireGuard app, or with `docktrine connect`, to what your access allows.

**Keep data safe**

- **[Managed databases](docs/databases.md)**: PostgreSQL in one step, linked to
  an app with its own user, with daily snapshots on the node and in S3, and
  restore to any second they cover.
- **[Database replicas](docs/databases.md#read-replicas)** on other nodes, to
  read from, and to promote when a node is lost.
- **[Volume backups](docs/operations.md#backups)** before setup commands, or
  before every upgrade if you choose, with restore.

**Run it**

- **Web UI, CLI and API**, plus an [MCP server](docs/mcp.md) so an assistant
  such as Claude Code can deploy and look after your apps.
- **[Access](docs/access.md)** by role, team and scope, with an audit log.
  Admins can [view Docktrine as someone else](docs/access.md#viewing-as-someone-else).
- **[Passkeys and one-time codes](docs/access.md#second-factor)**, and API keys
  that expire and [ask you](docs/access.md#approving-what-a-key-does) before a
  sensitive action.
- **[Alerts](docs/alerts.md)** to a webhook, Discord, Slack, ntfy or email, and
  a heartbeat for when the server itself is down.
- **One-command nodes**: run the command from Nodes → Add node on a fresh
  machine; it installs Docker and joins it.
- **[Portainer import](docs/import-portainer.md)** that takes over running
  stacks and containers in place, keeping their volumes.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.svg">
    <img src="docs/assets/architecture.svg" alt="Deploys and visitors both arrive at one gateway. Docktrine deploys to the nodes over SSH, and the firewall and load balancer send visitors to each app's replicas, both through an encrypted WireGuard tunnel the nodes open themselves." width="860">
  </picture>
</p>

A node needs only Docker and an SSH user: no agent and no exposed Docker
port. The gateway's load balancer sends each hostname to the right node, where
one Traefik ingress routes it to the app's container, so adding an app never
needs a new tunnel or port.
[More on how deploys work](docs/operations.md#how-deploys-work).

## Quick start

You need a Linux server with a public address and ports 80 and 443 free, which
becomes the gateway, and a domain name you can point at it.

### 1. Install Docktrine

On the server, run:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash
```

The installer asks for the address you want, such as
`https://docktrine.example.com`, and shows what it will do before it does it. It
sets up Docker if it's missing, starts Docktrine and its load balancer, and
prints your first API key.

Already running a reverse proxy, or want to set it up by hand? See the
[install guide](deploy/README.md).

### 2. Sign in

Point the DNS for `docktrine.example.com`, and for your apps' hostnames, at the
server. Then open that address and sign in with the API key. The certificate is
created on your first visit.

Under **Access → People**, invite yourself as an admin to get an account of your
own ([more on accounts](deploy/README.md#users-and-api-keys)).

### 3. Add a node

Apps run on nodes. Open **Nodes → Add node** and run the command it shows on the
machine you want to use. It installs Docker if needed and connects the machine
to Docktrine ([more on nodes](deploy/README.md#add-nodes)).

### 4. Install the CLI

On your own computer, with your server's address:

```sh
curl -fsSL https://docktrine.example.com/cli.sh | sh
docktrine login https://docktrine.example.com
```

`login` asks for an API key, which you create on your Account page. On Windows,
run `irm https://docktrine.example.com/cli.ps1 | iex` in PowerShell instead of
the first line ([more on the CLI](docs/cli.md#install)).

### 5. Deploy an app

You need Docker with `buildx` on your computer to build the image. In your app's
folder, run:

```sh
docktrine init
```

It finds your Dockerfile or compose file and writes a `docktrine.yaml`. Check
that the node, hostname and port are right:

```yaml
app: invoicer
build:
  dockerfile: Dockerfile
environments:
  dev:
    node: node1
    hostnames: [invoicer.example.com]
    port: 8080
```

Then deploy it:

```sh
docktrine deploy dev
```

Your app is now live at its hostname. Run the same command to ship the next
version.

### Where to go next

- [Set secrets](docs/manifest.md#secrets), such as API tokens and passwords.
- [Add a PostgreSQL database](docs/databases.md#your-first-database).
- [Run replicas](docs/manifest.md#replicas) on several nodes.
- [Launch a ready-made app](docs/launching.md), such as Plausible or Uptime Kuma.
- [Connect Claude Code](docs/mcp.md#connect-a-client) or another assistant.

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
    <img src="docs/assets/roadmap.svg" alt="Roadmap: today, apps and stacks, zero-downtime deploys, backups, MCP, the load balancer, firewall, private network and security. Then managed databases (shipped), blob storage (next), static hosting and a compute queue (planned)" width="100%">
  </picture>
</p>

[Managed databases](docs/roadmap/managed-databases.md) are the latest to ship.
Next is [blob storage](docs/roadmap/blob-storage.md), then
[static hosting](docs/roadmap/static-hosting.md) and a
[compute queue](docs/roadmap/compute-queue.md), each building on the ones before
it. The [roadmap](docs/roadmap.md) says why in that order, and links the design of
everything that has shipped.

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
