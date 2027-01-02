# Access and auditing

Everyone signs in with their own account. What they can do comes from the
**grants** they hold, directly or through a team. Every change and sign-in
goes to an **audit log** that can't be edited. Manage it all under
**Access** in the web UI.

## Permissions

| Permission | Allows |
| --- | --- |
| `apps.view` | See environments, deploys, logs, secret names and backups. Values in specs show as `••••••` without `apps.deploy` |
| `apps.deploy` | Deploy, launch, roll back and update environments |
| `apps.deploy_host` | Also deploy what reaches the node or other apps ([host access](#host-access)) |
| `apps.connect` | From one's own [devices](network.md#your-devices) or [`docktrine connect`](network.md#docktrine-connect), open the private services and [private hostnames](manifest.md#private-hostnames) of these environments |
| `apps.destroy` | Remove an environment, its containers and routes |
| `secrets.write` | Set and delete secrets. Nobody can read a value back |
| `backups.manage` | Take, restore and delete backups, and set where and when an app is backed up |
| `databases.view` | See managed databases, how they are, their slowest queries without the values, and what was done to them |
| `databases.manage` | Create, start and stop managed databases, change their settings, users and extensions, take their snapshots, keep them in S3, restore them into a new database, import into them, and link apps to them. Linking also needs `apps.deploy` and `secrets.write` on the app, unless its deploy asked for the link. Importing the database in an app's stack needs `containers.shell` on the app, since it reads all that is in it |
| `databases.connect` | From one's own [devices](network.md#your-devices) or [`docktrine connect`](network.md#docktrine-connect), reach managed databases. Signing in takes a [user](databases.md#users-and-settings) too |
| `databases.console` | Open `psql` in a managed database as its superuser, with every app's data and the keys of its S3 storage (its Console tab, or `docktrine db console`). With `containers.shell`, a shell in its container too |
| `databases.destroy` | Destroy managed databases, delete their data and snapshots, restore them in place, and drop one of the databases in them |
| `containers.view` | See containers |
| `containers.control` | Start, stop and restart containers, and put an app in [quarantine](containers.md#quarantine) or lift it, except managed databases', which are started and stopped as databases |
| `containers.create` | Run any container on a node, without volumes unless `apps.deploy_host` is held there too |
| `containers.shell` | Open a shell in a container. One that reaches the node itself (privileged, host paths, the Docker socket, the node's own ports by `host_ports`) needs `apps.deploy_host` too |
| `servers.view` | See nodes and their health |
| `servers.manage` | Edit and remove nodes, install the ingress, prune images. Changing a node's address needs it everywhere |
| `registry.pull` | See and pull images in the [built-in registry](server.md#built-in-registry), and [deploy them](#images) |
| `registry.push` | Push images |
| `registry.delete` | Delete tags; granted everywhere, also free unused space |
| `routes.view` | See every [route](routes.md), the certificates, and the load balancer's status, settings and history. Without it, people see the routes of the apps they can view |
| `routes.manage` | Change custom and imported routes, certificates, the load balancer's settings and config, and migrate from NPM. Includes `routes.view` |
| `network.route` | With `routes.manage`, send custom routes to machines on the network, which aren't public ([below](#routing-to-the-private-network)) |
| `network.view` | See the [WireGuard network](network.md) and its members |
| `network.manage` | Turn the network on and off, move nodes onto it and off it, rotate keys, see and remove everyone's devices and set how long their keys last |
| `users.manage` | Manage people, teams, roles and grants |
| `keys.manage` | See, renew, limit and revoke everyone's API keys, and set how long new ones last |
| `audit.view` | Search and export the whole audit log |
| `import.run` | [Import from Portainer](import-portainer.md) |
| `dashboard.view` | The [dashboard](dashboard.md) |
| `alerts.manage` | Set the [heartbeat](alerts.md#heartbeat), and add, change, test and remove [alert channels](alerts.md#channels), which can be told about every app, route and node |
| `storage.view` | See the [destinations](operations.md#keeping-backups-elsewhere) of backups: where they are, whether they work and what goes there |
| `storage.manage` | Add, change and remove destinations, and set where every app's backups go. Another node's disk also takes `servers.manage` on it. Includes `storage.view` |
| `docktrine.update` | See and [install](../deploy/README.md#automatic-updates) new Docktrine releases |

The ones from `routes.view` down (the load balancer, the network and
administration) are **global-only**: they only count in a grant that applies
everywhere.

Some permissions are checked on something a scope may not reach:
`containers.create` and `servers.*` on a node (an app grant doesn't give
them), `registry.*` on an app (a node grant doesn't). Before a grant is
saved, the grant form shows what it would add to what the person or team
already has, and which of the role's permissions would do nothing there.
Choosing **Everywhere** for a role that reaches past one app (host access,
shells, creating containers, nodes, routes, the network, access, keys,
imports or updates) says so.

### Routing to the private network

Whoever has `routes.manage` without `network.route` can't make a custom route
to an address on the WireGuard network live, whichever way they try:

- saving one is refused, as is turning on one that exists, or moving its
  hostname to the load balancer,
- the import from NPM leaves out the hosts that forward there, and says so,
- reverting the load balancer is refused when the older version has such a
  route that was changed or deleted since,
- NPM's own address in the settings can't be there.

An app's route reaches its node there without it. A backend given by name is
looked up when the route is saved, so this doesn't stop a name whose address
changes later.

### Host access

A deploy needs `apps.deploy_host` as well when it reaches past its own
containers and volumes:

- a setup command (it runs with the node's Docker socket),
- a host-path volume, or a named volume another environment owns,
- [`host_ports:`](manifest.md#the-nodes-ports), ports of the node itself,
- a security profile, or settings, below [the node's minimum](containers.md#a-nodes-minimum),
- in compose: `pull_policy: never` without a build, `privileged` (hooks and builds included), host namespaces,
  `cap_add` beyond the capabilities Docker gives anyway, `devices`,
  `security_opt` other than `no-new-privileges`, `sysctls`, `volumes_from`, a
  `runtime` other than [gVisor's](manifest.md#running-in-gvisor), bind
  mounts outside a Git stack's own files, other environments' volumes and
  networks (the shared `docktrine` network is fine), volume drivers and
  `driver_opts`, its own `traefik.*` or `docktrine.*` labels, and any
  service option Docktrine doesn't know to be harmless.

Most of these are as good as root on the node. Admins have it, deployers
don't, so a deployer scoped to an app stays inside that app. Rollbacks,
updates, restores and imports are checked the same way, and a refused
deploy says what it asked for.

### Images

Deploying an image from the [built-in registry](server.md#built-in-registry)
takes `registry.pull` on the app it belongs to: `shop/worker` is `shop`'s.
That goes for every image a stack runs, mounts or builds from, for running a
single container, and for rollbacks, updates and restores. Images from
elsewhere aren't concerned.

- A grant on an environment covers its own app's images there.
- A grant on a node covers the images that already run on it. The first
  deploy of an app there takes `registry.pull` on the app too.
- An app built on another app's image needs `registry.pull` on that one: give
  its deployers a role with it on `app:<that app>`.

Replicas that Docktrine starts again by itself aren't checked again.

Whoever deploys, an image can't set `traefik.*` or `docktrine.*` labels
itself (`LABEL` in its Dockerfile), since they could take another app's
hostname. Such a deploy is refused before anything changes; hostnames go in
Docktrine. Labels in a compose file need [host access](#host-access).

### What no stack can do

Compose runs on the Docktrine server, so whoever deploys, a stack can only
read its own files there:

- `env_file`, `label_file`, `include`, `extends` and build paths must stay
  inside the repository (or not be used, in a compose file sent on its own).
  Remote includes, `provider` services, `build.ssh` and local build caches
  are refused.
- Symlinks that lead out of the repository are left out.
- `${VAR}` reads the stack's `.env` and what is set in Docktrine, never the
  server's own environment.

Git and `docker compose config`, which read a stack as it was written, also
run as a user of their own in Docktrine's container, `docktrine-files`. It
can't read `data/`, the SSH keys, the registries' logins or Docker's socket.
Everything after that works from the resolved stack. At its start Docktrine
closes `data/` to other users, and logs a warning if that user can still read
one of these, for example a key in `ssh/` that everyone may read.

## Roles

| Role | Permissions |
| --- | --- |
| viewer | `apps.view`, `databases.view`, `containers.view`, `servers.view`, `registry.pull` |
| deployer | A viewer's, plus `apps.deploy`, `apps.connect`, `apps.destroy`, `secrets.write`, `backups.manage`, `databases.manage`, `databases.connect`, `databases.console`, `databases.destroy`, `containers.control`, `containers.create`, `containers.shell`, `registry.push`, `network.view` (only in a grant everywhere: it's global-only) |
| admin | Everything |

The viewer and the deployer don't have `routes.view`: they see their apps'
routes without it, and the rest shows internal addresses and who may connect
to them. To show someone everything, make a role with `routes.view`.

The built-in roles can't be changed. Make your own under **Access → Roles**,
such as a `release-manager` that deploys but can't destroy.

**New permissions reach the built-in roles on upgrade, but never custom
ones.** A custom role marks each permission that's newer than its last save
as **new**, in the table and in its form, without granting it. Saving the
role, with or without them, clears the mark. For roles saved by v0.3.1 or
older, Docktrine works this out from the audit log and the releases' dates,
so a role saved on an older release than the one running then may show
fewer than it should.

`routes.manage` includes `routes.view`, and `network.route` does nothing
without `routes.manage`: the role form shows both.

## Grants and scopes

A grant gives a role to a person or team on a scope:

| Scope | Written as | Covers |
| --- | --- | --- |
| Everywhere | `*` | Everything |
| A node | `node:<name>` | The node and everything running on it, managed databases included |
| An app | `app:<app>` | Every environment of the app, on any node, and its registry images |
| An environment | `env:<app>/<environment>` | That environment |
| A managed database | `db:<name>` | That database, on any node. Not its container as a container |

Grants only add access; any grant that allows something is enough. What you
can't see is hidden, not just locked: a deployer on `app:shop` only sees
shop.

> Someone scoped to an app can deploy it to any node. To keep work on one
> machine, grant on that node instead.

Containers belong to an app by the `docktrine.app` and `docktrine.env`
labels set on deploy (imported ones by their IDs until redeployed). Others
belong only to their node.

## Teams

A team holds grants for all its members. People can be in several teams.

A person's panel shows **what they can do**: every permission their grants
and teams add up to, where it counts, and which grant or team it comes from.
A grant that a wider one covers is left out.

## People

Invite people from **Access → People** with their grants and teams; they get
a link, good for 7 days, to set a password. **Reset password** makes a new
link and signs them out.

- **Suspend** ends their sessions and turns off their keys and their
  [devices](network.md#your-devices), keeping everything. **Reinstate**
  gives it back.
- **Remove** deletes the account, its keys and its devices. Audit entries
  stay.

Docktrine always keeps at least one active admin and refuses changes that
would leave none. If everyone is locked out, `docktrine-api invite
<username>` on the server makes that person an admin and prints an invite.

## Viewing as someone else

An admin can see Docktrine as someone else does, to check what a grant
really shows or to help them find something. Choose **View as**:

- on a person's panel in **Access → People**,
- on a team in **Access → Teams**: a member who has only the team's grants,
- over a role in **Access → Roles**: someone who has only that role, granted
  everywhere,
- next to an API key on your **Account** page.

Every page then shows exactly what they get, with a bar at the top that says
who you're viewing as. **Stop viewing** brings you back. It's for that browser
tab only.

- **It's read-only.** Changes and shells are refused, whatever they may do
  themselves, so nothing can be done in their name.
- **Only admins can**: whoever has every permission everywhere, signed in to
  the web UI. An API key can't.
- **It's in the [audit log](#audit-log)** under the admin's name, once an hour
  for each one they view as.
- Requests [waiting for a key owner's approval](#approving-what-a-key-does)
  stay hidden, since they can hold secret values.
- Suspended people and expired keys see nothing, so there's nothing to view.

## Second factor

With a second factor, a stolen password isn't enough to sign in. There are
two kinds, and you can have both. Everyone sets up their own under
**Account → Second factor**:

- A **passkey** signs you in with a fingerprint, face or PIN, on a computer, a
  phone, a security key or in a password manager. It counts as both factors:
  **Sign in with a passkey** asks for no username or password. Add several,
  each with a name, so that losing one device doesn't matter.
- **Authenticator codes** come from an app on your phone or in your password
  manager, and are asked for after your password. Scan the QR code, then enter
  the code the app shows.

The first one you set up comes with ten **recovery codes**. They're shown once,
and each signs you in once, after your password, if you lose the rest.

- **Passkeys need HTTPS and a hostname.** Where Docktrine is opened by its
  address, use codes. A passkey belongs to the hostname it was made on: after
  moving Docktrine to another one, sign in with a code or recovery code and
  add new ones. Before a move, check that everyone has one or the other.
- **Each code works once,** and 10 wrong ones in 15 minutes, for one account
  or from one address, stop further tries for a while. A recovery code or
  passkey still works when it's the account's tries that ran out.
- **Changing anything here** [asks for it again](#confirming-that-its-you),
  and signs out your other browsers.
- **API keys aren't asked for a second factor,** and can't change these
  settings. `docktrine whoami` says whether you have one.
- **A new password doesn't skip it:** after **Reset password** or
  `docktrine-api invite`, the link still ends with the second factor. Until
  the new password is chosen, passkeys don't sign in either.
- For codes, the server's and the phone's clocks must agree within 30 seconds.

### Requiring one for everyone

Whoever manages access everywhere can choose **Require it** under **Access →
People**, signed in to the web UI (an API key can't). From then on:

- Someone without a second factor sets one up at their next sign-in, before
  they get in. New people do it right after choosing their password.
- Sessions go on, for up to 30 days. To make someone set it up now, suspend
  and reinstate them: that signs them out.
- Nobody can remove their last one.
- API keys keep working.

Whoever knows the password of someone without a second factor could set up
their own first, so choose this early. Making it optional again sends a
`second-factor-removed` [alert](alerts.md#security-and-upkeep).

### Locked out

Whoever has a shell on the server can remove someone's passkeys, codes and
recovery codes. It signs them out everywhere, is written to the audit log, and
sends the same alert:

```sh
docker compose exec docktrine /app/docktrine-api reset-2fa alex
```

If everyone needs a second factor, they set up a new one after their password.

The secrets of authenticator apps are encrypted with the server's
[secret key](server.md), like app secrets. If that key is lost, only passkeys,
recovery codes and `reset-2fa` work.

## Confirming that it's you

Someone at your unlocked browser, or with a copy of its session, shouldn't be
able to do lasting harm. So in the web UI some actions ask for your passkey, or
your password and a code, when you didn't sign in or confirm in the last 5
minutes. Without a second factor, your password is enough. They are:

- opening a **shell** in a container,
- **deploys with host access** (what needs `apps.deploy_host`), creating a
  container with volumes, and imports or restores that deploy again,
- **destroying** a managed database or one in it, restoring one in place, and
  keeping or undoing that restore, and importing the database of an app,
- **giving access**: grants, invites, password resets, reinstating someone,
  adding to a team, changing a role, and whether everyone needs a second factor,
- **new API keys**, and changing a key's owner, expiry or addresses,
- **lifting a [quarantine](containers.md#quarantine)**,
- **lowering a node's [security minimum](containers.md#a-nodes-minimum)**, and creating a container below one,
- changing or removing an **alert channel** or the heartbeat, since an intruder
  would silence those first,
- your own **second factor**.

The API enforces it, not only the page. Taking access away and stopping apps
never ask. With an API key, the key's owner
[approves the request](#approving-what-a-key-does) instead.

What a compose stack reaches is worked out before its deploy starts. Now and
then only the deploy finds out, on the node: it then fails before changing the
app, saying so, and deploying again asks.

## API keys

A key acts with its owner's access. To give a script or assistant less
access than you have, invite a user with only the grants it needs and make
the key under that user.

### Keys without an owner

Keys made before there were users, such as a new install's first one, have no
owner. They can do everything, and the audit log can't say who used them. They
keep working, but once there are users, each one is a warning on the Account
page and in `docktrine keys list`, and a `key-no-owner`
[alert](alerts.md#security-and-upkeep), until you give it to someone or revoke
it:

```sh
docktrine keys assign ci alex
```

The same is under **Account → API keys → Assign**, with `keys.manage`.

- From then on the key does what its owner can, no more: check that their
  access covers what uses it. The key itself stays the same.
- Suspending or removing the owner stops the key. For CI, assign it to a user
  made for that.
- It can't be undone, and a key that has an owner can't move to someone else:
  make them a new one.
- The key you're using can only go to an admin, so you don't lock yourself out.

On the server, `docktrine-api create-key <name>` needs `--owner <username>` once
there are users.

### Expiry and allowed addresses

A key can stop working after a time, and can work from some addresses only:

```sh
docktrine keys create ci --expires 30 --allow 203.0.113.0/24
docktrine keys renew ci                  # the default lifetime again, from now
docktrine keys renew ci --expires never
docktrine keys allow ci 203.0.113.7 2001:db8::/32   # replaces the list
docktrine keys allow ci any
```

The same is under **Account → API keys**. The API, the
[MCP server](mcp.md) and the registry refuse an expired key, and one used from
another address, with a message that says why; the audit log has them as
`auth.key_expired` and `auth.key_address`. A registry token Docker got with the
key stops working with it.

- **New keys last 90 days** unless you choose otherwise. `docktrine keys
  expiry 30` (or `never`) changes that default, with `keys.manage`. Keys that
  already exist don't change; those from before this existed don't expire.
- That includes `create-key` and the first key of a new install. If every key
  expired and nobody has a password, make a new one with
  [`create-key`](../deploy/README.md#users-and-api-keys) on the server.
- **Before a key expires**, its owner and whoever has `keys.manage` see a
  `key-expiry` [alert](alerts.md#security-and-upkeep) from 7 days ahead, until
  it's renewed or revoked. Keys made for 7 days or less don't warn.
- An expired key works again once it's renewed, unchanged.
- **The address** is the one the audit log shows for the key's requests. From
  behind a VPN or the private network that isn't your public one, so look
  there first. You can't shut out the key you're using.

### Approving what a key does

The [sensitive actions](#confirming-that-its-you) made with an API key wait for
its owner. The CLI prints a link and waits; an assistant gets the link over
[MCP](mcp.md) and shows it to you. The page says what the request does, why it's
sensitive and everything it sends. Approve it there, signed in as the key's
owner and confirming that it's you: the CLI goes on by itself, and the assistant
tries again.

- An approval is for that exact request, made with that key, and works once.
  Anything changed asks again. It lapses 10 minutes after the request.
- Only the key's owner can give it: not an admin, and not an API key.
- It covers the request, not what a branch, image tag or secret it names holds by
  the time it runs. Pin a commit or digest where that matters.
- Denying one refuses the same request until it would have lapsed. A key can
  have 10 requests waiting.
- Your own second factor, and whether everyone needs one, can't be changed with a
  key at all.

Nobody is there to approve what CI does, so make its key **unattended**:

```sh
docktrine keys create ci --unattended
docktrine keys unattended ci          # an existing key; --off to ask again
```

The same is under **Account → API keys**, and `create-key` on the server takes
`--unattended`. Making a key unattended is itself a sensitive action. Keys from
before approvals existed are unattended, so nothing that uses them changes: turn
it off for those on laptops and with assistants. A key without an owner is always
unattended, and stays so when it's given one.

For other API clients: the answer is a 403 with `approval` (`id`, `url`,
`expires_at`). Read `GET /api/approvals/{id}` with the same key until `status` is
`approved`, then send the same request again.

## Audit log

It records:

- **Changes**: every request that changes something, from the browser, a
  key or the [MCP server](mcp.md),
- **Security events**: sign-ins (and failures), password and
  [second factor](#second-factor) changes,
  [confirmations](#confirming-that-its-you), asked for and failed, [approvals](#approving-what-a-key-does), refused
  keys (unknown, expired or from another address), suspended accounts trying,
- **Refusals**, with the missing permission,
- **Shells**: who opened one, where and for how long,
- **[Viewing as someone else](#viewing-as-someone-else)**: which admin, and as
  whom.

Each entry has who, how (session, key or MCP), their IP and browser, the
action, the target and the outcome. Request bodies and secret values are
never logged. The IP comes from `X-Real-IP`/`X-Forwarded-For` only for
requests from a private address, such as your gateway.

**Access → Audit log** searches and filters by kind (sign-ins, deploys,
routes, the load balancer, the network, the registry, imports, updates and
more), and exports CSV or JSON lines. Changes to access, routes, the load
balancer and the network are marked as sensitive, as are refusals and
failures. A dry run (checking a route change without making it) is marked
as one.
People without `audit.view` see their own events on their Account page.

### Integrity

Each entry includes a hash of the one before it, so editing or deleting one
breaks the chain. **Verify integrity** (or `GET /api/audit/verify`) names the
first entry that doesn't match. Docktrine also checks every hour, and opens an
`audit-chain` [alert](alerts.md#security-and-upkeep) when one doesn't.

### Retention

Entries are kept 365 days. Set `DOCKTRINE_AUDIT_RETENTION_DAYS` to change
that, or `0` to keep everything. Removing old entries doesn't break the chain.
