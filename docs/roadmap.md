# Roadmap

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/roadmap-dark.svg">
    <img src="assets/roadmap.svg" alt="Roadmap: today, apps and stacks, zero-downtime deploys, backups, MCP, the load balancer, firewall, private network and security. Then managed databases (shipped), the storage layer (next), static hosting and a compute queue (planned)" width="100%">
  </picture>
</p>

Docktrine today deploys apps and Compose stacks to Docker nodes. Eight
milestones turn it into a small platform: traffic, security, private
networking, data, files, sites and background work, each managed the way
apps already are. They come in this order because each one leans on the
ones before it. The firewall runs inside the load balancer, and comes first
because every app with a hostname is exposed today. Private services give
apps, and the people who run them, stable names on the WireGuard network
with rules on who may connect, which databases then use. Security comes
before the platform holds data: accounts, keys and alerts have to be ready
for that. Managed databases need the load balancer
for stable TCP endpoints and failover; their off-node snapshots go to any
S3-compatible storage, so they don't wait for the storage layer. The storage
layer then gives Docktrine's own database, backups and images a place off their
machine, and apps buckets and SQLite that survives a lost node.
Static hosting serves files from its buckets through the load balancer.
The compute queue runs jobs on the scheduler and private network from the
load balancer milestone, with inputs and outputs in buckets.

| # | Milestone | Status | In short |
| --- | --- | --- | --- |
| 1 | [Load balancer](roadmap/load-balancer.md) | Shipped | TCP, UDP and HTTP routing from rules, mapped from apps automatically, on Caddy, with replicas, failover and a WireGuard network between nodes. Replaces Nginx Proxy Manager: see [migrating](migrating.md). Several gateways and removing NPM support are [future improvements](roadmap/load-balancer.md#future-improvements). |
| 2 | [Web application firewall](roadmap/waf.md) | Shipped | OWASP rules on every HTTP route, patches for known CVEs, image scanning, and an event log of what was blocked: see [the firewall](firewall.md). |
| 3 | [Private services and dial-in](roadmap/private-network.md) | Shipped | Apps declare `private:` and `uses:` and Docktrine enforces them on every node; people dial in from their own devices or with `docktrine connect`: see [the private network](network.md). |
| 4 | [Security](roadmap/security.md) | Shipped | [Alerts](alerts.md) by webhook and email, passkeys and one-time codes, [keys](access.md#api-keys) that expire and ask their owner, and [rate limits](firewall.md#rate-limits) and [bans](firewall.md#bans) on HTTP routes. |
| 5 | [Managed databases](roadmap/managed-databases.md) | Shipped | PostgreSQL as a resource next to apps: linked with a user of its own, snapshots on the node and in S3, restore to any second, replicas and promotion by hand: see [managed databases](databases.md). Automatic failover, other engines and major upgrades are for later. |
| 6 | [Storage layer](roadmap/blob-storage.md) | Next | One layer for Docktrine's own database, backups and images, and for apps' buckets and SQLite: on local disk, outside S3, or a cluster with three copies on your own nodes. |
| 7 | [Static hosting and CDN](roadmap/static-hosting.md) | Planned | Sites and assets served from buckets and cached on the load balancer instances, like CloudFront. |
| 8 | [Compute queue](roadmap/compute-queue.md) | Planned | Jobs placed on any node with room, spare machines included, and retried elsewhere when a node goes away. |

These pages are starting points, not specs. Each one says what the milestone
is for, how it fits what exists, a first sketch of the design and the open
questions. Flesh them out into a design when the milestone starts.

## Principles for every milestone

- **Same model as apps.** A new resource is created, configured, deployed,
  backed up and destroyed the way an environment is, from the UI, the CLI,
  the API and MCP.
- **One entry in the UI's navigation.** A new resource's page is one item
  in `web/src/lib/nav.ts`, in its group: Jobs under Compute, the private
  Network under Infrastructure, Sites and the Firewall under Traffic, Databases and Storage
  under Data. The sidebar, the phone menu and Go to (⌘K) all
  read that list.
- **Automatic wiring.** Docktrine already knows the apps, nodes, ports and
  hostnames. New features read that instead of asking for it again.
- **Nodes over SSH, no agents where possible.** If a milestone does need
  something running on each node, it is a container Docktrine deploys and
  upgrades itself.
- **Safe by default.** Every change shows what it will do, can be rolled
  back, and takes a backup first when data is involved.
