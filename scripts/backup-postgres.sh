#!/bin/sh
set -eu
: "${PGSERVICE:?configure a private libpq service file with TLS verification}"
: "${1:?usage: backup-postgres.sh PRIVATE_OUTPUT_PATH}"
umask 077
exec pg_dump --format=custom --no-owner --no-acl --file="$1" "service=$PGSERVICE"
