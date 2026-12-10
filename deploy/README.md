# Running Docktrine on the gateway

Docktrine runs as one container on the gateway, behind a reverse proxy with
TLS (Nginx Proxy Manager, Caddy, Traefik...). It reaches each node over SSH,
so nodes need only Docker and an SSH user; no agent and no exposed Docker
port. One command on a new machine sets both up (see [Add nodes](#add-nodes)).

```
developer CLI ──HTTPS──▶ reverse proxy ──▶ Docktrine (gateway, 127.0.0.1:3000)
                                              │  ssh://docktrine@node
                                              ▼
                                   node: Docker + Traefik ingress ◀── proxy hosts
```

## Install

On the machine that will be the gateway (any Linux that Docker supports):

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash
```

The installer ([scripts/install-server.sh](../scripts/install-server.sh))
asks for the URL Docktrine will have (e.g. `https://docktrine.example.com`)
and, optionally, an external registry for your app images; by default they
go to Docktrine's [built-in registry](../docs/server.md#built-in-registry). It shows what it will
do and asks before changing anything. Then it:

1. installs Docker from get.docker.com if it's missing,
2. writes `docker-compose.yml` and `.env` to `/opt/docktrine`, with the image
   pinned to the release, `ghcr.io/zeptile/docktrine:vX.Y.Z`,
3. starts Docktrine listening on `127.0.0.1:3000`, waits until it's healthy,
   and prints the first API key and the next steps.

If a reverse proxy already runs in Docker on the machine (Nginx Proxy
Manager, Traefik or Caddy), it can't reach `127.0.0.1` on the host, so the
installer offers to join the proxy's Docker network instead: the proxy then
forwards to `http://docktrine:3000`. When the proxy sits on Docker's default
bridge, which has no container names, Docktrine listens on the bridge's
address instead (often `172.17.0.1:3000`), which other machines can't reach.

When Nginx Proxy Manager runs on the machine, the installer also asks for an
NPM user's email and password (a dedicated user is better than your admin
account) and the email for Let's Encrypt. Docktrine signs in with them to
create a proxy host and certificate for each app hostname. The installer
works out how Docktrine reaches NPM (`http://<npm container>:81` on a shared
network, `http://host.docker.internal:81` otherwise), checks the login from
inside Docktrine's container once it runs, and asks again if NPM refuses it.
Running the installer again on an install without NPM set up offers the same.

Docktrine generates its secrets master key (`data/secret.key`), its SSH key
and the first API key itself on first start.

Options go after `bash -s --`, e.g.
`curl -fsSL .../install.sh | sudo bash -s -- --url https://docktrine.example.com -y`:

| Option | |
| --- | --- |
| `--url URL` | Where people and nodes reach Docktrine (`DOCKTRINE_URL`) |
| `--registry HOST` | An external registry to push app images to instead of the built-in one (`DOCKTRINE_REGISTRY`) |
| `--dir DIR` | Install directory, default `/opt/docktrine` |
| `--port PORT` | Port to listen on, default `3000` |
| `--public` | Listen on every address rather than `127.0.0.1`. Without TLS in front, API keys cross the network in clear text |
| `--listen ADDR` | Listen on this address and port, e.g. `172.17.0.1:3000` |
| `--proxy-network NET` | Join this Docker network, where a reverse proxy forwards to `http://docktrine:3000` |
| `--no-proxy-network` | Don't look for a reverse proxy running in Docker |
| `--npm-email EMAIL` | NPM user Docktrine signs in as. The password is asked for, or read from `DOCKTRINE_NPM_PASSWORD` (`curl ... \| sudo DOCKTRINE_NPM_PASSWORD=... bash -s -- --npm-email ...`) |
| `--npm-url URL` | NPM's admin API as Docktrine reaches it, when the installer can't work it out |
| `--letsencrypt-email EMAIL` | Email for Let's Encrypt certificates |
| `--no-npm` | Don't set up Nginx Proxy Manager |
| `--version vX.Y.Z` | Install this release rather than the latest |
| `--upgrade [vX.Y.Z]` | Upgrade an existing install (see [Upgrades and backups](#upgrades-and-backups)) |
| `--force` | Allow going back to an older release |
| `--auto-update` / `--no-auto-update` | Turn [automatic updates](#automatic-updates) on or off; asked when neither is given |
| `--image REPOSITORY` | Pull from a mirror instead of `ghcr.io/zeptile/docktrine`; the tag is the version |
| `-y` | No questions (automatic updates go on unless `--no-auto-update`) |

Running it again is safe: it never overwrites `docker-compose.yml` or
`.env`, makes sure Docktrine is running, and offers an upgrade when there's
a newer release. Settings live in `/opt/docktrine/.env` afterwards; edit it
and run `docker compose up -d` there to apply.

Then:

1. **Put it behind your reverse proxy with TLS**, forwarding
   `docktrine.example.com` to the address the installer printed:
   `http://127.0.0.1:3000`, or `http://docktrine:3000` if it joined your
   proxy's network (see [step 5](#5-expose-the-ui-through-a-reverse-proxy)).
2. **Sign in** with the API key the installer printed and invite yourself
   (see [Users and API keys](#users-and-api-keys)). Once the key is saved
   somewhere safe, delete `data/initial-api-key`.
3. **Install the CLI**: `curl -fsSL https://docktrine.example.com/cli.sh | sh`
4. **[Add nodes](#add-nodes).**

## Manual setup

The installer does all of this; these are the steps to do it by hand, or to
bring your own SSH key. Start from a directory holding this repository's
`deploy/docker-compose.yml` and `deploy/.env.example`.

### 1. SSH key (optional)

Docktrine creates its own SSH key in `data/ssh/` on first start, and records
the host keys of nodes that join ([Add nodes](#add-nodes)) there, so there's
nothing to set up for new nodes.

To use a key of your own instead, or to reach nodes through a jump host,
put the key and an ssh config next to `docker-compose.yml`:

```sh
mkdir -p ssh data
ssh-keygen -t ed25519 -N "" -C docktrine -f ssh/id_ed25519
cp ssh/config.example ssh/config   # then edit the Host entries
```

At startup the container copies `ssh/` into place with the permissions ssh
requires, so the files' owner and mode on the gateway don't matter. A key in
`ssh/` wins over the generated one: it's the key new nodes are told to trust.

### 2. Nodes set up by hand (optional)

Skip this for nodes you add with an install command ([Add nodes](#add-nodes)).
For a node that already has Docker, create a user Docktrine connects as:

```sh
sudo adduser --disabled-password deploy
sudo usermod -aG docker deploy
```

Membership in the `docker` group is equivalent to root on that node, so this
user should only accept Docktrine's key: `data/ssh/id_ed25519.pub`, or
`ssh/id_ed25519.pub` if you brought your own.

Record each node's host key so connections are verified (Docktrine runs ssh
in batch mode and refuses unknown hosts):

```sh
ssh-keyscan node1.example.com >> ssh/known_hosts
```

Check the fingerprints against the nodes (`ssh-keygen -lf
/etc/ssh/ssh_host_ed25519_key.pub` on the node). The `known_hosts` entries
must use the names Docktrine connects with: for a `Host node1` alias in
`ssh/config` with `HostName node1.example.com`, use the HostName.

### 3. Configure

```sh
cp .env.example .env
```

Fill in `DOCKTRINE_URL` (the address the UI will have through your reverse
proxy, step 5), plus the NPM settings if Docktrine should create proxy hosts
for apps in Nginx Proxy Manager. Keep `.env` and `data/` private: `data/`
holds the database, the secrets master key (`secret.key`, unless
`DOCKTRINE_SECRET_KEY` is set), the first API key and the images of the
built-in registry.

App images go to Docktrine's [built-in registry](../docs/server.md#built-in-registry)
at `DOCKTRINE_URL`'s host; nodes pull from it with credentials Docktrine
gives them, so there's nothing to set up. To use an external registry
instead, set `DOCKTRINE_REGISTRY`, and `DOCKTRINE_REGISTRY_USER` and
`DOCKTRINE_REGISTRY_PASSWORD` if pulling needs a login.

### 4. Get the image and start

Releases are published as `ghcr.io/zeptile/docktrine:vX.Y.Z` (also tagged
`X.Y` and `latest`). Pin an exact release in `.env`, so upgrades happen when
you choose:

```sh
DOCKTRINE_IMAGE=ghcr.io/zeptile/docktrine:v0.1.0
```

Then:

```sh
docker compose up -d
docker compose ps        # should become "healthy"
cat data/initial-api-key # the first API key; delete the file once saved
```

The first key is named "Default API key". Rename it after whoever holds it,
then create one key per person and system (see [Users and API keys](#users-and-api-keys)).

To build the image yourself instead, from a checkout of this repository:

```sh
IMAGE=registry.example.com/docktrine:dev ./build.sh image
docker push registry.example.com/docktrine:dev
```

and set `DOCKTRINE_IMAGE` to it. Building on the gateway itself also works
(`./build.sh image` there, with no push).

### 5. Expose the UI through a reverse proxy

Docktrine listens on `127.0.0.1:3000` (`DOCKTRINE_LISTEN` in `.env`), so
put a reverse proxy with TLS in front of it:

- **Nginx Proxy Manager**: a proxy host such as `docktrine.example.com`
  forwarding to `127.0.0.1:3000`, with SSL and **Websockets Support** on
  (the browser console needs it). NPM usually runs in Docker, where
  `127.0.0.1` is NPM's own container. Either uncomment the `networks`
  section in `docker-compose.yml` with NPM's network (`docker inspect -f
  '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' <npm container>`)
  and forward to `docktrine:3000`, or, when NPM is on Docker's default
  bridge, set `DOCKTRINE_LISTEN` to the bridge's address (`docker network
  inspect bridge -f '{{range .IPAM.Config}}{{.Gateway}}{{end}}'`, often
  `172.17.0.1`) with the port, and forward there. Run `docker compose up -d`
  after either change.
- **Caddy**: `docktrine.example.com { reverse_proxy 127.0.0.1:3000 }`
- **Traefik**: a router for `docktrine.example.com` with a service URL of
  `http://127.0.0.1:3000` (or join its network, as for NPM).

Consider an access list or IP allowlist on top of the API key, since the key
controls every node. Log streaming already disables proxy buffering
(`X-Accel-Buffering: no`), so it works through Nginx unchanged.

Image pushes to the built-in registry send layers of any size, which Nginx
caps at 1 MB by default. In NPM, add this to the proxy host's **Advanced**
tab (in plain Nginx, to the `server` block):

```nginx
client_max_body_size 0;
proxy_request_buffering off;
proxy_read_timeout 900s;
proxy_send_timeout 900s;
```

Behind Cloudflare's proxy, uploads are capped at 100 MB; see
[the registry's proxy settings](../docs/server.md#reverse-proxy-settings).

## Add nodes

In the UI, open **Servers → Add server**, optionally name the node, and copy
the command it shows. Run it on the new machine:

```sh
curl -fsSL https://docktrine.example.com/join/dkj_... | sudo bash
```

The script ([scripts/install-node.sh](../scripts/install-node.sh)) shows what
it will do and asks before changing anything. Then it:

1. installs Docker from get.docker.com if it's missing (Ubuntu, Debian,
   Fedora, CentOS, RHEL, Raspberry Pi OS and the others it supports),
2. creates a `docktrine` user in the `docker` group that accepts Docktrine's
   SSH key, and makes sure the SSH server is running,
3. if ufw or firewalld is already on, allows the SSH port and the ingress
   port from the gateway's address (the one `DOCKTRINE_URL` points at; with
   ufw-docker it adds the matching `ufw route` rule too). It never turns a
   firewall on, and prints how to remove the rules at the end. Pass
   `--firewall-from <ip or cidr>` when the gateway's connections come from
   another address (NAT, a proxy in front of the UI), or `--no-firewall` to
   skip this. Cloud firewalls and security groups are up to you,
4. sends the machine's SSH host keys and addresses to Docktrine, which
   records the host keys, connects over SSH (trying the address the request
   came from, then the machine's own), adds the server and starts its
   ingress on port 8880. Progress shows in the terminal and in the UI.

The command points the node at `DOCKTRINE_URL`, or at the address you
opened the UI at if that's unset; the dialog lets you change it, and warns
when it's `localhost`, which no other machine can open. The command works
once, for an hour. If something fails, such as a firewall
blocking SSH from the gateway, the script says what to fix; run the same
command again afterwards. Script options go after `bash -s --`, e.g.
`curl -fsSL .../join/dkj_... | sudo bash -s -- --no-firewall`. Docktrine must be able to reach the node's SSH
port, and your reverse proxy the ingress port. When the gateway reaches the node at an
address the node can't see (a VPN or a jump host), set it under **Advanced**,
or pass `--address` to the script.

From the CLI, `docktrine servers join [name]` prints the same command.

### Adding a node by hand

For a node prepared as in [step 2](#2-nodes-set-up-by-hand-optional):

```sh
export DOCKTRINE_API_URL=https://docktrine.example.com
export DOCKTRINE_API_KEY=<key>

docktrine servers add --name node1 --host ssh://deploy@node1 \
  --ingress-host <host> --ingress-port <port>
docktrine servers health node1
docktrine servers ingress node1 --port 8880
```

- `--host` uses the name from `ssh/config` (or the real hostname).
- `servers ingress` starts Traefik on the node, listening on `--port`. Add
  `--bind 127.0.0.1` when the gateway reaches the node through an SSH tunnel.
- `--ingress-host`/`--ingress-port` are where the proxy on the gateway reaches that
  Traefik port: the node's address directly, or the gateway end of the
  node's tunnel. One tunnel per node covers every app on it.

The Servers page in the UI does the same (**Add server → Add it by its
Docker host**).

## Users and API keys

People sign in to the UI with a username and password; scripts and the CLI
use API keys. On first start there are no users yet, so sign in to the UI
with the key from `data/initial-api-key`, open **Access → People**, and
invite yourself with `admin` everywhere. An invite is a link, valid for 7
days, where the person chooses their password.

What each person can do comes from grants: a role (`viewer`, `deployer`,
`admin`, or one you define) on a scope, such as everywhere, one server, one
app or one environment. Teams hold grants for all their members. Every
change and sign-in goes to an audit log. See [Access and auditing](../docs/access.md).

Each person creates their own API keys (on their Account page, or with the
CLI); a key acts with its owner's access and stops working while the owner
is suspended or once they are removed. Keys made before there were users, or
with `create-key` below, have no owner and can do everything:

```sh
docktrine keys create alex-laptop   # prints the key once
docktrine keys create ci
docktrine keys list
docktrine keys revoke alex-laptop
```

Keys are stored hashed, so a copy of the database doesn't contain usable
keys. Until someone can sign in with a password, the last key can't be
revoked.

If you're locked out, from a shell on the gateway either make yourself an
admin (prints a fresh invite link) or create an admin key, from the
install directory (`/opt/docktrine` with the installer):

```sh
docker compose exec docktrine /app/docktrine-api invite alex
docker compose exec docktrine /app/docktrine-api create-key alex
```

## Upgrades and backups

### Automatic updates

The installer asks whether to turn them on (or take `--auto-update` /
`--no-auto-update`); the answer is `DOCKTRINE_AUTO_UPDATE` in `.env`, and
running the installer again with the other flag changes it. When on, every
night around 04:00 Docktrine installs the newest **patch or minor** release
of its major version (`v0.2.0` → `v0.2.1` or `v0.3.0`, not `v1.0.0`):

- it waits while a deploy or backup runs, an hour at most;
- it upgrades as below, backing up `data/` and `.env` first;
- if the new release doesn't become healthy, it restores that backup and
  starts the old release again, by itself.

Admins (`docktrine.update`) see the running release, what's available and
how the last update went on the dashboard, with an **Update now** button.
That works whether nightly updates are on or not.

It all runs on the host, from the installer saved as
`/opt/docktrine/install.sh`: `docktrine-update.timer` runs it nightly,
`docktrine-update.path` runs it at once when the button writes
`data/updates/request`, and both start `docktrine-update.service`
(`systemctl status docktrine-update`, `journalctl -u docktrine-update`).
Without systemd, `/etc/cron.d/docktrine-update` does the same. What the last
run did is in `data/updates/status.json`. A new major release always waits
for you: upgrade to it as below.

With the installer:

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/latest/download/install.sh | sudo bash -s -- --upgrade
```

`--upgrade v0.5.0` picks the release (add `--dir` if you installed
elsewhere). It pulls the new image, stops Docktrine briefly to back up
`data/` and `.env` to `backups/data-<old version>-<time>.tar.gz`, points
`DOCKTRINE_IMAGE` at the new release and waits for it to be healthy.
Re-running the installer without `--upgrade` offers the upgrade too.

It won't go back to an older release without `--force`, and going back
needs the backup: a release refuses a database that a newer one has opened.
`--upgrade v0.4.0 --force` restores `data/` from the newest
`backups/data-v0.4.0-*` backup, so whatever changed since that upgrade
(deploys, users, keys, secrets) is lost; the current state is backed up
first. Without such a backup it stops and says what to do.

To roll back an upgrade that failed (the installer prints these commands):

```sh
cd /opt/docktrine
docker compose down
mv data data.failed
tar -xzf backups/data-v0.4.0-20260101-120000.tar.gz   # data/ and .env, with the old DOCKTRINE_IMAGE
docker compose up -d
```

By hand: back up `data/` and `.env` (stop Docktrine first for a consistent
copy of the database), set `DOCKTRINE_IMAGE` in `.env` to the new release,
then:

```sh
docker compose pull && docker compose up -d
```

Some releases change the node ingress. Reinstalling it on each node takes a
second, and running apps keep running (their hostnames are briefly
unreachable). This release moves it to Traefik 3.6: earlier versions can't
see containers on Docker 29 or later, so reinstall it on every node:

```sh
docktrine servers ingress <node> --port <port> [--bind 127.0.0.1]
```

A node whose ingress predates route checks still deploys, falling back to a
fixed wait; deploy logs say when a reinstall would help.

Back up `data/` (and `.env`). Losing `secret.key` or `DOCKTRINE_SECRET_KEY`
makes every stored secret unreadable.

## Current limitations

- A compose service that changes is stopped before its replacement starts,
  so it is briefly down. Single-image apps swap with no downtime.
