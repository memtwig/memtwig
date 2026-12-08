#!/usr/bin/env bash
# Local Postgres custom-format backup (pg_dump -Fc) with integrity check (pg_restore --list)
# and file retention for Memtwig Cloud staging (until remote R2 backup is configured).
#
# Usage (from repo root or anywhere with COMPOSE_FILE set):
#   cloud/scripts/backup-pg-local.sh
#
# Optional env overrides:
#   BACKUP_DIR       Destination directory (default: /var/backups/memtwig-staging-pg)
#   RETENTION_DAYS   Days to keep old dumps (default: 7)
#   COMPOSE_FILE     Compose file (default: <repo>/cloud/docker-compose.staging.yml)
#   PG_SERVICE       Compose postgres service name (default: postgres)
#   PG_CONTAINER     Direct container name (if set, skips docker compose)
#   POSTGRES_USER    Postgres user (default: memtwig)
#   POSTGRES_DB      Postgres database (default: memtwig_cloud_staging)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-${SCRIPT_DIR}/../docker-compose.staging.yml}"
PG_SERVICE="${PG_SERVICE:-postgres}"
PG_CONTAINER="${PG_CONTAINER:-}"
POSTGRES_USER="${POSTGRES_USER:-memtwig}"
POSTGRES_DB="${POSTGRES_DB:-memtwig_cloud_staging}"
BACKUP_DIR="${BACKUP_DIR:-/var/backups/memtwig-staging-pg}"
RETENTION_DAYS="${RETENTION_DAYS:-7}"

if ! [[ "${RETENTION_DAYS}" =~ ^[0-9]+$ ]]; then
  echo "error: RETENTION_DAYS must be a non-negative integer (got '${RETENTION_DAYS}')" >&2
  exit 1
fi

umask 077
mkdir -p "${BACKUP_DIR}"
chmod 700 "${BACKUP_DIR}"

TS="$(date -u +%Y%m%dT%H%M%SZ)"
OUT_FILE="${BACKUP_DIR}/${POSTGRES_DB}-${TS}.dump"
TMP_FILE="${OUT_FILE}.tmp"

cleanup_tmp() {
  rm -f "${TMP_FILE}"
}
trap cleanup_tmp EXIT

pg_exec() {
  if [[ -n "${PG_CONTAINER}" ]]; then
    docker exec -i "${PG_CONTAINER}" "$@"
  else
    docker compose -f "${COMPOSE_FILE}" exec -T "${PG_SERVICE}" "$@"
  fi
}

pg_exec pg_dump -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" -Fc --no-owner --no-acl > "${TMP_FILE}"

if [[ ! -s "${TMP_FILE}" ]]; then
  echo "error: backup file is empty: ${TMP_FILE}" >&2
  exit 1
fi

# Verify archive integrity before promoting and before pruning old backups.
TOC_LINES="$(pg_exec pg_restore --list < "${TMP_FILE}" | wc -l | tr -d '[:space:]')"
if [[ -z "${TOC_LINES}" || "${TOC_LINES}" -eq 0 ]]; then
  echo "error: pg_restore --list returned empty TOC for ${TMP_FILE}" >&2
  exit 1
fi

chmod 600 "${TMP_FILE}"
mv -f "${TMP_FILE}" "${OUT_FILE}"
trap - EXIT

if [[ "${RETENTION_DAYS}" -gt 0 ]]; then
  find "${BACKUP_DIR}" -maxdepth 1 -type f -name "${POSTGRES_DB}-*.dump" -mtime "+${RETENTION_DAYS}" -delete
fi

SIZE_BYTES="$(wc -c < "${OUT_FILE}" | tr -d '[:space:]')"
echo "backup ok: ${OUT_FILE} (${SIZE_BYTES} bytes, ${TOC_LINES} toc lines, retention=${RETENTION_DAYS}d)"
