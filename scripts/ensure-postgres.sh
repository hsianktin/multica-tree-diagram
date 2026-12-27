#!/usr/bin/env bash
set -euo pipefail

# shellcheck source=scripts/dev-db.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/dev-db.sh"

dev_db_load_env "${1:-.env}"
dev_db_guard "$DATABASE_URL"
dev_db_parse_url "$DATABASE_URL"

if dev_db_is_local; then
  # ---------- Local: use Docker ----------
  if [ "$DB_URL_USERINFO" != "$DEV_DB_USER:$DEV_DB_PASSWORD" ]; then
    echo "Refusing: the shared development PostgreSQL has one fixed login, and this env file uses another." >&2
    echo "Do not change the database role. Run 'make db-isolate' to correct the env file." >&2
    exit 1
  fi
  echo "==> Ensuring development PostgreSQL (project '$DEV_DB_PROJECT') is running on localhost:${DB_URL_PORT}..."
  dev_db_compose up -d postgres

  echo "==> Waiting for PostgreSQL to be ready..."
  waited=0
  until dev_db_compose exec -T postgres pg_isready -h 127.0.0.1 -U "$DEV_DB_USER" -d postgres > /dev/null 2>&1; do
    waited=$((waited + 1))
    if [ "$waited" -ge 90 ]; then
      echo "PostgreSQL in project '$DEV_DB_PROJECT' was not ready after ${waited}s." >&2
      exit 1
    fi
    sleep 1
  done

  echo "==> Ensuring database '$POSTGRES_DB' exists..."
  db_exists="$(dev_db_compose exec -T postgres \
    psql -U "$DEV_DB_USER" -d postgres -Atqc "SELECT 1 FROM pg_database WHERE datname = '$POSTGRES_DB'")"

  if [ "$db_exists" != "1" ]; then
    dev_db_compose exec -T postgres \
      psql -U "$DEV_DB_USER" -d postgres -v ON_ERROR_STOP=1 \
      -c "CREATE DATABASE \"$POSTGRES_DB\"" \
      > /dev/null
  fi

  echo "✓ PostgreSQL ready (local Docker). Database: $POSTGRES_DB"
else
  # ---------- Remote: skip Docker, verify connectivity ----------
  echo "==> Remote database detected (host: $DB_URL_HOST). Skipping Docker."
  if command -v pg_isready > /dev/null 2>&1; then
    echo "==> Waiting for PostgreSQL at $DB_URL_HOST:$DB_URL_PORT to be ready..."
    until pg_isready -d "$DATABASE_URL" > /dev/null 2>&1; do
      sleep 1
    done
    echo "✓ PostgreSQL ready (remote: $DB_URL_HOST:$DB_URL_PORT). Database: $DB_URL_NAME"
  else
    echo "==> pg_isready not found. Skipping remote connectivity preflight."
    echo "✓ PostgreSQL configured (remote: $DB_URL_HOST:$DB_URL_PORT). Database: $DB_URL_NAME"
  fi
fi
