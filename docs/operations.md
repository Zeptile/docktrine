# Operations

## How deploys work

- **Apps and environments.** An app is one repository, with environments
  such as `dev` and `prod`, each on one node. Every deploy is recorded, so
  any earlier one can be redeployed.
- **Nodes.** Docktrine reaches each node's Docker over SSH
  (`ssh://user@host`), or `unix://`. No agent, no exposed
  Docker port: `tcp://` has no password, so it is refused for anything but
  this machine, and a node whose Docker answers on the network gets a warning.
- **One ingress per node.** A Traefik container on each node routes by
  hostname to app containers, so a new app never needs a new port. It reads
  which containers there are through `docktrine-socket`, a small filter that
  answers the few requests it needs and refuses the rest, instead of Docker's
  own socket. An ingress from before the filter keeps working, and the node
  says an update is due until you
  [install it again](../deploy/README.md#upgrades-and-backups).
- **The load balancer.** Docktrine's own load balancer (Caddy) on the
  gateway takes ports 80 and 443, gets certificates from Let's Encrypt, and
  sends each hostname to its node's ingress. Routes come from each
  environment's `hostnames:`, and go away on destroy. DNS must point at the
  gateway; a wildcard like `*.dev.example.com` covers every app. See
  [Routes](routes.md). Installs still on Nginx Proxy Manager get a proxy
  host per hostname instead, until they [migrate](migrating.md).
- **The private network.** With [WireGuard](network.md) on, nodes dial out
  to the gateway, so they can sit behind NAT and need no open port.
- **Zero-downtime deploys.** The new container starts next to the old one,
  which stops only once the new one is healthy and routed. If not, the new
  one is removed and the old one keeps serving. [Compose apps](manifest.md#compose-apps)
  briefly stop each changed service instead.

Docktrine's containers carry `docktrine.app` and `docktrine.env` labels.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/environment-dark.png">
  <img src="assets/screenshots/environment-light.png" alt="An environment's deployment history beside the log of its latest deploy">
</picture>

## Backups

Rolling back can't undo a database migration, so Docktrine backs up an
environment before its setup command runs:

- **What**: every named volume of the environment, and a Git stack's
  directory on the node. Host directories and volumes it didn't create are
  listed as not backed up.
- **How**: a helper container writes one gzipped tarball per volume to
  `/var/lib/docktrine/backups/<app>-<env>/<time>/` on the node, readable by
  root only. Containers are stopped meanwhile so databases are copied whole.
  If there's no room, the deploy fails before changing anything.
- **When**: before setup commands (default), before every deploy that
  changes the version, or never; set under **Configure**. **Back up now**
  takes one any time. Also [every day](#every-day), if you want.
- **Where**: on the app's own node, which is lost together with the app. Send
  them [elsewhere too](#keeping-backups-elsewhere).
- **Keeping**: the last 5 (or your number), in each place. The newest is never
  deleted automatically.
- **Restoring**: **Restore** on the Backups tab replaces the volumes and
  redeploys what ran at the time, so code matches data (or keeps what runs now).
- **On another node**: for when the app's own node is gone, or to move it. The
  CLI, the API and the MCP tool `restore_backup` take a node. See
  [below](#restoring-on-another-node).

Destroying an environment keeps its backups unless you choose otherwise, so
even a purged environment can be restored. Expired previews take theirs
with them. Volumes taken over [from an import](import-portainer.md#safety)
are never purged.

In `docktrine.yaml`:

```yaml
environments:
  prod:
    backup:
      before: upgrade          # setup (default), upgrade or never
      keep: 10
```

### Keeping backups elsewhere

A backup on the app's own node is no help when that node is lost. A
**destination** is another place for them: a bucket at any S3-compatible
provider, or the disk of another node.

```sh
docktrine storage destinations add offsite \
  --address https://s3.example.com --bucket backups --access-key AKIA...
docktrine storage send --to own-node --to offsite=10,30d
```

- **Adding one** asks for the secret key, and writes, reads and deletes a small
  object. If that doesn't work, nothing is saved. Docktrine tries it again every
  day, and every 10 minutes while it fails.
- **`storage send`** sets where every app's new backups go: to each `--to`.
  `own-node` is each app's own node. `=10,30d` keeps the last 10 there, and all
  from the last 30 days.
- **One app can differ**: `docktrine backups places prod --to offsite`, and
  `--follow` to do as the others again.
- **A node's disk**: `docktrine storage destinations add on-n2 --node n2`. Two
  nodes can keep each other's backups. It's in `/var/lib/docktrine/storage`, or
  in a directory of yours with `--path`.
- **They are encrypted** before they leave the node. The key is only in Docktrine's
  own `data/` directory: **keep a copy of `data/` somewhere else too.** Without it,
  nobody can read the backups in a destination, and you neither.
- **Nodes never get the keys of the bucket.** They send straight to it with links
  that work for one part of one file, for an hour.
- **Removing one** leaves what is stored there, but Docktrine can't restore it any
  more, also when you add the same folder again. It's refused while backups go
  there.

To see how every app is doing, with a warning for each that would be lost with its
node:

```sh
docktrine storage backups     # every app
docktrine backups prod        # one app, and each of its backups
```

- **Newest** is the newest backup that can be restored now. **Off its node** is the
  newest that still can when the node is lost. What is in a destination that
  doesn't answer isn't counted.
- A stack from Git is only listed once it has a backup, as Docktrine doesn't know
  its volumes before that. Previews aren't listed.
- If one place fails, the others still get the backup. An [alert](alerts.md) says
  which. That copy isn't tried again: the next backup is.

You need `storage.manage` for destinations and where everyone's backups go, and
also `servers.manage` on a node for its disk. For one app, `backups.manage` on it.

### Every day

```sh
docktrine backups places prod --daily 03:00    # in your time; off to stop
```

- **The app stops while it's backed up,** as for every backup.
- If Docktrine or the node is down at that time, it's taken within 2 hours. After
  that it waits for the next day, rather than stop your app in the morning, and an
  alert says that it's late.
- A backup that was taken since then for another reason counts.
- On each node one is taken after the other.
- The time is kept in UTC, so it moves by an hour with daylight saving time.

### Restoring on another node

```sh
docktrine backups restore prod 12 --node n2
```

- **Where the data comes from**: a copy of the backup in another place. If there
  is none, it comes from the old node, as long as that still answers. `--from
  offsite` takes only that one.
- **It moves the app.** Once the data is on the new node, the app stops on
  the old one and is deployed on the new one. With `--data-only` (in the API,
  without `redeploy`) only the data is put there.
- **What was written after the backup** isn't on the new node. The volumes on
  the old node stay as they are.
- **If the old node comes back,** it starts the app's old containers again, on the
  old data. Stop them: Docktrine can't while the node is away. If the node
  answered during the restore, they stay stopped.
- **Change `node:` in `docktrine.yaml`,** or the next deploy goes back.
- **Host directories** aren't in backups, so they aren't on the new node either.
  The answer names them.
- A volume with the same name that belongs to something else is never
  written over: the restore is refused.
- You need `backups.manage` on the new node, and to move the app
  `apps.deploy` on both.

## When an app may have been taken over

`docktrine quarantine <app> <env>` cuts it off and keeps what can tell what
happened: see [quarantine](containers.md#quarantine). [Container
security](containers.md) also has the checks of your nodes and of what runs there.

## Upgrading and rolling back

Back up `data/` before upgrading: it holds the database, the secret key and
SSH keys. Docktrine migrates its database forward and can't go back, so a
release refuses a database a newer one has opened. To roll back, restore
that backup and run the older image. `DOCKTRINE_ALLOW_DOWNGRADE=true` starts
anyway, at your own risk.

With the load balancer on, going back from a release that
[measures traffic](routes.md#health-and-traffic) or has
[backup backends](routes.md#backup-backends) to one that doesn't takes one
more step, while Docktrine is stopped: the older load balancer can't start
from the newer one's saved config.

```sh
docker exec docktrine-lb rm -f /data/config/caddy/autosave.json
```

The running load balancer keeps serving. The older one starts empty and gets
its routes from Docktrine within seconds. `install.sh` does this itself when
it rolls back or downgrades.

With `DOCKTRINE_ALLOW_DOWNGRADE=true` and no restored backup, a release without
backup backends sends them traffic like any other: take them out of their
routes first.

## Shells

The UI opens terminals in containers, from an environment's **Shell** tab
or the terminal icon under Containers. Bash if there is one, else sh. It
needs `containers.shell`, and `apps.deploy_host` too for a container that
reaches the node itself. There is no shell on the nodes themselves: use SSH.

Shells close after 30 minutes idle or 12 hours in all. Each shell is in the [audit log](access.md#audit-log) with who,
where and how long, but not what was typed. Behind a reverse proxy, allow
WebSocket upgrades and keep the `Host` header.
