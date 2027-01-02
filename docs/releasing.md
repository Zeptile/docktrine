# Releasing

Docktrine uses [semantic versioning](https://semver.org). The first release is
`v0.1.0`. Before `1.0`, a minor bump (`v0.4.0` to `v0.5.0`) may break
compatibility; patch releases (`v0.4.0` to `v0.4.1`) are fixes only.

The server and the CLI are built from the same tag, so they report the same
version (`docktrine --version`).

## Cutting a release

1. Make sure `main` is green (the CI workflow runs `go vet`, `go test`, the web
   build and a Docker build on every push to `main`; a pull request with only
   docs or release notes skips the slow jobs).
2. Pick the version and add its [release notes](#release-notes) to
   `CHANGELOG.md`, on `main`.
   Also look through the advisories named in
   `internal/nodechecks/versions.yaml`, add what's new, and set its date: the
   [checks of nodes](containers.md#checking-a-nodes-security) go by it, and
   stop calling a version fine once it's 180 days old.
3. Tag that commit and push the tag:

   ```bash
   git checkout main && git pull
   git tag -a v0.2.0 -m "Docktrine v0.2.0"
   git push origin v0.2.0
   ```

4. The **Release** workflow (`.github/workflows/release.yml`) runs on the tag.
   Follow it in the Actions tab. It stops before publishing anything if
   `CHANGELOG.md` has no entry for the version. It produces:
   - The image `ghcr.io/zeptile/docktrine` for `linux/amd64` (arm64 is
     optional, see below), tagged `v0.2.0` (the exact tag, which the installer pins), `0.2.0`,
     `0.2` and `latest`.
   - The load balancer image `ghcr.io/zeptile/docktrine-lb` (built from
     `lb/`, see [lb/README.md](../lb/README.md)), for `linux/amd64` with
     the same tags, so each Docktrine version pins its load balancer.
   - The WireGuard agent image `ghcr.io/zeptile/docktrine-wg` (built from
     the repository's root with `wg/Dockerfile`, see
     [wg/README.md](../wg/README.md)), the same way.
   - The tools for databases' snapshots `ghcr.io/zeptile/docktrine-dbtools`
     (built from `dbtools/`, see [dbtools/README.md](../dbtools/README.md)),
     the same way.
   - A GitHub Release with the release notes, GitHub's list of pull requests
     and these assets: CLI binaries for
     macOS and Linux (`docktrine-<os>-<arch>`), `checksums.txt` (sha256), and
     `install.sh`, the gateway installer with the version filled in
     (`DOCKTRINE_VERSION="v0.2.0"` replaces the empty placeholder in
     `scripts/install-server.sh`). The job fails if the placeholder isn't
     found exactly once.
   - A [Discord message](#discord) with the release notes, once the rest is
     published.

Binaries built locally with `./build.sh cli` also write `dist/checksums.txt`.

## Release notes

[`CHANGELOG.md`](../CHANGELOG.md) has an entry per release, newest first. The
GitHub Release and the Discord message copy it, and it's built into the
server for **Change log** on the dashboard. When an update is available, the
dashboard also shows that release's notes, read from GitHub at its tag.

```markdown
## v0.4.8: Security (2026-12-23)

### New

- **Alerts:** send them to email, Discord, Slack, ntfy or signed webhooks.

### Fixed

- The dashboard's failed sign-in count always showed 0.
```

- The sections are **New**, **Changed**, **Fixed** and **Upgrade notes**, in
  that order. Leave out the empty ones. The title after the version is
  optional.
- Write for the people who run Docktrine: what they can do now, or what no
  longer goes wrong. Not pull requests, refactors or internal names. Changes
  that nobody would notice are left out.
- One or two short sentences per item. Start a new feature with its name in
  bold.
- **Upgrade notes** says what to do or know when upgrading: what stays off
  until it's set up, and what behaves differently.
- Text can have `**bold**`, `` `code` `` and `[links](https://…)`, nothing
  else.

The entry is written when the release is cut, from the pull requests merged
since the last tag, so feature branches don't conflict over it. `go test
./internal/changelog` checks the format, and `go run ./cmd/changelog notes
v0.4.8` prints what the GitHub Release will say.

### Discord

Releases are posted to the channel of the `DISCORD_RELEASE_WEBHOOK`
repository secret. Without it, nothing is posted. Prereleases never are. To
set it up, create a webhook in the channel's **Integrations** settings on
Discord, copy its URL and run this, which asks for it:

```bash
gh secret set DISCORD_RELEASE_WEBHOOK
```

Anyone with that URL can post to the channel, so keep it out of the
repository. To try it, post a release's notes by hand:

```bash
go run ./cmd/changelog discord v0.4.8 |
  curl --fail-with-body -H 'Content-Type: application/json' --data-binary @- "$WEBHOOK_URL"
```

Notes over Discord's 4096 characters are cut after a whole item, with a link
to the rest; upgrade notes are the last to go.

## arm64 images

Releases build `linux/amd64` only. To add `linux/arm64` to a release, after
its Release workflow has finished, run the **Release arm64** workflow
(`.github/workflows/release-arm64.yml`) from the Actions tab, or:

```bash
gh workflow run release-arm64.yml -f tag=v0.2.0
```

It builds natively on a GitHub arm64 runner and merges the result into the
release's image, so `v0.2.0`, `0.2.0`, and `0.2` and `latest` (if they still
point at that release) become multi-arch. Tags that have moved on to a newer
release are left alone. It refuses a tag that already has arm64. It does
the same for `docktrine-lb`, `docktrine-wg` and `docktrine-dbtools` in their
own jobs, each skipped for releases made before its directory existed.

Until then, the server cannot be installed on arm64 hosts for that version
(`docker pull` fails with "no matching manifest"). The CLI binaries are
unaffected: every release ships them for arm64.

## Prereleases

Tags with a hyphen, such as `v0.2.0-rc.1`, are prereleases. They get the
`v0.2.0-rc.1` and `0.2.0-rc.1` image tags and a GitHub Release marked as a
prerelease, with generated notes only and no `CHANGELOG.md` entry, but they never move `latest` or the `0.2` tag.

## First release: make the package public

New ghcr packages are private, and the workflow's `GITHUB_TOKEN` cannot change
that. After the first release has pushed the image, once:

1. On GitHub, open the repository owner's **Packages** and select `docktrine`.
2. **Package settings**, then **Danger Zone**, then **Change visibility**,
   and set it to **Public**.

Without this, gateways cannot pull the image anonymously. Check with
`docker logout ghcr.io && docker pull ghcr.io/zeptile/docktrine:v0.1.0`.

Do the same for `docktrine-lb`, `docktrine-wg` and `docktrine-dbtools` after
the first release that includes each. Until `docktrine-dbtools` is public,
databases run but have no snapshots, and there is an alert for each.

## Raising MinCLI

`internal/version` has a `MinCLI` constant: the oldest CLI version the server
accepts. Raise it in the same change that removes or alters something older
CLIs rely on (a removed or renamed API route, a changed request or response
shape, a manifest field the server no longer understands). Adding endpoints
or optional fields does not need a bump. Ship the change in a release whose
version is at least the new `MinCLI`, so `docktrine` users can upgrade to a
matching CLI from that release.

## Virtual patch sets

The firewall's virtual patches (`lb/patches`) ship in the gateway's image,
and between releases as signed sets, so a new patch reaches installs
without a Docktrine release.

1. **Merge** a change to `lb/patches/` into `main`, after review and with
   `lb/patches/test` passing ([lb/patches](../lb/patches/README.md)).
2. **The Patches workflow** (`.github/workflows/patches.yml`) runs the
   harness, then builds the set (`go run ./cmd/patchset build`): every
   patch with its rules in one `patches.json`, versioned by the date
   (`2026-12-19`, then `2026-12-19.2` for a second that day). It signs it
   (`patches.json.sig`, ed25519) and attaches both to a release
   `patches-<version>`, never marked latest: `install.sh` and self-updates
   follow `releases/latest`, which stays Docktrine's own. It can also be
   run by hand (**Run workflow**), for example after rotating the key.
3. **Installs** look for the newest `patches-*` release every 6 hours,
   check the signature against the public keys in their binary
   (`lb/patches/keys.go`), check every patch as the gateway would (IDs,
   CVEs, rule IDs in range, nothing but `SecRule`, `SecAction` and
   `SecMarker`), and push the set in the gateway's config
   (`docktrine_patches`), where it replaces the image's set. A set older
   than the one applied, or refused before, is passed over. One the
   gateway refuses is dropped whole and recorded, and the gateway keeps
   the config it ran.
4. **Staged rollout:** a patch new to an install only logs there for 3
   days, then follows each route's mode, unless its admin holds it
   ([firewall](firewall.md#staged-rollout)). So a patch that catches too
   much shows in events before it blocks anything.

To **withdraw** a patch, remove its directory and list it in
`lb/patches/withdrawn.json` with the date and why, in one pull request:
the set published on merge doesn't have it, and installs drop it on their
next fetch ([lb/patches](../lb/patches/README.md#withdrawing-a-patch)).

### The signing key

`PATCHES_SIGNING_KEY` is a secret of the repository's `patches`
environment, never a repository-wide secret: only the publish job, which
runs on `main`, sees it.

Once, to set it up: in the repository's **Settings**, **Environments**,
create `patches`, set **Deployment branches and tags** to `main` only (and
add required reviewers if every publication should be approved), and add
the secret:

```bash
gh secret set PATCHES_SIGNING_KEY --env patches < patches-signing-key.txt
```

The value is the base64 of the key's 32-byte ed25519 seed. Keep the
private key nowhere else once it's set.

To rotate it: `go run ./cmd/patchset keygen`, add the new public key to
`lb/patches/keys.go` next to the old one, and release. Once installs run
that release, set the new secret, run the Patches workflow by hand, and
drop the old key in a later release. A leaked key: remove it from
`keys.go` and release at once; sets signed with it are refused from then
on.

GitHub's release feed, which update notices read, lists the 10 newest
releases: patch sets count. Publish a Docktrine release before ten sets
pile up after the last one.
