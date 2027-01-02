# The storage layer in detail

What steps 9 to 48 build on: names, formats, tables, and what happens when
something stops in the middle. The reasons are in
[blob-storage.md](blob-storage.md), the measurements in the
[trial](blob-storage-trial.md). Later steps may add columns and settings. The
formats, the names and the order of the phases change only with the reason in
the notes.

- [Names and words](#names-and-words)
- [Object names](#object-names)
- [Encryption format](#encryption-format)
- [Backends](#backends)
- [Tables](#tables)
- [The gate](#the-gate)
- [Streams](#streams)
- [Counters](#counters)
- [The recovery kit](#the-recovery-kit)
- [Rebuilding the gateway](#rebuilding-the-gateway)
- [Moving an app](#moving-an-app)
- [Volume backups](#volume-backups)
- [Images](#images)
- [The cluster](#the-cluster)
- [The outside copy](#the-outside-copy)
- [Going back to an older release](#going-back-to-an-older-release)

## Names and words

| Word | Is |
| --- | --- |
| Destination | A place to store things: this machine's disk, a node's disk, outside S3, or the cluster |
| Stream | The continuous copy of one SQLite file. Each has an end, and is never written again after it |
| Gate | A small S3 endpoint on the gateway, which every stream goes through |
| Door | The same program on nodes that use the cluster. It adds TLS and refuses what Garage ignores |
| Copy counter | Goes up each time Docktrine is restored on a new gateway |
| Stream number | Goes up each time an app's SQLite file starts a new stream |
| Kit | The encrypted file that a lost gateway is rebuilt from |

**Everything stored has a random ID of 128 bits** (`uid`, 32 hex digits), and
its object names use only that. Database IDs won't do: after going back in
time, SQLite hands out the same numbers again, and a new backup would
overwrite a newer one that the restored database has forgotten. Names of apps
and files don't appear in object names either, since those aren't encrypted.

## Object names

Below the prefix the user picks, on every destination. `<install>` is a `uid`
made once for each Docktrine, so two can share a bucket.

| Name | Holds | Encrypted |
| --- | --- | --- |
| `<install>/about.json` | The format's version and the install's ID | no |
| `<install>/counter/<number>-<uid>` | Who took over as gateway, and when ([counters](#counters)) | yes |
| `<install>/self/<number>-<uid>/<level>/<from>-<to>.ltx` | Docktrine's own database. `<number>` is the copy counter | yes |
| `<install>/streams/<uid>/start` | Whose stream it is, its number, and the one it follows | yes |
| `<install>/streams/<uid>/<level>/<from>-<to>.ltx` | An app's stream, in Litestream's own layout | yes |
| `<install>/backups/<uid>/<n>` | One archive of a backup | yes |
| `<install>/backups/<uid>/list` | The archives with size and checksum. **Written last:** without it there is no backup | yes |
| `check/<random>/…` | What trying a destination writes. Removed at the end | no |
| `<install>/images/<sha256\|sha512>/<ab>/<digest>` | An image's content | outside only |
| `<install>/copies/<bucket uid>/<name hash>/<version>` | A file of an app's bucket ([outside copy](#the-outside-copy)) | yes |

- Counters have 10 digits with leading zeros, so that a listing is in order.
- **An object is written once** and never changed, except by Litestream, which
  may send the same file again after a failure.
- On a disk, the same names are files. A write goes to a temporary file beside
  it, is synced, renamed, and its directory synced.
- PostgreSQL snapshots are in a bucket or prefix of their own, in pgBackRest's
  layout and with its encryption, as today.
- **Docktrine deletes only what its database names.** Objects it doesn't know
  are shown with their size, and a person can remove them. They may belong to
  something a restored database has forgotten.

## Encryption format

Used for everything marked above. The same format on every destination, so an
object can be copied from one to another as it is.

```
header, 48 bytes
   0   4  "DKTO"
   4   1  version, 1
   5   1  size of a piece as a power of two, 16 (64 KiB)
   6   2  zero
   8   8  ID of the storage key
  16  32  random salt
pieces, each
       64 KiB of data, the last one shorter (0 bytes only if the object is empty)
      16  tag of AES-256-GCM
```

- **Key of an object:** HKDF-SHA256 with the storage key as the secret, the
  salt as the salt, and `docktrine object 1`, a zero byte and the object's
  name as the info. The name starts after `<install>/`, so a copy elsewhere
  still opens, and an object put in another's place doesn't.
- **Nonce of a piece:** 12 bytes. The first is 1 for the last piece and 0
  otherwise, then three zeros, then the piece's number from 0 as 8 bytes, big
  end first. The header is the additional data. The last piece's mark is what
  tells that an object was cut short.
- **Size:** `data = object − 48 − 16 × pieces`, with
  `pieces = ceil((object − 48) / 65552)`. So listings can show the real size
  without opening anything, and a length is known before sending.
- **A part of an object** is read by its pieces only. The size comes from the
  database or the list. Where neither has it, the last piece is opened too, as
  otherwise a shortened object looks whole.
- Data is given out a piece at a time, each after its check. When one fails,
  the connection is broken off: never a complete answer. The first piece is
  checked before there is an answer at all.
- A part takes up to three requests: the header, the last piece and the part. If
  the object was written again between them, the header has another salt, and
  reading starts over.
- SHA-256 of the whole object, as stored, is kept in the database or the list,
  and compared after writing where the store gives one, when the whole object is
  read, and when checking. It also finds an older object put back under the same
  name, which opens like the right one. In a part, only another size shows that.

**A vector for step 11.** Storage key `00 01 … 1f`, key ID `01 02 … 08`, salt 32
times `a0`, name `backups/0000/1`, and the first 65,539 bytes of `docktrine`
repeated. The object is 65,619 bytes, its SHA-256 is
`82d5ef00063a6472f18f7166fac77f7eb42a8c8bb6035f6329d5dbcbcf2962c0`, and it ends
with `9abec7232e674d247d72066bfb27eecffb2336`.

**Storage keys** are random, 32 bytes, apart from `secret.key`, which encrypts
them in the database. An object says which one it needs. A new one is used only
once a kit that holds it was downloaded, and old ones stay as long as anything
needs them. **The very first is used at once:** backups start before there is a
kit, and waiting would keep them on the nodes they protect against. Until a kit
holds it, copies elsewhere are lost with the gateway, which the UI must say.

**A node never gets a storage key.** For a backup it gets the key of that one
object, for one try: the same key for different data would weaken the encryption,
so a backup that starts over gets a new one. For streams it gets none: the gate
encrypts.

**What isn't encrypted by this:** data on the disk it came from, such as
today's volume backups on the app's own node and the registry's folder; images
in the cluster, as [nodes fetch those directly](#images); and app buckets in
the cluster, which apps use with their own S3 clients. The storage page says
so.

What it doesn't protect against: whoever can write to the store can delete, or
hide the newest objects. The [scheduled test restore](#docktrines-own-stream)
finds the second for Docktrine's own copy.

## Backends

One interface, `Store` in `internal/storage`: `Put(name, size, reader)`,
`Get(name, from, to)`, `Stat`, `List(prefix, after)`, `Delete(names)`, `Sweep` for
what unfinished writes left, and, where there is one, `PutNew`, `Link(name,
method, for how long)` and uploads in parts, also with a link for each part. What each
must do is written there, and `internal/storage/storagetest` tests it on every
backend. `Encrypted` is a `Store` around any of them, for the objects of one
install.

| | Disk here | Disk of a node | Outside S3 | Cluster |
| --- | --- | --- | --- | --- |
| Parts of an object | yes | yes | tested | yes |
| Objects over 5 GB | yes | yes | with uploads in parts | with uploads in parts |
| Links that run out | no | no | tested when added | yes |
| Write only if it isn't there | yes | yes | tested; never relied on | **no, and says yes** |
| Versioning, object lock | no | no | tested | **no, and says yes to lock** |

What each use needs, as `Needs` in the same package says:

| | Can't do without | Better with |
| --- | --- | --- |
| Docktrine's own database, streams | parts of an object, objects over 5 GB | |
| Volume backups | objects over 5 GB | links: else the gateway carries the data |
| Images | parts of an object, objects over 5 GB | links: nodes fetch them straight |
| PostgreSQL snapshots | S3 itself, as pgBackRest doesn't go through the interface | |

- **Nothing needs "only if it isn't there", versioning or object lock.** The
  cluster has none of them. A test makes sure it stays so.
- **Names** are letters, digits, `-`, `_` and `.`, in parts with `/` between them
  that don't start with a dot. No name is also the start of another (`a` and
  `a/b`): a disk can't have both.
- **A directory that isn't there is an error,** never an empty store, and is
  never made. When a disk isn't mounted but its empty directory is there, only
  the missing `about.json` tells: look for it before using a destination.
- **Tested by doing it, never by the answer alone:** to add a destination,
  Docktrine writes an object, writes it again with `If-None-Match: *` and looks
  which one is there. The results are kept in `provides`.
- **The disk of a node** is reached through Docker, as backups are today: a
  helper container (`docktrine-wg disk`, `internal/storage/nodedisk`) writes what
  Docktrine hands it. No port is opened. Docktrine passes the data from one node to
  the other, already encrypted.
  - It's in `/var/lib/docktrine/storage`, which Docktrine makes, or in a directory
    that exists. A node has one destination at most: a second would be lost with the
    first.
  - **Nothing is done without `about.json`.** When the disk isn't mounted, a
    directory that looks empty would else mean that every copy is gone, and that
    deleting worked.
  - A file becomes an object only when Docktrine said that it's complete and the
    checksum is right. Both sides say that they live, and give up after 2 minutes of
    silence.
  - Writing stops when less than 512 MB would stay free: apps use that disk too.
  - It needs no size and no parts (`Streamer`), so Docktrine has little of it in
    memory.
- **A server that isn't there or too busy says nothing about what it can do:** then
  the trial fails as a whole. Whatever the trial didn't see, Docktrine doesn't ask
  for later, even where the server would say yes.
- **A yes to the second try isn't trusted.** When the first request to put an
  upload together got no answer, Docktrine looks for the object after the second. A
  server that was killed in between said 200 and had none.
- **Names have at most 400 characters.** Garage takes 479 with its index in LMDB,
  and answers 503 to longer ones, so a file of an app with such a name can't be in
  a bucket of the cluster.
- **Links can't be taken back,** and one for writing works until it runs out, also
  after the object is there. So they are short.
- Uploads that weren't finished are ended after a day without a new part, by
  Docktrine, and only below the destination's folder. Without one given, the folder
  is `docktrine`.

## Tables

New ones in `internal/database/storage*.go`. Times are UTC. Secrets are
encrypted with the secrets' box. Nothing in the existing tables changes its
meaning, so an older release can still read them.

| Table | Holds |
| --- | --- |
| `storage_destinations` | `uid`, `name`, `kind` (local, node, s3, cluster), `server_id` (of a node's disk), `settings` (JSON: address, bucket, prefix, region), `credentials` (encrypted), `provides` (JSON), `state` (checking, ok, failing, removing), `message`, `checked_at`, who and when |
| `storage_keys` | `id` (8 bytes, hex), `key` (encrypted), `state` (waiting for a kit, current, old), `created_at` |
| `storage_uses` | `use` (self, streams, backups, images, databases), `destination_id`, `keep`, `keep_days`. Where things go unless the app says otherwise. Backups may have several rows, the others one. For backups no destination is the app's own node, and no row at all is that alone |
| `backup_copies` | `uid`, `backup_id`, `destination_id`, `status` (running, succeeded, failed, deleting), `objects` (JSON: name, size, SHA-256), `size`, `leftovers` (failed, and objects may be left), `checked_at`, `message`, times. One row for each destination a backup is in; the app's own node is the backup's own row |
| `storage_streams` | `uid`, `kind` (self, app), `app`, `environment`, `file` (the path in the container), `number`, `follows` (the `uid` before it, and up to where), `server`, `volume`, `destination_id`, `access_key`, `secret` (encrypted), `state` ([streams](#streams)), `last_txid`, `sent_at`, `behind_since`, `wal_bytes`, `local_bytes`, `ended_at`, `keep_until`, `message`. Unique: one that isn't ended for each app, environment and file |
| `storage_kept` | What a move or a restore left behind: `app`, `environment`, `server`, `volume`, `why` (moved, lost, restored), `state` (pending: not seen stopped, stopped, kept), `stream_uid`, `cut_txid`, `keep_until` |
| `storage_operations` | As `managed_database_operations`: `kind`, `subject`, `phase`, `params`, `status` (running, undoing, succeeded, failed), `message`, `log`, who, times. Unique: one running or undoing for each `subject` |
| `storage_tests` | Test restores: `stream_uid`, `started_at`, `finished_at`, `status`, `restored_to`, `bytes`, `message` |
| `storage_cluster` | One row: `state`, `image` (with digest), `version`, `region`, `rpc_secret`, `admin_token` (both encrypted), `layout_version`, `previous_image`, and for the outside copy `outside_id`, `outside_keep_days` and `outside_held` (JSON: buckets that lost many files at once, until a person says it was meant) |
| `storage_cluster_nodes` | `server_id`, `node_id`, `site`, `data_path`, `meta_path`, `limit_bytes`, `role` (storage, passing: holds nothing), `state` ([the cluster](#the-cluster)), `used_bytes`, `seen_at`, `message`, `node_key` (encrypted) |
| `storage_cluster_snapshots` | `server_id`, `taken_at`, `bytes`, `status`, `checked_at`, `message` |
| `storage_buckets` | `uid`, `name`, `destination_id`, `engine_id`, `quota_bytes`, `quota_objects`, `expire_days`, `public_route_id`, who and when |
| `storage_bucket_keys` | `bucket_id`, `name`, `rights` (read, write), `access_key`, `secret` (encrypted), `app`, `environment` and `secret_prefix` (when it is a link's), `state` |
| `registry_blobs` (changed) | gains `unused_since`, nullable |
| `backups` (changed) | gains `stopped`: the containers a running backup stopped |
| `environments` (changed) | gains `backup_places` (JSON: where its backups go and how many are kept, if not where everyone's do), `backup_daily_at` (15:04 in UTC, or empty) with `backup_daily_since`, and `sqlite` (JSON: the files and what happens when the node is lost) |
| `network_members` (changed) | gains `gateway_key` (the public key of the gateway it trusts, as far as Docktrine knows) |

`docktrine_meta` gains `install_uid`, `copy_counter` (number and `uid`) and
`kit_fingerprint`.

- **Names, not rows:** backups, streams and kept data go by app and environment
  name, so they outlive a destroyed environment, as `backups` does today.
- **The stores are the truth** about what can be restored. These rows say who
  and why, and can be made again from the objects.
- **The list of what the outside copy holds isn't here.** It can have millions
  of rows and would be streamed. It has its own file,
  `data/storage/copied.db`, which can be made again from two listings.

Operations follow the rule databases have: **the phase is saved before it
starts, each can be repeated, and after a restart it goes on from there.**

## The gate

A container `docktrine-gate` on the gateway, from Docktrine's image with another
command. It isn't a part of Docktrine's process, for two reasons: the last
changes of Docktrine's own database must still get through after Docktrine has
stopped, and an update of Docktrine shouldn't hold up every app's stream.

- **It listens** on the Docker network `docktrine-storage` and, with the private
  network on, on the gateway's address there, port 9480. The gateway's firewall
  lets only nodes reach it, not devices. Without the private network, only apps
  on the gateway's own machine can have streams.
- **Its rules** are in `gate.json` in its own volume (0600): the destination and
  its key, the storage keys, and each stream's access key, secret and prefix.
  So it starts without Docktrine. A missing or broken file means nobody gets
  in.
- **Docktrine talks to it** over a Unix socket in `data/storage`: give a
  stream access, end it, and ask how it is. The gate has written and synced the
  file before it answers.
- **It doesn't open** `docktrine.db`.

**What a stream may do:** `PutObject`, `GetObject` with or without a range,
`HeadObject` and `ListObjectsV2`, below its own prefix. Everything else gets 403,
or 501 where S3 has the request and the gate doesn't. That includes:

- **deleting.** Litestream runs with `retention.enabled: false` and then never
  asks for it. Docktrine cleans up ([streams](#streams)). So a node that was
  taken over can't wipe its history.
- **writing again.** A file name that is already there with the same content is
  answered with 200 and nothing is written. With other content it's refused,
  and an alert says that two are writing to one stream.

Requests are signed (SigV4) with the stream's own key. The signature holds the
SHA-256 of the data, which the gate checks before it finishes the object at the
destination. Litestream sends each file whole with its length, so the length of
the encrypted object is known from the start.

**`HEAD` answers with the time of the change.** Litestream keeps it in the
header `x-amz-meta-litestream-timestamp` and asks for it when going back to a
moment. Without it, a restore to 14:05 [gives the newest version and says
nothing](blob-storage-trial.md#before-building-the-gate-step-7). The gate reads
it from the file itself (bytes 32 to 39 of an LTX file, milliseconds), so it is
right on every destination and after every copy.

### Ending access

1. Docktrine tells the gate to end the stream.
2. The gate writes and syncs its file without the stream, refuses new requests,
   breaks off those in progress, and waits until none is left.
3. It answers. Only then is the stream ended.

No answer in 10 seconds: Docktrine stops the gate's container, writes the file
itself and starts the gate again. Other streams wait meanwhile. If Docker on
the gateway doesn't do that either, **nothing moves** and an alert says so.

**A file can still arrive after that,** when the provider had all of it before
the connection broke. It can't do harm: the new stream has another prefix, and
the restore goes up to a number that was written down after the end, not to
"the newest".

### When the gate is away

| What | Happens |
| --- | --- |
| It restarts, seconds | Litestream tries again. Nothing to do |
| It's away longer | Changes wait on the node's disk. Alert by how long the disk lasts |
| A node starts while it's away | Litestream isn't started until the gate answers. The app runs, unless it [moves by itself](#an-app-that-moves-by-itself) |
| Its file is lost | Nobody gets in. Docktrine writes it again when it starts |
| The destination is away | The gate passes on 503. As above |
| It stops in the middle of an upload | The destination has no such object, or the whole one. Litestream sends it again |

**Before the gate has access per stream (steps 16 to 23)** Docktrine's own
stream needs encryption too. So step 16 builds the gate with one stream and the
format above, reachable only on `docktrine-storage`. Step 24 adds access for
each app's stream, the private network and ending access.

## Streams

One Litestream container for each environment, `docktrine-stream.<app>.<env>`,
with the app's volume and the file owner's user. It's on a network of its own
with a way to the gate and not on the app's. Docktrine's own is
`docktrine-stream`.

Litestream's settings: `retention.enabled: false`, `sync-interval: 1s`,
`snapshot.interval: 24h`, and none of its limits for the `-wal`. Docker never
starts it by itself (`no`): a loop on the gateway does, every 5 seconds, once
the gate answers.

| State | Means | Next |
| --- | --- | --- |
| `setup` | Has a row and a `start` object, no access yet | `first` |
| `first` | The whole database is being sent | `ok`, `failing` |
| `ok` | Less than a minute behind | `behind`, `ending` |
| `behind` | Something waits for longer than that. Alert | `ok`, `filling` |
| `filling` | At this speed the disk is full within a day. Critical alert | `behind`, `ok` |
| `failing` | Litestream stops or reports something that waiting doesn't solve | `ok` |
| `ending` | Access is being ended | `ended` |
| `ended` | Nothing is written any more. `last_txid` is its end | removed after `keep_until` |

An app's data can be restored to any moment while its streams are kept: within
one, or within the ones it follows.

**Cleaning up** is Docktrine's, once an hour, for each stream with `keep_days`:

1. The newest snapshot (level 9) older than `keep_days` is the base. Without
   one, nothing before is deleted. The newest snapshot of all always stays.
2. What ends at or before the base is deleted, except the base.
3. A file of a lower level is deleted once a single file of the next level
   covers all of it and it is older than an hour (level 0), a day (1) or a week
   (2). So recent moments are finer than old ones, and there is never a gap.

Stopping in the middle leaves files too many, never too few: each is covered by
another that is still there.

**Restoring** always has a time limit. When the gate refuses a damaged object,
Litestream tries again and again and doesn't end by itself. Docktrine asks the
gate what was refused, stops the restore and names the object. Litestream leaves
no file then. After a restore: `integrity_check`, then the file goes in place by
renaming.

### Docktrine's own stream

- Litestream shares `data/` with Docktrine. On an orderly stop, Docktrine goes
  first, then Litestream (exit 0: all was sent), then the gate.
- **Whenever `docktrine.db` is replaced** (a restore, or the installer going
  back to a backup) it gets a new `self/` prefix. Litestream would otherwise go
  on in the old one with another history.
- **Test restore:** daily by default. Into `data/storage/test`, needing room for
  the database once; `integrity_check` and `foreign_key_check`; then the newest
  audit entry and the number of rows of each table are compared with the live
  database as it was when the test began. Left-over files go at the next start.
- **"Safe" needs all four:** a test that passed in the last 2 days, nothing
  waiting for longer than 5 minutes, a destination that isn't this machine, and
  a kit that is current.

## Counters

Neither engine's conditional writes can be relied on, so nothing is ever
overwritten: each step up is a new object with a random ID in its name.

**The copy counter** tells which gateway is in charge.

- Docktrine keeps its own number and ID in the database, and lists
  `<install>/counter/` at the start, every minute, and **before it deletes
  anything at a destination**.
- A higher number, or the same number with another ID: another gateway took
  over. It goes into **shut out**: no deploys, moves, deletes, gate or streams;
  pages can be read, and say since when and from where.
- It can't be read: Docktrine goes on, except for deleting at the destination.
  Rule 1 wants that, and the new keys cover it.
- **Only two commands raise it,** both by a person: the restore, and
  `docktrine-api storage take-over` on a machine that is shut out by mistake. Each
  writes down its number and ID on its own disk first, then the object, then lists
  again. Somebody else with the same or a higher number: it stops and says so.
  Two at once can both stop, never both go on; a person starts one again.

**The stream number** tells which copy of an app's file is the last one. It is
in the `start` object, since a restored database may be older than the last
move. The highest number for an app, environment and file is the one in
charge. Only Docktrine writes it, while it holds the operation for that
environment, so there are no ties unless two gateways run; then the copy
counter decides.

## The recovery kit

One file, `docktrine-kit-<date>.age`: a tar, encrypted with a passphrase in the
[age](https://age-encryption.org) format (`filippo.io/age`, BSD-3-Clause). It's a
known format with its own tools: should nothing of Docktrine be left,
`age -d kit.age | tar -x` opens it.

| In it | For |
| --- | --- |
| `kit.json` | Version of the kit, install ID, Docktrine's version and image, the copy's destination with its key, when it was made |
| `env`, `compose.yml` | Settings. `.env` may hold `DOCKTRINE_SECRET_KEY` |
| `secret.key`, `registry-token.key`, `ssh/` | As in `data/` and beside it |
| `storage-keys.json` | All storage keys |
| `network/` | The gateway's WireGuard key, from the volume `docktrine-wg-data` |
| `databases.json` | The encryption keys of PostgreSQL snapshots in S3 |
| `READ ME.txt` | What it is, and the steps by hand |

- Docktrine proposes a passphrase of six words. One of the user's needs 14
  characters. It's asked for twice and never stored.
- Downloading needs a permission of its own and the confirmation that sensitive
  actions have. It's in the audit log and is never kept on the server.
- **Is it current?** `kit_fingerprint` has an HMAC of each item (key from
  `secret.key`). Another value for any: "The kit is out of date", and which
  part. The age of the kit alone isn't a reason.
- Each gateway key, storage key or destination key that changes makes it out of
  date. So after a [rebuild](#rebuilding-the-gateway), the last step is a new kit.

## Rebuilding the gateway

Two parts. The installer does what needs no Docktrine, the rest is an operation
of the new Docktrine.

### Before Docktrine runs

`install-server.sh --restore kit.age [--to <time>]`. Its phase and choices are in
`<dir>/restore/state.json`, in a directory only root can read. Run again, it goes
on from there; `--restart` forgets it.

| Phase | Does | Stopped in the middle |
| --- | --- | --- |
| `kit` | Asks for the passphrase, opens the kit into `restore/` | Nothing outside `restore/`. Again |
| `look` | Reads the counters, finds the newest `self/` prefix and shows from when to when it can restore. **If the old gateway sent something in the last 5 minutes, it stops and asks** | Nothing changed |
| `fetch` | Restores the database to `restore/docktrine.db` and checks it. Takes the release that the database was last opened with, or a newer one | The file is fetched again |
| `claim` | Raises the copy counter | The number and ID were written down first: the same object is written again. **From here the old gateway is shut out.** To give up: `take-over` on the old one |
| `place` | Moves `data/`, `.env`, `ssh/` and the WireGuard volume into place. Refuses when there is a `data/` it didn't make | Each is moved by renaming, and skipped if it is there |
| `start` | Starts Docktrine, which finds `data/storage/takeover.json` | Starts it again |

It asks for the endpoint's DNS name to be pointed at the new machine, and waits
until it is. Nodes follow within minutes.

### The new Docktrine: operation `takeover`

Until `compare` is done, Docktrine changes nothing on nodes but keys: no
deploys, moves, clean-up or automatic updates. **Running apps are never stopped
by it.** The file is removed once the operation is in the database.

| Phase | Does | Stopped in the middle |
| --- | --- | --- |
| `stream` | Starts a new `self/` prefix and waits until the database is there | The prefix was written down. Goes on |
| `streams` | Reads each stream's `start` object. Where the number is higher than the database's, the app moved after the moment that was restored: the database takes that over | Only reads, then one transaction for each app |
| `gate` | New access keys for every stream. The gate opens for each once its node has the new ones | Streams wait on the nodes |
| `keys` | [New keys](#new-keys), node by node | By node, see below |
| `compare` | What runs on each node against the database: missing, unknown, another version. Listed for a person, and nothing is changed | Again |
| `finish` | Asks for a new kit, and for a new key at the outside S3, which the old machine still has. Stays open as a warning until both are done | – |

Nodes that don't answer don't hold up the rest. They stay in `keys` and the
operation shows them.

### New keys

The gateway's key can't just be replaced. A node that was away trusts only the
old key and dials the old port, and one WireGuard interface has one key. So for
a while there are two:

- `wg0` gets the new key, on the next port (51821 when it was 51820).
- **The old entrance** keeps the old key on the old port. Only Docktrine's own
  connections to a node pass it, to switch that node. Nothing else is forwarded.

| State of a node | Means | Next |
| --- | --- | --- |
| `old` | Comes in by the old entrance. Gets no deploys, no traffic and no access to the gate | `offered` |
| `offered` | Its agent has the new key and port beside the old ones, and a new key of its own | `trying` |
| `trying` | It switched and has a minute to reach the new one. Otherwise it goes back by itself, as with rotating a node's key today | `new`, `old` |
| `new` | It was seen with the new key. The new SSH key is added and tried, then the old one removed | `done` |
| `done` | Trusts nothing of the old gateway's | – |

- Each state is saved before the next begins. Stopped anywhere, the node is
  asked what it has: both ends keep old and new until the new one was seen.
- **The second port must be open** at the provider. The first node shows whether
  it is. If not, Docktrine says so, and that node is back on the old one.
- When all are `done`, or the user removed the rest, the old entrance closes.
- **A node that comes back later** comes in by the old entrance and is switched
  before anything else. While the old gateway is still running too, it may find
  that one first, until the DNS name leads it here.
- **People's devices** trust the gateway's key as well. Each needs its config
  again, and My devices says so. `docktrine connect` gets a new one each time
  anyway.
- Rotating the gateway's key without a loss is the same from `keys` on.

### The old gateway comes back

| It can reach | Then |
| --- | --- |
| The copy and the nodes | Sees the higher counter before it changes anything: shut out |
| The nodes, not the copy | Nodes that are `done` refuse its keys. Those still `old` would take its orders: that's why they are switched first, and why the rebuild lists them |
| The copy, not the nodes | Shut out. Its stream goes to its own old prefix, which nobody reads any more |
| Neither | Its own apps on that machine go on. It does no harm to others |

An app that ran on the gateway's own machine is like one on a lost node: with a
stream or a backup it can be restored, and is listed.

## Moving an app

For environments with one replica and `sqlite:` in `docktrine.yaml`:

```yaml
sqlite:
  files: [/data/app.db]   # paths in the container, in a named volume
  when_lost: wait         # or: move
```

With `when_lost: move`, other files in the volume come from the newest backup
that isn't on the lost node. Without such a backup, Docktrine refuses the setting
until the user confirms that they would be lost.

### Planned move

Operation `app-move`. Nothing is lost, or nothing happens.

| Phase | Does | It fails, or is stopped |
| --- | --- | --- |
| `check` | The other node: reachable, room for the database twice, can run the image, which it pulls | Ends. Nothing changed |
| `stop` | Visitors get a page that says it's moving. Docker may no longer start the app (`no`), then it's stopped | Undo: start it again |
| `send` | Stops Litestream. **Exit 0 means all was sent.** Then the file is merged (`wal_checkpoint(TRUNCATE)`), and its SHA-256 and the last number are written down | Undo |
| `files` | The rest of the volume, as a backup | Undo; the backup stays |
| `end` | The gate ends the stream | Undo: a **new** stream on the old node |
| `restore` | On the other node, up to that number. **The file must have the same SHA-256:** a restored file is the same byte for byte | Undo; what was restored is removed |
| `begin` | A new stream with the next number: `start` object, access at the gate | Undo; that stream ends |
| `start` | Starts the app there, waits until it's healthy, then Litestream | Undo; that volume is kept for 7 days, as the app may have written by itself |
| `switch` | One transaction: node, stream, and the old volume as kept. Then the routes | **From here only forward.** Traffic may have arrived |
| `tidy` | Removes the old containers. The old volume stays for 7 days | Again, until the node answers |

Undoing starts the app on the old node and waits until it's healthy. If the old
node is lost in the meantime, the undo can't finish: after `send`, all data is in
the stream, so Docktrine goes forward instead.

### Automatic move

| State | When | Next |
| --- | --- | --- |
| watched | `when_lost: move`, and its stream has been `ok` once | silent |
| silent | No handshake for 3 minutes and no answer from Docker twice, as for replicas | waiting, or watched |
| waiting | 5 more minutes. **Not while the gateway itself has trouble with its network:** every node looks lost then | operation `app-rescue`, or watched |
| held | Can't or mustn't move: access couldn't be ended, no node has room, nothing to restore, or Docktrine is shut out. Alert with the reason, tried again every minute | waiting, or watched if the node is back |

Operation `app-rescue`. If the node is back before `end` has begun, it's called
off.

| Phase | Does | It fails, or is stopped |
| --- | --- | --- |
| `choose` | A node, as for replicas, with room for the database twice | Held |
| `end` | The gate ends the old stream | Repeated. Without an answer: held. **Never undone:** the old copy can't go on in that stream |
| `cut` | Lists the stream and writes down the last number that everything up to it is there for, and its time | Repeated: the number can only be higher, until it was written down |
| `restore` | Up to that number; `integrity_check` | Repeated on this node, then on another |
| `files` | The rest of the volume from the newest backup | Repeated |
| `begin`, `start` | As in a planned move | Repeated. After three times, held, with the app stopped |
| `switch` | One transaction: node, stream, and the old copy as `pending`. Then the routes, to the new copy only | Only forward |

The app, the alert and the page then say how much can be missing at most: the
time between `cut` and the last sign of the node.

If the node comes back after `end` and before `switch`, its copy is stopped as
below and the move goes on. It isn't called off: that copy may have rows that
nobody else has, and choosing isn't Docktrine's.

### An app that moves by itself

**Docker mustn't start it.** After a reboot, the old copy would run before the
gateway is heard from. Of Docker's settings only `no` prevents that: `on-failure`
[starts it after a power cut too](blob-storage-trial.md#before-building-the-gate-step-7).
So apps with `when_lost: move` get `no`, and the loop on the gateway starts them,
as it does for databases with replicas. This takes the place of an agent on the
node, which the design had proposed: the agent has no access to Docker, and
shouldn't get it for this.

The cost: **a crash or reboot while the gateway is away leaves such an app
stopped** until it's back. With the gateway there, it's started again within
about 5 seconds. The docs and the setting say so. Other apps stay on
`unless-stopped`.

### The old copy

| State in `storage_kept` | Means | Next |
| --- | --- | --- |
| `pending` | Not seen stopped. Looked for every 5 seconds, before anything else on that node. Alert | `stopped` |
| `stopped` | Set to `no`, stopped, its container and Litestream's removed | `kept` |
| `kept` | The volume is still there. What the file has after `cut_txid` is offered as a download and as a copy to look at | removed after 7 days, or by the user |

- **While it is `pending`** it may still run. Visitors don't reach it, and it
  can't write to the store. Other apps on its own node can still talk to it over
  the node's network, which the alert says.
- It's stopped before the node gets deploys or counts as back.
- Stopped in the middle: each step looks at what is there and repeats.
- The node was removed from Docktrine: the row goes, with a warning that it may
  still run.

## Volume backups

- **On the app's own node** as today, in the same place and format. That stays
  the default, and the page warns when it's the only copy.
- **Elsewhere:** a helper container of the agent's image (`docktrine-wg send`)
  reads the data, packs and encrypts it, with the key of that one object, and
  sends it. Docktrine talks to it over its input and outputs
  (`internal/storage/sending`).
  - To S3 or the cluster, straight from the node, in parts of 64 MB, each with a
    link that is good for that part only and for an hour. Docktrine finishes the
    upload itself once it has all parts and sizes. So the node can't read,
    replace or delete anything, and the gateway doesn't carry the data.
  - Where the node can't reach it, or there are no links, Docktrine passes it on,
    one part at a time. Whether the node can is tried before the app stops.
- **How long the app is stopped:** with a copy on its node, only for that one, which
  is then sent while the app runs. Without one, until every destination has it.
- **One good copy makes a good backup,** also before a deploy. When the node has no
  room, the destinations still get theirs.
- **How many are kept** is counted in each place by itself: the newest `keep`, and all
  from the last `keep_days`. Without either, as many as the environment says. The
  newest good one in each place stays.
- **Every day, only when asked for,** per app: it stops the app. It starts within 2
  hours of its time or not at all that day, one app after the other on each node.
  Any backup since then counts, also one that failed. After the 2 hours it's late.
- **What can be restored** (`internal/deploy/backupstate.go`) leaves out destinations
  that fail and nodes that don't answer. Destinations are tried every day, and those
  that fail every 10 minutes.
- **A destination is removed only when nothing goes there.** Its objects stay, and
  its copies are forgotten. Adding the same folder again doesn't find them: reading
  the lists back in is for the rebuild of the gateway.
- **Changing one** to another address, bucket or folder takes the newest copy's `list`
  being there, and another address takes both keys again.
- `list` is written last, then the row becomes `succeeded`. A copy without a
  `list` is never offered.

| Stopped | Then |
| --- | --- |
| The node, or the helper | The copy is `failed`, the upload is ended, and the other copies aren't affected |
| Docktrine | At the start, a `running` copy whose helper is gone is `failed`. One with a `list` is checked, and then `succeeded` |
| While deleting | `list` goes first. The rest is deleted again |
| Docktrine, while the app is stopped for a backup | The containers it stopped are in the backup's row, and start at the next start |

**Restoring** fetches everything first and checks it, then stops the app. So a
copy that is damaged or can't be reached never costs the data that is there. The
node's own is tried first, then the others. Docktrine decrypts a copy and hands it
to the node, in a volume that goes when Docktrine does.

**On another node** (`internal/deploy/restore.go`), a restore is for when the app's
own is gone. Two nodes can each have the other's disk as a destination.

- **A node's disk is no other place for the apps on that node.** With both disks as
  everyone's places, an app is backed up on its own node as today, and encrypted on
  the other.
- **Without a node given** it's where the environment is now, not where the backup was
  taken. Those differ after a move.
- The copies are tried first and the old node last, as that is probably gone.
- **The app on the old node runs until the data is on the new one.** Then it's
  stopped there, gets the restart policy `no`, and is deployed on the new one.
  When the deploy is refused, it starts again on the old one.
- A volume there that isn't the environment's is never written over. Volumes that
  were made for a restore that failed are removed.
- **If the old node doesn't answer,** its containers start again with it. The answer
  says so; the list of [old copies](#the-old-copy) will stop them.

An environment's `backups` row stays what it is today. When there is no copy on
its own node, its status is `elsewhere`, which an older release doesn't offer to
restore. When nothing else is left of it, its row goes.

## Images

- Content goes by its digest and is the same wherever it is.
- **Encrypted outside, not in the cluster.** Nodes fetch layers with a link
  straight from the cluster, and Docker can't decrypt. From outside S3, the
  registry fetches, decrypts and passes them on.
- **An upload** is collected in `data/registry/uploads` as today. After its
  digest was checked, it's written once under its final name, and only then does
  `registry_blobs` get its row. Stopped before that: the client asks how far it
  was and goes on, or the collected file is sent again.
- **Cleaning up:** content that nothing refers to gets `unused_since`, and is
  deleted when that is longer ago than the days that Docktrine's database can go
  back, plus one. Used again, the mark goes. Without a stream it is as today.
  After a restore, all marks start from now.

## The cluster

Garage, one container `docktrine-store` on each node, on the host's network but
listening only on the node's private address. Garage's S3 and admin ports are
closed to everything but the doors and Docktrine: an app that got past the door
would get the `200` for things Garage ignores.

**Always set:** `replication_factor = 3`, `consistency_mode = "consistent"`,
`metadata_fsync` and `data_fsync`, `metadata_auto_snapshot_interval = "6h"`, all
others in `bootstrap_peers`.

**The door,** `docktrine-store-door`, on each node that uses the cluster: TLS with
a certificate from Docktrine's own authority, passes requests to a storage node
that answers, and refuses with 501 what Garage doesn't do: writes with
`If-Match` or `If-None-Match`, object lock, versioning, policies and ACLs. It has
no keys; clients sign with theirs.

**Buckets in Garage:** `docktrine` for everything under `<install>/`, one for each
PostgreSQL database, and one for each app bucket. Garage's keys are good for
whole buckets, which is why streams go through the gate here too.

| State of a node | Means | Next |
| --- | --- | --- |
| `preparing` | Directory, limit and image are checked; Garage starts; its `node_key` is synced and copied to the database | `joining`, or removed |
| `joining` | In the layout. Old objects start to move after about 10 minutes | `active` |
| `active` | Holds its share | `draining`, `away` |
| `away` | Doesn't answer. What has only two copies is counted | `active`, `lost` |
| `lost` | The user says it won't come back, or replaces it | removed |
| `draining` | Passes requests on and holds nothing new, while its data goes elsewhere | `empty`, or `active` if called off |
| `empty` | Docktrine counted three copies of everything without it | removed |

- **One change of the layout at a time,** as an operation with the phases
  `check` (the room that will be left), `apply`, `wait`, `count`, `release`. The
  layout's version is written down before `apply`; after a stop, Docktrine asks
  Garage for its version to see whether it was applied.
- **Before `release`, calling it off** is another change of the layout, which
  puts the node back. After it, the node is added again like a new one.
- `count` asks the nodes, as Garage doesn't say when it's done. Until then the
  page says "moving", and for the first 10 minutes that nothing is seen yet.
- **Fewer than three nodes left:** refused.
- **Metadata:** after each snapshot Docktrine has the node sync it and checks
  that it opens. To restore one: stop Garage, put the snapshot at
  `db.lmdb/data.mdb`, start, `repair tables`, and never `repair blocks` before
  that.
- **Upgrades** within a major version go a node at a time, each healthy before
  the next. Between major versions all stop, with a snapshot first. Stopped in
  the middle, both versions run side by side within a major version; the
  operation goes on, or back where the release notes allow it.
- **Writes stop at 90% of a node's limit,** or with less than 5% of the disk
  free, except for deletes. Alerts come before that, by days.

## The outside copy

A loop in Docktrine, with a speed limit, as the outside key stays on the gateway.

- **What is Docktrine's** is copied as it is, under the same name. So outside S3
  can take the cluster's place without changing anything.
- **Files of app buckets** are encrypted, as `copies/<bucket uid>/<name hash>/
  <version>`. `<name hash>` is an HMAC-SHA256 of the name, since names may say
  something. `<version>` is the time of the change and the ETag. The name, type
  and metadata are at the start of the encrypted data, so a bucket can be
  restored without any list.
- **It can't tell a wanted delete from a mistake.** A file that is gone or
  replaced stays outside for 30 days, and the page says so. The days count from
  when Docktrine saw it. If the list is lost, they start again: later, never
  earlier.
- **If more than a tenth of a bucket is gone at once,** nothing of it is deleted
  outside until a person says it was meant.
- Each pass compares two listings, so it needs no memory of where it was.
  Stopped in the middle, it starts again and skips what is there.
- PostgreSQL's own copies go by pgBackRest to a second target, as today.
- **Restoring the cluster** is a new cluster: buckets and keys from the
  database, then the files, newest version each, or those of a moment. Apps keep
  their keys: Garage can import them.

**Moving between destinations** (step 43) is the same loop once more: copy,
compare every object by size and SHA-256, switch in one transaction, delete the
old ones after 7 days. Before the switch it can be given up, and after it
switched back while the old ones are there. A stream ends and starts anew at the
other place.

## Going back to an older release

- New tables and columns are only added. An older release doesn't look at them.
- WAL mode stays in the file, and older releases open it. The installer stops
  Docktrine, Litestream and the gate before it copies `data/`.
- An older release knows no gate and no loop that starts apps. So before going
  back, the installer gives apps with `when_lost: move` their `unless-stopped`
  again and removes Litestream's containers. Operations in progress must finish
  first.
- Images that are only in a store are brought back to the disk first. It says how
  much room that needs, and refuses without it.
- Forward again, streams start anew.
