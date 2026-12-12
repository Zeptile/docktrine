# Milestone 3: Distributed blob storage

**Status:** planned · **Depends on:** [load balancer](load-balancer.md),
[managed databases](managed-databases.md) · **Used by:**
[static hosting](static-hosting.md), [compute queue](compute-queue.md)

The same idea as managed databases, for files. Docktrine runs a blob
storage service across your nodes and exposes an object storage API. Data
is sharded and spread over several nodes, so it survives a disk or a node
failing. Buckets, keys and usage are managed from the UI, the CLI, the API
and MCP.

## Why

- Apps need somewhere to put uploads, media, exports and backups. Today
  that is a volume on one node: lost with the node, and it pins the app to
  that node.
- Docktrine's own backups (volumes, database snapshots) need an off-node
  home. Blob storage gives them one without a cloud account.
- Nodes usually have spare disk. Pooling it gives one large, redundant
  store.

## Goals

- **S3-compatible API** first, since nearly every app and library speaks it.
  Buckets, objects, multipart uploads, presigned URLs, versioning,
  lifecycle rules.
- **Spread across nodes.** Storage nodes are picked from Docktrine's nodes,
  with a disk or directory on each and a capacity limit.
- **Sharding and placement.** Objects are split and placed by a placement
  map, aware of nodes and, later, racks or sites. Rebalance when nodes join
  or leave, without downtime.
- **Data loss prevention.** Replication or erasure coding per bucket,
  checksums on write and read, background scrubbing and repair, and a clear
  view of what is at risk when a node is down.
- **Access.** Access keys per app, created as secrets and linked to
  environments like databases are. Bucket policies, public or private
  buckets.
- **Endpoints.** A hostname through the load balancer, with TLS, plus
  internal endpoints for apps on the nodes.
- **Visibility.** Usage per bucket and per node, traffic, health of each
  shard, repair progress.

## Non-goals (for now)

- A POSIX file system or block storage.
- Replication between separate Docktrine installations or regions.
- Every corner of the S3 API (Object Lock, S3 Select, and so on) on day one.

## How it fits

- A storage cluster is a resource like a database, with buckets inside it.
- It reuses node selection, preflight checks (disk), secrets for access
  keys, the load balancer for endpoints, and the dashboard's disk
  projections.
- Backups of volumes and database snapshots can target a bucket.
- [Static hosting](static-hosting.md) (milestone 4) serves sites from
  buckets, and the [compute queue](compute-queue.md) (milestone 5) keeps
  job inputs and outputs in them.

## Design sketch

- **Build or adopt.** Candidates: MinIO, Garage (small, built for
  self-hosted clusters of uneven nodes), SeaweedFS, Ceph RGW (powerful,
  heavy). Garage and SeaweedFS fit Docktrine's size best. Writing our own
  is possible, but data durability is hard to get right, so adopt first.
- **Deployment.** One storage container per node, deployed and upgraded by
  Docktrine, with its data on a directory or disk the user picks. Docktrine
  manages cluster membership, layout and keys through the engine's admin
  API.
- **Durability settings** per bucket or cluster: number of copies, or
  erasure coding (data + parity shards) once there are enough nodes.

## Phases

1. One cluster across several nodes, S3 API, buckets and keys from the UI,
   apps linked to buckets.
2. Backups and database snapshots stored in a bucket.
3. Rebalancing when nodes join or leave, scrubbing and repair views.
4. Erasure coding, versioning and lifecycle rules.

## Open questions

- Which engine, and does it work over Docker on SSH nodes without extra
  ports open between nodes?
- Nodes talk over the WireGuard network from the
  [load balancer milestone](load-balancer.md#wireguard-network-phase-2).
  Is its hub-and-spoke layout fast enough, or does storage need direct
  links between nodes from the start?
- What happens with two nodes, where erasure coding and quorum aren't
  possible?
- Do we expose any non-S3 API (WebDAV, a simple HTTP API)?
