# Development

Prerequisites: Go 1.27+, Node.js 24+, and Docker.

```sh
go run ./cmd/api                        # API and built UI on :3000
cd web && npm install && npm run dev    # UI with hot reload on :5173
go run ./cmd/cli status                 # the CLI, against DOCKTRINE_API_URL
go test ./...
```

- The dev UI proxies `/api` to `http://localhost:3000`. Set
  `DOCKTRINE_API_PROXY` to proxy to another API.
- On first start the API creates an API key and writes it to
  `data/initial-api-key`.
- API documentation is served at `/api/swagger`. After changing handler
  annotations, regenerate it with `./swagger-gen.sh`.
- `./build.sh` builds the UI, API and CLI for this machine. `./build.sh cli`
  cross-compiles the CLI into `dist/`, which the API run from the repository
  serves at `/cli.sh`, `/cli.ps1` and `/cli/` (the image ships them in `/app/cli`; set
  `DOCKTRINE_CLI_DIR` to serve another directory). `./build.sh image` builds
  the server image.

## Project layout

| Path | Contents |
| --- | --- |
| `cmd/api` | HTTP API (Fiber) and the UI's static files |
| `cmd/cli` | The `docktrine` CLI (Cobra) |
| `internal/manifest` | `docktrine.yaml` parsing and resolution |
| `internal/deploy` | Deploy engine: single-image swaps, compose, ingress, previews |
| `internal/catalog` | Known apps for the launch form |
| `internal/console` | Shells in containers and on nodes, over WebSockets |
| `internal/npm` | Nginx Proxy Manager API client |
| `internal/secrets` | Secret encryption |
| `internal/database` | SQLite storage |
| `web` | Svelte UI |
| `deploy` | Running Docktrine on the gateway |

## Vulnerability scans

The **Security** workflow (`.github/workflows/security.yml`) runs every
night, on demand, and on pull requests that change dependencies:

| Job | Checks | Fails on |
| --- | --- | --- |
| `go` | `govulncheck` over the Go code | Anything the code reaches |
| `npm` | `npm audit` of the UI's lockfile | High or critical |
| `images` | Trivy, on the three images as built from the branch | High or critical with a fix |
| `released` | Trivy, on the latest released images | The same |

A failed night opens an issue, and a clean one closes it. If only
`released` fails, the fixes are already in: release a new version. Actions
are pinned to commits, so update the hash and its comment together.
