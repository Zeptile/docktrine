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
- **Access and keys** are events, recorded in the transaction of the change.
  A new admin is whoever gains access management everywhere, however: a
  grant, a team, a changed role. That's one event, not a grant's too.
- **Sign-ins, backups and the audit log** are worked out from the database,
  every minute (the log hourly), so a restart neither misses nor repeats one.
  Usernames nobody has aren't sent on: they may be mistyped passwords. At
  most 20 addresses get an alert each; the rest share one.
- **Nodes** are read by the dashboard's sampler: two failures in a row, 5
  minutes apart, open an alert.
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
  the three, so none can miss a rule. Registry tokens name the key they were
  issued to and are checked against it too.
- The address is the one Docktrine already logs (`middleware.ClientIP`).
- The default lifetime is a setting: 90 days unless changed. The first key
  after a lost password still comes from `create-key` on the server.
- Renewing a key or opening it to more addresses is announced like a new key.
  An assistant can list keys over MCP, but not renew or change them.
- Keys without an owner keep working, each with an open alert once there are
  users. Only those can be given to someone, for good: moving an owned key
  would hand whoever holds it the new owner's access. Only `create-key` insists
  on an owner; a key made over the API by an ownerless key still has none, so
  that upgrades break nothing, and gets the same alert.

## Second factor

- Authenticator codes (TOTP, RFC 6238) with ten recovery codes, stored
  hashed. TOTP secrets are encrypted at rest. The period of the last code
  used is remembered, and codes from it or before are refused.
- Codes count towards the sign-in limits: 10 wrong ones in 15 minutes for one
  account, from anywhere, against 100 passwords. Whoever has the password can
  use those up, so recovery codes, which can't be guessed, only count per
  address.
- After the password, a short-lived pending sign-in is issued, not a
  session. It can only finish or cancel the sign-in.
- Passkeys need HTTPS and a hostname, and are bound to it. Installs reached
  by address use codes, and moving Docktrine to another hostname means
  enrolling again; the UI says so. A passkey with user verification counts
  as both factors: it signs in without a username or password, or is the second
  step after the password. One without is refused.
- The server checks the page's hostname against the passkey's own, not the
  request's. A subdomain, which browsers let use its parent's passkeys, may
  be an app someone deployed, so it's refused. The port isn't checked, since
  proxies don't all pass it on and cookies ignore it too.
- The challenge is in an encrypted cookie, bound to a purpose and person, and
  the server only remembers answered ones: asking for challenges, which takes
  no sign-in, fills nothing up. A counter that goes back is refused as a copy.
- The first factor of any kind brings the recovery codes; they go with the
  last.
- Requiring one is a setting for whoever has `users.manage` everywhere, from a
  browser session. Whoever has none gets a pending sign-in that can only
  enrol, never add to or replace a factor someone has. Sessions from before go
  on.
- `docktrine-api reset-2fa <user>` on the server removes a person's factors
  and sessions. It is audited and sends an alert.
- Changing or removing a factor is a sensitive action (below), and ends the
  person's other sessions. Removing one sends an alert.
- API keys sign in without a code and can't change factors, so the CLI and MCP
  only show whether someone has one.

## Confirming sensitive actions

- A session remembers when its person last proved that it's them: at sign-in,
  or with a passkey, or the password and a code (the password alone for whoever
  has no second factor). That holds for 5 minutes, for that session only, and
  for any sensitive action.
- After that the API answers 403 with `"confirm": true` and a reason, and does
  nothing. `POST /me/confirm` takes the proof, then the same request works. The
  permission is checked first, so nobody confirms for nothing.
- Sensitive is what gives someone lasting access or reaches a node: shells,
  host access, grants and what amounts to them (invites, resets, reinstating,
  team members, changed roles, requiring a second factor), new keys and wider
  ones, and one's own second factor. Taking access away isn't.
- Whether a stack needs host access is worked out before its deploy starts, by
  resolving it as the deploy does; if that can't be told, it asks. The deploy
  itself runs without host access until its person confirms, so what changes in
  between, or only shows on the node, is refused there.
- Wrong answers count towards the sign-in limits and the `sign-in-failures`
  alert.
- API keys get approvals instead (next).

## Approvals for keys

A key can't tap a passkey, so its owner does, in the browser.

- A sensitive request made with a key answers with an approval link and
  does nothing. The approval is bound to the key, the method, the path and a
  hash of the body, works once, and lapses after ten minutes. The query and the
  content type count too, and only JSON without repeated fields can be approved:
  the page and the handler must read the same thing.
- It covers the request, not what a branch or tag it names holds when it runs.
- Repeating a request that waits gives the same link, a denied one is refused
  until it lapses, and a key has at most 10 waiting. The request goes from the
  database once it's used or denied.
- The key only learns the state of its approval. What only a browser session may
  change (one's second factor, the sign-in setting) stays refused.
- The page shows what will run, in words. Only the key's owner can approve,
  after confirming as in step 10.
- The CLI waits and repeats the request. MCP returns the link, and the agent
  tries again.
- **Unattended keys** skip this, for CI. Making one is itself a sensitive
  action, and the keys list marks them. Keys that exist at the upgrade are
  unattended, so no pipeline breaks. So are keys without an owner, who would
  have to approve.

## Rate limits

- **In our own Caddy module,** beside `docktrine_waf`, so events, modes and
  bans are shared. It runs before the OWASP rules: a flood is refused before
  the costly inspection.
- **A limit** is a path prefix, optional methods, a number of requests, a
  period and a mode (off, detect, block: the firewall's words). Routes have
  a list, `rate_limits` in their options; every matching limit counts.
- **A preset, `sign-in`,** fills in what a limit leaves out: `POST /login`,
  10 a minute, block. The server expands it when it's saved, so changing the
  preset later doesn't change saved limits.
- **Set where the firewall is:** apps' routes only from `docktrine.yaml`,
  every other HTTP route (Docktrine's own too) from the UI, API, CLI and MCP.
- **Ahead of basic auth too,** so it also slows guessing those passwords.
- **A visitor** is an IPv4 address, or an IPv6 /64.
- **Trusted proxies:** `X-Forwarded-For` counts only from addresses an admin
  listed. The firewall's events and address rules use the same answer.
  The header is read from the right, so what a visitor wrote in it doesn't
  count, and the gateway refuses to trust networks wider than /8 (IPv6:
  /16). Private hostnames still go by the connection's address.
- **Counting** is a sliding window made of two fixed ones: small, and exact
  enough. A steady flow is held to the limit; two bursts in a row can pass
  up to twice as many. Refused requests don't count, so whoever waits
  gets through; those who don't are for bans.
- **Refusals** are a 429 with `Retry-After`.
- **Hits are events with rule 429** in the firewall's log. One visitor over
  one limit makes an event every 10 seconds, with how many requests it
  stands for, and all of them 10 a second: a flood must not push the
  firewall's other events out. Bans have to count hits in the handler, not
  from the events.
- **Memory is bounded** at 131,072 counters (18 MiB), with the least recently
  used dropped first, and counters live outside the config, so a reload
  doesn't reset them. A restart does.
- **It costs next to nothing:** 0.1 us and no allocation for one limit, 0.2 us for
  three, with the store full. On a gateway at 2,000 requests a second, three
  limits added about 2 us of CPU to a request's 85 and no latency that
  stands out of the noise; the firewall adds about 400 us
  ([measurements](../../lb/bench/README.md#rate-limits)).
- `max_requests` stays a load balancer setting: it protects a backend's
  capacity and doesn't judge visitors.

## Bans

- **Enough refusals in a window ban the visitor** (20 in 10 minutes), counted
  as rate limits count them: ten minutes at first, doubling up to a day,
  starting again after a week without. Limit hits and rule blocks count, in
  the handlers. Log-only ones don't, nor bodies over the inspection limit:
  large isn't hostile.
- **Off until turned on,** in the load balancer's settings (`bans`). Off, the
  config is what it was.
- **The gateway decides and enforces at once,** with a handler first in each
  route. Docktrine reads new bans every 10 seconds, stores them, lists them,
  and gives them all back after a restart. The policy and the bans go over
  the admin socket, not in the config: a ban loads no config, and a revert
  brings back no old allowlist.
- **Without Docktrine, a restarted gateway bans nobody** until it's back.
  Limits and rules still refuse. A state file of the gateway's own would be
  a second truth to merge.
- **Changes by hand are stored first,** then sent, and sent again until the
  gateway takes them.
- **The allowlist wins over everything.** Private and WireGuard addresses and
  trusted proxies are never banned.
- **A wrong ban must not lock an admin out:** Docktrine's own hostnames are
  left out unless chosen, bans can be lifted from the server, and safe mode
  has none.
- **Whoever stays under a limit is never banned.** Slow guessing takes a
  second, longer limit on the same path.
- **No alert of its own:** a ban is an event with rule 403, and
  `waf-blocks` and `waf-client` count it.
- **Bounded** at 20,000 bans. Past that nobody new is banned, rather than
  letting someone go.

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
