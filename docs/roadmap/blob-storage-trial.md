# The storage trial: what was measured

Findings for the [storage layer](blob-storage.md), step by step. What
follows from them is in the design, under
[findings and recommendation](blob-storage.md#findings-and-recommendation).

## Failures (step 2)

On 2027-01-01, with the [test bed](../../scripts/storage-bed/README.md): three
virtual machines (arm64, 2 CPUs, 768 MB to 1 GB of memory, Debian 13, ext4), each a
site of its own, three copies.

| | Version | Image | Licence |
| --- | --- | --- | --- |
| Garage | v2.6.0 (2026-11-24) | `dxflrs/garage@sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013` | AGPL-3.0 |
| SeaweedFS | 4.60 (2026-12-31) | `chrislusf/seaweedfs@sha256:0a796e4ce986c7ebe3993de8b356ef5c702fe113f18ce999b82f872170e98bae` | Apache-2.0 |

Each was tried in two ways:

- **plain**, as it comes. Garage with LMDB and metadata snapshots, SeaweedFS
  with a file index (leveldb2) on every node.
- **safe**, with what it has against power cuts. Garage with `metadata_fsync`
  and `data_fsync`. SeaweedFS with an fsync for every write, and the plan for
  its index described below.

### In short

- **Safe, neither lost anything**: 34 rounds of power cuts for Garage, 33 for
  SeaweedFS.
- **Plain, both lose confirmed objects** when all nodes lose power together.
  SeaweedFS also does when only one of three does.
- The design says SeaweedFS is chosen if Garage loses data with three copies
  and automatic snapshots. **Read to the letter, it did**: snapshots don't
  prevent the loss, `metadata_fsync` and `data_fsync` do. But SeaweedFS as it
  comes does worse, so the rule doesn't decide between them. Step 6 does.
- **With one of three nodes away, SeaweedFS takes no writes**, or takes them
  with [two copies in place of three](#seaweedfs-with-a-node-away-correcting-step-2).
  Garage goes on after a pause of up to 80 seconds.
- Garage needs a fifth of the memory. Safe, it is much slower with small
  objects.

### Power cuts

A round: objects are written through all three nodes (100 bytes to 300 kB),
the power goes after 4 to 9 seconds, the nodes start again, and every object
confirmed in that round, and 300 older ones, are read through every node.
"Lost" is an object that no node can give, also after the engine's own repairs.

| Engine | Nodes cut | Rounds | Confirmed | Lost | Rounds with a loss |
| --- | --- | --- | --- | --- | --- |
| Garage, safe | one | 10 | 5,658 | 0 | 0 |
| Garage, safe | two | 4 | 1,336 | 0 | 0 |
| Garage, safe | all three | 20 | 6,914 | 0 | 0 |
| SeaweedFS, safe | one | 8 | 14,917 | 0 | 0 |
| SeaweedFS, safe | two | 6 | 8,258 | 0 | 0 |
| SeaweedFS, safe | all three | 19 | 32,264 | 0 | 0 |
| Garage, plain | one | 6 | 36,709 | 0 | 0 |
| Garage, plain | all three | 8 | 40,938 | **40,938** | 8 |
| SeaweedFS, plain | one | 31 | 139,872 | **9,246** | 9 |
| SeaweedFS, plain | all three | 7 | 24,781 | **10,800** | 7 |

After the safe rounds, all objects of all rounds were read once more: 14,208
on Garage and 55,739 on SeaweedFS, all good.

Lost in each round with a loss, of those confirmed in it:

- Garage, plain, all three: 4,564 of 4,564; 3,103 of 3,103; 3,912 of 3,912;
  4,991 of 4,991; 5,162 of 5,162; 8,411 of 8,411; 5,881 of 5,881; 4,914 of
  4,914.
- SeaweedFS, plain, one: 862 of 3,107; 176 of 3,145; 1,956 of 12,905; 212 of
  9,762; 679 of 17,126; 51 of 1,572; 895 of 15,162; 2,503 of 6,417; 1,912 of
  11,860.
- SeaweedFS, plain, all three: 1,010 of 2,962; 533 of 4,428; 785 of 1,667;
  3,739 of 8,735; 1,683 of 2,446; 799 of 2,292; 2,251 of 2,251.

None of the 300 older objects was lost in these rounds.

What this doesn't say:

- Garage's snapshot was taken by command at the start of each round, and
  synced: the automatic one comes 5 minutes after a start at the earliest,
  which was checked apart.
- The names of lost objects are random, so only their number is kept here.
- The test bed keeps what a machine had sent to its disk. A disk that loses
  its own cache, or lies about an fsync, is not covered.
- LMDB with `metadata_fsync` promises an intact database, not that the very
  last change is kept (`MDB_NOMETASYNC`). In 20 cuts of all three nodes that
  never cost an object, which doesn't prove that it can't.
- Garage with SQLite was not tried.

**Garage, plain.** LMDB isn't synced at all. In all 8 cuts of all three
nodes, and in 3 of 6 of one node, at least one node's metadata was corrupt and
Garage stopped at every start (`MDB_CORRUPTED`, or a crash without a word).
With one node, its snapshot and the other nodes brought everything back. With
all three, the cluster is back at its last snapshot: all that came after is
gone. Nodes that do start can have forgotten as much, and say nothing.

**SeaweedFS, plain.** The node that lost power forgets the last objects in its
index. The other two still know them, but within half a minute they are
"not found" through every node. That also happens with no repair command run
(2,503 and 679 lost that way).

### One node gone

| | Garage | SeaweedFS |
| --- | --- | --- |
| Reading through the others | all good | all good |
| Writing, its engine stopped in order | goes on, slowest 0.5 s | not tried |
| Writing, the node vanishes | hangs through one or both of the others for 20 to 80 s, then goes on | **none confirmed until it is back**, or, as step 4 found, [confirmed with two copies](#seaweedfs-with-a-node-away-correcting-step-2) after about 30 s |
| Healthy once it is back | 2 to 21 s | 4 s |

- Garage only gives up on a silent node after several missed pings, 15
  seconds apart. `rpc_ping_timeout_msec = 2000` (not in its documentation)
  still left 50 seconds. Clients must try again for longer than that.
- SeaweedFS writes need every copy, so three copies need a fourth node to
  write while one is away. Restarting a node for an update stops writes too.

Killed without losing power (every process at once), nothing was lost: 2
rounds of Garage and 14 of SeaweedFS, both plain, 9,792 and 100,758 objects.

### A full disk

Nothing confirmed was lost, and no engine stopped, with one or all disks full.

- **One of three full:** Garage goes on through the other two, and refuses
  some writes through the full one (136 of 265). SeaweedFS refuses all
  writes, through every node, and was healthy again 48 s after there was room.
- **All full:** both refuse writes, answer reads, and go on by themselves once
  there is room.

### Lost metadata

With the safe settings, while nothing was being written.

| Lost | Garage | SeaweedFS |
| --- | --- | --- |
| The index of one node | back in 6 to 12 s from the others; in one of two tries 3 objects took until `repair tables` | back in 3 to 4 s from the others |
| The index of all nodes | back from the snapshot; the 294 objects written after it are gone | back from the copy; the 1,563 objects written after it are gone |
| Everything on one node's disk | reads are good at once; its copies return after 10 minutes | reads are good at once; its copies return with `volume.fix.replication`, within a minute |

Objects are only as recent as the copy of the index, on both. The data of the
others is still on the disks, but without the index nobody knows what it is.

**SeaweedFS's plan for its index**, which is what "safe" is here:

1. Every node has the whole index (`leveldb3`), synced at every write
   (`fs.configure -locationPrefix=/buckets/ -fsync`).
2. One node owns the bucket, and a write is confirmed once both others have it
   too (`s3.bucket.filer`, `-filerCopies=2`). New in 4.60, so a day old at
   the time of this trial. Without an owner, nodes hear of changes a moment
   later.
3. Regularly, the whole index as a file, kept outside the cluster
   (`fs.meta.save`, back with `fs.meta.load`): 1 MB for 1,681 files.
   `filer.meta.backup` does it continuously, and wasn't tried.

### Memory and speed

One engine at a time, writing through one node for 10 seconds each; the
nodes' disks are all on one SSD, so compare the columns, not with real servers.

| | Garage, plain | Garage, safe | SeaweedFS, plain | SeaweedFS, safe |
| --- | --- | --- | --- | --- |
| Memory of each node's process at most, writing | 62–98 MB | 63–89 MB | 544–707 MB | 299–449 MB |
| Memory just started | – | 48–52 MB | – | 140–192 MB |
| 1–8 kB objects, 8 at a time | 1,160/s | **63/s** | 2,528/s | 480/s |
| 300 kB objects, 8 at a time | 79 MB/s | 14 MB/s | 98 MB/s | 49 MB/s |
| 20 MB objects, 2 at a time | 92 MB/s | 69 MB/s | 112 MB/s | 100 MB/s |

Backups and image layers are large. Litestream writes small objects, a few a
second for each database, so 63 a second is a limit to keep in mind (step 4).

### What Docktrine must do with Garage

- Set `metadata_fsync` and `data_fsync`. Without them, a building's power cut
  takes everything since the last snapshot.
- Give each node the others in `bootstrap_peers`. Garage's own list
  (`peer_list`) isn't synced: after one cut it was empty on all three, and they
  never found each other again.
- `sync` the disk once a new node has started, and keep a copy of `node_key`
  and `cluster_layout`. In a node's first half minute, a cut left `node_key`
  empty: that node can't come back as itself.
- `sync` after a metadata snapshot. Garage doesn't, and a cut 10 seconds later
  left files of 0 bytes.
- **Restore an LMDB snapshot to `db.lmdb/data.mdb`.** The documented
  `cp -r snapshots/<time> db.lmdb` puts the file where LMDB doesn't look, and
  Garage starts empty without a word.
- **Never run `repair blocks` before the metadata is right.** It deletes the
  data of objects that the node has forgotten, and then the snapshot can't
  bring them back: 294 of the 300 older objects went that way.
- The first automatic snapshot comes half an interval after a start (5 minutes
  at least, as the interval can't be under 10 minutes), so a node that
  restarts more often has none.
- A new disk refills after 10 minutes, twice `rpc_timeout_msec`. `repair
  blocks` doesn't make it start sooner. Until then that copy is missing, and
  the page must say so.
- Garage refuses to start with an empty data directory (`garage-marker`),
  which is a good guard against a disk that isn't mounted.

## Change (step 3)

On 2027-01-01, with the same test bed: virtual machines with 768 MB to 1 GB of
memory, each a site of its own, and the `safe` settings of step 2. Garage
v2.6.0 and SeaweedFS 4.60 unless it says otherwise. While something changed,
clients wrote small and larger objects through every node and read older ones
over and over. After it, every object was read through every node.

### In short

- **Adding, draining and upgrading lost nothing**, on either engine.
- **SeaweedFS can't simply go back.** Once a bucket has an owner, which the
  safe settings need, going back to 4.59 a node at a time hid 150 confirmed
  objects, and 105 in another try. The 150 were there again on 4.60; the 105
  weren't looked for.
- **Garage's S3 says yes to what it doesn't do.** "Write only if it isn't
  there" and "locked until 2100" are answered with 200, and ignored. SeaweedFS
  does both.
- **Garage starts moving old objects only after about 10 minutes**, and says
  when the metadata has moved, not when the objects have.
- **SeaweedFS drains quickly, but only right with maintenance mode first**, and
  its three masters are changed by stopping all nodes.

### Adding and draining a node

300 MB of older objects to move (200 MB over the slow links), and about 8 new
objects a second. No write was refused, except by the node that left.

| | Garage | SeaweedFS |
| --- | --- | --- |
| A fourth node joins | 635 s | 61 s |
| One of four, or five, leaves | 718 s | 141 s |
| A fifth joins, over slow links | 1,247 s | 50 s |
| One of five leaves, over slow links | 665 s | 158 s |
| Slowest write meanwhile, normal links | 1.6 s | 0.1 s |

Garage with its default speed for the first, and for the others as fast as it
can (`resync-worker-count 8`, `resync-tranquility 0`). That hardly matters for
so little: nearly all of the time is waiting. In the drain, the node still had
all its older objects after 11 minutes, and none 90 seconds later. On the normal
links SeaweedFS had more to do: about 30 new objects a second.

- **Garage, a node that leaves:** within minutes, as its metadata goes, it
  answers every client `403 No such key`. Clients take that for a wrong key and
  don't try again. Made a gateway first (`layout assign -g`), it went on serving
  until it was switched off.
- **Garage doesn't say when a drain is done.** Its documentation says to wait
  until the node's data directory is empty. In one drain 5 surplus blocks of
  18,225 stayed for good, with an empty queue; each had its three copies
  elsewhere. After `repair blocks` on that node, with its metadata right, 1 was
  left.
- **SeaweedFS, drained without maintenance mode:** new volumes kept landing on
  the node while the old ones left. 22 files were still on it at the end, and
  the command didn't say so. Nothing was lost, as each had two other copies.
  With `volumeServer.state -maintenanceOn` first, nothing stayed behind.
- **SeaweedFS, a node that is a master:** the other two go on, but masters need
  two of three, so no other may be lost (not tried). Giving the nodes a new list of masters one at a time
  left the cluster without a leader, and it didn't recover. All nodes stopped
  and started together did it, in 45 s. Its documentation says the same.

### Sites joined by slow links

Four nodes, each sending to the others at 50 Mbit/s, 40 ms there and back.
Clients are close to their node. Both engines were measured apart, with other
beds at work on the same machine.

| Through one node, for 8 s | Garage, normal | Garage, slow | and 1% loss | SeaweedFS, normal | SeaweedFS, slow | and 1% loss |
| --- | --- | --- | --- | --- | --- | --- |
| 1–8 kB objects, 8 at a time | 60/s | 18/s | 17/s | 158/s | 67/s | 58/s |
| 300 kB objects, 8 at a time | 11.6 MB/s | 1.8 MB/s | 0.8 MB/s | 26.6 MB/s | 2.8 MB/s | 2.5 MB/s |
| 20 MB objects, 2 at a time | 80 MB/s | 2.5 MB/s | 1.8 MB/s | 92 MB/s | 2.9 MB/s | 1.9 MB/s |
| Reading 60 MB | – | 3.5 s | 12 s | – | 2.5 s | 23 s |

- The link of the node that is written to is the limit: it sends two copies, so
  large files go at half its speed, on both engines.
- A small object takes Garage about 440 ms over such links, 11 times there and
  back, and SeaweedFS 120 ms.
- A client that gives up after 6 seconds sees errors when many read at once over
  such a link. Nothing was missing.

### Upgrades, and going back

A node at a time, four nodes for Garage and five for SeaweedFS, while in use.

| | Up | Back |
| --- | --- | --- |
| Garage 2.5.0 and 2.6.0 | good, 3 to 33 s a node | good |
| Garage 2.4.1 and 2.6.0 | good, 32 s a node | good here, but **its release notes forbid it** from 2.5.0 on |
| Garage 1.3.1 and 2.6.0, all nodes at once | good, 13 s for all | **332 of 1,027 objects can't be read** ("Unable to decode entry"); good again on 2.6.0 |
| The same, back on the metadata snapshot from before | – | good: all 400 from before it, and the 465 written since are gone |
| SeaweedFS 4.59 and 4.60, no owner | good, 20 to 47 s a node | good |
| SeaweedFS 4.60 to 4.59, with an owner | – | **150 of 4,292 not found** on any node, 105 in another try; the 150 were good again on 4.60 |
| The same, all nodes at once | – | good, 45 s without service |

- In the other try a check had also turned versioning on in that bucket.
- Each node is away for its own clients while it restarts. Through the others,
  Garage refused 0 to 4 writes in each of these ("Could not reach quorum").
- SeaweedFS with an owner also hung for up to a minute and refused writes while
  versions were mixed on the way back.
- Garage's 1.x gets no more updates (release notes of 2.6.0).
- Going back is only safe with what the release notes allow. After a major
  upgrade it means the metadata snapshot and `cluster_layout` from before, and
  losing what was written since.

### The limits named in the design

"Docs" are Garage's own, version 2.6.0; SeaweedFS's wiki on the same day.

| Limit | Garage, docs | Garage, tried | SeaweedFS, tried |
| --- | --- | --- | --- |
| A power cut can corrupt its metadata | yes, "many users" | yes (step 2) | loses recent objects (step 2) |
| No erasure coding | yes, not planned | – | has it, not tried |
| No versioning | yes | `501` | works |
| No object lock | yes, "structurally impossible" | **`200`, and the locked file can be deleted** | works: `403` |
| No bucket policies, or ACLs | yes | `501` | `204`, `200`; what they allow wasn't tried |
| No conditional writes | yes, same reason | **`200`, and it overwrites.** Of 8 writers racing for a new name, all 8 were told they won, 10 times of 10 | works: one winner, 10 of 10 |
| Fills nodes unevenly past 10 nodes per copy | yes | yes, see below | not tried |
| The number of copies is hard to change | yes, "not officially supported" | with only the setting changed, it refuses to start | changed from 3 to 2 and back while running |

- What Garage's docs do for changing the copies, deleting `cluster_layout` on
  all stopped nodes and making a new layout, was not tried.
- Garage does have: expiry rules, quotas (a write past it gets `403`), a key with
  rights per bucket, parts of a file, uploads in parts.
- Not in the design, but in Garage's list of known issues: slow with 10 million
  objects, and with very large files unless `block_size` is raised (step 5).

**Uneven filling**, as Garage's own layout computes it, for equal nodes in
three sites. The emptiest node is used for:

| Nodes | 3, 6 | 9 | 15, 21 | 30 | 45 | 90 |
| --- | --- | --- | --- | --- | --- | --- |
| | 100% | 98% | 92% | 85% | 67% | 56% |

With few nodes, the sites matter more, as each of three copies is in another
site:

| Nodes, each in a site of its own unless it says so | Room for |
| --- | --- |
| 1,000, 1,000 and 100 GB | 100 GB |
| 1,000, 500, 500 and 100 GB | 549 GB |
| 1,000, 1,000, 1,000, 100 and 100 GB | 1,067 GB |
| two of 1,000 GB in one site, and 500 GB in another | 500 GB |

### What Docktrine must do

With Garage:

- Refuse conditional writes and object lock itself, or never pass them on:
  `200` is a promise Garage doesn't keep. Nothing may rely on them, like the
  counter that shuts out the old gateway.
- Before a drain, send clients to other nodes, or make the node a gateway.
- Count the copies itself to say when a move is done, and say that nothing
  seems to happen for the first 10 minutes.
- Upgrade a node at a time within a major version, and all at once between
  major versions, with a snapshot from before. Show "can't go back" where the
  release notes say so: from 2.5.0 on, not to anything older.
- Show the room a layout gives before it is applied, and what limits it.

With SeaweedFS:

- Maintenance mode before every drain, then check that the node is empty.
- Move a master by stopping all nodes together, and say so first.
- Give a bucket an owner only once there is no going back to before 4.60.
- Add a fourth node before anything that takes one away, as writes need every
  copy (step 2).

## Litestream (step 4)

On 2027-01-01, with the same test bed: a fourth virtual machine (2 CPUs, 1 GB
of memory) with a small program that writes 20 transactions a second of 1 kB
to SQLite, unless it says otherwise. Litestream ran beside it in its own
container. Two databases at a time: one copied to the engine on the other three
nodes (`safe`), one to a stand-in for outside S3.

| | Version | Image | Licence |
| --- | --- | --- | --- |
| Litestream | v0.5.22 (2026-12-31) | `litestream/litestream@sha256:9993c02646f520be09e2c806b02abd96cd71fa44cfd8b281841d99202373b833` | Apache-2.0 |
| Stand-in for outside S3 | Versity Gateway v1.12.0 | `versity/versitygw@sha256:6c597c8e9f7aa4ea25ebc1c414349949d1b385a08eac84705e1ec2a876bb8158` | Apache-2.0 |

### In short

- **No copy was ever damaged**, in 158 tries of killing the app, Litestream,
  the node or the store, and each was the same as the live database again
  within seconds.
- **At most 2 seconds of writes were lost with the node**, half a second on
  average, with Litestream's default of sending every second.
- **Storage that doesn't answer never stopped the app.** The changes wait on
  the disk, about as large as what was written.
- **Unless Litestream starts while the storage is away.** Then the `-wal` file
  grows without a limit, about ten times as fast.
- **Litestream doesn't encrypt, and has one destination for each database.**
- **Run it as its own program, not as a library in Docktrine.** In one process
  with Docktrine's SQLite driver, confirmed rows went missing.

### Killed and cut

| What stopped, while rows were written | Tries | Confirmed rows | Lost by SQLite | Copy damaged | Same again after |
| --- | --- | --- | --- | --- | --- |
| The app (killed) | 24 | 2,891 | 0 | 0 | 1–3 s |
| Litestream (killed, back in 0–3 s) | 40 | 9,640 | 0 | 0 | 0–3 s |
| The node (power cut), `synchronous=FULL` | 50 | 6,233 | 0 | 0 | 0–2 s |
| The node (power cut), `synchronous=NORMAL` | 32 | 3,929 | **up to 157 each time** | 0 | 0–2 s |
| All nodes of the engine (power cut) | 12 | 2,892 | 0 | 0 | Garage 1–4 s, SeaweedFS 16–18 s |

A try is one copy; a cut of the node hits two at once. In the last row the
stand-in kept running. Six of the node's tries were over a slow link.

`NORMAL`, which Litestream's own tips recommend, makes a power cut lose what
SQLite had confirmed: everything of the last seconds. **The copy then had rows
that the database no longer had**, and after the restart it followed the older
database. So `FULL`, SQLite's default and Docktrine's today, should stay.

### How much is lost with the node

Restored from the copy alone, as if the node never came back:

| | Tries | Lost on average | At most |
| --- | --- | --- | --- |
| Garage | 15 | 0.5 s | 1.1 s |
| SeaweedFS | 10 | 0.4 s | 0.9 s |
| Stand-in | 25 | 0.6 s | 1.9 s |
| Sent every 10 s (`sync-interval`) | 10 | all since the start, 5 to 8 s | 10 s is to be expected |

The first and third rows include three tries each with 40 ms there and back
and 20 Mbit/s, which made no difference.

**When a storage node vanishes, more is at risk.** Behind by, at most, while
one of three was away:

- **Garage:** 38 s in one try; in two others under a second, and in one of
  those a restore took over a minute to answer.
- **SeaweedFS:** 16 to 21 s and then it went on, or, later, until the node was
  back (67 s, and growing).

An orderly stop (the app first, then Litestream) lost nothing, in a quarter of
a second. With the storage away, Litestream tries for 30 seconds
(`shutdown-sync-timeout`), then **exits with 1**. A planned move can rely on
that.

### Storage that doesn't answer

The disk, for each database, 50 transactions a second of 1 kB:

| Away for | Database | `-wal` | Litestream's own folder |
| --- | --- | --- | --- |
| 50 s | 10.5 MB | 4.4 MB | 12.7 MB |
| 100 s | 12.9 MB | 4.4 MB | 15.6 MB |
| 200 s | 17.8 MB | 4.4 MB | 21.5 MB |

- It was the same when the storage hung (stopped in place), when it vanished
  (no answer at all), and when Garage refused the key. No write failed, and
  the slowest took 52 ms.
- Litestream's folder (`.app.db-litestream`, beside the database) grows by
  1.2 kB for each 1 kB row at this speed: 5 GB a day. At one row a second it
  is 2 to 4 kB each, as whole pages are kept: about 300 MB a day.
- It goes on trying, for as long as we waited (4 minutes). The copy was whole
  1 to 27 s after the storage was back.
- **A full disk stops the app** (`database or disk is full`), as it would
  without Litestream, only sooner. With room again and the storage back, both
  went on by themselves, nothing was damaged, and the copy was the same after
  11 to 17 s.

**If Litestream starts while the storage is away**, it is different. It first
asks the storage where it was, and until it has an answer it copies nothing
aside and never lets SQLite reuse the `-wal`:

| Litestream restarted halfway | `-wal` |
| --- | --- |
| 200 a second of 1 kB, 80 s after the restart | 158 MB, 2 MB a second |
| 250 a second of 8 kB, 120 s after | 594 MB, 5 MB a second |
| The first again, with `truncate-page-n: 5000` (20 MB) | 146 MB after 60 s: **the limit does nothing here** |

Nothing was lost. But catching up blocked the app's writes for up to 4.7 s,
close to the 5 s after which Docktrine's own database gives up. A node that
reboots while the gateway is down is exactly this case.

### Memory, requests and large databases

| | Memory | Processor |
| --- | --- | --- |
| 1 database | 50 MB | under 1% |
| 10 databases, 2 writes a second each | 61 MB | 3% |
| 50 databases, 2 writes a second each | 107 MB | 10% |
| The most seen: 500 MB first copied | 122 MB | |
| A restore | 44–59 MB | |

- **Requests:** one `PUT` a second for each database that is being written to,
  a few a minute for one that isn't. One that is written to all day makes
  86,400 a day, so at the $5 a million that large providers ask, about $13 a
  month. Sending every 10 s costs a tenth, and risks 10 s.
- Garage, safe, took 63 small objects a second in step 2: that is about 60
  databases written to at the same time.
- It uses `PutObject`, `GetObject`, `ListObjectsV2` and `DeleteObjects` here,
  all below one path. No conditional writes.
- **Restoring**, on a node, with the disk's cache emptied: 500 MB in 3.2 to
  4.0 s, 205 MB in 1.6 to 1.9 s. Over 40 ms and 20 Mbit/s, 4 MB in 160 files
  took 4 s.
- The first copy of 500 MB took 24 s to Garage, 16 s to SeaweedFS and 10 s to
  the stand-in.
- **The disk needs room for the database twice.** The first copy of 500 MB
  left 494 MB in Litestream's folder. It goes about 5 minutes after something
  newer is written, and stays for as long as nothing is.
- Going back to a moment works: asked for the moment of a row, it gave 2 to 5
  rows before it, as it can only go back to the last time it sent.

### Several destinations, and encryption

- **Two `replicas`:** refused at the start (`multiple replicas on a single
  database are no longer supported`).
- **Two Litestreams on one database**, each with a folder of its own
  (`meta-path`): both copies were right after 7,001 writes, but the `-wal`
  grew to 73 MB where one alone kept it at 5 MB. Litestream's documentation
  says not to.
- **Copying the objects** from the first destination to the second, while it
  was written to: 6 of 6 copies could be restored, the worst 64 rows behind.
  Tried with `rclone copy` and `rclone sync`. This is the way to go.
- **`age`:** refused at the start (`not currently supported`).
- **A key with each request (SSE-C)** works on Garage and SeaweedFS: without
  the key, or with another, nothing can be restored. But the store gets the
  key and does the encrypting, so it protects its disks, not against the store.
  The stand-in refuses it (400), so not every provider will have it. Over
  plain HTTP Litestream only does it on private addresses.

### As a library, or as its own program?

Litestream brings its own copy of SQLite (`modernc.org/sqlite`); Docktrine uses
another (`mattn/go-sqlite3`). SQLite warns that two copies in one process can
[break each other's locks](https://www.sqlite.org/howtocorrupt.html#_multiple_copies_of_sqlite_linked_into_the_same_application).
Tried with the same program, killed over and over while it wrote and while
another program wrote too:

| | Rounds | Rounds in which a confirmed row was gone |
| --- | --- | --- |
| In one process | 771 | **6** |
| In two | 736 | 0 |

SQLite's own check still said `ok`. With Docktrine's present version of the
driver alone it was 2 in 490 against 0 in 475: too few to be sure from the
numbers, but it is what SQLite warns about. The library would also add 28 MB
to the program.

### SeaweedFS with a node away: correcting step 2

Step 2 found that it confirms nothing while one of three nodes is away. That
is so only when it has no room for new volumes. On a fresh one, it refused
writes for 25 s, made new volumes on the two nodes that were left, and then
**confirmed 293 objects with two copies in place of three**. 20 s after the node was
back they still had two. `volume.fix.replication -apply` made the third.

### What Docktrine must do

- Run Litestream in its own container, also for its own database.
- Keep `synchronous=FULL`, and warn about an app that uses `NORMAL`.
- Watch **both** the `-wal` and Litestream's folder, and alert by how long the
  disk lasts at this speed. No setting of Litestream's limits either.
- After a reboot, start Litestream only once the storage answers. Left off for
  12,000 writes, it then sent the whole database again (216 MB) and the copy was
  the same after 11 s. Until then nothing of those changes is kept apart, so
  the alert must come all the same.
- Count a planned move as complete only when Litestream exits with 0.
- Encrypt in the gate (or before it), and copy objects to further
  destinations itself.
- Warn about a database that isn't in WAL mode: Litestream switches it to WAL
  by itself, without a word.
- With SeaweedFS, run `volume.fix.replication` after every node that was away.

## pgBackRest, images and the network (step 5)

On 2027-01-01, with the same test bed and engines (`safe`, three nodes, 1 GB of
memory each). A fourth virtual machine ran PostgreSQL 17 and a registry, a
fifth was the gateway, with one CPU. pgBackRest is the one of
[docktrine-dbtools](../../dbtools/README.md), 2.60.2, with the settings
Docktrine gives it for S3. The registry is distribution 3.1.5, a stand-in for
Docktrine's own, which can't write to S3 yet.

### In short

- **Nothing was lost or damaged** on either engine: backups and image layers
  were the same after power cuts of one node, of all three, and a kill of the
  program that wrote.
- **pgBackRest only speaks TLS, and Garage has none.** Something in front of it
  has to.
- **SeaweedFS is 1.5 to 7 times as fast** with these large files. **It also ran
  out of memory** on 1 GB nodes, again and again; Garage never did.
- **The hub is fast enough as a fallback, and no more than that.** Large files
  are written at about half to two thirds of the speed, and the gateway carries
  twice what is written. At 200 Mbit/s that leaves 8.5 MB/s on both engines.
- **With the gateway gone, a cluster that only meets through it stands still.**
  With direct links, clients noticed nothing.

### pgBackRest

A database of 1 GB, two thirds of it random, so 689 MB are sent.

| | Garage | SeaweedFS |
| --- | --- | --- |
| Full backup | 28 s | 11 s |
| Incremental, with hardly a change | 2.6 s | 2.1 s |
| Restore, until the database is open | 22 s | 4 s |
| Full backup, a node loses power for 15 s | 53 s | 38 s |
| The same, the node all requests go to | 65 s | 45 s |
| The same, all three at once | 42 s | 42 s |
| 40 s without the engine, then: the log is archived after | 2 s | 31 s |

- No backup failed in a power cut: pgBackRest tries again by itself. Killed, it
  leaves no backup on its list, and the next one works.
- After all of it, `pgbackrest verify` found nothing missing or changed, and the
  newest backup, made through the cut of all three, restored to the same data.
- While the engine is away, the log stays on the database's disk: 10 pieces of
  16 MB after 1.2 million small rows. Docktrine's pause before the disk is full
  is needed here as with outside S3.

### Images

Layers of random data, sent with `curl` in one request, as `docker push` does.
The registry sends a layer to a temporary name, since the checksum is only known
at the end, and then has the engine copy it to its place, here 4 parts at a time.

| | Garage | SeaweedFS |
| --- | --- | --- |
| 2 GB: sending | 46 s | 29 s |
| putting it in its place | 38 s | 12 s |
| reading, straight from the engine | 11 s | 2 s |
| `docker push` of 1.5 GB, 100 parts at a time | 94 s | 50 s |
| `docker pull` of it | 13 s | 6 s |

- **Every layer of 700 MB arrived**, with the power cut of one node, the first
  node or all three while it was sent, or of one or all while it was put in its
  place. All were read once more at the end.
- **With the registry killed in between, the upload went on** from what the
  engine had (150 of 700 MB, 280 of 700 MB).
- **The copy is the costly part**: up to as long as the sending. With the
  registry's own setting, 100 parts at a time, a layer of 2 GB killed
  SeaweedFS on all three nodes, and the push failed with a 500.
- SeaweedFS keeps deleted data until its next clean-up: 9 GB on each node for
  3 GB of layers. Garage had no more on the disk than the layers themselves.
- **Uploads that are never finished stay.** Both list them and remove them when
  asked; neither did so by itself in the minutes they were watched.
- **Links that work for some seconds** do what step 42 needs on both: another
  file, another method, a longer time and a late use are all refused. After
  their time Garage answers 400 and SeaweedFS 403.

Memory of each node's process at most, MB:

| | Garage | SeaweedFS |
| --- | --- | --- |
| A layer of 2 GB, 4 parts at a time | 59 | 304–518 |
| The same, 100 at a time | 62–140 | killed at 690–800 |
| 192 reads at a time of small and larger objects | no trouble, not measured | killed at 700–800 |

After those kills all 17,273 objects were there. But for as long as it lasts
the node is gone, and it was all three at the same time.

### Through the gateway, or straight

WireGuard as Docktrine sets it up (MTU 1420), put on by hand. Two nodes, on one
machine with fast cores, so compare the columns:

| From node to node | No WireGuard | Straight | Through the gateway |
| --- | --- | --- | --- |
| Speed | over 40 Gbit/s | 3.0 Gbit/s | 1.1 Gbit/s |
| There and back, quiet | 0.6 ms | 0.8 ms | 1.4 ms |
| There and back, at full speed | 0.5–3.5 ms | 2–3 ms | 6–7 ms |
| The gateway's CPU | 2% | 2% | 85% |

And what it does to the engines, writing through one node:

| | No WireGuard | Straight | Through the gateway | and it has 200 Mbit/s, 40 ms |
| --- | --- | --- | --- | --- |
| Garage, 1–8 kB, 8 at a time | 70/s | 56/s | 67/s | 21/s |
| Garage, 300 kB, 8 at a time | 16.9 MB/s | 14.2 MB/s | 14.0 MB/s | 3.8 MB/s |
| Garage, 20 MB, 2 at a time | 75 MB/s | 58 MB/s | 50 MB/s | 8.5 MB/s |
| SeaweedFS, 1–8 kB, 8 at a time | 446/s | 428/s | 386/s | 80/s |
| SeaweedFS, 300 kB, 8 at a time | 82 MB/s | 62 MB/s | 46 MB/s | 8.0 MB/s |
| SeaweedFS, 20 MB, 2 at a time | 109 MB/s | 105 MB/s | 52 MB/s | 8.5 MB/s |

- **Each MB written crosses the gateway twice**, once for each further copy, and
  each crossing is traffic in and out. Providers count that.
- **The gateway's CPU**: about 70% of one of this machine's fast cores for each
  Gbit/s. A small rented server has slower ones; that wasn't measured.
- **People notice when the gateway's own link is full**, not its CPU. Web
  requests to it took 4 to 6 ms at worst (99 of 100) at 1.1 Gbit/s. On the link
  of 200 Mbit/s they went from about 42 to 70 ms, as they wait in the same queue.

### The gateway gone

Objects were written and read through all three nodes, and the gateway didn't
answer for a while.

| The three nodes meet | Garage | SeaweedFS |
| --- | --- | --- |
| only through it, 25 s | all stood still until it was back | the same, and 9 writes were refused |
| straight, node 3 through it | nodes 1 and 2 stood still in 2 of 3 tries, for up to 60 s | nodes 1 and 2 stood still for 26 s, then went on |
| all straight, 25 s | nothing noticed, slowest write 0.3 s | not tried |

Node 3 took no writes in the second case, as it is alone. After each, every
object was good. In one try 33 objects couldn't be read from Garage right after
it, and could after `repair tables`.

### What Docktrine must do

- **Give the engine TLS for pgBackRest**, with an authority of Docktrine's that
  the database's config names, as it does for outside S3 today. A proxy on the
  node that also passes over a storage node that is away did well here.
- **Use direct links wherever they work**, and say on the page which nodes go
  through the gateway: they stop when it does.
- **Limit how fast storage traffic goes through the gateway**, below its link's
  speed, so that people's requests don't wait behind it. Moves and repairs most
  of all.
- **Avoid the copy for images.** Docktrine's registry already has the upload on
  its own disk and knows the checksum before it sends, so it can write straight
  to the final name.
- Remove unfinished uploads after a day.
- For SeaweedFS: 2 GB of memory for a node at least (an estimate: 1 GB was too
  little, more wasn't tried), and few parts and reads at a time.
- Ask for a link again when a node gets 400 as well as 403.

## Before building the gate (step 7)

On 2027-01-02, on one machine: a throwaway S3 endpoint of 400 lines that
encrypts in the [format of the design](blob-storage-details.md#encryption-format)
and keeps objects in a directory, with Litestream v0.5.22 on it. It isn't in the
repository; step 16 builds the real one.

| Tried | Found |
| --- | --- |
| What Litestream sends | `PUT` of whole files with their length and SHA-256, `GET` with a range from 0, `HEAD` and `ListObjectsV2`. Nothing in chunks or parts, with files up to 2 MB |
| `retention.enabled: false` | No deletes at all in 110 s, against 26 requests for 92 files with it on. So nodes need no right to delete |
| Cleaning up ourselves | 139 of 153 files removed by the design's rule; the restored file was the same, byte for byte |
| Access ended while it writes | 65 reads and 1 write refused, nothing new arrived. The app's writes went on, 3 ms at most. Stopped then, Litestream exits with 1 |
| Restored to the last number before the cut | Whole, and the same again after a later file had been let into the old stream |
| **Going back to a moment** | Litestream asks with `HEAD` for `x-amz-meta-litestream-timestamp`. **Without it, and with the store's dates changed as after a copy, it restored the newest version without a word.** With the time taken from the file itself it was right |
| An object changed, cut short, or swapped with another | Always refused, and no file restored. But Litestream tried again and again, and was still at it when it was stopped after 15 s. A missing one ends at once, with the reason |
| Litestream killed 56 times, 4 databases | It never sent a name twice, and all 1,041 rows of each were there |
| A restored file against the database, both merged (`wal_checkpoint(TRUNCATE)`) | The same, byte for byte, 2 of 2 |

**Which containers Docker starts after a power cut** (Docker in a container,
killed, and started again):

| Restart setting | Killed | Stopped in order |
| --- | --- | --- |
| `unless-stopped` | starts | starts |
| `on-failure` | **starts** | **starts** |
| `no` | stays stopped | stays stopped |

Not tried: files large enough for uploads in parts, a real provider, and the
gate's signature check, which the throwaway one didn't have.
