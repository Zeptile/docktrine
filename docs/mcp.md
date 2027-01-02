# MCP server

Docktrine serves the [Model Context Protocol](https://modelcontextprotocol.io)
at `/mcp`, so an AI assistant such as Claude Code can list, deploy, update,
roll back, back up and destroy your apps, and run managed databases.

## Connect a client

Create an API key on your Account page, which also shows this command with
your server's address:

```sh
claude mcp add --transport http docktrine https://docktrine.example.com/mcp \
  --header "Authorization: Bearer dkt_..."
```

Any client with Streamable HTTP and custom headers works the same way
(`X-API-Key: dkt_...` works too).

## What the assistant can do

An assistant can do what its key's owner [can](access.md), nothing more, and
only sees the tools its key has permission for:

| Permission | Tools |
| --- | --- |
| none | `whoami`, `list_nodes`, `list_containers`, `list_apps`, `list_deployments`, `list_databases`, `list_routes`, `get_route`, `routes_state`, `route_traffic`, `test_route`, `firewall_events` (the [firewall](firewall.md)'s events, or counts by rule, route or client), `suggest_firewall_exclusions` (the [exclusions an app needs](firewall.md#finding-them), with the reasons; it asks you before adding any), `list_firewall_patches` (its [virtual patches](firewall.md#virtual-patches)) (each lists only what the key can see) |
| `servers.view` | `node_health` |
| `containers.view` | `get_container` |
| `apps.view` | `get_environment`, `get_logs`, `get_deployment`, `list_secrets` (names only), `list_backups`, `backups_overview` (how every app's [backups](operations.md#keeping-backups-elsewhere) are doing), `list_findings` ([CVE findings](firewall.md#vulnerable-images) in the images environments run, exploited ones first), `deploy_hold` (its [deploy hold](firewall.md#deploy-holds) and accepted risks), `list_links` ([links to private services](manifest.md#private-services), and live grants), `get_quarantine` (what a [quarantine](containers.md#quarantine) did, and what the app could read), `get_security` (its [security profile](manifest.md#security-profiles), its nodes' minimum and the latest try) |
| `apps.deploy` | `check_firewall` (what the [firewall](firewall.md#checking-before-a-release) would do with requests, before a release; nothing applied), `try_security` (a [stricter profile](containers.md#moving-an-app-to-a-stricter-profile), put back if it doesn't work; `dry_run` only checks), `list_catalog`, `inspect_image`, `inspect_stack`, `preflight`, `check_dns`, `deploy`, `update_environment`, `check_updates`, `rollback`, `scale`, `set_route_balancing` (an app route's balancing without a deploy, kept until the next one), `put_away_firewall_suggestion` (hide a [firewall suggestion](firewall.md#not-ours) that isn't the app's, with a reason, or show it again; ask the user first), `set_deploy_hold`, `accept_risk` (let the [deploy hold](firewall.md#deploy-holds) through a CVE until a date, with a reason; ask the user first), `approve_link`, `revoke_link` and `lift_link` (live grants on a [private service](manifest.md#private-services) the key may deploy; ask the user first) |
| `registry.pull` | `registry_overview`, `list_images` (images in the [built-in registry](server.md#built-in-registry)) |
| `secrets.write` | `set_secrets`, `delete_secret` |
| `containers.control` | `start_container`, `stop_container`, `restart_container`, `quarantine` and `lift_quarantine` ([cut an app off](containers.md#quarantine), and let it go on; ask the user first) |
| `backups.manage` | `create_backup`, `restore_backup`, `delete_backup`, `set_backup_places` |
| `apps.destroy` | `destroy_environment` |
| `databases.view` | `get_database` (how it is, and its last operations with their logs), `get_database_logs`, `get_database_contents` (its PostgreSQL databases, extensions and users), `get_database_settings`, `get_database_monitoring` (size, connections, lag, slowest queries and when the disk is full), `list_database_snapshots` |
| `databases.manage` | `create_database` (`dry_run` only checks the node), `start_database`, `stop_database`, `restart_database`, `set_database_settings` (memory, CPUs and PostgreSQL's settings; `dry_run` only checks them and says which need a restart), `set_database_alerts` (when its disk, replicas and connections alert), `upgrade_database` (to the newest minor version; `dry_run` says which that is, and what happens), `add_inner_database`, `set_database_extensions`, `add_database_user` (without a password, so that none gets into the conversation: get it with `docktrine db user password` or in the UI), `set_database_user_limit`, `remove_database_user`, `link_database` (a database, a user and a secret for an app; `apps.deploy` and `secrets.write` on it too, unless its deploy asked), `rotate_database_password` (deploys the app again), `add_database_replica` (a [replica](databases.md#read-replicas) on another node; `dry_run` only checks it; `databases.manage` on that node too), `rebuild_database_replica`, `remove_database_replica`, `promote_database_replica` ([makes it the primary](databases.md#promoting-a-replica); `dry_run` only checks; `force`, when the primary is lost, needs `databases.destroy` and the database's name as `confirm`), `take_database_snapshot`, `set_database_snapshots` (when they are taken and for how long they are kept, on the node or in S3), `restore_database` (a time or a snapshot, into a new database; `in_place` puts the database itself back, which needs `databases.destroy` and its name as `confirm`; `dry_run` only checks), `list_database_import_sources` and `import_into_database` ([copy](databases.md#import) the database in an app's own stack into a managed one; needs `containers.shell` on the app too; `dry_run` only checks. One at an address takes its password, so a person does that in the UI or with `docktrine db import`), `test_database_s3` (S3 itself is set up by a person, with `docktrine db s3 set` or in the UI: its keys don't belong in a conversation), `unlink_database` (keeps the data unless `delete_data`, which needs `databases.destroy`; `confirm` is `app/env`) |
| `databases.destroy` | `destroy_database`: keeps the data unless `delete_data`; `dry_run` says what goes and what stays, and `confirm` is the database's name. `drop_inner_database` deletes one PostgreSQL database in it, and `confirm` is `name/inner`. `confirm_database_restore` deletes the data that a restore in place replaced, and `undo_database_restore` goes back to it: `confirm` is the database's name |
| `servers.manage` | `install_ingress`, `prune_node`, `label_node`, `node_checks` and `gateway_checks` (what's [weak](containers.md#checking-a-nodes-security) on a node, or on the machine Docktrine runs on), `node_minimum` and `set_node_minimum` (its [least security profile](containers.md#a-nodes-minimum), and what runs below it), `container_checks` (what [runs there](containers.md#checking-what-runs-on-a-node) with more than it was deployed with, or reaches the node without being Docktrine's) and `accept_container`, `isolation_report` (who talks to whom on a node outside declared links, and the `private:` and `uses:` lines that would declare them), `set_isolation` ([isolation](network.md#isolation) on or off), `host_ports_report` (which containers open [the node's own ports](containers.md#the-nodes-own-ports), and the `host_ports:` lines that keep them open), `set_host_ports` (close them to the node's containers, but for what apps declare, or open them) |
| `routes.view` | `lb_status`, `lb_history`, `list_certificates`, `list_patch_candidates` ([patch candidates](firewall.md#patch-candidates): CVEs a virtual patch could be written for, with their advisories, versions, scores, templates and rules), `list_local_patches` ([local patches](firewall.md#local-patches) and the next free ID), `list_bans` (the visitors [banned](firewall.md#bans) now, by address or the request ID they were shown); and `list_routes`, `routes_state` and the like show every route, not only those of the key's apps |
| `routes.manage` | `skip_patch_candidate` (leave a CVE out of the candidates, or put it back), `test_firewall_patch` (run a patch on the gateway with its tests and the ordinary-traffic corpus, nothing applied), `add_firewall_patch` (test it and add it to this install, in detect first: a config change), `set_local_patch` (on, off or remove), `set_route`, `set_route_firewall` (a route's [firewall](firewall.md): mode, paranoia, body limit, exclusions, virtual patches off), `set_route_rate_limits` (its [rate limits](firewall.md#rate-limits), with a preset for sign-in pages), `add_ban` and `lift_ban` ([ban](firewall.md#bans) an address for some time; ask the user first), `add_firewall_exclusion` and `remove_firewall_exclusion` (one rule off on a route, or under a path, from an event), `delete_route`, `move_hostname`, `preview_npm_import`, `import_from_npm`, `lb_revert` (see [Routes](routes.md)) |
| `network.view` | `list_network`: the private WireGuard network, its members and the gateway's agent (no keys) |
| `network.manage` | `join_network` (move a node onto the network, its ingress and app routes with it), `remove_member` (move it back; `confirm` is the node's name), `set_member` (mark a node intermittent: asleep, not down, while it's away), `rotate_keys` (a new key for a node, falling back to the old one with no handshake; `confirm` is the node's name) |
| `network.route` | on top of `routes.manage`, what sends visitors to the WireGuard network: `set_route`, `move_hostname`, `import_from_npm` and `lb_revert` ([details](access.md#routing-to-the-private-network)) |
| any | `list_devices`, `add_device`, `renew_device`, `remove_device` ([your devices](network.md#your-devices); `add_device` takes a public key made on the device, so the private key stays there; `remove_device`'s `confirm` is its id; `list_devices` with `all` needs `network.manage`), `list_private_services` (what your devices and `docktrine connect` reach, from `apps.connect`) |
| `storage.view` | `list_destinations` |
| `storage.manage` | `add_destination`, `update_destination`, `check_destination`, `remove_destination` (`confirm` is its name) and `set_default_backup_places` |
| `alerts.manage` | `list_alert_channels`, `add_alert_channel`, `update_alert_channel`, `remove_alert_channel` (`confirm` is its id), `test_alert_channel` and `list_alert_deliveries`: [where alerts are sent](alerts.md); `get_heartbeat` and `set_heartbeat` (`action`: `set`, `ping` or `off`): [the heartbeat](alerts.md#heartbeat). A channel's URL, token and password are never returned, nor is the heartbeat's URL; a signing key Docktrine makes is, once |
| any | `list_keys`: your API keys (everyone's with `keys.manage`), when each [expires](access.md#expiry-and-allowed-addresses) and the addresses it works from; never the keys |
| any | `list_alerts`: what's wrong right now; the load balancer's alerts (certificates, the instance, pending routes, the firewall's `waf-blocks` and `waf-client`) only with `routes.view`, the network's (`network-member`, `network-hub`) only with `network.view`, replicas' (`replica-down`, `replicas-short`, `replica-replace-failed`) and `backup-failed` for environments the key can see, `node-unreachable` with `servers.view` on the node, `key-expiry` for the key's owner or with `keys.manage`, `key-no-owner` with `keys.manage`, and any other kind only for admins |

Tools that change routing (`set_route`, `set_route_firewall`, `set_route_rate_limits`, the exclusion tools, `delete_route`,
`move_hostname`, `import_from_npm`) take `dry_run`, which returns exactly what would change,
and `delete_route` needs `confirm` set to the route's name.

Each call is checked against its target, so a `deployer` on `app:shop` can
deploy shop and nothing else. To give an assistant less than your own
access, invite a user with only the grants it needs and make its key there.

## Security

- **API keys only.** Session cookies are ignored and other origins refused,
  so a web page can't act through a signed-in browser.
- **Same checks as the REST API**: every call goes through the same routes
  and permission checks, and changes land in the [audit log](access.md#audit-log).
- **Strict arguments**: a tool can't reach any route but its own.
- **Confirmation for what can't be undone**: `destroy_environment`,
  `restore_backup`, `delete_backup`, `quarantine` and `lift_quarantine` need `confirm` set to `"<app>/<env>"`,
  and clients ask before running them.
- **Approval for what's sensitive**: a deploy with host access, say, does nothing
  and returns a link for the key's owner to
  [approve](access.md#approving-what-a-key-does). The same call then goes through,
  once. Don't give an assistant an unattended key, which skips this.
- **Left out**: shells, a database's console (`docktrine db console`), users, making or changing API keys (an assistant could
  renew its own), adding nodes and raw containers.
  Use the UI or CLI for those. Devices are in: their keys are made on your
  own machine, and only the public key goes to Docktrine.
- **Write-only secrets**: `list_secrets` returns names only.

Treat an assistant's key like any credential and revoke it if it leaks.
`DOCKTRINE_MCP=false` turns MCP off.
