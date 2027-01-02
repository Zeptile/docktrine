# Container security

What an app's container can do to its node on the day the app inside it is
taken over, and how you see and act on it. [Host access](access.md#host-access)
decides what a deploy may ask for, and [isolation](network.md#isolation) which
apps reach each other. This is about the rest.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/security-dark.png">
  <img src="assets/screenshots/security-light.png" alt="The Security page: how many things to act on, to improve and not known, and a line for each with a button that goes to where it's solved">
</picture>

| You want to | Go to |
| --- | --- |
| Turn it on, after an upgrade or on a new install | [Turning it on](#turning-it-on) |
| Limit what an app can do | [Security profiles](manifest.md#security-profiles), [try a stricter one](#moving-an-app-to-a-stricter-profile) |
| Run code you don't trust | [gVisor](manifest.md#running-in-gvisor) |
| Hold everyone to a profile | [A node's minimum](#a-nodes-minimum) |
| Keep apps off the node's own services | [The node's own ports](#the-nodes-own-ports) |
| Know what's weak | [Checking a node](#checking-a-nodes-security), [checking what runs](#checking-what-runs-on-a-node) |
| Stop an app that was taken over | [Quarantine](#quarantine) |

## Turning it on

New apps get the `default` profile, and new nodes have it as their minimum.
**An upgrade changes nothing that runs:** apps from before it keep Docker's
settings, and nodes stay as open as they were. The **Security** page lists what's
left to do. This order has the fewest surprises, one node at a time:

1. **Docktrine itself.** Add [the four lines](../deploy/README.md#what-docktrines-container-may-do)
   to its `docker-compose.yml` and run `docker compose up -d`. The UI is away for
   a few seconds; apps aren't.
2. **The node's agent and ingress.** `host-ports … open` changes nothing on a node
   that's open, but brings its agent to Docktrine's version. The second puts a
   filter between the ingress and Docker, and hostnames blink for a second.
   `nodes health` prints it with the port and address the node has now. Skip the
   first on a node that isn't on the [private network](network.md).

   ```sh
   docktrine nodes host-ports eu-1 open
   docktrine nodes ingress eu-1 --port 8880 --bind 10.88.0.17
   ```

3. **See what's weak,** and what runs that Docktrine didn't start. Accept what you
   know. Stacks from before the upgrade are unknown until their next deploy.

   ```sh
   docktrine nodes checks eu-1
   docktrine nodes containers eu-1
   ```

4. **Every app to `default`.** It works for nearly all of them:
   [only what uses `sudo`](#images-under-strict) or another setuid binary needs
   `docker`. Each is watched, and put back if it doesn't work.

   ```sh
   docktrine nodes minimum eu-1 --for default     # which ones
   docktrine security try shop production default
   ```

   Put `security: default` in each `docktrine.yaml` that names another one.
5. **The node's minimum,** so that a looser one takes host access from now on:
   `docktrine nodes minimum eu-1 default`.
6. **The node's own ports.** Run the report while the apps do their usual work,
   add the `host_ports:` lines it prints, deploy, and close them:

   ```sh
   docktrine nodes host-ports eu-1 --seconds 60
   docktrine nodes host-ports eu-1 close
   ```

7. **`strict` for what strangers reach,** an app at a time.
   [The table](#images-under-strict) has what common images need.

   ```sh
   docktrine security try shop production strict --user 1000 --check
   ```

8. **[Alerts](alerts.md#channels),** if there's no channel yet, for what fails later.

To check a limit yourself, open a shell in the app (its **Shell** tab):

```sh
grep -E 'CapBnd|NoNewPrivs' /proc/1/status   # strict: 0000000000000000 and 1
cat /sys/fs/cgroup/pids.max                  # strict: 1024, default: 2048
touch /etc/x                                 # strict: Read-only file system
wget -T 2 -O- http://<the node's address>:9100/   # closed, unless declared
```

## Moving an app to a stricter profile

```bash
docktrine security show shop production
docktrine security try shop production strict --user 1000 --check
docktrine security try shop production strict --user 1000
```

In the web UI it's on the environment's **Security** tab: **Try a stricter one**
checks first, and after a try that was put back, **Add it and try again** fills
in what was missing. **Configure** takes any profile, looser ones too, as a plain
deploy.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/security-try-dark.png">
  <img src="assets/screenshots/security-try-light.png" alt="Trying the strict profile on an app: its settings, what happens, and what the check found before it starts">
</picture>

`security try` deploys what runs now with the stricter profile, without
pulling images again, and watches it for 3 minutes (`--minutes`, up to 60). If
containers stop, restart or turn unhealthy, it puts back what ran before and
says why where the logs tell: "it writes to `/var/run/app`", with the line to
add to `security`. A container that had such trouble before doesn't count.

- **First it checks** (`--check` does only that): images that run as root
  and need a `user`, and files in volumes that the app can write now but not as
  its new user. It refuses for those unless you say `--anyway`, because a
  health check may pass while the app can't save anything. It also says when
  there will be a short gap, as with a published port.
- **An app may fail to write and go on.** It's kept then, and what its log
  says about it is shown: look at that before you leave it.
- **When it works** the environment keeps the profile, and deploys that
  don't name one use it. Put it in `docktrine.yaml` too, or a `security`
  there replaces it. Until then the environment's own profile stays.
- **It leaves things alone** when another deploy, a stop by hand or a
  quarantine comes in between, or a node stops answering: the result
  is then not known, and `security show` says what to look at.
- A restart of Docktrine doesn't end the watch.
- It takes `apps.deploy`. Trying a looser profile is refused: deploy with it.

### Images under strict

All of these work under `default` as they are. Tried with Docker 29 on arm64;
"works" is an answer over HTTP or from the app's own client.

| Image | `strict` needs |
| --- | --- |
| nginx-unprivileged, grafana, n8n, gitea `-rootless` | nothing |
| node, caddy, traefik/whoami, tomcat | `user: "1000"` |
| uptime-kuma, redis, rabbitmq | `user:` 1000, 999, 100 |
| nginx | `user: "101"`, writable `/var/cache/nginx`, `/run` |
| httpd | `user: "82"`, writable `/usr/local/apache2/logs` |
| postgres (alpine) | `user: "70"`, writable `/run/postgresql` |
| mariadb | `user: "999"`, writable `/run/mysqld` (not `/run`) |
| wordpress (Apache, PHP) | `user: "33"`, writable `/run` |
| vaultwarden | `user: "1000"` and a volume that user owns, or `user: root` |
| code-server (has `sudo`) | writable `/home/coder`; `sudo` is refused |
| gitea, linuxserver/syncthing (s6) | not found: leave them on `default` |

- **`sudo`** says itself that "no new privileges" is on. Images that go from
  root to another user with `gosu`, `su-exec` or `setpriv` aren't affected.
- **"operation not permitted" at the start** can be a program with a file
  capability that the profile doesn't give.
- **Ports below 1024** work for any user, except on the node's own network.
- **Processes** counts threads too: Apache came to 434 with 300 visitors.
  Programs that start some per core need more on a large node: set `pids`.

## A node's minimum

A node has a least profile. A deploy below it needs `apps.deploy_host`, like
other [host access](access.md#host-access), asks to confirm, and is in the
audit log. New nodes start with `default`; ones from before minimums have
`docker`, which is none, until someone raises it:

```bash
docktrine nodes minimum eu-1                 # what it is, and what runs below it
docktrine nodes minimum eu-1 --for strict    # what would be below strict
docktrine nodes minimum eu-1 default
```

- **What counts** is what the containers get: a looser profile, `cap_add` or
  `pids` beyond what the minimum gives, and the same or `privileged` in a
  compose file. `user` and `writable` don't count.
- **Raising it restarts nothing.** What runs below keeps running, and is held
  to it at its next deploy. An environment whose last deploy is from before
  minimums may be listed as not known: its next deploy tells.
- **Raising it** takes `servers.manage`. Lowering it takes `apps.deploy_host`
  on the node too, and asks to confirm.
- **Replicas:** Docktrine doesn't move a replica by itself to a node whose
  minimum it's below. Only a deploy puts one there.
- The [preflight checks](launching.md#preflight-checks) say it before a deploy does.

## The node's own ports

Isolation is between apps. A container can also open what listens on the
node itself, such as an exporter or a database outside Docker, unless the
node's firewall refuses it. With a node's **own ports closed**, its
containers reach only the ones their app declares, in
[`host_ports:`](manifest.md#the-nodes-ports):

```yaml
app: monitoring
environments:
  prod:
    host_ports: [9100/tcp]
```

A node that joins over the network, with no other containers running on it,
starts with them closed. Others, those from before this and the machine
Docktrine runs on among them, start open. To close them, open the node on the
Security page (**Close them**, which first shows who connects), or from the
CLI:

1. `docktrine nodes host-ports <node>` samples the node's connections for 10
   seconds (`--seconds`, up to 60) and lists each app, or other container,
   that the node answered, with the port, the address dialed, and the
   `host_ports:` lines that would keep it open.
2. Add those lines and deploy, then run the report again until all it lists
   stays open.
3. `docktrine nodes host-ports <node> close`. Nothing restarts, and
   connections that aren't declared are cut. `open` undoes it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/node-ports-dark.png">
  <img src="assets/screenshots/node-ports-light.png" alt="A node's own ports under Security: which containers opened them in ten seconds, the docktrine.yaml lines that keep them open, and Close the ports">
</picture>

**They close on trial.** Docktrine checks that it still reaches the node's
Docker, and the load balancer its ingress; on its own machine, that the load
balancer, Nginx Proxy Manager and the other nodes still answer. If one
doesn't, the ports open again. If Docktrine can't even reach the node to do
that, the node opens them by itself, 90 seconds after they closed.

What stays open with the ports closed:

- **Private services and managed databases**, by their own rules.
- **DNS**, when the node's resolver is one of its own addresses.
- **Ping**, and connections from the node to its containers.
- **Ports that containers publish**, where isolation decides. The exception is
  a port published on the client's own network: Docker passes that one through
  the node, so it's refused, and the report names the container. Connect to it
  by its name instead.
- **The load balancer's ports**, on the machine Docktrine runs on.
- **Docktrine's own networks**, there too: it reaches Nginx Proxy Manager or a
  tunnel through the machine. Another container on one of them is left out
  with it, and the report says which.
- **Containers on the host's network**, which reach every port. They're named,
  but what they open isn't listed.
- **Bridges that aren't Docker's**, such as one for virtual machines.

A cloud's **metadata addresses** (169.254.169.254 and the like) close too, and
can't be declared. With the ports open, the report lists who uses them; with
the ports closed it doesn't.

Only connections in use while it samples count, so sample longer, or again
when a nightly job runs. The node has to be on the private network, with an
agent as new as Docktrine. Leaving the network opens the ports.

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
[its minimum](#a-nodes-minimum) and
[its own ports](#the-nodes-own-ports).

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
| AppArmor or SELinux | A container is held by neither, or it's only logged. Read inside a container: Docker can say it's on while it isn't. With SELinux there's [nothing to turn on](#the-checks) yet |
| Kernel | It was built over 180 days ago. Whether the distribution has a newer one isn't looked up |
| Reboot | A newer kernel is installed than the one that runs, or the distribution asks for a restart |
| Ingress | It has [Docker's own socket](cli.md#commands), or the filter in between isn't running |
| The node's own ports | They're [open to containers](#the-nodes-own-ports) |
| Minimum profile | There's [none](#a-nodes-minimum), or something runs below it |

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

## How it's built

For whoever wants to know why, or works on it.

### Profiles

- **Three profiles, not a page of switches.** Adjustments are few and named.
- **Going below a node's minimum is host access,** with the permission,
  confirmation and audit that exist for it. What counts is what the containers
  end up with, not the profile's name.
- **A stack's limits go into the file as compose resolved it,** not into an
  override: compose adds lists up, so an override can't undo a `cap_drop`, and it
  doesn't reach services from `include:`. The host access check reads the file as
  written, before that. The deploy judges a stack against the minimum before it
  changes anything on the node, and records what it found.
- **`writable` directories have the mode 1777.** Without it, one over a directory
  of the image belongs to root, and the app's user can't write there. They can
  grow to half the node's memory, within the app's limit if it has one.
- **A try doesn't pull images,** as a tag that moved would test two things at
  once. Trouble has to be seen twice. One that was put back counts as failed, so
  no rollback picks it up.

### gVisor

- It's beside the profile, not a fourth one, and no part of a minimum: it never
  gives more.
- **Names.** Docker's DNS listens where gVisor's own network doesn't reach it. So
  each environment with something in gVisor has a resolver on its network, which
  passes queries on. It has a fixed address, and the containers a read-only
  `resolv.conf` that names it.
- **Networks.** gVisor sees only those a container starts with. That's why
  lifting a quarantine restarts one, and turning isolation off lists it to be
  deployed again.
- The release is pinned in `install-node.sh`, with its checksum.

### The ingress and Docker

The ingress learns about containers from Docker, through a filter instead of
Docker's own socket:

- `docktrine-socket` has the socket. It has no network, no capabilities and a
  read-only filesystem, and listens on a Unix socket in a volume that only the
  ingress mounts.
- It answers what Traefik asks and refuses everything else, by path, method and
  options: `/_ping`, `/version`, the list of containers, one container, and the
  events of containers. A refused request is a line in `docker logs
  docktrine-socket`: look there first with a new version of Traefik.
- Answers leave out environment variables, commands and mounts. Of the events,
  only a start, a stop and a change of health pass.
- If the filter stops, the ingress keeps the routes it has, and connects again by
  itself. An ingress that starts without it has none, so the filter starts first.
  If a new filter doesn't answer, the old one is put back.

### Docktrine's own containers

Each states its limits where it's made, through `internal/limits`, and a test
fails for one that doesn't. All have no new privileges, and no capabilities but
these:

| Container | Capabilities | Filesystem |
| --- | --- | --- |
| Docktrine itself, in the compose files | `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `KILL`, `SETGID`, `SETUID` | writable |
| `docktrine-wg` | `NET_ADMIN`, `NET_RAW`; on the gateway `NET_BIND_SERVICE` too | read-only, `/run` a tmpfs |
| `docktrine-lb` | `NET_BIND_SERVICE` | read-only, `/tmp` a volume |
| Ingress, its socket filter | none | read-only |
| Resolver for apps in gVisor | none | read-only |
| Scanner (Trivy) | none | read-only, throwaway volumes |
| Helpers that read, or remove, files | `DAC_OVERRIDE`; to remove, `FOWNER` too | read-only |
| Helper that sends a backup elsewhere | `DAC_OVERRIDE` | read-only |
| Helper that restores a backup | also `CHOWN`, `FSETID`, `MKNOD` | read-only |
| Other helpers | none | read-only |
| Managed database | none | writable |
| Database helpers | as Docktrine itself | writable |
| Setup command | Docker's, and the node's socket | writable |

- **Docktrine itself** keeps the Docker socket, so its limits are for the
  processes it starts.
- **The agent's `NET_RAW`** is for `iptables-legacy`, which needs it even to list
  rules.
- **`DAC_OVERRIDE`, not `DAC_READ_SEARCH`:** the second opens files past the
  mounts. What a helper only reads is mounted read-only.
- **`MKNOD`:** a volume may hold a chroot with its own `/dev/null`.
- **Setup commands** are given the node's Docker, so limits would only break
  install scripts.

### The gateway

Whoever controls Docktrine controls every node, by design, so the work here is on
the ways in.

- **The load balancer** is what strangers talk to. It stays root, as Docker gives
  other users no capabilities, with one capability for ports 80 and 443. `/tmp`
  is a volume, because the firewall keeps uploads there while it inspects them.
  [What happens when it's replaced](../deploy/README.md#load-balancer).
- **Other people's files.** Git clones and `docker compose config` run as a user
  of their own, `docktrine-files`, with a clean environment, that can't read
  `data/`, the SSH keys or Docker's socket. Git gets a repository's login for that
  one clone. `compose pull`, `build` and `up` need the node's Docker, so they stay
  root's, and get the resolved stack instead of the files as written.
- A key in `ssh/` that everyone may read can't be closed from inside, as it's
  mounted read-only: the installer closes the directory, and Docktrine warns.

### The ports' chains

- The agent closes the node's ports with a chain of its own, first in `INPUT`,
  for `docker0`, `br-+` and bridges that Docker's networks name themselves, over
  IPv4 and IPv6. It stays first through `ufw reload` and `firewall-cmd --reload`.
- **DNS** passes only to the node's own address that is its resolver.
- **Metadata addresses** are dropped from `DOCKER-USER`, or `FORWARD` where Docker
  has none. It's a list of exact addresses, not all of 169.254.0.0/16, and port 53
  passes, as some clouds' resolver is the same address.
- The report looks in `INPUT` after the host's firewall, and asks conntrack who
  opened each connection. So it has what closing would cut, and nothing else.
- firewalld makes no difference to what a container reaches without this, because
  Docker puts its bridges in a zone that accepts everything. ufw refuses most.

### The checks

- **Unknown is never shown as fine.** An alert stays while its check is unknown: a
  node that's away isn't fixed.
- Only four checks are serious and raise an alert: known ways out of a container,
  no seccomp, Docker's API open to the network, and Docktrine's own port open to
  everyone. Otherwise every upgrade would raise a handful.
- The versions are a table in the repository,
  [`versions.yaml`](../internal/nodechecks/versions.yaml), looked over at each
  release. It has only what a container on Docker can use.
- A container is compared with what its deployment gave it, not with its profile,
  so what an app got on purpose isn't looser. Labels aren't believed by themselves.
- **SELinux:** Docktrine runs on machines that enforce it, as Docker leaves
  containers without a label there. With `selinux-enabled` in Docker's own settings
  Docktrine doesn't start, as it can't write to its `data/`. Leave it off.

### Left out

- **Docktrine without the Docker socket.** A helper could start the load balancer
  and the agent in its place, but Docktrine would still reach every node's Docker.
- **User namespaces** (`userns-remap`): one switch for the whole Docker daemon. It
  hides existing images and volumes, and containers on the node's network must opt
  out.
- **Runtime detection** (eBPF, Falco): a tool of its own.
- **Outbound rules** per app: worth having, and work of its own.
- **Memory limits by default:** any number would kill somebody's app.
