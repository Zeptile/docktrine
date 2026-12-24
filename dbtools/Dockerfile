# docktrine-dbtools: pgBackRest as one static file, which runs in the
# unmodified official PostgreSQL images. See dbtools/README.md.
#
#   docker build -t docktrine-dbtools dbtools
#
# It compiles on the target platform: build each architecture on its own
# runner (release.yml for amd64, release-arm64.yml for arm64), or with
# emulation.

ARG ALPINE_VERSION=3.25

FROM alpine:${ALPINE_VERSION} AS builder

# 2.60.2 is the oldest that will do: before it, one repository that is down
# also stopped the other's archiving
ARG PGBACKREST_VERSION=2.60.2
ARG PGBACKREST_SHA256=56b9fd9578654aea1b619c947ef6fce7914c258b61e6a06dca16de9e468251fd

RUN apk add --no-cache build-base meson pkgconf py3-yaml openssl-dev openssl-libs-static \
    libpq-dev libxml2-dev libxml2-static zlib-dev zlib-static bzip2-dev bzip2-static \
    lz4-dev lz4-static zstd-dev zstd-static yaml-dev yaml-static xz-dev xz-static
WORKDIR /src
RUN wget -q -O /tmp/src.tgz "https://github.com/pgbackrest/pgbackrest/archive/refs/tags/release/${PGBACKREST_VERSION}.tar.gz" && \
    echo "${PGBACKREST_SHA256}  /tmp/src.tgz" | sha256sum -c - && \
    tar -xzf /tmp/src.tgz --strip-components=1
# A static libpq 19 wants its OAuth module, and that all of curl. pgBackRest
# signs in over the local socket, so OAuth is refused instead
RUN sed -i 's/ -lpq-oauth -lcurl//' /usr/lib/pkgconfig/libpq.pc && \
    echo 'int pg_start_oauthbearer(void) { return -1; }' > /tmp/no-oauth.c && \
    cc -c -o /tmp/no-oauth.o /tmp/no-oauth.c && \
    meson setup /build -Dprefer_static=true -Dlibssh2=disabled \
      -Dc_link_args="/tmp/no-oauth.o -static -lpgcommon_shlib -lpgport_shlib" && \
    ninja -C /build src/pgbackrest && \
    strip /build/src/pgbackrest && \
    /build/src/pgbackrest version

FROM alpine:${ALPINE_VERSION}

ARG VERSION=dev
ARG COMMIT=
LABEL org.opencontainers.image.source="https://github.com/Zeptile/docktrine" \
      org.opencontainers.image.title="docktrine-dbtools" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

RUN apk upgrade --no-cache
COPY --from=builder /build/src/pgbackrest /usr/bin/pgbackrest
COPY install.sh /usr/bin/install-tools

ENTRYPOINT ["/usr/bin/install-tools"]
CMD ["/opt/docktrine"]
