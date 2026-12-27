#!/bin/sh
set -eu
: "${SUBSHARE_DB_DSN:?set the SQLite database path in the service environment}"
: "${1:?usage: restore-sqlite.sh PRIVATE_BACKUP_PATH}"
exec subshare-server restore --input "$1"
