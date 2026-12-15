# Runbook: a second replica for one of prd1-tor's apps

Which of prd1-tor's environments could run on two nodes, and how to give
one of them a second replica, with a check and a way back at every step.
The background is in
[Replicas and failover (phase 4)](load-balancer.md#replicas-and-failover-phase-4)
and the user guide, [Replicas](../manifest.md#replicas).

It runs in a normal session with the user there, after the
[load balancer migration](lb-migration-prd1-tor.md) and the
[WireGuard runbook](wireguard-prd1-tor.md). **Nothing here has been run on
prd1-tor, the survey included:** it was rehearsed on a local copy (see
[Rehearsal](#rehearsal)), and its results table is empty until the session.

## Rules for the session

- **Phase 0 is read-only.** Run it, fill in the table, and agree with the
  user on one environment, if any. None is a fine outcome.
- **One environment, and the user says yes first.** Giving it a second
  replica also replaces its running container (the new one starts first).
- **Hands off the other apps:** nothing else is redeployed, restarted or
  edited.
- Commands run as root on prd1-tor (`ssh prd1-tor`, then `sudo -i`), with
  the `docktrine` CLI and the `api` helper (`$A`, `$KEY`) from the
  [load balancer runbook](lb-migration-prd1-tor.md#before-the-day), unless
  they say "on the node". `<app>`, `<env>` and `vX.Y.Z` are placeholders.

## What has to be true first

| What | Check | If not |
| --- | --- | --- |
| Apps go through the load balancer | `docktrine lb status`: `Router: lb`, mode live | the [load balancer runbook](lb-migration-prd1-tor.md), to its end |
| **Two nodes on the private network, not counting prd1-tor** | `docktrine network status`: two nodes `up`, neither intermittent | the [WireGuard runbook](wireguard-prd1-tor.md), and a second machine |
| Both can run the image | `uname -m` on each: the same, or a multi-platform image | pick nodes that match |

**prd1-tor itself doesn't count.** It's the network's hub, so as a node
added over SSH it can't join, and Docktrine refuses a replica there (`not
on the network`). An environment that runs on prd1-tor today, as
`notes/dev` does, would *move* to two other nodes: phase 2, path B.

## Phase 0: survey (read-only)

The list, from what each environment last deployed. It works on any
version of Docktrine, and prints no secrets:

```sh
api $A/apps | jq -r '
  .[] | select(.environment.is_preview | not)
  | .environment as $e | (.latest_deployment.spec // {}) as $s
  | [ "\($e.app)/\($e.name)", $e.server,
      (if $s.source then "git stack" elif $s.compose then "compose" else "image" end),
      ([ (if $s.volumes then "volumes" else empty end),
         (if ($e.adoption.volumes // []) != [] then "imported volumes" else empty end),
         (if ($s.compose // "") | test("(?m)^\\s+volumes:") then "compose volumes" else empty end),
         (if $s.backup then "backup" else empty end),
         (if $s.publish then "publish" else empty end),
         (if $s.hostnames and ($s.healthcheck | not) then "no healthcheck" else empty end)
       ] | if . == [] then "-" else join(", ") end) ] | @tsv'
```

The last column is what stands in the way; `-` is a candidate. `volumes`,
`compose volumes` and `imported volumes` mean it keeps data: leave those
(a compose file that only mounts its own files `:ro` is the exception).
`no healthcheck` and `publish` can be fixed in `docktrine.yaml`.

Then what the list can't see. On each candidate's node, for its
containers only:

```sh
docker inspect --format '{{.Name}}{{range .Mounts}} {{.Type}}:{{.Destination}} rw={{.RW}}{{end}}' <container>
docker diff <container> | head -30      # files it has written inside itself
```

- **A mount the list didn't show** is a `VOLUME` in the image: it keeps
  data, and Docktrine doesn't refuse it. Not a candidate.
- **Files it wrote** other than caches, PID files and generated config: the
  same.
- **Ask the user:** does it keep sessions in memory (then `http.sticky:
  cookie`)? Run scheduled jobs or a worker (each replica would run them)?
  Migrate a database when it starts (two would race)?
- **What it talks to:** a database or API by a container name on its own
  node isn't there on another one. It needs an address both nodes reach.
- **The health path** answers 200 without a login:
  `docktrine routes test https://<hostname>/` for the route, then `curl -s
  -o /dev/null -w '%{http_code}\n' https://<hostname><path>`.

| Environment | Node | In the way | Candidate? |
| --- | --- | --- | --- |
| *(filled in during the session)* | | | |

Expect few. Databases, Gitea, Kimai and n8n keep data, and so does any
stack with its database inside it. The ones that qualify are front ends
and APIs whose data is elsewhere. With no candidate, or only one node, stop
here.

## Phase 1: upgrade Docktrine

```sh
docktrine lb history | head -2           # write down the HASH
curl -fsSL https://github.com/Zeptile/docktrine/releases/download/vX.Y.Z/install.sh | bash -s -- --upgrade vX.Y.Z
docker cp docktrine:/app/cli/docktrine-linux-amd64 /usr/local/bin/docktrine
```

The gateway restarts on its new image: new connections are refused for a
fraction of a second (0.2 s in the rehearsal), and open WebSockets
reconnect.

**Check:** nothing changed for the apps.

```sh
docktrine version                        # vX.Y.Z on both lines
docktrine lb history | head -2           # the same version and HASH: no new load
docktrine status --all                   # every environment with 1 replica
docktrine alerts
```

**Way back:** the installer's rollback (it printed the backup it took).

Now ask Docktrine itself about the candidate. This changes nothing:

```sh
docktrine scale <env> 2 --app <app> --dry-run
```

It prints where each replica would run, or the reason it can't.

## Phase 2: the second replica

If the survey said `no healthcheck` or `publish`, fix that first in
`docktrine.yaml` as its own deploy with one replica, and leave it a day.

### A. It runs on a node on the private network

```sh
docktrine scale <env> 2 --app <app>
```

The replica on the other node starts first and joins once it's healthy;
then the running one is drained and replaced. The route changes with one
config load, which can cut a connection that's just being made (0 to 4 in
the rehearsals, at 200 new ones a second).

**Way back:** `docktrine scale <env> 1 --app <app>`. The second replica is
drained and removed, and the route goes back to exactly what it was.

### B. It runs on prd1-tor itself

Name the two nodes; the replica on prd1-tor stops last, once both serve:

```sh
docktrine scale <env> 2 --app <app> --nodes <node1>,<node2> --dry-run
docktrine scale <env> 2 --app <app> --nodes <node1>,<node2>
```

**Way back:** `docktrine rollback <env> --app <app>`, or deploy with `node:
prd1-tor` in `docktrine.yaml`. The container on prd1-tor starts first, then
the two replicas stop. (`scale <env> 1` would keep it on the first of the
two nodes.)

### The check, either way

```sh
docktrine status --all                   # <app>: 2/2, both replicas running and healthy
docktrine lb history | head -3           # one or two new loads, accepted
docktrine alerts                         # none
for i in $(seq 20); do curl -s -o /dev/null -w '%{http_code} ' https://<hostname>/; done; echo
```

and in the browser: log in and click around, since each request may reach
the other replica.

**Then make it last.** Put `replicas: 2` (and for path B, `nodes:` instead
of `node:`) in the app's `docktrine.yaml` and commit it. Without it the
next deploy goes back to one.

## Phase 3: prove it (optional)

With the user's yes, stop one replica by hand, on its node:

```sh
docker stop <container>                  # e.g. <app>-<env>-12
```

The gateway stops using it within about 5 seconds. Until then a few
requests to it answer 502 or 504 (9 in the rehearsal, at 200 requests a
second): the node's ingress is up and answers for a container that isn't
there. A whole node going away doesn't cost those. `docktrine alerts` shows
`replica-down` and `replicas-short` one to three minutes later. Then
`docker start <container>`: it's healthy again within seconds, and the
alerts resolve a minute or two later.

## If something goes wrong

| What | Do |
| --- | --- |
| The scale fails | Nothing to undo: it rolls back by itself, and its log says which replica and why (the image's platform, the health path, a database it can't reach from the other node). |
| `scale` says `not on the network` | That node isn't on WireGuard, or it's prd1-tor: path B. |
| Users are logged out at random | Sessions live in each replica's memory: scale back to 1, then add `http: { sticky: cookie }` before trying again. |
| `replicas-short` right after | `docktrine status --all` names the replica and its node; `docktrine logs` reads the first node's only, so use `docker logs` on the other. |
| Anything else | Scale back to 1 first, look afterwards. |

## Rehearsal

Run on 2026-12-15 on the laptop with
[`lb/bench/failover.sh`](../../lb/bench/failover.sh)'s gateway and three
nodes (`docker:dind`, joined over WireGuard), images built here with fake
tags: v0.2.98 from `milestone/lb`, before phase 4, and v0.2.99 from this
branch. A client on the laptop sent 200 requests a second, each on a new
connection.

- **Upgrade,** with six one-replica environments (image apps with and
  without volumes, a published port, a compose stack, Postgres on a TCP
  route) and a custom route with two backends: every app container the same
  (ID and start time), the routes, iptables rules and listening ports
  identical, the load balancer on the same version 9 and hash
  `8c9213615293`, no new load. The API gained `replicas: 1` and one
  `replica_list` entry per environment, and nothing else. 40 of 9,606
  requests failed while the gateway's own containers restarted.
- **Survey:** the command listed `volumes`, `compose volumes`, `publish`,
  `no healthcheck` and `-` where they belonged, and `scale --dry-run`
  refused the same ones with its reasons. A bare `postgres:16-alpine` was
  `-` and passed the dry run; `docker inspect` showed its volume.
- **Path A** (22 s): 0 of 4,195 requests failed, `2/2`. Back to one (13
  s): 0 of 2,639, and the same config hash as before, `8c9213615293`.
- **A replica stopped by hand:** 9 of 14,480 failed (5 × 502, 4 × 504 after
  3 s), then none. The alerts came after 139 s.
- **Path B,** the gateway added as its own SSH node like prd1-tor: a plain
  `scale 2` was refused (`not on the network`); with `--nodes` 4 of 3,864
  failed the first time, at the config load, and 0 of 3,830 the second. The
  way back was **refused** at first, because the scheduler wanted every
  node on the network, even for one replica. Fixed in the same pull
  request: then the rollback lost 0 of 2,228, the deploy with `node:` 1 of
  8,012, and both gave the first config hash again.
- **Not rehearsed:** an app with real sessions or a database elsewhere,
  nodes of different platforms, and a node at home behind NAT (phase 2
  tested the network part).
