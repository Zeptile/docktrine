# Importing from Portainer

Docktrine can take over the stacks and containers a Portainer CE 2.x
instance runs, without stopping them and without touching their data.
An import happens in two steps:

1. **Analyze.** Docktrine reads Portainer and shows a plan: which
   Docktrine server each Portainer environment is, what each stack and
   container becomes, the volumes and directories it keeps, and what can't
   be imported and why. Nothing changes.
2. **Apply.** For the items you pick, Docktrine records an environment
   that owns the running containers. By default nothing restarts; the next
   deploy of that environment, from Docktrine, replaces the containers under
   the same compose project and with the same volumes.

It works from the web UI (**Apps → Import from Portainer**, or `#/import`),
the CLI, and the API. Imports need the `import.run` permission, which only
admins everywhere have (see [below](#who-can-import)).

Portainer itself is left alone: Docktrine only ever sends it `GET`
requests, and doesn't keep its token.

## Before you start

- **Add every machine as a Docktrine server** (Servers → Add server).
  Portainer environments are matched to servers by Docker engine ID, so an
  environment whose machine isn't a server yet is skipped, with a note
  saying so. Leave the Portainer agent running; the import doesn't need it
  gone.
- **Create a Portainer access token** for an administrator: in Portainer,
  My account → Access tokens → Add access token. A non-admin token sees only
  some environments.
- **Start what's stopped.** A stack that doesn't run has no containers to
  show where its data lives, so it isn't imported.

## From the web UI

Enter Portainer's address (such as `https://portainer.example.com:9443`)
and the token. Check *Accept a self-signed certificate* if Portainer uses
its default HTTPS certificate.

The plan lists each ready item with:

- its **app and environment** name (the stack or container name, and
  `prod`), which you can change;
- **Leave running** (the default) or **Redeploy now**;
- the **data kept where it is**: each named volume, used as it is, and each
  bind-mounted directory, at the same path;
- the **hostnames** found in its Traefik labels or `VIRTUAL_HOST`
  variables, each of which you can untick;
- its **variables**, with those that look like passwords, tokens or keys
  ticked to be stored as encrypted secrets;
- **what Docktrine changes** on its next deploy, and anything **worth
  knowing**.

Items that can't be imported are listed with the reason, and stay with
Portainer. Untick an item to leave it out. The plan is good for 30
minutes; read Portainer again after that.

Press **Import** to apply. The page follows each item and its log.

## From the CLI

```bash
export PORTAINER_TOKEN=ptr_...
docktrine import portainer --url https://portainer.example.com:9443
```

This prints the plan and changes nothing. Add `--apply` to import every
ready item, after a confirmation (`--yes` skips it):

```bash
docktrine import portainer --url https://portainer.example.com:9443 --apply \
  --only shop,blog --rename shop=shop/prod --redeploy blog
```

| Flag | |
| --- | --- |
| `--url` | Portainer's address. |
| `--token` | The access token; `PORTAINER_TOKEN` is safer, since other users of the machine can see command lines. |
| `--insecure` | Accept a self-signed certificate. |
| `--apply` | Import. Without it, the command is a dry run. |
| `--only a,b` | Import only these stacks and containers, by their Portainer names. |
| `--rename name=app/env` | Name an item's environment (`name=app` keeps `prod`). |
| `--redeploy a,b` | Back up, then redeploy these items right away. |
| `--no-hostnames a,b` | Don't route the hostnames found for these items. |
| `--skip-backup` | With `--redeploy`, don't back up first. |

## From the API

| | |
| --- | --- |
| `POST /api/import/portainer/analyze` | `{"url", "token", "insecure"}` → the plan, with an `id`. |
| `POST /api/import/portainer/apply` | `{"plan_id", "items": [{"key", "app", "environment", "mode", "hostnames", "secret_keys"}], "skip_backup"}` → a run. `mode` is `adopt` (the default) or `redeploy`. |
| `GET /api/import/runs/{id}` | A run's progress, with each item's status and log. |
| `GET /api/import/runs` | Recent runs. |

Leaving `app`, `environment`, `hostnames` or `secret_keys` out keeps what
the plan has; an empty `hostnames` list routes none. Only one import runs
at a time. Analyses and imports are in the audit log as `import.analyze`
and `import.apply`, with the Portainer address and the items, never the
token.

## What becomes what

| Portainer | Docktrine |
| --- | --- |
| Docker environment (standalone, agent or Edge agent) | The server with the same Docker engine ID. The hostname is used only when exactly one server has it and its engine can't be read. |
| Swarm or Kubernetes environment | Not imported. Compose stacks and plain containers on a Swarm member are. |
| Compose stack | A compose environment, keeping the stack's **compose project name**. The compose file is Portainer's, changed only as listed below. |
| Stack variables | Variables of the environment; those that look secret become [secrets](manifest.md#secrets). |
| Container not in a stack | An image environment with the same image, command, variables, published ports, volumes and binds. Settings a deploy wouldn't keep, such as a health check added at run time, resource limits, extra labels or a restart policy other than `unless-stopped`, are listed in the plan. |
| Named volume | The same volume, by name. |
| Bind mount | The same host directory. |
| Traefik `Host()` rules, `VIRTUAL_HOST` | Hostnames, routed by Docktrine's ingress to the port the labels name (`loadbalancer.server.port`, `VIRTUAL_PORT`) or the only port the container exposes. |
| Published ports | Kept: in the compose file for stacks, as `publish` for containers. |
| Registries, users, teams | Not imported. The plan counts them; add registries to Docktrine and invite people under Access. |

Changes made to a stack's compose file, each listed in the plan:

- Every named volume that already exists is **pinned by name as
  external**, so the deploy uses that exact volume and no compose command can
  remove it with the stack.
- Relative bind mounts (`./data`) become the **absolute host path** the
  running container mounts, since Docktrine keeps compose files elsewhere.
- `env_file: stack.env` becomes `.env`, where Docktrine writes the
  variables.
- With hostnames, the Traefik labels of the routed service are dropped:
  Docktrine's ingress routes it instead.

## Safety

The import is built so it can't lose data:

- **Volumes are never removed, pruned, recreated or renamed.** Nothing in
  the import calls a volume remove or prune, `compose down`, or removes a
  container with its volumes. Tests run the whole import against a fake
  Docker engine and a fake `docker` command that fail on any of those, and a
  scan keeps them out of the import's code.
- **Taking over restarts nothing.** Applying in the default mode only reads
  the node: it checks that the containers and volumes are still the ones
  the plan saw, then records the environment.
- **The next deploy keeps the same volumes.** Stacks keep their compose
  project name, and their volumes are pinned by name; containers mount
  their volumes by name. Imported environments' backups and restores cover
  exactly those volumes.
- **Purging never deletes imported data.** Destroying an imported
  environment with purge deletes only the volumes Docktrine created for it
  afterwards. The ones it took over, and any that existed when it did (a
  stack's anonymous volumes, say), are kept. The API (`kept_volumes`), the
  CLI and the destroy dialog list them with the command that removes them,
  to run on the server yourself once you're sure:
  `docker volume rm <volume>...`.
- **Redeploying backs up first.** *Redeploy now* takes a
  [backup](operations.md#backups) of the item's volumes and reads every
  archive back before replacing anything. If the backup or its check fails,
  the item stops there, still running as it was. Skipping it needs its own
  checkbox, or `--skip-backup`.
- **Portainer isn't changed.** Only `GET` requests are sent to it, and its
  token is used for the analysis and then dropped. A plan keeps nothing
  secret but the values of the variables it read, in memory, for 30
  minutes.
- **Running the import again is safe.** Imported items show as *already
  imported* and can't be applied twice.

### What isn't imported

These are refused, with the reason shown, rather than guessed at:

- **Anonymous volumes in a plain container.** A deploy starts a new
  container, which would get a new, empty volume. (In a stack, compose
  carries anonymous volumes over to the new containers; they're kept, but
  not backed up.)
- **A volume shared between stacks or containers**, since one
  environment's backup, restore or purge would reach the other's data.
  Directories shared this way are imported, with a warning.
- **Swarm and Kubernetes** stacks and environments.
- **Edge agents that don't answer.** They answer only while their tunnel
  is open: open the environment in Portainer, then analyze again.
- **Stacks Portainer can't give the compose file of**, made of several
  files, that `build` images, use `extends` or `include`, read `env_file`s
  other than `stack.env`, or mount relative paths nothing runs with.
- **Stacks that don't run**, and **compose projects Portainer didn't
  start** (their compose file isn't there to read; launch them in Docktrine
  from their file).
- **Containers whose settings an image app can't keep**: privileged mode,
  capabilities, devices, a custom entrypoint, user or working directory,
  host or container network mode, extra networks, and the like. Write those
  as a compose stack and launch that.
- **Containers run by image ID**, with no name to pull.
- Portainer itself, its agent, and Docktrine's own containers.

## Finishing the move

1. Import, and check each environment under Apps.
2. Deploy each imported environment from Docktrine when convenient, or pick
   *Redeploy now* while importing. From then on its containers are
   Docktrine's. A plain container is stopped just before its replacement
   starts, so it is briefly down; stacks are recreated by compose as usual.
3. **Don't delete imported stacks in Portainer.** Deleting a stack makes
   Portainer stop and remove its compose project, which is now the
   environment Docktrine runs, and Portainer may offer to remove its
   volumes too. When everything you want is imported, stop and remove the
   Portainer container (and its agents) instead. Portainer's own data
   volume holds only its settings.
4. Remove the stacks you didn't import from Portainer first, or keep them
   running as plain containers.

## Who can import

`import.run` is administrative: it counts only in a grant that applies
everywhere. An import reads every container and variable Portainer can
see, on every environment, and can redeploy on any server, so it isn't
something a grant for one app or server can limit. The admin role has it.
