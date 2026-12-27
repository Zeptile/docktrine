# Firewall exceptions, found for you

The firewall's rules are generic, so some of an app's ordinary requests match
one ([false positives](../firewall.md#false-positives)). Today a person finds
that out when something in the app stops working, then reads events and works
out the exclusion. This adds two ways to get there sooner. The order to build
them in is [firewall-exceptions-progress.md](firewall-exceptions-progress.md).

| | `docktrine waf suggest` | `docktrine waf check` |
|---|---|---|
| Looks at | what the firewall matched on the live route | requests you give it: a recording, a list, an API description |
| When | after a deploy, in `detect` or `block` | before one, on a laptop or in CI |
| Knows the requests are fine | no: it weighs the evidence | yes: you said so |
| Finds | what visitors ran into | what the file covers |
| Gives | exclusions to add, with the reasons | pass or fail, and the exclusions that would make it pass |

Neither finds every exception an app will ever need. A request nobody made,
and no file has, stays unknown. Both say what they looked at.

**Nothing is ever excluded without a person.** If enough traffic could turn a
rule off, an attacker would send that traffic.

## An example

An app's page on `shop.example.com` posts to `api.example.com`:

```http
POST /api/bookings HTTP/1.1
Host: api.example.com
Referer: https://shop.example.com/
Content-Type: application/json

{"sessionId": "c1a9", "seat": 4}
```

Rule 943110 takes a parameter named `sessionId`, sent from another domain, for
session fixation. Here it's the ID of a class someone books. In `block` nobody
can book; `suggest` sees it after the first few visitors, `check` before the
release.

```console
$ docktrine waf suggest prod
shop/prod, block, the last 7 days: 1 suggestion, 14 rules left alone

943110 under /api/bookings   likely the app's own   15 requests, 4 visitors
  Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
  Matched the name of a parameter: ARGS_NAMES:json.sessionId
  For   the visitors used the app normally around it, and matched nothing else
  Against   nothing

    http:
      firewall:
        exclusions:
          - { rule: 943110, path: /api/bookings }

Add it to docktrine.yaml (or run this with --write), then deploy.
```

## Evidence

A stored event says which rule matched, where, for whom and on what. It
doesn't say how the app answered or what else the visitor did, and those are
what tell a customer from a scanner. The gateway adds, to events only:

| Field | What it is | Why |
|---|---|---|
| `status` | How the app answered, when the request reached it (`detect`, `logged`); 0 when it was refused | An app that answers 2xx to a write understood the request |
| `client_ok` | How many of this visitor's requests on this route the app answered 2xx or 3xx in the last hour, capped at 1000 | Customers have used the app; most scanners get refusals and 404s |
| `credentials` | Whether it carried a cookie or `Authorization`; never the value | A hint only: anyone can send one |

- `client_ok` needs a count for requests that match nothing too. It's a
  bounded map per route, the least recent forgotten first, on the path every
  request takes: its cost is measured before it's kept.
- A visitor is what [rate limits](../firewall.md#rate-limits) count as one.
- An event is added when the app's answer starts, or when the handler returns
  without one. A long download or a websocket doesn't hold it back, and one
  whose app never answers isn't lost.
- An older gateway image sends none of these. They're unknown then, which is
  not the same as zero: the suggestion says so and is never `likely`.

All of it comes from the visitor's side of the connection, so all of it can be
made up by someone patient. That's why it only ever makes a suggestion.

## Suggestions

Events of one route, over 7 days by default, grouped by rule and
[path](#paths). Each group gets one of three answers, and always the reasons:

- **likely**: the app's own requests. Shown with the exclusion.
- **unclear**: shown apart, with what's missing, and no exclusion ready to
  paste.
- **left alone**: counted, and listed with `--all`.

What it goes by:

| For | Against |
|---|---|
| Several visitors, or one who keeps retrying the same request | The visitor also matched other rules, or on many paths |
| They used the app normally (`client_ok`) | They did nothing else here |
| The app answered 2xx to it (`detect`) | The app answered 404 |
| It matched a name, a method or a type, not a value | It matched an attack's shape in a value |
| The same variable each time | A different one each time |

A 2xx to a `GET` counts for little: a single-page app answers every path with
its index page.

Never suggested, whatever the evidence:

- Virtual patches, bans and rate limits: they have their own switches.
- Rules for files no app serves on purpose (930120, 930130 and the like).
- A body over the limit: that's `body_limit`, and the answer says so.
- The whole route. If a rule matches all over it, the answer lists the paths
  and says that `waf exclude` or `docktrine.yaml` can do it by hand.

The weights and thresholds come from step 1, against
[labelled traffic](#how-its-tested), and are constants in one file with a test
that names each case. No model, no score shown: the reasons are the answer.

An exclusion already in place isn't suggested again. One in the deployed
`docktrine.yaml` that the local file lacks is said first: the next deploy
would take it away.

**Put away:** "not ours" hides a suggestion, with who and why, until it's
undone. It comes back by itself only if it covers a new path.

**Alert:** when a `likely` one appears on a route in `block`, visitors are
being refused now, so it opens `waf-suggestion` through the
[channels](../alerts.md) that exist. One per route, resolved when nothing is
left to suggest. It names the rule and the path, never a value.

## Paths

An exclusion's path is a prefix, and a hole. So it's the narrowest one that
covers the requests seen:

- `/api/bookings/8f3a/seats` and `/api/bookings/77b0/seats` differ in a
  segment that looks like an ID (a number, a UUID, a long random word): the
  prefix stops before it, at `/api/bookings/`.
- Paths that share only the first segment stay apart, up to 5 of them. Past
  that, their shared prefix is offered, with what else it covers.
- `/` is never offered.
- A prefix covers more than its path: `/search` is also `/searches`. The
  answer says so when the route has seen such a path.
- A path the exclusion's own check refuses (spaces, quotes) is shown, not
  offered.

## Into docktrine.yaml

`suggest` and `check` print the lines to add. `--write` puts them in, after
showing the change:

- Only lines are inserted. Comments, order and quoting stay as they are, and
  the file is read again afterwards: it has to say the same as before plus the
  exclusions, or nothing is written.
- With anchors or a one-line `{ }` where it would have to write, it prints
  instead and says why.
- Each gets a comment with the rule's message, never what matched: a value can
  be someone's password.
- It writes only for the environment asked for, and names the file's other
  environments that don't have the exclusion.

Custom and imported routes have no `docktrine.yaml`: there the answer is the
`docktrine waf exclude` line, and the UI's **Allow this rule** form filled in.

## Checking requests

```sh
docktrine waf check prod --requests checkout.har
docktrine waf check prod --requests tests/firewall.json --requests openapi.yaml
```

| Kind | What it is | What it can find |
|---|---|---|
| Recording (`.har`) | A browser's network tab, saved while clicking through the app; Playwright makes one too (`recordHar`) | All that a real client sends: values, `Referer`, types |
| List (`.json`) | The requests of a [patch's tests](../firewall.md#virtual-patches): name, method, target, headers, body | What you write; short, and good to commit |
| API description (OpenAPI 3) | Every operation, with its examples or a made-up value of the right type | Methods, content types and names; not values |

The kind is read from the content, not the name.

The requests go to the gateway and run through a firewall built for the check
and thrown away, as [patch tests](../firewall.md#virtual-patches) do: the
rules, patches and version that will really run. The route's own config isn't
touched, nothing reaches the app, and no event is stored.

- **Settings** are the local `docktrine.yaml`'s, on top of the load balancer's
  default: what the next deploy would run. `--deployed` uses what runs now. It
  always judges as `block`, and says so when the route is in `detect` or `off`.
- **Which requests:** those to the environment's hostnames; the others are
  counted and left out. `--map localhost:5173=shop.example.com` (repeatable)
  is for a recording made locally, and changes `Host`, `Origin` and `Referer`
  together. An API description takes `--from https://shop.example.com`, the
  site that calls it, since some rules look at that.
- **Result:** each refused request with its rule, what matched and the
  exclusion. Rules that only logged are counted. The exit code is 0 when all
  pass, 1 when one is refused, 2 when it couldn't tell: CI must not take a
  gateway that's away for a pass. `--json` for programs.
- **Not checked:** rate limits, bans, `allow` and `deny`, and the app itself.

### Secrets in a recording

A recording has whoever's session it was. Before anything leaves the machine,
the CLI:

- drops `Cookie`, and replaces `Authorization` and headers that look like keys
  with a placeholder;
- replaces the values of fields named like a secret (`password`, `token`,
  `secret`, `apiKey`...) in queries, forms and JSON;
- never sends responses.

It says how many it replaced, and that a rule those values would have matched
isn't found. The server gets requests, keeps none, and its audit log has their
number only. `docktrine waf check --save tests/firewall.json` writes the
cleaned list, for a repository. The docs say to look through it first: names
can't tell every secret.

### Limits

Building the rule set takes a gateway real CPU, so: one check or patch test at
a time, 1000 requests and 8 MB, a time budget past which the rest is reported
as not checked (exit code 2), and a busy gateway is waited for, then said.
A check with only cleaned `GET`s of images and scripts would be wasteful: exact
repeats, and static files past the first of a kind, are sent once.

It needs `apps.deploy` on the environment, which a CI key has; a custom route,
`routes.manage`. Someone who may deploy can already set the firewall.

An older gateway image can't do it: the answer is "update the load balancer",
as for patch tests.

## Screens

On the Firewall page, **Suggestions** beside the events; on an environment's
firewall panel, its own. Each has the rule, path, reasons, the lines to copy
(an app) or **Allow this rule** filled in (another route), its events, and
**Not ours**. Checking stays in the CLI, the API and MCP, where the files are.
Pictures come with step 9.

## How it's tested

The repository is public and real events are people's, so the labelled traffic
is made here:

- **Ordinary:** the corpus in `lb/patches/corpus`, and a small app of our own
  with what trips the rules (other methods, `sessionId`, a search box, HTML
  posts, an odd content type), driven by a browser from another domain.
- **Hostile:** the Core Rule Set's own attack tests, and a list of the usual
  scanner paths, alone and mixed in with ordinary use from one address.
- **Trying to fool it:** a visitor who uses the app normally first, then sends
  an attack to one path again and again. `suggest` may say `unclear`; `likely`
  is a failure.

The bar: no attack in the set is `likely`. Missing a false positive is the
smaller mistake, since `check` and the events are still there.

## Left out

- Turning exclusions on by themselves, or by a schedule.
- Excluding one parameter of a rule (`ARGS:q` only). Narrower and worth
  having, but the config, manifest, UI and gateway all need it first.
- Checking during `docktrine deploy`. It's one line in CI; it can move there
  once it has proved itself.
- Recording traffic at the gateway: bodies are never kept.
- GraphQL and gRPC descriptions, Postman collections, Swagger 2.
