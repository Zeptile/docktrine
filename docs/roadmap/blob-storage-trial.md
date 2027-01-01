# The storage trial: what was measured

Findings for the [storage layer](blob-storage.md), step by step. The
recommendation, and the user's choice, come after step 6.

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
- **With one of three nodes away, SeaweedFS takes no writes.** Garage does,
  after a pause of up to 80 seconds.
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
| Writing, the node vanishes | hangs through one or both of the others for 20 to 80 s, then goes on | **none confirmed until it is back** |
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
