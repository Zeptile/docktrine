# Development

Prerequisites: Go 1.27+, Node.js 24+, and Docker.

```sh
go run ./cmd/api                        # API and built UI on :3000
cd web && npm install && npm run dev    # UI with hot reload on :5173
go run ./cmd/cli status                 # the CLI, against the server you logged in to
go test ./...
```

- The dev UI proxies `/api` to `http://localhost:3000`. Set
  `DOCKTRINE_API_PROXY` to proxy to another API.
- On first start the API creates an API key and writes it to
  `data/initial-api-key`.
- To use the CLI against it: `go run ./cmd/cli login http://localhost:3000
  --key-stdin < data/initial-api-key`. The CLI's tests use a temporary home
  directory, so they never touch a login.
- API documentation is served at `/api/swagger`. After changing handler
  annotations, regenerate it with `./swagger-gen.sh`.
- `./build.sh` builds the UI, API and CLI for this machine. `./build.sh cli`
  cross-compiles the CLI into `dist/`, which the API run from the repository
  serves at `/cli.sh`, `/cli.ps1` and `/cli/` (the image ships them in `/app/cli`; set
  `DOCKTRINE_CLI_DIR` to serve another directory). `./build.sh image` builds
  the server image.
- `scripts/test-install-cli.sh <url> <key>` tests the CLI installer in Linux
  containers against a throwaway server. CI also runs
  `scripts/test-install-cli-windows.sh`, which changes the user's `PATH` and
  login, so don't run that one on your own machine.

## Project layout

| Path | Contents |
| --- | --- |
| `cmd/api` | HTTP API (Fiber) and the UI's static files |
| `cmd/cli` | The `docktrine` CLI (Cobra) |
| `internal/alerts` | Sends alerts to channels: grouping, retries, formats |
| `internal/manifest` | `docktrine.yaml` parsing and resolution |
| `internal/deploy` | Deploy engine: single-image swaps, compose, ingress, previews |
| `internal/managed` | Managed databases: operations that survive a restart, and the PostgreSQL driver |
| `internal/catalog` | Known apps for the launch form |
| `internal/console` | Shells in containers and on nodes, over WebSockets |
| `internal/npm` | Nginx Proxy Manager API client |
| `internal/secrets` | Secret encryption |
| `internal/database` | SQLite storage |
| `internal/storage` | Where backups, streams and images are kept: one interface, its backends, encryption around any of them, and the test suite they share |
| `web` | Svelte UI; its pages are built from [shared parts](ui.md) |
| `deploy` | Running Docktrine on the gateway |

## Managed databases

Every container Docktrine starts states what it may do, through
`internal/limits`: a test fails for a `ContainerCreate` whose `HostConfig`
doesn't come from there, and for a `docker run` of the installers without
limits. `DOCKTRINE_HELPERS_TEST=1 go test ./internal/deploy -run
TestHelperLimits` runs the helpers on the local Docker: add what a new one does.

`go test ./internal/managed` leaves Docker alone. With
`DOCKTRINE_DATABASE_TEST=1` it also runs real PostgreSQL on the local Docker:
every version, snapshots under constant writes that are restored and
compared, a snapshot that is killed or has no room, a dropped table brought
back into a new database and in place, also with a restore that fails or is
killed at each phase, a hole in the log, a damaged page and linked apps, S3 that refuses, stops,
hangs and comes back, a restore from S3 alone, a create that fails or is
killed at each phase, a minor upgrade of every version that is written to
meanwhile, one that fails or is killed at each phase, and new versions that
don't start, crash on the data, hang or are another one than they say (images
the test makes, as `postgres:18.9x-trixie`), a destroy that is killed, linking, rotating and unlinking apps, also killed at each
phase, and imports into every version, from an app, an address and another
node, while the source is written to, compared, and with a helper or a source
that is killed, no room and a source that wants to be superuser. Snapshots need the tools: build them with `docker build -t
docktrine-dbtools:dev dbtools` and set
`DOCKTRINE_DBTOOLS_IMAGE=docktrine-dbtools:dev`. The S3 is a
local [Versity Gateway](https://github.com/versity/versitygw) that the tests
start; never use a real bucket. `S3 down` takes about 7 minutes. It removes what it makes.
Replicas (`TestDocker/^replicas$`) need a second node: a privileged
`docker:dind` container that the tests start, freeze and kill. Name a volume
in `DOCKTRINE_TEST_NODE_VOLUME` and it keeps its images between runs.
Promotion (`TestDocker/^promotion$`) makes three such nodes, which are cut
off, killed and rebooted while an app writes. With `DOCKTRINE_TEST_LAB=11`
they stay for the next run (remove `docktrine-test-promotion-1-*` yourself);
numbers with the same tens share nodes, others can run at the same time. For the
real private network, `lb/bench/failover.sh up` has a gateway and three
nodes. They use this machine's own Docker, whatever `DOCKER_HOST` says. When its
disk is slow or nearly full, build them with `go test -c` (static) and run them
inside a `docker:dind` container, with its `/var/lib/docker` in memory: that made
the restores five times as fast. The names are fixed, so don't run
it twice at once, unless each run has other tests (`-run
'TestDocker/^create_killed'`), which is also how to make it faster.

For power cuts, full disks, slow links and a check of what was lost, there is
the [storage test bed](../scripts/storage-bed/README.md): three to five nodes,
as containers or virtual machines.

Every backend of `internal/storage` runs the suite in `storagetest`, and its own
tests only add what is special about it. `DOCKTRINE_STORAGE_TEST_DIR=/some/disk`
runs the local disk's on another file system than the one of `/tmp`. To run out
of room, give it a small one:

```sh
CGO_ENABLED=0 go test -c -o /tmp/storage.test ./internal/storage
docker run --rm --tmpfs /small:size=8m -e DOCKTRINE_STORAGE_FULL_TEST=/small \
  -v /tmp/storage.test:/t:ro alpine /t -test.run TestDiskFull -test.v
```

`go test` runs the suite for outside S3 against a small server in memory,
`storagetest.NewS3`, which can also fail, stall and say yes to what it doesn't
do. Real servers answer differently in many small ways, so after a change to
the S3 code run it against three of them, on the local Docker and never at a
provider. It takes about a minute and removes what it starts:

```sh
scripts/storage-bed/s3.sh                  # Versity Gateway, Garage, SeaweedFS
scripts/storage-bed/s3.sh -run Sweep -v    # only some of the tests
scripts/storage-bed/backups.sh             # backups of real volumes, to destinations that fail and lie
```

The pages are in `web/src/lib/components/databases`, and what they say of a
database's state in `web/src/lib/databases.ts`. How they are
laid out, and why, is in [the design](roadmap/managed-databases.md#screens).

The security pages are in `web/src/lib/components/security`, and what they say
in `web/src/lib/security.ts`.
[`web/prototypes/container-security`](../web/prototypes/container-security/README.md)
runs the web UI on a made-up install with a node and an app in every
situation and firewall suggestions of every kind, and checks each screen in a
browser. [`web/prototypes/storage`](../web/prototypes/storage/README.md) is a
clickable proposal for the storage pages, which aren't built yet.

## Vulnerability scans

The **Security** workflow (`.github/workflows/security.yml`) runs every
night, on demand, and on pull requests that change dependencies:

| Job | Checks | Fails on |
| --- | --- | --- |
| `go` | `govulncheck` over the Go code | Anything the code reaches |
| `npm` | `npm audit` of the UI's lockfile | High or critical |
| `images` | Trivy, on the four images as built from the branch | High or critical with a fix |
| `released` | Trivy, on the latest released images | The same |

A failed night opens an issue, and a clean one closes it. If only
`released` fails, the fixes are already in: release a new version. Actions
are pinned to commits, so update the hash and its comment together.
