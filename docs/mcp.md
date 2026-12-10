# MCP server

Docktrine serves the [Model Context Protocol](https://modelcontextprotocol.io)
at `/mcp`, so an AI assistant such as Claude Code can list, deploy, update,
roll back, back up and destroy your apps.

## Connect a client

Create an API key on your Account page (or with `docktrine keys create`), then
run this (the Account page shows it with your server's address, ready to copy):

```sh
claude mcp add --transport http docktrine https://docktrine.example.com/mcp \
  --header "Authorization: Bearer dkt_..."
```

Any client that supports the Streamable HTTP transport with a custom header
works the same way. `X-API-Key: dkt_...` is accepted as well.

## What the assistant can do

An assistant can do what its API key can, and nothing more. A key acts with
its owner's [access](access.md). The assistant only sees the tools whose
permission its key holds somewhere:

| Permission | Tools |
| --- | --- |
| none | `whoami`, `list_servers`, `list_containers`, `list_apps`, `list_deployments` (each lists only what the key can see) |
| `servers.view` | `server_health` |
| `containers.view` | `get_container` |
| `apps.view` | `get_environment`, `get_logs`, `get_deployment`, `list_secrets` (names only), `list_backups` |
| `apps.deploy` | `list_catalog`, `inspect_image`, `inspect_stack`, `preflight`, `check_dns`, `deploy`, `update_environment`, `check_updates`, `rollback` |
| `registry.pull` | `registry_overview`, `list_images` (images in the [built-in registry](server.md#built-in-registry)) |
| `secrets.write` | `set_secrets`, `delete_secret` |
| `containers.control` | `start_container`, `stop_container`, `restart_container` |
| `backups.manage` | `create_backup`, `restore_backup`, `delete_backup` |
| `apps.destroy` | `destroy_environment` |
| `servers.manage` | `install_ingress`, `prune_server` |

A key whose access covers only some apps or servers still sees these tools,
but each call is checked against its target. A `deployer` on `app:shop` can
deploy shop and nothing else.

To give an assistant less than your own access, invite a separate user with
only the grants it needs (say, `viewer` everywhere, or `deployer` on one
app) and create its key under that user. Keys made with
`docktrine-api create-key` have no owner and can do everything.

## Security

- **API keys only.** The endpoint ignores session cookies, so a web page
  can't use a signed-in browser to send it requests, and it refuses requests
  from a browser on another origin.
- **Same checks as the REST API.** Each tool call goes through the REST API's
  own routes, in process, with the same key. Every permission check
  applies, and each change is recorded in the [audit log](access.md#audit-log)
  under the key's name.
- **Strict arguments.** Names are checked before they go into a request, so
  a tool can't reach a route other than its own. Unknown arguments are an
  error.
- **Confirmation for what can't be undone.** `destroy_environment`,
  `restore_backup` and `delete_backup` need `confirm` set to `"<app>/<env>"`.
  These tools are also marked destructive, so clients ask before running
  them.
- **Left out.** Shells, users, API keys, adding or changing servers (SSH
  credentials) and creating raw containers aren't available over MCP. Use the
  web UI or the CLI for those.
- **Write-only secrets.** `list_secrets` returns names only. Request bodies
  for secrets and for MCP calls are never written to the log.

Treat a key you give an assistant like any other credential. Revoke it on
the Account page if it leaks. To turn MCP off, set `DOCKTRINE_MCP=false`.
