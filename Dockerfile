# Build for the gateway with:
#   docker build --platform linux/amd64 -t docktrine .
#
# The UI is platform independent, so it builds natively; the API uses cgo
# (SQLite) and builds for the target platform.

FROM --platform=$BUILDPLATFORM node:24-alpine AS web-builder

WORKDIR /web

COPY web/package.json web/package-lock.json ./

RUN npm ci

COPY web/ ./

RUN npm run build

# The CLI the server hands out (/cli.sh, `docktrine update`), from the same
# source and version as the API. It has no cgo, so it cross-compiles
# natively instead of under emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS cli-builder

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=
ARG DATE=

# Same targets as `./build.sh cli`
RUN for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do \
        os=${target%/*}; arch=${target#*/}; ext=""; [ "$os" = windows ] && ext=".exe"; \
        CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
            -ldflags="-s -w -X github.com/Zeptile/docktrine/internal/version.Version=${VERSION} -X github.com/Zeptile/docktrine/internal/version.Commit=${COMMIT} -X github.com/Zeptile/docktrine/internal/version.Date=${DATE}" \
            -o /cli/docktrine-$os-$arch$ext ./cmd/cli || exit 1; \
    done

FROM golang:1.27.5-alpine3.25 AS builder

RUN apk add --no-cache gcc musl-dev

WORKDIR /app

COPY go.mod go.sum ./

RUN go mod download

# Same swag version as go.mod, so generated docs match the runtime
RUN go install github.com/swaggo/swag/cmd/swag@v1.16.6

COPY . .

RUN swag init -g cmd/api/main.go

# .git isn't in the build context: build.sh and the release workflow pass
# the version from `git describe`
ARG VERSION=dev
ARG COMMIT=
ARG DATE=

RUN CGO_ENABLED=1 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/Zeptile/docktrine/internal/version.Version=${VERSION} -X github.com/Zeptile/docktrine/internal/version.Commit=${COMMIT} -X github.com/Zeptile/docktrine/internal/version.Date=${DATE}" \
    -o /docktrine-api ./cmd/api

# Same Alpine release as the builder, so the cgo binary's musl matches
FROM alpine:3.25

ARG VERSION=dev
LABEL org.opencontainers.image.source="https://github.com/Zeptile/docktrine" \
      org.opencontainers.image.version="${VERSION}"

# docker CLI + compose plugin: compose deploys shell out to `docker compose`
# openssh-client: ssh:// nodes, for both the Docker API and compose
# git: compose stacks launched from a Git repository
# tini: the API would otherwise be PID 1 and never reap the ssh and docker
#   processes it starts once they exit
# upgrade: the base image lags behind Alpine's own security fixes
RUN apk upgrade --no-cache && apk add --no-cache \
    ca-certificates \
    docker-cli \
    docker-cli-compose \
    git \
    openssh-client \
    tini

# Git clones and `docker compose config` run as this user, which can't read
# /app/data, the SSH keys or Docker's socket (internal/deploy/apart.go). The
# numbers are fixed, and unlikely to be anyone's on the host.
RUN addgroup -S -g 64206 docktrine-files && \
    adduser -S -D -H -h /var/empty -s /sbin/nologin -u 64206 -G docktrine-files docktrine-files

WORKDIR /app

COPY --from=builder /docktrine-api /app/docktrine-api
COPY --from=web-builder /web/dist /app/web/dist
COPY --from=cli-builder /cli /app/cli
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod +x /usr/local/bin/docker-entrypoint.sh && mkdir -p /app/data

EXPOSE 3000

# Holds the database, the secrets master key (secret.key, unless
# DOCKTRINE_SECRET_KEY is set) and the first API key. Back it up.
VOLUME ["/app/data"]

ENV CONFIG_PATH=/app/data

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
    CMD wget -q -O /dev/null http://127.0.0.1:${PORT:-3000}/healthz || exit 1

ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/docker-entrypoint.sh"]
CMD ["/app/docktrine-api"]
