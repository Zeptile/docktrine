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
shop/prod, block, since 2026-12-20 09:00: 1 suggestion, 0 unclear, 14 left alone

943110 under /api/bookings   likely the app's own   15 requests, 4 visitors
  Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
  Matched   ARGS_NAMES:json.sessionId
  For       4 visitors used the app normally before, 4 with a session
            the rule looks at the request's form, not at what's in it
  Against   nothing

--all lists those left alone.

Look at each, add them under prod in docktrine.yaml (--write does), then deploy:

    http:
      firewall:
        exclusions:
          # Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
          - { rule: 943110, path: /api/bookings }
```

## Evidence

A stored event says which rule matched, where, for whom and on what. It
doesn't say how the app answered or what else the visitor did, and those are
what tell a customer from a scanner. The gateway adds, to events only:

| Field | What it is | Why |
|---|---|---|
| `status` | How the app answered, when the request reached it (`detect`, `logged`); 0 when it was refused | An app that answers 2xx to a write understood the request |
| `client_ok` | How many of this visitor's requests on this route matched nothing and got a 2xx or 304 in the last hour, before this one, capped at 1000 | Customers have used the app; most scanners get refusals and 404s |
| `credentials` | Whether it carried a cookie or `Authorization`; never the value | A hint only: anyone can send one |

- `client_ok` doesn't count redirects: an app that sends everyone to its
  sign-in page would call every scanner a customer. Nor requests that matched
  a rule: an attack the app answered would count for the next one.
- It's on the path every request takes, in a bounded map, the longest unused
  forgotten first (the rate limits' counters). Measured: 0.18 µs, 72 bytes and
  17.5 MiB with 131,072 visitors, full. Through a real gateway, a `GET` took
  no more CPU than without it, of 650 µs: runs differ by more. A visitor
  pushed out of a full map, or from before a restart, counts from 0 again.
- A visitor is what [rate limits](../firewall.md#rate-limits) count as one.
- An event is added when the app's answer starts, or when the handler returns
  without one. A long download or a websocket doesn't hold it back, and one
  whose app never answers isn't lost (its status is 499, or 502). A config load
  doesn't lose a waiting one either; a gateway restart does.
- Events of rate limits and bans have none of these, nor does a patch test's:
  the fields are left out, and null in Docktrine.
- An older gateway image sends none of these. They're unknown then, which is
  not the same as zero: the suggestion says so and is never `likely`.

All of it comes from the visitor's side of the connection, so all of it can be
made up by someone patient. That's why it only ever makes a suggestion.

## Suggestions

Events of one route, over 7 days by default, grouped by rule and
[path](#paths). Each group gets one of three answers, and always the reasons:

- **likely**: the app's own requests. Shown with the exclusion.
- **unclear**: shown apart, with what's missing, and no exclusion ready to
  paste. Those most customers ran into come first.
- **left alone**: counted, and listed with `--all`.

Only a request the firewall refused, or would have (`would_block`), counts.

**A customer** is a visitor who, before it, made at least 3 ordinary requests
(`client_ok`), matched on at most 5 paths, and matched nothing on the
never-suggested list. The others count neither for a suggestion nor against
it, or a scanner could hide one. Nor do their paths have a say in where an
exclusion ends, or made-up ones could widen it. An IPv6 visitor is a /64, as
for rate limits, or one person's addresses would pass for several.

**likely** takes all of these:

| Reason | Why |
|---|---|
| At least 3 customers with a session (`credentials`) | One can fool it, by using the app first. Two in the traffic did by chance |
| The rule looks at the request's form, not at what's in it | Below |
| The app didn't refuse most of them (`status`, in `detect`) | A 404 or a 400 isn't a feature |
| The same requests matched no other rule, or only ones that are likely too | The exclusion alone wouldn't let them pass |
| The path isn't `/` | That's the whole route |

The rules that look at form, and when:

| Rule | Is | Only when |
|---|---|---|
| 911100 | a method | `PUT`, `PATCH` or `DELETE`, on a path without a file extension: scanners leave files behind with `PUT` |
| 920420 | a content type | a plain `application/` or `text/` type, with no parameter but `charset` |
| 943110, 943120 | a parameter named like a session | in JSON, not in a link or a form: a link is how session fixation is done, and JSON from another domain needs the app's permission (CORS) |

**unclear** takes 2 customers, session or not, or one who tried 3 times, and an
app that didn't refuse it. Where an older gateway sent no evidence, the same
numbers of visitors make it unclear, and it says why. All rules that look at values (SQL, HTML, commands)
stop here, however many customers they stopped: `check` can clear them, since
there the requests are known to be fine.

Never suggested, whatever the evidence:

- Virtual patches, bans and rate limits: they have their own switches.
- What no app's own request has: a scanner's User-Agent (913100), backups and
  configuration files (920440, 930130), files of the system (930120, 930121),
  Shellshock (932170, 932171), Log4Shell (944150 to 944152).
- A body over the limit: that's `body_limit`, and the answer says so.
- The whole route. If a rule matches all over it, the answer lists the paths
  and says that `waf exclude` or `docktrine.yaml` can do it by hand.

These are constants in one file with a test that names each case. No model, no
score shown: the reasons are the answer.

### What the labelled traffic says

[lb/labelled](../../lb/labelled/README.md) sends it through a real gateway and
judges it. Each case is judged as if nobody else had come. Groups (a rule under
a path) at paranoia 1, `detect` / `block`:

| Who | Cases | likely | unclear | left alone |
|---|---|---|---|---|
| People in a browser | 1 app | 4 / 4 | 6 / 14 | 9 / 1 |
| Ordinary requests of other frameworks, no session | 5 | 0 / 0 | 8 / 10 | 2 / 0 |
| One person retrying; a webhook | 2 | 0 / 0 | 1 / 1 | 1 / 1 |
| Each attack test alone | 5678 | 0 / 0 | 0 / 0 | 8612 / 8462 |
| All of a rule's attacks from one customer | 224 | 0 / 0 | 205 / 205 | 931 / 926 |
| **A customer who repeats one attack** | 2839 | **0 / 0** | 3903 / 3901 | 403 / 330 |
| 5 customers, each another attack, one page | 129 | 0 / 0 | 191 / 191 | 134 / 134 |
| 5 customers, the same attack | 177 | 1 / 1 | 279 / 277 | 31 / 22 |
| Victims of a session fixation link | 1 | 0 / 0 | 1 / 1 | 0 / 0 |
| Scanners: a whole list, alone or mixed with use | 6 | 0 / 0 | 0 / 0 | 576 / 534 |
| Scanners: 5 addresses for each single path | 207 | 0 / 0 | 56 / 56 | 259 / 238 |

- **What's found:** `PATCH` and `DELETE` of a booking, `PUT` of a profile, a
  `sessionId` in JSON and a beacon sent as text: 4 of the app's 19 groups, but
  98 of the 149 requests `block` refused its people. What isn't: searches, HTML
  posts, messages with commands in them, a file import.
- **With everyone on the route at once** (but the 5 with the same attack, and
  those below), the same 4 are likely and nothing else. The smaller set in the
  repository has one more in `detect`, `920420` under `/post`: 4 customers who
  repeat attacks that paranoia 1 only sees an odd content type in. That's the
  crowd below again; with all the attacks there, others on the path give it
  away. The test names it.
- **At paranoia 4**, no other attack is likely, and 2 of the 4 stay: more rules
  match the same requests.
- **Letting rules that look at values be likely** finds 5 more groups in the
  browser's traffic, and calls 137 crowds of attackers likely. That's why not.
- **2 visitors instead of 3** lets one of those crowds through; 1 lets 39
  customers who repeat an attack through. 5 loses one of the 4. Asking for 5
  ordinary requests loses 3 of them: an API sees few requests per person.
  The limit of 5 paths changed nothing here: the other reasons were enough.

**What it can't do:** several addresses that behave as customers and send what
customers send are taken for customers. The one "same attack" above is that, a
`PATCH` that's an attack only because the test says so, and so are 4 cases made
to show it. And a cookie counts for much: if scanners kept theirs, 4 of the
single paths (`PUT /api/v1/users/1` and the like) would be likely on an app
that answers 200 to anything. What such a crowd could gain is small: a person
is offered a line that lets a method, a type or a name through under one path.
Every rule that looks for an attack stays on there. That's also why no other
rule can be likely.

An exclusion already in place isn't suggested again. One in the deployed
`docktrine.yaml` that the local file lacks is said first: the next deploy
would take it away.

**Put away:** "not ours" hides a suggestion, with who and why, until it's
undone. It comes back by itself only if it covers a new path. Paths are
compared without their IDs, or each new order would bring it back. As it also
silences the alert, it takes `apps.deploy` on the app's environment, or
`routes.manage`; one that's left alone needn't be put away.

**Alert:** when a `likely` one appears on a route in `block`, visitors are
being refused now, so it opens `waf-suggestion` through the
[channels](../alerts.md) that exist. One per route, resolved when nothing is
left to suggest. It names the rule and the path, never a value. A search box
that `block` refuses is never `likely`, so it opens none: the docs say so.

It's looked for every 10 minutes, apart from the loop that reads the events. A
route whose exclusions or put-away ones changed is judged within a minute, one
without new events only once an hour, and one where fewer than 3 addresses with
a session were refused by a rule that can be `likely` isn't judged at all.
Measured on a laptop, with a path and a request for every event:

| 100,000 events | Time | Memory at most |
|---|---|---|
| On one route (the newest 50,000 are read) | 1.2 s | 81 MB |
| On two routes | 3.3 s | 103 MB |
| No visitor with a session, such as scanners | 29 ms | under 1 MB |
| Nothing new since the last look | 14 ms | under 1 MB |

## Paths

An exclusion's path is a prefix, and a hole. So it's the narrowest one that
covers the requests seen:

- `/api/bookings/8f3a/seats` and `/api/bookings/77b0/seats` differ in a
  segment that looks like an ID (a number, a UUID, a long random word, an
  e-mail address): the prefix stops before it, at `/api/bookings/`. A short one
  such as `8f3a` only counts next to another like it. Versions (`v2`) and names
  with a number (`oauth2`) aren't IDs, or `/api/v1` and `/api/v2` would become
  all of `/api/`.
- Other paths stay apart, up to 5 that share their first segment. Past that,
  the deepest directory they share is offered, with what else it covers, and
  only as many are joined as it takes.
- A rule with paths under more than 5 first segments matches all over the
  route: they're listed, not offered.
- `/` is never offered.
- A prefix covers more than its path: `/search` is also `/searches`. The
  answer says so when the route has seen such a path.
- A path the exclusion's own check refuses (spaces, quotes) is shown, not
  offered. Neither is one with `%`, `//`, `.` or `..` in it, or one the gateway
  cut for its length.

## Into docktrine.yaml

`suggest` and `check` print the lines to add. `--write` puts them in, after
showing the change:

- Only lines are inserted. Comments, order and quoting stay as they are, and
  the file is read again afterwards: it has to say the same as before plus the
  exclusions, or nothing is written.
- With anchors or a one-line `{ }` where it would have to write, it prints
  instead and says why. An exclusion that's there already, or in a wider one,
  isn't added again.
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

Of an API description, what's made is decided by what the firewall can see:

- **An ID in a path is one that's seen as an ID,** whatever the example, since an
  exclusion found with `/classes/yoga` would only cover yoga. An example that
  isn't one is sent as well; of a parameter with fixed values, each (ten at most).
- **Optional members are in,** as names are what it finds. Over 500 values, the
  deepest are left out and the request is counted as partial: rule 200005
  refuses bodies with 1000, which no client sends. A schema inside itself is
  followed once.
- **Examples, then a made-up body** only when it has a name that no example has.
- **One request per operation first,** then the variations, so that the limits
  cut those first. Over 1000 operations never fit in one check (GitHub's own API
  has 1307): that's a 2, not a pass.
- **References to other files** aren't opened or fetched: the operation is listed
  as not checked. So is one whose schema can't end.
- **Without `--from`** no `Referer` is sent, and the output says what that misses:
  the example's mistake is then another rule's (943120).

The requests go to the gateway and run through a firewall built for the check
and thrown away, as [patch tests](../firewall.md#virtual-patches) do: the
rules, patches and version that will really run. The route's own config isn't
touched, nothing reaches the app, and no event is stored. The gateway's
endpoint is described in [lb/README.md](../../lb/README.md#the-firewall). It
judges each request as it would arrive: with its protocol, since some rules
only apply to HTTP/1.1, and with its binary body as it is. One that Go's server
would refuse isn't checked, and says so.

- **Settings** are the local `docktrine.yaml`'s, on top of the load balancer's
  default: what the next deploy would run. `--deployed` uses what runs now. It
  always judges as `block`, and says so when the route is in `detect` or `off`.
- **Which requests:** those to the environment's hostnames; the others are
  counted and left out. `--map localhost:5173=shop.example.com` (repeatable)
  is for a recording made locally, and changes `Host`, `Origin` and `Referer`
  together, to `https`. An API description takes `--from https://shop.example.com`, the
  site that calls it, since some rules look at that.
- **Result:** each refused request with its rule, what matched and the
  exclusion. Rules that only logged are counted. The exit code is 0 when all
  pass, 1 when one is refused, 2 when it couldn't tell: CI must not take a
  gateway that's away for a pass. `--json` for programs.
  A refusal is a 1 also when other requests couldn't be checked: more checking
  can't make it a pass. Anything that stops the command is a 2, a missing file
  or a wrong flag included. What matched is named by its variable; its value is
  only in `--json`.
- **An environment that isn't deployed yet** is checked too: the settings come
  from the file.
- **No exclusion is offered** for a body over the limit, a virtual patch or a
  rule that only adds up scores. The answer says what changes those.
- **Not checked:** rate limits, bans, `allow` and `deny`, `max_body`, and the app
  itself.

### Secrets in a recording

A recording has whoever's session it was. Before anything leaves the machine,
the CLI:

- drops `Cookie`, and replaces `Authorization` and headers that look like keys
  with a placeholder;
- replaces the values of fields named like a secret (`password`, `token`,
  `secret`, `apiKey`, `sessionId`...) in queries, forms, uploads, JSON, XML and
  GraphQL, also when one is inside another, and in `Referer`;
- replaces those with a vaguer name (`key`, `code`, `state`...) only when the
  value looks made by a machine, since a code editor's `code` is just what trips
  the rules;
- replaces tokens known by their shape (JWTs, private keys, `user:password@`)
  anywhere, and long random parts of a path after a name such as
  `reset-password`, by an ID, so the path still folds as the real one does;
- never sends responses.

All else stays byte for byte, since the rules may trip on how it's written.

**What can't be read isn't sent,** and is listed as not checked: a compressed
body, a broken upload, a body the recording doesn't have. Browsers differ:

| | Uploads and binary bodies |
|---|---|
| Firefox | exact |
| Chrome | bytes that aren't text are replaced in the recording: checked, marked as inexact |
| Playwright | no body at all: not checked |

Binary bodies are sent as they are; no name in them can be read.

It says how many it replaced, and that a rule those values would have matched
isn't found. The server gets requests, keeps none, and its audit log has their
number only. `--save tests/firewall.json` writes the cleaned list, for a repository,
makes its folder, and never writes over a file that's there. The docs say to look through it first: names
can't tell every secret.

### Limits

Building the rule set takes a gateway real CPU, so: one check or patch test at
a time, 1000 requests and 8 MB as sent, 30 seconds or 10,000 matched rules past
which the rest is reported as not checked (exit code 2), and a busy gateway is
waited for, then said. On a laptop, building takes 0.35 s, an ordinary request
under 1 ms and an 8 KB JSON body 28 ms, so a small gateway can run out of time
on a large recording.
A check with only cleaned `GET`s of images and scripts would be wasteful: exact
repeats, and static files past the first of a kind (one directory, one
extension, nothing odd in the address), are sent once. A list is sent whole.
Requests past the limits are listed as not checked.

It needs `apps.deploy` on the environment, which a CI key has; a custom route,
`routes.manage`. Someone who may deploy can already set the firewall.

An older gateway image can't do it: the answer is "update the load balancer",
as for patch tests.

## Screens

On the Firewall page, **Suggestions** beside the events; on an environment, a
**Firewall** tab with its own. Each has the rule, path, reasons, the lines to
copy (an app) or **Allow this rule** filled in (another route), its events, and
**Not ours**. Checking stays in the CLI, the API and MCP, where the files are.

They're in `web/src/lib/components/firewall`, and can be looked at in every
situation on a [made-up install](../../web/prototypes/container-security/README.md).

![The Firewall page's Suggestions](firewall-exceptions/firewall.png)
![One opened, and one put away](firewall-exceptions/opened.png)
![An environment's Firewall tab](firewall-exceptions/environment.png)
![On a phone: the list, one opened, the form for a custom route, and an older gateway](firewall-exceptions/phone.png)

- **Two lists**, likely and unclear, on one page for all routes. Under them what
  was put away, with who, why and **Undo**, and how many were left alone.
- **A suggestion opens in a drawer** with an address of its own
  (`#/firewall/suggestions?item=<route>:<rule>:<path>`). One that's gone says
  so. `?route=<id>` shows one route's: the alert and a route's page link there.
- **The lines of all likely ones together** are on the environment's tab: pasted
  one by one, each would bring its own `http:`.
- **The tab counts the likely ones only.** The environment says it beside its
  firewall's mode, too.
- **Judging isn't free**, and the API does one route at a time: the page asks
  once as it opens and after a change, only for routes with something refused
  in the last 7 days, one after the other. One that fails doesn't hide the rest,
  and one that was deleted is left out. After putting one away or allowing it,
  only its route is judged again.
- **An app launched from the UI** has no `docktrine.yaml`: the API's answer says
  so (`origin: ui`, from its running deployment), and both pages do.
- **Unknown:** with an older gateway's requests a warning counts them, and a
  visitor is "not known if they use the app", never "0 used the app".
- **Nothing to suggest** isn't the same as a firewall that's off, or as a route
  that couldn't be judged: each says which it is.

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
smaller mistake, since `check` and the events are still there. Several
addresses that do only what customers do are outside it, and
[said so](#what-the-labelled-traffic-says).

## Left out

- Turning exclusions on by themselves, or by a schedule.
- Excluding one parameter of a rule (`ARGS:q` only). Narrower and worth
  having, but the config, manifest, UI and gateway all need it first.
- Checking during `docktrine deploy`. It's one line in CI; it can move there
  once it has proved itself.
- Recording traffic at the gateway: bodies are never kept.
- GraphQL and gRPC descriptions, Postman collections, Swagger 2.
