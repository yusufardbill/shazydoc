#!/usr/bin/env bash
# Encrypted PostgreSQL backup for Shazydoc.
#
# Dumps the database (pg_dump custom format), encrypts it with a passphrase
# (gpg, AES-256), checks that the file decrypts and reads back, keeps
# KEEP_DAYS days of local copies, and optionally copies it off the VPS with
# rclone. See "Backups" in the README.
#
# Settings (environment):
#   BACKUP_PASSPHRASE_FILE  required. File with the passphrase, mode 600. Keep a
#                           copy somewhere other than this VPS, or the backups
#                           can't be read when you need them.
#   PG_CONTAINER            name of the Postgres container: pg_dump runs inside
#                           it with its POSTGRES_USER and POSTGRES_DB. Or:
#   DATABASE_URL            run pg_dump on this machine against this URL.
#   BACKUP_DIR              default /var/backups/shazydoc
#   KEEP_DAYS               local copies to keep, in days (default 14)
#   RCLONE_REMOTE           optional, e.g. "b2:my-bucket/shazydoc". Old copies
#                           there are left to the bucket's own lifecycle rules.
set -euo pipefail

: "${BACKUP_PASSPHRASE_FILE:?set BACKUP_PASSPHRASE_FILE}"
BACKUP_DIR=${BACKUP_DIR:-/var/backups/shazydoc}
KEEP_DAYS=${KEEP_DAYS:-14}

[ -s "$BACKUP_PASSPHRASE_FILE" ] || { echo "passphrase file is missing or empty" >&2; exit 1; }
if [ -n "$(find "$BACKUP_PASSPHRASE_FILE" -perm /077 2>/dev/null)" ]; then
  echo "warning: $BACKUP_PASSPHRASE_FILE is readable by other users (chmod 600 it)" >&2
fi

# With PG_CONTAINER the Postgres tools run inside the container, so the host
# needs only docker and gpg.
dump() {
  if [ -n "${PG_CONTAINER:-}" ]; then
    docker exec "$PG_CONTAINER" sh -c 'exec pg_dump -Fc -U "$POSTGRES_USER" "$POSTGRES_DB"'
  else
    pg_dump -Fc "${DATABASE_URL:?set PG_CONTAINER or DATABASE_URL}"
  fi
}
list_archive() {
  if [ -n "${PG_CONTAINER:-}" ]; then
    docker exec -i "$PG_CONTAINER" pg_restore --list
  else
    pg_restore --list
  fi
}

gpg_args=(--batch --yes --quiet --pinentry-mode loopback --passphrase-file "$BACKUP_PASSPHRASE_FILE")

mkdir -p "$BACKUP_DIR"
umask 077
out="$BACKUP_DIR/shazydoc-$(date -u +%Y%m%dT%H%M%SZ).dump.gpg"
tmp="$out.part"
trap 'rm -f "$tmp"' EXIT

dump | gpg "${gpg_args[@]}" --symmetric --cipher-algo AES256 --output "$tmp"

# A backup that can't be decrypted and read is not a backup.
gpg "${gpg_args[@]}" --decrypt "$tmp" | list_archive >/dev/null
mv "$tmp" "$out"
echo "backup written: $out ($(du -h "$out" | cut -f1))"

if [ -n "${RCLONE_REMOTE:-}" ]; then
  rclone copy "$out" "$RCLONE_REMOTE"
  echo "copied to $RCLONE_REMOTE"
fi

find "$BACKUP_DIR" -maxdepth 1 -name 'shazydoc-*.dump.gpg' -mtime +"$KEEP_DAYS" -print -delete
