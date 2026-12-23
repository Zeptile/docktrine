# Security

**Status:** planned · **Steps:** [progress](security-progress.md) ·
**Depends on:** [firewall](waf.md), [private network](private-network.md)

The time from a published CVE to a working exploit keeps shrinking, and
password attacks and phishing are cheap. This milestone assumes some app,
password or key will be compromised one day, and aims for two things: it
doesn't become the whole platform, and someone hears about it quickly.

## Alerts

Docktrine already opens and resolves alerts (`alerts` table, `OpenAlert`)
and shows them in the dashboard. This adds delivery.

- **Channels** have a type (webhook, email), settings, and a filter by kind
  and severity. Their secrets are encrypted like apps' secrets and never
  returned. Managing them takes `alerts.manage`, which admins have. A
  webhook's whole URL is one of its secrets (for Discord, Slack and ntfy it's
  enough to post with); only its server is shown. The signing key is the
  exception: shown once, when Docktrine makes it.
- **The queue is in the database,** written in the same transaction as the
  alert, so a restart neither loses nor forgets a message. Delivery is at
  least once; each message has an ID to drop repeats.
- **What is sent:** an alert opening, getting more severe, or resolving.
  Updates to an open alert aren't. A resolution goes to the channels that
  heard of the alert, whatever their filter: its severity may have dropped
  since. Things that happen once, such as a new
  admin, are events: sent, listed, never "open".
- **Bursts are grouped.** The first message goes at once; later ones of the
  same kind within a window (5 minutes) become one summary, with each
  subject once, as it is by then. They also wait while a message of that
  kind is being retried, so an outage doesn't pile messages up.
- **Retries** start after 30 seconds and double up to an hour; after a day
  the message is given up on.
- **Signature:** HMAC-SHA256 over a timestamp and the body, in headers, with
  a verification example in the docs.
- **Webhook addresses** are resolved and checked at each delivery:
  link-local and cloud metadata ones are refused, redirects aren't followed
  and no proxy is used. A saved token isn't sent to a new server.
- **A test** is a real delivery that isn't retried. A failed one opens no
  alert; one that gets through resolves the channel's alert and retries what
  is waiting.
- **A failing channel** (3 failures of a message, or one given up on) opens
  an alert in the dashboard and is announced on the other channels, never
  on itself.
- **Email** is plain text over SMTP. With STARTTLS or TLS the certificate is
  always checked, and STARTTLS is never skipped when it isn't offered. A
  password is never sent unencrypted, nor to a new server or port. Refusals
  are stored by code only: some servers repeat what they were sent.
- **When only some addresses are refused,** the message counts as sent, with a
  note: sending it again would repeat it to the others.
- **Heartbeat:** a GET to a chosen URL every few minutes, for any outside
  "dead man's switch" service. The URL is a secret. A failed ping is tried
  again after a minute, and 3 in a row open an alert. Each is written to the
  database first, so the pings also stop when that breaks.

## Keys

- `expires_at` and allowed addresses on `api_keys`, both optional. The API,
  MCP and the registry each look a key up today; one shared check replaces
  the three, so none can miss a rule.
- The address is the one Docktrine already logs (`middleware.ClientIP`).
- The default lifetime is a setting: 90 days unless changed. The first key
  after a lost password still comes from `create-key` on the server.

## Second factor

- Authenticator codes (TOTP, RFC 6238) with ten recovery codes, stored
  hashed. TOTP secrets are encrypted at rest. A used code is remembered
  until it lapses.
- After the password, a short-lived pending sign-in is issued, not a
  session. It can only finish or cancel the sign-in.
- Passkeys need HTTPS and a hostname, and are bound to it. Installs reached
  by address use codes, and moving Docktrine to another hostname means
  enrolling again; the UI says so. A passkey with user verification counts
  as both factors.
- `docktrine-api reset-2fa <user>` on the server removes a person's factors
  and sessions. It is audited and sends an alert.
- Changing or removing a factor ends the person's other sessions.

## Approvals for keys

A key can't tap a passkey, so its owner does, in the browser.

- A sensitive request made with a key answers with an approval link and
  does nothing. The approval is bound to the key, the method, the path and a
  hash of the body, works once, and lapses after ten minutes.
- The page shows what will run, in words. Only the key's owner can approve,
  after confirming as in step 10.
- The CLI waits and repeats the request. MCP returns the link, and the agent
  tries again.
- **Unattended keys** skip this, for CI. Making one is itself a sensitive
  action, and the keys list marks them. Keys that exist at the upgrade are
  unattended, so no pipeline breaks.

## Rate limits

- **In our own Caddy module,** beside `docktrine_waf`, so events, modes and
  bans are shared. It runs before the OWASP rules: a flood is refused before
  the costly inspection.
- **A limit** is a path prefix, optional methods, a number of requests, a
  period and a mode. Routes have a list; every matching limit counts. The
  unused `rate_limit` option in the route model is replaced.
- **A visitor** is an IPv4 address, or an IPv6 /64.
- **Trusted proxies:** `X-Forwarded-For` counts only from addresses an admin
  listed. The firewall's events and address rules use the same answer.
- **Refusals** are a 429 with `Retry-After`.
- **Memory is bounded,** with the oldest counters dropped first, and counters
  live outside the config, so a reload doesn't reset them.
- `max_requests` stays a load balancer setting: it protects a backend's
  capacity and doesn't judge visitors.

## Bans

- Enough limit hits or firewall blocks in a window bans the address: ten
  minutes at first, doubling up to a day. Hits in log-only mode don't count.
- The gateway decides and enforces at once; Docktrine stores the ban, lists
  it, and gives the list back after a restart.
- The allowlist wins over everything. Private and WireGuard addresses and
  trusted proxies are never banned.
- A wrong ban must not lock an admin out: Docktrine's own hostname is left
  out unless chosen, and bans can be lifted from the server.

## Scenarios for the rehearsal

1. A stolen password can't sign in, and the attempts raise an alert.
2. An expired key is refused by the API, MCP and the registry.
3. Password stuffing on one login path is limited, then banned, while other
   visitors use the app.
4. A burst of firewall blocks sends one message and one summary.
5. An admin who lost their phone and recovery codes gets back in from the
   server.
6. An upgrade with nothing configured behaves as the last release did.

## Open questions

- Grouping window, ban thresholds and the sign-in preset: settle them in
  steps 1, 12 and 13 by trying them.
