# Dashboard

The dashboard is the first page admins see. It says in one sentence what's
wrong, then lists everything that needs a look, worst first:

- deploys that failed, and which deployment still serves;
- servers that can't be reached;
- disks over 90% full, or that fill within two weeks at their current rate;
- memory over 95% used;
- environments with no good backup for a week;
- five or more failed sign-ins from one address in a day.

Below that it shows:

| Panel | What's in it |
| --- | --- |
| Servers | Each server's CPU, memory and disk now and over the last 24 hours, and how many containers run |
| Disk, last 30 days | Every server's disk use, and a dashed line to the day a filling disk runs out |
| Deploys | Deploys per day for two weeks, failures marked, and the latest six |
| Updates out | Environments with a newer image or commit to update to |
| Backups | Each environment's last good backup and its size, stalest first, and the space all backups take over 30 days |
| Access | The audit log's last 24 hours: actions, denials and failed sign-ins, hour by hour |
| Registry | The [built-in registry](server.md#built-in-registry)'s size over 30 days, split into images in use and unreferenced data, and the latest pushes |

## How it's measured

Every five minutes Docktrine starts a short-lived `busybox` helper
container on each server. It reads the host's CPU counters a second apart,
its load and memory from `/proc`, and how full the disk under Docker's data
directory is. The helper has no network and mounts that directory read-only.
The registry's size and the total size of the backups are sampled at the
same time.

Samples are kept for 30 days in Docktrine's database. When you remove a
server, its samples go with it. A disk's projection is a straight line
fitted to its last seven days. It needs at least a day of samples, so a
fresh install shows no projection until then.

## Access

Seeing the dashboard needs the `dashboard.view` permission. Like the other
[administrative permissions](access.md), it only counts in a grant that
applies everywhere, because the page shows every server, environment and
sign-in. The admin role has it. Everyone else lands on Apps.

## API

`GET /api/dashboard` returns everything the page shows except updates and
the registry summary, which come from `GET /api/apps` and
`GET /api/registry`. All series are oldest first. Server series are in
percent; registry and backup series are in bytes.
