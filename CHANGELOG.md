# Change log

What changed in each release, for the people who run Docktrine. The same text
is in the web UI, on the GitHub release and on Discord. How to write an entry:
[docs/releasing.md](docs/releasing.md#release-notes).

## v0.5.1: Firewall on Docktrine itself (2026-12-25)

### Changed

- **Firewall on Docktrine's own address:** what its API needs is let through already, so there are no rules to exclude by hand, and new features work with it. Signing in and accounts are still inspected in full.

### Fixed

- With the firewall blocking on Docktrine's own address, databases couldn't be destroyed or have their settings changed.
- Destroying a database: the button turned gray for a moment at every refresh of the page. If the server refuses to say what would go, the drawer now says so, and can ask again.

### Upgrade notes

- Rules you turned off for Docktrine's own API aren't needed anymore. You can put them back.

## v0.5.0: Managed databases (2026-12-25)

### New

- **Managed databases:** create a PostgreSQL server on one of your nodes from the new **Databases** page, `docktrine db` or MCP. [Managed databases](https://github.com/Zeptile/docktrine/blob/main/docs/databases.md) is the guide.
- **Linked apps:** an app gets a database and user of its own, with the connection string as a secret. Link it from the UI, the CLI or `databases:` in `docktrine.yaml`.
- **Snapshots:** taken every day without stopping the database, on the node and, if you want, encrypted in S3-compatible storage. Restore to any moment they cover, into a new database or in place.
- **Import:** copy a PostgreSQL database that runs in an app or at an address. The source is only read, and the rows are compared.
- **Replicas:** read-only copies on other nodes. Promote one by hand, also when the primary's node is lost.
- **Upkeep:** minor upgrades with a way back, monitoring, and alerts through your channels.

### Changed

- The built-in viewer role sees databases. Deployers also manage them, open their console and destroy them. Custom roles get nothing until you add the permissions.
- Tables turn into cards on phones, and the pages share the same headers, tabs and drawers.

### Fixed

- Following the log of a quiet container kept its SSH session open after the page was closed.
- A warning from SSH could show up as an error at the end of a request that had worked.

### Upgrade notes

- Nodes pull a new image, `docktrine-dbtools`, for databases' snapshots. On an offline network, set `DOCKTRINE_DBTOOLS_IMAGE` to your mirror.

## v0.4.11: Change log (2026-12-24)

### New

- **Change log:** a button on the dashboard shows what changed in each release. When an update is available, admins can read its notes before installing it.
- **Release notes:** GitHub releases now start with the same notes, written for the people who run Docktrine.

## v0.4.10: View as (2026-12-24)

### New

- **View as:** admins can see Docktrine exactly as a person, team, role or API key sees it. It's read-only, for one browser tab, and recorded in the audit log.
- **Firewall patches:** virtual and local patches have their own tabs, with search and pages. A route's exclusions are grouped and searchable.

### Changed

- An environment with several routes shows one diagram with a lane per route, instead of a diagram each. Apps with only ports or private routes have one too.

## v0.4.9: Updater fix (2026-12-23)

### Fixed

- **Update now** and nightly updates failed with "Couldn't read the releases from github.com."
- Upgrades left the images of earlier releases on the disk. They're now removed before the new one is downloaded.

### Upgrade notes

- If **Update now** still fails with that message, run the installer once with `--upgrade`.

## v0.4.8: Security (2026-12-23)

### New

- **Alerts:** send them to email, Discord, Slack, ntfy or signed webhooks, with grouping and retries.
- **More alerts:** new admins, grants and keys, failed sign-ins, backups, nodes and the audit log.
- **Heartbeat:** an outside monitor can tell you when the server is down.
- **Second factor:** passkeys and authenticator codes, with recovery codes. Admins can require one for everyone.
- **Confirmation:** sensitive actions in the web UI ask you to confirm it's you.
- **Key approvals:** sensitive actions from the CLI or an assistant wait for the key's owner to approve them. CI keys can be set to skip this.
- **API keys:** set an expiry, limit them to certain addresses, and assign an owner to keys without one.
- **Rate limits and temporary bans:** available per HTTP route in the load balancer.

### Changed

- New API keys expire after 90 days by default, including CI keys.

### Fixed

- The dashboard's failed sign-in count always showed 0.
- The dashboard's "Review API keys" link led to a missing page.

### Upgrade notes

- Existing keys don't expire or ask for approval. Turn approval on with `docktrine keys unattended <name> --off`.
- Alert channels, the heartbeat, required second factor, rate limits and bans are off until you set them up.
- Behind a CDN or proxy, add it to the trusted proxies before turning on limits or bans.
- Custom roles need the new `alerts.manage` permission added by hand.
