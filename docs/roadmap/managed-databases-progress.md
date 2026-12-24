# Managed databases: progress

<!-- claude-steps: milestone=managed-databases -->

PostgreSQL as a resource of its own next to apps: created in one step, linked
to apps, backed up without stopping, restored to any moment, and copied to
other nodes. The design is in [managed-databases.md](managed-databases.md);
this is the order to build it in. One pull request per step, in order, except
that neighbouring steps tagged `parallel` can run at the same time.

## Scope

- **In:** PostgreSQL on one node; linked apps; snapshots on the node and in
  S3-compatible storage; restore to a point in time; import from an app's
  own database; minor upgrades; read replicas; promotion by hand;
  monitoring. Each in the API, CLI, MCP and UI.
- **Out, for later:** automatic failover, other engines, major upgrades, a
  query editor, Docktrine's own [blob storage](blob-storage.md) as a target
  (any S3-compatible storage works meanwhile).
- **After the run, by hand:** the release, and moving live databases.

## Decisions

Change one only with the reason in the notes.

- **Databases before blob storage:** PostgreSQL needs a local disk and gets
  its copies by streaming to replicas. Object storage only holds snapshots.
- **Docktrine's own orchestration over Docker,** no Patroni or etcd: those
  pay off with automatic failover, which is out of scope. PostgreSQL does the
  replication and recovery itself.
- **One driver interface per engine,** with PostgreSQL the only one. Don't
  generalize further until there is a second engine.
- **Official PostgreSQL images** and one named volume per instance, labelled
  as managed so cleanup, backups and imports of apps leave them alone. If the
  snapshot tool needs an image of our own, step 1 says why.
- **Names and access reuse [private services](../manifest.md#private-services):**
  a stable `.internal` name that follows the primary, a second one for
  replicas, and the same grants and node firewall. Nothing is public.
- **One database server per app by default;** several apps can share one,
  each with its own database and user.
- **An existing tool for snapshots and WAL:** pgBackRest or WAL-G, picked in
  step 1 by trying both and checking that they are maintained.
- **Promotion fences the old primary first.** If that can't be confirmed it
  refuses, unless forced with a warning that says what can be lost.
- **The UI is designed once, up front.** Step 6 gives every feature its place;
  later steps fill it in instead of adding panels where they fit. The look
  stays as it is: this makes it consistent, it doesn't redesign it.
- **Upgrades change nothing:** an install without managed databases behaves
  as before.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; for the UI,
  `npm test` and `npm run build` in `web`, and Playwright on the changed
  screens in light, dark and phone width.
- UI: follow `docs/ui.md` and step 6's design. Use the shared parts and theme
  colours; a missing part is added to the shared ones, not made in the page.
  Look at the screenshots beside an existing page before opening the pull
  request, and put them in its description.
- Test against real PostgreSQL containers, with data written during the
  operation and compared after it. Test what must fail as well: no room, a
  killed helper, a lost node, a refused client.
- Anything that can lose data shows what it will do first, takes a snapshot
  when it can, and leaves the old data in place until the new is verified.
- Passwords never appear in logs, errors, command lines, audit events or API
  answers.
- Never touch the live gateway, its nodes or their apps, even to look. This
  shell's `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY` point at them, and so
  do the Docktrine MCP tools: run test CLIs with
  `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- S3 is tested against a local server only, never a real bucket.
- This repository is public: no real server, app or hostname. A weakness
  found on the way goes to the user, not into code comments, notes or pull
  requests.
- A new API endpoint comes with its permission check, audit event, tests and
  `./swagger-gen.sh`. Docs change in the step that changes the behaviour.

## Foundations

- [x] **1. Design.** Turn [managed-databases.md](managed-databases.md) into a design: the resource and its tables, the driver interface, permissions, how names and links map onto private services, snapshots, restore, replication and fencing. Settle its open questions. Try pgBackRest and WAL-G on local containers (snapshot, S3, restore to a time, replica) and record the result and the choice. No product code.
  - *Handoff.* [The design](managed-databases.md) replaces the sketch. **pgBackRest** (2.60.2 or later), as a static file on a read-only mount in the unmodified official image; [the trial](managed-databases.md#the-trial-pgbackrest-and-wal-g) has the numbers, the Dockerfile lines and the config that worked.
  - For step 2: all mounts, `archive_mode=on` with `archive_command='true'` (never empty) and the config outside the data directory from the first create; each needs a restart or a new container later. Images up to 17 and from 18 have their volume at different paths.
  - For step 5: endpoints and links get tables of their own, but share the address pool and gateway ports with `private_services`, so both sides must count the other's as taken.
  - For steps 9 and 10: never set `archive-push-queue-max`. It drops WAL for the healthy repository too, and nothing reports it. Pause the S3 target instead. `docktrine-dbtools` needs adding to the CI and release workflows, arm64 too. S3 must be HTTPS.
  - For step 11: a restore that meets a WAL gap stops there without an error and opens with old data. Compare the time it reached with the one asked for.
  - For steps 14 and 15: with replicas the restart policy is `no`, as `on-failure` starts a container again after a reboot. The new primary's repository needs `stanza-create --no-online` before promoting. `pg_control_checkpoint()` shows the old timeline for a while after it; use `pg_walfile_name`.
  - Open for the user: after a *forced* promotion, an app on the cut-off node itself can write to the old primary until the node is back and fenced, a few seconds after. [Fencing](managed-databases.md#fencing) says why this was preferred to a lease.
  - Not tried: amd64, two real nodes, databases over 1 GB, storage that hangs.
- [x] **2. The database resource.** Tables, the PostgreSQL driver and API endpoints to create, list, inspect, start, stop and destroy a database, with permissions and audit. Preflight checks memory, disk and the version. Destroying keeps the data unless told otherwise. Tested against local Docker, including a create that fails halfway and a restart of Docktrine during one. <!-- step: parallel -->
  - **Notes (step 2):**
    - `internal/managed` has the manager, operations (phases, resume, undo) and Docker wrapper; `internal/managed/postgres` the driver. The API is `/api/databases` (list, options, preflight, create, inspect, start, stop, destroy). Only the tables in use exist (databases, instances, operations); each later step adds its own, and its driver methods. The design doc is updated to match.
    - **Destroy keeps the volumes and the row** (state `destroyed`, name still taken). Start brings it back; destroying again with `delete_data=true` frees the name. `dry_run=true` says what goes and what stays, without asking to confirm. Step 4's CLI and MCP should show that first.
    - Things on a node are recognised by the label `docktrine.database.id` (the stanza), never by name alone. Keep that for anything new: undo and delete only touch what carries it.
    - All mounts are there from the first create, but `docktrine-dbtools` is an empty volume and `/snapshots` an empty directory. Deleting the data only does `rmdir` on the snapshots' directory: step 9 decides what happens to one with snapshots in it.
    - For step 5: no port is published yet, so a database needs a new container (same volumes) to get its node port; the start phases already make a missing one. The bridge is recorded on the instance. The network being off is only a preflight warning until then. `databases.connect` isn't in the catalog yet, as it would do nothing.
    - For steps 5 and 8: `Node.Exec` has no stdin or secrets yet. Don't put passwords in SQL text: PostgreSQL logs a failing statement whole. Send a SCRAM verifier. End piped SQL with `\q`, in case closing stdin doesn't get through over SSH (not tried).
    - For steps 6 and 7: the `db:<name>` scope works in the API and shows in the UI, but the grant form can't choose it. Left out because step 3 was changing Access at the same time.
    - For step 14: `DatabaseResource` uses the primary's node only; a grant on a replica's node should count too. The restart policy is always `unless-stopped`.
    - A shell in a database's container needs `containers.shell`, `databases.console` and still `apps.deploy_host` (as for every container with a role), so a deployer can't open one yet. Whoever builds `psql` access decides.
    - Tests: `DOCKTRINE_DATABASE_TEST=1 go test ./internal/managed`, about 5 minutes in one go (not in CI). Two runs at once with the same tests fight over the same names; `docs/development.md` says how to split them. Not tried: amd64, a node over SSH.
- [x] **3. Shared page parts.** The pages copy the same markup and have drifted apart (Access's tabs differ from Routes'). Make components in `web/src/lib/components/ui` for the page header, tabs, tables that become cards on phones, empty states and form sections, from the look most pages have now; settle the text sizes; write it down in `docs/ui.md`. Move Routes, Firewall, Network, Access and Registry onto them, with before and after screenshots showing only intended changes. <!-- step: parallel -->
  - **Notes (step 3):**
    - Shared parts in `web/src/lib/components/ui`: `PageHeader`, `Tabs`, `Section`, `Setting`, `FormSection`, `Table` + `Cell` (`table.ts` has the column options), `Empty`; `Button` takes an `href`. [docs/ui.md](../ui.md) says when to use which, with the text sizes. New classes `figure` and `smallcaps` in `app.css`.
    - `web/src/lib/ui.test.ts` fails on odd text sizes, a raw `<table>` or a hand-made page title in Routes, Firewall, Network, Access, Registry and their folders. New pages (step 7) go in its list.
    - Tables become cards by their own width (container query, under 44rem), not the window's, so also on tablets and in drawers. Don't use `md:` to hide cells. The widths are written in both `Table.svelte` and `Cell.svelte`: change both.
    - Traps: a class added to `app.css` also hits components with a scoped class of that name (`caption` in Sidebar, `eyebrow` in docs.css), so grep first. A `Drawer` inside `space-y-*` gets its margin and slides down: put it outside or in a div.
    - Only on the parts where they reuse a moved one: the environment page and My devices. Not moved, for step 17: the environment page's own tabs and `EnvLinks`, Apps, Nodes, Containers, Alert channels, Dashboard, Account, Launch, Import, Migrate.
    - Still copied, not made shared (not in this step's list): the search field with its icon, the pager (Routes, History), and the summary numbers on Access's People and Audit log, which could be `Readouts`. Step 6 could decide.
    - Mock API and Playwright scripts (before/after screenshots, 23 interaction checks) are in `~/.local/state/claude-steps/docktrine/steps/3/mock/`: `node shoot.mjs after` and `node use.mjs` after `npm run build`. Paths at the top of the scripts point at this step's worktree and /tmp.
    - The docs' screenshots in `docs/assets/screenshots` still show the old Access tabs and some old tables; left for the final docs step.
    - Tested against the mock only, not a live API: no API call changed.
- [x] **4. CLI and MCP.** `docktrine db create, list, status, logs, console, start, stop, destroy` and the matching MCP tools, over step 2's API. Later steps add their own commands to these.
  - **Notes (step 4):**
    - Step 2's API had no logs or console, so they are here: `GET /api/databases/:name/logs` (`databases.view`) and `/console` (a WebSocket with the container shell's protocol, so step 7's page can use the same terminal). Both use the primary; step 14 needs a way to choose an instance.
    - CLI: `cmd/cli/commands/databases.go`. A new operation uses `changeDatabase`, which sends it, follows its log and has `--detach`. The terminal side is `console.go`.
    - **The console needs only `databases.console`,** so a deployer can open it, though not a shell in the container (step 2's question). An API key asks for approval. It needs a terminal: there is no way to pipe SQL in, or run one statement.
    - **No MCP tool for the console,** as MCP leaves out shells. The others: `list_databases`, `get_database`, `get_database_logs`, `create_database`, `start_database`, `stop_database`, `destroy_database`. Creating and destroying have `dry_run`; destroying needs `confirm`.
    - `Set.CanAnywhere` said yes to `databases.*` for a grant on an app, which would have offered these tools to keys that can't use them. App and environment grants now never give a permission that applies to `database`. Mark new ones so in the catalog.
    - Traps: what is typed before `psql` is up hides the start marker, so a client has to wait for `ready` (or the first output). The CLI's WebSocket library reads 1024 bytes of a refusal, so keep the approval reason short; a test checks it.
    - `swag` isn't installed here: `go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g cmd/api/main.go`.
    - The Docker test "a config that can't start" (step 2) can fail when the machine is busy: `crashed` keeps the last 5 log lines, and the entrypoint's own can push the reason out. Three runs alone passed.
    - Not tried: the console on Windows (it only compiles) or on a node over SSH, and amd64.

## Using a database

- [x] **5. Names and linked apps.** The stable private name, and linking an app's environment: its own database and user, access opened in the node firewall, and the connection string set as a secret. Rotate the password, and unlink. From `docktrine.yaml`, API, CLI and MCP. Tested with an app on another node and one that must be refused. <!-- step: parallel -->
  - **Notes (step 5):**
    - **What changed:** operations `link`, `unlink` and `rotate` (`internal/managed/links.go`), links and endpoints (`internal/database/managed_links.go`), the engine's part (`internal/managed/postgres/links.go`), deploys (`internal/deploy/databases.go`). The design doc has the rules, updated in this PR.
    - **For step 7:** `GET /api/databases/:name` has `hostname`, `address` and `links` (states pending, approved, linking, linked, unlinking, unlinked). `DELETE …/links/:app/:env?dry_run=true` gives the unlink plan. The only UI so far is a label in an app's Secrets and the `database` source in Routes.
    - **For step 8:** `PUBLIC` has lost its rights on `postgres`, `template1` and every app database, so people's roles need explicit grants. `databases.connect` (own devices) isn't built. `<db>_a` and `<db>_b` are Docktrine's roles: don't let them be edited.
    - **For step 14:** `replicas_secret` and the `-ro` name aren't built; `docktrine.yaml` refuses the field. `managed_database_endpoints.kind` is ready for it.
    - **For restore, upgrade and promotion (11, 13, 15):** after anything that makes the container again or moves it, call the publish and route phases (`SetManagedRoutes`), or the name points at an old port.
    - **Decision:** taking `databases:` out of `docktrine.yaml` doesn't unlink, and a destroyed environment keeps its data (a preview's is dropped). An unlink by hand sticks: deploys only warn.
    - **Decision:** rotation cuts connections on the old password 2 minutes after the deploy. A failed deploy leaves both passwords working; rotating again finishes with the same one.
    - **Not handled:** a node with a database leaving the private network. The container is still published on the address that is gone; I read the code but didn't test it.
    - **Trap:** at boot Docker starts the container before `wg0` exists and doesn't retry; `StartIngress` now starts databases too (about 24 s in the test).
    - **Trap:** the test bed is `lb/bench/failover.sh up` with images built with `VERSION=v0.2.99`. A compose app without `restart:` stays down after a node restarts, which looks like a broken link.
- [x] **6. Database screens, designed as a whole.** Prototype every screen of this milestone with made-up data, outside the product code: list, create, and a detail page with a settled place for users, settings, snapshots, restore, upgrades, replicas, promotion and monitoring, with empty, loading, failing and phone versions. Built from step 3's parts. The agreed screenshots and layout go in the design; the user reviews this pull request before step 7. <!-- step: parallel -->
  - **Notes (step 6):**
    - The design's new "Screens" section has every feature's place, the rules, the pictures and which step builds what. The prototype, `web/prototypes/databases`, runs with `npx vite --config prototypes/databases/vite.config.ts` in `web`; `#/` lists its 48 screens. **Copy markup from it** instead of starting over. It isn't in the build; step 17 or 18 removes it, and the design's pictures with it if they no longer match.
    - Tabs: Overview, Data and users, Snapshots, Replicas, Monitoring, Settings, Logs, Console. Linked apps are on Overview; import is under Data and users; upgrade, stop and destroy under Settings; promotion under Replicas. A tab comes with the step that fills it.
    - For step 7: `parts/` (Facts, State, Checks, Progress, Choice, TypeName) moves to `web/src/lib/components/ui` and into `docs/ui.md`. `Tabs` has to scroll the open tab into view (the effect is in the prototype's `Detail.svelte`). Add the pages to `ui.test.ts`.
    - Search field and pager stay unshared: databases need neither (the snapshots have "Show older"). Step 17 can decide with Routes at hand.
    - Only described, not drawn: the S3 key shown once and asked for again (step 10), how to switch an app after an import (12), new passwords shown once (8), the database on an app's own page (5/7: beside "Uses" in `EnvLinks`), and choosing `db:<name>` in Access's grant form.
    - The API needs, for these screens: the bridge from a problem to its text and address (`problems` in `data.ts`), an operation's list of phases with the one it's at, and the ranges and gaps per target.
    - Traps: `Button` with an `href` ignores `disabled`: leave the `href` out. A row whose name's link covers it needs `relative z-10` on its buttons. Svelte drops the space at the start of `<span> of 60</span>`: use `{" "}`.
    - `docs/assets/designs/*/*.webp` is built into the server (1.2 MB) so the in-app guide shows the pictures; a test checks each one.
    - `check.mjs` covers all screens at 3 widths in 2 themes and 11 uses, in about 10 seconds. `playwright-core` isn't a dependency: set `PLAYWRIGHT` to its `index.mjs`.
    - `TestTunnelAndForwards` (`internal/wgnet/connect`) failed once in a full `go test ./...` run beside `go vet`, then passed 16 times alone. Not touched by this step.
- [x] **7. Databases in the UI.** As designed in step 6: the Databases page under Data in the navigation, a create form with preflight, and a detail page with status, linked apps, logs and console. Tested with Playwright.
  - **Notes (step 7):**
    - **What changed:** pages in `web/src/lib/components/databases`, and every wording and rule (state, problem to text and address, phases) in `web/src/lib/databases.ts`, with tests. The API answers states and phase keys, never sentences for the screen. A new operation or phase needs its words there.
    - **API:** `GET /api/databases?details=true` asks every node at once, for the list. A running operation has `phases`. `Health.Apps` is the connections by app's database.
    - **Not built, for later steps:** restarting from the page and "Drop it" for an unlinked app's data (8; the CLI has the second), everything about snapshots: header button, fact, check, column (9), a second copy (10, 14), disk left (16), choosing the instance in Logs (14).
    - **Decisions:** no database can be named `new` (it's the create page's address). In Access's grant form "Where" is a select, since five segments didn't fit. An app or environment grant doesn't show Databases in the navigation.
    - **Fixed on the way, for app logs too:** a followed log ends when the browser leaves. A quiet container's went on for 12 hours, each holding one of the 10 sessions sshd gives a node's shared connection. A warning from ssh is no longer taken for a failed answer (`internal/docker/ssh.go`).
    - **Fixed from step 5:** a link refused because its name is someone else's in PostgreSQL kept that name, and no other could be given. A link that fails for another reason still keeps it, since its database may be there.
    - **Trap:** the page is mounted in `<div id="app">`: a field with `id="app"` never gets its label. Closing a `Drawer` by changing the address must not call `onclose`, or it overwrites the new address.
    - **Trap:** Vite for `web` and for the prototype share `node_modules/.vite`; run one at a time, or start with `--force` after a 504. `check.mjs` needs a recent `playwright-core`: 1.59.1 can't fill its date field, 1.65.1 can.

## Settings and snapshots

- [x] **8. Users, extensions and settings.** Manage databases, users, extensions and connection limits; presets by memory size; settings checked before they're applied, saying which need a restart. A setting that stops PostgreSQL from starting is rolled back. API, CLI, MCP and UI. <!-- step: parallel -->
  - **Notes (step 8):**
    - **Built:** databases, users, extensions, connection limits, memory/CPUs, PostgreSQL settings and restart, in API, CLI (`docktrine db contents|database|extension|user|settings|restart`), MCP and UI (tab Data and users, Settings). Also `databases.connect`: devices and `docktrine connect <db>` reach a database.
    - **Not operations:** databases, users and extensions change in the request itself (`Manager.inside`), as a new password can only be in the answer. Refused while an operation runs. Settings, memory and CPUs are the operation `configure` (`try`, `apply`, `ready`); `restart` is one too.
    - **Users live in PostgreSQL**, in a comment on the role; there is no table, and `managed_database_credentials` still isn't made. A restore brings back the users of that time.
    - **Settings are read by `postgres -C`** in the running container, not checked by our own rules. What may be changed is by `pg_settings` category in `postgres/settings.go`: what snapshots and replicas depend on must stay closed there.
    - **`settings.conf` is a file of its own**, included last by `postgresql.conf`. Docktrine's own lines (archive_command and so on) go in `postgresql.conf`, never there.
    - **A failed `configure` is `undoing` too**, not only a create: don't take that status for "removing what was made".
    - **MCP never gives a password:** its user is made without one; a person asks for it in the UI or CLI.
    - **Linking an app to a hand-added database of its name takes it over.** Written in the design.
    - **Trap:** the Docker tests use fixed names (`test-link`, ...), so two sessions running them at once collide. Compile the test binary with another prefix. Under load they need a limit of 20 minutes or more, or they leave containers behind.
    - **For the merge with step 9:** both change `operations.go`, `driver.go`, `node.go` (`Helper`), `databases.ts` and `Detail.svelte` (tabs: Data and users comes before Snapshots).
- [x] **9. Snapshots.** Scheduled and on demand, with no downtime, kept on the node with retention and WAL archiving. An alert when one fails or is overdue, or when archiving falls behind and fills the disk. API, CLI, MCP and UI. Tested under constant writes. <!-- step: parallel -->
  - **Notes (step 9):**
    - **What changed:** pgBackRest 2.60.2 in a fourth image, `docktrine-dbtools` (`dbtools/`, released with the others, `DOCKTRINE_DBTOOLS_IMAGE` for tests). Driver side `internal/managed/postgres/snapshots.go`, runner `internal/managed/snapshots.go`, the minute's watch with schedule, pause and alerts `snapshot_watch.go`, tables `internal/database/managed_snapshots.go`. Alerts `database-snapshot` and `database-archive`. Every database has a node target by itself: daily at 03:00 UTC, 7 days.
    - **PostgreSQL must never be PID 1 once archiving is on.** pgBackRest's background process ended up as its child, and when archiving failed PostgreSQL took that for a crash and restarted over and over. Containers now have Docker's init. One made before this step is refused snapshots until it's destroyed (data kept) and started: also for replicas (14) and a restored instance (11).
    - **Archiving is switched by a file,** `pgbackrest-archive.sh` in the config volume, empty when paused; `archive_command` never changes and must contain the word pgbackrest. Rewriting that file while archiving is on can lose a piece of WAL: Docker replaces files with a moment in between.
    - **Snapshots aren't operations.** `job.stop` cancels one. A step that needs one inside an operation (11, 13) needs a call that waits: `takeSnapshot` does the work, but isn't callable from an operation yet.
    - **For settings (8):** a second socket is in `/run/docktrine`, set on the container's command line and not in the config, so that a trial server on the same volumes doesn't take it.
    - **For S3 (10):** only the node target is wired: `EnsureManagedTarget(…, TargetNode)` everywhere, one repo in `backrestFile`, and `Archiving`, `Inventory` and the pause are for the node. `RestoreRange.svelte` and the API's `targets` take more than one.
    - **For restore (11):** `from`, `to` and `gaps` per target are there. `to` is "a minute ago" when nothing waits, but PostgreSQL refuses a time after the last commit in the log, so a quiet database needs `--type=default` there. `restored()` in `snapshots_internal_test.go` is a working restore. "Restore" buttons and the "Add S3" row were left out of the Snapshots tab.
    - **Design changed** (in the doc): "nearly full" is a tenth free or 10 GB on large disks; a resumed target takes an incremental snapshot, not a full one; the list of changes has no snapshots.
    - **For the release (18):** the ghcr package `docktrine-dbtools` has to be made public by hand after the first release, or databases have no snapshots (an alert says so).
    - **Not tested:** a remote node, snapshots on amd64 beyond the smoke test in CI, a disk that is really full (the reserve was raised instead), a database over 1 GB.
    - **Testing:** two sessions running the Docker tests at once use the same database names and break each other's; run one of them with other names. A test killed by its time limit prints no failures, so it isn't a pass.
    - **With settings (8):** a database counts as `running` while `configure` restarts it, so anything new that works on a running one has to look for an unfinished operation, as `Manager.Snapshot` and the watch do.
- [x] **10. S3 targets.** Snapshots and WAL sent to S3-compatible storage, encrypted, with credentials kept as secrets, a connection test, and a clear prompt to save the encryption key. Tested against a local S3 server: wrong key, storage down and back, and a restore on a machine that never had the database.
  - **Notes (step 10):**
    - **What changed:** `internal/managed/s3.go` (set up, confirm the key, test, remove), `postgres/s3.go` (pgBackRest's side), and the watch, schedule, pause and alerts of step 9 now for each place. API under `/databases/:name/snapshots/s3`, `docktrine db s3 set|test|remove`, `S3Form.svelte`. MCP only tests it: setting it up would put keys in a conversation. `docktrine-dbtools` now carries the public CA certificates, which PostgreSQL's images lack.
    - **Three pgBackRest configs:** `pgbackrest.conf` (both places) is for archiving only, `pgbackrest-node.conf` and `pgbackrest-s3.conf` have one place each, as repository 1. Not every command takes `--repo`, and a snapshot on the node failed when S3 was away. Driver calls get their place through `Places`.
    - **Storage that hangs holds up the node's own copy too,** `archive-async` or not. So S3 has 10 s to answer while archiving, and is also paused once the node's copy is 15 minutes late. The design is updated.
    - **A snapshot on demand** is taken on the node, then in S3, each with its own row; the mock-up had one row for both.
    - **The bucket is never emptied,** also not when a database is destroyed with its data. A folder with this database's snapshots needs their key again.
    - **For restore (11):** `elsewhere()` in `s3_internal_test.go` restores from S3 alone. The manifest docs have the same by hand, tried with only the saved text and the bucket's keys. Start a restored server with `hot_standby=off` or at least the old `max_connections`, or it stops during recovery.
    - **For replicas (14):** `restore_command` can read S3's log with `pgbackrest-s3.conf`.
    - **Found on the way:** the watch could start a snapshot that had just finished, and record it as failed; a job now reads its row again first. Helpers no longer leave their image's unnamed volumes behind.
    - **Not tested:** a real S3 provider, a remote node, amd64, over 1 GB. The Docker tests' names are fixed; `S3 down` takes 7 minutes.
- [x] **11. Restore.** To a snapshot or a chosen time, into a new database or in place, where the old data stays until the restore is confirmed. Tested by dropping a table and getting it back to just before. API, CLI, MCP and UI.
  - **Notes (step 11):**
    - **What changed:** `internal/managed/restore.go` (plan, both ways, confirm, going back), `postgres/restore.go` (one helper script does it all), `database/managed_restore.go`. API `/databases/:name/restore`, with `/preflight`, `/confirm` and `/undo`; `docktrine db restore`; three MCP tools; `Restore.svelte`, and `Steps` is a shared part now. In place, confirming and going back take `databases.destroy` and ask.
    - **Changed in the design:** the snapshot is taken after the restore and just before the switch, since a new one can make the one restored from expire. The old data stays until someone confirms, not for 7 days. The design has the phases and why.
    - **Timelines:** a restore always follows its snapshot's own (`recovery_target_timeline=current`), so `gaps()` works per timeline: a new one is a gap until its first snapshot ends. `epoch` is the highest ever used, and `restore_command` says that those are taken. Without that PostgreSQL uses a number twice when a history file never got to S3.
    - **For promotion (15):** do what `SwitchManagedPrimary` does: raise `epoch`, set the targets' `paused_at` so that a snapshot is taken at once, and hold `lockWatch`, or a look that began before the switch writes the old state back.
    - **For import and upgrades (12, 13):** `startBeside`, `switchOver` and `tidy` put any second instance in the primary's place, with `retired` to go back to. A restored server starts unpublished: its node port has no firewall rule until its route is there.
    - **For replicas (14):** `Instances` can have roles `restoring` and `retired`; only `Primary()` runs. Replicas aren't built again after a restore yet.
    - **Traps:** `pg_ctl -w` returns when recovery begins if `hot_standby` is off. When S3 doesn't answer pgBackRest says that the snapshot isn't valid, so it's listed first. A quiet database ends with "recovery ended before configured recovery target was reached", which isn't an error by itself. pgBackRest refuses to restore a damaged page without `--no-checksum-page-error`.
    - **Known:** what a user may do is as it was at the moment, only passwords are those of now. The snapshot right after a restore says "daily".
    - **Not tested:** a remote node, amd64, over 1 GB. The restore tests take about an hour one by one, 4 at a time 25 minutes.

## Moving and upgrading

- [x] **12. Import.** Copy a PostgreSQL database running in an app or at an address into a managed one: checks versions, extensions and room, compares the result, and leaves the source untouched. Shows how to switch the app and how to go back. <!-- step: parallel -->
  - **Notes (step 12):**
    - Import: operation `import` (`look`, `copy`, `compare`) in `internal/managed/import.go`; the engine's side is `ImportDriver`, in `postgres/import.go`. `Node.Pipe` joins two helpers, also on two nodes.
    - One exported snapshot of the source serves the dump and the row counts, so the comparison is exact while the source is written to. "Written meanwhile" is only a warning.
    - Restored by a temporary role `docktrine_import`, never the superuser: functions of the source run during a restore. The superuser only makes the extensions, before. For it `pg_hba.conf` has a new line, `local all all scram-sha-256`: servers made before this step get it when their container is made again.
    - `managed_database_operations.secret` (new column) holds the encrypted connection string until the operation finishes.
    - An imported database is marked with a comment on it (`Docktrine import: <operation>`), from which `Contents` fills `imported` with the steps to switch over and back. A dump of it elsewhere carries that comment.
    - Importing from an app needs `containers.shell` on it, and is confirmed or approved. MCP does apps only: an address has a password.
    - `Steps` in the UI takes a `command` with a copy button now.
    - No estimate of the time, unlike the mock-up: nobody measured the disks or the network.
    - Trap: files copied into a helper that runs as `postgres` need `CopyUIDGID` off, or root owns them. `Helper.Files` does that.
    - Trap: the import Docker tests take 5 to 12 minutes each on a busy machine, "import cut short" the longest. One killed by a timeout leaves `test-import-*` containers, and the next run refuses to start.
    - Not tested: two real nodes (the test has one Docker as both), amd64, databases over 1 GB, switching an app over by a real deploy.
    - Trap: CI job `install-cli (windows-latest)` hung once for 20 minutes at Ctrl-C in `docktrine logs -f` (`scripts/test-cli-mintty.exp`). Not from this step: the same commit passed on a rerun. The test sends Ctrl-C right after the first line, without the `sleep 1` it has elsewhere, which may be why.
    - Trap: `TestDeploysWithHostAccessAsk` (cmd/api) can fail with "TempDir RemoveAll cleanup: directory not empty": its deploys still write when it ends. Not from this step; a rerun passes.
- [x] **13. Minor upgrades.** Notice a newer minor version, take a snapshot, upgrade, check health, and return to the previous image if it fails. Refuses major versions and says why. API, CLI, MCP and UI. <!-- step: parallel -->
  - **Notes (step 13):**
    # Step 13: minor upgrades

    - **Changed:** an `upgrade` operation (`internal/managed/upgrade.go`, phases `image`, `try`, `snapshot`, `switch`, `ready`, `check`), `POST /api/databases/:name/upgrade` and `/preflight`, `db upgrade`, MCP `upgrade_database`, a drawer in the Settings tab. Design doc: new "Minor upgrades" section; prototype and two of its pictures follow the steps as built.
    - **Where versions come from:** the pins in the driver and Docker Hub's tags, every `DOCKTRINE_UPDATE_INTERVAL`, stored with their digests in `docktrine_meta` (`managed_database_releases`). New databases still get the pin, the version that was tested. Only the newest minor is offered; naming a version is a guard.
    - **Decisions:** the snapshot is mandatory, so a stopped database or paused snapshots can't be upgraded. Another Debian release is shown but refused (text can sort differently, which breaks indexes). The state stays `running` during it, as for `configure`.
    - **For replicas (14):** the image is changed for the whole database (`setImage`), not per instance. Upgrading replicas first is in the design but not built; the progress steps in the prototype no longer show it.
    - **For import (12):** refusing a major version says "Create a new database with N and copy the data there". Once import is merged, point that text and the drawer's at it.
    - **Reusable:** `undoInPlace` (was `undoConfigure`) puts something back on the same data and is retried each minute; `imageFor` gives a restored copy the newer of the source's image and the pin; `excerpt` tidies container logs for messages.
    - **Trying it by hand:** build the API with `go build -overlay` and an older pin in `postgres.go`; then 18.7 is really noticed from Docker Hub. For a version that fails, write an image of your own into `managed_database_releases` with a `checked_at` in the future.
    - **Trap:** `docker image inspect` took 4 to 12 s on this laptop with other tests running, so the checks take about 20 s and a full `TestDocker` runs past 9 minutes. Run one test per process with `-test.timeout 40m`, two at a time.
    - **Not tested:** a remote node, amd64, a database of more than a few MB, a linked app through the private network's gateway on another node.

## Replicas

- [x] **14. Read replicas.** Add and remove replicas on other nodes over the private network, with lag and state shown, a read-only name, and an alert when one falls behind or stops. A lost replica must not fill the primary's disk. Tested with two local nodes.
  - **Notes (step 14):**
    - **What changed:** `internal/managed/replicas.go` (add, rebuild, remove; operations `replica-*`), `replica_watch.go` (every 30 s), the engine's side `ReplicaDriver` in `postgres/replicas.go`, `database/managed_replicas.go`. API `/databases/:name/replicas`, `docktrine db replica`, three MCP tools, `Replicas.svelte`, alert `database-replica`, `replicas_secret` for links. A replica needs `databases.manage` on its node too.
    - **The watch does all the reconciling:** container, config, image, slot, the `-ro` route. An operation only does the first copy. So after a promotion (15) most of it follows by itself once `Primary()` is another instance; `lookAtReplicas()` has it look at once.
    - **Each replica has its own role and slot** (`docktrine_replica_<n>`, `docktrine_<n>`). Its password is only in its config volume and new with each copy. Roles and slots of numbers that aren't replicas are dropped by the watch, also on a new primary, where the slots have to be made (`AllowReplica`).
    - **Trap: a frozen node stopped the primary's checkpoints,** and with them the slot's limit, so the log grew past it. The replicas' own `primary_conninfo` asks for `tcp_user_timeout`; keep that in anything that connects for replication.
    - **Trap: `max_connections` and four more can't be lower on a replica** than what it has replayed (`Least`), or it stops. `Reload` no longer takes "needs a restart" for a bad config.
    - **For promotion (15):** the restart policy is still `unless-stopped`: `no` comes with fencing. The last lag is kept while the primary is away (`lag_at`, `streamed_at`, state `no-primary`). A restore marks replicas `outdated` and they're copied again: a promotion must not, they can follow. The prototype's Replicas tab has the promotion's drawers, left out here.
    - **For monitoring (16):** only the last lag is stored, no history.
    - **Upgrades take replicas first** now (phase `replicas`).
    - **Testing:** `TestDocker/^replicas$/^follows$` and so on, with a `docker:dind` as the other node, 1 to 4 minutes each; other names can run at once with another `DOCKTRINE_TEST_NODE_VOLUME`. On `lb/bench/failover.sh` run `sshd` by hand in a node after `docker start`. With under a tenth of the disk (or 10 GB) free, snapshots pause and a replica that is away is given up early, which looks like a bug.
    - **Not tested:** amd64, over 1 GB, a slow link between nodes.
- [x] **15. Promotion.** Promote a replica by hand: planned, with nothing lost, or after losing the primary. Fences the old primary, moves the name, keeps snapshots and WAL going, and rebuilds the old primary as a replica. Tested with the primary's node cut off and then coming back: it must never take writes again. <!-- step: parallel -->
  - **Notes (step 15):**
    - **What changed:** `internal/managed/{promotion,fence}.go`, driver part in `postgres/promotion.go`, state in `internal/database/managed_promotions.go`. Role `fenced` with `fence` = pending (may still run), stopped, kept (only data, 7 days). API/CLI/MCP/UI promote; alert `database-fence`.
    - **Restart policy:** a primary with replicas or a fenced one has Docker policy `no`; the 30 s replica watch (`supervise`) starts it after a crash or reboot. While Docktrine is down it stays down. Anything that makes a primary's container must go through `restartPolicy`.
    - **Force** is only possible when the primary can't be asked (409 otherwise), needs `databases.destroy`, and always ends as `pending`. The fence loop (every 5 s, apart from the watch) stops the old one and adds a new replica. Measured: an app on the old node wrote for 3.4 s after the node was back.
    - **Undo asks the replica** (`tookOver`), never the saved phase. If it can't be asked, the old primary goes on and the replica is copied again.
    - **Caddy keeps open connections** when a route's backend changes, so the gateway has a chain `DOCKTRINE-WG-SVC-FENCE` that rejects the old port. It's there only while something is `pending`.
    - **pgBackRest traps:** `stanza-create --no-online` before promoting; a `CHECKPOINT` after it, or the first snapshot fails ("WAL timeline 2 does not match pg_control timeline 1"). Snapshots on the old node are dropped from the list, S3 goes on. Used timelines are skipped with fake `.history` files.
    - **Design changed:** no `pg_rewind` offer; delete the old data early (`replica remove` on it) and add a replica instead.
    - **For 16 (monitoring):** samples must follow `Primary()`, since the instance number changes on a promotion; fenced instances have no container. **For 17:** the Logs tab has nothing for a fenced one. **For 18:** rehearse a forced promotion on `lb/bench/failover.sh`; here the network was simulated between three dind nodes, and the gateway chain tried on its own with real WireGuard.
    - **Tests:** `TestDocker/^promotion$`; `DOCKTRINE_TEST_LAB=11` keeps the nodes and lets several run at once (docs/development.md). Under 10 GB free on the laptop, `snapshots` and `restore` tests fail or hang, as snapshots pause: free disk first.
- [x] **16. Monitoring.** Size, connections, slow queries, lag and days until the disk is full, on the database's page and the dashboard, with alerts through the existing channels. <!-- step: parallel -->
  - **Notes (step 16):**
    - **What changed:** a watch of its own (`internal/managed/monitor.go`, PostgreSQL's side in `postgres/monitor.go`) measures each running primary every minute and keeps it every 5 minutes for 30 days: `metric_samples` with the subject `database:<id>`, queries by the hour in `managed_database_queries` and `_query_hours`. `Monitoring.svelte`, `AlertsForm.svelte`, the dashboard's `DatabasesCard.svelte`, `docktrine db monitor|alerts`, two MCP tools. The design has a new Monitoring section.
    - **Alerts:** `database-down`, `database-disk`, `database-connections`; `database-replica` uses the database's own limit (`managed_database_alerts`). An open one stays open while an operation runs or the database doesn't answer.
    - **Disk full in N days** goes by everything on the disk, not only the database, and needs a day of samples. Free space is without root's reserve, so the total is smaller than the dashboard's for the node.
    - **Queries** are differences between two counts of `pg_stat_statements`; the first look after a restart of Docktrine or a promotion only sets the baseline, so up to 5 minutes are missing. The superuser's aren't counted. The query with the empty ID is all of them together.
    - **Kept connections and lag are the most since the last sample,** not the value of the moment. The live number is in the database's status.
    - **Trap, promotion:** what is known of a disk is of one server. `monitored.server` resets the growth when the primary moves; anything new kept per database needs the same.
    - **Trap, tests:** Docker tests need `DOCKTRINE_DBTOOLS_IMAGE` with a local image (`docker build -t docktrine-dbtools:x dbtools`); parallel sessions may delete theirs. Playwright's `fullPage` captures the dashboard cut off at the right: use a tall viewport.
    - **Unexplained:** `cmd/api` failed once in a full `go test ./...` under load, test name not seen; six runs since passed.
    - **For 18 (rehearsal):** not tested: amd64, an alert reaching a real channel, growth over real days, `replicas/*` again after step 15 was merged in.

## Finish

- [x] **17. The UI as one piece.** Go through all the database screens in one sitting, beside Routes and an app's page, in light, dark and phone width, with real, empty, failing and very long data. Fix spacing, wording, order and anything built outside the shared parts, and compare with step 6's design. No new features.
  - **Notes (step 17):**
    - **Shared parts:** new `Summary`, `Range`, `Drawer`'s `actions`, `Facts bare`, `Preflight`'s `idle`, `.footnote` and `$lib/copy.ts`, also used by Firewall and Routes. `ui.test.ts` refuses the old markup. `docs/ui.md` has them, and what to do with long names.
    - **Back to the design:** red problems first, "With a second copy" in the list, S3's state and "full in N days" in the overview's plate, the replicas' nodes under the name. Over three problems, the yellow rest is folded.
    - **Titles wrap** instead of being cut off, on every page with `PageHeader` or `Drawer`.
    - **Bug fixed:** a restored copy of a database with a 40-letter name was offered that same name.
    - **The prototype is gone** (`web/prototypes`); its pictures stay in the design and differ in details. For the guide (18), take new ones.
    - **How it was tested:** a mock of the API inside Playwright (`page.route`), with a database per situation, isn't in the repository. What only a real server showed: a new database whose snapshots are paused.
    - **Left as they are:** the API says "7.8 GB" where the UI says "7.8 GiB", for the same number (messages about room). The list's lamp for an old primary that isn't stopped is yellow, in the design red: red there also turns off the header's buttons.
    - **For 18:** the console wasn't opened here, only its page; `Launch`, `Nodes` and an app's page still have markup of their own.
- [x] **18. Rehearsal and docs.** The whole flow on throwaway nodes: create, link, import, snapshot to S3, upgrade, replicate, lose the primary, promote, restore. Fix small problems and list the rest. A `docs/databases.md` guide, README, roadmap and its graphic, the skill, and an upgrade test from the last release.
  - **Notes (step 18):**
    - **Rehearsed** on a gateway and three `docker:dind` nodes over real WireGuard, all from the CLI, with two apps that wrote ten rows a second: v0.4.11 upgraded, then every step above. No acknowledged row was lost, also by a forced promotion. The console was used in a browser.
    - **Merge main first:** the milestone is from v0.4.9. Seven Svelte files and `docs/releasing.md` conflict; Go doesn't. The upgrade was tested with a throwaway merge (the milestone's side, main's for `RouteDiagram` and `RouteView`). The nodes' WireGuard agents stay on v0.4.11, and databases worked with those.
    - **Fixed, a hang of 2 minutes:** caddy-l4 has no limit on dialing. Who connected while a restore in place switched over waited 2:13 for the old port. It's refused at the gateway now (phase `refuse`; a `retired` instance keeps its port): 22 ms at most.
    - **Fixed, smaller:** an import from a newer minor version says to upgrade first (16.16 and 18.7 put `pg_attver` on every column, an older `pg_dump` copies it); why a node doesn't answer in a few words; tables broken by Docker's errors; the version in a restore's check.
    - **Docs:** the guide is `docs/databases.md`, with what was in `manifest.md`. The skill is in `~/.claude/skills/docktrine`, not in the repository.
    - **Left, small:** the import's checks don't warn of an older minor version beforehand; `db unlink` ends in an error while the node is lost, though the app is free (run it again later); checks on a lost node take 20 s; after a forced promotion open connections get their error only at their next retry (15 s here, 2 minutes at most).
    - **Not tested:** amd64, an alert to a real channel, a disk that fills over real days, the installer pulling `docktrine-dbtools` (make the package public after the first release: releasing.md).
    - **Traps:** a bed needs `docktrine-dbtools` loaded on each node, and disks with over 10 GB free (a sparse ext4 file per node does). Names in a node's `/etc/hosts` don't reach containers. `TestDocker` ignores `DOCKER_HOST` (docs/development.md).
