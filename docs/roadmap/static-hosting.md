# Milestone 5: Static hosting and CDN

**Status:** planned · **Depends on:** [load balancer](load-balancer.md),
[blob storage](blob-storage.md)

Static sites and assets served straight from blob storage, cached close to
visitors by the load balancer instances on your nodes. It's the experience
of AWS CloudFront in front of S3: push a build, get a hostname with TLS, and
it's served fast and stays up when a node goes down. No container per site,
and no Nginx to configure.

## Why

- **Most sites don't need a container.** Docs, marketing pages, SPAs,
  Storybooks and build artifacts are files. Today each one is an app with an
  Nginx image, which is a container to run, a node to pin it to, and a deploy
  that's slower than copying files.
- **Assets for apps.** Uploads, images and downloads in blob storage need a
  fast, cached public endpoint with their own hostname.
- **Previews for free.** Each branch or pull request becomes a folder of
  files with its own hostname. That's cheaper than a preview container.
- **It reuses what milestones 1 and 3 build.** The load balancer already
  holds the routes, certificates and instances on several nodes. Blob storage
  already holds the files, sharded and replicated. This milestone joins the
  two.

## Goals

- **Sites as a resource.** A site has hostnames, a bucket (or a prefix in
  one), and settings, managed from the UI, the CLI, the API and MCP like an
  environment.
- **Atomic deploys.** A deploy uploads a new version, then switches to it in
  one step. Old versions are kept, so rolling back is instant.
- **Deploys from anywhere:** `docktrine sites deploy ./dist`, a Git
  repository built by Docktrine, or a CI job. Only changed files are
  uploaded.
- **Caching at the edge.** Every load balancer instance caches files on
  local disk and in memory, with cache rules per path, compression (gzip
  and Brotli), ETags and range requests.
- **Purging.** A deploy purges what changed on every instance, and purges
  can be sent by path or prefix.
- **What sites need:** SPA fallback to `index.html`, redirects and rewrites,
  custom headers (security headers, CORS), custom error pages, clean URLs,
  and basic auth or IP lists for private sites.
- **Previews:** a hostname per branch, such as `{branch}.docs.example.com`,
  removed when the branch goes away.
- **Visibility:** requests, bandwidth, cache hit rate and errors per site,
  plus access logs.

## Non-goals (for now)

- A global network of edge locations we run. The "edge" is the load
  balancer instances on your own nodes, wherever they are.
- Server-side code at the edge (functions, workers). Dynamic work stays in
  apps.
- Image resizing and other transforms on the fly. Maybe later, as a Caddy
  module.
- Video streaming (HLS packaging and the like).

## How it fits

| Piece | Comes from |
| --- | --- |
| Files, versions, replication | Blob storage (milestone 4) |
| Hostnames, TLS, routing | Load balancer routes (milestone 1) |
| Edge caches on several nodes | Load balancer instances (milestone 1, a [future improvement](load-balancer.md#future-improvements)) |
| Builds from Git, previews | Docktrine's existing Git builds and previews |
| Permissions, audit, MCP | The same roles and audit log as apps |

## Design sketch

- **Layout in the bucket.** Each deploy is a folder,
  `sites/<site>/<version>/`, and the site points at one version. A deploy
  uploads files that aren't already there (by content hash), then moves
  the pointer. Rolling back moves the pointer back.
- **Serving.** A Docktrine module in Caddy maps a request to
  `<site>/<current version>/<path>`, reads from blob storage over the
  private network, and applies the site's rules (fallback, redirects,
  headers). Version pointers are pushed to every instance, so a switch is
  immediate.
- **Caching.** Each instance has a cache on local disk with an in-memory
  layer for hot files. Since every version has its own path, cached files
  never go stale: a deploy only changes which version is served, and only
  `index.html` and other un-hashed files need short cache times.
- **Config file.** Rules live in a `docktrine.yaml` next to the build, or
  in the UI:

  ```yaml
  site:
    hostnames: [docs.example.com]
    build: { command: npm run build, output: dist }
    spa: true
    headers:
      "/assets/*": { Cache-Control: "public, max-age=31536000, immutable" }
    redirects:
      - { from: /old/*, to: /new/:splat, status: 301 }
  ```

## Phases

1. Sites from a folder (`docktrine sites deploy`): atomic versions,
   hostnames and TLS, served from blob storage through the load balancer.
2. Site rules (SPA, redirects, headers, error pages), and builds from Git.
3. Caching on every load balancer instance, with purging and stats.
4. Previews per branch, and private sites.

## Open questions

- Does the cache module read blob storage through its S3 API, or talk to the
  engine directly for speed?
- How much disk does each instance give to the cache, and how is it shared
  with apps on the same node?
- Is a Docktrine-hosted edge on a cheap VPS (a load balancer instance with
  only a cache) worth offering, to get closer to visitors in other regions?
- Should app assets (`/static` of an app) be able to move to a site, with
  the app's route sending that path to it?
