# Virtual patches

Targeted firewall rules for known, exploited CVEs whose requests have a
clear shape. They're bundled in the gateway's image
(`/usr/share/docktrine-lb/patches`), and the `docktrine_waf` handler runs
them on every route whose firewall isn't off, before the Core Rule Set,
following its mode. A route turns one off with `patches_off`. Users' side:
[docs/firewall.md](../../docs/firewall.md#virtual-patches).

## A patch

One directory per patch, named by its ID, `VP-` and four digits:

```
VP-0001/
  patch.json   what it patches, where it comes from, its tests
  rules.conf   its rules, in SecLang (Coraza's ModSecurity language)
```

`patch.json`:

| Field | |
|---|---|
| `id` | The directory's name. Never reused. |
| `cves` | The CVEs it covers, one or more. |
| `title` | One line, shown in lists. |
| `software`, `versions`, `fixed` | The affected software and versions, and the releases that fix them, as the advisory says. |
| `sources` | Where it comes from: `kind` is `advisory` (at least one), `request-template` (an exploit request, such as a nuclei template) or `rule` (a rule it was drawn from); `url`; `licence` for templates and rules; `note`: what was taken from it. |
| `tests.caught` | Requests it must catch: the advisory's and templates' exploits, and their variants. |
| `tests.pass` | Look-alikes it must let through: ordinary requests that share a word or a header. |
| `evidence` | Only for a patch promoted from a local one: what it did on the maintainer's install (written by `promote`, below). Not in the published set. |

A request is `{name, method, target, headers, body}`; `target` is the raw
request target, as a client sends it (`/cgi-bin/.%2e/etc/passwd`). The
harness parses it as Go's HTTP server does, so a target the gateway
refuses as malformed can't be a test.

`rules.conf`:

- Rule IDs: patch `VP-N` has `3000000 + 100N` to `+99` (VP-0001: 3000100
  to 3000199). The handler refuses to load a patch with an ID outside its
  range. Local patches, added to one install with `docktrine waf patch
  add` ([firewall.md](../../docs/firewall.md#local-patches)), are `LP-N`,
  with `4000000 + 100N` to `+99`; they never go in this directory.
- Each rule `deny,status:403,log`, with a `msg` saying what it caught
  (the handler adds `Virtual patch VP-N (CVE): ` in front) and
  `tag:'virtual-patch'`. In detect mode the deny is only logged.
- Phase 1 for what's in the URI and headers, phase 2 for the body. Match
  the exploit's shape, not a word: a patch runs on every route, whatever
  the app.

## The maintainer's playbook

For Claude Code working in this repository, asked to add a patch to the
official set. The patch comes from one of two places:

- **A candidate:** a CVE from `docktrine waf candidates` (or the MCP tool
  `list_patch_candidates`) on the maintainer's install, ranked exploited in
  the wild first. Take the top one that isn't covered here, check it isn't
  in `withdrawn.json`, and write it as below. When no precise rule is
  possible (the exploit looks like an ordinary request, or doesn't come
  over HTTP), skip it there with the reason
  (`docktrine waf candidates skip CVE --reason ...`) and take the next.
- **A local patch that proved itself:** one the maintainer added to their
  own install (`docktrine waf patch add`, see
  [firewall.md](../../docs/firewall.md#local-patches)), left in detect for
  at least 7 days on real traffic. Promote it (below) rather than writing
  it again.

Either way:

1. Read the sources yourself: the advisory, then the exploit requests in
   open sources (the candidate's nuclei templates, MIT, and Emerging
   Threats rules, BSD range only). Fetch the raw template; candidates'
   links can be stale (a template moved to `javascript/` isn't an HTTP
   one). Never write from memory.
2. Write `VP-<next>/` (the next number after every directory here and
   every ID in `withdrawn.json`): `patch.json` with every source and its
   licence, `rules.conf` in its rule range, tests both ways.
3. `lb/patches/test VP-<N>` until clean. A look-alike or corpus request it
   catches means the rule is too wide: narrow it, never drop the test. A
   request a real app sends that it catches goes into
   `corpus/ordinary.json` first.
4. Open a pull request with the CVE, the sources, what the rule matches
   and why that's the exploit's shape, and the harness's output. The
   Patches workflow runs the harness on it again.
5. Once merged, the workflow publishes a set; each install runs the new
   patch in detect for 3 days before it blocks
   ([staged rollout](../../docs/firewall.md#staged-rollout)).

## Promoting a local patch

On the maintainer's install, once the local patch has logged for 7 days
or more:

```bash
docktrine waf patch list --json > list.json
```

Then write `record.json`, what Docktrine doesn't count per patch:

```json
{
  "install": "what it runs: a Next.js shop, Gitea, Nextcloud",
  "requests": 1843211,
  "matches": 3,
  "false_positives": [
    {"event": 4410, "note": "a health checker sent the header; narrowed the rule, tested again", "cleared": true}
  ]
}
```

- `requests`: the requests the routes running it saw over those days (the
  routes' traffic: the UI's graphs or the MCP tool `route_traffic`).
- `matches`: its events (`docktrine waf events --since <added_at> --json`,
  those whose message names the patch).
- `false_positives`: each of those events that was an ordinary request,
  and whether it's cleared: the patch narrowed and tested again (`waf
  patch test`), or the event shown to be an attack after all.

```bash
lb/patches/promote list.json record.json LP-0003
```

It refuses a patch switched off, without a passed test, that logged for
less than 7 days (from when it was added to when it was promoted on the
install, or now), or with a false positive not cleared. Otherwise it
writes `VP-<next>/` with the rules moved to its range and the record in
`evidence`, and prints the pull request's summary. Run `lb/patches/test
VP-<N>` and open the pull request as above. (`go run ./cmd/patchset
promote -min-detect 240h ...` asks for longer.)

## Withdrawing a patch

When a published patch catches too much, or a better one replaces it:
remove its directory and add it to `withdrawn.json`:

```json
{"withdrawn": [{"id": "VP-0003", "cves": ["CVE-2022-22965"], "date": "2026-12-20", "reason": "caught Spring apps' ordinary form posts"}]}
```

The next set doesn't have it, so installs drop it on their next fetch.
Its ID is never given again, and routes may still name it in
`patches_off`. The set's build refuses a withdrawn ID with its directory
still there.

## Writing one

1. Read the advisory, and the exploit requests in open sources
   (nuclei-templates, MIT). Write from them, not from memory, and list
   them in `sources`.
2. Write `rules.conf`, and the tests both ways.
3. `lb/patches/test` (or `lb/patches/test VP-0006`). It runs every patch
   against the handler: its own tests in block mode (403, an event naming
   the patch and CVE), in detect mode (passed on, logged as would-block)
   and turned off (nothing), and the corpus of ordinary traffic in
   `corpus/ordinary.json`, which no patch may catch. CI runs the same
   tests with the module's (`go test ./...` in `lb/docktrine`).
4. A patch that catches something ordinary: add that request to the
   corpus, then fix the patch.

The image picks up every `VP-*` directory; Docktrine's binary embeds the
`patch.json` files to list them and check `patches_off`
(`patches.go`).

Merged into `main`, a change here is also published as a signed set
between releases (`cmd/patchset`, the Patches workflow, which also runs the
harness on every pull request that changes this directory), which installs
fetch and push in the gateway's config, new patches in detect first; see
[releasing](../../docs/releasing.md#virtual-patch-sets). The handler
refuses a set whose rules are anything but `SecRule`, `SecAction` and
`SecMarker` (and comments), so a patch can't include files or change the
engine.
