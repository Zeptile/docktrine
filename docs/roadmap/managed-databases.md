# Milestone 5: Managed databases

**Status:** built · **Depends on:** [load balancer](load-balancer.md),
[private services](private-network.md) · **Using it:**
[managed databases](../databases.md) · **Steps:**
[progress](managed-databases-progress.md)

A managed database is to databases what an app is to containers: it runs in
containers on your nodes, and Docktrine adds the tooling around it. Replicas
across nodes, snapshots and restores, stable names, users, settings and
monitoring. Think AWS RDS, on your own hardware. PostgreSQL is the only
engine in this milestone.

## Why

- Today a database is a service in an app's Compose stack, or a separate
  app. Backups stop the whole environment, there are no replicas, and
  upgrading the engine is manual and risky.
- Many apps bring a database of their own. One that is backed up and
  replicated properly is safer, and sharing it uses less memory.
- Database work is where mistakes cost the most. It deserves guard rails:
  previews of changes, snapshots before risky steps, and restores you can
  test.

## Not in this milestone

Automatic failover, other engines, major upgrades, a query editor,
databases on hosts Docktrine doesn't manage, more than one primary.

## Decisions in short

| Question | Decision |
| --- | --- |
| Patroni, Stolon, or our own orchestration? | Our own, over Docker. PostgreSQL does replication and recovery; Docktrine starts, stops, promotes and moves names. |
| Snapshot tool | **pgBackRest**, as one static file mounted into the unmodified official image. See [the trial](#the-trial-pgbackrest-and-wal-g). |
| How do names resolve? | Like private services: an address of its own, host entries in containers, DNS for devices, through the load balancer. |
| Can a catalog app use a managed database? | Yes, if it takes a connection string: the preset says which service to leave out. Docktrine never rewrites someone's Compose file by guessing. Apps with an installer of their own, like Sentry, keep theirs. Presets aren't part of this milestone. |
| How are settings checked? | By PostgreSQL itself, then by starting an empty cluster with them, then with a way back. See [settings](#settings). |
| Nodes needed for automatic failover | Three votes: two nodes with the data and a witness, which the gateway can be. Out of scope. |

## The resource

A **database** (the server, `shop-db`) has one or more **instances** (a
container and its volume on a node), one of them the primary. Inside it are
PostgreSQL databases and roles. Apps are **linked** to it.

Names are unique across the installation: lowercase letters, digits and
dashes, up to 40 characters, not ending in `-ro`, which is the replicas'
name.

### Tables

In `internal/database/managed_databases.go`. All are new; the only changes
to existing ones are the two marked below.

| Table | Holds |
| --- | --- |
| `managed_databases` | `name`, `engine`, `version` (major), `image` (tag and digest), `memory_mb`, `cpus`, `settings` (JSON, only what differs from the preset), `state`, `message`, `epoch` (the highest [timeline](#restore) ever used), `stanza`, `created_by`, times |
| `managed_database_instances` | `database_id`, `number` (never reused), `server`, `role` (primary, replica, restoring, retired, fenced: a primary that another one took the place of, or removed: a replica whose node was away, until what it has there is deleted; an index allows one primary), `state`, `volume`, `node_port`, `bridge`, `image`, `lag_bytes`, `lag_seconds`, `lag_at`, `streamed_at`, `held_bytes`, `reads`, `fence` (of a fenced one: pending, stopped, or kept: only its data is left), `restored_to`, `retired_at` |
| `managed_database_endpoints` | `database_id`, `kind` (primary or replicas), `address`, `port`, `gateway_port`. Same address pool and gateway ports (20000 to 24999) as private services |
| `managed_database_links` | `database_id`, `app`, `environment`, `dbname`, `active` (a or b, see [passwords](#passwords)), `secret_key`, `state` (pending, approved, linking, linked, unlinking, unlinked), `retiring` (the old password still works), `drop_data`, `revoked`, who and when. The role is named as the database. By name, as `app_links`: a revocation outlives the consumer |
| `managed_database_credentials` | (Not made yet: a link's password is only in its secret, a person's is shown once, users are kept in PostgreSQL, and a replica's is only in its own config volume and made new with each copy.) `database_id`, `role`, `kind` (app, person, replication), `value` encrypted with the secrets' box |
| `managed_database_targets` | `database_id`, `kind` (node or s3), `keep_days`, `daily_at` (UTC), `state` (setup, ok, failing, behind, filling, paused), `paused_at`, `archived_to`, `settings` (S3's address, bucket and so on), `credentials` (its keys and the encryption key, encrypted with the secrets' box), `confirmed_at` (the key was given back) |
| `managed_database_snapshots` | `target_id`, `label`, `type`, `reason`, `note`, `created_by`, size, WAL and times, `status` (running, ok, failed, cancelled). A copy of what `pgbackrest info` says plus who and why; the repository is the truth |
| `managed_database_alerts` | `database_id`, `disk_days`, `lag_minutes`, `connections_percent`: only where someone changed them |
| `managed_database_queries`, `managed_database_query_hours` | A query's ID, database and text without values; its calls and milliseconds in each hour. The query with the empty ID is all of them together |
| `managed_database_gaps` | `target_id`, `from`, `to`: times that can't be restored to |
| `managed_database_operations` | One row per create, restart, restore, upgrade, promotion and so on: `kind`, `phase`, `params`, `status`, `log`, who, times. `secret`: the connection string of an import, encrypted with the secrets' box, until it's done |
| `lb_routes` (changed) | gains `managed_database_id`, nullable, and the source `database` |
| `secrets` (changed) | gains `managed_by`, nullable: a link's secret can't be changed or deleted by hand |

`setPrivatePorts` and `networkAddresses` must count the endpoints' ports and
addresses as taken, and the endpoints theirs.

### On the node

| What | Name |
| --- | --- |
| Container | `docktrine-db.<name>.<n>` |
| Data volume | `docktrine-db.<name>.<n>` |
| Config volume | `docktrine-db.<name>.<n>.conf`, at `/etc/docktrine`, read-only for PostgreSQL |
| Runtime volume | `docktrine-db.<name>.<n>.run`, at `/run/docktrine`: the tool's locks and queue |
| Network | `docktrine-db.<name>`, from the same /26 pool as environments |
| Tools volume | `docktrine-dbtools`, one per node, at `/opt/docktrine`, read-only |
| Snapshots | `/var/lib/docktrine/databases/<stanza>` on the node, at `/snapshots` |

App names can't contain a dot, so none of these can collide with an app's.
Labels: `docktrine.role=database`, `docktrine.database=<name>`,
`docktrine.database.instance=<n>`. App code already skips containers with a
role; step 2 checks volumes too: backups, purge, import and image pruning
must leave them alone.

**Every mount is there from the first create,** even those only snapshots
use. A mount can't be added later without replacing the container.

### Operations

A change runs as an operation, one at a time per database (snapshots may run
beside others, except a restore, upgrade or promotion). Each is a list of
phases that can be repeated safely, and the phase is saved before it starts.
After a restart of Docktrine an operation goes on from its phase; it is never
left half done and unreported.

- **Snapshots aren't operations:** they have their own rows, one running at a
  time per target and one per node, and aren't among the changes. Stopping,
  destroying, restarting or remaking the container cancels one, which isn't a
  failure. None is begun while new settings are applied.
  One that a restart of Docktrine cut short is taken up again.
- **A create that fails** removes everything it made, again every minute
  while the node doesn't answer, and leaves the database as `failed` with the
  reason. Its name can be used again at once.
- **What is inside isn't an operation:** databases, users, extensions and
  limits change in the request itself. They are a few statements each, and a
  new password can only be in the answer. Refused while an operation runs.
- **`restore`, `restore-undo`, `restore-confirm`:** see [restore](#restore). A
  restore into a new database is a `create` with `restore` in place of `init`.
  Snapshots go on while the data is restored, but none is begun after.
- **`import`:** `look`, `copy`, `compare`, see [import](#import). Snapshots go on
  meanwhile.
- **`configure`** changes settings, memory and CPUs: `try`, `apply`, `ready`, or
  only `apply` when nothing needs a restart. One that fails goes back to what
  it had, again every minute while the node doesn't answer. **`restart`** is a
  stop and a start.
- **`upgrade`:** see [minor upgrades](#minor-upgrades).
- **Whose is it?** Everything on the node carries the stanza as the label
  `docktrine.database.id`. Something with the right name and another ID, or
  none, is never used nor removed: a create refuses and says what is there.
- **Destroying keeps the volumes** unless told to delete the data. The
  database stays in the list as `destroyed` and keeps its name; starting it
  makes the container again on the same data, and destroying it once more
  with its data frees the name.
- **Starting, stopping or destroying that fails** leaves the state that is
  found on the node.
- Its container can't be started, stopped or restarted as a plain container.

## The driver

Orchestration is in `internal/managed` (operations, links, schedules,
fencing), PostgreSQL in `internal/managed/postgres`. The driver knows the
engine and nothing about Docktrine's tables, nodes or load balancer. It
isn't generalized further until there is a second engine.

```go
// Node is what a driver may do on a node: Docker, wrapped.
type Node interface {
	WriteFiles(ctx context.Context, volume string, files []File) error
	Exec(ctx context.Context, container string, cmd Cmd) (Output, error)
	Helper(ctx context.Context, h Helper) (Output, error) // a labelled one-off container
}

type Driver interface {
	Versions() []Version // majors offered, with their image and end of life
	// The container, mounts and config files of an instance. Pure
	Instance(db Spec, in Instance) (Container, []File, error)
	CheckSettings(ctx context.Context, n Node, db Spec, in Instance) ([]SettingChange, error)
	Health(ctx context.Context, n Node, in Instance) (Health, error) // role, timeline, position, lag

	EnsureRole(ctx context.Context, n Node, in Instance, r Role) error
	EnsureDatabase(ctx context.Context, n Node, in Instance, d Database) error

	AllowReplica(ctx context.Context, n Node, primary Instance, number int, password string) error
	CopyPrimary(ctx context.Context, n Node, db Spec, replica Instance, reserve int64) error
	Following(ctx context.Context, n Node, db Spec, primary Instance) (*Following, error) // its replicas
	PreparePromotion(ctx context.Context, n Node, db Spec, replica Instance, to Places, followers []int) error
	CancelPromotion(ctx context.Context, n Node, db Spec, replica Instance) error
	Ended(ctx context.Context, n Node, db Spec, stopped Instance) (at int64, clean bool, err error)
	Promote(ctx context.Context, n Node, replica Instance, epoch int) (*Promoted, error) // its timeline
	Demote(ctx context.Context, n Node, db Spec, stopped Instance) error // to a replica, on its data
	Readmit(ctx context.Context, n Node, primary Instance, number int, password string) error
	Settle(ctx context.Context, n Node, promoted Instance) error

	Snapshot(ctx context.Context, n Node, in Instance, t Target, kind string) (Snapshot, error)
	Snapshots(ctx context.Context, n Node, t Target) (Inventory, error) // with the WAL that is there
	Restore(ctx context.Context, n Node, db Spec, into Instance, from Source) (*Restored, error)
	Access(ctx context.Context, n Node, in Instance) ([]Login, error) // who signs in, with verifiers
	SetAccess(ctx context.Context, n Node, in Instance, all []Login) (missing []string, err error)
}
```

Passwords and keys travel in files and on standard input, never in a command
line or an environment variable. `Cmd` has a `Secret` field for them, which
its `String` leaves out.

The interface has only the methods that are used so far; each step adds its
own. Step 2 has `Versions`, `Container`, `Files`, `DiskMB`, `Prepare`, `Init`
and `Health`; step 4 adds `Console`, the engine's own client;
step 5 adds `CheckDatabase`, `Port`, `LoginRole`, `URL`, `EnsureDatabase`,
`EnableRole`, `DisableRoles`, `Connections` and `DropDatabase`; step 8 adds
what is inside (`Contents`, `Extensions`, `ChangeExtensions`, `CheckUser`,
`AddUser`, `SetPassword`, `SetLimit`, `RemoveUser`) and the settings (`Settings`,
`CheckSettings`, `TrySettings`, `Reload`); step 11 adds `Restore`, `Access` and
`SetAccess`; step 12 adds `ParseSource`, `SourceIn`, `ListSource`, `LookAtSource`,
`CopyDatabase`, `CountDatabase`, `EndImport` and `MarkImported`, and `Pipe` to
`Node`: one helper's output into another's input, also between nodes;
step 16 adds `Measure`, `QueryCounts` and `QueryTexts`;
step 13 adds what it knows of versions by their images (`Minor`,
`Newest`, `CheckMinor`, `ReleaseNotes`, `Repository`).

## PostgreSQL on a node

- **Images:** the official ones, pinned to a minor version, Debian release
  and digest (`postgres:18.7-trixie@sha256:…`), never `postgres:18`. That
  tag moves to a new Debian now and then, and a new C library can sort text
  differently, which silently breaks indexes. Versions offered: 15 to 19.
- **Data directory:** images up to 17 declare their volume at
  `/var/lib/postgresql/data`, 18 and later at `/var/lib/postgresql`. The
  data volume goes at exactly that path, or Docker adds an anonymous volume.
- **Config is outside the data directory:** `config_file` and `hba_file`
  point into `/etc/docktrine`, written by Docktrine for each instance.
  `pg_hba.conf` isn't replicated and a restore brings back the old one; in
  the trial a promoted replica refused its new replica for that reason.
- **Access:** the superuser only through the container's own socket, so no
  password for it is kept. Over the network: app roles, people's roles and
  the replication role, all with `scram-sha-256`. PostgreSQL sees the
  gateway's address, not the app's, so which app may connect is up to the
  firewall and the password.
- **From the start:** `archive_mode=on` with a command that runs a script in
  the config volume if there is something in it, and else does nothing,
  which throws the log away. So archiving is turned on, paused and resumed
  by writing that file, and nothing in PostgreSQL changes. An *empty*
  command would keep WAL forever. `archive_timeout` is a minute. Also
  `wal_log_hints=on`, which `pg_rewind` needs, and data checksums.
- **`initdb` is run by Docktrine,** not by the image's entrypoint: that one
  takes a directory where `initdb` was cut short for a finished cluster, and
  wants a password for the superuser.
- **An init is the first process** (Docker's own), never PostgreSQL. With
  `archive-async` pgBackRest leaves a process in the background, which the
  first process inherits. When archiving failed, PostgreSQL took that
  process's exit for a crash of its own and restarted, again and again, with
  every connection lost. Archiving isn't turned on in a container without it.
- **A second socket** in the runtime volume, for the helpers that take
  snapshots. It's on the command line, not in the config: another server
  started on the same volumes to try settings must not take it away. An import
  writes over it too, as a role with a password (`local all all scram-sha-256`,
  after the superuser's own line).
- **Privileges:** the container runs as `postgres` from the start, without
  capabilities.
- **Stopping:** the image's own signal (a fast shutdown) and two minutes.
- **Restart policy:** `unless-stopped`. With replicas, or an old primary
  that isn't gone yet, `no`: after a crash or a reboot the keeper starts it, once it has checked
  that it's still the primary (see [fencing](#fencing)). The price is that it
  stays down while Docktrine is. `on-failure` isn't enough: Docker 29 started
  such a container again after a clean reboot and after a power cut.
- **Preflight:** memory (the preset against what is free), disk (data, WAL
  and room for a snapshot), the version, the name, and things on the node
  that have it already. The network being off is only a warning until apps
  can be linked.

### Settings

Presets by memory: 512 MB, 1, 2, 4, 8 GB and up (a quarter for
`shared_buffers`, connections and `work_mem` to match). The user's changes go
in a file of their own, included last. Docktrine's own settings (paths,
archiving, replication, listening) are refused.

Checked in this order:

1. `pg_settings` says whether there is such a setting, whether it's one that
   may be changed (by its category: a new one in a new version is closed
   until someone looks at it) and whether it needs a restart. Then PostgreSQL
   reads the value: `postgres -c name=value -C name` in the running container
   knows units, ranges and spellings, and ends before it touches the data. Not
   `pg_file_settings`: in the trial it accepted `work_mem = 'lots'` without an
   error.
2. For those that need a restart: an empty cluster in a helper with the same
   memory limit has to start with them.
3. Applied, with a health check. If it doesn't come up in time, the previous
   file goes back and it starts again. `shared_buffers = 900GB` passes 1
   and really does stop PostgreSQL from starting, so 3 isn't optional.

## Names and links

`shop-db.internal` is the primary and `shop-db-ro.internal` the replicas. One
label, where private services have two (`prod.shop.internal`), so they can't
collide. Port 5432 on both.

- Each endpoint is a route of source `database` on the load balancer.
  `shop-db` has **one** backend, the primary, and only a promotion or a
  restore changes it: a health check must never move writes.
- `shop-db-ro` has the replicas that are streaming and less than 60 seconds
  behind, and the primary as a backup backend, so it works with none.
- `serviceAccess` in `internal/wgnet/hub` adds the links here to the ones
  from `links.Resolve`. Firewall, cut connections and host entries then work
  as they do for private services, including going straight to the container
  when both are on one node.
- Replicas reach the primary by `shop-db.internal` too, as built-in
  consumers. Nodes can't reach each other in any other way, and after a
  promotion the other replicas follow by themselves.

### Linking an app

```yaml
environments:
  prod:
    databases:
      - name: shop-db
        secret: DATABASE_URL       # the default
        replicas_secret: DATABASE_RO_URL   # optional
        database: shop             # the default: the app's name
```

Or `docktrine db link shop-db shop/prod`, the API, MCP or the UI. Linking
creates the PostgreSQL database and role, opens the firewall for that
environment and sets the secret, which applies on the next deploy, as
secrets do.

Both sides must agree, as with `uses:`. A link from `docktrine.yaml` is made
at once if whoever deploys may manage the database. Otherwise it is
*pending*: the deploy goes on with a warning and has no secret, unless the
app lists the secret as required, and then it fails. Someone who may manage
the database approves it. Previews need `shop/preview` to be approved, and
each gets a database of its own, dropped with the preview.

Unlinking closes the firewall, cuts connections, disables the role and
removes the secret. The data stays until it is dropped by name. Deploys don't
link again what someone unlinked. Removing the lines from `docktrine.yaml`
doesn't unlink: a lost line must not cost an app its database. Destroying a
normal environment closes its link and keeps the data; a preview's is dropped.

- A link, an unlink and a rotation are operations with phases, like a create,
  and go on after a restart. One that fails doesn't change the database's
  own state.
- The connection string says `sslmode=disable`: WireGuard encrypts between
  nodes, and the containers have no certificate.
- The container is published on the node's private address, on a port from
  40000 to 40999; one that turns out to be taken gives way to the next. A
  database made before the network was on gets its container made again, on
  the same data, at its first link: a few seconds away, once.
- A name held by a linked app, or a role Docktrine didn't make, is refused. The link forgets that name, so another can be given.
  The data of an unlinked app goes to another app only if it names it.
- `PUBLIC` has no rights on `postgres`, `template1` or an app's database, so
  people's roles need theirs granted.

### People's users

A user is for one database and may `read` or `write`. It gets its rights on the
tables there are, and by default privileges on those that the owner makes
later. Not `pg_read_all_data`: that also reads the other roles' password hashes.

PostgreSQL is where users are kept, in a comment on the role (its database,
rights and when it got its password), so the list is right after a restore too.
Roles without one were made in the console, and are only shown. Removing a user
gives what it owns to the database's owner. Linking an app to a database that
was added by hand, by its name, makes it the app's.

### Passwords

Each link has an owner role that can't sign in (`shop`) and two that can
(`shop_a`, `shop_b`), which act as the owner, so tables belong to `shop`
whoever makes them. Rotating gives the idle one a new password, changes the
secret, deploys the app, and disables the other once nothing uses it, or
after 2 minutes, cutting what is left. If the deploy fails both work, and
rotating again finishes with the same new password. No
moment has only a wrong password. Tried: `shop_b` could change a table that
`shop_a` had made, and another app's role couldn't connect.

## Permissions

A new scope, `db:<name>`. A grant on a node covers the databases with an
instance there. `access.Resource` gains `Database`.

| Permission | Allows | In |
| --- | --- | --- |
| `databases.view` | Status, settings, links, snapshots, logs | viewer, deployer, admin |
| `databases.manage` | Create, start, stop, settings, users, links, snapshots and targets, restore into a new database, replicas, planned promotion, upgrade | deployer, admin |
| `databases.connect` | Reach it from one's own devices. Signing in takes a user too | deployer, admin |
| `databases.console` | `psql` as the superuser: every app's data, and the container itself | deployer, admin |
| `databases.destroy` | Destroy, delete data or snapshots, restore in place, forced promotion | deployer, admin |

Importing from an app also needs `containers.shell` there, as it reads all its
data, and is confirmed or approved as a shell is. Linking also needs `apps.deploy` and `secrets.write` on the environment,
since it sets a secret there. Restoring into a new database needs `manage` on
both: it is a copy of the data. An API key asks for approval for `console`
and `destroy`, as for a deploy with host access. Every change is an audit
event, with names and never values.

The console is `psql` in the container, over a WebSocket, and needs only
`databases.console`. MCP has no tool for it, as it has none for shells. A
grant on an app or environment never gives a `databases.` permission.

## Snapshots

pgBackRest runs in two places: PostgreSQL's `archive_command` runs it inside
the database's container, and snapshots and restores run in a helper with the
instance's own image, volumes and user. The helper has its own memory limit,
and killing it doesn't hurt the database.

- **Repositories:** 1 is the node, 2 is S3, always encrypted (AES-256). Only
  archiving knows both; snapshots and everything else use a config with one
  place in it, since `stanza-create` takes no `--repo` and a snapshot on the
  node must not need S3. Each place has snapshots of its own: one on demand
  is taken on the node, then in S3, with a row for each. The
  stanza is a random ID, not the name, so a new `shop-db` can't run into an
  old one's snapshots. `stanza-create` comes before `archive_command` is
  switched on; until then every push fails.
- **Schedule:** a full one each week, an incremental each day, and on demand.
  Retention in days, 7 on the node and 30 on S3 by default. WAL is sent at
  least every 60 seconds, so that is the most a lost node costs with S3 set
  up. pgBackRest deletes a full one only once a newer full one is old enough,
  so up to a week more than asked is kept.
- **A failed one** is tried again every hour. Alerts: `database-snapshot`
  (failed, more than 2 hours late, or damaged pages found) and
  `database-archive` (see below).
- **The key** for S3 is made by Docktrine, shown once with a prompt to save
  it, and asked for again before the target counts as set up. Without it and
  without Docktrine, the snapshots are lost. A folder that has this
  database's snapshots needs their key, and a key in use can't be changed.
- **The bucket is never emptied by Docktrine,** not when S3 is removed nor
  when the database is destroyed with its data.
- **S3 must speak HTTPS;** pgBackRest has no plain HTTP. A private
  certificate can be given. The connection test says so in those words. It
  writes and reads a stanza of its own, and removes it.

### When storage is down

What the trial showed, and what follows from it:

- Without `archive-async`, one unreachable repository blocks the other: the
  node's copy stopped too. It is **always on**, with 2.60.2 or later, which
  fixed pushing to the healthy repository.
- **`archive-push-queue-max` is never set.** Over the limit pgBackRest drops
  WAL for *both* repositories and tells PostgreSQL that it was archived.
  `pg_stat_archiver` looks fine, `verify` says ok, and a restore to the
  latest state stops at the gap without an error and opens for writes with
  old data.
- Instead Docktrine watches the queue (`.ready` files) and the disk. It
  alerts when WAL is over 15 minutes behind, and again when the disk would
  be full within a day. "Full" is a tenth of the disk free, or 10 GB of a
  large one. Then it **pauses the S3 target**: its lines
  leave the config, the next push sees that, and the queue drains to the
  node. Tried: 10 waiting segments were gone in 3 seconds, with no gap on
  the node.
- **Storage that hangs** holds up the node's copy too, also with
  `archive-async` (tried in step 10): a push waits for both. So S3 has 10
  seconds to answer while archiving and 30 for a snapshot, and is paused as
  well once it has held up the node's own copy for 15 minutes. With storage
  that refuses, the node gets its log about every 30 seconds.
- When storage is back, the target resumes with a snapshot at once, and the
  time between is a recorded gap. An incremental one will do: it compares
  the files, not the WAL, and a disk that was just full has little room. If
  the node's own copy is what doesn't fit, archiving is paused as a whole,
  with a critical alert: a database that runs without new snapshots is
  better than one that is down. It goes on by itself with half as much room
  again, and enough for the next snapshot.

Docktrine lists the WAL in each repository itself after every snapshot and
looks for holes: the tool doesn't report gaps.

## Restore

**The range offered** is worked out per target from the snapshots, the WAL
that is there and the gaps. A time outside it is refused, with the nearest
ones that work.

**One helper does it all,** beside whatever runs: `pgbackrest restore` of a
snapshot that Docktrine chose, then a PostgreSQL that only listens on a
socket in the helper replays the log, `pg_amcheck` looks at every table and
index, and it's stopped cleanly. It archives nothing: the pieces it writes
wait for the server that is started on the data. If the disk gets as full as
the reserve allows, the helper is ended.

- **It stopped at the right moment.** PostgreSQL refuses to open when the log
  ends before the time asked for, which is also so when nothing was written
  since. Then it's replayed to the end, and the last commit compared with the
  time asked for, and the end with the newest piece in the archive: a later
  one means there is a hole, and the restore fails.
- **Storage that doesn't answer** looks like the end of the log to PostgreSQL.
  So `restore_command` tries again, and then ends the restore, unless the
  answer is that there is no such piece.
- **A snapshot, rather than a time,** stops as soon as the data is
  consistent, which is how it was when the snapshot ended.

**Into a new database** (the default): a create whose first data is the
restored one, with a stanza of its own: it never archives into the
original's. Its users and passwords are those of that moment, and no app is
linked. On another node it needs S3. One that fails leaves nothing. Damaged
data is said, but doesn't fail it: it may be all there is.

**In place** a new instance, with the next number and volumes of its own, is
restored on the same node while the old one runs:

1. Restore and check it. Damaged data ends it here.
2. A snapshot of now, with the old one still running. After the restore and
   not before it, as a new snapshot can make the oldest expire, which may be
   the one restored from. Without one it goes on: the old data stays anyway.
3. Start the restored one, not published yet.
4. Give everyone the password they have now, copied as verifiers from the old
   one: whoever was removed since stays out. When that is stopped, linked
   apps get theirs from their secrets, and people have those of that moment.
   A linked app whose database wasn't there yet gets an empty one.
5. Stop the old one, swap the roles in one transaction, and publish the
   restored one: the only time that apps can't connect.

Up to the swap a failure removes what was made, and nothing has changed. After
it, it's never undone by itself. The old instance is `retired`: its container
is gone and its volumes stay **until someone confirms**, however long that
takes; Docktrine never deletes them by itself. **Going back** is the same from
2 on, and the restored data goes once there is a snapshot of it. One restore
at a time can be open. Replicas are built again.

**Timelines.** Each restore opens on a new one. `recovery_target_timeline` is
always `current`, the snapshot's own, so what can be restored is worked out
for each timeline: when it changes, a snapshot is taken at once, and the time
until it ends is a gap. `epoch` is the highest timeline that was ever used,
also by one that was given up: the archive may not have its history file (S3
paused), and PostgreSQL would use the number again and write over that log.
`restore_command` answers that those up to `epoch` are taken.

## Replication

- **Adding one:** a slot, `pg_basebackup` through `shop-db.internal`, then
  streaming. With S3 set up, `restore_command` reads WAL from there when it
  has fallen too far behind to stream. A copy that fails leaves nothing. 4
  replicas at most, one on a node, on the same kind of processor.
- **Each replica signs in as a role of its own**, `docktrine_replica_<n>` with
  the slot `docktrine_<n>`. Removing one, or building it again, ends its
  password: a node that comes back later can't follow with an old one.
- **A watch looks every 30 seconds** at both sides and puts right what
  differs: the container, its config and image, the slot, which replicas the
  second name leads to. So a node that was away is brought up to date, and a
  replica that was removed meanwhile is deleted there.
- **A replica ends the connections of users who may no longer sign in.** Roles
  are replicated, but nobody there cuts who is connected already.
- **A setting can't be lower than the primary's** (`max_connections` and four
  more), or the replica stops. A higher value goes to the replicas first; a
  lower one waits there until they have replayed the primary's change.
- After a restore in place the gateway refuses the old server's port, as long
  as its data is kept. The load balancer has no limit on dialing, and who
  connected at that moment waited 2 minutes for a port where nothing listens.
- After a restore in place the replicas have other data than the primary:
  they're stopped and copied again by themselves, one at a time.
- Streaming is asynchronous: commits don't wait for the other node. What a
  lost primary can cost is the lag, which is always shown.
- **`max_slot_wal_keep_size`** is set, so a lost replica can't fill the
  primary's disk: a tenth of the disk or half of what is free beyond the
  reserve, the smaller, 1 GB at least, and adjusted as the disk fills. Past it
  the slot is invalid (tried: `lost`, `wal_removed`): the replica catches up
  from S3, or is built again when someone says so. When the disk is into its
  reserve, a slot that holds over 64 MB is given up at once. The alert comes
  before that, at half.
- **The limit only works at a checkpoint,** and a node that froze stopped
  those: the primary's sender hung on writing to a dead connection, and the
  checkpoint waited for it for minutes while the log grew. The replicas'
  connections have `tcp_user_timeout` (60 seconds) for that, asked for in their
  own `primary_conninfo`: for every connection it would cut slow apps, and
  `wal_sender_timeout` doesn't help a sender that hangs in a write.
- Lag is measured every 30 seconds in bytes and seconds, and the last one is
  kept: after losing the primary it's all there is to show. The seconds are
  since the primary had written what the replica has replayed, so they grow
  also when nothing comes any more.

## Promotion

**Planned.** Nothing is lost, and it can be undone up to phase 4:

1. Check: the replica streams, is less than 16 MB behind, has room, same
   version. Refused while a restore in place isn't confirmed.
2. Give the new node its own repository: `stanza-create --no-online`. Left
   for later, the new primary can't archive (seen in the trial). It has slots
   for the other replicas from here on, so that they can follow it.
3. Fence: stop the old primary cleanly, and see that it exited with 0.
4. Compare: the end the old one wrote (`pg_controldata`, latest checkpoint)
   must be received by the replica. If not, start the old one again and stop.
5. `pg_promote`, and wait until it's out of recovery. Timelines that a
   restore or an undone promotion used are skipped: S3 may have their log.
6. In one transaction: primary, `epoch`, the route's backend. Then push the
   config and cut old connections.
7. The old one comes back as a replica, on the data it has. Full snapshot on
   the new node. If it can't follow, it gets a new replica as after a forced
   one.

Snapshots on the old node can't be restored any more, S3 goes on. The new
primary writes a checkpoint before the first snapshot: pgBackRest refuses one
whose last checkpoint is still on the old timeline.

After a restart of Docktrine, whether to go back or on is asked of the
replica (`pg_is_in_recovery`), not of the saved phase. If the replica can't be
asked, the old primary goes on, and the replica is copied again: it may have
taken over.

**After losing the primary.** Phase 3 can't be confirmed, so it refuses.
Forcing it needs `databases.destroy` and the name typed. It shows the last
known lag, in time and bytes, and what follows. In the trial, promoting a
replica that hadn't been streaming lost a whole table: a replica that wasn't
streaming at the last sample gets a warning of its own. While the primary
answers, force is refused: the planned one loses nothing.

### Fencing

*Fenced* means the container is stopped, seen to be stopped, and won't start
by itself. After a forced promotion:

- **The name is safe at once.** Everyone who goes through the gateway gets
  the new primary only. Its route has one backend, and the gateway is
  Docktrine's own. Caddy keeps open connections when a backend changes, so
  the gateway's firewall also closes the old one's port, on those too.
- **A reboot is safe:** with the restart policy `no` it stays stopped, and
  the keeper finds `fence=pending`.
- **What's left:** the old node cut off but running, with a linked app *on
  the same node*, which goes straight to the container. Nothing outside can
  stop that while it's cut off. The warning says so and names those apps.
- **When the node is back,** a loop of its own tries every 5 seconds (the
  keeper's 30 are too slow) and stops the container before any other work on
  that node. A critical alert is open until it's done. The few seconds until
  then are the remaining window, for those same-node apps only: 3.4 seconds in
  the test, short enough to leave the shortcut as it is.

Rejected: a lease the primary has to renew, or sending everything through the
gateway. Both turn a Docktrine or gateway outage into a database outage, or
make every query of a same-node app cross the internet, for an event that is
rare and that a person decides on.

**Building the old one again.** After a planned promotion it just follows.
After a forced one it may have writes nobody else has: a new instance is
seeded, and the old volume is kept for 7 days so they can be looked at. With
no room for both, the row says so, and whoever may destroy the database can
delete the old data earlier and add a replica again. That loses the same as
`pg_rewind` would, with one way to build a replica instead of two.

## Import

A PostgreSQL database that runs in an app's stack, or at an address, is copied
into a new one in a managed server. The source is only read. The app isn't
switched over: its own compose file says where it connects.

- **`pg_dump | pg_restore`,** both of the version here, which reads older ones
  (10 and later). What comes before and after the data travels first, so that
  indexes are made once the data is in.
- **One moment.** A session holds a snapshot of the source open. The three
  parts of the dump and the count of its rows all use it, so the comparison
  is exact also while the source is written to. That it was is then said.
- **Where it runs:** in a helper on the database's node. A source in an app is
  reached through its container's own network, on `127.0.0.1`: nothing is
  published or joined. If the app is on another node, there is a helper there
  too, and the stream goes through Docktrine. An address is reached from the
  database's own network.
- **Never as the superuser.** Functions of the source run while its indexes
  and checks are restored. A role of the import's own does that, with the new
  owner's rights only, and is dropped after. The superuser only makes the
  extensions, before.
- **Failing** at any point, also by a full disk, drops the new database. From
  `copy` on, whatever has the name is the import's own. One that a restart
  of Docktrine cut short copies again from the start.
- **Afterwards** the database has a comment with the operation it came from,
  and from that the steps to switch over and to go back are told, for as long
  as it's there.
- **No estimate of the time.** The mock-up below has one, but it depends on two disks
  and a network that nobody measured. The log says each minute how far it is.
- **The connection string is kept,** unlike the mock-up says: encrypted, until the
  import ends, so that one that was cut short can go on.
- MCP copies only from apps: an address comes with a password.

## Upgrades, monitoring

Details are for their steps. What this design fixes:

- **Minor upgrade:** [below](#minor-upgrades).
- **Monitoring:** [below](#monitoring). `pg_stat_statements` is preloaded from
  the start, since adding it needs a restart.

### Minor upgrades

**Noticing.** Docktrine comes with one minor version of each major, which new
databases get. Every `DOCKTRINE_UPDATE_INTERVAL`, and when someone plans an
upgrade, it also lists the tags on Docker Hub, so that a security fix doesn't
wait for a release of Docktrine. What it finds is kept with its digest, and
that is what an upgrade goes to: images stay pinned. Only the newest is
offered. A version that is only out on another Debian release is shown with
the reason why it can't be taken, until indexes can be rebuilt.

**The operation** is `image`, `try`, `snapshot`, `switch`, `ready`, `check`:

1. Get the image, start an empty cluster on it with the database's settings
   and memory, and take a snapshot, all while the old one runs. A failure up
   to here changes nothing.
2. Stop it cleanly and make the container again on the same volumes with the
   new image. After a stop that wasn't clean it goes back: the version that
   wrote the log replays it.
3. It has 2 minutes to answer, as the version it should be, and to open every
   database. Else the container is made with the old image again, on the same
   data: minor versions share its layout both ways. If the node is away, that
   waits, as for settings.

**The snapshot isn't optional,** as it is for a restore: the new version
writes to the only copy of the data. So a stopped database, or one whose
snapshots are paused, can't be upgraded. The one on the node is enough.

The database's `image` changes only when all of it worked. A restore into a
new database gets the newer of the first one's image and Docktrine's own.
Replicas are upgraded first, one after the other, then the primary: a newer
standby can follow an older primary. If one doesn't start with it, the primary
keeps what it has and the replica goes back too. One whose node is away is
upgraded when it's back.

### Monitoring

A watch of its own asks every running primary each minute, through the
container's socket, for its size, connections and the room on its disk. Every
5 minutes that is kept for 30 days as `metric_samples`, with the dashboard's:
the most connections and the most lag since the last time, not those of the
moment.

- **Days until the disk is full** go by everything on the disk, since other
  apps fill it too: a line through the last week, after a day at least.
- **Queries:** `pg_stat_statements` counts from its last reset, so what is kept
  is the difference between two looks, by the hour. The extension is made in
  the database `postgres`, where no app gets. PostgreSQL leaves values out of
  most texts, not of all; Docktrine removes the rest before it stores one.
- **Alerts** are `database-down`, `database-disk` and `database-connections`;
  `database-replica` goes by the database's own limit. The limits are in
  `managed_database_alerts`. An open alert stays open while nothing newer is
  known, and resolves some way under its limit, so that it doesn't flap.

## Screens

Every screen of the milestone was first a prototype with made-up data, made
with the product's own parts. The pictures here are of that prototype; it was
removed when the last screen was built. A step that has to do it differently
changes this section, which says why things are where they are.

### Where everything is

**Databases** is under Data in the navigation, before Registry, for whoever
holds `databases.view` anywhere. Every tab and drawer has an address, so Back
works and an alert can link to the place that solves it.

| Address | What | Built in step |
| --- | --- | --- |
| `#/databases` | Four numbers and a table, what's wrong first | 7 |
| `#/databases/new` | One form, with its checks | 7 |
| `#/databases/<name>` | **Overview:** address, state, last snapshot, size; linked apps; changes with their logs | 7 (links from 5) |
| `…/data` | **Data and users:** PostgreSQL databases with their extensions, users, import | 8, import 12 |
| `…/snapshots` | **Snapshots:** what it can be restored to, where that's kept, each snapshot | 9, S3 10, restore 11 |
| `…/replicas` | **Replicas:** where it runs, how far each is behind, promotion, the two names | 14, 15 |
| `…/monitoring` | **Monitoring:** size, connections, lag, slow queries, when to alert | 16 |
| `…/settings` | **Settings:** version and upgrade, memory and CPUs, PostgreSQL's settings, restart, stop, destroy | 7 (stop, destroy), 8, upgrade 13 |
| `…/logs`, `…/console` | As an environment's Logs and Shell, with a node to choose for the logs | 7 |
| `#/dashboard` | A card with a line for each database that has a problem | 16 |

A tab appears with the step that fills it: no empty tabs, no "coming soon".
In the list, "with a second copy" counts those with a replica that has all of
the data, or with something in S3.

![The list of databases, those with a problem first](../assets/designs/databases/list.webp)

![A database's overview: facts, linked apps, changes](../assets/designs/databases/overview.webp)

### Rules

- **What's wrong is over the tabs,** so it's seen from each of them: what
  happened, what it means for the apps, and a button that goes to where it's
  solved. Not repeated as a toast or a second banner in the tab. The red ones
  are first. All of those show, and up to three together with the yellow ones;
  the rest is behind "Show 4 more problems", so that the tabs stay in reach.
- **A running change is there too** (`Progress`), but not a snapshot, which
  holds up nothing: its button says that one is being taken. In `Progress`:
  its steps, the one it's at, the time, its log. Meanwhile the header's
  buttons are off, as there is one operation at a time.
- **The list says what's wrong in the state itself** ("old primary not
  stopped"), never a red "running".
- **Changing something opens a drawer,** with the page still behind it. Only
  creating a database has a page. A plain yes or no (stop, unlink, remove a
  replica) is the confirm dialog.
- **A drawer for something risky** has, in this order: what can be lost, the
  checks, what happens step by step with how long apps can't connect, and a
  button that says what it does ("Promote mtl-1 by force", not "OK"). It's
  red if data goes. The name is typed only for what can't be undone: deleting
  data, and a promotion by force.
- **The safe choice is the one selected:** restore into a new database, keep
  the data when destroying.
- **Often used is in the header** (take a snapshot, link an app). Rare or
  harmful is at the end of Settings.
- **Without a running server there are no tabs:** while it's created, when
  that failed, and once destroyed, there is the reason, what one can do, and
  the changes.
- **What a state means is in one place,** `web/src/lib/databases.ts`: the API
  answers with facts, and this turns them into the word in the list, the
  problems with their buttons, and an operation's phases into steps. A new
  problem, operation or phase is added there, with its test.
- **Not allowed means not shown.** A viewer has every tab but Console, and no
  buttons.

![A database with two problems, over its tabs](../assets/designs/databases/problems.webp)

![An upgrade that is running, step 4 of 5](../assets/designs/databases/upgrading.webp)

### Creating

One plate. Only the name has no default. Snapshots, S3, links and replicas
aren't asked, since they can be added at any time; the checks say what it
starts with. After "Create" its page shows the progress.

![No databases yet](../assets/designs/databases/empty.webp)

![The form, with a check that fails](../assets/designs/databases/create.webp)

![While it is created](../assets/designs/databases/creating.webp)

![A new database with nothing linked yet](../assets/designs/databases/new.webp)

![Linking an app](../assets/designs/databases/link.webp)

### Data and users

A user opens a drawer as a linked app does, with its limit, a new password and
its removal: three buttons on each row were too many, and linked apps' users
have a limit too.

![PostgreSQL databases and users](../assets/designs/databases/data.webp)

![Importing from an app](../assets/designs/databases/import.webp)

### Snapshots and restore

The bars show what can be restored to, one for each place: filled where any
moment works, empty where nothing does, a tick for each snapshot. The restore
drawer has the same bars with the chosen moment on them, and refuses one that
nothing has, naming the nearest that work. With S3, a new database can be on
another node, which is asked beside its name. After a restore in place the
question whether everything is there stays over the tabs until it's answered.

![Snapshots, with a gap in S3 and one that failed](../assets/designs/databases/snapshots.webp)

![Restoring, into a new database](../assets/designs/databases/restore.webp)

![Restored in place, waiting to be confirmed](../assets/designs/databases/restored.webp)

### Replicas and promotion

A replica is added in a drawer that checks the node first. Its row says how
it is and how far behind, and **Build again** is there for one that can't
catch up. The logs of each are in the Logs tab.

One drawer for both promotions: with the primary there it's planned, without
it it's by force. Nobody has to choose which, or can force one by mistake.

![Where it runs, and its names](../assets/designs/databases/replicas.webp)

![A planned promotion](../assets/designs/databases/promote.webp)

![Promoting by force after losing the primary](../assets/designs/databases/promote-force.webp)

![The old primary isn't confirmed stopped](../assets/designs/databases/fencing.webp)

### Monitoring and settings

![Monitoring](../assets/designs/databases/monitoring.webp)

![Settings, with an upgrade to take](../assets/designs/databases/settings.webp)

![Changing PostgreSQL settings](../assets/designs/databases/settings-edit.webp)

![Destroying, with its data kept](../assets/designs/databases/destroy.webp)

### Phones and dark

Tables become cards, a running change shows only the step it's at, and a
drawer takes the whole width.

![On a phone: the list, problems, snapshots, monitoring](../assets/designs/databases/phone.webp)

![On a phone: creating, restoring, promoting, an upgrade](../assets/designs/databases/phone-drawers.webp)

![The overview in dark](../assets/designs/databases/overview-dark.webp)

### New shared parts

Those of step 7 are in `web/src/lib/components/ui` and in [ui.md](../ui.md).
The others came with the step that first needed them. Step 17 added
`Summary`, `Range` and the `actions` of `Drawer` for what the pages repeated:

| Part | For | First in step |
| --- | --- | --- |
| `Facts`, `Fact` | The plate at the top of a detail page; a route's summary is the same | 7 |
| `State` | A lamp with a word and a second line | 7 |
| `Checks` | Checks before a change, and what goes or stays; Launch's preflight has the same list | 7 |
| `Progress` | A running change over the tabs | 7 |
| `Choice` | One of a few that need a sentence each | 7 |
| `TypeName` | Type the name to go on | 7 |
| `Steps` | What a change will do, in order | 11 |
| `RestoreRange` | What can be restored to. Only for databases, so in their folder | 9 |

`Tabs` has to scroll the open tab into view: eight don't fit on a phone.

## The trial: pgBackRest and WAL-G

December 2026, on one arm64 machine with Docker 29: PostgreSQL 18.7 from the
official image, a 606 MB database under constant writes (400 transactions a
second), and a local S3 server (Versity Gateway).

| | pgBackRest 2.60.2 | WAL-G 3.0.11 |
| --- | --- | --- |
| Maintained | Yes: releases about monthly, sponsored. Mostly one developer | Yes: 4 releases in 2026, several developers |
| In the official image | Our static build, 8.7 MB: Debian and Alpine | Its release binary, 52 MB: Debian only |
| Snapshot under writes | 2.6 s to disk, 3.2 s to S3 | 3.2 s to S3 |
| Encrypted on S3 | Yes | Yes |
| Restore to just before a dropped table, from S3 only | Identical rows, clean indexes | Identical rows, clean indexes |
| Replica from S3, then streaming | Works | Works |
| Node and S3 at once | Built in | One place per run; two setups |
| S3 down, then back | Caught up in 3 s | Caught up in 3 s |
| Wrong key | Fails at once, unclear message | Still retrying after a minute |
| Snapshot helper killed | Next run resumes it | Not tried |
| Check of what is stored | `verify`, but it misses WAL gaps | Not tried |
| S3 over plain HTTP | No | Yes |

**pgBackRest,** because keeping a copy on the node and one on S3 is what this
milestone is about, and it does both from one command, with retention for
each. It also resumes, checks what it stored, and works in any official
image. WAL-G would work and is the way out if pgBackRest's reliance on one
developer becomes a problem: the driver hides which one is used, though
existing snapshots need the tool that made them.

**No PostgreSQL image of our own.** `archive_command` runs inside the
database's container, so the tool has to be there. A static file on a
read-only mount does that and leaves the official image alone; an own image
would have to be released for every PostgreSQL release. The file comes in a
small image of ours, `docktrine-dbtools`, next to `docktrine-lb` and
`docktrine-wg`, and is copied to the node's tools volume (replaced by rename,
so running processes keep the old one). It builds in seconds on Alpine:

```dockerfile
RUN apk add build-base meson pkgconf py3-yaml openssl-dev openssl-libs-static \
    libpq-dev libxml2-dev libxml2-static zlib-dev zlib-static bzip2-dev \
    bzip2-static lz4-dev lz4-static zstd-dev zstd-static yaml-dev yaml-static \
    xz-dev xz-static
RUN meson setup /build -Dprefer_static=true -Dlibssh2=disabled \
    -Dc_link_args="-static -lpgcommon_shlib -lpgport_shlib" && \
    ninja -C /build src/pgbackrest
```

Config that worked, besides the paths and S3 lines: `archive-async=y`,
`repoN-bundle=y`, `repoN-block=y`, `compress-type=zst`, `start-fast=y`,
`log-level-file=off`, `pg1-user=postgres`, and `lock-path` and `spool-path`
in the runtime volume. A restored instance needs that volume writable too:
without it `archive-get` fails and PostgreSQL only says that it can't find a
checkpoint.

**Not tried:** amd64, a second real node, databases over 1 GB, and a real
S3 provider. Storage that hangs was tried [later](#when-storage-is-down).
