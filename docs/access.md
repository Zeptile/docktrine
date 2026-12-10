# Access and auditing

Everyone signs in with their own account. What they can do depends on the
**grants** they hold, either directly or through a team. Every change and
every sign-in is written to an **audit log** that can't be edited.

Manage all of this under **Access** in the web UI. Only people who can
manage access everywhere, or read the audit log, see that page.

## Permissions

A permission allows one kind of action.

| Permission | Allows |
| --- | --- |
| `apps.view` | See environments, deploy history, logs, secret names and backups. Environment values in specs and compose files show as `••••••` without `apps.deploy`. |
| `apps.deploy` | Deploy, launch, roll back and update environments |
| `apps.deploy_host` | Also deploy what reaches the node or other apps. See [Host access](#host-access). |
| `apps.destroy` | Remove an environment, its containers and its routes |
| `secrets.write` | Set and delete secret values. Nobody can read a value back. |
| `backups.manage` | Take, restore and delete volume backups |
| `containers.view` | See containers and their details |
| `containers.control` | Start, stop and restart containers |
| `containers.create` | Run any container on a node |
| `containers.shell` | Open a shell inside a container |
| `servers.view` | See nodes and their health |
| `servers.manage` | Edit and remove nodes, install the ingress, prune images |
| `servers.shell` | Open a root shell on the node itself |
| `registry.pull` | See images in the [built-in registry](server.md#built-in-registry) and pull them |
| `registry.push` | Push images to the built-in registry |
| `registry.delete` | Delete tags from the built-in registry; granted everywhere, also free unused space |
| `users.manage` | Invite, suspend and remove people, and manage teams, roles and grants |
| `keys.manage` | See and revoke everyone's API keys |
| `audit.view` | Search and export the whole audit log |
| `import.run` | [Import from Portainer](import-portainer.md): read it, and take over and redeploy what it runs |
| `dashboard.view` | The [dashboard](dashboard.md): every node's usage history, deploys, backups and sign-ins |
| `docktrine.update` | See whether a new Docktrine release is out and [install it now](../deploy/README.md#automatic-updates) |

The last six are **administrative**. They only count in a grant that
applies everywhere; a narrower grant ignores them.

Some permissions are checked on something a scope may not reach.
`containers.create` and the `servers.*` permissions are checked on a node, so
a grant on an app or environment doesn't give them. `registry.*` is checked
on an app, so a grant on a node or an environment doesn't give it. The grant
form warns when part of a role does nothing where it's granted.

### Host access

A deploy needs `apps.deploy_host` on top of `apps.deploy` when it reaches
past its own containers and volumes:

- a setup command, which runs with the node's Docker socket;
- an image deploy's volume that is a host path, or a named volume another
  environment owns;
- in a compose file: `privileged`, host or another container's namespaces
  (`network_mode`, `pid`, `ipc`, `uts`, `userns_mode`, `cgroup: host`),
  `cap_add`, `devices`, `security_opt`, `sysctls`, `volumes_from`, bind
  mounts outside a Git stack's own files (any bind mount in an inline compose
  file), configs or secrets read from such paths, volumes that aren't the
  environment's own, and its own `traefik.*` or `docktrine.*` labels.

Any of these is as good as a root shell on the node, or another app's data or
hostnames. Admins have it; deployers don't, so a deployer scoped to an app
stays within that app. Rollbacks, updates, restores that redeploy, and
Portainer imports are checked the same way. A refused deploy says what it
asked for.

## Roles

A role is a named set of permissions. Docktrine has three built-in roles,
which can't be changed:

| Role | Permissions |
| --- | --- |
| viewer | `apps.view`, `containers.view`, `servers.view`, `registry.pull` |
| deployer | Everything a viewer has, plus `apps.deploy`, `apps.destroy`, `secrets.write`, `backups.manage`, `containers.control`, `containers.create`, `containers.shell`, `registry.push` (not `apps.deploy_host`) |
| admin | Every permission |

Under **Access → Roles** you can make your own roles, such as a
`release-manager` that can deploy but not destroy. A role that is still
granted to someone can't be deleted.

## Grants and scopes

A grant gives one role to one person or team, on a scope:

| Scope | Written as | Covers |
| --- | --- | --- |
| Everywhere | `*` | Everything |
| A node | `node:<name>` (or the older `server:<name>`) | The node, and every app and container running on it |
| An app | `app:<app>` | Every environment of the app, on any node, and its images in the built-in registry (`<app>` and `<app>/...`) |
| An environment | `env:<app>/<environment>` | That one environment |

A person can do something if any of their grants allows it on that
resource: their own grants, or the grants of any team they are in. Grants
only add access. Nothing takes it away.

Docktrine tells a container's app and environment apart by the
`docktrine.app` and `docktrine.env` labels it sets on deploy. Containers an
environment took over as they ran, such as a Portainer import, belong to it
by their IDs and compose project until a deploy replaces them. Containers
started some other way belong only to their node.

Two environments can't run as the same compose project: `shop` / `prod-db`
and `shop-prod` / `db` would both be `shop-prod-db`, so the second deploy is
refused.

Things you can't see are hidden, not just locked. Someone with `deployer`
on `app:shop` sees only shop's environments and containers in the lists.

> A person scoped to an app or environment can deploy it to any node.
> To keep work on one machine, grant on that node instead.

## Teams

A team is a group of people that holds its own grants. Every member gets
them. A person can be in several teams. Under **Access → Teams** you can
add and remove members, or grant the team a role.

## People

Invite someone from **Access → People**. You choose their username, their
grants and their teams, and you get a one-time link where they set a
password. The link is good for 7 days. **Reset password** makes a new link
and signs them out everywhere.

- **Suspend** blocks someone without losing anything. It ends their
  sessions and turns off their API keys at once. Their grants, keys and
  history stay, and **Reinstate** gives everything back.
- **Remove** deletes the account and its API keys. Their entries in the
  audit log stay.

Docktrine always keeps at least one active person who can manage access
everywhere. It refuses any change that would leave nobody, whether that is
removing a grant, suspending someone, or removing them. You can't suspend
yourself.

If everyone is locked out, `docktrine-api invite <username>` on the server
grants that person `admin` everywhere, reinstates them, and prints a new
invite link.

## API keys

An API key acts with its owner's access, and stops working while its owner
is suspended. To give a script or an assistant less access than you have,
invite a separate user with only the grants it needs, and make the key
under that user. Keys made with `docktrine-api create-key` have no owner
and can do everything.

## Audit log

The log records:

- **Changes.** Every request that changes something, by anyone: a person in
  the browser, an API key, or the [MCP server](mcp.md).
- **Security events.** Sign-ins, failed sign-ins, sign-outs, invites
  accepted, password changes, refused API keys, and attempts by suspended
  accounts.
- **Refusals.** Every request turned down for lack of a permission, with the
  permission that was missing. Reads are only logged when they are refused.
- **Shells.** When a container or node shell opens and closes, who opened
  it, and how long it lasted.

Each entry records who acted, how they connected (session, key name or
MCP), their IP address and browser, the action, its target, and the
outcome: done, refused or failed. Request bodies are never logged. Secret
changes record the key names, never the values.

The IP comes from `X-Real-IP` or `X-Forwarded-For` only when the request
arrives from a private or loopback address, such as your gateway. Otherwise
it is the address that connected.

Under **Access → Audit log** you can search by text, filter by category,
person, outcome and dates, and export what matches as CSV or JSON lines.
People without `audit.view` see only their own events, on their Account
page.

### Integrity

Each entry includes a hash of the one before it. Editing or deleting an
entry in the database breaks the chain from that point on. **Verify
integrity** re-checks the whole chain and names the first entry that
doesn't match. It can also be called at `GET /api/audit/verify`.

### Retention

Entries are kept for 365 days. Docktrine removes older ones when it starts,
then once a day. Set `DOCKTRINE_AUDIT_RETENTION_DAYS` to change this, or to
`0` to keep everything. Removing the oldest entries doesn't break the
chain.

## Upgrading

Accounts from before this version keep the access they had. On first start,
each user's old role becomes the same role granted everywhere.
