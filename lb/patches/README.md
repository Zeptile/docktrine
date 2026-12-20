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
between releases (`cmd/patchset`, the Patches workflow), which installs
fetch and push in the gateway's config; see
[releasing](../../docs/releasing.md#virtual-patch-sets). The handler
refuses a set whose rules are anything but `SecRule`, `SecAction` and
`SecMarker` (and comments), so a patch can't include files or change the
engine.
