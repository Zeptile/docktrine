# Container security: progress

<!-- claude-steps: milestone=container-security -->

Limits on what an app's container can do to its node, and a way to see and
act on it. The design is in [container-security.md](container-security.md);
this is the order to build it in. One pull request per step, in order, except
that neighbouring steps tagged `parallel` can run at the same time. The steps
without the tag are there to separate the groups: each needs the group before
it, and the next one needs it.

## Scope

- **In:** security profiles for apps and stacks, a minimum per node, a safe
  way to move an app to a stricter one; a filtered Docker socket for the
  ingress; closing the node's own ports to containers; gVisor for apps that
  want it; the gateway's load balancer and Docktrine's handling of other
  people's files; checks of the gateway, nodes and running containers;
  quarantine. Each in the API, CLI, MCP and UI.
- **Out:** user namespaces, runtime detection, outbound rules, default memory
  limits, taking the Docker socket from Docktrine itself. The design says why.
- **After the run, by hand:** the release, and turning things on for live
  nodes.

## Decisions

Change one only with the reason in the notes.

- **Upgrades change nothing that runs.** Existing environments keep Docker's
  settings and existing nodes their minimum; new ones get `default`.
- **Three profiles,** `docker`, `default` and `strict`, not a page of
  switches. Adjustments are few and named.
- **Going below a node's minimum is host access,** with the permission,
  confirmation and audit that exist.
- **The socket filter is ours,** a mode of the agent's image, so nodes run
  no new third-party image. Unknown requests are refused.
- **Report before closing** the node's ports, as isolation does.
- **Unknown is never shown as fine.**
- **Quarantine is a person's decision.** Docktrine only suggests it.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; for the UI,
  `npm test` and `npm run build` in `web`, and Playwright on the changed
  screens in light, dark and phone width.
- Test what must be refused as well as what must pass, against real
  containers: read the limits from inside (`/proc/self/status`, a write, a
  connection), not only from `docker inspect`.
- Node and firewall work is tested on throwaway nodes, never on this
  machine's own Docker or firewall.
- No exploit code. Tests check that a limit holds, not that a bug works.
- Never touch the live gateway, its nodes or their apps, even to look. This
  shell's `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY` point at them, and so
  do the Docktrine MCP tools: run test CLIs with
  `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- This repository is public: no real server, app or hostname. A weakness
  found on the way goes to the user, not into code comments, notes or pull
  requests. Describe a change by what it does, not by what was possible
  before it.
- A new API endpoint comes with its permission check, audit event, tests and
  `./swagger-gen.sh`, and its CLI command and MCP tool in the same step.
- User docs change in the step that changes the behaviour. This isn't a
  roadmap milestone: leave `docs/roadmap.md` and `docs/roadmap/` alone.

## Working side by side

Up to four sessions share this machine. For the steps tagged `parallel`:

- **Names and ports:** put the step's number in the name of every container,
  network, volume and image tag you make, and add it to the usual ports
  (step 4: API on 4003, Vite on 5182). Remove only what carries your number.
  The `docktrine` network and `docktrine-*` containers have fixed names, so
  run a whole Docktrine only inside a throwaway `docker:dind` node.
- **One test bed at a time:** `lb/bench/failover.sh` and the smoke tests have
  fixed names and addresses. Before one, `mkdir /tmp/docktrine-bed.lock` and
  put your step's number in it; if it exists, do something else and try
  again. Remove it when the bed is down. Only take over a lock whose step is
  ticked.
- **Never boot systemd in a privileged container** here: it takes over the
  screen. Use `docker:dind`.
- **Shared files:** put new code in files of its own, and keep edits to
  `manifest.go`, `database.go`, the MCP and CLI registrations and the agent's
  `main.go` to a few lines. In a conflict there, keep both sides. Never merge
  generated API docs by hand: run `./swagger-gen.sh` again.
- **Stay in your part:** what a neighbour is building isn't there yet. Don't
  build a stand-in; say in the notes what's to be joined up, and the next step
  without the tag does it.

## Try it

- [x] **1. Try the design on throwaway nodes.** Run about fifteen common images (nginx, Postgres, Redis, Node, a PHP app, one that uses `sudo`) under `default` and `strict`, and settle the table. List the Docker requests Traefik makes, at start and when containers change. See which of the node's ports a container reaches with ufw, firewalld and neither. Results go in the design; no product code. [Design](container-security.md#profiles)
  - Results are in the design: "Tried on real images", what Traefik asks, and
    the table of node ports. No product code.
  - Changed there: `strict` has 1024 processes, not 512. New `user:`
    under `security:`; without it `strict` refuses an image whose user is root.
    `cap_add` only goes with root.
  - Step 2: `writable` needs `mode=1777`, or the app's user can't write.
  - Steps 3 and 7: the ingress runs read-only without capabilities. Two
    Traefiks on one Docker see each other's labels: use other router names in
    tests, or both drop the route.
  - Step 5: a file capability with the effective flag, outside what the
    container has, stops the binary from starting.
  - Steps 4 and 9: bridges with their own name, DNS from `docker0`, and an app
    calling its own network's published port.
  - Step 11: a health check passes while the app can't write to its volume.
  - Step 13: here `docker info` and `docker inspect` name an AppArmor profile,
    yet the process is `unconfined`: read `/proc/<pid>/attr/apparmor/current`.
  - Not tried: amd64, the closing chain over IPv6, SELinux, AppArmor enforcing, Docker's nftables backend.
  - Test bed: Alpine's firewalld is built without iptables, and Docker won't
    start beside it until `COMMANDS` in its `config/__init__.py` has the paths.
    Remove images as you go: these trials took 7 GB.

## First parts, each on its own

- [x] **2. Profiles for single-image apps.** `security:` in the manifest, stored with the environment and each deployment, applied to new containers, replicas, previews, rollbacks and restores. `cap_add` limited to Docker's default set. New environments get `default`, existing ones `docker`. The UI's and API's form for a plain container uses `default` too. [Design](container-security.md#profiles) <!-- step: parallel -->
  - **Notes (step 2):**
    - `security:` is in `internal/manifest/security.go` (keys, checks), applied by `internal/deploy/security.go` (`withSecurity` picks the profile at the start of a deploy, `applySecurity` sets the container's limits). User docs: `docs/manifest.md`, "Security profiles".
    - Decision, also in the design: a deploy without `security:` keeps the environment's profile and adjustments; it doesn't fall back. Only a deploy through `StartFile` (CLI, API, UI form) that succeeds changes the environment's; rollback, restore, scale and update run with the recorded one. An environment where nothing succeeded yet counts as new.
    - `environments.security` is the setting; what runs is the current deployment's `spec.security`. They differ after a rollback: screens and checks (14, 16) should read the deployment's.
    - Specs from before profiles have none in the database; reading them fills in `docker` (`FillSecurity`), for backups too.
    - Step 8: `security:` on a compose app is refused in `validateSecurity`, and `withSecurity` and `FillSecurity` skip stacks. New stack environments are therefore stored as `docker`: give them `default` there. Imports pass no profile and get `docker`; keep that.
    - Step 8: `ContainerHostAccess` (who may open a shell) now allows added capabilities from Docker's own set. `composeHostAccess` still counts any `cap_add` as host access.
    - Step 11: `try` can use `startOptions`; keeping the profile means writing `environments.security`, which only `SetDeployedFile` does now. Strict refuses a root image after the pull (`checkImageUser`), so preflight doesn't say it yet. Imports (`docker`) will be below a new node's minimum.
    - Step 12: `sandbox` is refused as an unknown key until it's in `Security` and `securityKeys`.
    - The plain container form (`POST /containers/create`) always gets `default`, with no way to choose. The web UI has no screen that calls it.
    - Test bed: a static API binary run inside `docker:dind`, with a second dind's socket shared through a volume as `unix:///...`, gives two nodes without SSH or WireGuard. busybox drops setuid itself: test that with a small C program.
    - Not tried: amd64, an actual lost-node replacement by the keeper (it calls the same `deployImage` with the recorded spec). No CHANGELOG entry yet.
    - CI: `install-cli (windows-11-arm)` hung once in `scripts/test-cli-mintty.exp`, at the hidden login prompt before the Ctrl-C check, until the 20-minute limit. Unrelated to this step; it passed on a rerun (`gh run rerun <id> --failed`) with no code change.
- [x] **3. A filtered socket for the ingress.** The filter as a mode of the agent's image, its container, and the switch when the ingress is installed or updated. Tested with a real Traefik: apps come, go and are replaced, the filter restarts, and every other method and path is refused. [Design](container-security.md#the-ingress-and-docker) <!-- step: parallel -->
  - **Notes (step 3):**
    - The filter is `docktrine-wg socket` (`wg/socket.go`), run as `docktrine-socket` by `InstallIngress` (`internal/deploy/ingresssocket.go`). The ingress mounts the volume `docktrine-socket` and now runs read-only, without capabilities, with no new privileges: step 7 has nothing left to do on either.
    - Beyond the design: `events` passes on only start, die and health changes, cut down (an exec's event has its command in it). Query options are checked too. A refused request is a line in `docker logs docktrine-socket`: look there first when bumping Traefik.
    - Each ingress install replaces the filter; if the new one doesn't answer, the old one is put back and the ingress isn't touched. Upgrading Docktrine alone doesn't update a node's filter, and nothing says so.
    - Node health has `ingress_socket` (filtered, direct, stopped, unknown), `ingress_port` and `ingress_bind`; the Nodes page, `nodes health`, MCP and the deploy preflight (stopped only) use them. Steps 13 and 14 can use `deploy.InspectIngress`.
    - `docktrine nodes ingress <node>` without flags still means port 8880 on every address (or the private one), not "as it is now". `nodes health` prints the full command; the UI form starts from the current values.
    - Every node with an ingress now needs the agent's image for its architecture, on the private network or not. An arm64 node can't install the ingress from a release without arm64 images (the old one keeps running). For the release and step 18.
    - `wg/socket-test.sh` (about a minute, own dind node, in CI's `wg` job) tests it with a real Traefik, a reboot included. Not tried: amd64 here, SELinux, a node over SSH.
    - Trap: the image declares a volume, so any other mode of it run as a container leaves an anonymous one unless something is mounted at `/var/lib/docktrine-wg`.
    - Trap: busybox `nc` closes its sending side at the end of its input, which cancels the request in a Go server: hold stdin open.
    - Trap: `XDG_CONFIG_HOME` is set in this shell, so `HOME=` alone doesn't keep a test CLI off the real login. Set both, or `docktrine login` changes the user's current server.
- [x] **4. Who connects to the node.** The report, on the sampling that isolation uses: which app reached which of the node's ports, and the `host_ports:` lines that would declare it. Nothing is blocked yet. [Design](container-security.md#reaching-the-node-itself) <!-- step: parallel -->
  - **Notes (step 4):**
    - The report is `docktrine nodes host-ports <node>`, `GET /nodes/:name/host-ports`, MCP `host_ports_report`, and "The node's own ports" in the Network page's node drawer. The agent part is `wg/samplenode.go` (`docktrine-wg sample` now also prints `node`), the report `internal/nodeports`. Step 9 can add its switch as `on|off` and a PUT on the same names, like isolation.
    - It records in `INPUT`, after the host's firewall, with conntrack's direction telling who opened a connection. So once step 9 drops something, the report no longer shows it: to list what was refused, step 9 needs a count or set of its own in the dropping chain.
    - `host_ports:` isn't in the manifest yet (this step has no parser for it). CLI, UI, MCP and docs/network.md say "not in docktrine.yaml yet": step 9 must take those words out. The lines are per environment; a stack's aren't split by service.
    - Listed too, with no lines: containers that aren't an app's, addresses no container has, and Docktrine's own containers (`own`). Closing the ports cuts the first two off with no way to declare them.
    - For step 9: an app on the gateway machine that opens a public hostname served there reaches the load balancer through `INPUT` (443/tcp in the report). And `br-+` also matches a bridge of the user's own, such as `br-lan`: the chain should go by Docker's networks, or say so.
    - Private services' addresses are left out of the report (redirected on the gateway). Only unit-tested; so is "agent too old", beyond a stand-in agent. Real ufw and firewalld weren't tried, only an iptables DROP.
    - UDP counts if the node has the port bound, answered or not. A container sharing another's network (`network_mode: service:x`) shows as that other one.
    - `wg/node-ports-test.sh` (about 40 s, own dind node, in CI's `wg` job) tests it with real containers, IPv6 and link-local included.
    - Trap: nft 1.1.3 aborts listing a set whose concatenation has an `ifname`, and prints garbage for `iface_index`. The sets have addresses only.
    - Trap: busybox `nc -u -l -l` exits; use `udpsvd` for a UDP listener.
- [x] **5. The load balancer with the least it needs.** One capability, for ports 80 and 443, a read-only filesystem and no new privileges, on the host's network as today. Keeps the certificates and saved config of an existing install, and goes back to the old container if the new one doesn't serve. `lb/smoke-test.sh` runs with these limits, HTTP/3, TCP and UDP routes and the firewall included. [Design](container-security.md#the-gateway) <!-- step: parallel -->
  - **Notes (step 5):**
    - The container's settings and how it's replaced are in `internal/lb/gateway/swap.go` (`hostConfig`, `limited`, `swap`, `settle`). `lb/smoke-test.sh` repeats the limits by hand: change both.
    - It stays root with `NET_BIND_SERVICE`. A container without these limits is replaced even when the image is the same, so upgrading Docktrine is enough. A swap took 0.5 to 1 second.
    - `/tmp` is an anonymous volume, not a tmpfs: Coraza refuses the whole config if it can't write there, and writes uploads to it. On disk, so it doesn't use the gateway's memory. Remove the container with `docker rm -fv`, or that volume stays.
    - "Serves" means: the saved config is resumed, and ports 80, 443 and each hostname that did a TLS handshake before the swap do so again, within 30 seconds. Checked through `host.docker.internal`, like the certificate checks: where Docktrine can't reach 443, only the saved config counts.
    - If it doesn't serve, the old container is put back under the same name. `lb status` and a `lb-instance` warning say why, and Docktrine tries again only after its own restart. Then the gateway runs an older image without the limits: steps 13 and 14 can use `limited()`, or show `Runtime.Kept()`.
    - For the changelog: about a second without visitors at the upgrade, and what happens if the new container doesn't serve.
    - `lb/test-gateway.sh` has phases (`DOCKTRINE_LB_TEST_ONLY=swap|main|tcp-tls|backups`), which can run side by side with a `DOCKTRINE_LB_TEST_NAME` each: about 50 seconds instead of 2 minutes.
    - Not tried: amd64 here (CI does), SELinux, and an upgrade of a whole install with the installer; for step 18.
    - Trap: Docker lets every user bind low ports in a bridge network, so a missing capability only shows on the host's network, or with `--sysctl net.ipv4.ip_unprivileged_port_start=1024`.
    - Trap: `curl` images here have no HTTP/3. A second Caddy with `"versions": ["3"]` is the client.
- [x] **6. Other people's files, handled apart.** Git clones and `docker compose config` run as a user of their own inside Docktrine's container, which can't read `data/`, the SSH keys or the Docker socket. Private repositories still clone, upgrades keep working, and a test tries each of those reads from there. [Design](container-security.md#the-gateway) <!-- step: parallel -->
  - **Notes (step 6):**
    - `internal/deploy/apart.go` is all of it: git and `docker compose config` run as `docktrine-files` (uid/gid 64206, added in the Dockerfile). Use `gitCommand` and `composeConfigCommand` for anything new that reads a stack as written, `writeShared` for files that user must read.
    - Only when Docktrine is root and that user exists. Elsewhere (dev, Windows) they run as before; root without the user logs a warning.
    - **For step 7:** if Docktrine's own container loses capabilities, it still needs `SETUID`, `SETGID`, `CHOWN`, `KILL` and `DAC_OVERRIDE`. Without the first two, every stack deploy fails.
    - The checkout is lent to the user while git runs, then taken back by root from the top down, before anything follows a path in it.
    - Pasted compose files now deploy from the resolved file too, as stacks from Git did. `pull`, `build` and `up` stay root's, since they need Docker and the registries' logins; build contexts are sent by root. Checked on an upgrade: redeploying didn't recreate the containers.
    - `HOME` stays `/root` for `compose config`: `~` and `${HOME}` in volumes expand to it, and changing it would move apps' data. Git gets `/var/empty`, so a `.gitconfig` or `.netrc` someone mounted in `/root` is no longer read.
    - Private repositories: only a login in the URL ever worked, and still does. Git gets it from its environment, through a credential helper for that host.
    - At start `KeepFilesApart` takes `data/` from "others" and warns about what that user can still read. `/ssh` is mounted read-only, so a loose key there can only be warned about; the installer now closes the directory, on upgrades too. Release notes should say both. Step 13 can reuse `readableBy`.
    - Trap: once Go starts a command as another user, the kernel closes Docktrine's own `/proc/1/environ` even to root without `SYS_PTRACE`.
    - `scripts/test-files-apart.sh [IMAGE]` (seconds, in CI's `image` job) tries the reads from inside git and compose themselves, with a run as root as the control.

## Everything Docktrine starts

- [x] **7. Docktrine's own containers.** What's left after the ingress and the load balancer. The least each needs: agent, registry, scanner, helpers, and the compose files of `deploy/` and the server installer. A test fails when a new `ContainerCreate` doesn't state its limits. Setup commands keep the socket, which is what they're for.
  - **Notes (step 7):**
    - Each container's limits, with the reasons, are a table in the [design](container-security.md#docktrines-own-containers). In code: `internal/limits` (`Least`, `Writable`, `Helper`, `Elsewhere`; `Are` reads them back, for step 14). `limits_test.go` fails for a `ContainerCreate` whose `HostConfig` isn't a direct call to it, for a `docker run` in the installers without limits, and when the two compose files differ from the list there.
    - "Registry" has no container: it's part of Docktrine. Docktrine's own keeps a writable filesystem.
    - It also needs `FOWNER`, which step 6's list lacks: `data/` may belong to another user, and closing it is a chmod.
    - **Existing installs keep their compose file.** The installer's upgrade says so and `deploy/README.md` has the lines: for the release notes, and a check for step 13 (`CapBnd` in `/proc/1/status` is `eb` with the limits).
    - Agents get their limits when they're replaced for a new image, not before: every release does that. A wireguard-go node's tunnel drops for some seconds then, as at any upgrade.
    - A helper that handles files says which capabilities it needs in its `runHelper` call (`readsFiles`, `removesFiles`, `restoresFiles`).
    - Tests: `TestHelperLimits` (`DOCKTRINE_HELPERS_TEST=1`) and `TestAgentLimits` (in `wg/node-ports-test.sh`) read them from inside, both in CI.
    - Not tried: a host with iptables-legacy rules (none here; `strace` shows it needs `NET_RAW`), firewalld over D-Bus, SELinux, amd64, and a whole `--migrate-npm`, whose helper has limits too: for step 18.
    - Trap: `internal/managed` with Docker in memory: files count against each database's memory limit, so `snapshot*`, `S3_down`, `S3_hangs` and some `restore_*` fail there, with or without this step. On arm64 build `dbtools` and set `DOCKTRINE_DBTOOLS_IMAGE`.
    - Found, from before this step: on this machine's Docker, `import_from_another_node` waits forever after its source is killed. `node.Pipe` reads an attached stream that never ends.
    - Trap: in `docker:dind` containers get no AppArmor profile, so Ubuntu's own for `/usr/bin/wg` applies there and `wg syncconf` can't read the agent's config. `wg/node-ports-test.sh` moves the binary; a real node has Docker's profile.
    - Trap: busybox's tar gives a restored symlink to root, with any capabilities, as before.

## On top of the first parts

- [x] **8. Profiles for stacks.** The same through the compose override, per service. Mind the merges: lists add up, `pids_limit` and `deploy.resources.limits.pids` must agree, and a capability both dropped and added. The host access check runs on the file as written, before the override. Imported and adopted stacks keep `docker`. [Design](container-security.md#profiles) <!-- step: parallel -->
  - **Notes (step 8):**
    - `internal/deploy/stacksecurity.go` is all of it: `secureStack` limits each service, `checkStackUsers` refuses root images under strict (after pull and build). `Security.Services` and `ForService(name)` in the manifest: always read a stack's settings through `ForService`.
    - **Not in the override file, on purpose** (design updated): it edits the stack as compose resolved it, override included. An override can't undo a `cap_drop` and doesn't reach services from `include:`. Host access is still checked on the file as written.
    - `services:` entries replace the stack's adjustments; only a missing profile is inherited. A stack-wide `user` doesn't replace one in the compose file, one under `services:` does.
    - **Step 11:** `secureService` returns `looser`, what the compose file asks for beyond the profile (more capabilities, privileged, new privileges, more processes). Today it stays and is logged. Below a node's minimum it has to count as host access; it's only known in `deployCompose`, not in `start`. `cap_add` given in `security:` isn't in it.
    - **Step 14:** the profile alone doesn't say what a stack's container should have: the file may be stricter or looser. Compare with the resolved service, or treat only "looser than both" as a finding.
    - Permission change: in compose files, `cap_add` of Docker's own set and `no-new-privileges` (on) no longer need `apps.deploy_host`. For the release notes.
    - New stack environments get `default`, existing, imported and adopted ones keep `docker`; `FillSecurity` now fills in stacks too. On `docker`, a redeploy doesn't replace containers.
    - Trap: compose refuses `pids_limit` next to `deploy.resources.limits` without the same `pids`, also when `pids` isn't there at all.
    - Trap: configs and secrets with `content:` or `environment:` can't go in a read-only container, and compose says so only after stopping the old one. Strict refuses them first. Preflight says neither this nor the root image yet.
    - `scripts/test-stack-security.sh [IMAGE]` (a minute, own dind node, in CI's `image` job) deploys through the API and reads limits from inside. Not tried: a Git stack with a profile (same code), a real Portainer import, replicas of a stack, amd64 locally.
- [x] **9. Closing the node's ports.** `host_ports:`, the agent's chains for IPv4 and IPv6, metadata addresses, and the switch per node with its check and automatic way back. Tested with ufw, firewalld and neither, with isolation on and off, private services, managed databases, an agent that restarts, and the machine Docktrine runs on. [Design](container-security.md#reaching-the-node-itself) <!-- step: parallel -->
  - **Notes (step 9):**
    - **What:** `host_ports:` in docktrine.yaml, `servers.ports_closed`, `PUT /nodes/:name/host-ports` (audit `server.host_ports`), `docktrine nodes host-ports <node> close|open`, MCP `set_host_ports`, and the switch in the node's drawer. Chains: `internal/wgnet/nodeports.go`; agent: `wg/nodeports.go`; switch, checks and way back: `internal/wgnet/hub/nodeports.go`.
    - **Starts closed** only on a node that joins over the network with no other containers on it. All others, and the machine Docktrine runs on, start open.
    - **Trial:** the agent writes down a 90 s deadline before it touches the firewall, and opens by itself when no config without the deadline follows, also after a restart. If Docktrine can't reach the node, the request itself answers only after about 150 s (SSH timeouts); the node is open well before that.
    - **Design changed** (container-security.md updated): DNS passes from every Docker bridge but only to the node's own resolver address; ICMP passes; the load balancer's public ports stay open on the gateway; `br-*` bridges that aren't Docker's are left out; metadata is a list of exact addresses, port 53 excepted, and can't be declared.
    - **Left out on Docktrine's machine:** every network its own container is on, with whatever else is there. The report names them.
    - **For quarantine (step 10):** the chains hang off `INPUT` and `DOCKER-USER` (else `FORWARD`) with the prefix `DOCKTRINE-WG-`; `down` and the agent's sync remove any chain with that prefix that isn't in the config, so another chain has to go through the config too.
    - **Test trap:** busybox `udpsvd` answers from the bridge's address whatever was dialed, so UDP tests dial the bridge's address. ufw by itself refuses a port published on the client's own network.
    - **Tests:** `wg/close-ports-test.sh IMAGE` (three nodes at once, about 50 s, in CI). A whole gateway and node were rehearsed by hand, not in a script.
    - **Not tried:** a cloud's real metadata service (a stand-in at 169.254.169.254 was), Nginx Proxy Manager behind a closed gateway, leaving the network with the ports closed (unit test only), Docker older than 29. Docker's nftables backend was tried by hand only.
    - **Not in this repo:** the `docktrine` skill doesn't know `host_ports:` yet. The docs screenshot of the node drawer (network-node-*.png) is from before the switch.
- [x] **10. Quarantine.** Put in, look at and lift, for apps, stacks and replicas on several nodes. The scheduler, deploys, restarts and prunes respect it, also after Docktrine or the node restarts. A node that's unreachable halfway is said, and finished when it's back. [Design](container-security.md#quarantine) <!-- step: parallel -->
  - **Notes (step 10):**
    - Quarantine is desired state in the database (`quarantines`, `quarantine_nodes`), made true by `settle` in `internal/deploy/quarantine.go`: on request, after a deploy it cut short, at startup and every 30 s. States: on, deploying (a clean deploy is lifting it), lifting (waits for nodes). `Environment.Quarantined()` is false while lifting.
    - Differs from the first design, which is updated: containers are paused first and then leave their networks; restart policy is set to `no` meanwhile; every backup and restore is refused; destroying needs `quarantined=true`. Lifting is `how: deploy` (removes them without running) or `resume`.
    - New work on an environment must go through `claim` or `start`, which refuse a quarantined one. The per-environment quarantine lock is taken before `d.mu`. `Destroy` has a 4th parameter. Routes are turned off in `PrepareRoutes`, not in the stored rows.
    - Docker traps: `ContainerStop` on a paused container lets it run; an orderly dockerd shutdown unpauses it for its stop timeout (without a network); after a restart it's `exited`, memory gone.
    - Step 14: a held container has restart policy `no`, no networks, and is paused or exited. That isn't a finding.
    - Steps 15-17: `GET/POST /api/apps/:app/:env/quarantine` and `POST .../lift`; `environment.quarantine` has the state. No screens yet, only audit labels. `replica_list` keeps the last state from before (running/healthy) during a quarantine: show quarantine instead, as the CLI's `status` does.
    - Step 9: a host-network container can't leave its network, so it's only paused: its port stays open but nothing answers. Nothing else to join up.
    - Tests: `scripts/test-quarantine.sh IMAGE` (API, about 70 s) and `DOCKTRINE_QUARANTINE_TEST=1 go test ./internal/deploy -run TestQuarantineNodes` (two nodes, one goes away), both added to CI's image job. NPM's own proxy hosts are only covered by unit tests, not a real NPM.

## Minimums

- [x] **11. Minimums and trying a stricter profile.** For apps and stacks. A minimum per node with its permission, confirmation and audit; the list of environments below it; preflight says it before a deploy does. `security try` with the watch, the way back and readable reasons. [Design](container-security.md#a-nodes-minimum)
    - The design now says what it left open (what counts as below, keeper, lowering, the ways a try ends). `internal/deploy/minimum.go` judges, `trial.go` runs a try, `trialcheck.go` looks before it, `trialreasons.go` reads logs.
    - `cap_add`, `pids` and what a compose file sets looser count as below; `user` and `writable` don't. A compose file is judged in the deploy, before the node changes, and recorded in `deployments.beyond` (`GetDeploymentBeyond`; step 14 can use it). Without the record the lists say `unknown`.
    - A spec without `security` counts as `docker` here. New nodes, test fixtures included, have `default` as minimum, so tests that deploy or place such specs need a profile.
    - The environment's `security` changes only when a try is kept, and a try that was put back leaves its deployment `failed`, or rollback would pick it.
    - Step 12: `Security.Describe()` tells two settings apart in a try, and `beyondProfile` decides what's below. Add `sandbox` to both.
    - Steps 15 to 17: no screens yet but the launch form's preflight check. There's `GET/PUT /nodes/:name/minimum` (`?profile=` previews another), `GET /apps/:app/:env/security` and `POST .../security/try` (409 with the plan). `trial.reasons[].add` is the line for `docktrine.yaml`; a kept try can have reasons too.
    - The `docktrine` skill doesn't know `security` or `nodes minimum` yet.
    - `scripts/test-security-try.sh IMAGE [case...]` (two to three minutes, in CI's image job) runs its cases side by side, restarting Docktrine once in between. Not tried: a try on several real nodes, or with a node away (unit tests only), and amd64.

## Checks and the sandbox

- [x] **12. gVisor.** `sandbox: gvisor`, the installer's option, preflight and placement. Tested with a web app, a stack and an image that doesn't run on it. [Design](container-security.md#sandbox) <!-- step: parallel -->
  - **Notes (step 12):**
    - `internal/deploy/sandbox.go` has nearly all of it; the installer's part is `install_gvisor` in `scripts/install-node.sh` (version and SHA-512 pinned at the top; nobody updates them automatically).
    - The design didn't cover DNS: gVisor can't reach Docker's on 127.0.0.11. Each environment with something in gVisor has a container `docktrine-<app>-<env>-resolver` (`docktrine-wg names`, `wg/names.go`), label `docktrine.role=resolver`, at one of the last addresses of the environment's network. `resolv.conf` is one file of the volume `docktrine-resolver` (needs Docker 26).
    - gVisor only sees networks a container starts with, and refuses `docker update` while paused, even of the restart policy. So lifting a quarantine with `resume` restarts it, and isolation off lists the app under `redeploy`. A sandboxed container with a restart policy that a person paused by hand can't be quarantined completely until it's unpaused.
    - `sandbox` isn't in `beyondProfile`, against step 11's note: it never gives more, and a minimum is about the profile. `security try` refuses to take an app out of gVisor.
    - A service under `services` keeps the stack's sandbox unless it says `none`, unlike `user` or `pids`.
    - Step 13: `cli.Info().Runtimes["runsc"]` says whether a node has gVisor (`sandboxMissing`); its path has the version, `/usr/local/lib/gvisor/<version>/runsc`. Nothing shows this per node yet, only preflight. The scheduler's answers are cached for a minute.
    - Step 14: the resolver is Docktrine's own. In gVisor, `HostConfig.Runtime` is `runsc` and there's one extra read-only mount, on `/etc/resolv.conf`.
    - Steps 15-17: preflight has a check `sandbox`, `stacks/inspect` returns `sandbox`. The `docktrine` skill doesn't know `sandbox` yet.
    - Testing: gVisor doesn't start on a kernel with 16 KB pages, as this machine's. Use a Debian cloud image in qemu with `/dev/kvm`, itself in a container; go in with `docker exec` and ssh, as published ports hung. `scripts/test-sandbox.sh IMAGE WG_IMAGE` runs inside it, 75 s, and in CI's image job.
    - Not tried: SELinux, placement on several real nodes; amd64 only by CI. A join with `--with-gvisor` was tried before the last installer fix, not after.
- [x] **13. Checks of nodes and the gateway.** Docker, runc, kernel, seccomp, AppArmor or SELinux, a waiting reboot, and what the earlier steps set up; for the gateway, its own list too. Dated table of versions; unknown is said. An alert for the serious ones, through the channels that exist. [Design](container-security.md#seeing-it) <!-- step: parallel -->
  - **Notes (step 13):**
    - `internal/nodechecks` only judges (facts in, checks out); `internal/deploy/nodechecks.go` reads the machine with two helper containers; `cmd/api/handlers/nodechecks.go` adds what Docktrine set up, runs it hourly (first 2 minutes after the start) and keeps the alerts.
    - `GET /nodes/:name/checks` and `GET /gateway/checks` (also when the gateway isn't a node: `node` is empty). Both look afresh each time (seconds) and update that machine's alerts. There's no stored result or list over all nodes: a screen that wants an overview (steps 15 to 17) has the `node-security` alerts, or asks per node.
    - Statuses are `ok`, `warning`, `failed`, `unknown`; only `failed` raises `node-security`, one alert per check, subject `<node> <check id>` (`the gateway <id>` without a node). It's visible with `servers.manage` on the node. `unknown` neither opens nor resolves. Step 14 needs a kind of its own.
    - `internal/nodechecks/versions.yaml` is the dated table: `docs/releasing.md` now says to look it over at each release. After 180 days it stops saying `ok`. Two runc advisories are left out on purpose, with the reason in the file.
    - A distribution's Docker or runc below the table is `unknown`, not `failed`: fixes are backported without a new number. That goes by a suffix, or by Docker's platform name not being Docker's own.
    - Docker lists AppArmor in its security options on machines where containers run `unconfined` (this laptop does), so it's read inside a container.
    - Mounts of paths that may be missing use the Mounts API and drop the one Docker names in its error; `Binds` would create them on the node. `runHelperIn` (backup.go) takes a whole HostConfig.
    - Step 12: there's no check for `runsc`; its version could be one more entry in the table. Step 18: SELinux nodes, a real ufw/cloud image's SSH settings, nodes over SSH and the host-ports check with a real agent weren't tried, only unit tests. No UI yet.
    - `scripts/test-node-checks.sh IMAGE` (25 seconds, in CI's image job) runs a badly and a well set up node side by side.
    - In a live install expect warnings straight after the upgrade: secrets key beside the database, ports open, no minimum, ingress to reinstall. None of those alerts.
- [x] **14. Checks of what runs.** Containers looser than their recorded profile, and those Docktrine didn't start that reach the node; the alert, and accepting one with a reason. [Design](container-security.md#seeing-it) <!-- step: parallel -->
  - **Notes (step 14):**
    - `internal/runchecks` only judges (`Gives`: what settings give a container; `More`, `Reaches`, `Acceptance.Covers`); `internal/deploy/runchecks.go` reads a node and works out what was deployed; `cmd/api/handlers/runchecks.go` runs it every 15 minutes (first 3 minutes after the start) and keeps the alerts.
    - `GET /nodes/:name/container-checks` looks afresh (fast, no helper containers) and updates that node's alerts; `POST .../accept` and `DELETE .../accept/:container`. CLI `nodes containers` and `nodes accept`, MCP `container_checks` and `accept_container`. No screens, only audit labels. No stored result, and no list over all nodes.
    - Alert `container-looser`, one per environment and node, subject `<node> <app>/<env>`, seen with `apps.view`. Critical when it gained a way to the node. Containers Docktrine didn't start raise none, on purpose. The text suggests quarantine; nothing does it.
    - What a stack gave is a new column, `deployments.gives`, per service, written before `up`. Every stack from before the upgrade is `unknown` until its next deploy: step 15's screens should expect many of those at first.
    - Trap: stack containers have no `docktrine.deployment` label (compose would recreate them all), so they're compared with the current deployment and newer ones that run or failed. Services from `include:` carry only compose's labels and are found by project.
    - Only "foreign" ones can be accepted: name + image repository + the ways to the node it had. Looser ones are deployed again.
    - Docktrine's own containers are allowed by role in `ownRoles`: a new role, or a new mount or capability of an existing one, has to be added there or it's listed as foreign.
    - Step 12 was merged first, so it is joined up here: `Gives.Sandbox`, and an app deployed with gVisor that runs on runc is looser (`scripts/test-sandbox.sh` tries it). Only the runtime `runsc` is compared, no others.
    - A gateway that isn't a node has no container checks; step 13's `beside` check names what runs there.
    - Step 18: tried with Docktrine itself, the real ingress and its filter, not with a real load balancer, WireGuard agent or managed database (their `ownRoles` entries come from reading the code), nor SELinux, nor nodes over SSH.
    - `TestViewAs` read the last 1000 audit events, and new write endpoints pushed it over; it now filters in the query. `scripts/test-container-checks.sh IMAGE` takes 50 seconds, in CI's image job.

## Screens

- [x] **15. Every screen, designed as a whole.** A prototype from the existing components: profile and its changes on an environment, a node's checks, minimum and ports, the overview of what needs attention, quarantine. Light, dark and phone. Nothing else is built. Leave this step's box open in the pull request, even though the runner asks for a tick: the run then stops after the merge, the user looks at the prototype, ticks the box and starts it again.
  - **Notes (step 15):**
    - The prototype was looked at and approved on 2026-12-26. To see it again: `cd web && npx vite --config prototypes/container-security/vite.config.ts`, then http://localhost:5180. The pictures are in the design's [Screens](container-security.md#screens), which also says what step 16 has to build and share.
    - To decide while looking: a page of its own called Security, under Infrastructure; the node's own ports moving there from Network's drawer; quarantine without typing the name; warnings can't be put away, only containers accepted (the API has nothing for it, and "apps beside Docktrine" stays forever on a single server).
    - No new endpoint is needed. A try's state isn't in any list, so the overview knows of a failed one only by asking each app's `/security`.
    - `security.ts` has no made-up data in its logic, only imports of `data.ts`: move it to `$lib` with tests. `withAdvice` reads a try's `add` (`writable: [/run]`) back into settings.
    - A finding's `id` isn't enough to group it over nodes: `minimum` has two titles that mean different things. Group by both.
    - A snippet inside an `{#if}` isn't passed to the component around it, silently: `lead` was lost that way.
    - `check.mjs` has the cases to keep for the real screens. The prototype's header and other tabs of an environment are only sketched; the real page has more above the tabs (replicas, links, routing), so look at how far down quarantine ends up.
    - Not shown: the audit log's lines, Go to's entries, and the Configure section in its real place.
- [x] **16. Security in the UI.** Builds step 15, with shared components and no new look.
  - **Notes (step 16):**
    - What the pages say is in `web/src/lib/security.ts` (tested, no markup); `Security.svelte` asks the nodes and keeps the answers for the pages in `components/security`. New in `ui`: `Items`, `Findings`, `Lines`. The dashboard's two lists are `Items` now.
    - The prototype's screens are gone. Its folder now runs the real app on a mock API (`mock.ts`) with the same made-up nodes and apps, and `check.mjs` goes through it: `check.mjs 390` for one width, `use` for the drawers, `SHOTS=dir` for pictures. Meant for step 17; remove it after step 18.
    - The design's pictures are still the prototype's. Different from them: a node's card on the Nodes page has no result of the checks (they take seconds and two containers each), only its alerts, ports and minimum. A quarantined environment hides its replicas and counts as "not running" on Apps and the dashboard.
    - Redeploy now sends the environment's profile, not the one that version ran with (`redeploySpec`), so it does what the Security tab announces. Configure sends `private`, `uses` and `host_ports` along, which the form doesn't show.
    - A drawer hides toasts, so errors are an `Alert` inside it. Forms that open by address are filled in only when they open: the page around them loads again every few seconds.
    - Trap: tabs of an environment are far below the fold. Arriving at Security scrolls there, unless a quarantine, a try or an alert is above the tabs.
    - Tried in a browser against a real Docktrine on one throwaway node: a try kept and one put back, quarantine and the clean lift, minimum, accepting, a container changed by hand. Not: closing ports for real (no agent there; only the report and the refusal), several nodes, `Let the same containers go on`, confirming who you are (the session was new). For step 18.
    - Flaky in CI, not from this step: `scripts/test-security-try.sh` can fail with "Pool overlaps with other one on this address space". It starts eight deploys at once, and `CreatePoolNetwork` (`internal/deploy/envnetwork.go`) gives up after five subnets that others took first. Run it again; for step 18, let it try more, or make one network at a time per node.
    - Step 17: docs have no pictures of the Security pages, and the one of a node's drawer under Network (`network-node-*.png`) still shows what it had. Containers and the Shell page aren't on the shared parts.
- [x] **17. The UI as one piece.** One pass over all of it next to the pages around it: names, spacing, empty and error states, phones. Docs screenshots.
  - **Notes (step 17):**
    - The pages held up; what changed is small: an error under the page's name with *Try again*, a lamp at the first line of a long text (`ui/State`, `ui/PageHeader`, so on every page), a node's card with Security beside Network and shorter words, *Hide* on both reports.
    - Names as long as they get broke the Nodes card and Containers on phones and tablets. The mock's view `long` keeps them, and `check.mjs` goes through it.
    - Docs pictures come from `prototypes/container-security/shots.mjs` (seconds, light and dark, the size of the others): `security`, `security-node`, `quarantine`, `security-try`, `node-ports` and `network-node`. Run it again if step 18 changes a screen. The mock serves the guides too, so `#/docs/operations` shows them as the product does.
    - The other docs pictures weren't retaken: their sidebar has no Security (nor Databases, in some). They need a mock of routes, the firewall, databases and more.
    - "How it works" goes to `docs/operations.md`, *Checking a node's security*. Step 18: point it to `docs/containers.md`, and move the pictures along with their text.
    - Left as they are: Containers and Shell with markup of their own, and the dashboard's other alerts, whose title is still their kind ("database-snapshot").
    - Only run on the mock: nothing in the API or in what a page sends changed.

## Finish

- [x] **18. Rehearsal and docs.** On throwaway nodes: upgrade from the last release and show that nothing running changed, then turn everything on in the order the guide gives. From a shell in an app, check each limit. `docs/containers.md` as the guide, what's lasting of the design moved there, and the change log's draft. The user removes `docs/plans` before the release.
  - **Notes (step 18):**
    - Rehearsed on two virtual machines (qemu in a container with `/dev/kvm`; no systemd on this machine): AlmaLinux 10 with SELinux enforcing and firewalld as the gateway, Ubuntu 24.04 with AppArmor and ufw as a node over SSH and WireGuard. v0.5.1 with its own installer, five apps and a linked managed database, then `--upgrade` to this branch and the guide's order.
    - The upgrade took 4 seconds. Nothing on the node changed: same IDs, processes, start times and settings. Visitors got no answer for under a second, and none failed while five apps moved to `default`.
    - Found and fixed: the report on the node's ports also listed loopback and connections from outside (nft breaks off `iifkind != "bridge" return` for an interface without a kind); a managed database was listed as foreign; the checks advised Docker's `selinux-enabled`, with which Docktrine doesn't start after its container is made again; many deploys at once ran out of tries for a subnet.
    - After an upgrade a node keeps its old agent until its config is pushed, so the first ports report can't sample. `nodes host-ports <node> open` brings it along; the report and the guide say so.
    - `docs/containers.md` is the guide, with what's lasting of the design under "How it's built". Sections moved there from operations, network and manifest kept their headings. Code comments point there, so `docs/plans` can go: nothing outside it links to it.
    - The change log's draft is the entry v0.6.0 in `CHANGELOG.md`: set its version and date at the release. arm64 nodes need arm64 images for the ingress.
    - `web/prototypes/container-security` is still there: the docs' pictures and the screens' check need it. If it goes, take it out of `docs/development.md` too.
    - From before this milestone, not touched: with firewalld on the gateway a node's join fails until `wg0` is in the trusted zone. A database's image can be gone from the node after an app there pulled the same tag; its snapshots then fail until it's pulled again.
    - Not tried: amd64 (CI only), hosts with iptables-legacy, a whole `--migrate-npm`, replicas on several real nodes, a cloud's real metadata service.
