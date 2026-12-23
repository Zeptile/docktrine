# Security

**Status:** built · **Depends on:** [firewall](waf.md), [private
network](private-network.md) · **Using it:** [alerts](../alerts.md),
[accounts and keys](../access.md), [rate limits](../firewall.md#rate-limits)
and [bans](../firewall.md#bans) · **Measured:**
[rate limits](../../lb/bench/README.md#rate-limits) · **Steps:**
[progress](security-progress.md)

Alerts that reach someone, accounts that survive a stolen password, keys
that expire and ask before doing harm, and limits on what one visitor can do
to an app.

## Why

- **Exploits come sooner.** The time from a published CVE to a working
  exploit keeps shrinking, and password attacks and phishing are cheap.
- **Something will be compromised one day:** an app, a password or a key. It
  shouldn't become the whole platform.
- **Nobody was told.** Docktrine already opened alerts, but only showed them
  on its dashboard.

Not covered: outbound limits and hardened container defaults, off-node
backups, signed releases, runtime detection, blocklists and challenge pages,
single sign-on, and limits on TCP and UDP routes.

## Decisions

### Upgrades change nothing

With no channel, limit or new setting, sign-in, keys and the Caddy config are
what they were. Keys from before don't expire and are unattended, so no
pipeline breaks; only new keys last 90 days. The one thing an upgrade adds is
an alert in the dashboard for each key without an owner.

### Alerts

The queue is in the database. A message is written in the same transaction as its alert, so a restart
neither loses nor forgets one. Delivery is at least once, with an ID to drop
repeats. Sign-ins, backups and the audit log are read from the database
rather than reported as they happen, for the same reason.

- **Bursts are grouped by kind:** the first message goes at once, the rest of
  5 minutes becomes one summary. An attack is when alerts matter, and when
  one message per alert would hide them.
- **A resolution goes to whoever heard of the alert,** whatever their filter:
  its severity may have dropped since.
- **A failing channel is announced on the others,** never on itself.
- **Unknown usernames aren't sent on:** they may be mistyped passwords.
- **A saved secret isn't sent to a new server.** Whoever can edit a channel
  could otherwise read its token by pointing it at their own.
- **Webhook addresses are checked at each delivery,** after resolving them.
  Link-local and cloud metadata ones are refused; private ones aren't, since
  many receivers are there.

- **Silencing alerts is sensitive.** An intruder would start there, so changing
  a channel or the heartbeat needs confirming, and the channel's old address
  hears of it.

The **heartbeat** covers what a queue can't: a dead server. Each ping is
written to the database first, so the pings also stop when that breaks.

### Keys

The API, MCP and the registry looked keys up separately. One shared check
replaced the three, so none can miss a rule. Registry tokens name the key they
were issued to and are checked against it too.

Only keys without an owner can be given to someone: moving an owned key would
hand whoever holds it the new owner's access.

### Second factor

- **Passkeys, with authenticator codes as the fallback,** because passkeys
  need HTTPS and a hostname and some installs have neither.
- **A right password gives a pending sign-in, not a session.** All it can do
  is finish or cancel.
- **Codes are limited per account, recovery codes only per address.** Whoever
  has the password can use up the account's tries, and recovery codes can't be
  guessed, so the owner always has a way in.
- **A passkey counts only on the exact hostname it was made on.** Browsers let
  a subdomain use its parent's passkeys, and a subdomain may be an app someone
  deployed.
- **Recovery is a command on the server** (`reset-2fa`), not a link by email:
  whoever has a shell there has everything anyway.
- **Requiring one never adds to or replaces a factor someone has,** and
  sessions from before go on.

### Confirming sensitive actions

What gives lasting access or reaches a node needs proof from the last 5
minutes, by session. The API enforces it, so a copied session is worth little.
Taking access away never asks: nobody should be slowed down in an emergency.

Whether a compose stack needs host access is worked out before its deploy. The
deploy itself runs without it until confirmed, so what only shows on the node is
refused there.

### Approvals for keys

A key can't tap a passkey, so its owner approves in the browser.

- **An approval is for one exact request:** the key, method, path, query and
  body. It works once and lapses after 10 minutes. Only JSON without repeated
  fields can be approved, since the page and the handler must read the same
  thing.
- **It covers the request, not what a branch or tag it names holds** when it
  runs.
- **Only the owner can approve,** not an admin: it's their access.
- **CI has nobody to ask,** so a key can be unattended. Making one is itself a
  sensitive action.

### Rate limits

They run in our own Caddy module, beside `docktrine_waf`, to share its events and modes, and run before
the OWASP rules and basic auth: a flood is refused before the costly part. Three
limits add about 2 us of CPU to a request; the firewall adds about 400.

- **A visitor is an IPv4 address or an IPv6 /64,** what one subscriber gets.
- **`X-Forwarded-For` counts only from listed proxies,** read from the right,
  so what a visitor wrote in it doesn't matter.
- **Two fixed windows stand in for a sliding one:** small, and exact enough.
  Two bursts in a row can pass up to twice the limit.
- **Memory is bounded** (131,072 counters, 18 MiB) and lives outside the
  config, so a reload doesn't reset the counts.
- **Events are thinned** to one per visitor and limit every 10 seconds, or a
  flood would push out the rest of the log.
- **The `sign-in` preset is expanded when it's saved,** so changing it later
  doesn't change anyone's limits. `max_requests` stays a load balancer
  setting: it protects a backend and doesn't judge visitors.

### Bans

The gateway counts refusals and bans at once. Docktrine reads its bans every
10 seconds, stores them and gives them back after a restart. They go over the
admin socket, not in the config: a ban loads no config, and a revert brings
back no old allowlist.

- **No state file on the gateway:** it would be a second truth to merge. If it
  restarts while Docktrine is down, nobody is banned until Docktrine is back;
  limits and rules still refuse.
- **A wrong ban must not lock an admin out.** Docktrine's own hostnames are
  left out unless chosen, bans can be lifted from the server, and safe mode has
  none. Private addresses and trusted proxies are never banned.
- **Off until turned on,** because behind a CDN that isn't listed one bad
  visitor gets everyone banned.
- **Whoever stays under a limit is never banned.** Slow guessing takes a second,
  longer limit on the same path.

## Future improvements

Not part of this milestone, and not scheduled.

- **What the scope left out,** listed under [Why](#why). Off-node backups and
  outbound limits would help most against an app that is already compromised.
- **A slow limit in the sign-in preset,** such as 100 in 24 hours, once real
  installs show how many people share an address.
