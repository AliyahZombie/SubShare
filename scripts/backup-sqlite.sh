#!/bin/sh
set -eu
: "${SUBSHARE_DB_DSN:?set the SQLite database path in the service environment}"
: "${1:?usage: backup-sqlite.sh PRIVATE_OUTPUT_PATH}"
exec subshare-server backup --output "$1"
