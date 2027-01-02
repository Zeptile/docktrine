# Launching apps from the UI

Apps you didn't write, such as Sentry or Uptime Kuma, need no repository or
`docktrine.yaml`. Under **Apps → Launch an app**, pick:

- **Container image**, e.g. `postgres:16`. Docktrine reads its config, fills
  in the port and points out where it keeps data.
- **Compose from Git**, a public repository such as
  `https://github.com/getsentry/self-hosted` (a branch, tag or file address
  works too). Docktrine suggests the service to route to and lists every
  variable the stack reads, with defaults and descriptions.
- **Paste compose**, for a single compose file.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/launch-dark.png">
  <img src="assets/screenshots/launch-light.png" alt="Known apps ready to launch, each with its tested version and what it needs">
</picture>

Or start from a **known app**: Uptime Kuma, n8n, Gitea, Umami, Plausible or
Sentry. That fills in a pinned, tested version, the routing, volumes, setup
command and variables, all still editable. They're also in the **Go to**
palette (Ctrl+K) and at `#/launch/<name>`.

The catalog is `internal/catalog/presets.yaml` (`GET /api/catalog`). To add
an app, copy a similar entry, pin a released tag, launch it once, and check
it with `DOCKTRINE_CATALOG_LIVE=1 go test ./internal/catalog/`.

## Secrets and generated values

The lock next to a variable stores it as an encrypted secret; names like
`*_PASSWORD` and `*_TOKEN` are locked by default. The dice button fills in a
random value, made in your browser, in the format the stack expects. Copy it
if you need it: it isn't shown after launch. When reconfiguring, it asks
before replacing a stored secret.

## What its containers may do

New apps get the `default` [security profile](manifest.md#security-profiles),
which nearly every image runs with. Under **Security**, choose another one, or
settings for one service of a stack. **Configure** has the same section for an app
that runs; to move one to `strict`,
[try it first](containers.md#moving-an-app-to-a-stricter-profile).

## How much it may use

**Memory and CPU** sets the [most an app may use](manifest.md#memory-and-cpu),
or each service of a stack. Empty is no limit, or what the compose file says.
The environment's page shows what each container uses of it.

## Where stacks live

Each deploy from Git fetches the branch, tag or commit and records the
commit, so a rollback runs exactly that commit again. Files go to
`/var/lib/docktrine/stacks/<app>-<env>` on the node, so relative mounts like
`./nginx.conf` work. Docktrine never deletes files there (stacks often keep
data beside their compose file), except when you destroy the environment
with its volumes.

**Configure** on an environment opens the same form to change and redeploy
it. For an app deployed from the CLI, its next CLI deploy replaces those
changes.

## Reaching an app without a hostname

**Publish a port** under **Hostnames and ports** opens a port on the node,
to try the app before it has a hostname. It works like
[`publish` in docktrine.yaml](manifest.md#publishing-ports). Remove the row
and deploy to close it.

## Preflight checks

The form checks the chosen node as you fill it in:

- **Limits**: the [memory and CPU limits](manifest.md#memory-and-cpu) you set,
  against what the node has.
- **Resources**: memory, CPUs and Docker version against what the stack
  needs (from its install script and compose reservations).
- **Ports**: published ports against what already listens on the node.
- **Security**: a [profile](manifest.md#security-profiles), or settings in the
  compose file, below [the node's minimum](containers.md#a-nodes-minimum), and
  [gVisor](manifest.md#running-in-gvisor) on the node for an app that wants it.
- **Hostnames**: the node's ingress, its address for the gateway, the load
  balancer (or Nginx Proxy Manager), and each hostname's DNS.

A failed check stops the launch unless you launch anyway; warnings don't.

## DNS check

Each hostname is looked up as you type:

- **Points to this gateway** (green).
- **Partly points elsewhere** (amber): some visitors reach the wrong place.
- **Points to another node** or **No DNS record yet** (red), with the record
  to create: an A/AAAA record to the gateway, or a CNAME to `DOCKTRINE_URL`'s host.
- **Proxied by Cloudflare** (amber): can't be checked.

Wildcards and preview templates are checked with a sample name. The check
never stops a launch, since records can come later; **Check again** looks
again. It's also at `GET /api/dns/check?hostnames=a,b`.

Docktrine finds the gateway's address from `DOCKTRINE_PUBLIC_IP`, else
`DOCKTRINE_URL`, else the address you opened the UI at. Set
`DOCKTRINE_PUBLIC_IP` ([server configuration](server.md)) when
`DOCKTRINE_URL` is behind Cloudflare or private.

## Setup commands

Some stacks need a step before `docker compose up`, like Sentry's
`install.sh`. A stack from Git can have a **setup command**; when the
repository has an `install.sh`, the form fills it in with options that keep
it from asking questions (for Sentry, it also offers to create the first
user).

It runs on the node in the stack's directory, in a `docker:cli` container
with the node's Docker and the environment's variables and secrets
(`COMPOSE_PROJECT_NAME` is `<app>-<env>`). If it fails, the deploy fails
before anything restarts. Its output is in the deploy log.

It runs on the first deploy and whenever the commit or the command changes,
or every deploy if you choose. Files it creates stay; repository files are
copied again each deploy, so it shouldn't edit those.

## Updates

Docktrine looks for newer versions of what runs: new commits on a stack's
branch (or a moved tag), and newer images behind tags like `latest` or `16`.
Commits and digests that are pinned never update. Previews aren't checked.

Checks run every six hours, or on **Check now**. They're light (`git
ls-remote`, a `HEAD` for the image digest, which doesn't count against
Docker Hub's limit) and back off from busy hosts. For GitHub and Codeberg,
you see how many commits are new, with a link.

Environments with an update are marked in the apps list. **Update** redeploys
the running settings at the newest version, as a normal deployment you can
roll back. Docktrine [backs it up](operations.md#backups) first unless
backups are off. A new commit reruns a setup command, and a migration it runs
isn't undone by rolling back; the page warns about it.
