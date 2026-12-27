#!/usr/bin/env bash
set -euo pipefail

env_input="${1:-.env}"

if [[ "$env_input" = /* ]]; then
  env_file="$env_input"
else
  env_file="$PWD/$env_input"
fi

if [ ! -f "$env_file" ]; then
  echo "Missing env file: $env_input" >&2
  exit 1
fi

set -a
# shellcheck disable=SC1090
. "$env_file"
set +a

POSTGRES_DB="${POSTGRES_DB:-}"
DATABASE_URL="${DATABASE_URL:-}"

# shellcheck source=scripts/dev-db.sh
. "$(dirname "${BASH_SOURCE[0]}")/dev-db.sh"

if [ -z "$POSTGRES_DB" ]; then
  echo "Refusing to drop a database: POSTGRES_DB is empty in $env_input." >&2
  exit 1
fi

dev_db_guard "$DATABASE_URL"
if ! dev_db_is_local; then
  echo "Refusing to drop database '$POSTGRES_DB': DATABASE_URL points at a remote host." >&2
  exit 1
fi

case "$POSTGRES_DB" in
  postgres | template0 | template1)
    echo "Refusing to drop protected PostgreSQL database '$POSTGRES_DB'." >&2
    exit 1
    ;;
  multica)
    if [ "${ALLOW_MAIN_DB_DROP:-0}" != "1" ]; then
      echo "Refusing to drop the default main database 'multica'." >&2
      echo "Re-run with ALLOW_MAIN_DB_DROP=1 only if deleting the main checkout database is intentional." >&2
      exit 1
    fi
    ;;
esac

echo "Database: $POSTGRES_DB"
echo "Source:   $env_input"
echo ""
printf "Drop this database permanently? [y/N] "
if ! IFS= read -r answer; then
  answer=""
fi

case "$answer" in
  y | Y) ;;
  *)
    echo "Cancelled."
    # Callers distinguish an intentional cancellation from an execution error.
    exit 2
    ;;
esac

dev_db_compose exec -T postgres \
  dropdb \
  --username "$DEV_DB_USER" \
  --maintenance-db postgres \
  --if-exists \
  --force \
  -- \
  "$POSTGRES_DB"

echo "Dropped database '$POSTGRES_DB'."
