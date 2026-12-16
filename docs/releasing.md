# Releasing

Docktrine uses [semantic versioning](https://semver.org). The first release is
`v0.1.0`. Before `1.0`, a minor bump (`v0.4.0` to `v0.5.0`) may break
compatibility; patch releases (`v0.4.0` to `v0.4.1`) are fixes only.

The server and the CLI are built from the same tag, so they report the same
version (`docktrine --version`).

## Cutting a release

1. Make sure `main` is green (the CI workflow runs `go vet`, `go test`, the web
   build and a Docker build on every pull request and push to `main`).
2. Pick the version, then tag the commit on `main` and push the tag:

   ```bash
   git checkout main && git pull
   git tag -a v0.2.0 -m "Docktrine v0.2.0"
   git push origin v0.2.0
   ```

3. The **Release** workflow (`.github/workflows/release.yml`) runs on the tag.
   Follow it in the Actions tab. It produces:
   - The image `ghcr.io/zeptile/docktrine` for `linux/amd64` (arm64 is
     optional, see below), tagged `v0.2.0` (the exact tag, which the installer pins), `0.2.0`,
     `0.2` and `latest`.
   - The load balancer image `ghcr.io/zeptile/docktrine-lb` (built from
     `lb/`, see [lb/README.md](../lb/README.md)), for `linux/amd64` with
     the same tags, so each Docktrine version pins its load balancer.
   - The WireGuard agent image `ghcr.io/zeptile/docktrine-wg` (built from
     the repository's root with `wg/Dockerfile`, see
     [wg/README.md](../wg/README.md)), the same way.
   - A GitHub Release with generated notes and these assets: CLI binaries for
     macOS and Linux (`docktrine-<os>-<arch>`), `checksums.txt` (sha256), and
     `install.sh`, the gateway installer with the version filled in
     (`DOCKTRINE_VERSION="v0.2.0"` replaces the empty placeholder in
     `scripts/install-server.sh`). The job fails if the placeholder isn't
     found exactly once.

Binaries built locally with `./build.sh cli` also write `dist/checksums.txt`.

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
the same for `docktrine-lb` and `docktrine-wg` in their own jobs, each
skipped for releases made before `lb/` or `wg/` existed.

Until then, the server cannot be installed on arm64 hosts for that version
(`docker pull` fails with "no matching manifest"). The CLI binaries are
unaffected: every release ships them for arm64.

## Prereleases

Tags with a hyphen, such as `v0.2.0-rc.1`, are prereleases. They get the
`v0.2.0-rc.1` and `0.2.0-rc.1` image tags and a GitHub Release marked as a
prerelease, but they never move `latest` or the `0.2` tag.

## First release: make the package public

New ghcr packages are private, and the workflow's `GITHUB_TOKEN` cannot change
that. After the first release has pushed the image, once:

1. On GitHub, open the repository owner's **Packages** and select `docktrine`.
2. **Package settings**, then **Danger Zone**, then **Change visibility**,
   and set it to **Public**.

Without this, gateways cannot pull the image anonymously. Check with
`docker logout ghcr.io && docker pull ghcr.io/zeptile/docktrine:v0.1.0`.

Do the same for `docktrine-lb` and `docktrine-wg` after the first release
that includes each.

## Raising MinCLI

`internal/version` has a `MinCLI` constant: the oldest CLI version the server
accepts. Raise it in the same change that removes or alters something older
CLIs rely on (a removed or renamed API route, a changed request or response
shape, a manifest field the server no longer understands). Adding endpoints
or optional fields does not need a bump. Ship the change in a release whose
version is at least the new `MinCLI`, so `docktrine` users can upgrade to a
matching CLI from that release.
