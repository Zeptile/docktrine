# Milestone 5: Managed databases

**Status:** planned · **Depends on:** [load balancer](load-balancer.md)

Apps are an abstraction over containers and Compose stacks. A managed
database is the same idea for databases: under the hood it runs in
containers on your nodes, but Docktrine adds the tooling and UI around it.
Replicas across nodes, snapshots and restores, stable hostnames,
configuration, users and monitoring. Think AWS RDS, on your own hardware.

## Why

- Today a database is a service inside an app's Compose stack, or a
  separate app. Backups stop the whole environment, there are no replicas,
  and upgrading the engine is manual and risky.
- Most apps launched from the catalog (Sentry, Plausible, Umami, Gitea)
  bring their own database. Sharing one managed database, backed up and
  replicated properly, is safer and uses less memory.
- Database work is where mistakes cost the most. It deserves guard rails:
  previews of changes, backups before every risky step, and restores you
  can test.

## Goals

- **Engines.** Start with PostgreSQL. Then MySQL/MariaDB and Redis/Valkey.
  Others (MongoDB, ClickHouse) once the model is proven.
- **Create in one step.** Pick an engine, a version, a size and a node.
  Docktrine creates the container, volume, credentials (as secrets) and
  hostname.
- **Replicas across nodes.** Read replicas on other nodes, with lag shown in
  the UI. Promote a replica by hand, then automatic failover once it is
  safe.
- **Snapshots.** Scheduled and on-demand, without stopping the database
  (`pg_basebackup`, `pg_dump`, WAL archiving for point-in-time restore).
  Keep them on the node, on another node, or on any S3-compatible
  storage, Docktrine's own [blob storage](blob-storage.md) included once
  it exists. Databases don't wait for it.
- **Restores.** Into the same database, or into a new one to test or to
  clone production into a preview environment.
- **Hostnames.** A stable name per database and one for its replicas
  (`shop-db.internal`, `shop-db-ro.internal`), routed by the load balancer,
  that follows the primary after a failover.
- **Connect apps.** Link a database to an environment and its connection
  string arrives as a secret, rotated by Docktrine when asked.
- **Configure from the UI.** Engine settings with sensible presets,
  databases and users, extensions, connection limits, maintenance windows.
- **Upgrades.** Minor versions in place with a snapshot first. Major
  versions through a new database and a replica or dump, then a switch.
- **Monitoring.** Size, connections, slow queries, replication lag, disk
  projections, in the dashboard.

## Non-goals (for now)

- Multi-primary or globally distributed databases.
- Running databases on hosts Docktrine doesn't manage.
- A query editor. A shell into `psql` through the existing console is
  enough at first.

## How it fits

- A database is a new kind of resource next to apps, with its own pages,
  CLI commands (`docktrine db ...`), API and MCP tools.
- It reuses nodes, secrets, the console, the backup storage and the
  dashboard's usage history.
- The load balancer gives each database TCP endpoints and moves them on
  failover.
- Preflight checks warn about RAM, disk and port conflicts before a
  database is created, like they do for apps.

## Design sketch

- **Engine drivers.** Each engine implements one interface: create, add
  replica, promote, snapshot, restore, apply settings, upgrade, health.
  PostgreSQL first, with streaming replication.
- **Containers.** Official images, a named volume per instance, settings
  passed as files Docktrine writes. Labels mark them as managed so the
  rest of Docktrine leaves them alone.
- **Failover.** Start with manual promotion. Automatic failover needs a
  view from more than one place to avoid split brain: Docktrine plus a
  witness, or Patroni-style leader election.
- **Snapshots** go through a helper container that streams to the backup
  target, the same pattern as today's volume backups but without stopping
  the database.

## Phases

1. PostgreSQL on one node: create, connect to apps, users, snapshots,
   restores, hostnames.
2. Read replicas on other nodes, manual promotion.
3. Point-in-time restore, off-node snapshot storage.
4. Automatic failover.
5. More engines.

## Open questions

- Build on an operator-like tool (Patroni, Stolon, Percona) or write our own
  orchestration over Docker?
- Can a catalog app (Sentry, for example) use a managed database instead of
  its own, without forking its Compose file?
- How do internal hostnames resolve: the load balancer, a DNS server
  Docktrine runs, or Docker networks spanning nodes?
- What is the minimum number of nodes for automatic failover?
- How are settings validated before they are applied?
