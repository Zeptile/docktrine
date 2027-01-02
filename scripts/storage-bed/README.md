# Storage test bed

Three to five throwaway nodes on this machine, the failures to try on them,
and a check of every object against a list of checksums. For the
[storage layer](../../docs/roadmap/blob-storage.md), and anything else that
must not lose data.

```sh
export PREFIX=storage-2                    # a bed of your own
scripts/storage-bed/bed.sh up vms 3        # or: up containers 5
scripts/storage-bed/bed.sh selftest        # does every failure do what it says?

export AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=…
scripts/storage-bed/bed.sh objects put -s3 http://172.30.2.11:3900/files -list written -for 60s &
sleep 20; scripts/storage-bed/bed.sh cut 1 2
wait; scripts/storage-bed/bed.sh start 1 2
scripts/storage-bed/bed.sh objects check -s3 http://172.30.2.13:3900/files -list written

scripts/storage-bed/bed.sh down            # and `clean`, when no bed is needed again
```

The commands and settings are at the top of [`bed.sh`](bed.sh).

## The nodes

Each has Docker, and `/data`, a disk of its own (4 GB). They are at `.11` to
`.15` of the bed's network, which this machine reaches directly, so no port
is opened here. The number at the end of `PREFIX` picks the network:
`storage-2` is on `172.30.2.0/24`.

- **Containers** are Docker in Docker, privileged, and up in 10 seconds.
- **Virtual machines** are Debian 13 in QEMU, each in a container with only
  `/dev/kvm`, `/dev/net/tun` and `NET_ADMIN`. They are up in 20 seconds, after
  about 2 minutes the first time, and take 1 GB of memory each. Written for
  amd64 too, but only tried on arm64.

`on`, `kill`, `fill` and the rest are the same for both.

## The failures

| Command | What happens | What it isn't |
| --- | --- | --- |
| `kill` | Every process stops at once. All that was written is kept, also what wasn't synced. | A power cut |
| `cut` | The machine is gone in mid-write. What its kernel still held in memory is lost. Only for virtual machines. | A disk that loses its own cache: what the machine's kernel had sent to the disk is kept. |
| `stop` | An orderly shutdown. | |
| `fill` | `/data` has no room left, or only so many MB. | The node's other disk, with Docker's images, stays as it was. |
| `slow` | Delay, and if given a speed and a loss, each way: 50 ms is 100 ms there and back. It stays after a restart. | A slow link to only some nodes: it is for all traffic of the node, this machine's too. |
| `apart` | Sites with slow links between them: `apart 20ms,50mbit 1 2 3,4` delays and narrows what each node sends to the other sites. This machine still reaches every node at full speed. `plug` ends it, a node at a time. | One link that several nodes of a site share: each has its own |
| `unplug` | Everything is dropped, without a word to the other side. `on` still works. | A closed port, which answers at once |

Measured with the self-test, files being written with no sync: 32,766 of
66,597 were lost in a power cut, and none of 88,876 in a container's kill.

## Checking objects

`objects put` lists an object only once the store has confirmed it, so
everything on the list must still be there. `objects check` reads them all:

- **missing** or **changed**: lost.
- **unreadable**: the store gave an error or no answer, so nothing is known
  yet. After 20 in a row it gives up, and says how many it didn't check.

It exits with an error unless every object is good. `-dir` uses a directory
in place of S3; the program is also on each node for that, and `-list -`
keeps the list here when the node is about to die:

```sh
bed.sh on 1 objects put -dir /data/files -sync -list - -for 60s >written
```

`-disk` uses a directory too, but through Docktrine's own code for it
(`internal/storage`). The directory must exist. `-outside` is the same for `-s3`:
it sends large objects in parts, and tries again after a failure. With `-encrypt PASSPHRASE` the
objects are encrypted as Docktrine does it; `check` needs the same one, and calls
a damaged object unreadable, with the reason.

## Garage and SeaweedFS

[`engines.sh`](engines.sh) starts either on a bed of virtual machines, with
three copies, and puts it through power cuts, a full disk and lost metadata.
What came out is in [the trial](../../docs/roadmap/blob-storage-trial.md).

```sh
export PREFIX=storage-2
scripts/storage-bed/bed.sh up vms 3
scripts/storage-bed/bed.sh load dxflrs/garage:v2.6.0   # after a docker pull here
scripts/storage-bed/engines.sh up garage safe
scripts/storage-bed/engines.sh rounds 10 all           # a minute each
scripts/storage-bed/engines.sh lose one index
```

Changes are tried while objects are written and read through every node:

```sh
scripts/storage-bed/engines.sh up garage safe 1 2 3    # on three of five nodes
scripts/storage-bed/engines.sh stock 300               # MB to move around
scripts/storage-bed/engines.sh busy grow 4
scripts/storage-bed/engines.sh busy drain 2
scripts/storage-bed/engines.sh busy upgrade dxflrs/garage:v2.5.0
scripts/storage-bed/engines.sh limits                  # what its S3 has
```

Garage takes more than 10 minutes for each `grow` and `drain`.

After a round with a loss it starts over with an empty cluster, so that the
next one doesn't find the damage. A disk image here only shrinks with `fstrim`:
with several beds, take them down now and then. `busy` and `stock` stop when less
than 10 GB is free here.

## Litestream

[`litestream.sh`](litestream.sh) runs it on node 4, beside a small program
that writes to SQLite ([`rows`](rows/main.go)), with one copy in the engine on
nodes 1 to 3 and one in a stand-in for outside S3, which is a container on the
bed's network. `rows` is built here with cgo, as a static program, so this
machine needs a C compiler and a static libc.

```sh
export PREFIX=storage-4
scripts/storage-bed/bed.sh up vms 4
scripts/storage-bed/bed.sh load dxflrs/garage:v2.6.0 litestream/litestream:0.5.22
scripts/storage-bed/engines.sh up garage safe 1 2 3
scripts/storage-bed/litestream.sh up
scripts/storage-bed/litestream.sh rounds 10 node       # the writing node's power is cut
scripts/storage-bed/litestream.sh gone pause 200       # the copies hang for so long
RESTART=yes scripts/storage-bed/litestream.sh gone pause 200
scripts/storage-bed/litestream.sh vanish 90            # one node of the engine is gone
scripts/storage-bed/litestream.sh big 500
```

`rows` confirms a row only once SQLite has, and numbers have no gaps. So a
check can tell a database that is old, which is what was lost, from one that
is damaged.

## Large files and the gateway

[`large.sh`](large.sh) runs PostgreSQL with pgBackRest, set up as Docktrine
does, and a registry on node 4, with the engine on nodes 1 to 3.
[`network.sh`](network.sh) joins the nodes with WireGuard, straight or through
node 5 as the gateway, without changing their addresses.

```sh
export PREFIX=storage-5
docker build -t docktrine-dbtools:dev dbtools
DISK=14 scripts/storage-bed/bed.sh up vms 5
scripts/storage-bed/bed.sh load docktrine-dbtools:dev
CAPACITY=12G scripts/storage-bed/engines.sh up garage safe 1 2 3
scripts/storage-bed/large.sh front
scripts/storage-bed/large.sh pg up 1000
scripts/storage-bed/large.sh pg backup full all        # all nodes lose power meanwhile
scripts/storage-bed/large.sh pg restore
COPIES=4 scripts/storage-bed/large.sh image up
WHEN=placing scripts/storage-bed/large.sh image blob 700 one
scripts/storage-bed/large.sh image check

scripts/storage-bed/network.sh mode hub                # or: direct, plain
scripts/storage-bed/network.sh measure
scripts/storage-bed/network.sh during scripts/storage-bed/engines.sh speed 1
scripts/storage-bed/network.sh lose 60                 # the gateway is gone for so long
```

A power cut takes WireGuard away: set the mode again. What is deleted on a
virtual machine comes back to this machine's disk with `bed.sh on N fstrim /data`,
which `large.sh` does before it writes much.

## Backups and restores

These test Docktrine's own code, and need no bed. [`backups.sh`](backups.sh)
backs up to destinations that fail and lie. [`restore.sh`](restore.sh) starts two
nodes that keep each other's backups, kills one, and restores its app on the other.
