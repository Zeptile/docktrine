# Labelled traffic

Requests whose sender is known to be ordinary or hostile, and the firewall
events a real gateway makes of them: what `docktrine waf suggest` is judged on.
The design, with the results, is in
[docs/plans/firewall-exceptions.md](../../docs/plans/firewall-exceptions.md#what-the-labelled-traffic-says).

```sh
PLAYWRIGHT=/path/to/node_modules/playwright lb/labelled/run.sh
go run ./lb/labelled judge -v dist/labelled/detect.jsonl.gz dist/labelled/block.jsonl.gz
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
  is as the design has it; `client_any` is its first definition, to compare:
  only the run kept here has it, not a new one.
- `judge.go` is a sketch of the judging, with the thresholds as flags to try
  others. It goes once `suggest` exists and is tested on the same events.
- `record.mjs` records the app as Chrome, Firefox and Playwright save it, for
  the tests of [internal/requests](../../internal/requests): run
  `go run ./lb/labelled app 127.0.0.1:18085`, then `record.mjs 18085 OUT.har chrome`,
  and gzip the result into `testdata/`.
- `bench-evidence.sh` compares what two images cost a request.

The attacks are the [Core Rule Set](https://github.com/coreruleset/coreruleset)'s
tests (Apache 2.0), downloaded in the gateway's version.
