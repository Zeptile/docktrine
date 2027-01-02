# Milestone 6: The storage layer

**Status:** next · **Depends on:** [load balancer](load-balancer.md),
[managed databases](managed-databases.md) · **Used by:**
[static hosting](static-hosting.md), [compute queue](compute-queue.md) ·
**Steps:** [progress](blob-storage-progress.md)

One storage layer that Docktrine uses for its own database, backups and
images, and that apps use for buckets and SQLite. It is for anyone who runs
apps on their own servers, from one machine to many, and grows by adding
nodes.

This is the design: what and why. Names, formats, tables and every step that
can be interrupted are in [the storage layer in detail](blob-storage-details.md),
and every screen in [the storage screens](blob-storage-screens.md).
What it says about other programs was checked
in the [trial](blob-storage-trial.md). The engine is
Garage, [chosen after the trial](#findings-and-recommendation).

## Why

- **Docktrine itself is the weak spot.** Its database is on the gateway's
  disk. If that is lost, so are the apps' settings, secrets and nodes.
- **Volume backups stay on the app's own node** and are lost with it.
- **An app with SQLite can't leave its node.** An environment with one replica
  [never moves by itself](../routes.md#when-a-node-goes-away), because its
  data is there.
- **Apps need a place for files** that isn't a volume on one machine.

## Rules

1. Docktrine starts and can be repaired without the store. Its live database,
   `secret.key`, `.env`, SSH keys, the WireGuard gateway key and the engine's
   image never exist only in the store.
2. A copy outside the cluster is part of the design: copies inside it don't
   protect against a bug or a bad delete. The UI says plainly when there is
   none.
3. No live volumes, PostgreSQL data or other block storage on it. PostgreSQL
   keeps its replicas.
4. One machine with no cluster keeps working as today. Everything can move
   between backends, and the old copy goes only once the new one was checked
   to be complete.
5. Data is never called safe unless it was checked. Docktrine shows what is at
   risk, and how old the newest restorable copy is.

## What each size gets

- **One machine:** local disk, plus outside S3 for everything that must
  survive it.
- **Two nodes:** each can hold a copy of the other's backups. No cluster.
- **Three or more:** the built-in cluster, with three copies spread over
  sites, and a continuous copy to outside S3 or another store.

There is never a cluster with a single copy.

## The storage interface

One internal interface with three backends: local disk (on the gateway or
another node), outside S3, and the built-in cluster. Each use states what it
needs, such as reading ranges, conditional writes or multipart uploads, and
each backend what it has. One shared test suite runs against all of them.

Data is encrypted before it leaves a node, in pieces, so a part can be read
without the whole. Checksums are compared when writing and when reading. The
keys are part of the recovery kit, or a copy could never be read again. Images
in the cluster are the exception, as nodes fetch them straight from it, and so
are app buckets there.

### The gate

Litestream runs beside apps on nodes, and needs somewhere to write. Giving
each node the key to outside S3 would let any of them read and delete
everything, and many providers have no way to revoke a key from a program. So
a small S3 endpoint on the gateway holds the real key, and gives each stream
access to its own objects only, without the right to delete. It can end that
access at once, which
[moving an app](#sqlite-apps) depends on.

The cost: streams pass through the gateway, and wait while it is down. Apps
keep running meanwhile, and their changes pile up on the node's disk. The
[trial measured how fast](blob-storage-trial.md#storage-that-doesnt-answer):
about as fast as the app writes, and up to ten times faster when Litestream
starts while the gate is away, as after a reboot. Then only the `-wal` grows,
and Litestream has no limit that helps. So its container starts once the gate
answers, and Docktrine watches both and alerts before the disk is full.

## Docktrine's own database

Litestream sends changes of `docktrine.db` off the gateway all the time. This
works with outside S3 alone, before any cluster exists.

- **WAL mode.** Litestream needs it, and the database doesn't set it today
  (`internal/database/database.go`). The installer stops Docktrine before it
  copies `data/`, so its backup stays consistent as long as the `-wal` file
  comes along. Checkpoints become Litestream's job while it runs, and SQLite's
  again when it doesn't. An older release must still open the file.
  `synchronous` stays `FULL`: with `NORMAL`, a power cut loses confirmed writes.
- **Recovery kit.** One file, encrypted with a passphrase: `secret.key`,
  `.env`, SSH keys, the registry token key, the WireGuard gateway key, the
  encryption keys and how to reach the copy. The user keeps it elsewhere.
  Docktrine remembers a fingerprint of what went in, and reminds them when it
  has changed. `secret.key` is never kept beside the database in readable
  form.
- **Restore.** The installer takes the kit on a new machine, fetches the
  database at the latest version or an earlier moment, checks it, and only
  then starts Docktrine. Nodes reconnect. Running apps are compared with the
  database and shown where they differ, not changed.
- **Going back in time and images.** A restored database lists images that may
  have been deleted since. The registry keeps deleted images for as long as
  the database can go back.
- **Proof.** A scheduled test restores the copy, checks it and compares it
  with the live database. "Safe" in the UI means this test passed, and when.

### Shutting out the old gateway

A gateway that seemed dead can come back with the same keys as the new one.
Two things stop it:

1. **New keys.** The kit's keys only get the new gateway in. It then makes new
   WireGuard and SSH keys and replaces the old ones on every node. A node that
   was away is switched before it is used. Today the gateway's own WireGuard
   key can't be rotated, so this is new work.
2. **A counter with the copy.** Each restore raises it and starts a new
   stream. A Docktrine that finds a higher number than its own stops changing
   anything and says why.

The counter alone isn't enough, because rule 1 lets Docktrine start when the
copy can't be reached. The new keys cover that case. The restore also tells
the user to replace the outside S3 key, which the old machine still has.

## SQLite apps

One setting in `docktrine.yaml` names the database file, or several. Litestream
runs beside the app and the app's image isn't changed. Changes are sent within
seconds, so **the last moments of writes can be lost** with the node: up to 2
seconds in the trial, and up to a minute or more while a node of the cluster
has just vanished. Docktrine says so, and shows how much.

Litestream sends a database to one destination only. Docktrine copies the
objects from there to any further one.

**Planned move**, between healthy nodes: stop the app, send the last changes,
check them, restore on the other node, start, switch traffic. Nothing is lost.

**Automatic move**, when the node is lost and the app opted in, built on the
replacement of lost replicas:

1. The node counts as lost, as for replicas.
2. The gate ends the old stream's access. If it can't, nothing moves and an
   alert says so.
3. The last good version is restored on another node, as a new stream.
4. The gateway sends traffic to the new copy only.
5. When the old node returns, its copy is stopped before anything else. What
   it wrote after the cut is kept for the user to look at.

Two copies may run for a while when a node was only cut off, but only one is
ever accepted: one has the traffic and the right to write to storage.

## The cluster

Runs on nodes the user picks, each with a disk or directory, a limit and a
site. Storage nodes talk over direct WireGuard links where they can reach each
other, and through the gateway where they can't. Those behind it are cut off
while the gateway is down, and the page says which they are. The
[isolation rules](../network.md) still hold.

Docktrine adds, drains and replaces nodes while in use, takes metadata
snapshots, scrubs and repairs, and upgrades the engine one node at a time. It
shows what is at risk and the days until full.

### Choosing the engine

Garage is the favourite: made for uneven nodes in different places, one
program per node, few parts that can fail. SeaweedFS is the other candidate,
and its file index needs its own plan for copies.

Garage's limits, checked in its docs and by trying it
([results](blob-storage-trial.md#the-limits-named-in-the-design)):

- a power cut can corrupt its metadata
- no erasure coding, versioning, object lock, bucket policies or conditional
  writes. **Object lock and conditional writes are answered with a yes and
  ignored**, so Docktrine has to refuse them itself
- it fills nodes unevenly past about 10 nodes per copy. With fewer, the
  smallest site decides how much fits
- the number of copies is hard to change later
- old objects start to move about 10 minutes after a node joins or leaves, and
  it doesn't say when they are done
- going back to an older version is only possible where its release notes allow
  it

SeaweedFS has versioning, object lock, policies and conditional writes, and
changes the number of copies while running. In return it needs more than
1 GB of memory on each node ([large files killed it](blob-storage-trial.md#images)
there), a fourth node to write three copies while one is away, and all nodes
stopped to move a master. With the settings that survive power cuts, going back
to before 4.60 a node at a time hides objects.

**SeaweedFS is chosen if Garage loses data in the power cut test** with three
copies and automatic metadata snapshots. That was the rule before the trial,
with the choice left to the user.

The [trial](blob-storage-trial.md) found that snapshots alone don't prevent
that, and that `metadata_fsync` and `data_fsync` do. SeaweedFS with its own
default settings loses objects even when one node is cut, so this rule doesn't
settle the choice.

### Findings and recommendation

**Chosen: Garage,** on 2027-01-02, as recommended after the trial. The trial ran on small virtual machines
on one computer, so its speeds compare the two engines and don't predict real
servers.

**What doesn't decide it.** With their safe settings, neither engine lost a
confirmed object in [67 rounds of power cuts](blob-storage-trial.md#power-cuts),
nor while nodes joined, left or were upgraded. Litestream, pgBackRest and image
layers work on both.

**What does:**

| | Garage | SeaweedFS |
| --- | --- | --- |
| Memory on each node | 140 MB at most | killed at 690 to 800 MB on 1 GB nodes, all three at once; 2 GB is an estimate |
| One of three nodes vanishes | writes wait up to 80 s, then go on through the other two; the missing copy is made by itself later | writes stop, or go on with two copies until a repair is run; three copies need a fourth node |
| Going back a version | a node at a time, where its release notes allow it | not a node at a time to before 4.60: 150 objects were hidden until it was on 4.60 again |
| Age of what its safety rests on | two documented settings | partly a feature that was a day old when tried |
| Small objects, safe | **63 a second**: about 60 busy SQLite databases | 480 a second |
| Large files | slower: a 1 GB database restored in 22 s, 2 GB image layer read in 11 s | 4 s and 2 s |
| A node joins or leaves | 11 to 21 minutes, and it doesn't say when it is done | 1 to 3 minutes |
| Versioning, object lock, conditional writes | none, and it **says yes to the last two** without doing them | has them |
| Changing the number of copies | not officially supported | while running |
| Licence | AGPL-3.0, so it [stays apart](#the-engines-licence) | Apache-2.0 |

**Why Garage.** Docktrine is for people with a few small servers. There, an
engine that runs in 140 MB, keeps taking writes when one of three nodes is gone
and then catches up by itself matters more than speed. On 1 GB nodes, SeaweedFS
lost all three to memory at the same moment, which is the failure a cluster is
there to prevent. Garage's weak sides are slowness and missing features, which
Docktrine can show or refuse.

**What speaks against it:**

- It sets aside the rule above, which read to the letter picks SeaweedFS: Garage
  did lose data with snapshots alone. The reason is that the two settings
  prevent it, and Docktrine always sets them.
- Apps never get versioning, object lock or conditional writes from the cluster.
  Outside S3 is the answer for an app that needs them.
- About 60 databases written to at the same moment is a real limit. Sending every
  10 seconds in place of every second should raise it about tenfold, and puts 10
  seconds of writes at risk.
- Docktrine has to do [a fair amount itself](blob-storage-trial.md#what-docktrine-must-do-with-garage):
  sync snapshots, restore them in another way than documented, count copies,
  refuse what Garage ignores, and put TLS in front of it.

**SeaweedFS is the better choice if** the storage nodes have 2 GB of memory or
more to spare and there are four of them, and at least one of these matters:
versioning, object lock or conditional writes for apps, many more busy
databases, or the speed of large files. Before building on it, its memory use on
larger nodes should be tried, as that wasn't.

**What the choice changes:**

| | Garage | SeaweedFS |
| --- | --- | --- |
| Smallest cluster (step 32) | three nodes | four nodes to keep writing with three copies; 2 GB each, to be tried |
| Metadata (step 34) | snapshots on each node | every node has the index, and a copy of it goes outside the cluster |
| Add and drain (step 35) | Docktrine counts copies to know when it is done | maintenance mode first; moving a master stops all nodes |
| Node back after being away (step 36) | mostly repairs itself; now and then it needed `repair tables` | Docktrine runs `volume.fix.replication` |
| Upgrades (step 38) | major versions all at once, with a snapshot from before | no way back a node at a time to before 4.60 |
| Buckets (steps 44 to 48) | missing features are refused and named | they can be offered |

The same on both: a copy outside the cluster, direct links between storage nodes,
a speed limit through the gateway, and Litestream in its own container. Steps 9
to 30 don't use the engine. Changing it later means a second cluster and moving
everything over (step 43).

**Not tried:** SeaweedFS with more than 1 GB of memory, real servers and disks,
disks that lose their own cache, millions of objects (Garage's own list of known
issues says it gets slow at 10 million), and weeks of use.

### The engine's licence

Garage is AGPL-3.0, Docktrine isn't. They stay apart: its publisher's image,
unmodified, in a container of its own, pinned by digest, used only over its S3
and admin APIs. Its code is never copied, linked to or changed, and its image
is never part of Docktrine's images or registry. Docktrine's client for the
admin API is written from the API's documentation. The docs and the storage
page name the engine, its licence and where its source is. SeaweedFS is
Apache-2.0.

## What moves onto it

- **Registry images.** Blobs are files under Docktrine's data directory today
  (`internal/registry/store.go`). Nodes can pull them straight from the store
  with a short-lived link, given after access was checked. When the store is
  down, deploys use the images the nodes already have. An upload is collected on
  the gateway and then written once under its final name: having the store copy
  it there [takes up to as long again](blob-storage-trial.md#images).
- **PostgreSQL snapshots.** The store becomes a built-in target. Docktrine
  refuses or warns when the only copy would be on the database's own node.
  pgBackRest only speaks TLS and Garage has none, so the store needs TLS in
  front of it, with an authority of Docktrine's.

## Storage for apps

Buckets, with quotas and expiry rules, linked to apps the way databases are.
Each app gets its own key with rights per bucket, in place of bucket policies.
Outside S3 links the same way, and Docktrine shows what each supports first.
People browse, upload, download and delete files. A public bucket gets a
hostname with TLS through the load balancer.

Buckets are S3-compatible. With Garage, versioning, object lock, bucket
policies, ACLs and conditional writes are missing; SeaweedFS has them. What the
engine ignores without saying so is refused, never passed on.

## Not in this milestone

Erasure coding and versioning in the built-in store, block storage, POSIX
shares, copying between separate Docktrine installs.

## Questions that were open

Settled in step 7. The whole answers are in
[the storage layer in detail](blob-storage-details.md).

- **How does the old copy of an app stay stopped after its node reboots?**
  Docker never starts apps that move by themselves; the
  [gateway does](blob-storage-details.md#an-app-that-moves-by-itself), as for
  databases with replicas. An agent on the node, proposed before, would need
  access to Docker. The cost: such an app stays down if it crashes while the
  gateway is away.
- **What runs Litestream for Docktrine's own database?** A container beside
  Docktrine. As a library,
  [confirmed rows went missing](blob-storage-trial.md#as-a-library-or-as-its-own-program).
- **Who encrypts streams?** [The gate](blob-storage-details.md#the-gate), in a
  container of its own. Step 16 builds it with Docktrine's own stream only, and
  step 24 opens it to apps.
- **What raises the counter safely** without conditional writes? Nothing is
  overwritten: each step up is
  [a new object](blob-storage-details.md#counters), and two at once both stop.
  Only commands that a person runs do it.
- **What makes the outside copy of a cluster,** and how does it tell a wanted
  delete from a mistake? [A loop on the
  gateway](blob-storage-details.md#the-outside-copy). It can't tell, so deleted
  files stay for 30 days, and for longer when many go at once.
- **Is the hub fast enough** between storage nodes?
  [Yes](blob-storage-trial.md#through-the-gateway-or-straight), with a speed
  limit, until the gateway's own link is full. Nodes behind it stop when the
  gateway does.

## Done when

A rehearsal on throwaway machines passes, with times and data loss written
down:

1. The gateway is destroyed and rebuilt from the recovery kit and the streamed
   database. Apps, secrets, nodes and images work again.
2. A node running a SQLite app is killed. The app comes back on another node.
   Then the old node returns, and nothing is corrupted or served twice.
3. A storage node dies while being written to, is replaced, and every object
   is checked.
4. The whole cluster is lost and restored from the outside copy.
5. An existing install upgrades from the previous release, moves its backups
   and images, and can go back.
