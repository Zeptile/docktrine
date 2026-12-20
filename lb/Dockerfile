# docktrine-lb: Caddy with caddy-l4, the Cloudflare DNS provider and our own
# module (docktrine/: dynamic upstreams for replicated routes, traffic
# counters and the Coraza firewall) and its virtual patches (patches/), built with
# xcaddy. See docs/roadmap/load-balancer.md and lb/README.md.
#
#   docker build --platform linux/amd64 -t docktrine-lb lb
#
# Caddy has no cgo, so the binary cross-compiles on the build platform. The
# final stage runs apk on the target platform: build each architecture on its
# own runner (release.yml for amd64, release-arm64.yml for arm64), or with
# emulation.

# Pinned versions. caddy-l4 sets the minimum Go version.
ARG GO_VERSION=1.27.5
ARG ALPINE_VERSION=3.25
ARG XCADDY_VERSION=v0.4.7
ARG CADDY_VERSION=v2.11.9
ARG CADDY_L4_VERSION=v0.1.3
ARG CADDY_CLOUDFLARE_VERSION=v0.2.4
# The firewall (docktrine_waf): Coraza, and the OWASP Core Rule Set it embeds
# (the module's tag is the rule set's version). Both are in docktrine/go.mod
# too, and a test checks they match.
ARG CORAZA_VERSION=v3.8.2
ARG CRS_VERSION=v4.31.0
# Newer than the ones Caddy ${CADDY_VERSION} asks for, for their security
# fixes; drop them once a Caddy release has these or later
ARG X_NET_VERSION=v0.65.0
ARG COMPRESS_VERSION=v1.20.5

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS builder

ARG XCADDY_VERSION
ARG CADDY_VERSION
ARG CADDY_L4_VERSION
ARG CADDY_CLOUDFLARE_VERSION
ARG CORAZA_VERSION
ARG CRS_VERSION
ARG X_NET_VERSION
ARG COMPRESS_VERSION
ARG TARGETOS
ARG TARGETARCH

RUN apk add --no-cache git \
 && go install github.com/caddyserver/xcaddy/cmd/xcaddy@${XCADDY_VERSION}

WORKDIR /build

# Our module, from this build context; its dependencies are Caddy's
# and caddy-l4's, at the versions above (a test checks that its go.mod agrees)
COPY docktrine /build/docktrine

RUN GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 \
    XCADDY_SETCAP=0 \
    xcaddy build ${CADDY_VERSION} \
      --output /build/caddy \
      --with github.com/mholt/caddy-l4@${CADDY_L4_VERSION} \
      --with github.com/caddy-dns/cloudflare@${CADDY_CLOUDFLARE_VERSION} \
      --with github.com/Zeptile/docktrine/lb/docktrine=/build/docktrine \
      --replace github.com/corazawaf/coraza/v3=github.com/corazawaf/coraza/v3@${CORAZA_VERSION} \
      --replace github.com/corazawaf/coraza-coreruleset/crs/v4=github.com/corazawaf/coraza-coreruleset/crs/v4@${CRS_VERSION} \
      --replace golang.org/x/net=golang.org/x/net@${X_NET_VERSION} \
      --replace github.com/klauspost/compress=github.com/klauspost/compress@${COMPRESS_VERSION} \
 && mkdir -p /out/run/docktrine-lb /out/data

FROM alpine:${ALPINE_VERSION}

ARG VERSION=dev
ARG COMMIT=
ARG CADDY_VERSION
ARG CRS_VERSION
LABEL org.opencontainers.image.source="https://github.com/Zeptile/docktrine" \
      org.opencontainers.image.title="docktrine-lb" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      software.zeptile.docktrine.caddy-version="${CADDY_VERSION}" \
      software.zeptile.docktrine.crs-version="${CRS_VERSION}"

# alpine's base already carries ca-certificates-bundle, which ACME needs.
# upgrade: the base image lags behind Alpine's own security fixes
RUN apk upgrade --no-cache

COPY --from=builder /build/caddy /usr/bin/caddy
COPY --from=builder /out/ /
# Virtual patches (lb/patches): the handler reads them from here when the
# first route with the firewall on is loaded. Their harness and corpus
# stay out of the image (.dockerignore).
COPY patches /usr/share/docktrine-lb/patches

# /data holds certificates, ACME accounts (XDG_DATA_HOME) and the autosaved
# config (XDG_CONFIG_HOME), so `--resume` survives a container swap.
#
# CADDY_ADMIN is Caddy's default admin address, used whenever a loaded config
# has no admin block. Pointing it at the socket means a config pushed without
# one can't open the admin API on TCP (the gateway runs with host
# networking). Mode 0600: root in the docktrine container only.
ENV XDG_DATA_HOME=/data \
    XDG_CONFIG_HOME=/data/config \
    CADDY_ADMIN="unix//run/docktrine-lb/admin.sock|0600" \
    DOCKTRINE_LB_VERSION=${VERSION}

VOLUME ["/data", "/run/docktrine-lb"]

WORKDIR /data

# No --config: the first start has an empty config with the admin API on the
# socket; Docktrine pushes the real one. Later starts resume the autosave.
ENTRYPOINT ["/usr/bin/caddy"]
CMD ["run", "--resume"]
