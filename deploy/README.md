# Running Docktrine on the gateway

Docktrine runs as one container on the gateway, with its own load balancer
(Caddy) in front on ports 80 and 443. It reaches nodes over SSH, optionally
through a private WireGuard network, so a node needs only Docker and an SSH
user: no agent, no exposed Docker port.

```
visitors, CLI ──HTTPS──▶ gateway: load balancer (:80, :443) ──▶ Docktrine (127.0.0.1:3000)
                                  │                                │
                                  │ HTTP          private network  │ SSH to Docker
                                  ▼          (WireGuard) or LAN    ▼
                         node: Traefik ingress ──▶ app containers, Docker
```

## Install

On the gateway (any Linux that Docker supports):

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash
```

The [installer](../scripts/install-server.sh) asks for Docktrine's URL (e.g.
`https://docktrine.example.com`) and shows what it will do before doing it.
It then:

1. installs Docker if it's missing,
2. writes `docker-compose.yml` and `.env` to `/opt/docktrine`, pinned to the
   release (`ghcr.io/zeptile/docktrine:vX.Y.Z`),
3. starts Docktrine on `127.0.0.1:3000` and prints the first API key,
4. starts Docktrine's [load balancer](#load-balancer) on ports 80 and 443,
   when nothing else holds them, and opens them in ufw or firewalld if one
   is on.

App images go to the [built-in registry](../docs/server.md#built-in-registry)
unless you pass `--registry`.

**A reverse proxy already on 80 or 443** keeps them: the load balancer
stays off, and the installer says what holds them. **A reverse proxy in
Docker** (Nginx Proxy Manager, Traefik, Caddy) can't
reach the host's `127.0.0.1`, so the installer offers to join its network;
the proxy then forwards to `http://docktrine:3000`. On Docker's default
bridge, Docktrine listens on the bridge address instead (often
`172.17.0.1:3000`).

**With Nginx Proxy Manager** (`--with-npm`), the installer asks for an NPM user (a
dedicated one is best) and a Let's Encrypt email. Docktrine uses them to
create a proxy host and certificate for each app hostname. It checks the
login and asks again if NPM refuses it.

Options go after `bash -s --`, e.g. `... | sudo bash -s -- --url https://docktrine.example.com -y`:

| Option | |
| --- | --- |
| `--url URL` | Where people and nodes reach Docktrine (`DOCKTRINE_URL`) |
| `--registry HOST` | Push app images to this registry instead of the built-in one |
| `--dir DIR` | Install directory, default `/opt/docktrine` |
| `--port PORT` | Port, default `3000` |
| `--public` | Listen on every address. Without TLS in front, keys travel in clear text |
| `--listen ADDR` | Listen on this address and port, e.g. `172.17.0.1:3000` |
| `--proxy-network NET` / `--no-proxy-network` | Join this proxy network, or don't look for one |
| `--letsencrypt-email EMAIL` | Email for Let's Encrypt (optional) |
| `--no-lb` | Don't start the load balancer; route hostnames yourself |
| `--no-firewall` | Leave ufw and firewalld alone |
| `--wireguard-endpoint NAME` | Turn on the [private network](../docs/network.md) nodes dial in to, at this DNS name, and open UDP 51820 (`--wireguard-port` for another). `--wireguard` alone only opens the port |
| `--with-npm` | Route hostnames through Nginx Proxy Manager instead of the load balancer |
| `--npm-email EMAIL` | NPM user to sign in as (implies `--with-npm`); password asked for or read from `DOCKTRINE_NPM_PASSWORD` |
| `--npm-url URL` | NPM's admin API, when the installer can't work it out (implies `--with-npm`) |
| `--no-npm` | Don't set up Nginx Proxy Manager (the default) |
| `--version vX.Y.Z` | Install this release instead of the latest |
| `--upgrade [vX.Y.Z]` | Upgrade an existing install ([more](#upgrades-and-backups)) |
| `--force` | Allow going back to an older release |
| `--auto-update` / `--no-auto-update` | Turn [automatic updates](#automatic-updates) on or off |
| `--image REPOSITORY` | Pull from a mirror; the tag is the version |
| `-y` | No questions (automatic updates on unless `--no-auto-update`) |

Running it again is safe: it never overwrites your files and offers an
upgrade when there's one. Settings live in `/opt/docktrine/.env`; after
editing, run `docker compose up -d` there.

Then:

1. **Point DNS at the gateway**: Docktrine's hostname and your apps'. The
   load balancer gets each a certificate on its first visit. Without the
   load balancer, put Docktrine **behind your reverse proxy with TLS**,
   forwarding to the address the installer printed
   ([details](#5-expose-the-ui-through-a-reverse-proxy)).
2. **Sign in** with the printed API key and [invite yourself](#users-and-api-keys).
   Then delete `data/initial-api-key`.
3. **Install the CLI**: `curl -fsSL https://docktrine.example.com/cli.sh | sh`
   (Windows: `irm https://docktrine.example.com/cli.ps1 | iex`), then
   `docktrine login https://docktrine.example.com`.
4. **[Add nodes](#add-nodes).**

## Manual setup

What the installer does, by hand. Start from a directory with this
repository's `deploy/docker-compose.yml` and `deploy/.env.example`.

### 1. SSH key (optional)

Docktrine creates its own key in `data/ssh/` and records the host keys of
nodes that join, so new nodes need nothing. To use your own key or a jump
host, put them next to `docker-compose.yml`:

```sh
mkdir -p ssh data && chmod 700 ssh data
ssh-keygen -t ed25519 -N "" -C docktrine -f ssh/id_ed25519
cp ssh/config.example ssh/config   # then edit the Host entries
```

The container fixes the files' permissions at startup. A key in `ssh/` wins
over the generated one.

### 2. Nodes set up by hand (optional)

Skip this for nodes added with an [install command](#add-nodes). On a node
that already has Docker:

```sh
sudo adduser --disabled-password deploy
sudo usermod -aG docker deploy
```

The `docker` group is as good as root, so this user should only accept
Docktrine's key (`data/ssh/id_ed25519.pub`, or yours). Record the node's host
key, since Docktrine refuses unknown hosts:

```sh
ssh-keyscan node1.example.com >> ssh/known_hosts
```

Check the fingerprint on the node (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`).
Use the name Docktrine connects with (the `HostName` of an `ssh/config` alias).

### 3. Configure

```sh
cp .env.example .env
```

Set `DOCKTRINE_URL` (the UI's address through your proxy) and, for proxy
hosts in Nginx Proxy Manager, the NPM settings. Keep `.env` and `data/`
private: `data/` holds the database, the secrets key (`secret.key`), the
first API key and the registry's images.

To use an external registry, set `DOCKTRINE_REGISTRY` (and
`DOCKTRINE_REGISTRY_USER`/`_PASSWORD` if pulling needs a login).

### 4. Get the image and start

Pin a release in `.env` so upgrades happen when you choose:

```sh
DOCKTRINE_IMAGE=ghcr.io/zeptile/docktrine:v0.1.0
```

```sh
docker compose up -d
docker compose ps        # should become "healthy"
cat data/initial-api-key # the first API key; delete the file once saved
```

To build the image yourself: `IMAGE=registry.example.com/docktrine:dev ./build.sh image`,
push it, and set `DOCKTRINE_IMAGE` to it (or build on the gateway with no push).

### 5. Expose the UI through a reverse proxy

With the [load balancer](#load-balancer) on, skip this: it serves
`DOCKTRINE_URL`'s host itself. Otherwise, put a proxy with TLS in front of
`127.0.0.1:3000` (`DOCKTRINE_LISTEN`):

- **Nginx Proxy Manager**: a proxy host for `docktrine.example.com` with SSL
  and **Websockets Support** on (for shells). NPM runs in Docker, so either
  put Docktrine on NPM's network (the `networks` section of
  `docker-compose.yml`) and forward to `docktrine:3000`, or set
  `DOCKTRINE_LISTEN` to the Docker bridge address (often `172.17.0.1:3000`)
  and forward there.
- **Caddy**: `docktrine.example.com { reverse_proxy 127.0.0.1:3000 }`
- **Traefik**: a router with service URL `http://127.0.0.1:3000`, or join its network.

An IP allowlist on top of API keys is a good idea: a key can reach every node.

Image pushes send large layers, which Nginx caps at 1 MB. Add this to the
proxy host's **Advanced** tab (or the `server` block):

```nginx
client_max_body_size 0;
proxy_request_buffering off;
proxy_read_timeout 900s;
proxy_send_timeout 900s;
```

Behind Cloudflare, uploads are capped at 100 MB; see
[the registry's proxy settings](../docs/server.md#reverse-proxy-settings).

## Add nodes

In the UI, open **Nodes → Add node** and run the command it shows on the new
machine:

```sh
curl -fsSL https://docktrine.example.com/join/dkj_... | sudo bash
```

The [script](../scripts/install-node.sh) shows what it will do, then:

1. installs Docker if it's missing,
2. creates a `docktrine` user that trusts Docktrine's SSH key,
3. if ufw or firewalld is on, opens SSH and the ingress port to the gateway
   only (it never turns a firewall on; cloud firewalls are up to you),
4. sends its host keys to Docktrine, which connects, adds the node and
   starts its ingress on port 8880. Progress shows in the terminal and the UI.

The command works once, for an hour. If something fails, the script says
what to fix; run it again afterwards. Useful options (after `bash -s --`):
`--firewall-from <ip or cidr>` when the gateway's traffic comes from another
address, `--no-firewall`, and `--address` when the gateway reaches the node
at an address the node can't see (VPN, jump host).

`docktrine nodes join [name]` prints the same command.

### NixOS

NixOS is set up from its configuration, so there a module does what the
script does elsewhere: Docker, SSH, the `docktrine` user and, if you want it,
gVisor. It needs Docktrine v0.5.6 or later on the gateway: the script of older
ones doesn't know NixOS. In the machine's flake, with the tag of your
gateway's version:

```nix
{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";
  inputs.docktrine.url = "github:Zeptile/docktrine/v0.5.6";

  outputs = { nixpkgs, docktrine, ... }: {
    nixosConfigurations.n1 = nixpkgs.lib.nixosSystem {
      modules = [
        ./configuration.nix
        docktrine.nixosModules.node
        {
          services.docktrine.node.enable = true;
          # services.docktrine.node.gvisor.enable = true;
        }
      ];
    };
  };
}
```

Run `nixos-rebuild switch`, then the command from **Add node**, as on any
other machine. The script finds the module and only joins: it adds
Docktrine's SSH key, starts the WireGuard agent if the network is on, and
connects. Without the module it says what to add, and changes nothing.

- **Later switches** leave the join alone: the key is in
  `/home/docktrine/.ssh`, and the agent and the ingress are containers. The
  exception is `networking.nftables.flushRuleset`, on by default with a
  `ruleset` or `rulesetFile` of your own or a `stateVersion` before 23.11: a
  reload of nftables then removes Docker's rules too, until Docker restarts.
  The module warns about it.
- **Firewall.** NixOS opens SSH to everyone by default. On the WireGuard
  network the node doesn't need that: with
  `services.openssh.openFirewall = false;` the module keeps SSH open in the
  tunnel. Keep a way in of your own. Without the WireGuard network, SSH has to
  be open to the gateway: the script doesn't change NixOS's firewall, so
  `--firewall-from` does nothing there.
- **Logs.** The module sets Docker's log driver to `json-file`, Docker's own
  default, as NixOS's `journald` refuses options that compose files set for it,
  such as `max-size`. Set `virtualisation.docker.logDriver` for another.
- **Keys outside home directories.** With
  `services.openssh.authorizedKeysInHomedir = false;` sshd ignores the key the
  join adds. Set `services.docktrine.node.publicKey` to Docktrine's key
  (`data/ssh/id_ed25519.pub` on the gateway, or yours) before joining.
- **gVisor** is the release the script pins. `--with-gvisor` only checks that
  it runs. A newer tag of the flake can bring a newer one. Turning it on or
  off, or a new release of it, changes Docker's settings, so the switch
  restarts Docker, and with it every container unless
  `virtualisation.docker.daemon.settings.live-restore` is on. Once it's off,
  apps with `sandbox: gvisor` don't start there.
- **Node checks:** AppArmor stays a warning, as Docker on NixOS doesn't put
  containers under it. The kernel's age and whether an update waits for a
  reboot show as unknown.
- Only nodes: the gateway's installer doesn't support NixOS.

### gVisor

For apps that should [run in gVisor](../docs/manifest.md#running-in-gvisor),
add `--with-gvisor` to the join command (`sudo bash -s -- --with-gvisor`), or
run the script with only that on a machine that's a node already:

```sh
curl -fsSLO https://raw.githubusercontent.com/Zeptile/docktrine/main/scripts/install-node.sh
sudo bash install-node.sh --with-gvisor
```

It downloads a fixed release, checks it against the checksum in the script,
adds it to Docker as the runtime `runsc` and runs a container in it. Docker
reads its settings again without a restart, so running containers stay up.
Run a newer script the same way to update it: containers get the new release
when they next start. It needs Docker 26 or later, and on arm64 a kernel with
4 KB pages.

### Adding a node by hand

For a node set up as in [step 2](#2-nodes-set-up-by-hand-optional), choose
**Add node → Add it by its Docker host**:

- **Host**: `ssh://deploy@node1`, with the name from `ssh/config` or the real hostname.
- **Ingress host/port**: where the gateway's proxy reaches the node's Traefik
  port. One tunnel per node covers every app on it.

Then start the ingress and check it:

```sh
docktrine nodes ingress node1 --port 8880   # add --bind 127.0.0.1 behind an SSH tunnel
docktrine nodes health node1
```

## Users and API keys

People sign in with a password; scripts and the CLI use API keys. On first
start, sign in with the key from `data/initial-api-key`, open **Access →
People** and invite yourself as `admin` everywhere. Invites are links, valid
for 7 days.

Access comes from grants: a role (`viewer`, `deployer`, `admin` or your own)
on a scope (everywhere, a node, an app or an environment). See
[Access and auditing](../docs/access.md).

Everyone creates their own API keys, which act with their owner's access.
Keys made before there were users have no owner and can do everything: once
you've invited yourself, [give them one](../docs/access.md#keys-without-an-owner).

```sh
docktrine keys create alex-laptop   # prints the key once
docktrine keys list
docktrine keys assign ci alex       # a key without an owner is alex's now
docktrine keys renew alex-laptop    # new keys last 90 days by default
docktrine keys revoke alex-laptop
```

A key can also be limited to some addresses: see
[Expiry and allowed addresses](../docs/access.md#expiry-and-allowed-addresses).

Keys are stored hashed. Locked out? From the install directory on the
gateway, get a fresh admin invite, or a key for someone who's an admin (leave
out `--owner` while there are no users):

```sh
docker compose exec docktrine /app/docktrine-api invite alex
docker compose exec docktrine /app/docktrine-api create-key rescue --owner alex
```

Someone who lost their [second factor](../docs/access.md#second-factor)
(passkeys, authenticator app) and the recovery codes signs in with only their
password after this, or sets up a new one if everyone needs one:

```sh
docker compose exec docktrine /app/docktrine-api reset-2fa alex
```

## What Docktrine's container may do

The compose file gives Docktrine's own container the few capabilities it
uses, no new privileges and a limit on processes. It still has this machine's
Docker socket, and with it the machine: these limits are for the processes it
starts, not a way to do without protecting Docktrine.

An upgrade never changes your `docker-compose.yml`. For an install from before
these limits, add them under the `docktrine` service and run `docker compose
up -d`:

```yaml
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID, SETUID]
    security_opt: ["no-new-privileges:true"]
    pids_limit: 4096
```

All six capabilities are needed: without `SETUID` and `SETGID`, no stack
deploys. The containers Docktrine starts itself, on this machine and on the
nodes, get their limits from Docktrine, with nothing to do here.

## Load balancer

Docktrine runs its own load balancer, the `docktrine-lb` container (Caddy),
on the gateway: it serves ports 80 and 443 on the host's network, routes app
hostnames and `DOCKTRINE_URL`'s host, and gets certificates from Let's
Encrypt. See [Routes](../docs/routes.md). Docktrine starts and upgrades the
container itself, through two mounts in `docker-compose.yml`:

```yaml
services:
  docktrine:
    volumes:
      # ...
      - /var/run/docker.sock:/var/run/docker.sock
      - docktrine-lb-admin:/run/docktrine-lb

volumes:
  docktrine-lb-admin:
    name: docktrine-lb-admin
```

New installs have them, and `.env` says how hostnames are routed on the
first start: `DOCKTRINE_ROUTER=lb` when ports 80 and 443 were free, empty
otherwise (`DOCKTRINE_LOCAL_NODE=false` keeps the mounted socket from
making the gateway a node). After that, the router is a setting on the
**Routes** page.

The load balancer needs TCP 80 and 443, and UDP 443 for HTTP/3, open on the
gateway, IPv4 and IPv6. The installer opens them in ufw or firewalld when
one is on (`--no-firewall` to skip); open them yourself in any firewall in
front of the machine.

The container has one capability, for ports 80 and 443, a read-only
filesystem apart from its volumes, and no new privileges. When Docktrine
replaces it, on an upgrade or for a container from before these limits, the
new one resumes the same certificates and routes, and visitors wait about a
second. Every hostname that answered over TLS before has to answer again. If
one doesn't within 30 seconds, the old container is put back, and
`docktrine lb status` and an alert say why. Docktrine then keeps the old one
until it's restarted (`docker compose restart docktrine`), which tries again.

**Upgrades don't change how hostnames are routed**, and [Migrating an existing
install](../docs/migrating.md) has every step to turn it on. An install from before the load balancer
keeps its proxy: NPM keeps routing until someone starts the migration on the
Routes page, and an install without NPM has no load balancer until someone
turns it on. Turning it on needs the two mounts above: add them, run
`docker compose up -d` in `/opt/docktrine`, then use the Routes page. Until
then it says what's missing. Mounting the socket on an older install adds a
`local` node; set `DOCKTRINE_LOCAL_NODE=false` in `.env` to drop it (only
while nothing runs on it).

**From Nginx Proxy Manager**, the installer does all of it: `--migrate-npm
--check` says which hostnames can move and changes nothing, `--migrate-npm`
moves them, `--migrate-npm-undo` goes back and `--retire-npm` stops NPM at the
end. See [From NPM, with the
installer](../docs/migrating.md#from-npm-with-the-installer).

## Upgrades and backups

### Automatic updates

When on (`DOCKTRINE_AUTO_UPDATE` in `.env`), Docktrine installs the newest
patch or minor release of its major version every night around 04:00. It
waits for running deploys and backups, backs up `data/` and `.env` first,
and goes back to the old release by itself if the new one isn't healthy.
Major releases always wait for you.

Docktrine tells people of an update a minute before it stops, however the
update was started: with a banner in the UI, and the `docktrine-update`
[alert](../docs/alerts.md). Another alert says how it ended.

- **Channels** get both if they take `docktrine-update` at severity `info`.
  One that only takes warnings just hears of updates that failed.
- **v0.5.4 and earlier** can't announce an update, so the one that replaces
  them comes without a notice.

To update at another time, in your own time zone, add a drop-in, which upgrades
leave alone (`sudo systemctl edit docktrine-update.timer`):

```ini
[Timer]
OnCalendar=
OnCalendar=*-*-* 03:00 America/New_York
```

The dashboard shows the new time once the updater has run.

Admins see the running release and any update on the dashboard, with an
**Update now** button, whether nightly updates are on or not. It runs from
`docktrine-update.timer` and `docktrine-update.service` on the host (or
cron without systemd); see `journalctl -u docktrine-update`.

To upgrade by hand:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --upgrade
```

Add a version (`--upgrade v0.5.0`) to pick one. It backs up `data/` and
`.env` to `backups/data-<old version>-<time>.tar.gz`, switches the image and
waits until healthy. The last 3 of these backups are kept, fewer when the
disk is short (never less than the newest one from before). If there isn't
room even so, the upgrade stops before touching anything and says how much
it needs.

Going back needs `--force` and that backup, since a release refuses a
database a newer one opened. Whatever changed since the upgrade is lost. To
undo a failed upgrade (the installer prints this):

```sh
cd /opt/docktrine
docker compose down
mv data data.failed
tar -xzf backups/data-v0.4.0-20260101-120000.tar.gz
docker compose up -d
```

Some releases change the node ingress; reinstalling it takes a second and
apps keep running (hostnames blink briefly). Current releases use Traefik
3.6, needed for Docker 29 and later:

```sh
docktrine nodes ingress <node> --port <port> [--bind 127.0.0.1]
```

`docktrine nodes health <node>` and the Nodes page say when a node is due,
and `health` prints the command with the port and address it has now.
Installing the ingress also starts `docktrine-socket`, the filter that stands
between Traefik and Docker's socket. It runs from the agent's image
(`docktrine-wg`), which the node pulls if it doesn't have it. If the filter
doesn't start, the ingress stays as it was and the error says why.

Back up `data/` and `.env`: without `secret.key`, stored secrets can't be read.
With the private network on, back up
[the gateway's key](../docs/network.md#backing-up-the-gateways-key) too: it's
in a Docker volume, and losing it cuts every node off.

## Current limitations

- A compose service that changes is stopped before its replacement starts,
  so it's briefly down. Single-image apps swap with no downtime.
