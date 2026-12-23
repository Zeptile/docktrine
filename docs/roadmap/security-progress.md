# Security: progress

<!-- claude-steps: milestone=security -->

Alerts that reach someone, accounts that survive a stolen password, and
limits on what one visitor can do to an app. The design is in
[security.md](security.md); this is the order to build it in. One pull
request per step, in order, except that neighbouring steps tagged `parallel`
run at the same time.

## Scope

- **In:** alert delivery by webhook and email, a heartbeat; key expiry and
  allowed addresses, a second factor, passkeys, confirming sensitive
  actions; rate limits and temporary bans on HTTP routes. Each in the API,
  CLI, MCP and UI.
- **Out, for later milestones:** outbound limits and hardened container
  defaults; off-node backups; signed releases; runtime detection;
  blocklists and challenge pages; single sign-on; limits on TCP and UDP.
- **After the run, by hand:** the release, and turning things on for live
  installs.

## Decisions

Change one only with the reason in the notes.

- **Alerts first,** so the later steps have somewhere to report.
- **Channels:** a signed generic webhook first, with Discord, Slack and ntfy
  as formats of it; then SMTP.
- **New keys expire after 90 days** by default, like devices; this can be
  changed or turned off. Existing keys don't change.
- **Second factor:** passkeys, with authenticator codes as the fallback.
  Optional until an admin requires it. A locked-out admin recovers from the
  server's command line.
- **Keys and sensitive actions:** the key's owner approves in the browser,
  once per action. A key can be made unattended, for CI. Existing keys
  count as unattended.
- **Rate limits belong to the firewall for users** (its page, events and
  alerts) and run in the load balancer ahead of the OWASP rules. They have
  their own mode, so they work where the firewall is off.
- **Upgrades change nothing:** with no channel, limit or new setting, sign-in,
  keys and the Caddy config behave as before, golden files included.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; in
  `lb/docktrine`, if it changed, `go test -mod=mod -race ./...`; for the UI,
  `npm test` and `npm run build` in `web`, and Playwright on the changed
  screens in light, dark and phone width.
- Load balancer changes are also run for real with `lb/smoke-test.sh`. Test
  what must be refused as well as what must pass.
- Never touch the live gateway, its nodes or their apps, even to look. This
  shell's `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY` point at them, and so
  do the Docktrine MCP tools: run test CLIs with
  `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- Send test alerts only to a local listener or mail catcher, never to a real
  address or service.
- This repository is public: no real server, app or hostname. A weakness
  found on the way goes to the user, not into code comments, notes or pull
  requests.
- A new API endpoint comes with its permission check, audit event, tests and
  `./swagger-gen.sh`. Docs change in the step that changes the behaviour.

## Alerts

- [x] **1. Alert delivery.** Channels and a persistent delivery queue in the database, fed when an alert opens, worsens or resolves, plus one-off events that never resolve. Groups bursts, retries with backoff, and opens an alert when a channel keeps failing. Tested with a fake channel: a restart loses nothing, and a storm becomes one summary. [Design](security.md#alerts)
  - Tables and queries are in `internal/database/alert_delivery.go`, the
    worker in `internal/alerts`. `main.go` gives it no senders yet: step 2
    adds an `alerts.Sender` per type, and `alerts.EncryptSecrets` makes a
    channel's `Secrets`.
  - A sender's error is stored and shown: strip secrets from it. Go's
    `*url.Error` quotes the address, which for Discord or Slack is one.
  - `Message` has every change of a burst, unbounded: formats must truncate.
  - One pending message per channel and kind; the rest waits in the queue. A
    rejected message holds its kind back until it's given up on, after a day.
  - After giving up, `alert-channel` only resolves once a later message gets
    through, so step 2's test button should send a real delivery.
  - Saving a channel retries at once; turning it off drops what's queued.
  - `db.RecordEvent` is for things that happen once: a row of `alerts` with
    `event` set, listed with the resolved ones. The new `info` severity is for
    these. Kinds not decided on in `ListAlerts` are for admins only, so step 4
    decides who sees its own.
  - The web UI shows neither `alert-channel` nor events yet.
- [x] **2. Webhooks.** Signed generic webhook, and the Discord, Slack and ntfy formats. Channels with a test button and recent deliveries in the API, CLI, MCP and UI. Tested against a local listener that checks the signature, refuses and times out.
  - `internal/alerts`: `channels.go` has what every type shares (`Senders`,
    `Prepare`, `MergeSecrets`, titles and cutting to a size), `webhook.go` the
    formats. Email is a new `Type…` in `Senders` and `Prepare`; the API's
    body is already generic (`settings` and `secrets` by name).
  - The MCP tools, the CLI's `add` and the UI's form assume a webhook: email
    has to extend them.
  - New global permission `alerts.manage`. A custom role with every
    permission doesn't get it by itself, so it stops counting as admin.
  - A saved secret that's sent out mustn't follow a channel to another
    server: `MergeSecrets` asks for ntfy's token again. SMTP's password needs
    the same.
  - Steps 4 and 5: a new kind of alert also goes in `alertKinds`
    (`cmd/api/handlers/alert_channels.go`), or channels can't choose it.
  - Trap: cobra commands sharing a flag variable overwrite each other's
    default; a test now covers `alerts`. The load balancer's and network's
    checks resolve made-up alerts, so seed manual tests just before looking.
- [x] **3. Email and heartbeat.** SMTP channel with TLS, and a URL pinged on a schedule so an outside monitor notices a dead server. Tested with a local mail catcher and listener. <!-- step: parallel -->
  - **Notes (step 3):**
    - `internal/alerts/email.go` is the SMTP sender, `heartbeat.go` the pinger, with its one row in `internal/database/heartbeat.go`. Tables are only added, and nothing changes until a channel or the heartbeat is set.
    - `MergeSecrets` now also takes the settings before and after: a password doesn't follow a channel to another server or port.
    - SMTP refusals are stored by code only: servers may repeat what they were sent, a password included.
    - When only some addresses are refused, the sender returns a `PartlyError`: the delivery is `sent` with a `last_error`. Don't read `last_error` as "it failed".
    - STARTTLS is never skipped and there is no switch for self-signed certificates. `security: none` can't have a password.
    - The heartbeat isn't a channel: `/api/alerts/heartbeat` (PUT saves and pings at once), under `alerts.manage`. 3 failures in a row open a `heartbeat` alert (warning; only admins see it on the dashboard).
    - A ping is written to the database before it's sent, so pings stop when the database can't be written to. It says nothing about apps.
    - In the CLI and MCP, email is a "format" (`--email`, `format: email`); in the API it's the type `email`.
    - Trap: the CLI's `apiJSON` decodes into what you give it, and fields the answer omits keep their old value: use a fresh variable for each answer.
    - To test by hand: `axllent/mailpit` with `--smtp-require-starttls` or `--smtp-require-tls`, and the API started with `SSL_CERT_FILE` holding your test CA. Resolutions of a kind wait out the 5-minute window.
    - For the rehearsal (step 14): a real mail provider and a real monitor haven't been tried.
- [x] **4. Limits in the load balancer.** A handler ahead of the OWASP rules that counts requests per visitor by route and path, with off, log-only and block modes and hits in the firewall's event log. Includes trusted proxies, bounded memory, and counters that survive a config reload. Records its latency cost in the design. [Design](security.md#rate-limits) <!-- step: parallel -->
  - **Notes (step 4):**
    - `lb/docktrine/limit.go` is the handler, `limitstore.go` the counters (one per visitor and limit, process-wide). Docktrine's side is `internal/lb/ratelimit.go`: `options.rate_limits` replaces `rate_limit`.
    - Modes are `off`, `detect`, `block`, the firewall's words; "log-only" is `detect`. A limit without a mode is refused.
    - Limits sit ahead of basic auth too, so they cover its passwords.
    - Trusted proxies are `trusted_proxies` in the settings (API only so far). When set, address rules use `client_ip`, and X-Real-IP is the visitor; private hostnames still go by the connection.
    - Hits are events with rule 429 (`lb.RuleRateLimit`), left out of the block preview and not excludable. They do count for the `waf-blocks` and `waf-client` alerts, so no new alert kind.
    - Step 13: hits are logged once per 10 s per visitor and limit, 10 a second in all. Count hits for bans in the handler (where `take` refuses), never from events. A visitor is `visitorOf` (IPv4, or IPv6 /64).
    - Step 12: left are the UI, CLI, MCP `set_route` description, `docktrine.yaml` and generated routes (nothing sets theirs yet), and trusted proxies in the UI and CLI. `docs/firewall.md` says "for now through the API": update it. The UI's route form should keep limits it doesn't know (it copies `options`), not tested.
    - The gateway says `"rate_limits": true` in its state; without it limits aren't rendered and the plan warns.
    - Traps: `go vet -mod=mod` in `lb/docktrine` rewrites `go.mod`; check it out again. The benchmark ran on a busy machine: trust "small", not the digits.
- [x] **5. What gets sent.** Add the missing sources: new admins and grants, new keys, repeated sign-in failures, failed backups, unreachable nodes, a broken audit chain. Existing alerts (firewall, CVEs, certificates, network) go through too. Choose per channel by kind and severity. A test triggers each source and sees it arrive once. (Step 1's notes call this step 4.)
  - Kinds, the events' wording and the queries are in
    `internal/database/alert_sources.go`; `handlers/watch.go` opens and
    resolves the rest. Choosing by kind and severity was already there.
  - `new-admin`, `new-grant` and `new-key` are events in the change's own
    transaction. Any other change that gives access must run inside
    `announceAccess`; `AddTeamMember` and `UpdateRole` now take who did it.
    "Admin" there is whoever has `users.manage` everywhere.
  - Step 6 and 7: a key made or renewed any other way than `CreateAPIKey`
    needs `announceKey`. The first key of a new install isn't announced.
  - Step 8 and 9: `FailedSignIns` counts the audit actions `auth.login_failed`
    and `auth.login_blocked`: add those of wrong codes and passkeys. Refused
    API keys aren't counted.
  - Usernames nobody has never go in a message: they may be passwords.
  - Nodes come from the dashboard's sampler, so an alert takes 5 to 10
    minutes. A dead node on the private network also raises `network-member`.
  - `audit-chain` isn't in the dashboard's "Needs attention", only counted
    among open alerts when nothing else is wrong; events aren't in the UI.
  - Trap: a test database's default `local` node is this machine's real
    Docker, which `Sample` measures: use `startSampling` in `cmd/api`'s tests.

## Accounts and keys

- [x] **6. Keys that expire.** Expiry and allowed addresses on API keys, checked in one place for the API, MCP and the registry, with a 90-day default for new keys and an alert before one expires. API, CLI, MCP and UI. An expired key, or one from another address, is refused by all three.
  - `middleware.CheckKey` (`cmd/api/middleware/key.go`) is the one check: key,
    owner's suspension, expiry, address. `CheckKeyID` is for what was issued to
    a key: registry tokens carry its id, so revoking also ends them at once.
    New rules about keys (step 11's) go there.
  - Limits are in `internal/database/apikey_limits.go`; the default lifetime is
    in `docktrine_meta`. It also covers `create-key` and a new install's first
    key; keys from before the upgrade have no expiry.
  - `UpdateAPIKey` replaces `RenameAPIKey`, and announces a longer expiry or
    more addresses as `new-key`. `PATCH /keys/{id}` is audited as `key.update`.
  - Step 7: assigning an owner should go through `UpdateAPIKey`'s transaction.
  - Step 11: count making a key, renewing one and changing its addresses among
    the sensitive actions.
  - MCP only has `list_keys`: changing keys stays out, as its security model says.
  - `/v2` answers a refused key with "log in first", since Docker needs the
    scope in that challenge; `docker login` and `/v2/token` give the reason.
- [x] **7. Every key has an owner.** Assign ownerless keys to a person from the UI and CLI, warn while any remain, and make `create-key` ask for an owner once users exist. Existing ownerless keys keep working. Tested on an upgraded database. <!-- step: parallel -->
  - **Notes (step 7):**
    - `UpdateAPIKey` takes a `KeyChange` (name, owner, limits); an owner is set in its transaction, only on a key without one. `PATCH /keys/{id}` has `owner` (a username), and needs `keys.manage`.
    - An owned key can't be moved: whoever holds it would get the new owner's access. Keep it so in step 11.
    - The key making the request only goes to an admin (409), so a new install's only key can't lock everyone out.
    - Assigning isn't a `new-key` event, since the key can only do less; it's in the audit log as `owner: none → name`.
    - New alert `key-no-owner`, one per key once there are users, opened and resolved by `watchKeyOwners` (`handlers/watch.go`) within a minute. Tests that count alerts see it for "Default API key".
    - `create-key <name> --owner <user>` is in `cmd/api/create_key.go`, audited as "command line". It needs an owner as soon as any user exists, invited ones too.
    - With users and no keys left, a restart no longer makes a new "Default API key"; `invite` on the server is the way back in.
    - Left as it was, so upgrades break nothing: an ownerless key calling `POST /keys` still makes an ownerless key, which gets the alert. Step 11: these have nobody to approve in the browser, so they can only count as unattended.
    - Not fixed: the dashboard's "Review API keys" links to `#/access/keys`, a tab that doesn't exist; it should be `#/account`.
    - An upgrade is quick to test: build v0.4.7 with `git archive`, start both binaries on the same `CONFIG_PATH`.
- [x] **8. Authenticator codes.** Enrol with a QR code, a second step at sign-in, single-use recovery codes, and a reset from the server's command line. The sign-in limiter covers codes. Tested: a password alone gets no session, a code can't be reused, and the reset works. [Design](security.md#second-factor) <!-- step: parallel -->
  - **Notes (step 8):**
    - Every way in goes through `Handler.signIn` (`handlers/users.go`): with `User.SecondFactor` it answers 202 and a pending sign-in (own table, own cookie on `/api/auth`, 5 minutes), never a session. `POST /auth/code` finishes it. Invites and reset passwords go the same way.
    - Step 9: passkeys should make `User.SecondFactor` true too (the `EXISTS` in `userColumns`), finish through `db.FinishSignIn`, and be dropped by `db.RemoveSecondFactor`. `SecondFactor`, recovery codes and `DisableTOTP` assume codes are the only factor: split them there.
    - Steps 9 and 10: `confirmPerson` (`handlers/second_factor.go`) checks password plus code for a change to one's factors, and `browserSession` refuses API keys. Good starting points for confirming sensitive actions.
    - The limiter allows 10 wrong codes per account in 15 minutes (passwords: 100). Recovery codes only count per address, so someone with the password can't lock the owner out.
    - A wrong code is audited as `auth.login_failed` with `second_step`, not an action of its own, so `FailedSignIns`, the stats and the filters count it unchanged. The right password alone is `auth.code_asked`.
    - New alert kind `second-factor-removed` (event): turned off by its owner, or `reset-2fa`. Events of one kind within 5 minutes are grouped, so a test that sets off two sees the second late.
    - CLI and MCP only show the state (`whoami`): a leaked key mustn't change how its owner signs in. In the design doc.
    - Tests: the limiter is global to the process, so each test in `second_factor_test.go` has its own username and addresses; `phone.code()` clears `last_step` instead of waiting 30 seconds.
    - Found, not fixed: the dashboard's failed sign-ins look for `auth.login` with outcome `failed`, but the API records `auth.login_failed` with `denied`, so they always read 0 (`accessDay` in `handlers/dashboard.go`; its test uses the made-up form). The sign-in alert is right.
    - `TestTunnelAndForwards` (`internal/wgnet/connect`) can fail when the machine is busy ("a handshake before any packet"); it's timing, not this step.
- [x] **9. Passkeys, and requiring a second factor.** Passkeys to sign in, several per person, named and removable; and a setting that requires a second factor for everyone, with enrolment at next sign-in. Tested in Playwright with a virtual authenticator.
  - **Notes (step 9):**
    - Passkeys are in `handlers/passkeys.go` (library `go-webauthn`), `database/passkeys.go` and `web/src/lib/passkeys.ts`; enrolling at sign-in is `handlers/enrol.go`. Recovery codes now belong to any second factor.
    - Step 10: `confirmPerson` also takes `{"passkey": …}`, an answer to `POST /me/passkeys/options`, instead of password and code. Copy the two buttons in `SecondFactor.svelte`. The challenge has a purpose (`toConfirm`) and person but not the action: step 11 needs to add the action, so an approval can't be used for another one.
    - Step 10: changing `/users/settings` (requiring a second factor) only takes a browser session so far; it should be on the list of sensitive actions.
    - Decided: requiring one leaves existing sessions alone (30 days at most), so API and UI say who has none. After an admin resets a password, passkeys don't sign in until a new one is chosen.
    - Removing one factor of several also sends `second-factor-removed`; so does making it optional (subject `everyone`).
    - CLI and MCP only show it (`whoami`: `second_factor.required`), for the reason in step 8.
    - Tests: `device` in `passkeys_test.go` is an authenticator in Go. In Playwright, use CDP `WebAuthn.addVirtualAuthenticator` at `http://localhost:5178` (not 127.0.0.1, an address). Copying a credential to a second browser copies its counter: the one that falls behind is refused, as it should be.
    - A browser only prompts after a click, so the options are fetched a step before `credentials.create`.
- [x] **10. Confirm sensitive actions in the browser.** Shells, host-access deploys, grants, new keys and changes to one's own second factor ask for it again if it wasn't given in the last few minutes. Enforced by the API, not only the UI. Accounts without a second factor confirm with their password.
  - **Notes (step 10):**
    - Sign-in and `POST /me/confirm` set `sessions.confirmed_at`, good for 5 minutes; `Principal.Unconfirmed` is worked out once per request, and never true for a key. Routes ask with `middleware.Confirmed`, handlers that depend on the body with `middleware.AskConfirm`: 403 with `confirm: true` and a `reason`. In the UI `request()` opens the one dialog (`ConfirmIdentity.svelte`) and sends the request again, so pages need nothing.
    - Decided: the change to a factor no longer carries the password itself; it takes the same 5 minutes as the rest. A confirmation covers any sensitive action, not one: step 11's approvals have to be bound to theirs.
    - Decided: beyond the list, also what amounts to it: invites, password resets, reinstating, team members, changed roles, the sign-in setting, a key's owner, expiry and addresses, containers with volumes, and imports or restores that deploy again. Taking access away never asks. New devices on the private network and secrets don't either.
    - Host access of a compose stack was only known in the background. `checkConfirmed` (`internal/deploy/hostaccess.go`) resolves the stack first, only for who has to confirm, and asks when it can't tell. The deploy itself runs without host access until then (`target.unconfirmed`); if it fails for that, the next one asks.
    - Step 11: `checkConfirmed` and `AskConfirm` are where a key's approval fits, and the table in `confirm_test.go` lists the requests it has to cover. The CLI and MCP don't know `confirm: true` yet.
    - Audit: `auth.confirm_asked` (outcome ok, `for` says which action), `auth.confirm`, `auth.confirm_failed`, which counts for `sign-in-failures`.
    - Tests: `browser.wait()` lets a session's confirmation lapse, `confirming()` goes through the whole exchange. A button in a form needs `type="button"`, or clicking the passkey one also submits the password.
- [x] **11. Approvals for the CLI and MCP.** The same actions with a key wait for its owner to approve that exact action in the browser; the CLI waits, MCP returns the link. Unattended keys skip it. Tested: an approval can't be reused, changed or given by someone else. [Design](security.md#approvals-for-keys)
  - **Notes (step 11):**
    - `middleware.AskConfirm` answers a key with `approval` (never `confirm`): `middleware/approval.go`, `database/approvals.go`, `handlers/approvals.go`. A new sensitive route only needs `confirmed` or `AskConfirm`, a title in `approvalTitle` and a line in `TestKeysWaitForApproval`.
    - An approval is spent when the key's repeated request is authenticated (`useApproval`), so also when that request then fails. Only the REST path spends one; `CheckKey` alone (MCP's own check, the registry) doesn't.
    - Decided: `KeyLimits.Unattended` nil means a new key asks if it has an owner. `create-key --owner` asks too, with `--unattended` to skip it. A key keeps being unattended when it's given an owner.
    - Decided: a denied request can't be asked for again until it lapses; 10 waiting per key. Approving covers the request, not what a branch or tag holds when it runs (in the docs).
    - Routes for a browser session only need `browser` before `confirmed`, or a key is offered an approval that can't help.
    - Trap: never put `db` itself in `c.Locals`. fasthttp closes any value with a `Close` when the request ends, and the database with it.
    - Tests: keys of the API fixture are unattended; `person.key()` makes one that asks, `s.asks()` returns the approval's ID. Links use `DOCKTRINE_URL`: point it at Vite when testing.
    - Step 14: existing keys stay unattended after the upgrade, so the release notes should say to turn that off for laptops and assistants.

## Rate limits

- [x] **12. Limits everywhere.** Set them from the route form, the Firewall page, the API, CLI, MCP and `docktrine.yaml`, with a preset for sign-in pages. Tested end to end: a login path is limited while the rest of the app isn't, and visitors behind a trusted proxy are counted apart.
  - **Notes (step 12):**
    - `PUT /routes/{id}/rate-limits` (`SetRouteRateLimits`, sharing `changeRoute` with the firewall) changes only the limits, on Docktrine's own routes too, which keep them at startup (`ReplaceLBSystemRoutes`). MCP: `set_route_rate_limits`. CLI: `waf limits`, `waf limit`, `waf proxies`. UI: `RateLimitFields.svelte` is in both the route form and `LimitsForm`.
    - Apps' routes take `http.rate_limits` through `httpOptions`, so deploys, rollbacks and hostname moves all have them. The deploy's log says what changed.
    - Decided: the preset is `preset: "sign-in"` in the limit itself, expanded in `validateRateLimits`, so every way in has it and it's never stored. Only the UI copies its values, to show them before saving (`signInRow`, tested).
    - Decided: a body without `rate_limits` is refused; only `[]` removes them. `set_route` and `PUT /routes/{id}` still replace all `options`, limits included.
    - Trusted proxies have no MCP tool: MCP has none for the load balancer's settings.
    - Step 13: bans fit in the same places (the panels on the Firewall page, `waf`, and `RouteFirewall.svelte`). 10 a minute is still 14,400 guesses a day: slow guessing is for bans.
    - Tests: a real gateway needs no host ports: run the API in a container beside it with `DOCKTRINE_LB_NETWORK` and the `docktrine-lb-admin` volume, Pebble for certificates, and `ingress_host` set to that network's gateway address.
    - Step 14: the docs' screenshots of the Firewall page predate the limits column and the trusted proxies.
- [x] **13. Temporary bans.** Addresses that keep hitting limits or firewall blocks are refused for a while, longer each time, with an allowlist. Off until turned on. List, add and lift bans in the API, CLI, MCP and UI; they survive a gateway restart. [Design](security.md#bans)
  - **Notes (step 13):**
    - Gateway: `lb/docktrine/ban.go` (`banHit` is called where the limit and the firewall refuse). Docktrine: `internal/lb/bans.go`, `gateway/bans.go` (`SyncBans`, every 10 s and at each reconcile), `database/bans.go`, `handlers/bans.go`. Settings are `bans` in the load balancer's settings.
    - Decided: no state file on the gateway, so if it restarts while Docktrine is down, nobody is banned until Docktrine is back. After a `docker restart` of the gateway alone, bans were back in 8 s.
    - Decided: bodies over the inspection limit (413) don't count; a lifted ban is forgotten, its count too; a ban is one visitor, never a network (`deny_ips` takes those); no new alert kind.
    - Whoever stays just under a limit is never refused, so never banned. The docs suggest a second limit (100 in 24 h); the sign-in preset doesn't add one.
    - MCP has no tool for the settings, as for trusted proxies: `list_bans` only shows them.
    - Trap: private addresses are never banned, so a local test needs trusted proxies and an `X-Forwarded-For` with a public address, or nothing happens.
    - Trap: `Manager.bans.mu` is taken after `Manager.mu`, never before.
    - Tests: routes with `tls: none` need no Pebble. A static API build (`-tags netgo,osusergo -ldflags '-linkmode external -extldflags "-static"'`) runs in plain Alpine beside the gateway.
    - Step 14: rehearse turning bans on behind a CDN that isn't in the trusted proxies (all visitors get banned together), and the Firewall page's screenshots now lack the Bans tab.

## Wrap-up

- [x] **14. Rehearsal and docs.** Upgrade a database from the last release and check nothing changed, then run the design's scenarios end to end. Finish the docs, update the roadmap and its diagram, and cut the design doc to why and decisions.
  - **Notes (step 14):**
    - Rehearsed v0.4.7 to this branch on the real images: an app on a node, custom routes, three people, keys with and without an owner. The Caddy config is identical, visitors get the same answers, old sessions, keys, registry tokens and the old CLI go on. New in the data: only empty tables, new columns, and one `key-no-owner` alert per ownerless key (its dashboard says so, no channel does).
    - The design's six scenarios passed. Turning bans on behind an unlisted CDN bans everyone, as expected; listing the proxy lets it through at once, though its ban stays in the list until it runs out.
    - Decided: security is milestone 4 in the roadmap and databases move to 5, and so on. The graphic keeps five cards, so blob storage went under "and more".
    - The design doc keeps its section names: code comments and this checklist link to them.
    - For the release notes: turn unattended off for keys on laptops and with assistants, give ownerless keys an owner, and list a CDN before turning on limits or bans.
    - Not tried: a real mail provider, a real heartbeat monitor, a passkey on a real device.
    - Trap: Docktrine opens a TCP route's port in the host's own iptables, even in a test beside a private network. Delete the route before removing the containers, and `DOCKTRINE_WG_IMAGE` must exist.
    - Trap: `waf` commands take a route's name or ID, not its hostname. `go test -mod=mod` in `lb/docktrine` rewrites `go.mod`: check it out again.
    - Screenshots: the real UI with Playwright answering `/api` from made-up data, 1440x967 at a scale of 2560/1440.
