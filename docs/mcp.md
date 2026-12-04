# MCP server

Docktrine serves the [Model Context Protocol](https://modelcontextprotocol.io)
at `/mcp`, so an AI assistant such as Claude Code can list, deploy, update,
roll back, back up and destroy your apps.

## Connect a client

Create an API key on your Account page (or with `docktrine keys create`), then:

```sh
claude mcp add --transport http docktrine https://docktrine.example.com/mcp \
  --header "Authorization: Bearer dkt_..."
```

Any client that supports the Streamable HTTP transport with a custom header
works the same way. `X-API-Key: dkt_...` is accepted as well.

## What the assistant can do

An assistant can do what its API key can, and nothing more. A key acts with
its owner's role:

| Role | Tools |
| --- | --- |
| viewer | `whoami`, `list_servers`, `server_health`, `list_containers`, `get_container`, `list_apps`, `get_environment`, `get_logs`, `list_deployments`, `get_deployment`, `list_secrets` (names only), `list_backups` |
| deployer | Also: `list_catalog`, `inspect_image`, `inspect_stack`, `preflight`, `deploy`, `update_environment`, `check_updates`, `rollback`, `set_secrets`, `delete_secret`, `start_container`, `stop_container`, `restart_container`, `create_backup`, `restore_backup`, `delete_backup`, `destroy_environment` |
| admin | Also: `install_ingress`, `prune_server` |

To give an assistant less than your own access, invite a separate user with
the role it should have (say, viewer) and create its key under that user.
Keys made with `docktrine-api create-key` have no owner and act as admin.

## Security

- **API keys only.** The endpoint ignores session cookies, so a web page
  can't use a signed-in browser to send it requests, and it refuses requests
  from a browser on another origin.
- **Same checks as the REST API.** Each tool call goes through the REST API's
  own routes, in process, with the same key. Every role check applies, and
  deployments and backups are recorded under the key's name.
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
