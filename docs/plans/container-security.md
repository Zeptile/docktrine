# Container security

How Docktrine limits what an app's container can do to its node, for the day
the app inside it is taken over. The order to build it in is
[container-security-progress.md](container-security-progress.md).

What a deploy may *ask for* is already checked ([host
access](../access.md#host-access)), and isolation limits which apps reach
each other. This adds what a container gets when it asks for nothing, what
it reaches on the node itself, and a way to see and act on all of it.

## Profiles

Every environment has a security profile. In `docktrine.yaml`:

```yaml
environments:
  production:
    security: strict          # or default, or docker
```

or, to adjust one:

```yaml
    security:
      profile: strict
      user: "101"                    # when the image's user is root
      writable: [/var/cache/nginx, /run]   # a tmpfs each, with strict
      pids: 4096
      cap_add: [CHOWN]               # only for a container that runs as root
      sandbox: gvisor                # see Sandbox
```

| | `docker` | `default` | `strict` |
|---|---|---|---|
| New privileges (setuid binaries) | allowed | refused | refused |
| Capabilities | Docker's | Docker's without `NET_RAW` | none |
| Processes and threads | no limit | 2048 | 1024 |
| Root filesystem | writable | writable | read-only, `/tmp` a tmpfs |
| User | the image's | the image's | the image's; if that's root, `user:` must say which |

- `docker` is today's behaviour. It's what environments from before this have
  after an upgrade; new ones get `default`.
- `cap_add` takes only capabilities Docker gives by default. Giving one of
  those back isn't host access; any other still is, as today.
- `user:` is a name or number. `user: root` is allowed, but has to be
  written: it's for images that start as root and switch by themselves, which
  need `cap_add: [CHOWN, SETUID, SETGID]` with it. For any other user
  `cap_add` does nothing (Docker gives them no capabilities), so the two
  together are refused.
- Each `writable` path is a tmpfs with `mode=1777`. Without the mode, one over
  a directory of the image belongs to root with that directory's mode, and the
  app's user can't write to it. It's empty, so it hides what the image has
  there; `noexec`, as Docker makes it; and without a size of its own it can
  grow to half the node's memory, within the app's memory limit if it has one.
- Without `security:`, a deploy keeps the environment's profile and its
  adjustments: nothing gets looser because a line went missing, and a profile
  kept by `security try` outlives the next deploy. Going back is written out.
  A deploy that succeeds sets the environment's; a rollback or restore runs
  with its own and leaves the environment's as it was.
- An imported container keeps `docker`, as it ran before.
- The profile a deployment ran with is recorded with it, so a rollback, a
  replica started later and a restore run with the same one.
- In a stack it applies to every service. `services: {worker: docker}` under
  `security:` sets another for one of them, with adjustments of its own if it
  has any; a profile left out is the stack's. What the compose file sets that
  is stricter stays; what is looser counts as asking for a looser profile: it
  stays, and the deployment's log names it.
- In a stack it's applied to the file as compose resolved it, not written into
  the override: compose adds lists up, so an override can't undo a `cap_drop`,
  and it doesn't reach services that come from `include:`. The host access
  check reads the file as written, before that.
- Compose writes configs and secrets that aren't files into the container,
  and refuses when it's read-only, after it stopped the old one. `strict`
  refuses such a stack before anything changes.
- In a compose file, `cap_add` of what Docker gives anyway and
  `no-new-privileges` aren't host access either.

### Tried on real images

Docker 29.10 on arm64, in a throwaway node (step 1). "Works" is an answer
over HTTP or from the app's own client; the peak is of processes and threads.

All of them work under `default` as they are, except what needs `sudo` or
another setuid binary. Under `strict`:

| Image | `strict` needs | Peak |
|---|---|---|
| nginx-unprivileged, grafana, n8n, gitea `-rootless` | nothing | 11, 192, 12, 17 |
| node, caddy, traefik/whoami, tomcat (without an app in it) | `user: "1000"` | 7, 13, 6, 100 with 300 clients |
| uptime-kuma, redis, rabbitmq | `user:` 1000, 999, 100 | 9, 12, 117 |
| nginx | `user: "101"`, writable `/var/cache/nginx`, `/run` | 11 |
| httpd | `user: "82"`, writable `/usr/local/apache2/logs` | 434 with 300 clients |
| postgres (alpine) | `user: "70"`, writable `/run/postgresql` | 198 with 95 clients |
| mariadb | `user: "999"`, writable `/run/mysqld` (not `/run`) | 20 |
| wordpress (Apache, PHP) | `user: "33"`, writable `/run` | 151 with 300 clients |
| vaultwarden | `user: "1000"` and a volume that user owns, or `user: root` | 27 |
| code-server (has `sudo`) | writable `/home/coder`; `sudo` is refused | 23 |
| gitea, linuxserver/syncthing (s6) | not found: they stay on `default` | 21, 44 |

- **Processes:** Docker counts threads, and httpd came to 434 of the 512
  first proposed. Grafana has 190 doing nothing, and such numbers grow with
  the node's cores. So 1024.
- **`sudo`** under `default` says itself that "no new privileges" is on.
  Images that go from root to another user with `gosu`, `su-exec` or
  `setpriv` aren't affected.
- **`NET_RAW`:** `ping` works without it. A binary that has it as a file
  capability with the effective flag (`cap_net_raw+ep`) doesn't start at all:
  "operation not permitted". The same goes for any capability `strict` drops.
- **Ports below 1024** work for any user without capabilities, because Docker
  allows it in the container's own network. On the host's network the node's
  setting decides, which the trial node couldn't show.
- **Volumes:** a new volume takes its owner from the image's directory, or
  root if the image has none there. With `user:` set, the app can't write to
  one that root owns, nor to files it wrote as root before. **It may still
  look healthy:** vaultwarden answered its health check while it couldn't
  write to its database. Root without capabilities can't write to another
  user's files either.

### A node's minimum

A node can have a minimum profile. A deploy below it needs
`apps.deploy_host`, says what it asked for, and is confirmed and audited like
other host access. New nodes have `default` as their minimum, older ones
`docker`, so nothing changes until an admin raises it. Raising it restarts
nothing: it lists the environments below it, which keep running and are held
to it at their next deploy.

- What counts is what the containers end up with, not the profile's name:
  `cap_add` and `pids` beyond the minimum's, and what a compose file sets
  looser. `user` and `writable` don't count.
- A compose file is only certain once resolved, so the deploy judges it,
  before it changes anything on the node, and records what it found with the
  deployment. Deployments without that record are listed as not known.
- Lowering a minimum gives away what it held back, so it needs
  `apps.deploy_host` on the node besides `servers.manage`, and is confirmed.
- Docktrine never places a replica below a node's minimum by itself. Pinned
  nodes, and nodes that already had one, are a person's choice and stay.

### Moving an app to a stricter one

`docktrine security try <app> <env> strict` deploys the running version with
the profile, watches health and restarts for a few minutes, then keeps it or
puts the old one back. A refusal is translated: "it writes to
`/var/run/app`; add it to `writable`" rather than a stack trace, where that
can be told from the logs. Apps with one container on a published port have
the usual short gap, and the command says so first. Before it starts, it
compares the owner of each volume and of the files in it with the user the
app will have: health alone doesn't show that an app can't write. It refuses
then, unless told to go on anyway.

- Images aren't pulled again: a tag that moved would test two things at once.
- The environment's own profile changes only once the try is kept, and the
  try's deployment counts as failed once put back, so no later deploy or
  rollback picks it up.
- Trouble has to be seen twice, and a container that had it before is left out.
- An app may fail to write and stay up. Its log is read when the try is kept
  too, and what it says is shown with the result.
- A try ends as kept, put back, failed (the way back didn't work) or unsure:
  another deploy, a stop by hand, a quarantine or a silent node came in
  between, and then nothing is touched. A restart of Docktrine resumes it.
- A looser profile isn't tried: a plain deploy does that, with its checks.

## The ingress and Docker

The ingress learns about containers from Docker. It gets that through a small
filter instead of Docker's own socket:

- A `docktrine-socket` container has the socket. It runs from the agent's
  image, with no network, no capabilities and a read-only filesystem, and
  listens on a Unix socket in a volume that only the ingress mounts.
- It answers the requests the ingress needs and refuses everything else, by
  path and method, unknown ones included.
- Answers leave out what the ingress has no use for: environment variables,
  commands and mounts.
- If the filter stops, the ingress keeps the routes it has. An ingress that
  starts without the filter has none, so the filter starts first and is up
  before the old ingress is replaced.

What Traefik 3.6 asks, recorded with the ingress's own Docker options:

| Request | When |
|---|---|
| `HEAD /_ping`, `GET /v1.54/version` | on connecting |
| `GET /v1.54/containers/json?all=1` | on connecting, and after each change |
| `GET /v1.54/containers/{id}/json` | for every container in that list, each time |
| `GET /v1.54/events?filters={"type":{"container":true}}` | once, stays open |

- The version in the path is agreed on connecting: accept any, or none.
- A change is a container that starts, stops or changes health. An `exec` and
  a network connected or disconnected cause no requests.
- Routing worked with answers cut to this: `Id` in the list; and of a
  container `Id`, `Name`, `Created`, `State` (`Status`, `Running`,
  `Health.Status`), `Config.Labels`, `HostConfig.NetworkMode`, and
  `NetworkSettings` (`Ports`; of each network `IPAddress`,
  `GlobalIPv6Address`, `NetworkID`).
- `events` must be passed on as it comes, not buffered, and without a timeout.
  Only a start, a stop (`die`) and a change of health are passed on, cut to the
  type, action, `Id` and time: the event of an `exec` has its command in it.
- Options are checked too: `all` for the list, the filter above for `events`,
  none for the others.
- With the filter away for 3 and 20 seconds, existing routes kept answering
  and an app started meanwhile was routed 2 and 3 seconds after its return.
  The ingress reconnects by itself, waiting longer after each failure. It has
  to mount the socket's directory, not the socket, which is a new file each
  time.
- The ingress itself runs read-only, without capabilities and with no new
  privileges.

The switch happens when the ingress is next installed or updated on a node.
Until then the node's page says it's due. Each install also replaces the
filter. If the new one doesn't answer, the old one is put back and the ingress
isn't touched. A node needs the agent's image for its own architecture, on the
private network or not.

## Docktrine's own containers

Each states its limits where it's made, through `internal/limits`, and a test
fails for one that doesn't. All have no new privileges, and no capabilities
but these:

| Container | Capabilities | Filesystem |
|---|---|---|
| Docktrine itself, in the compose files | `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `KILL`, `SETGID`, `SETUID` | writable |
| `docktrine-wg` | `NET_ADMIN`, `NET_RAW`; on the gateway `NET_BIND_SERVICE` too | read-only, `/run` a tmpfs |
| `docktrine-lb` | `NET_BIND_SERVICE` | read-only, `/tmp` a volume |
| Ingress, its socket filter | none | read-only |
| Resolver for apps in gVisor | none | read-only |
| Scanner (Trivy) | none | read-only, throwaway volumes for the image and `/tmp` |
| Helpers that read, or remove, files | `DAC_OVERRIDE`; to remove, `FOWNER` too | read-only |
| Helper that restores a backup | also `CHOWN`, `FSETID`, `MKNOD` | read-only |
| Other helpers | none | read-only |
| Managed database | none | writable |
| Database helpers | as Docktrine itself | writable |
| Setup command | Docker's, and the node's socket | writable |

- **Docktrine itself** keeps the Docker socket, so its limits are for the
  processes it starts. A read-only filesystem would add nothing to that, and
  clones and build contexts need room in `/tmp`. Installs from before keep
  their compose file, and the README of `deploy/` has the lines to add. The
  image registry is part of Docktrine, not a container.
- **The agent's `NET_RAW`** is for `iptables-legacy`, which opens a raw socket
  even to list rules. Without it the agent would take a host with legacy rules
  for one without any.
- **`DAC_OVERRIDE`, not `DAC_READ_SEARCH`**, for helpers that only read: Docker
  leaves the second out by default, and it opens files by handle, past the
  mounts. What such a helper reads is mounted read-only.
- **`MKNOD`** because a volume may hold a chroot with its own `/dev/null`, whose
  restore would fail.
- **Setup commands** are given the node's Docker, so limits on the container
  itself would only break install scripts.
- **The scanner** has no network while it looks packages up. It does while it
  lists what's in an image, for Trivy's database of Java packages.

## Reaching the node itself

Containers may reach the internet, their own network and their declared
links. Connections to the node's own addresses, on any of its interfaces, are
dropped unless declared:

```yaml
    host_ports: [9100/tcp]
```

- The agent does it, with a chain of its own in `INPUT` for Docker's bridges
  (`docker0` and `br-+`), IPv4 and IPv6. The wildcard covers networks made
  between two pushes. A network can name its bridge itself
  (`com.docker.network.bridge.name`), which the wildcard misses: the agent
  finds those in Docker's own rules and adds them by name. A `br-…` that isn't
  Docker's, such as one for virtual machines, is left out.
- Replies pass, and so do ICMP, private services (their own chains judge
  them) and, on the gateway, the load balancer's public ports, which are open
  to anyone anyway.
- DNS (53, TCP and UDP) passes from every Docker bridge, but only to the
  node's own address that is its resolver. `docker0` asks it directly, and so
  do some versions of Docker for networks of their own.
- Cloud metadata addresses are dropped too, from `DOCKER-USER`, or `FORWARD`
  where Docker has none. It's a list of exact addresses, not all of
  169.254.0.0/16, and port 53 passes, as some clouds' resolver is the same
  address. They can't be declared.
- `host_ports` needs `apps.deploy_host`, and so does a shell in a container
  of an app that has it.
- It's a switch per node, like isolation, with a report first: who connected
  to the node, and the lines that would declare it. On from the start for a
  node that joins over the network and has no containers but Docktrine's: only
  there can nothing depend on it. Others start open, the machine Docktrine
  runs on too.
- It closes on trial. The config has a deadline, 90 seconds, that the agent
  writes down before it touches the firewall. Docktrine checks that what
  answered before still does, over new connections, and only then sends the
  config without the deadline. If a check fails it opens the ports again, and
  if it can't, the agent does so by itself, also after a restart.
- The agent looks at Docker's networks every 2 seconds, and at the whole
  config every 30.
- The report looks in `INPUT` itself, after the host's firewall, and asks
  conntrack who opened each connection. So it has what closing would cut and
  nothing else: not the ports Docker forwards, nor what the firewall drops
  already. With the ports closed it has the refused ones too, marked, but for
  those to metadata addresses, which don't get to `INPUT`. It's `docktrine
  nodes host-ports <node>`, and also lists containers that aren't an app's,
  which can't declare anything.
- Docktrine's own container uses `host.docker.internal` on some installs, to
  reach NPM or a tunnel. The networks it's on are left out, with whatever else
  is on them, which the report names. Closing the ports of the machine
  Docktrine runs on checks that all of that still answers.
- Ports that other apps publish aren't covered: Docker forwards those before
  `INPUT`, and isolation decides about them. The exception is an app that uses
  the node's address for a port published on its own network. That goes
  through `docker-proxy` and `INPUT`, so it stops working, and the report has
  to show it.
- Containers on the host's network aren't covered, and the page names them.
- It needs the agent, so a node that isn't on the network says so, and leaving
  the network opens the ports.

What a container reaches, tried with Docker 29.10 from `docker0` and from a
network of its own (both gave the same):

| On the node | no firewall | firewalld | ufw |
|---|---|---|---|
| Listens on every address: by the bridge's, the node's or the WireGuard address | yes | yes | no, unless ufw allows the port to anyone |
| Listens on the WireGuard address only | yes | yes | no |
| Listens on 127.0.0.1 | no | no | no |
| Published by an app on another network | yes | yes | yes |
| Published by an app on the same network | yes | yes | no |
| Published on 127.0.0.1 | no | no | no |
| IPv6, on a network that has it: the bridge's address | yes | yes | no |

With firewalld the bridge's link-local IPv6 address answered too, only on the
network that has IPv6; the other two weren't tried for that.

firewalld makes no difference because Docker puts its bridges in a zone of
their own that accepts everything. A chain like the one above, first in
`INPUT` and tried over IPv4, closed the ports with no firewall, firewalld and ufw (also for a port
ufw allows), and stayed first through `ufw reload`, turning ufw off and on,
and `firewall-cmd --reload`. Published ports, the internet and connections
from the node to containers kept working.

## The gateway

The gateway runs Docktrine, the load balancer and the network's hub.
Whoever controls Docktrine controls every node, by design, so the work here
is on the ways in.

- **Load balancer.** The one part that strangers talk to. It keeps the
  host's network, for visitors' real addresses, and gets `NET_BIND_SERVICE`
  only, a read-only filesystem apart from its volumes, and no new privileges.
  Traps: file capabilities on a binary don't work with no-new-privileges,
  and Docker gives a user other than root no capabilities, so it may have to
  stay root without the rest; existing volumes belong to root; the admin
  socket must stay closed to everyone but Docktrine. As built: it stays
  root, with a throwaway volume at `/tmp`, because the firewall writes
  uploads there while it inspects them and refuses to start without it. The
  old container is set aside until the new one has loaded the saved config
  and every hostname that answered over TLS answers again. If that fails, the
  old one is put back, an alert says why, and Docktrine tries again only when
  it restarts, not every minute.
- **Other people's files.** Docktrine clones repositories and has Compose
  read their files. Both run as a user of their own, with a clean
  environment, that can't read `data/`, SSH keys or the Docker socket. A
  repository's credentials are passed for that one clone, in git's
  environment. The checkout goes back to root when git is done, before
  anything else reads it. `compose pull`, `build` and `up` need the node's
  Docker and the registries' logins, so they stay root's, and get the
  resolved stack instead of the files as written, for pasted compose files
  too. Build contexts are still sent by root, after the checks on their
  paths. A key in the read-only `ssh/` mount that everyone may read can't be
  closed from inside: the installer closes the directory, and Docktrine warns.
- **Checks of its own,** next to a node's: Docktrine's port open to
  everyone instead of behind the proxy, SSH that takes passwords, apps
  running on the same machine, and the secrets key kept beside the database
  it opens. Apps on the gateway are a warning, not refused: on a
  single-server install there's nowhere else.

## Sandbox

`sandbox: gvisor` runs a container on gVisor, which puts a kernel of its own
between the app and the node's. It suits code from strangers; it costs speed
on system calls and disk, and some programs don't run on it.

- The node needs `runsc`: `install-node.sh --with-gvisor` installs it, pinned
  and checksummed, and runs something in it before saying so. Preflight
  refuses a deploy to a node without it, and the scheduler doesn't place
  replicas there. On a machine that's a node already, that option alone
  installs only gVisor. Docker reloads its runtimes without a restart.
- `runtime:` in a compose file is accepted for this one name only.
- It's beside the profile, not a fourth one, and no part of a node's minimum.
  For a service with settings of its own, one left out is the stack's, like
  the profile; `sandbox: none` leaves the service out.
- **Names.** Docker's DNS listens in the container's network namespace, where
  gVisor's own network stack doesn't reach it, so neither service names nor
  public ones would work. Each environment with something in gVisor gets a
  resolver on its network: a mode of the agent's image that passes queries on
  to its own Docker DNS. It has a fixed address, one of the network's last,
  which stays the same over restarts, and the sandboxed containers get a
  read-only `resolv.conf` that names it: one file of a volume, which takes
  Docker 26. It's removed with the environment, or when nothing is in gVisor.
- **Networks.** gVisor takes over the interfaces a container starts with and
  sees none that come later. Lifting a quarantine with `resume` restarts the
  container, and turning isolation off lists it to be deployed again.
- What goes around the sandbox is refused with it: `privileged`, `devices`,
  and sharing a namespace with the node or another container.
- When a container in gVisor doesn't start, the deploy says that this may be
  why, as programs seldom do.
- On arm64 it needs a kernel with 4 KB pages.

## Seeing it

**Nodes.** Checks with a plain sentence and what to do: seccomp and AppArmor
or SELinux on; Docker and runc not older than the last versions with known
escapes fixed; a kernel update waiting for a reboot; the ingress behind the
filter; host ports closed; the minimum profile. The known versions are a
table in the repository, updated with releases, and say their date. What
can't be told is shown as unknown, never as fine. As built:

- Four are serious, and raise an alert each: known escapes, no seccomp,
  Docker's API open to the network, and Docktrine's own port open to everyone.
  The rest are warnings without one, or every upgrade would raise a handful.
- An alert stays while its check is unknown: a node that's away isn't fixed.
- The table has only what a container on Docker can use, by branch. Below it, a
  distribution's build is unknown, as fixes are put in without a new number.
  Over 180 days old, the table doesn't call anything fine.
- Seccomp and AppArmor or SELinux are read inside a container. Docker can list
  AppArmor while its containers run unconfined.
- Docker's `selinux-enabled` isn't advised (step 18): Docktrine can't write to its
  own `data/` with it, and doesn't start.
- The kernel's version can't be judged, for the same reason as a distribution's
  Docker. Its age can (180 days), and so can a newer one that's installed.
- SSH's settings are read as sshd does, `Include` and `Match` too. A file that
  can't be read before the answer is found makes it unknown.
- The gateway is checked also when it isn't a node.

**Containers.** Docktrine compares what runs with what it deployed: a
container whose settings are looser than its recorded profile, and
containers on the node that Docktrine didn't start and that reach it
(privileged, the socket, host paths). The first raises an alert, the second
is listed, and can be accepted with a reason. As built:

- An image's deployment says what it gave; a stack's is recorded per service
  once compose has resolved it. So what an app got on purpose, with host
  access, isn't looser. Stacks from before that record are unknown until their
  next deploy.
- A stack's containers don't say which deployment they're of (that label would
  have compose replace them all each time), so they're compared with the
  current one, and with newer ones that run or failed, which may have started
  some. A service from `include:` is known by its compose project.
- The alert is per environment and node, and critical when the container
  gained a way to the node. It stays while the node can't be asked.
- An acceptance is for a name, an image in any version, and the ways to the
  node it had: with a new one it's listed again. A looser container can't be
  accepted, only deployed again.
- Labels aren't believed by themselves: a container that claims an app needs a
  deployment of it that has the service, and one that claims to be Docktrine's
  may only reach the node as that kind does, and not for over a day if it's
  short-lived.

## Quarantine

`docktrine quarantine <app> <env>` stops an app from doing more harm without
destroying what it can tell:

1. Its routes stop, and its containers are paused, not stopped, so memory and
   files stay as they were. Then they leave every network: paused first, so
   the app never sees that it was cut off. One on the host's network can't
   leave it, and is only paused.
2. Their restart policy is turned off, or Docker would start them again with
   the node. A node or Docker that restarts ends paused containers: the memory
   is lost, the files are not.
3. Replicas aren't replaced, and deploys, restarts, shells, backups and
   restores are refused until it's lifted. Destroying it has to say so.
4. It lists what the app could read: its secrets, linked databases and
   links, which are the things to rotate. Rotating works meanwhile.

It's kept in the database and carried out from there: at once, after a deploy
it cut short, when Docktrine starts and every 30 seconds. So a node that
couldn't be reached is finished when it's back, and the same goes for lifting.

It needs the permission to stop the app, on every node it runs on, and is
audited. Lifting it needs confirming, and offers a clean deploy first
(`--deploy`: the containers are removed without running again), or lets the
same containers go on (`--resume`). Docktrine never does it by itself.

## Screens

The pictures here are of the prototype they were designed with. The product
with the same made-up data runs from
[`web/prototypes/container-security`](../../web/prototypes/container-security/README.md).

| Address | What |
|---|---|
| `#/security`, `/nodes`, `/apps` | A new page, under Infrastructure: what needs someone, and how each node and app stands |
| `#/security/nodes/<node>`, `#/security/gateway` | One machine: its checks, its minimum and own ports, and its containers there's something to say about. `/minimum`, `/ports` and `/container-<name>` are drawers |
| `#/apps/<app>/<env>/security` | A tab: what it could read when in quarantine, the last try, its profile, and its nodes' minimum. `/try`, `/quarantine` and `/lift` are drawers |
| Configure and Launch | A section with any profile and its adjustments, also a looser one |

**What needs attention.** Three lists, never one number:

- *Act now:* what has an alert open, an app in quarantine, a try whose way
  back failed.
- *To improve:* warnings and other people's containers. The same finding on
  several nodes is one line that names them, or an upgrade would fill the page.
- *Not known:* what couldn't be told, in gray. Never green, never left out.

![What needs attention](designs/overview.webp)
![Every node](designs/nodes.webp)
![Every app](designs/apps.webp)

**A node.** Checks are worst first, and the fine ones folded into one line. A
check that Docktrine can solve has a button there instead of the command. The
node's own ports move here from its drawer under Network, which keeps
isolation and a link. They can only be closed after the report. The minimum
lists who is below the one that's picked, before it's set.

![A node](designs/node.webp)
![A serious finding](designs/node-serious.webp)
![Closing its ports](designs/ports.webp)
![Its minimum](designs/minimum.webp)
![A container that isn't Docktrine's](designs/container.webp)
![A node that can't be asked](designs/node-away.webp)
![The gateway](designs/gateway.webp)

**An app's profile** is said in words: what it may do, per service for a
stack. *Try* offers what the API takes: as strict or stricter, or the same with
other settings. It checks first (`dry_run`), and again after any change to the
form. While it's watched, `Progress` is over every tab. A try that was put back
says why, and *Add it and try again* fills in what was missing. A looser
profile is a plain deploy, from Configure.

![A profile](designs/profile.webp)
![A stack's](designs/profile-stack.webp)
![Trying a stricter one](designs/try.webp)
![While it's watched](designs/trying.webp)
![Put back](designs/put-back.webp)
![In Configure](designs/configure.webp)

**Quarantine** is at the end of the environment's page, on every tab, beside
Destroy, and in the drawer of a container that runs with more than it was
given. It asks for no typing: it has to be quick, and can be lifted. After it,
a plate over the tabs says how far it is on each node, and the Security tab
begins with what the app could read, and what of that was changed since (the
secret's `updated_at`). Lifting offers the clean deploy first.

![Runs with more than it was given](designs/looser.webp)
![Putting it in quarantine](designs/quarantine.webp)
![In quarantine](designs/quarantined.webp)
![Lifting it](designs/lift.webp)

**Elsewhere** there's a line and a link: the dashboard's alerts, a node's card,
an app's row, the Network drawer, and Containers. A node's card says only what
is known without looking at it, which takes seconds: its open alerts, its ports
and its minimum. It never says that all is fine, and links to the checks.

![On other pages](designs/elsewhere.webp)

In the dark, and on a phone:

![In the dark](designs/overview-dark.webp)
![A node in the dark](designs/node-dark.webp)
![Quarantine in the dark](designs/quarantined-dark.webp)
![On a phone](designs/phone.webp)
![Drawers on a phone](designs/phone-drawers.webp)

To build it:

- **No list over all nodes exists, and none is needed.** The page asks each
  node (`checks`, `container-checks`, `minimum`), and shows each as it
  answers; one that doesn't is *not known*. `minimum?profile=strict` lists
  everything below strict with its profile. Whoever has `apps.view` but
  manages no node gets the apps only, from each one's `/security`.
- **Shared parts to add:** `Items` (the dashboard's *Needs attention* and
  *Alerts* are the same list, each with its own markup), `Findings` for a
  machine's checks (`ui/Checks` has no unknown), the profile form, and lines of
  yaml to copy.
- The environment's tabs move onto `ui/Tabs`, and its addresses get a part
  after the tab, for the drawers.
- The API's `fix` names CLI commands. Where the page has a button, it shows
  that instead.
- The report of a node's ports has a *Close* of its own, which reads wrongly
  above *Close the ports*: it becomes *Hide*.

## Left out

- **Docktrine without the Docker socket.** A helper could start the load
  balancer and the agent in its place, but Docktrine would still reach every
  node's Docker. Much work for one machine out of all of them; worth another
  look once clones and compose files are handled apart.
- **User namespaces** (`userns-remap`): one switch for the whole Docker
  daemon. It hides existing images and volumes and changes their ownership,
  and the containers on the host's network must opt out.
- **Runtime detection** (eBPF, Falco): a tool of its own.
- **Outbound rules** per app: worth having, large enough for its own work.
- **Memory limits by default**: any number would kill somebody's app.
