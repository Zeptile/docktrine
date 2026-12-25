# Server configuration

Settings are environment variables; [deploy/.env.example](../deploy/.env.example)
is a commented template. To install, see [Running Docktrine on the gateway](../deploy/README.md).

| Variable | Purpose |
| --- | --- |
| `DOCKTRINE_URL` | Where people and nodes reach Docktrine, e.g. `https://docktrine.example.com`. Install commands for new nodes use it (otherwise the address the UI was opened at), and so do invite links printed by `docktrine-api invite`. |
| `DOCKTRINE_PUBLIC_IP` | Optional. The gateway's public IPs, comma-separated (IPv4 and IPv6), which app hostnames should resolve to. The [DNS check](launching.md#dns-check) otherwise uses what `DOCKTRINE_URL`'s host resolves to; set this when that host is behind Cloudflare's proxy or only has private addresses. |
| `DOCKTRINE_REGISTRY` | Optional. An external registry, like `ghcr.io/your-org`, that `docktrine deploy` pushes to instead of the [built-in registry](#built-in-registry). |
| `DOCKTRINE_REGISTRY_USER`, `DOCKTRINE_REGISTRY_PASSWORD` | Login for the external registry, if pulls need one. |
| `DOCKTRINE_BUILTIN_REGISTRY` | Set to `false` to turn the built-in registry off. On by default. |
| `DOCKTRINE_REGISTRY_HOST` | Optional. A hostname of the built-in registry's own, served over HTTPS by the same Docktrine, when `DOCKTRINE_URL`'s can't take large uploads (see [Cloudflare](#reverse-proxy-settings)). Defaults to `DOCKTRINE_URL`'s host. |
| `DOCKTRINE_NPM_URL`, `DOCKTRINE_NPM_EMAIL`, `DOCKTRINE_NPM_PASSWORD` | Only for installs still on Nginx Proxy Manager: its admin API, used to create proxy hosts and certificates. |
| `DOCKTRINE_LETSENCRYPT_EMAIL` | Contact address for new Let's Encrypt certificates. A new install also gives it to the load balancer (its ACME email on the Routes page). |
| `DOCKTRINE_ROUTER` | How app hostnames are routed on the first start: `lb` starts the [load balancer](../deploy/README.md#load-balancer), `npm` or empty leaves it off. Read only while no load balancer settings are saved; after that it's a setting on the Routes page. The installer writes `lb` when ports 80 and 443 are free. |
| `DOCKTRINE_NETWORK_ENDPOINT` | Turns on the [private network](network.md) on the first start, with this DNS name (pointing at the gateway) as its address. Once only: turned off later, it stays off. The installer writes it with `--wireguard-endpoint`; empty leaves the network off. `DOCKTRINE_NETWORK_PORT` (default 51820) and `DOCKTRINE_NETWORK_CIDR` (default `10.88.0.0/16`) go with it. |
| `DOCKTRINE_LOCAL_NODE` | `false` removes the `local` node Docktrine adds on its first start (only while nothing runs on it), for a container that has Docker's socket for the load balancer only. |
| `DOCKTRINE_NPM_CERTIFICATE_ID` | Optional, NPM only. Reuse an existing certificate, such as a wildcard, instead of requesting one per hostname. |
| `DOCKTRINE_SECRET_KEY` | Master key for secrets: 64 hex characters from `openssl rand -hex 32`. If unset, Docktrine generates `data/secret.key` on first start. Losing this key means losing every stored secret. |
| `CONFIG_PATH` | Where the database and keys are kept. Defaults to `data`. |
| `DOCKTRINE_STACKS_DIR` | Where nodes keep the files of compose stacks launched from Git. Defaults to `/var/lib/docktrine/stacks`. |
| `DOCKTRINE_REPLACE_AFTER` | How long a node is lost before its [replicas](routes.md#when-a-node-goes-away) are replaced on other nodes, e.g. `10m` (at least `1m`). Defaults to `5m`; `off` never replaces them. |
| `DOCKTRINE_UPDATE_INTERVAL` | How often to check environments for updates, and managed databases for newer minor versions, e.g. `12h`. Defaults to `6h`; `off` leaves only the checks you ask for. |
| `DOCKTRINE_PATCH_UPDATES` | `off` stops looking for newer virtual patch sets: the gateway keeps the set in its image. On by default. |
| `DOCKTRINE_PATCH_RELEASES` | Where to look for virtual patch sets: a GitHub releases API URL (a mirror). Defaults to Docktrine's releases on GitHub. |
| `DOCKTRINE_MCP` | Set to `false` to turn off the [MCP server](mcp.md) at `/mcp`. On by default; it only accepts API keys. |
| `DOCKTRINE_DATABASES_DIR` | Where nodes keep the snapshots of managed databases. Defaults to `/var/lib/docktrine/databases`. |
| `DOCKTRINE_DBTOOLS_IMAGE` | Optional. The image with the tools for databases' snapshots, instead of the one of this version; for a mirror on an offline network. |
| `DOCKTRINE_BACKUPS_DIR` | Where nodes keep backups of volumes. Defaults to `/var/lib/docktrine/backups`. |
| `DOCKTRINE_AUDIT_RETENTION_DAYS` | How long the [audit log](access.md#audit-log) keeps entries. Defaults to `365`; `0` keeps everything. |
| `DOCKTRINE_WAF_CANDIDATES` | `off` stops fetching the open vulnerability data behind [patch candidates](firewall.md#patch-candidates) (about 15 MB a day from CISA, FIRST, GitHub, Emerging Threats and OSV). |
| `DOCKTRINE_IMAGE_SCANNING` | `off` stops [scanning images](#scanning-images) in the built-in registry with Trivy. On by default. |
| `DOCKTRINE_VULN_FEEDS` | `off` stops fetching CISA KEV and EPSS once a day, which flag [findings](firewall.md#vulnerable-images) exploited in the wild. On with image scanning. |
| `DOCKTRINE_TRIVY_IMAGE` | Optional. The Trivy image to scan with, instead of the pinned one; for a mirror on an offline network. |
| `DOCKTRINE_BACKUPS_KEEP` | How many backups each environment keeps, unless it sets its own. Defaults to `5`. |
| `PORT` | Port the API and UI listen on. Defaults to `3000`. |

## Built-in registry

Docktrine keeps your app images itself, at its own address and behind the
same proxy and certificate as the UI:

```
docktrine.example.com/shop:1.4
docktrine.example.com/shop/worker:1.4
```

Nothing to set up: it's HTTPS, and nodes pull with a short-lived credential
given on each deploy. `docktrine deploy` pushes there unless
`DOCKTRINE_REGISTRY` is set. Images live in `data/registry`, so backing up
`data/` covers them. The **Registry** page shows repositories, tags, sizes,
who pushed them and what runs them.

### Logging in

Use an API key as the password, with any username:

```sh
docktrine registry                      # logs Docker in with the CLI's key
docker push docktrine.example.com/shop:1.4
```

Or `docker login docktrine.example.com` with a key (**Registry → Push an
image** can make one just for Docker). UI passwords don't work here, since
Docker stores what it's given on disk. Docker's tokens last 15 minutes, so
revoking a key takes effect within that time.

### Who can do what

An image belongs to the app named by its first path component: `shop` and
`shop/worker` are app `shop`'s, covered by grants on `app:shop`.

| Permission | Allows | Built-in roles |
| --- | --- | --- |
| `registry.pull` | Pull, and see the Registry page | viewer, deployer, admin |
| `registry.push` | Push | deployer, admin |
| `registry.delete` | Delete tags; granted everywhere, also clean up | admin |

### Cleaning up

Deleting a tag doesn't free space at once, since layers can be shared.
**Clean up** on the Registry page removes layers and images nothing refers
to, and unfinished uploads. It never touches what an environment runs or
anything pushed in the last hour. Unreferenced layers are also cleaned daily.

### Scanning images

Docktrine scans every image pushed to the built-in registry for known
vulnerabilities with [Trivy](https://trivy.dev), which it runs as a short-lived
container (`docktrine-trivy`) on the gateway's Docker, one scan at a time and
on one CPU. On a push, Trivy lists what is in the image (an SBOM, kept in
Docktrine's database), then matches that list against its vulnerability
database. Once a day Docktrine updates the database and matches every stored
SBOM again, which takes about a second an image. Findings are kept per image
digest, and dropped when the image is deleted.

The database is about 150 MB to download each day (from `mirror.gcr.io`) and
2 GB on disk, in the `docktrine-trivy-cache` volume; images with Java
archives add Trivy's Java database (1.5 GB, fetched the first time one is
scanned). Trivy's own image is 260 MB. An install that can't reach the
mirror still builds SBOMs, and matches them once a database arrives.

What fails, on a full disk for example, is tried again after 3 hours. The
Firewall page's **Vulnerable images** tab says what failed and when it's
tried again; **Scan now** there (or `docktrine waf scan`, both with
`routes.manage`) doesn't wait.

`DOCKTRINE_IMAGE_SCANNING=off` turns scanning off. What each environment
runs and what was found in it: [Vulnerable images](firewall.md#vulnerable-images).

### Reverse proxy settings

Layers can be gigabytes, and Nginx caps request bodies at 1 MB. In Nginx
Proxy Manager, add to Docktrine's proxy host's **Advanced** tab (or a plain
Nginx `server` block):

```nginx
client_max_body_size 0;
proxy_request_buffering off;
proxy_read_timeout 900s;
proxy_send_timeout 900s;
```

Caddy and Traefik need nothing.

**Cloudflare** refuses bodies over 100 MB on Free and Pro plans (`413`). Give
the registry its own DNS-only (grey cloud) hostname, like
`registry.example.com`, pointing at the gateway and added to Docktrine's
proxy host, and set `DOCKTRINE_REGISTRY_HOST=registry.example.com`.

### Using an external registry instead

Set `DOCKTRINE_REGISTRY` (e.g. `ghcr.io/your-org`), plus
`DOCKTRINE_REGISTRY_USER`/`_PASSWORD` if pulls need a login. The built-in
registry keeps working alongside; `DOCKTRINE_BUILTIN_REGISTRY=false` turns
it off.

### Moving images from another registry

```sh
docker pull registry.lan:5000/shop:1.4
docker tag registry.lan:5000/shop:1.4 docktrine.example.com/shop:1.4
docker push docktrine.example.com/shop:1.4
```

For multi-platform images, use `docker buildx imagetools create -t
docktrine.example.com/shop:1.4 registry.lan:5000/shop:1.4`. Then unset
`DOCKTRINE_REGISTRY` and restart. CLI deploys pick up the new names on their
next deploy; apps launched from the UI keep theirs until changed under
**Configure**.
