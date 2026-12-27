#!/usr/bin/env bash
# No dev command may reach the production PostgreSQL. Docker is a stub that logs
# its arguments, so running this touches no container.
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

fail() { echo "FAIL: $*" >&2; [ ! -f "$tmp_dir/out" ] || sed 's/^/  /' "$tmp_dir/out" >&2; exit 1; }

unset DATABASE_URL POSTGRES_DB POSTGRES_USER POSTGRES_PASSWORD POSTGRES_PORT MULTICA_DEV_COMPOSE_PROJECT
mkdir -p "$tmp_dir/bin"
export DOCKER_LOG="$tmp_dir/docker.log"
cat > "$tmp_dir/bin/docker" <<'STUB'
#!/usr/bin/env bash
printf 'port=%s %s\n' "${POSTGRES_PORT:-}" "$*" >> "$DOCKER_LOG"
case "$*" in *"SELECT 1 FROM pg_database"*) echo 1 ;; esac
STUB
# Any recipe that gets past the guard would run this instead of the real thing.
printf '#!/usr/bin/env bash\nprintf "go %%s\\n" "$*" >> "$DOCKER_LOG"\n' > "$tmp_dir/bin/go"
printf '#!/usr/bin/env bash\nprintf "pnpm %%s\\n" "$*" >> "$DOCKER_LOG"\n' > "$tmp_dir/bin/pnpm"
chmod +x "$tmp_dir/bin/"*
export PATH="$tmp_dir/bin:$PATH"

guard() { bash "$root_dir/scripts/dev-db.sh" guard "$1" > "$tmp_dir/out" 2>&1; }

for url in \
  'postgres://multica:multica@localhost:5432/multica?sslmode=disable' \
  'postgres://multica:p%40ss@127.0.0.1:5432/multica_dev_109' \
  'postgres://multica:multica@localhost/multica' \
  'postgres://multica:multica@[::1]:5432/multica' \
  'postgres://multica:multica@localhost:15432/multica?port=5432' \
  'postgres:///multica?host=/var/run/postgresql' \
  'host=localhost port=5432 dbname=multica' \
  'host=127.0.0.1 dbname=multica'; do
  if guard "$url"; then fail "guard accepted production URL: $url"; fi
done
for url in \
  '' \
  'postgres://multica:multica@localhost:15432/multica?sslmode=disable' \
  'postgres://multica:multica@[::1]:15432/multica' \
  'postgres://u:p@db.example.com:5432/app' \
  'host=localhost port=15432 dbname=multica'; do
  guard "$url" || fail "guard refused a development URL: $url"
done
if MULTICA_DEV_COMPOSE_PROJECT=multica guard ''; then fail "guard accepted the production Compose project"; fi

write_env() { # file port user password
  cat > "$1" <<EOF
POSTGRES_DB=multica_probe_1
POSTGRES_USER=$3
POSTGRES_PASSWORD=$4
POSTGRES_PORT=$2
DATABASE_URL=postgres://$3:$4@localhost:$2/multica_probe_1?sslmode=disable
EOF
}
dev_env="$tmp_dir/dev.env"; write_env "$dev_env" 15432 multica multica
prod_env="$tmp_dir/prod.env"; write_env "$prod_env" 5432 multica multica
other_login="$tmp_dir/login.env"; write_env "$other_login" 15432 multica something-else

# Every make target that needs a database must stop before running anything.
for target in setup start server api-dev test check migrate-up migrate-down db-reset db-drop; do
  : > "$DOCKER_LOG"
  if printf 'y\n' | make --no-print-directory -C "$root_dir" "$target" ENV_FILE="$prod_env" > "$tmp_dir/out" 2>&1; then
    fail "make $target accepted an env file on the production port"
  fi
  # `setup` installs dependencies first; that is harmless.
  if grep -v '^pnpm install' "$DOCKER_LOG" | grep -q .; then
    fail "make $target ran a command against production: $(cat "$DOCKER_LOG")"
  fi
  grep -q "production PostgreSQL port" "$tmp_dir/out" || fail "make $target failed without saying why"
done
: > "$DOCKER_LOG"
if make --no-print-directory -C "$root_dir" migrate-up ENV_FILE="$dev_env" \
  DATABASE_URL=postgres://multica:multica@localhost:5432/multica > "$tmp_dir/out" 2>&1; then
  fail "make migrate-up accepted a production DATABASE_URL on the command line"
fi
[ ! -s "$DOCKER_LOG" ] || fail "make migrate-up ran before checking the overridden DATABASE_URL"

# Allowed commands name the development project and port, whatever the env says.
expect_dev() {
  [ -s "$DOCKER_LOG" ] || fail "$1 never called docker"
  if grep -v '^port=15432 compose -p multica-dev ' "$DOCKER_LOG" | grep -v '^go ' | grep -q .; then
    fail "$1 left the development project: $(cat "$DOCKER_LOG")"
  fi
}
for target in db-up db-down; do
  for env in "$dev_env" "$prod_env"; do
    : > "$DOCKER_LOG"
    COMPOSE_PROJECT_NAME=multica make --no-print-directory -C "$root_dir" "$target" ENV_FILE="$env" > "$tmp_dir/out" 2>&1 \
      || fail "make $target failed"
    expect_dev "make $target"
  done
done
for target in migrate-up migrate-down db-reset db-drop; do
  : > "$DOCKER_LOG"
  printf 'y\n' | COMPOSE_PROJECT_NAME=multica make --no-print-directory -C "$root_dir" "$target" ENV_FILE="$dev_env" > "$tmp_dir/out" 2>&1 \
    || fail "make $target failed on a development env file"
  expect_dev "make $target"
done

# A mismatched password is an env-file error. "Fixing" it with ALTER ROLE is how
# production was locked out.
: > "$DOCKER_LOG"
if bash "$root_dir/scripts/ensure-postgres.sh" "$other_login" > "$tmp_dir/out" 2>&1; then
  fail "ensure-postgres accepted a login the shared server does not have"
fi
[ ! -s "$DOCKER_LOG" ] || fail "ensure-postgres called docker before checking the login"
grep -q "make db-isolate" "$tmp_dir/out" || fail "the login error does not say how to fix it"

# New worktrees start isolated.
(cd "$tmp_dir" && bash "$root_dir/scripts/init-worktree-env.sh" "$tmp_dir/new.env" > /dev/null)
bash "$root_dir/scripts/ensure-postgres.sh" "$tmp_dir/new.env" > "$tmp_dir/out" 2>&1 \
  || fail "a freshly generated worktree env file was refused"

# isolate moves an existing registration and its env file, and keeps a copy.
checkout="$tmp_dir/checkout"; mkdir -p "$checkout/scripts" "$tmp_dir/dev/envs/probe-1"
cp "$root_dir/scripts/local-env.sh" "$checkout/scripts/"
write_env "$checkout/.env" 5432 multica 'old|pass&word'
sed -i.orig "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD='old|pass\&word'/; s/^DATABASE_URL=.*/DATABASE_URL='postgres:\/\/multica:x@localhost:5432\/multica_probe_1'/" "$checkout/.env"
printf 'UNRELATED=keep-me\n' >> "$checkout/.env"
cat > "$tmp_dir/dev/envs/probe-1/manifest.env" <<EOF
NAME=probe-1
DIR=$checkout
CREATED_AT=2026-01-01T00:00:00Z
OWNER=human
TTL_HOURS=0
ENV_FILE=.env
OFFSET=1
BACKEND_PORT=18081
FRONTEND_PORT=13001
DB_NAME=multica_probe_1
DATABASE_URL=postgres://multica:x@localhost:5432/multica_probe_1
PROFILE=dev-probe-1
EOF
: > "$DOCKER_LOG"
dev() { MULTICA_DEV_HOME="$tmp_dir/dev" MULTICA_DEV_WORKSPACES_PARENT="$tmp_dir" MULTICA_DEV_PROFILES_HOME="$tmp_dir/profiles" \
  MULTICA_DEV_DESKTOP_APP_DATA="$tmp_dir/app" bash "$root_dir/scripts/dev-env.sh" "$@" > "$tmp_dir/out" 2>&1; }
if dev destroy probe-1 --yes; then fail "destroy claimed success for a database on the production port"; fi
if dev exec probe-1 -- true; then fail "exec handed out a production DATABASE_URL"; fi
[ ! -s "$DOCKER_LOG" ] || fail "destroy or exec called docker for a production environment"
dev isolate probe-1 || fail "isolate failed"
[ ! -s "$DOCKER_LOG" ] || fail "isolate called docker"
grep -q '^DATABASE_URL=postgres://multica:multica@localhost:15432/multica_probe_1?sslmode=disable$' "$checkout/.env" || fail "isolate did not rewrite DATABASE_URL"
grep -q '^POSTGRES_PORT=15432$' "$checkout/.env" || fail "isolate did not rewrite POSTGRES_PORT"
grep -q '^UNRELATED=keep-me$' "$checkout/.env" || fail "isolate dropped an unrelated setting"
grep -q 'localhost:5432' "$checkout/.env.pre-isolate" || fail "isolate did not keep the previous env file"
dev exec probe-1 -- sh -c 'case "$DATABASE_URL" in *:15432/*) ;; *) exit 1 ;; esac' || fail "the manifest still points at production"
dev isolate probe-1 || fail "isolate is not idempotent"
grep -q 'localhost:5432' "$checkout/.env.pre-isolate" || fail "a second isolate overwrote the backup"

# The two stacks must not share a project name, or Compose merges them again.
grep -q '^name: multica-dev$' "$root_dir/docker-compose.yml" || fail "docker-compose.yml is not the multica-dev project"
grep -q '^name: multica$' "$root_dir/docker-compose.selfhost.yml" || fail "the production project was renamed; update PRODUCTION_DB_PROJECT"

echo "✓ dev commands cannot reach the production PostgreSQL"
