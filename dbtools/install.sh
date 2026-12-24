#!/bin/sh
# Copies the tools to a directory: the node's tools volume. A rename puts
# them in place, so that running processes keep the file they started from.
set -eu
dir="$1"
cmp -s /usr/bin/pgbackrest "$dir/pgbackrest" && exit 0
new="$(mktemp "$dir/.new.XXXXXX")"
trap 'rm -f "$new"' EXIT
cp /usr/bin/pgbackrest "$new"
chmod 755 "$new"
mv "$new" "$dir/pgbackrest"
