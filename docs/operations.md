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
  takes one any time.
- **Keeping**: the last 5 (or your number). The newest is never deleted
  automatically.
- **Restoring**: **Restore** on the Backups tab replaces the volumes and
  redeploys what ran at the time, so code matches data (or keeps what runs now).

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

## Quarantine

For an app that may have been taken over. It stops the app from doing more
harm, and keeps what can tell what happened:

```sh
docktrine quarantine shop production --reason "odd outgoing traffic"
docktrine quarantine show shop production     # what was done, and what to rotate
docktrine quarantine lift shop production     # asks how
```

- **Its routes stop, and its containers are paused and leave every network**,
  on every node. Their memory and files stay as they were. A deploy that is
  running is cut short.
- **Nothing brings it back** until it's lifted: deploys, restarts, scaling,
  shells, backups and restores are refused, lost replicas aren't replaced, and
  expired previews stay. Destroying it needs `--quarantined`, since that
  destroys what you kept.
- **A node that can't be reached** is said, and finished when it's back:
  Docktrine tries again every 30 seconds, also after it restarted itself.
- **What the app could read** is listed by name: its secrets, linked databases,
  private services, and how its containers reach their node. Those are the
  things to rotate. Setting secrets and
  [`db rotate`](databases.md) work during the quarantine.

It needs `containers.control` on every node the app runs on, and both ends are
in the [audit log](access.md#audit-log). Docktrine never does it by itself.

Lifting it [asks that it's you](access.md#confirming-that-its-you), and is done
in one of two ways:

- **`--deploy`**, the safe one: what the app ran is deployed again from its
  image, with its secrets as they are now. The containers in quarantine are
  removed without running again. The quarantine ends when the deploy succeeds.
  Volumes stay, as the app left them.
- **`--resume`**: the same containers go on from where they were paused, with
  whatever got into them.

Worth knowing:

- If a node or its Docker restarts, the paused containers end: their memory is
  gone, their files stay. When Docker shuts down in an orderly way it lets them
  run for the seconds they get to stop, without a network.
- A container on the host's network can't leave it. It's paused, so it doesn't
  answer.
- Copy what you want to keep before a clean deploy: `docker cp` and
  `docker export` on the node read a paused container's files.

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
