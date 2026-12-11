#!/usr/bin/env bash
# Assembles the GitHub Pages site: the page itself plus the repository's own
# docs, which it renders in the browser. Usage: site/build.sh [out-dir]
# Preview: site/build.sh && python3 -m http.server -d _site 8080
set -euo pipefail
cd "$(dirname "$0")/.."
[ -f docs/swagger.json ] || { echo "docs/swagger.json is missing: run swag init -g cmd/api/main.go first" >&2; exit 1; }
out="${1:-_site}"
rm -rf "$out"
mkdir -p "$out/docs" "$out/deploy"
cp site/index.html site/site.css site/site.js "$out/"
cp web/public/favicon.svg "$out/"
# Every guide (roadmap pages included), the API spec and the graphics
(cd docs && find . \( -name '*.md' -o -name swagger.json -o -path './assets/*' \) ! -name '*.py' -type f) |
  while read -r f; do mkdir -p "$out/docs/$(dirname "$f")" && cp "docs/$f" "$out/docs/$f"; done
cp deploy/README.md "$out/deploy/"
touch "$out/.nojekyll"
echo "Site built in $out"
