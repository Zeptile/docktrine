# Running Docktrine on the gateway

Docktrine runs as one container on the gateway, behind a reverse proxy with
TLS. It reaches nodes over SSH, so a node needs only Docker and an SSH user:
no agent, no exposed Docker port.

```
developer CLI ──HTTPS──▶ reverse proxy ──▶ Docktrine (gateway, 127.0.0.1:3000)
                                              │  ssh://docktrine@node
                                              ▼
                                   node: Docker + Traefik ingress ◀── proxy hosts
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
3. starts Docktrine on `127.0.0.1:3000` and prints the first API key.

App images go to the [built-in registry](../docs/server.md#built-in-registry)
unless you pass `--registry`.

**A reverse proxy in Docker** (Nginx Proxy Manager, Traefik, Caddy) can't
reach the host's `127.0.0.1`, so the installer offers to join its network;
the proxy then forwards to `http://docktrine:3000`. On Docker's default
bridge, Docktrine listens on the bridge address instead (often
`172.17.0.1:3000`).

**With Nginx Proxy Manager**, the installer asks for an NPM user (a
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
| `--npm-email EMAIL` | NPM user to sign in as; password asked for or read from `DOCKTRINE_NPM_PASSWORD` |
| `--npm-url URL` | NPM's admin API, when the installer can't work it out |
| `--letsencrypt-email EMAIL` | Email for Let's Encrypt |
| `--no-npm` | Don't set up Nginx Proxy Manager |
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

1. **Put it behind your reverse proxy with TLS**, forwarding to the address
   the installer printed ([details](#5-expose-the-ui-through-a-reverse-proxy)).
2. **Sign in** with the printed API key and [invite yourself](#users-and-api-keys).
   Then delete `data/initial-api-key`.
3. **Install the CLI**: `curl -fsSL https://docktrine.example.com/cli.sh | sh`
   (Windows: `irm https://docktrine.example.com/cli.ps1 | iex`).
4. **[Add nodes](#add-nodes).**

## Manual setup

What the installer does, by hand. Start from a directory with this
repository's `deploy/docker-compose.yml` and `deploy/.env.example`.

### 1. SSH key (optional)

Docktrine creates its own key in `data/ssh/` and records the host keys of
nodes that join, so new nodes need nothing. To use your own key or a jump
host, put them next to `docker-compose.yml`:

```sh
mkdir -p ssh data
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

Put a proxy with TLS in front of `127.0.0.1:3000` (`DOCKTRINE_LISTEN`):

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
Keys made before there were users have no owner and can do everything.

```sh
docktrine keys create alex-laptop   # prints the key once
docktrine keys list
docktrine keys revoke alex-laptop
```

Keys are stored hashed. Locked out? From the install directory on the
gateway, get a fresh admin invite or an admin key:

```sh
docker compose exec docktrine /app/docktrine-api invite alex
docker compose exec docktrine /app/docktrine-api create-key alex
```

## Upgrades and backups

### Automatic updates

When on (`DOCKTRINE_AUTO_UPDATE` in `.env`), Docktrine installs the newest
patch or minor release of its major version every night around 04:00. It
waits for running deploys and backups, backs up `data/` and `.env` first,
and goes back to the old release by itself if the new one isn't healthy.
Major releases always wait for you.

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
waits until healthy.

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

Back up `data/` and `.env`: without `secret.key`, stored secrets can't be read.

## Current limitations

- A compose service that changes is stopped before its replacement starts,
  so it's briefly down. Single-image apps swap with no downtime.
