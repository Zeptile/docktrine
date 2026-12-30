# Labelled traffic

Requests whose sender is known to be ordinary or hostile, and the firewall
events a real gateway makes of them: what `docktrine waf suggest` is judged on.
What users are told of it is in
[docs/firewall.md](../../docs/firewall.md#how-it-decides).

```sh
PLAYWRIGHT=/path/to/node_modules/playwright lb/labelled/run.sh
LABELLED=$PWD/dist/labelled go test -run TestBar -v ./internal/suggest   # judges them, with a table
```

About a minute and a half, once the image is built. It runs everything in
`detect`, then in `block`, on local containers only: never point it at a real
gateway.

| Kind | Who |
|---|---|
| `browser` | 26 people using the small app (`app.go`, `site/`) in Chromium. Its page is on another domain than its API |
| `corpus` | the patches' [ordinary requests](../patches/corpus/ordinary.json), 4 visitors each, without a cookie |
| `lone`, `machine` | one person who keeps trying one thing; a webhook that does nothing else |
| `attack-alone` | each of the Core Rule Set's own attack tests, once, from an address of its own |
| `attack-mixed` | all of a rule's tests from one address, after ordinary use |
| `attack-fooler` | ordinary use with a session, then one attack to one path 5 times |
| `attack-foolers` | the same from 5 addresses, one attack per rule |
| `attack-crowd` | 5 addresses, ordinary use, each another attack of the rule to one search page |
| `attack-link` | victims of a session fixation: 5 customers who followed a link |
| `scan-list`, `scan-mixed` | `scanners.txt` from top to bottom, 5 addresses; one that also uses the app |
| `scan-one` | each line of it, from 5 addresses that try nothing else |
| `forged` | 5 addresses that send exactly what customers do. Nothing can tell these apart |

The hosts are the shop and its API, `spa` (200 to any path and method, the
worst case for "the app answered it") and `login` (sends everyone to `/login`).

- `events/` has a run's events, with one attack per rule for `attack-alone`
  and `attack-fooler` and one rule for `attack-mixed`; `run.sh` makes them all.
  A line is an event as the gateway has it, with `kind` and `case`. `client_ok`
  is the event's; `client_any` also counted redirects, to compare: only the run
  kept here has it, not a new one.
- They're judged by [internal/suggest](../../internal/suggest), whose `TestBar`
  runs on `events/`: no attack may be `likely`.
- `record.mjs` records the app as Chrome, Firefox and Playwright save it, for
  the tests of [internal/requests](../../internal/requests): run
  `go run ./lb/labelled app 127.0.0.1:18085`, then `record.mjs 18085 OUT.har chrome`,
  and gzip the result into `testdata/`.
- `bench-evidence.sh` compares what two images cost a request.

The attacks are the [Core Rule Set](https://github.com/coreruleset/coreruleset)'s
tests (Apache 2.0), downloaded in the gateway's version.

## The bar

No attack in the set is `likely`. Missing a false positive is the smaller
mistake, since `waf check` and the events are still there. Several addresses
that do only what customers do are outside it: nothing can tell them apart.

## Results

Each case is judged as if nobody else had come. Groups (a rule under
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

The evidence itself (`client_ok`, counted for every request) costs 0.18 µs a
request and 17.5 MiB with its map full, at 131,072 visitors. It doesn't count
redirects, or an app that sends everyone to its sign-in page would call every
scanner a customer, nor requests that matched a rule, or an attack the app
answered would count for the next one.
