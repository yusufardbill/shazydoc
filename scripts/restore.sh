#!/usr/bin/env bash
# Restore a Shazydoc backup made by backup.sh into an EMPTY database, then
# print row counts so you can compare them with production.
#
#   restore.sh <backup.dump.gpg> <target>
#
# <target> is a database URL, or with PG_CONTAINER set, a database name inside
# that Postgres container (created if it doesn't exist). The script refuses a
# target that already has tables: restore into a scratch database first, check
# it, then point the app at it (or rename it) yourself.
#
# Settings: BACKUP_PASSPHRASE_FILE (required), PG_CONTAINER (optional).
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: $0 <backup.dump.gpg> <database URL or name>" >&2; exit 2; }
file=$1
target=$2
: "${BACKUP_PASSPHRASE_FILE:?set BACKUP_PASSPHRASE_FILE}"

# psql/pg_restore against the target, inside the container or locally.
if [ -n "${PG_CONTAINER:-}" ]; then
  run() { # run <tool> [args...] ; the database name goes last
    docker exec -i "$PG_CONTAINER" sh -c 'tool=$1; shift; exec "$tool" -U "$POSTGRES_USER" "$@"' _ "$@"
  }
  docker exec "$PG_CONTAINER" sh -c 'psql -U "$POSTGRES_USER" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '\''$1'\''" | grep -q 1 || createdb -U "$POSTGRES_USER" "$1"' _ "$target"
  sql() { run psql -v ON_ERROR_STOP=1 -tA -d "$target" -c "$1"; }
  restore() { run pg_restore --no-owner --no-acl --exit-on-error -d "$target"; }
else
  sql() { psql "$target" -v ON_ERROR_STOP=1 -tA -c "$1"; }
  restore() { pg_restore --no-owner --no-acl --exit-on-error -d "$target"; }
fi

tables=$(sql "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'")
if [ "$tables" != "0" ]; then
  echo "target already has $tables tables; restore into an empty database" >&2
  exit 1
fi

gpg --batch --quiet --pinentry-mode loopback --passphrase-file "$BACKUP_PASSPHRASE_FILE" --decrypt "$file" | restore

echo "restored $file"
sql "SELECT 'users', count(*) FROM users
     UNION ALL SELECT 'notes', count(*) FROM notes
     UNION ALL SELECT 'workspaces', count(*) FROM workspaces
     UNION ALL SELECT 'workspace_notes', count(*) FROM workspace_notes
     UNION ALL SELECT 'subscriptions', count(*) FROM subscriptions
     UNION ALL SELECT 'share_links', count(*) FROM share_links
     UNION ALL SELECT 'audit_log', count(*) FROM audit_log
     UNION ALL SELECT 'migrations', count(*) FROM schema_migrations" | tr '|' '\t'
