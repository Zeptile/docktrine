#!/bin/bash
# Build script for Docktrine
#
#   ./build.sh          build the web UI and the API server for this machine
#   ./build.sh cli      build CLI binaries for macOS and Linux into dist/
#                       (the API run from here serves them at /cli.sh,
#                       as the image does from /app/cli)
#   ./build.sh image    build the server image for the gateway (linux/amd64)
#
# Set IMAGE to name the image (default: docktrine:latest), e.g.
#   IMAGE=ghcr.io/example/docktrine:dev ./build.sh image
#
# Every build is stamped with the version from `git describe` (a tag like
# v0.4.0, or v0.4.0-3-gabc1234 between tags), so the API and CLI report
# what they were built from, with the commit and its date. Set VERSION,
# COMMIT or DATE to override them.
set -e

cd "$(dirname "$0")"

VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
COMMIT=${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || true)}
DATE=${DATE:-$(git log -1 --format=%cs 2>/dev/null || true)}
PKG=github.com/Zeptile/docktrine/internal/version
LDFLAGS="-X $PKG.Version=$VERSION -X $PKG.Commit=$COMMIT -X $PKG.Date=$DATE"

build_local() {
	echo "Building web UI..."
	(cd web && npm install --silent && npm run build)

	echo "Building API server ($VERSION)..."
	go build -ldflags="$LDFLAGS" -o bin/docktrine-api ./cmd/api

	echo "Building CLI ($VERSION)..."
	go build -ldflags="$LDFLAGS" -o bin/docktrine ./cmd/cli

	echo "Build complete!"
	echo ""
	echo "To run Docktrine:"
	echo "   ./bin/docktrine-api"
	echo ""
	echo "Web UI will be available at: http://localhost:3000"
	echo "API docs will be available at: http://localhost:3000/api/swagger"
}

build_cli() {
	mkdir -p dist
	# The CLI has no cgo dependencies, so it cross-compiles anywhere. Windows
	# builds end in .exe, which the server serves and the installers expect
	for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
		os=${target%/*}
		arch=${target#*/}
		ext=""
		[ "$os" = windows ] && ext=".exe"
		echo "Building CLI $VERSION for $os/$arch..."
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w $LDFLAGS" \
			-o "dist/docktrine-$os-$arch$ext" ./cmd/cli
	done
	# checksums.txt sits beside the binaries so `sha256sum -c` verifies them
	(
		cd dist
		if command -v sha256sum >/dev/null 2>&1; then
			sha256sum docktrine-* >checksums.txt
		else
			shasum -a 256 docktrine-* >checksums.txt
		fi
	)
	echo "CLI binaries and checksums.txt in dist/"
}

build_image() {
	image=${IMAGE:-docktrine:latest}
	echo "Building $image ($VERSION) for linux/amd64..."
	docker build --platform linux/amd64 \
		--build-arg VERSION="$VERSION" --build-arg COMMIT="$COMMIT" --build-arg DATE="$DATE" \
		-t "$image" .
	echo "Built $image. Push it with: docker push $image"
}

case "${1:-local}" in
	local) build_local ;;
	cli) build_cli ;;
	image) build_image ;;
	*)
		echo "Usage: $0 [local|cli|image]" >&2
		exit 1
		;;
esac
