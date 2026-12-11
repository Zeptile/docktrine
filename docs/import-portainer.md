# Importing from Portainer

Docktrine can take over the stacks and containers a Portainer CE 2.x
instance runs, without stopping them or touching their data. It takes two
steps:

1. **Analyze.** Docktrine reads Portainer and shows a plan: which node each
   Portainer environment is, what each stack and container becomes, the data
   it keeps, and what can't be imported. Nothing changes.
2. **Apply.** For the items you pick, Docktrine records an environment that
   owns the running containers. Nothing restarts; the next deploy from
   Docktrine replaces them, with the same compose project and volumes.

Use the web UI (**Apps → Import from Portainer**), the CLI or the API. Only
admins everywhere can import ([why](#who-can-import)). Portainer is only
ever read, and its token isn't kept.

## Before you start

- **Add every machine as a Docktrine node.** Environments are matched to
  nodes by Docker engine ID; one whose machine isn't a node is skipped.
- **Create an access token for a Portainer admin** (My account → Access
  tokens). Other tokens see only some environments.
- **Start what's stopped.** A stopped stack has no containers to show where
  its data lives, so it isn't imported.

## From the web UI

Enter Portainer's address (e.g. `https://portainer.example.com:9443`) and the
token; tick *Accept a self-signed certificate* for Portainer's default one.

For each item the plan shows, and lets you change:

- its **app and environment** name (the stack or container name, and `prod`),
- **Leave running** (default) or **Redeploy now**,
- the **data kept where it is**: named volumes and bind-mounted directories,
- the **hostnames** found in Traefik labels or `VIRTUAL_HOST`,
- its **variables**, with likely secrets ticked to be stored encrypted,
- what Docktrine changes on its next deploy, and anything worth knowing.

Items that can't be imported show why and stay with Portainer. The plan is
good for 30 minutes. Press **Import** to apply and follow each item's log.

## From the CLI

```bash
export PORTAINER_TOKEN=ptr_...
docktrine import portainer --url https://portainer.example.com:9443
```

That prints the plan. Add `--apply` to import every ready item, after a
confirmation (`--yes` skips it):

```bash
docktrine import portainer --url https://portainer.example.com:9443 --apply \
  --only shop,blog --rename shop=shop/prod --redeploy blog
```

| Flag | |
| --- | --- |
| `--url` | Portainer's address |
| `--token` | The token (`PORTAINER_TOKEN` is safer: command lines are visible to others) |
| `--insecure` | Accept a self-signed certificate |
| `--apply` | Import; without it, it's a dry run |
| `--only a,b` | Only these stacks and containers |
| `--rename name=app/env` | Name an item's environment (`name=app` keeps `prod`) |
| `--redeploy a,b` | Back up, then redeploy these right away |
| `--no-hostnames a,b` | Don't route the hostnames found for these |
| `--skip-backup` | With `--redeploy`, don't back up first |

## From the API

| | |
| --- | --- |
| `POST /api/import/portainer/analyze` | `{"url", "token", "insecure"}` → the plan, with an `id` |
| `POST /api/import/portainer/apply` | `{"plan_id", "items": [{"key", "app", "environment", "mode", "hostnames", "secret_keys"}], "skip_backup"}` → a run. `mode` is `adopt` (default) or `redeploy` |
| `GET /api/import/runs/{id}` | A run's progress and logs |
| `GET /api/import/runs` | Recent runs |

Fields left out keep the plan's values; an empty `hostnames` routes none.
One import runs at a time. Both steps are in the audit log, never the token.

## What becomes what

| Portainer | Docktrine |
| --- | --- |
| Docker environment (standalone, agent, Edge agent) | The node with the same Docker engine ID |
| Swarm or Kubernetes environment | Not imported (compose stacks and containers on a Swarm member are) |
| Compose stack | A compose environment with the same **compose project name** |
| Stack variables | Environment variables; likely secrets become [secrets](manifest.md#secrets) |
| Container not in a stack | An image environment with the same image, command, variables, ports, volumes and binds. Settings a deploy wouldn't keep are listed in the plan |
| Named volume / bind mount | The same volume / the same host directory |
| Traefik `Host()` rules, `VIRTUAL_HOST` | Hostnames, routed by Docktrine's ingress |
| Published ports | Kept |
| Registries, users, teams | Not imported; the plan counts them |

A stack's compose file changes only as listed in the plan: existing volumes
are pinned by name as external, relative bind mounts become absolute paths,
`env_file: stack.env` becomes `.env`, and Traefik labels of routed services
are dropped (Docktrine's ingress routes them instead).

## Safety

The import is built so it can't lose data:

- **Volumes are never removed, pruned, recreated or renamed.** Tests run the
  whole import against a fake Docker engine that fails on any of those.
- **Taking over restarts nothing.** Applying only checks that the containers
  and volumes are still the ones planned, then records the environment.
- **The next deploy keeps the same volumes**, by project name and by
  volume name. Backups and restores cover exactly those volumes.
- **Purging never deletes imported data.** Destroying with purge removes
  only volumes Docktrine created later. The ones it took over are listed
  with the `docker volume rm` command to run yourself, once you're sure.
- **Redeploying backs up first**, and checks the backup reads back whole. If
  that fails, the item keeps running as it was.
- **Portainer isn't changed**, and running the import again is safe:
  imported items can't be applied twice.

### What isn't imported

These are refused with a reason rather than guessed at:

- **Anonymous volumes in a plain container** (a new container would get an
  empty one). In stacks, compose carries them over.
- **A volume shared between stacks or containers**, since one environment's
  restore or purge would reach the other's data.
- **Swarm and Kubernetes** stacks.
- **Edge agents that don't answer.** Open the environment in Portainer, then
  analyze again.
- **Stacks whose compose file can't be used as is**: several files, `build`,
  `extends` or `include`, other `env_file`s, or stacks Portainer didn't start.
- **Stopped stacks.**
- **Containers an image app can't reproduce**: privileged mode, devices, a
  custom entrypoint or user, host networking and the like. Write those as a
  compose stack and launch that.
- **Containers run by image ID**, Portainer itself, and Docktrine's own containers.

## Finishing the move

1. Import, and check each environment under Apps.
2. Deploy each one from Docktrine when convenient (or pick *Redeploy now*).
   A plain container is briefly down while it's replaced.
   For a stack whose images you build yourself, run `docktrine init` in its
   repo: it [takes the stack over](cli.md#taking-over-an-imported-stack),
   building the images there and pushing them to Docktrine's registry.
3. **Don't delete imported stacks in Portainer**: that removes the compose
   project Docktrine now runs, and may offer to remove its volumes. Once
   everything is moved, remove the Portainer container and its agents instead.

## Who can import

`import.run` counts only in a grant that applies everywhere: an import reads
every container and variable Portainer sees and can redeploy on any node.
The admin role has it.
