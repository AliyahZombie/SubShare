#!/bin/sh
set -eu
: "${PGSERVICE:?configure the staging libpq service with TLS verification}"
: "${1:?usage: restore-postgres.sh PRIVATE_DUMP_PATH}"
exec pg_restore --exit-on-error --no-owner --no-acl --dbname="service=$PGSERVICE" "$1"
