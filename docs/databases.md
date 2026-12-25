# Managed databases

Docktrine runs PostgreSQL for your apps: created in one step, linked to an app
with its own user, copied every day while it runs, restored to any second, and
kept in step on other nodes. Everything is on the **Databases** page, in
[`docktrine db`](cli.md), in the API and for [assistants](mcp.md).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/database-dark.png">
  <img src="assets/screenshots/database-light.png" alt="A database's page: its state, node, size and snapshots, the apps linked to it, and tabs for data and users, snapshots, replicas, monitoring, settings and logs">
</picture>

| You want to | Go to |
| --- | --- |
| Give an app a database | [Your first database](#your-first-database) |
| Move one that an app already has | [Import](#import) |
| Get back what was deleted | [Restore](#restore) |
| Survive the loss of a node | [A second copy in S3](#a-second-copy-in-s3), [read replicas](#read-replicas) |
| Go on now that a node is lost | [When a node is lost](#when-a-node-is-lost) |

## Your first database

You need a node on the [private network](network.md) and Docktrine's
[load balancer](routes.md) on the gateway: that is how apps reach it. Without
them a database runs, but no app can be linked.

```sh
docktrine db create shop-db --node tor-1 --memory 1GB
```

This checks the node's memory and disk, and takes about 10 seconds once the
image is there. Then name it in the app's `docktrine.yaml` and deploy:

```yaml
environments:
  prod:
    databases:
      - name: shop-db
```

```sh
docktrine deploy prod
```

The app gets a database and a user of its own, and the connection string as
`DATABASE_URL`. [Its other fields](manifest.md#managed-databases) name the
secret or the database. For an app without a manifest, link it by hand with
`docktrine db link shop-db shop/prod` and deploy it again.

Two things to do before it matters:

1. **[Set up S3](#a-second-copy-in-s3).** Snapshots are taken from the first
   day, but on the database's own node. If that is lost, so are they.
2. **[Set up an alert channel](alerts.md#channels),** so that someone hears of a
   snapshot that failed or a disk that fills up.

A **[replica](#read-replicas)** on another node is for going on within minutes
when a node is lost. It's no snapshot: what is deleted is deleted there too.

## Linked apps

- **The name stays the same,** `shop-db.internal:5432`, wherever the database
  runs. Only linked apps get through each node's firewall, and people with
  `databases.connect` from [their devices](network.md#your-devices). Nothing is
  open to the internet.
- **Several apps can share one,** each with its own database and user, which
  can't read each other's. They do share its memory and its connections, and a
  restore in place takes all of them back: one database per app is the default.
- **Change the password** with `docktrine db rotate shop-db shop/prod`, or on its
  page. It deploys the app again, and both passwords work until that is done.
- **Unlink** with `docktrine db unlink shop-db shop/prod`. The data stays unless
  you add `--delete-data`.
- **Look inside** with `docktrine db console shop-db`, which is `psql`, or the
  **Console** in the browser. With a tool of your own, make a
  [user](#users-and-settings) and run `docktrine connect shop-db`.

## Users and settings

On the database's page, or with [`docktrine db`](cli.md):

- **Users** for people and for tools that aren't apps here. Each is for one
  database: it reads every table, also those made later, or changes rows too,
  never tables. Its password is shown once and not kept. It connects from a
  device on the [private network](network.md#your-devices), or through
  `docktrine connect shop-db`, by someone with `databases.connect`.
- **Extensions** that come with PostgreSQL and can't read files, run programs
  or connect elsewhere. PostGIS and pgvector aren't in its image.
- **Settings** follow from the memory you give it. Those you change are read by
  PostgreSQL first; ones that need a restart are tried on an empty server, and
  the old ones come back if it doesn't start. Those that its snapshots, its
  replicas or its safety depend on can't be changed. More memory or CPUs
  restarts it too.

## Import

An app that has PostgreSQL in its own stack, or a database somewhere else, can
move into a managed one. **Import** on the *Data and users* tab, or:

```sh
docktrine db import shop-db --list              # what runs in your apps
docktrine db import shop-db notes/production    # from an app
docktrine db import shop-db --from-url          # asks for postgres://user:password@host/name
```

It makes a copy, and only reads the source. First it checks that the version
isn't newer than this one (PostgreSQL 10 or later), that the source's
extensions are here, that the user you gave may read every table, and that
there is room. Then it copies, and counts the rows of every table on both
sides. If anything fails or differs, the copy is removed and the source is as
it was.

- **What is written while it's copied doesn't come along.** The copy is of one
  moment, and Docktrine says which. For a move without loss, stop the app
  first, import, then switch it over. An import tells you if it saw changes.
- **What comes along:** tables, indexes, sequences, views, functions, triggers,
  policies and large objects, all owned by the new database's owner.
  Users with their passwords and rights, publications and subscriptions don't. Nor do
  settings made with `ALTER DATABASE`, which the checks name.
- **[Upgrade](#newer-versions) this database first** if it isn't on its newest
  minor version. PostgreSQL 16.16 and 18.7 write something in every table that
  the ones before them refuse, so a copy from there fails with
  `unrecognized parameter`.
- **An address** has to be reachable from the database's node. Its connection
  string is kept encrypted until the import is done, and then deleted.

**Switching the app over** is up to you, and the database's drawer shows the
steps with their commands (also `docktrine db import shop-db --guide notes`):

1. Stop what writes to the old one, if you haven't.
2. Link the app to the copy: `docktrine db link shop-db notes/production
   --database notes`.
3. Have it connect with `${DATABASE_URL}` instead of its own server.
4. Deploy, and look whether all is there.
5. Leave the old database where it is for a while.

**Going back** is the same the other way: have the app connect as before,
deploy it, and unlink it. The old database has what it had when you switched;
what was written since is only in the copy.

## Snapshots

Every managed database is copied once a day while it runs, and its log all
the time, so that it can be restored to any moment and not only to when a
snapshot was taken. Nothing needs to be turned on.

- **When:** every day at 03:00 UTC, kept for 7 days; a full one each week,
  and in between only what changed. Change both on the database's
  **Snapshots** tab or with `docktrine db snapshots shop-db --at 02:30
  --keep-days 14`. A full one stays until the next full one is old enough
  too, so up to a week more is kept.
- **Take one yourself** before something risky: **Take a snapshot**, or
  `docktrine db snapshot shop-db --note "before the migration"`.
- **Where:** on the node, in `/var/lib/docktrine/databases`. Those are lost
  with it, so [keep a second copy in S3](#a-second-copy-in-s3).
- **When the disk is nearly full** (a tenth of it free, or 10 GB of a large
  one) snapshots pause so that the database keeps running, with an
  [alert](alerts.md). They go on by themselves once there is room. What was
  written meanwhile can't be restored, and the tab shows that hole.
- Destroying a database keeps them, unless its data is deleted too. Those in
  S3 stay either way.

## A second copy in S3

**Set up S3** on the Snapshots tab, or `docktrine db s3 set shop-db
--endpoint https://s3.example.com --bucket backups`, keeps snapshots and the
log in any S3-compatible storage too. If the node is lost, so are at most
the last minutes of changes.

- **What it needs:** an address with HTTPS, a bucket that exists, and an
  access key that may list, read, write and delete in it. A certificate of
  your own can be given. The connection is tested, by writing and reading
  something encrypted, before anything is saved.
- **Save the encryption key.** Everything is encrypted before it leaves the
  node. Docktrine makes the key, shows it once, and asks for it before it
  sends anything. If the server is lost and nobody has the key, nobody can
  read the snapshots. Keep it where your passwords are.
- **When:** the first one at once, then daily at 03:00 UTC, kept for 30
  days, apart from the node's own schedule. A snapshot you take yourself is
  taken on the node and then in S3.
- **When the storage is down,** the log waits on the node and is sent once
  it's back. There is an [alert](alerts.md) after 15 minutes. If the log
  would fill the disk, or holds up the node's own copy, S3 is paused so that
  the database keeps running. It goes on by itself with a new snapshot, and
  the tab shows what S3 misses.
- **Removing S3** or destroying the database leaves the bucket as it is. To
  use the same folder for that database again, give its encryption key.

The bucket's keys are stored encrypted on the server and never shown again.
The database reads them from a file on its node, so whoever has
`databases.console` can too: give each database a key for its own bucket.

## Restore

A migration dropped a table at 09:30? Go back to 09:29:59. **Restore** on the
Snapshots tab, or `docktrine db restore`, takes any moment the tab shows, to
the second, or one of the snapshots. The newest moment is one or two minutes
ago: that is how far the log is behind.

- **Into a new database** (the default): the first one and its apps don't
  notice. Look at the copy, or take a table out of it. It has the users and
  passwords of that moment, and no app is linked to it. With S3 it can be on
  another node, also when the first one's node is lost.

  ```sh
  docktrine db restore shop-db --to "2026-12-24 09:29:59" --into shop-db-restored
  ```
- **In place:** the database itself goes back, and its apps with it. It's
  restored and checked beside the one that runs, so the node needs room for
  both. Then a snapshot is taken of how it is now, and the restored one takes
  its place: apps can't connect for a few seconds. If anything fails before
  that, nothing has changed.

  ```sh
  docktrine db restore shop-db --to "2026-12-24 09:29:59" --in-place
  ```

**After a restore in place, look whether everything is there.** The data from
before stays on the node until you say so: **Keep the restored data** (or
`docktrine db restore shop-db --keep`) deletes it, **Go back** (`--undo`)
returns to it. Going back leaves out what was written since the restore, so a
snapshot is taken of that first.

- **Passwords stay those of now** after a restore in place, and apps keep
  their secrets. Whoever was removed since that moment stays out, users added
  since are gone, and what each may do is as it was then. If the database was
  stopped, only linked apps keep theirs.
- An app that was linked after that moment gets an empty database.
- Settings, memory and the version aren't changed by a restore. A new database
  never gets an older minor version than the first one has.
- The minutes right after a restore in place, until its first snapshot is
  taken, can't be restored to: the tab shows that hole.

## Read replicas

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/database-replicas-dark.png">
  <img src="assets/screenshots/database-replicas-light.png" alt="The Replicas tab: the primary and a replica on another node, how far behind it is, and Promote">
</picture>

A replica is a copy on another node that has every change within moments. Apps
can read from it. Add one on the database's **Replicas** tab, or with
`docktrine db replica add shop-db --node par-1`: the data is copied while the
database runs. Up to 4, each on its own node, all on the [WireGuard
network](network.md).

- **Reading from them:** `shop-db-ro.internal` leads to the replicas that are
  less than a minute behind, and to the primary when there are none. Set
  `replicas_secret`, or `docktrine db link shop-db shop/prod --replicas-secret
  DATABASE_RO_URL`, and the app gets a second connection string for it, from
  its next deploy. It can only read, wherever it leads.
- **What is read there can be a moment old.** Someone who just saved something
  may not see it yet: read that from `DATABASE_URL`.
- **A replica isn't a [snapshot](#snapshots).** A table that is dropped is gone
  there too, a moment later.
- **One that stops or falls behind** never holds up the primary. Within 3
  minutes, or once it's 5 minutes behind, there is an
  [alert](alerts.md) (`database-replica`). The primary keeps its log for it, up
  to a tenth of its disk and less when that is filling up. After that the
  replica catches up from [S3](#a-second-copy-in-s3) by itself, or without S3
  has to be built again: **Build again**, or `docktrine db replica rebuild`.
- After a restore in place the replicas are copied again by themselves. Until
  then reads go to the primary.
- If the primary's node is lost, a replica doesn't take over by itself:
  [promote](#promoting-a-replica) it.

## Promoting a replica

**Promote** on the Replicas tab, or `docktrine db replica promote shop-db
par-1`, makes a replica the primary. The name `shop-db.internal` moves with
it, so apps change nothing. It first shows its checks and what happens
(`--dry-run` only does that).

- **While the primary is there, nothing is lost.** It stops, the replica is
  checked to have everything it wrote, takes its place, and the old primary
  comes back as a replica. Apps can't connect for a few seconds. If anything
  goes wrong before the replica has taken over, the primary starts again.
- **When the primary doesn't answer** nobody knows whether it stopped, so it's
  refused unless you force it. It shows how far behind the replica was when
  that was last known: that, and what was written since, can be lost. Forcing
  needs `databases.destroy` and the database's name typed (`--force`; an API
  key's owner approves it).
- **After forcing it,** apps get to the new primary at once, and the old one is
  cut off at the gateway. If its node was only cut off, apps *on that same
  node* can still write to the old primary, and those changes are lost. It's
  stopped within seconds of the node answering again, and doesn't start after
  a reboot. Until then there is a critical [alert](alerts.md)
  (`database-fence`).
- **Apps that were connected** when the primary was lost wait on a connection
  that is dead, and get an error a while after the promotion: within about as
  long as the outage was, and 2 minutes at most. New connections work at once.
  Give the app's database client a timeout and let it connect again.
- **Then its node gets a new replica.** The old primary's data stays there for
  7 days, in the volume that the promotion left, in case a change that didn't
  make it matters. **Delete its data** frees the room earlier.
- **Snapshots** on the old node can't be restored any more, so a new one is
  taken right away. Those in [S3](#a-second-copy-in-s3) go on, and can still be
  restored to moments from before.
- A primary with replicas isn't started by Docker after a crash or a reboot,
  but by Docktrine, within a minute: only it knows whether another one took
  over meanwhile. So while Docktrine is down it stays down.

## When a node is lost

**It has a replica elsewhere.** Is the node only restarting? Wait: the database
starts again by itself, and nothing is lost. If it won't be back soon,
[promote the replica](#promoting-a-replica):

```sh
docktrine db replica promote shop-db par-1 --force --dry-run   # what would be lost
docktrine db replica promote shop-db par-1 --force
```

**It has no replica, but S3.** [Restore](#restore) into a new database on another
node and move each app over to it:

```sh
docktrine db restore shop-db --to "2026-12-24 09:29" --into shop-db-2 --node par-1 --from s3
docktrine db unlink shop-db shop/prod
docktrine db link shop-db-2 shop/prod --database shop
docktrine deploy prod
```

The unlink ends with an error, as the lost node can't be asked to turn off the
app's user. The rest of it is done, and running it again once the node is back
finishes it. Name the new database in the app's `docktrine.yaml` too.

**The server with Docktrine is lost too.** Install it again
[from its backup](operations.md#upgrading-and-rolling-back). Without one, the
snapshots in S3 can be [restored by hand](#restore-from-s3-by-hand) with the
encryption key you saved.

**It has neither.** Then it's as the node is: its data is in the volume
`docktrine-db.shop-db.1` and its snapshots in `/var/lib/docktrine/databases`.

## Monitoring

A database's **Monitoring** tab, or `docktrine db monitor shop-db`, shows its
size, its connections, how far its replicas were behind and its slowest
queries, over 1, 7 or 30 days. It's measured every minute while it runs.

- **Disk full in** goes by how much everything on that disk grew over the last
  week, not only the database. It's known after a day.
- **The slowest queries** are those that took the most time together, so a
  quick one that runs all the time can be among them. Those of the primary, by
  PostgreSQL's own count (`pg_stat_statements`, which Docktrine turns on in the
  database `postgres`). Values are left out, and what is typed in the console
  isn't counted.
- **Alerts** go to your [channels](alerts.md): when it doesn't answer for 3
  minutes, when its disk is full within 14 days, when a replica is over 5
  minutes behind and when 80% of its connections are taken. Change the last
  three on the tab, or with `docktrine db alerts shop-db --disk-days 30`.

## Newer versions

PostgreSQL fixes bugs and security holes in minor versions, about every three
months. When one is out, the database's **Settings** say so, as do the list
and `docktrine db status`. **Upgrade**, or `docktrine db upgrade shop-db`,
goes there on the same data:

1. The new version is tried on an empty server with this database's settings,
   and a snapshot is taken. The database runs meanwhile.
2. It stops, and starts with the new version. Apps can't connect for about 10
   seconds.
3. If it doesn't answer within 2 minutes, or doesn't open every database, the
   version from before comes back by itself, on the same data.

Without a snapshot there is no upgrade, so the database has to run and its
node needs room for one. Read what changed first: now and then a version asks
for a step afterwards, such as rebuilding an index. Nothing is upgraded by
itself.

**Another major version**, such as from 18 to 19, is refused: PostgreSQL
changes how its files are laid out between those, so the new one doesn't
start on the old data. Create a new database with it and copy the data there.

Docktrine finds new versions in Docker Hub, every
[`DOCKTRINE_UPDATE_INTERVAL`](server.md), and knows those it comes with.

## When something doesn't work

| What you see | What it is |
| --- | --- |
| The app can't find `shop-db.internal` | It isn't linked, or was linked after its last deploy: deploy it again. `docktrine db status shop-db` lists the links, and which are pending |
| `getting the tools for snapshots` | The node can't pull `docktrine-dbtools`. It needs the internet, or a mirror in [`DOCKTRINE_DBTOOLS_IMAGE`](server.md). The database runs meanwhile, without snapshots |
| `its name has no address` for S3 | The node can't resolve the storage's name. It has to be in DNS: a line in the node's `/etc/hosts` doesn't reach containers |
| `unrecognized parameter` in an import | The source is on a newer minor version: [upgrade](#newer-versions), then import again |
| Snapshots are paused | The disk is nearly full. They go on by themselves once there is room |
| A create or a restore failed | It says why and removes what it had made. Fix that and do it again: the name is free |

## What it doesn't do

- **Take over by itself** when a node is lost: a person decides, since only
  they know whether it's coming back.
- **Major upgrades.** Create a new database and [import](#import) the old one.
- **Other engines,** and extensions that don't come with PostgreSQL.

## Restore from S3 by hand

This works without Docktrine, on any machine with Docker, from the text you
saved with the encryption key and the bucket's keys. For PostgreSQL 18, put
this in `pgbackrest.conf`:

```ini
[global]
repo1-type=s3
repo1-s3-endpoint=<Address, without https://>
repo1-s3-region=<Region>
repo1-s3-bucket=<Bucket>
repo1-s3-uri-style=path
repo1-s3-key=<the bucket's access key>
repo1-s3-key-secret=<the bucket's secret key>
repo1-path=/<Folder>
repo1-cipher-type=aes-256-cbc
repo1-cipher-pass=<Encryption key>
repo1-storage-ca-file=/opt/docktrine/ca-certificates.crt
lock-path=/tmp
spool-path=/tmp
log-level-file=off

[<Stanza>]
pg1-path=/var/lib/postgresql/18/docker
```

On Amazon S3, use `repo1-s3-uri-style=host`. A port in the address goes in
`repo1-storage-port`. With a certificate of your own,
mount it and name it in `repo1-storage-ca-file`. The file has every key in
it: delete it afterwards.

```bash
docker run --rm -v restore-tools:/opt/docktrine ghcr.io/zeptile/docktrine-dbtools
docker run --rm -v restore-tools:/opt/docktrine:ro -v "$PWD/pgbackrest.conf:/etc/pgbackrest.conf:ro" \
  -v restore-data:/var/lib/postgresql postgres:18-trixie \
  sh -c 'install -d -o postgres -m 700 "$PGDATA" && exec gosu postgres \
    /opt/docktrine/pgbackrest --config=/etc/pgbackrest.conf --stanza=<Stanza> restore'
docker run -d --name restored -v restore-tools:/opt/docktrine:ro \
  -v "$PWD/pgbackrest.conf:/etc/pgbackrest.conf:ro" -v restore-data:/var/lib/postgresql \
  postgres:18-trixie -c hot_standby=off
docker exec -it -u postgres restored psql
```

It reads the rest of the log from S3 before it answers, up to the last change
that was sent. For PostgreSQL 17 and older, use that version's image,
`pg1-path=/var/lib/postgresql/data`, and mount `restore-data` there.
