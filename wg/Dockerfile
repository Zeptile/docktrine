# docktrine-wg: the WireGuard agent for the gateway and nodes. See
# wg/README.md and docs/roadmap/load-balancer.md ("How members run
# WireGuard"). It shares internal/wgnet with Docktrine, so it builds from
# the repository's root:
#
#   docker build --platform linux/amd64 -f wg/Dockerfile -t docktrine-wg .
#
# The agent has no cgo and cross-compiles on the build platform, but the
# final stage runs apk on the target platform: build each architecture on
# its own runner (release.yml for amd64, release-arm64.yml for arm64), or
# with emulation.

ARG GO_VERSION=1.27.5
ARG ALPINE_VERSION=3.25

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev

WORKDIR /src
COPY go.mod go.sum ./
COPY internal/wgnet ./internal/wgnet
# For sending backups: internal/storage, and what it takes from the others
COPY internal/storage ./internal/storage
COPY internal/lb ./internal/lb
COPY lb/patches ./lb/patches
COPY wg/*.go ./wg/
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/docktrine-wg ./wg

FROM alpine:${ALPINE_VERSION}

ARG VERSION=dev
ARG COMMIT=
LABEL org.opencontainers.image.source="https://github.com/Zeptile/docktrine" \
      org.opencontainers.image.title="docktrine-wg" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

# wg, ip, both iptables (the agent uses whichever the host's rules are in),
# wireguard-go for hosts whose kernel has no WireGuard, nft to tell
# firewalld's ruleset apart, and dbus-send to open ports in firewalld
RUN apk upgrade --no-cache && apk add --no-cache wireguard-tools-wg iproute2 iptables iptables-legacy wireguard-go nftables dbus

COPY --from=builder /out/docktrine-wg /usr/bin/docktrine-wg

# wireguard-go refuses to run on Linux without this; the agent only starts
# it when the kernel module is missing
ENV WG_I_PREFER_BUGGY_USERSPACE_TO_POLISHED_KMOD=1 \
    DOCKTRINE_WG_VERSION=${VERSION}

# The private key and the config last applied
VOLUME ["/var/lib/docktrine-wg"]

ENTRYPOINT ["/usr/bin/docktrine-wg"]
CMD ["run"]
