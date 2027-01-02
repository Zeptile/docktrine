# Change log

What changed in each release, for the people who run Docktrine. The same text
is in the web UI, on the GitHub release and on Discord. How to write an entry:
[docs/releasing.md](docs/releasing.md#release-notes).

## v0.5.6: Memory and CPU limits (2027-01-02)

### New

- **Memory and CPU limits:** `resources` in `docktrine.yaml`, or **Memory and CPU** when you launch or configure an app, caps what it may use, by service for compose apps. [Memory and CPU](https://github.com/Zeptile/docktrine/blob/main/docs/manifest.md#memory-and-cpu) is the guide.
- **What each container uses:** the environment's page shows its memory and CPU, next to its limits.
- **Databases in Links:** the Network page's **Links** tab also shows the managed databases you can see, and which apps open them.

### Changed

- A deploy that fails because an image app ran out of memory while starting says so, with its limit.
- Containers imported from Portainer as image apps keep their memory and CPU limits.
- In the **Links** tab, no background lines run through the apps any more.
- Docktrine's license is now Apache-2.0. It stays free and open source, and v0.5.5 and earlier stay available under MIT.

### Upgrade notes

- Nothing that runs changes: apps have no limit until you set one, and compose files keep their own.
- `resources` needs the new CLI too: run `docktrine update`.

## v0.5.5: A warning before updates (2026-12-31)

### New

- **Notice before an update:** a minute before an update stops Docktrine, everyone signed in sees a banner with a countdown, then a page that comes back by itself. It's the same for nightly updates, **Update now** and upgrades by hand.
- **Alert:** `docktrine-update` tells your [channels](https://github.com/Zeptile/docktrine/blob/main/docs/alerts.md) before the stop, and again when the update succeeded, failed or was rolled back.

### Changed

- Hostnames the load balancer doesn't know get a plain 404, one of five, and a certificate that no longer names Docktrine. Nothing there says what runs on the server.
- The dashboard shows when nightly updates really run, also if you [changed the time](https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#automatic-updates).

### Upgrade notes

- This update itself comes without a warning: v0.5.4 and earlier can't announce one. The next ones will.
- Updates take about a minute longer, and wait up to 10 minutes for a deploy that began meanwhile.
- Channels that take every kind and severity get the new alert. For others, add `docktrine-update` at severity `info`; at `warning` they only hear of updates that failed or were rolled back.

## v0.5.4: Firewall exceptions, found for you (2026-12-27)

### New

- **Suggested exclusions:** `docktrine waf suggest`, the Firewall page's **Suggestions** and MCP tell your app's own requests from attacks, among what the firewall refused, with the reasons and the lines for `docktrine.yaml`. You add them: nothing is ever excluded by itself. [False positives](https://github.com/Zeptile/docktrine/blob/main/docs/firewall.md#false-positives) is the guide.
- **Check before a release:** `docktrine waf check` runs a browser's recording, a list of requests or an OpenAPI 3 description through the firewall, on your laptop or [in CI](https://github.com/Zeptile/docktrine/blob/main/docs/firewall.md#in-ci). Passwords, tokens and cookies are taken out before anything is sent.
- **Alert:** `waf-suggestion` opens when a route in `block` refuses what looks like the app's own requests. Put away the ones that aren't, with a reason.
- **More on events:** how the app answered, how much the visitor used it before, and whether the request had a session.

### Upgrade notes

- No firewall setting changes. Suggestions start with the visitors who come after the load balancer is updated: requests from before can't be judged.
- `waf check` needs the updated load balancer, and `waf suggest` and `waf check` the new CLI: run `docktrine update`.
- A new alert can arrive if a route in `block` refuses an app's own requests. It goes to the channels you have.

## v0.5.3: Deploys that were cut off (2026-12-27)

### Fixed

- **Stacks after a restart:** if Docktrine restarted while a deploy was replacing a stack's containers, the next deploy could wait for minutes, fail and leave services down. It now removes what the first one left halfway, and keeps the data in the stack's volumes.

## v0.5.2: Container security (2026-12-26)

### New

- **Security profiles:** `security: strict`, `default` or `docker` in `docktrine.yaml` limits what an app's containers can do. New apps get `default`. [Container security](https://github.com/Zeptile/docktrine/blob/main/docs/containers.md) is the guide.
- **Try a stricter profile:** `docktrine security try` or the app's **Security** tab deploys it, watches it, and puts the old one back if it doesn't work, with the line that was missing.
- **Minimum per node:** a deploy below a node's least profile takes host access.
- **The node's own ports:** close them to containers, but for what an app declares with `host_ports:`. A report first shows who uses them.
- **gVisor:** `sandbox: gvisor` runs an app you don't trust on a kernel of its own.
- **Security page:** checks of your nodes, of the server and of what runs there, with what to do. Serious ones raise an alert.
- **Quarantine:** cut off an app that may have been taken over, and keep it as it is to look at.

### Changed

- The load balancer, the ingress and Docktrine's other containers run with only what they need. The ingress reads Docker through a filter instead of its socket.
- Git clones and compose files are read by a user of their own, which can't read Docktrine's data or keys.
- In compose files, `no-new-privileges` and `cap_add` of what Docker gives anyway no longer need host access.

### Fixed

- Many deploys at once on one node could fail with "Pool overlaps with other one on this address space".

### Upgrade notes

- Nothing that runs on your nodes changes. The Security page lists what's left to turn on, and [the guide](https://github.com/Zeptile/docktrine/blob/main/docs/containers.md#turning-it-on) has the order.
- Visitors wait about a second while the load balancer is replaced. If the new one doesn't serve, the old one is put back and an alert says why.
- Your `docker-compose.yml` isn't touched: add [these lines](https://github.com/Zeptile/docktrine/blob/main/deploy/README.md#what-docktrines-container-may-do) for the limits of Docktrine's own container.
- Installing the ingress now needs the `docktrine-wg` image on each node, on the private network or not.
- The installer closes the `ssh/` directory to other users. A key there that everyone may read raises a warning in the log.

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
