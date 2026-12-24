#!/bin/sh
# Copies the tools to a directory: the node's tools volume. A rename puts
# them in place, so that running processes keep the file they started from.
set -eu
dir="$1"
new=""
trap 'rm -f "$new"' EXIT
put() { # file name mode
	cmp -s "$1" "$dir/$2" && return
	new="$(mktemp "$dir/.new.XXXXXX")"
	cp "$1" "$new"
	chmod "$3" "$new"
	mv "$new" "$dir/$2"
}
put /usr/bin/pgbackrest pgbackrest 755
# The PostgreSQL images have no public certificate authorities, which S3 takes
put /etc/ssl/certs/ca-certificates.crt ca-certificates.crt 644
