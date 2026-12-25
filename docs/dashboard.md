# Dashboard

The first page admins see: one sentence on what's wrong, then everything
that needs a look, worst first:

- deploys that failed, and which deployment still serves;
- nodes that can't be reached;
- disks over 90% full, or that fill within two weeks at their current rate;
- routes whose backends fail, unless an open alert already says a replica is
  down, or the app is being deployed. A route whose main backends are all down
  while its [backups](routes.md#backup-backends) work is listed once, as
  "running on its backups";
- routes where at least 5 requests, and at least 5% of them, got a 5xx answer
  in the last 5 minutes. Fewer isn't listed: one error on a quiet route is no
  reason to look. From 50% on it counts as failed;
- memory over 95% used;
- environments with no good backup for a week;
- five or more failed sign-ins from one address in a day;
- backup backends that are down while the main ones work. Not urgent, so they
  come last.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dashboard-dark.png">
  <img src="assets/screenshots/dashboard-light.png" alt="The dashboard: what needs attention, traffic through the load balancer, node usage and backups">
</picture>

When nothing is listed but an [alert](alerts.md) is open, the sentence says
so instead of "Everything is running."

**Change log**, at the top, says what changed in each release. When an update
to Docktrine is available, admins also see that release's notes there, before
installing it.

Below that it shows:

| Panel | What's in it |
| --- | --- |
| Traffic | HTTP requests over the last 24 hours, hour by hour with 5xx answers marked, the error rate, p95 and p50 to the first byte, and the five busiest routes. A dashed hour wasn't measured. TCP and UDP routes have no requests, so they aren't in it |
| Load balancer | Whether it's live, paused, reverted or in safe mode, whether it runs what the routes say, healthy backends out of those something checks, replicated routes short of replicas, and the next certificate to expire. Each line opens its place on the Routes page |
| Databases | A line for each [managed database](databases.md) that needs a look, up to four, with what's wrong, and one for the rest. Hidden while there is none you can see |
| Nodes | Each node's CPU, memory and disk now and over the last 24 hours, and how many containers run |
| Disk, last 30 days | Every node's disk use, and a dashed line to the day a filling disk runs out |
| Deploys | Deploys per day for two weeks, failures marked, and the latest six |
| Updates out | Environments with a newer image or commit to update to |
| Backups | Each environment's last good backup and its size, stalest first, and the space all backups take over 30 days |
| Access | The audit log's last 24 hours: actions, denials and failed sign-ins, hour by hour |
| Registry | The [built-in registry](server.md#built-in-registry)'s size over 30 days, split into images in use and unreferenced data, and the latest pushes |

Traffic and Load balancer are hidden while the
[load balancer](routes.md) is off, and Registry while the registry is.

Drag a card to move it, or either edge to resize it; a focused card moves with
the arrow keys. The layout is kept in your browser. Cards added by an update go
below a layout you made, and "Reset the layout" goes back to the default.

## How it's measured

Every five minutes a short-lived helper container on each node (no network,
read-only) reads CPU, load, memory and the disk under Docker's data
directory. Registry and backup sizes are sampled at the same time. Samples
are kept 30 days. A disk's projection is a straight line through its last
seven days, shown after a day of samples.

Traffic and backend health come from the load balancer itself, as in
[Health and traffic](routes.md#health-and-traffic). Certificates are checked
every 10 minutes. A backend that two routes share counts once for each.
Replicas on intermittent nodes come on top of the wanted count, so one that's
asleep is neither failing nor missing.

## Access

The dashboard needs `dashboard.view` everywhere, since it shows every node
and sign-in. Admins have it; everyone else lands on Apps.

## API

`GET /api/dashboard` returns the page's data (updates and registry come from
`GET /api/apps` and `GET /api/registry`). `load_balancer` is left out while
it's off; in it, `null` means not measured or not known, never 0. Series are oldest first, nodes in
percent, registry and backups in bytes.
