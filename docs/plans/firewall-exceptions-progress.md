# Firewall exceptions: progress

<!-- claude-steps: milestone=firewall-exceptions -->

Finding the firewall exclusions an app needs: `docktrine waf suggest` from what
the firewall matched, `docktrine waf check` from requests given to it before a
release. The design is in [firewall-exceptions.md](firewall-exceptions.md);
this is the order to build it in. One pull request per step, in order, except
that neighbouring steps tagged `parallel` can run at the same time. The steps
without the tag separate the groups: each needs the group before it.

## Scope

- **In:** more evidence on events; suggestions with reasons, putting them away
  and an alert; checking a recording, a list or an API description; the lines
  for `docktrine.yaml`, and writing them. `suggest` in the API, CLI, MCP and
  UI; `check` in the API, CLI and MCP.
- **Out:** excluding anything without a person, excluding one parameter,
  checking inside `docktrine deploy`, recording traffic. The design says why.
- **After the run, by hand:** the release, updating the live gateway, and
  adding a check to the CI of real apps.

## Decisions

Change one only with the reason in the notes.

- **A person adds every exclusion.** No switch, however well hidden.
- **An attack called `likely` is a bug;** a false positive it missed isn't.
- **Reasons, not a score.** Rules and constants in one file, no model.
- **The gateway judges, not the CLI,** so a check runs the rules, patches and
  version that will really run.
- **A check that couldn't run doesn't pass:** exit code 2.
- **Secrets are taken out before they leave the machine,** and no matched value
  is ever written to a file, an alert or the audit log.
- **Unknown is never shown as zero,** such as evidence an older gateway
  doesn't send.
- **Upgrades change nothing:** the Caddy config stays as it was, golden files
  included, and an older gateway image keeps working.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; in
  `lb/docktrine`, if it changed, `go test -mod=mod -race ./...`, then check
  out its `go.mod` again; for the UI, `npm test` and `npm run build` in `web`,
  and Playwright on the changed screens in light, dark and phone width.
- Load balancer changes are also run for real with `lb/smoke-test.sh`. Test
  what must be refused as well as what must pass.
- Never touch the live gateway, its nodes or their apps, even to look, and
  don't read its events for examples. This shell's `DOCKTRINE_API_URL` and
  `DOCKTRINE_API_KEY` point at them, and so do the Docktrine MCP tools: run
  test CLIs with `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- This repository is public: no real server, app, hostname or visitor, and no
  recording of a real site. A weakness found on the way goes to the user, not
  into code comments, notes or pull requests.
- Hostile requests come from the Core Rule Set's tests or lists of paths, and
  only go to a local gateway.
- A new API endpoint comes with its permission check, audit event, tests and
  `./swagger-gen.sh`, and its CLI command and MCP tool in the same step.
- User docs change in the step that changes the behaviour. This isn't a
  roadmap milestone: leave `docs/roadmap.md` and `docs/roadmap/` alone.

## Working side by side

Up to four sessions share this machine. For the steps tagged `parallel`:

- **Names and ports:** put the step's number in the name of every container,
  network, volume and image tag you make, and add it to the usual ports
  (step 4: API on 4003, Vite on 5182). Remove only what carries your number.
- **One test bed at a time:** the smoke tests have fixed names and addresses.
  Before one, `mkdir /tmp/docktrine-bed.lock` and put your step's number in
  it; if it exists, do something else and try again. Remove it when the bed is
  down. Only take over a lock whose step is ticked.
- **Shared files:** put new code in files of its own, and keep edits to
  `waf.go`, `api.go` and the MCP and CLI registrations to a few lines. In a
  conflict there, keep both sides. Never merge generated API docs by hand: run
  `./swagger-gen.sh` again.
- **Stay in your part:** what a neighbour is building isn't there yet. Don't
  build a stand-in; say in the notes what's to be joined up, and the next step
  without the tag does it.

## Try it

- [x] **1. Can the evidence tell them apart?** Make the labelled traffic: the small app, the browser from another domain, the attack tests, the scanner paths and the visitor who tries to fool it, in a folder later steps reuse. Run it through a local gateway patched by hand to record the new fields, in `detect` and in `block`. Settle the reasons, thresholds and rules never suggested, with a table of what each got; measure what `client_ok` costs a request. Results go in the design; no product code. If no attack can be kept from `likely` without losing nearly every false positive, say so and leave this box open: the run stops, and `suggest` is rethought. [Design](firewall-exceptions.md#how-its-tested)
  - The answer is yes, for rules that look at a request's form (911100, 920420, 943110, 943120); rules that look at values are never `likely`. Rules, thresholds and the table are in the design, under Suggestions.
  - **Design changed:** `client_ok` counts only requests that matched nothing and got a 2xx or 304 (it was any 2xx or 3xx). `likely` also needs 3 visitors with `credentials`, and that the same requests match no other rule that isn't likely.
  - Known limit, for the docs of step 12: several addresses that send just what customers send are `likely` (kind `forged`, and one CRS test that is a plain `PATCH`). `TestBar` names that one.
  - `lb/labelled` has the traffic, `run.sh` and a run's events (`events/*.jsonl.gz`, with labels). Step 2: run it with your image as argument, compare with `bench-evidence.sh`, then delete `evidence.patch`. Step 6: test on `events/`, then delete `judge.go` and move `TestBar`.
  - `evidence.patch` is a sketch: it keeps two counts (one is only for comparing) and wasn't tried with streams, websockets or reloads.
  - Trap: Playwright's `extraHTTPHeaders` breaks CORS, so `browse.mjs` has a small forwarder add `X-Forwarded-For`. Playwright isn't a dependency: point `PLAYWRIGHT` at one.
  - Trap: in `block` a booking is never made, so the page's later `PATCH` goes to the same made-up ID: IDs only vary in `detect`.
  - Trap: one request often matches several rules, sometimes one of form and one of values (an NDJSON import: 920420 and 921150). `unclear` should say so.

## First parts, each on its own

- [x] **2. Evidence on events.** `status`, `client_ok` and `credentials` in the gateway's module, `lb.WAFEvent`, the database (added columns, null when unknown), the API and the event's details in the UI. Tested with a stream, a websocket, an app that never answers, a config reload, an older gateway and an older database, and with the map full. The cost per request against step 1's. [Design](firewall-exceptions.md#evidence) <!-- step: parallel -->
  - **Notes (step 2):**
    - Events carry `status`, `client_ok` and `credentials`: `lb/docktrine/evidence.go`, then pointers in `lb.WAFEvent` and `database.WAFEvent`. Nil/null is unknown (older gateway, events stored before, rate limits, bans); 0 is a real zero. `status` 0 always means refused.
    - Step 1's labelled traffic gives the same table with the real module, in `detect` and `block`. `evidence.patch` is gone; `run.sh` builds `lb/` as it is. New runs have no `client_any` (only the events in `events/` do).
    - Cost: 0.18 µs, 72 bytes; through a gateway, within the noise (-6 µs of 655 µs CPU).
    - **Step 4:** a `WAF` with a `sink` records no evidence and counts nobody, so patch tests answer as before. A check should use a `sink` too. All calls to the app go through `w.serve`, refusals through `w.logRefused`.
    - **Step 6:** an event is stored when its request is answered, so IDs aren't in order of time: use `at`. All events of a request share the same evidence.
    - **Step 6:** `client_ok` is in the gateway's memory: after a restart, or pushed out of a full map (131,072 visitors), a customer counts from 0. That only makes a suggestion less likely.
    - `status` can be the gateway's own: 502 (no backend, or cut), 499 (the visitor left before an answer).
    - `serveNoting` (`answer.go`) is shared with the traffic counters, which had the same wrapper.
    - An event waiting for its answer is lost if the gateway restarts. A config load doesn't lose it (tested).
    - Trap: other sessions' containers can fill the disk; `run.sh` then fails while writing its last files. The `.events` file is complete, so `labelled events` can be run again on it.
- [x] **3. Paths and docktrine.yaml.** A package both commands use: events or refused requests in, the narrowest exclusions out; and `--write`'s editor for the manifest. Tested on IDs of every kind, on every `docktrine.yaml` in the docs and tests, with comments, anchors, one-line maps, several environments and CRLF: what isn't added stays the same byte for byte. No command yet. [Design](firewall-exceptions.md#paths) <!-- step: parallel -->
  - **Notes (step 3):**
    - New package `internal/exclusions`, not used by anything yet: `Fold` (path → prefix without IDs), `Find` (refused requests → exclusions, or why there's none), `Write` (into `docktrine.yaml`), `Snippet` (the lines to print).
    - `ErrByHand` from `Write` means "the file is fine, print `Snippet` and the reason"; any other error is a real one (no such environment, no hostnames, invalid file). It doesn't touch the disk: the caller shows `Edit.Lines` at `Edit.Line`, then saves `Edit.Data`.
    - Step 6: group with `Fold` over all of a route's paths at once, since short IDs (`8f3a`) are only recognised next to others. Use customers' paths only, or a scanner's made-up ones can widen a fold. Then give `Find` only the events of the groups to offer, and every path seen as `seen`. It replaces `fold`/`isID` in `lb/labelled/judge.go`.
    - Step 7: paths must be decoded and without the query, as in events (`url.URL.Path`), not the raw target.
    - `Find` can return a rule's exclusions and a `Why` entry side by side: a check with a `Why` left can't be made to pass by adding what's offered.
    - **Design changed** (Paths): paths stay apart up to 5 whatever they share, not only when it's one segment; joining takes the deepest directory first. More than 5 first segments: listed, not offered. Paths with `%`, `//`, `.` or `..` aren't offered.
    - `Snippet` and `Write` put the rule's message as a comment above each; the design's example output has none: blank `Message` before `Snippet` to get that.
    - `Edit.Without` also names `preview` when it has hostnames.
    - Known limits: a digit alone is always an ID, so `/rest/api/3/issue` gives `/rest/api/`; lowercase words without digits are never one.
    - Trap: YAML also breaks lines at U+0085, U+2028 and U+2029, so line numbers go off; `Write` refuses those files.
    - CI flake, not from this step: `install-cli (windows-11-arm)` failed once at "a second update" (`couldn't replace docktrine.exe … being used by another process`) and passed on a rerun. `replaceBinary` (`cmd/cli/commands/update.go`) renames the new .exe right after running it, without a retry.
- [x] **4. Checks on the gateway.** `POST /docktrine/waf/check`: requests and a route's firewall settings in, what each got out. Shares the patch test's code and its lock, with the config's patch set instead of one patch, and a time budget. Patch tests answer as before. Tested against the real handler: the same request gets the same answer from a check and from a route with those settings, exclusions, patches and body limits included. [Design](firewall-exceptions.md#checking-requests) <!-- step: parallel -->
  - **Notes (step 4):**
    - `POST /docktrine/waf/check` is in `lb/docktrine/wafcheck.go`; it shares `buildTest`/`runTest` and the lock with patch tests (`patchtest.go`). Format and limits: `lb/README.md`, "Checks".
    - **Step 7:** `firewall` is what `renderWAF` makes, minus `"handler"` (unknown fields are refused, `route` and `mode` are ignored). `renderWAF` returns nil when the mode is off, so render with a mode set. No Go client yet: `lb.GatewayState` needs `waf_checks` (false: "update the load balancer") and `AdminClient` a method.
    - **Step 7:** a result counts only with `checked: true`. `checked: false` (own `error`, or the answer's `stopped`) must lead to exit code 2, never a pass.
    - **Step 7:** the gateway doesn't wait for a busy lock, it answers 429: the waiting is Docktrine's to do. The 30 s budget is looked at between requests, and one 7 MB JSON under a huge `body_limit` took 25 s: use a timeout of about 2 minutes, as for patch tests.
    - **Step 7:** the 8 MiB is the JSON as sent, so base64 bodies count a third more. A larger recording can be split over several checks, one after the other.
    - **Step 7:** a route's `max_body_size` and basic auth run before the firewall and aren't checked.
    - **Step 5's requests** fit as they are if they have `name, method, target, headers, body` plus `body_base64` and `protocol` (exactly `HTTP/1.1`, `HTTP/2.0`, `HTTP/3.0`; a recording's `h2`/`h3` must be translated, and `:authority` and the like dropped). `Content-Length` is recomputed; one header value per name.
    - Trap: when a rule matches several parameters, Coraza names any one of them, differently from one sending to the next (map order), on routes too. An event's `variable` isn't stable; rule IDs are.
    - Trap: `Admin` is provisioned before the config's apps, so the patch set is read from `caddy.ActiveContext()` at each check.
    - Existing bug, not fixed here: Docktrine accepts a local patch (`LP-0001`) in a route's `patches_off`, but the handler's `Validate` only takes `VP-` IDs, so the gateway refuses the config (seen in a test with `caddy.Load`). A check with one gets a 400 as well.
    - Trap: CI's `image` job can fail in `test-security-try.sh` with "stack: put back … Going back to how it ran before failed too". That's the timing bug PR #231 fixed on `main` (v0.5.3), not the step's change: rerun the job. It goes away once `main` is merged into `milestone/firewall-exceptions`.
- [x] **5. Reading requests.** A package that reads a recording or a list into requests: HTTP/2 recordings, forms, uploads, binary bodies, hosts and `--map`, repeats and static files. Secrets are replaced, and a test looks for planted ones in every place a recording can have them. Bounded in size and depth. Recordings from Chrome, Firefox and Playwright of step 1's app. No command yet. [Design](firewall-exceptions.md#secrets-in-a-recording) <!-- step: parallel -->
  - **Notes (step 5):**
    - New package `internal/requests`, not used by anything yet: `Read(file, Options{Hosts, Map})` → `Result`; `ParseMapping` for `--map`; `Write` for `--save`. `Request` marshals to exactly what step 4's `requests` takes (`body_base64` and `protocol` included).
    - **Step 7:** `Result.Unread` (name and why) are requests that should be checked and weren't: exit code 2, never a pass. Playwright's `recordHar` saves no body for uploads and binary bodies, so any such recording has some.
    - **Step 7:** `Request.Inexact` (Chrome's binary bodies, not in the JSON) means the result may differ from the real one: say so. `--save` loses the mark.
    - **Step 7:** print `Elsewhere` (host with port → count): when nothing is kept, it's what to give `--map`. Also `Secrets` and `Cookies`. No requests kept isn't a pass either; the gateway answers 400 to an empty check.
    - **Step 7:** requests are capped at 8 MB minus 256 KB, counted as `json.Marshal` writes them (`<` is 6 bytes). Send them with that encoder. What's past it is in `Unread`; nothing splits a recording over several checks.
    - **Step 7:** `Hosts` must be the final hostnames (`{branch}` filled in). A list's request without `Host` gets the first one that isn't a wildcard.
    - **Step 11:** `Read` tells kinds apart by the first of `log`, `requests` or `[`; an OpenAPI file is `ErrUnknown` for now, YAML too. Add it in `reader.read`; made requests should go through `reader.add`, which cleans and counts.
    - Replaced path segments become a zero UUID, not `redacted`, so that `exclusions.Fold` sees an ID. Names of secrets are in `names.go`; vague ones (`key`, `code`, `state`) only count when the value looks random.
    - `--map` doesn't change local addresses inside queries and bodies (`?return_to=http://localhost:5173/`): a rule may trip on those only in the recording.
    - `lb/labelled/record.mjs` makes the recordings again. Trap: Chrome's network tab needs the full Chromium (`channel: "chromium"`), not Playwright's headless shell; Firefox needs `MOZ_REMOTE_ALLOW_SYSTEM_ACCESS=1`.

## The two commands

- [x] **6. `waf suggest`.** Joins steps 2 and 3: the groups, their reasons and the three answers, in the API, the CLI (`--since`, `--all`, `--json`, `--write`) and MCP, whose description says to ask the user before adding any. Says which exclusions the deployed file has and the local one lacks. Custom routes get the `waf exclude` line. Whoever sees the route's events sees its suggestions. Step 1's labelled traffic becomes a test: no attack is `likely`. [Design](firewall-exceptions.md#suggestions)
  - **Notes (step 6):**
    - The judging is `internal/suggest`: rules and thresholds in `rules.go`, `Judge` in `suggest.go`. `GET /firewall/suggestions` (`cmd/api/handlers/waf_suggest.go`), `docktrine waf suggest` (`waf_suggest.go`), MCP `suggest_firewall_exclusions`. `judge.go` is gone; `TestBar` judges `events/`, or a whole run with `LABELLED=dir`. A new full run passes in both modes.
    - **Design corrected:** in `events/`, everyone at once gives a 5th likely one in `detect` (`920420 /post`, 4 patient attackers, the known limit). Step 1's sketch says so too; a full run doesn't. `TestBar` names it.
    - A likely suggestion is one exclusion and can join several groups; the others are one per rule and path. **Step 8:** put away by rule and `path`, and compare `paths` (at most 20, `path_count` says how many) to see a new one. Only exclusions the route has *deployed* are left out.
    - **Step 8:** keep `variables` out of alerts and the audit log: a body that doesn't parse can become a parameter's name.
    - **Steps 9 and 10:** a visitor chose the paths and variables. A path may hold `$()`, so commands need quoting (`shellQuote` in the CLI).
    - `missing_in_file` is only in the CLI's `--json`: the API doesn't know the file, null is "no such file here".
    - It reads the route's newest 50,000 events (`cut` says there were more). Judging 100,000 from as many visitors took 0.7 s.
    - A visitor who had a body refused for its size, or hit a rate limit, isn't a customer, as the design has it. An app with many of those gets fewer suggestions.
    - Trap: `swagger-gen.sh` also leaves `docs/swagger.yaml` (ignored by git), and then `TestWriteEveryManifest` fails on it: delete both `swagger.*`.
- [x] **7. `waf check`.** Joins steps 3, 4 and 5: the local file's settings on the load balancer's default, `--deployed`, `--map`, `--save`, `--write`, `--json`, the exit codes, and a wait when the gateway is busy. API, CLI and MCP. Tested end to end from an app with the example's mistake: it fails, `--write`, it passes; and with a gateway that's away, too old, or out of time, which is a 2. A CI example in the docs. [Design](firewall-exceptions.md#checking-requests) <!-- step: parallel -->
  - **Notes (step 7):**
    - `docktrine waf check` (`cmd/cli/commands/waf_check.go`), `POST /firewall/check` (`cmd/api/handlers/waf_check.go`: settings, permissions, judging), `gateway.Manager.CheckFirewall` (waits up to a minute for a busy gateway, one check at a time), MCP `check_firewall`. No change to the gateway's module.
    - The API's `firewall` is `http.firewall` in `docktrine.yaml`'s own form (`body_limit: "256KB"`), so the server reads it as a deploy would. `{}` is the default's settings; left out, what runs now. An environment that isn't deployed yet works when it's given.
    - Exit codes: `exitError` and `failCode` in `cmd/cli/commands/exitcode.go`; `main.go` uses `ExitCode(err)`. Login, flag and version errors are a 2 for this command. Refused wins over unchecked: a 1.
    - **Design completed** (Checking requests): the above, `--save` never writes over a file, matched values only in `--json`, and no exclusion for a body over the limit, a virtual patch or the rules that add up scores (949xxx, 959xxx, 980xxx). `suggest` doesn't leave those last ones out (`never` in `internal/suggest/rules.go`): rare, not changed here.
    - `offerExclusions` in `waf_suggest.go` is now shared by both commands: it prints the lines or writes them.
    - **Step 11:** the CLI reads files with `requests.Read` and only knows its `Options`; `--from` has to be added to both. The 1000 requests and 8 MB are over all files together (`readCheckFiles`).
    - **Step 12:** if Docktrine's own route has its firewall in `block`, that route's `body_limit` (128 KiB by default) should also refuse a larger check with a 413, an exit code 2. Read from the code and said in the docs, not tried. The API itself takes 8 MB on this path only (`middleware/body.go`), 4 MB elsewhere, `/mcp` included.
    - A JSON body with too many values is refused by rule 200005 (argument limit), and an exclusion is offered for it like any other rule.
    - Trap: `internal/lb` can't import `internal/requests` (its tests import `exclusions`, which imports `lb`), so `lb.WAFCheck.Requests` is `any`.
    - To try it without a node: a gateway container and the API (static binary in busybox, `DOCKTRINE_ROUTER=lb`) sharing one admin volume at `/run/docktrine-lb` is enough; the API needs no Docker socket.
    - Trap: a new audit action (`act("…")`) needs its wording in `web/src/lib/audit.ts`, or CI's `web` job fails (`audit.test.ts`): run `npm test` in `web` for API steps too. CI's `image` job also failed once with step 4's "Going back to how it ran before failed too", which #231 fixes on `main`.
- [x] **8. Putting away and the alert.** "Not ours" with a reason, listed and undone, in the API, CLI and MCP; the `waf-suggestion` alert, once per route, through the channels that exist, and who may see it. Suggestions are worked out on a schedule for it: say what that costs with 100,000 events. Tested with a fake channel: it opens once, stays quiet when put away, and resolves after the deploy. [Design](firewall-exceptions.md#suggestions) <!-- step: parallel -->
  - **Notes (step 8):**
    - `suggest.Route(db, routeID, exclusions, since)` (`internal/suggest/route.go`) reads, judges and hides what's put away; the API, putting away and the alert share it. `All` has everything, `Shown` what's left.
    - Put away: `POST`/`DELETE /routes/{id}/firewall/put-away` (rule and path exactly as the suggestion has them), `docktrine waf put-away`, MCP `put_away_firewall_suggestion`. Listed as `put_away` in `GET /firewall/suggestions` (never null) and with `waf suggest --all`; hidden ones aren't in the counts. One left alone can't be put away.
    - **Decision:** it takes `apps.deploy` on the app's environment or `routes.manage`, since it also silences the alert. The MCP tool is only offered with `apps.deploy` somewhere; a key with just `routes.manage` uses the API or CLI.
    - **Design refined:** "a new path" is compared without IDs (`Suggestion.Places`, not in the JSON), or every new order would bring it back.
    - `waf_put_away` has no foreign key on purpose: a deploy deletes an app's routes and inserts them again with the same IDs, so a cascade would empty it.
    - The alert is `internal/lb/gateway/waf_suggest.go`, in a loop of its own (`RunSuggestions`). Judged every 10 minutes; within a minute after a deploy or a put-away; hourly without new events. At worst (100,000 events on two routes) 3.3 s and about 100 MB: `COST=1 go test -run SuggestionsCost -v ./internal/lb/gateway`.
    - Who sees it: whoever sees the route. Detect-era events count once the route is in `block`.
    - **Steps 9 and 10:** the dashboard's item ("Needs attention", kind `waf-suggestion`) links to the route's events by rule; point it at the Suggestions screen (`wafAttention` in `dashboardlb.go`). The audit wording is there.
    - Trap: a channel groups the same kind for 5 minutes, so a resolve soon after the open arrives late; look in `alerts` instead of waiting. A new audit action needs its wording in `web/src/lib/audit.ts`, or `npm test` fails.

## Screens

- [x] **9. The screens, designed as a whole.** A prototype from the existing components: suggestions on the Firewall page and on an environment, one opened with its reasons, the lines to copy, the form for a custom route, putting away, nothing to suggest, and evidence an older gateway doesn't send. Light, dark and phone. Nothing else is built. Leave this step's box open in the pull request, even though the runner asks for a tick: the run then stops after the merge, the user looks at the prototype, ticks the box and starts it again. [Design](firewall-exceptions.md#screens)
  - **Notes (step 9):** the box is open on purpose: look at the prototype, then tick it.
    - `web/prototypes/firewall-suggestions` (its README says how to run it and where to look): the real UI on a mock. `web/src` is unchanged; `vite.config.ts` puts the lines into `Firewall`, `EnvironmentDetail` and `RouteFirewall` as they load, and fails if a line it looks for changed. Those edits are step 10's diff.
    - **Decisions** are in the design (Screens), with pictures: a Suggestions tab for all routes, a new Firewall tab on an environment, a drawer with an address, likely ones counted, judged once per visit and not polled.
    - **Step 10:** move the `.svelte` files to `components/firewall`, `suggestions.ts`' calls and types to `api.ts`, and take the prototype away, its line in `docs/development.md` too; `check.mjs`' uses are worth keeping for the docs' pictures.
    - **Step 10:** `ExclusionForm` takes an event; the prototype passes a made-up one (`as never`). Give it the rule, message and path instead, and a hint that doesn't say "shorten it".
    - **Step 10:** the dashboard's item can link to `#/firewall/suggestions?route=<id>`.
    - **Open:** an app launched from the UI has no `docktrine.yaml`. The environment's tab knows (`spec.origin`) and says so; on the Firewall page the API's answer doesn't tell.
    - **Open:** opening the Firewall page judges every route with refusals, at worst seconds (step 8's cost). If that's too much on a small server, load it only on the tab and leave the count out.
    - The mock's reasons are copied from `internal/suggest`; it isn't tested against the API.
- [x] **10. Suggestions in the UI.** Builds step 9 with shared components and no new look: names, spacing, empty and error states, phones. Docs screenshots. <!-- step: parallel -->
  - **Decided by the user after step 9's prototype:**
    - The Suggestions tab's count shows as soon as the Firewall page opens, as in the prototype; the cost of judging the routes on each visit is accepted.
    - An app launched from the UI has no `docktrine.yaml`: add that to the suggestions API's answer (with its tests and `./swagger-gen.sh`), and say so on the Firewall page as the environment's tab does.
  - **Notes (step 10):**
    - The screens are in `web/src/lib/components/firewall` (`Suggestions`, `SuggestionDrawer`, `PutAwayForm`, `EnvFirewall`, `suggestions.ts` with tests); the calls and types in `api.ts`. No new look: they match step 9's prototype, which is gone.
    - Its mock and checks moved to `web/prototypes/container-security` (`firewall.ts`, `check-firewall.mjs`; views `firewall-empty`, `firewall-old`, ...), as `shots.mjs` there takes the docs' pictures.
    - API: `origin: "ui"` in `GET /firewall/suggestions` for an app launched from the UI (from its running deployment); left out otherwise. Both pages say it needs a `docktrine.yaml`. The CLI's `waf suggest` text and the MCP description don't mention it yet; `--json` and MCP pass the field on.
    - The dashboard's `waf-suggestion` item links to `#/firewall/suggestions?route=<id>`.
    - Decisions: after putting away, undoing or allowing one from the Suggestions tab, only that route is judged again; a changed mode or an exclusion from an event judges all. Routes deleted since (404) are left out, not shown as failed. An environment is judged again after a deploy.
    - Trap: `./swagger-gen.sh` leaves git-ignored `docs/swagger.yaml` and `.json`; with them there, `TestWriteEveryManifest` (`internal/exclusions`) fails. Remove them after generating.
    - Trap: `web/src/lib/api.ts` can't be imported by a value in `npm test` (parameter properties), so `suggestions.ts` gets `api.firewall` passed in.
    - Checked on the real API with a seeded database, no Docker and no gateway; not yet with events a real gateway sent (step 12's rehearsal).
    - Left: `docs/assets/screenshots/firewall-*`, `firewall-events-*`, `firewall-bans-*`, `environment-*` and `vulnerabilities-*` were taken with an older mock that isn't in the repository, so they lack the new tabs.
- [x] **11. API descriptions.** `waf check` reads OpenAPI 3, JSON or YAML: every operation with its examples or made-up values, `--from`, and references inside the file only, loops included. Says which operations it couldn't make a request for. Tested on a few large public descriptions, and on one with the example's mistake. [Design](firewall-exceptions.md#checking-requests) <!-- step: parallel -->
  - **Notes (step 11):**
    - `requests.Read` also takes OpenAPI 3 (JSON or YAML, kind from the content): `tree.go` (both formats into one tree, `$ref`), `sample.go` (a value for a schema), `openapi.go` (operations into requests, through `reader.add`). The CLI got `--from`; the API and the gateway's module didn't change, and the MCP tool's description only points to the CLI.
    - **Design completed** (Checking requests): how IDs in paths, optional members, limits and variations are made, and why.
    - Path parameters get a value `exclusions.Fold` sees as an ID, else the exclusion would be for the example only. `{id}.json` needs another ID (`madeID`) than a whole segment: a zero UUID isn't recognised with something after it. If `Fold` changes, `TestDescriptionPathsFold` says so.
    - **Limit left as it is:** over 1000 operations never fit in one check, so GitHub's API (1307) can't pass (exit 2, or 1 when something's refused). Splitting a file over several checks would fix it; said in the docs.
    - Without `--from` there's no `Referer`, so the example's mistake is 943120, not 943110; the output says to give it.
    - A name like `disable_user_authentication` counts as a secret: a made-up `true` in a form is replaced and counted under "Taken out". Harmless, but the number can surprise.
    - Tried on GitHub, Stripe (JSON and YAML give the same requests), Discord, OpenAI, Twilio, Kubernetes apps and Petstore, reading and a real gateway: `DOCKTRINE_TEST_DESCRIPTIONS=<dir> go test ./internal/requests -run Public -v` reads a directory of them again. They aren't in the repository.
    - Trap: `go test -fuzz` sits at 0 execs/sec while it minimises; use `-fuzzminimizetime 1x`.
    - **Step 12:** `lb/test-gateway.sh` has the description with the example's mistake (`TestWAFCheckAgainstDocker`). `lb/smoke-test.sh` wasn't run, as `lb/` didn't change.

## Finish

- [x] **12. Rehearsal and docs.** On a throwaway gateway: upgrade from the last release and show that the Caddy config and the answers to requests didn't change; then a new app from nothing, with a check in its CI, `detect`, suggestions, `block`, and an attack that stays refused after every exclusion. "False positives" in `docs/firewall.md` rewritten around the two commands, what's lasting of the design moved there, the Docktrine skill for Claude Code, and the change log's draft. The user removes `docs/plans` before the release.
  - **Notes (step 12):**
    - `main` (v0.5.3) is merged into this branch: the milestone didn't have it, and it's the release the rehearsal upgrades from.
    - **Upgrade, v0.5.3 to this:** installed with the installer on `docker:dind`, one node joined, 6 routes in every mode. The Caddy config is the same byte for byte, and so are 25,272 answers (4,212 requests per route), but for the seconds left on the page of a used-up rate limit. Rate limits count from 0 after it, as after any new image.
    - **New app:** CI failed (1), `--write`, CI passed; `detect` with 26 people in a browser and 8,424 test requests, mostly attacks: 2 likely, both the app's. In `block` without them the alert opened, and it resolved after the deploy. With all 18 exclusions in, unclear ones too, no request of the battery that was refused got through, nor did 11 attacks aimed at the excluded paths.
    - One of the 26 stayed refused: a message with `/etc/profile` (930120, never suggested). `waf check` offers that one; the docs say so.
    - **Fixed:** `--save tests/firewall.json` failed in a repository without a `tests/`. It makes the folder now.
    - **Moved out of `docs/plans`:** what users need to `docs/firewall.md`, the measurements to `lb/labelled/README.md`. No code comment points into `docs/plans` anymore, so it can be removed.
    - The change log's draft says v0.5.4 and 2026-12-27: check both when tagging.
    - The Claude Code skill isn't in the repository: `~/.claude/skills/docktrine` on this machine is updated.
    - Trap: a node's ingress and a second gateway image have to be loaded into `docker:dind` by hand on arm64, as releases are amd64.
