# Roadmap

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/roadmap-dark.svg">
    <img src="assets/roadmap.svg" alt="Roadmap: shipped today, then a load balancer, managed databases and blob storage" width="860">
  </picture>
</p>

Docktrine today deploys apps and Compose stacks to Docker nodes. The next
three milestones turn it into a small platform: traffic, data and files,
each managed the way apps already are. They come in this order because each
one leans on the one before it. Managed databases need the load balancer
for stable TCP endpoints and failover, and blob storage reuses the
replication, placement and snapshot tooling built for databases.

| # | Milestone | Status | In short |
| --- | --- | --- | --- |
| 1 | [Load balancer](roadmap/load-balancer.md) | Next | TCP, UDP and HTTP routing from rules, mapped from apps automatically. Replaces Nginx Proxy Manager. |
| 2 | [Managed databases](roadmap/managed-databases.md) | Planned | Databases as a first-class resource, like RDS: replicas across nodes, snapshots, hostnames. |
| 3 | [Blob storage](roadmap/blob-storage.md) | Planned | An object storage API spread across nodes, with sharding and protection against data loss. |

These pages are starting points, not specs. Each one says what the milestone
is for, how it fits what exists, a first sketch of the design and the open
questions. Flesh them out into a design when the milestone starts.

## Principles for every milestone

- **Same model as apps.** A new resource is created, configured, deployed,
  backed up and destroyed the way an environment is, from the UI, the CLI,
  the API and MCP.
- **Automatic wiring.** Docktrine already knows the apps, nodes, ports and
  hostnames. New features read that instead of asking for it again.
- **Nodes over SSH, no agents where possible.** If a milestone does need
  something running on each node, it is a container Docktrine deploys and
  upgrades itself.
- **Safe by default.** Every change shows what it will do, can be rolled
  back, and takes a backup first when data is involved.
