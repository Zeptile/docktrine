# Change log

What changed in each release, for the people who run Docktrine. The same text
is in the web UI, on the GitHub release and on Discord. How to write an entry:
[docs/releasing.md](docs/releasing.md#release-notes).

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
