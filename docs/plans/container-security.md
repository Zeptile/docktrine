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
      cap_add: [CHOWN, SETUID, SETGID]
      writable: [/var/cache/nginx]   # a tmpfs, with strict
      pids: 4096
      sandbox: gvisor                # see Sandbox
```

| | `docker` | `default` | `strict` |
|---|---|---|---|
| New privileges (setuid binaries) | allowed | refused | refused |
| Capabilities | Docker's | Docker's without `NET_RAW` | none |
| Processes | no limit | 2048 | 512 |
| Root filesystem | writable | writable | read-only, `/tmp` a tmpfs |
| User | the image's | the image's | the image's, not root |

- `docker` is today's behaviour. It's what environments from before this have
  after an upgrade; new ones get `default`.
- `cap_add` takes only capabilities Docker gives by default. Giving one of
  those back isn't host access; any other still is, as today.
- The numbers and the exact list are proposals: step 1 tries them on real
  images and corrects this table.
- The profile a deployment ran with is recorded with it, so a rollback, a
  replica started later and a restore run with the same one.
- In a stack it applies to every service. `services: {worker: docker}` under
  `security:` sets another for one of them. What the compose file sets that
  is stricter stays; what is looser counts as asking for a looser profile.

### A node's minimum

A node can have a minimum profile. A deploy below it needs
`apps.deploy_host`, says what it asked for, and is confirmed and audited like
other host access. New nodes have `default` as their minimum, older ones
`docker`, so nothing changes until an admin raises it. Raising it restarts
nothing: it lists the environments below it, which keep running and are held
to it at their next deploy.

### Moving an app to a stricter one

`docktrine security try <app> <env> strict` deploys the running version with
the profile, watches health and restarts for a few minutes, then keeps it or
puts the old one back. A refusal is translated: "it writes to
`/var/run/app`; add it to `writable`" rather than a stack trace, where that
can be told from the logs. Apps with one container on a published port have
the usual short gap, and the command says so first.

## The ingress and Docker

The ingress learns about containers from Docker. It gets that through a small
filter instead of Docker's own socket:

- A `docktrine-socket` container has the socket. It runs from the agent's
  image, with no network, no capabilities and a read-only filesystem, and
  listens on a Unix socket in a volume that only the ingress mounts.
- It answers the `GET` requests the ingress needs (step 1 lists them) and
  refuses everything else, by path and method, unknown ones included.
- Answers leave out what the ingress has no use for: environment variables,
  commands and mounts.
- If the filter stops, the ingress keeps the routes it has.

The switch happens when the ingress is next installed or updated on a node.
Until then the node's page says it's due.

## Reaching the node itself

Containers may reach the internet, their own network and their declared
links. Connections to the node's own addresses, on any of its interfaces, are
dropped unless declared:

```yaml
    host_ports: [9100/tcp]
```

- The agent does it, with a chain of its own in `INPUT` for Docker's bridges
  (`docker0` and `br-+`), IPv4 and IPv6. The wildcard covers networks made
  between two pushes. Replies pass, and so do private services and the ports
  Docktrine's own containers use.
- Cloud metadata addresses are dropped too, in `DOCKER-USER`.
- `host_ports` needs `apps.deploy_host`.
- It's a switch per node, like isolation, with a report first: who connected
  to the node, and the lines that would declare it. On for new nodes.
- Docktrine's own container uses `host.docker.internal` on some installs, to
  reach NPM or a tunnel. Its bridge is left out, and turning it on on the
  machine Docktrine runs on checks that it still answers, or turns back off.
- Containers on the host's network aren't covered, and the page names them.
- It needs the agent, so a node that isn't on the network says so.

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
  socket must stay closed to everyone but Docktrine.
- **Other people's files.** Docktrine clones repositories and has Compose
  read their files. Both run as a user of their own, with a clean
  environment, that can't read `data/`, SSH keys or the Docker socket. A
  repository's credentials are passed for that one clone.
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
  and checksummed. Preflight refuses a deploy to a node without it, and the
  scheduler doesn't place replicas there.
- `runtime:` in a compose file is accepted for this one name only.

## Seeing it

**Nodes.** Checks with a plain sentence and what to do: seccomp and AppArmor
or SELinux on; Docker and runc not older than the last versions with known
escapes fixed; a kernel update waiting for a reboot; the ingress behind the
filter; host ports closed; the minimum profile. The known versions are a
table in the repository, updated with releases, and say their date. What
can't be told is shown as unknown, never as fine.

**Containers.** Docktrine compares what runs with what it deployed: a
container whose settings are looser than its recorded profile, and
containers on the node that Docktrine didn't start and that reach it
(privileged, the socket, host paths). The first raises an alert, the second
is listed, and can be accepted with a reason.

## Quarantine

`docktrine quarantine <app> <env>` stops an app from doing more harm without
destroying what it can tell:

1. Its routes stop, and its containers leave every network.
2. They are paused, not stopped, so memory and files stay as they were.
3. Replicas aren't replaced, and deploys, restarts and backups that prune are
   refused until it's lifted.
4. It lists what the app could read: its secrets, linked databases and
   links, which are the things to rotate.

It needs the permission to stop the app and is audited. Lifting it needs
confirming, and offers a clean deploy first. Docktrine never does it by
itself.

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
