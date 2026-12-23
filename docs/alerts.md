# Alerts

Docktrine opens an alert when something is wrong, such as a replica that's
down or a certificate that won't renew, and resolves it by itself when it
clears. Open ones are on the [dashboard](dashboard.md), in `docktrine alerts`
and in MCP's `list_alerts`. A **channel** also sends them to you.

## Channels

Add one under **Alert channels**, or with the CLI, which asks for the URL:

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
- **Secrets:** the URL, the token and the signing key are encrypted and never
  shown again, only the URL's server. Pointing a channel at another server
  needs its token again.
- **Access:** channels need the `alerts.manage` [permission](access.md#permissions),
  which admins have. A channel can be told about every app, so it isn't
  something to give for one.

A new channel isn't told about alerts that are already open. Send it a test
message instead: it goes at once, and says why if it didn't arrive.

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
- Any 2xx answer within 15 seconds counts as delivered.

Docktrine connects from the gateway, directly: `HTTP_PROXY` isn't used.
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
