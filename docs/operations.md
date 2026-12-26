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

In the web UI it's at the end of the environment's page. How far it is on each
node is then above the tabs, and the **Security** tab lists what the app could
read, and which secrets were changed since.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/quarantine-dark.png">
  <img src="assets/screenshots/quarantine-light.png" alt="An app in quarantine: how far it is on each node, one of them out of reach, and the Security tab with what the app could read and what of that was changed since">
</picture>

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

## Checking a node's security

What would help a container that was taken over to reach its node, or the
other way in, Docktrine itself:

```sh
docktrine nodes checks eu-1
docktrine nodes checks --gateway     # the machine Docktrine runs on
```

The **Security** page of the web UI puts the checks of every node together with
[what runs there](#checking-what-runs-on-a-node) and the apps' profiles: what to
act on now, what to improve, and what isn't known. A node there has its checks,
[its minimum](manifest.md#a-nodes-minimum) and
[its own ports](network.md#the-nodes-own-ports).

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/security-dark.png">
  <img src="assets/screenshots/security-light.png" alt="The Security page: how many things to act on, to improve and not known, and a line for each with a button that goes to where it's solved">
</picture>

Each check says what it found and what to do. **Unknown** means that it
couldn't be told, not that it's fine. **Failed** is serious: it also raises the
`node-security` [alert](alerts.md#security-and-upkeep), since Docktrine checks
every hour.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/security-node-dark.png">
  <img src="assets/screenshots/security-node-light.png" alt="A node under Security: three checks to improve, each with what to do or a button that solves it, and its minimum profile, own ports and isolation">
</picture>

| Check | Not fine when |
| --- | --- |
| Docker, runc | The version lacks a fix for a known way out of a container (failed). The list of versions comes with Docktrine and says its date; after half a year it's too old to call a version fine. A distribution's own packages can have a fix without a new number, so an old one is unknown |
| Docker's API | It's open to the network without a client certificate (failed, and critical) |
| seccomp | Containers have no filter (failed), or one that isn't Docker's (unknown) |
| AppArmor or SELinux | A container is held by neither, or it's only logged. Read inside a container: Docker can say it's on while it isn't |
| Kernel | It was built over 180 days ago. Whether the distribution has a newer one isn't looked up |
| Reboot | A newer kernel is installed than the one that runs, or the distribution asks for a restart |
| Ingress | It has [Docker's own socket](cli.md#commands), or the filter in between isn't running |
| The node's own ports | They're [open to containers](network.md#the-nodes-own-ports) |
| Minimum profile | There's [none](manifest.md#a-nodes-minimum), or something runs below it |

The machine Docktrine runs on controls every node, so it has more:

| Check | Not fine when |
| --- | --- |
| Docktrine's port | It's published on every address, or a public one, past the proxy (failed) |
| SSH | It takes passwords, for everyone or in a `Match` block. Read from `/etc/ssh/sshd_config` and `sshd_config.d` |
| Beside Docktrine | Apps or other containers run there. With one server there's nowhere else, so it's a warning |
| Secrets key | It's in `data/`, so a copy of that opens every secret. Set [`DOCKTRINE_SECRET_KEY`](server.md) instead |
| Its own containers | They run without [the limits](../deploy/README.md) they have in new installs |

A check starts two short-lived containers on the node. One reads the names of
the installed kernels, `/run/reboot-required`, and SSH's settings, not its keys.
It needs `servers.manage` on the node, or everywhere for the gateway.

## Checking what runs on a node

Docktrine compares each running container with what it deployed. In the web UI
they're at the end of the node's page under **Security**; or from the CLI:

```sh
docktrine nodes containers eu-1
docktrine nodes accept eu-1 portainer --reason "We manage the node with it"
```

| Listed as | What it is |
| --- | --- |
| looser | It has more than its deployment gave it: a capability, a path of the node, new privileges, no limit on processes, or it isn't in gVisor as asked. Raises the `container-looser` [alert](alerts.md#security-and-upkeep), since Docktrine checks every 15 minutes |
| foreign | Docktrine didn't start it, and it reaches the node: it's privileged, or has the Docker socket, or the node's paths, devices, network or processes. No alert |
| unknown | A stack deployed before Docktrine recorded what it gives. Its next deploy records it |

Everything else is as it was deployed, or doesn't reach the node.

- **Looser:** Docktrine never changes a container's settings after it made it,
  so someone else did. If that was you, deploy the app again. If nobody did,
  consider [quarantine](#quarantine) and find out before you deploy: whoever did it
  had the node's Docker.
- **Foreign:** accept the ones you know. That holds for the container's name,
  its image in any version, and the ways to the node it has now; with a new one
  it's listed as before. `--revoke` withdraws it. A container that an app took
  over as it ran is here too, until the app's next deploy.
- What an app was given on purpose, with [host access](access.md), isn't
  looser. What it can reach is only listed when something else is wrong.
- Docktrine's own containers are listed when they reach the node in a way
  that's not theirs, or a short-lived one is there for over a day.
- It goes by labels and by what Docker says of each container. Whoever controls
  the node's Docker can make both look right, so an empty list isn't proof.

It needs `servers.manage` on the node.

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
