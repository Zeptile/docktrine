# Alerts

Docktrine opens an alert when something is wrong, such as a replica that's
down or a certificate that won't renew, and resolves it by itself when it
clears. Open ones are on the [dashboard](dashboard.md), in `docktrine alerts`
and in MCP's `list_alerts`. A **channel** also sends them to you.

## Channels

Add one under **Alert channels**, or with the CLI, which asks for the URL. A
channel is a webhook in one of these formats, or [email](#email):

```sh
docktrine alerts channels add ops --format discord
docktrine alerts channels test ops
docktrine alerts channels deliveries ops
```

| Format | URL | Notes |
| --- | --- | --- |
| `json` | Your own receiver | Docktrine's JSON, [signed](#checking-the-signature) |
| `discord` | A Discord channel's webhook | Pings nobody |
| `slack` | A Slack incoming webhook | Mattermost and Rocket.Chat take the same messages |
| `ntfy` | A topic, like `https://ntfy.example.com/my-topic` | An access token for a protected topic. Critical alerts have the highest priority |

- **Which alerts:** all of them, or only from a severity up, or only some
  kinds (`docktrine alerts channels kinds`).
- **Secrets:** the URL, the token, the signing key and the mail password are
  encrypted and never shown again, only the URL's server. Pointing a channel at
  another server needs its token or password again.
- **Access:** channels need the `alerts.manage` [permission](access.md#permissions),
  which admins have. A channel can be told about every app, so it isn't
  something to give for one.

### Security and upkeep

Besides what the [load balancer](routes.md), the [firewall](firewall.md), the
[network](network.md) and replicas raise, a channel can choose these:

| Kind | When | Severity |
| --- | --- | --- |
| `new-admin` | Someone became an admin, or can manage everyone's access: by a grant, a team or a changed role | warning |
| `new-grant` | A user or team was given any other role, someone joined a team that has one, or a role in use allows more | info |
| `new-key` | An API key was made, renewed for longer, allowed from more addresses or made unattended. A warning if it can do everything or manage everyone's access | info or warning |
| `second-factor-removed` | Someone removed a passkey or their authenticator codes, `reset-2fa` on the server removed their [second factor](access.md#second-factor), or not everyone needs one any more | warning |
| `key-expiry` | An API key [expires](access.md#expiry-and-allowed-addresses) within 7 days, or has. Resolves when it's renewed or revoked | warning |
| `key-no-owner` | An API key has [no owner](access.md#keys-without-an-owner) though there are users, so it can do everything. Resolves when it's assigned or revoked | warning |
| `sign-in-failures` | 5 wrong passwords or codes, signing in or [confirming](access.md#confirming-that-its-you), from one address in 15 minutes, or 20 for one user from several. Resolves after 15 quiet minutes | warning |
| `backup-failed` | An environment's latest backup failed, or isn't in [every place](operations.md#keeping-backups-elsewhere) it should be in. Resolves when one is | warning |
| `backup-late` | An environment's [daily backup](operations.md#every-day) wasn't taken within 2 hours. Resolves with the next one | warning |
| `node-unreachable` | A node's Docker didn't answer twice in a row, 5 minutes apart. Not for nodes marked [intermittent](network.md) | critical |
| `waf-suggestion` | A route in `block` refuses what looks like [the app's own requests](firewall.md#the-alert). One alert for each route. Resolves when the exclusions are deployed or the suggestions put away | warning |
| `node-security` | A [check](containers.md#checking-a-nodes-security) of a node, or of the machine Docktrine runs on, found something serious: a known way out of a container in its Docker or runc, no seccomp filter, Docktrine's port open to everyone, or, critical, Docker's API open to the network. One alert for each. Checked every hour; stays while a node can't be asked | warning or critical |
| `container-looser` | A container [runs with more](containers.md#checking-what-runs-on-a-node) than its deployment gave it, such as no process limit, or, critical, a new way to the node. One alert for each environment on each node. Checked every 15 minutes; stays while the node can't be asked. Resolves when the container is as deployed again, or gone | warning or critical |
| `database-snapshot` | A [managed database](databases.md#snapshots)'s last snapshot failed, or the daily one is over 2 hours late, on the node or in S3. Critical if it found damaged data. Resolves with the next good one | warning or critical |
| `database-archive` | A managed database's log isn't archived, so it can't be restored to its newest state: archiving couldn't be set up, or is over 15 minutes behind. Critical if the log would fill the disk within a day, or if snapshots were paused because the disk is nearly full. The same for its [copy in S3](databases.md#a-second-copy-in-s3): the storage can't be reached, or it was paused to keep the database running. Resolves by itself | warning or critical |
| `database-replica` | A [replica](databases.md#read-replicas) of a managed database has had no changes for 3 minutes, is over 5 minutes behind ([changeable](databases.md#monitoring)), or makes the primary keep more than half of the log it may. Critical if it can't catch up any more and has to be built again. Resolves when it's up to date or removed | warning or critical |
| `database-down` | A managed database that should run hasn't answered for 3 minutes. Resolves when it answers, or is stopped | critical |
| `database-disk` | The disk of a managed database is [full within 14 days](databases.md#monitoring), at the rate everything on it grew in the last week. Critical within 3 days. The days can be changed for each database | warning or critical |
| `database-connections` | 80% of a managed database's connections are taken, twice in a row a minute apart. Resolves some way under it. The share can be changed for each database | warning |
| `database-fence` | A replica of a managed database was [promoted by force](databases.md#promoting-a-replica), and the old primary hasn't been seen stopped: apps on its own node may still write to it. Resolves once its node answers and it's stopped | critical |
| `docktrine-update` | Docktrine is [about to be updated](../deploy/README.md#automatic-updates), a minute before it stops, and again when it was updated, or the update failed or was rolled back (a warning) | info or warning |
| `audit-chain` | The [audit log](access.md#integrity) was changed outside Docktrine. Checked every hour | critical |

- The first four and `docktrine-update` are **events**: they happened once, so they're sent and
  listed (`docktrine alerts --resolved`), but never open.
- For a channel that only hears what's urgent, choose `critical`. One for
  security could take `new-admin`, `new-key`,
  `second-factor-removed`, `sign-in-failures` and `audit-chain`.
- A backup that keeps failing, or a node that stays away, is one alert: you
  hear of it once, and again when it's over.
- A username nobody has is counted, not repeated: people type their password
  there by mistake.
- A node on the private network that goes down can raise both
  `node-unreachable` and `network-member`.
- Only admins see these in Docktrine, except `key-expiry` (the key's owner, and
  `keys.manage`), `key-no-owner` (`keys.manage`), `backup-failed`, `backup-late` and `container-looser` (whoever sees the environment), those that begin with `database-` (`databases.view` on it), `waf-suggestion` (whoever sees the route), `node-unreachable` (`servers.view` on the node) and `node-security` (`servers.manage` on it).

A new channel isn't told about alerts that are already open. Send it a test
message instead: it goes at once, and says why if it didn't arrive.

### When a channel changes

Changing or removing a channel, or the heartbeat, is a
[sensitive action](access.md#confirming-that-its-you). Where the channel went
until then also gets a last message saying who did it, unless only its name
changed or it was off. That message is tried once.

## Email

Email goes through a mail server you have an account on:

```sh
docktrine alerts channels add team --email ops@example.com --email dana@example.com \
  --smtp smtp.example.com --from docktrine@example.com --username docktrine
```

It asks for the password. Some services want an app password made for this, not
your own.

| `--security` | Usual port | |
| --- | --- | --- |
| `starttls` | 587 | The default. A server that doesn't offer STARTTLS gets nothing |
| `tls` | 465 | Encrypted from the start |
| `none` | 25 | Not encrypted: only for a relay on your own network. It can't have a username and password |

- Another port goes after the server: `--smtp smtp.example.com:2525`.
- **The certificate must be valid** for the server's name. This can't be turned
  off.
- **Up to 20 addresses,** in one message, so each sees the others.
- If the server refuses only some addresses, the others get the message, and it
  isn't sent again. The channel's recent messages, and a test, say who was left
  out.
- A message can arrive twice, for example when the server's answer was lost.
  Its `Message-ID` stays the same, and many mail services drop repeats by it.

## Heartbeat

Docktrine can't send an alert when its own server is down, or has no network.
The **heartbeat** covers that: Docktrine GETs a URL every few minutes, and a
monitor somewhere else tells you when that stops. Any "dead man's switch"
works, such as Healthchecks, or Uptime Kuma's push monitor on another machine.

1. Make a check in the monitor. Have it expect a ping every 5 minutes, and wait
   about 5 more before it raises the alarm, so a restart doesn't.
2. Give Docktrine the check's URL, under **Alert channels** or with the CLI,
   which asks for it:

```sh
docktrine alerts heartbeat set              # --every 10 for other minutes
docktrine alerts heartbeat                  # how the pings go
docktrine alerts heartbeat ping             # one now
docktrine alerts heartbeat off
```

- **The monitor must be elsewhere,** and reach you by itself: on the same server
  it goes down too.
- Any 2xx answer within 15 seconds counts. A failed ping is tried again every
  minute; after 3 in a row a `heartbeat` alert opens, and resolves when one gets
  through.
- Each ping is written to Docktrine's database first, so they also stop when
  that can't be written to, for example on a full disk.
- A ping says that Docktrine runs, not that your apps do.
- The URL is a secret: whoever has it can ping in Docktrine's place. Only its
  server is shown.
- Turning it off stops the pings, so pause the check in the monitor too.

## What is sent, and when

- A message when an alert **opens**, **gets more severe** or **resolves**,
  and for things that happen once. Other updates to an open alert aren't
  sent.
- **Bursts are grouped.** The first message goes at once. More of the same
  kind in the next 5 minutes become one summary, worst first. A long one is
  cut short and says how many it leaves out.
- **Failures are retried** after 30 seconds, then less and less often, up to
  once an hour, for a day. Restarting Docktrine loses nothing.
- After 3 failures an `alert-channel` alert opens on the dashboard and goes
  to your other channels. It resolves when a message, or a test, gets
  through.
- Any 2xx answer within 15 seconds counts as delivered; for email, the mail
  server taking the message does.

Docktrine connects from the gateway, directly, also for the heartbeat: `HTTP_PROXY` isn't used.
Private addresses work. Link-local and cloud metadata addresses are refused,
and redirects aren't followed.

## The JSON format

```json
{
  "id": "0b8f0c0e-6f0e-4b7e-9d53-3a0f6f0f8a11",
  "kind": "cert-expiry",
  "title": "Critical: cert-expiry shop.example.com",
  "at": "2027-01-31T09:30:00Z",
  "docktrine": "https://docktrine.example.com",
  "changes": [
    {
      "alert_id": 42,
      "change": "opened",
      "kind": "cert-expiry",
      "subject": "shop.example.com",
      "severity": "critical",
      "message": "The certificate expires in 2 days",
      "at": "2027-01-31T09:29:58Z"
    }
  ]
}
```

- `change` is `opened`, `worsened`, `resolved` or `event` (it happened once).
- `severity` is `info`, `warning` or `critical`.
- A summary has several changes, 100 at most; `omitted` counts the rest.
- A test message has the kind `test`.
- **Repeats:** a message can arrive twice, for example when your answer was
  lost. `id` stays the same, so skip the ones you have seen.

## Checking the signature

Docktrine makes a signing key when you add a `json` channel and shows it
once. Three headers come with each message:

| Header | Value |
| --- | --- |
| `Docktrine-Message-Id` | The message's `id` |
| `Docktrine-Timestamp` | When this attempt was sent, in Unix seconds |
| `Docktrine-Signature` | `v1=` and the hex HMAC-SHA256 of `<timestamp>.<body>` with the key |

Check the signature over the body's exact bytes, before parsing it, and
refuse old timestamps so that nobody can replay a message:

```python
import hashlib, hmac, time

def verify(key: str, headers, body: bytes) -> bool:
    timestamp = headers["Docktrine-Timestamp"]
    if abs(time.time() - int(timestamp)) > 300:
        return False
    want = "v1=" + hmac.new(key.encode(), timestamp.encode() + b"." + body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(want, headers["Docktrine-Signature"])
```

The key is used as the text it's shown as, not decoded from hex. **New
signing key** (`docktrine alerts channels set ops --new-signing-key`)
replaces it at once; messages your receiver refuses until it has the new key
are retried.
