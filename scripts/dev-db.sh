#!/usr/bin/env bash
# The development PostgreSQL, and the guard that keeps dev commands off production.
#
# Every checkout on a machine shares ONE development server: Compose project
# `multica-dev`, host port 15432, volume `multica-dev_pgdata`. Checkouts are
# separated by database name. The production stack owns project `multica`, port
# 5432 and volume `multica_pgdata`, and nothing here may name any of the three.
#
# The two used to be the same project. Any `make dev` could recreate the
# production container, and an agent "fixing" a password mismatch ran ALTER ROLE
# on the production database and locked every user out.
#
# Sourced by the other dev scripts, or run directly:
#   dev-db.sh guard [database-url]    exit 1 if the URL is not safe for dev use
#   dev-db.sh up | down               start / stop the development server
#   dev-db.sh reset <env-file>        drop and recreate that env's database

DEV_DB_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEV_DB_PROJECT="${MULTICA_DEV_COMPOSE_PROJECT:-multica-dev}"
DEV_DB_DEFAULT_PORT=15432
# Fixed on purpose: with per-checkout credentials Compose would recreate the
# shared container whenever a checkout with a different password ran.
DEV_DB_USER=multica
DEV_DB_PASSWORD=multica
PRODUCTION_DB_PROJECT=multica
PRODUCTION_DB_PORT=5432

dev_db_url() {
  printf 'postgres://%s:%s@localhost:%s/%s?sslmode=disable' \
    "$DEV_DB_USER" "$DEV_DB_PASSWORD" "$DEV_DB_DEFAULT_PORT" "$1"
}

# Sets DB_URL_HOST, DB_URL_PORT, DB_URL_USERINFO and DB_URL_NAME. An empty URL
# means "the development server"; host= and port= query parameters override the
# authority, as they do in pgx.
dev_db_parse_url() {
  local rest query="" authority hostport param
  DB_URL_HOST=localhost
  DB_URL_PORT="$DEV_DB_DEFAULT_PORT"
  DB_URL_USERINFO="$DEV_DB_USER:$DEV_DB_PASSWORD"
  DB_URL_NAME=""
  [ -n "${1:-}" ] || return 0

  case "$1" in
    *://*) ;;
    *)
      # Keyword form ("host=localhost port=5432 dbname=x"), which pgx also takes.
      DB_URL_PORT="$PRODUCTION_DB_PORT"
      DB_URL_USERINFO=""
      for param in $1; do
        case "$param" in
          host=*) DB_URL_HOST="${param#host=}" ;;
          port=*) DB_URL_PORT="${param#port=}" ;;
          dbname=*) DB_URL_NAME="${param#dbname=}" ;;
        esac
      done
      return 0
      ;;
  esac

  rest="${1#*://}"
  case "$rest" in *\?*) query="${rest#*\?}"; rest="${rest%%\?*}" ;; esac
  authority="${rest%%/*}"
  [ "$authority" = "$rest" ] || DB_URL_NAME="${rest#*/}"
  DB_URL_USERINFO=""
  case "$authority" in *@*) DB_URL_USERINFO="${authority%@*}" ;; esac
  hostport="${authority##*@}"
  # libpq's default, not ours: a URL without a port reaches 5432.
  DB_URL_PORT="$PRODUCTION_DB_PORT"
  case "$hostport" in
    \[*)
      DB_URL_HOST="${hostport#\[}"
      DB_URL_HOST="${DB_URL_HOST%%\]*}"
      case "$hostport" in *\]:?*) DB_URL_PORT="${hostport##*\]:}" ;; esac
      ;;
    *)
      DB_URL_HOST="${hostport%%:*}"
      case "$hostport" in *:?*) DB_URL_PORT="${hostport##*:}" ;; esac
      ;;
  esac
  while [ -n "$query" ]; do
    param="${query%%&*}"
    case "$query" in *\&*) query="${query#*&}" ;; *) query="" ;; esac
    case "$param" in
      host=*) DB_URL_HOST="${param#host=}" ;;
      port=*) DB_URL_PORT="${param#port=}" ;;
    esac
  done
  [ -n "$DB_URL_HOST" ] || DB_URL_HOST=localhost
}

# Requires dev_db_parse_url first. A socket directory (/...) is local too.
dev_db_is_local() {
  case "$DB_URL_HOST" in
    localhost|127.*|::1|0.0.0.0|/*|%2F*|%2f*) return 0 ;;
    *) return 1 ;;
  esac
}

dev_db_is_production() {
  dev_db_parse_url "${1:-}"
  dev_db_is_local && [ "$DB_URL_PORT" = "$PRODUCTION_DB_PORT" ]
}

dev_db_guard() {
  if [ "$DEV_DB_PROJECT" = "$PRODUCTION_DB_PROJECT" ]; then
    echo "Refusing: MULTICA_DEV_COMPOSE_PROJECT names the production Compose project '$PRODUCTION_DB_PROJECT'." >&2
    return 1
  fi
  if dev_db_is_production "${1:-}"; then
    echo "Refusing: this database URL points at the production PostgreSQL port $PRODUCTION_DB_PORT on this machine." >&2
    echo "Development uses localhost:$DEV_DB_DEFAULT_PORT. Run 'make db-isolate' to move this checkout there." >&2
    return 1
  fi
}

# -p outranks COMPOSE_PROJECT_NAME and any project name in an env file.
dev_db_compose() {
  dev_db_guard "${DATABASE_URL:-}" || return 1
  POSTGRES_PORT="$DB_URL_PORT" docker compose -p "$DEV_DB_PROJECT" -f "$DEV_DB_ROOT/docker-compose.yml" "$@"
}

dev_db_load_env() {
  if [ ! -f "$1" ]; then
    echo "Missing env file: $1" >&2
    echo "Create .env from .env.example, or run 'make worktree-env' and use .env.worktree." >&2
    return 1
  fi
  set -a
  # shellcheck disable=SC1090
  . "$1"
  set +a
  POSTGRES_DB="${POSTGRES_DB:-multica}"
  DATABASE_URL="${DATABASE_URL:-}"
}

dev_db_main() {
  set -euo pipefail
  local command="${1:-}"
  [ $# -eq 0 ] || shift
  case "$command" in
    guard) dev_db_guard "${1:-}" ;;
    # Ignore the checkout's own URL: these two act on the shared dev server.
    up) DATABASE_URL="" dev_db_compose up -d postgres ;;
    down) DATABASE_URL="" dev_db_compose down ;;
    reset)
      dev_db_load_env "${1:-.env}"
      dev_db_guard "$DATABASE_URL"
      dev_db_is_local || { echo "Refusing to reset: DATABASE_URL points at a remote host." >&2; exit 1; }
      dev_db_compose exec -T postgres psql -U "$DEV_DB_USER" -d postgres -v ON_ERROR_STOP=1 \
        -c "DROP DATABASE IF EXISTS \"$POSTGRES_DB\" WITH (FORCE);" \
        -c "CREATE DATABASE \"$POSTGRES_DB\";"
      ;;
    *) echo "usage: dev-db.sh guard [url] | up | down | reset <env-file>" >&2; exit 2 ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then dev_db_main "$@"; fi
