#!/usr/bin/env bash
# Scenario tests for deploy/compose/setup.sh without Docker: stub docker,
# openssl and curl record their command lines and answer from environment
# variables; the tests assert on those command lines, the written .env and
# the script's output.
#
# Usage: bash deploy/test/compose_setup_test.sh [CASE-NAME-SUBSTRING]
set -uo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
compose_dir="$repo/deploy/compose"
filter="${1:-}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
stubs="$work/bin"
mkdir -p "$stubs" "$work/outside"
# A copy without compose.json beside it behaves like "curl ... | bash".
cp "$compose_dir/setup.sh" "$work/outside/setup.sh"

# --- Stubs -------------------------------------------------------------------
# Configuration (all optional):
#   STUB_COMPOSE_VERSION  output of "docker compose version --short" (default: 2.29.1)
#   STUB_RUNNING          running services, space separated (default: app worker postgres redis)
#   STUB_VOLUME           yes: the volume zenitcast_postgres-data exists
#   STUB_DUMP_FAIL        yes: pg_dump fails
#   STUB_PG_START_FAIL    yes: "docker compose up -d --wait postgres" fails
#   STUB_REGISTRY         down: ghcr.io is not reachable
#   STUB_TAGS             tags of the image (default: v0.1.0 v0.2.0 v0.10.0 edge)
#   STUB_NOT_READY        yes: /readyz fails
#   STUB_SETUP            setupRequired of /api/setup/status (default: true)
#   STUB_RAW_MISSING      ref whose files are missing on raw.githubusercontent.com
cat >"$stubs/docker" <<'STUB'
#!/usr/bin/env bash
echo "docker $*" >>"${STUB_LOG:?}"
case "$*" in
  "compose version --short") echo "${STUB_COMPOSE_VERSION:-2.29.1}" ;;
  "compose version") echo "Docker Compose version v${STUB_COMPOSE_VERSION:-2.29.1}" ;;
  "compose ps --status running --services")
    for s in ${STUB_RUNNING-app worker postgres redis}; do echo "$s"; done
    # A started database counts as running from then on.
    ! grep -qF "docker compose up -d --wait postgres" "$STUB_LOG" || echo postgres
    ;;
  "compose up -d --wait postgres")
    [ "${STUB_PG_START_FAIL:-no}" != yes ] || { echo "postgres failed to start" >&2; exit 1; }
    ;;
  "compose ps") printf 'NAME STATUS\nzenitcast-app-1 Up\n' ;;
  "compose exec -T postgres sh -c "*)
    [ "${STUB_DUMP_FAIL:-no}" != yes ] || { echo "pg_dump: error" >&2; exit 1; }
    printf 'PGDMP-test'
    ;;
  "volume ls -q "*)
    [ "${STUB_VOLUME:-no}" = yes ] || exit 0
    proj_filter=""
    for a in "$@"; do
      case "$a" in
        label=com.docker.compose.project=*) proj_filter="${a#label=com.docker.compose.project=}" ;;
      esac
    done
    vol_name="${STUB_VOLUME_NAME:-zenitcast_postgres-data}"
    if [ -z "$proj_filter" ] || [ "${vol_name#"$proj_filter"_}" != "$vol_name" ]; then
      echo "$vol_name"
    fi
    ;;
  "volume inspect "*)
    [ "${STUB_VOLUME:-no}" = yes ] || exit 1
    [ "$3" = "${STUB_VOLUME_NAME:-zenitcast_postgres-data}" ] || exit 1
    ;;
esac
exit 0
STUB
cat >"$stubs/openssl" <<'STUB'
#!/usr/bin/env bash
echo "openssl $*" >>"${STUB_LOG:?}"
n="$(cat "${STUB_LOG}.n" 2>/dev/null || echo 0)"
n=$((n + 1))
echo "$n" >"${STUB_LOG}.n"
case "$*" in
  "rand -base64 32") echo "c3R1Yi1rZXk${n}AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" ;;
  "rand -hex 24") printf 'deadbeef%040d\n' "$n" ;;
  *) exit 1 ;;
esac
STUB
cat >"$stubs/curl" <<'STUB'
#!/usr/bin/env bash
echo "curl $*" >>"${STUB_LOG:?}"
out="" url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -H | --max-time) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
case "$url" in
  https://raw.githubusercontent.com/*)
    ref="${url#https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/}"
    ref="${ref%%/*}"
    [ "$ref" != "${STUB_RAW_MISSING:-}" ] || { echo "curl: (22) 404" >&2; exit 22; }
    cp "${STUB_COMPOSE_DIR:?}/${url##*/}" "$out" || exit 22
    ;;
  https://ghcr.io/token*)
    [ "${STUB_REGISTRY:-up}" != down ] || { echo "curl: (6) Could not resolve host" >&2; exit 6; }
    echo '{"token":"anon-token"}'
    ;;
  https://ghcr.io/v2/*/tags/list*)
    [ "${STUB_REGISTRY:-up}" != down ] || exit 6
    tags=""
    for t in ${STUB_TAGS-v0.1.0 v0.2.0 v0.10.0 edge}; do tags="${tags:+${tags},}\"${t}\""; done
    printf '{"name":"zenit-hosting-de/zenitcast","tags":[%s]}' "$tags"
    ;;
  */readyz)
    [ "${STUB_NOT_READY:-no}" != yes ] || exit 22
    echo ok
    ;;
  */api/setup/status) printf '{"setupRequired":%s}' "${STUB_SETUP:-true}" ;;
  *) exit 22 ;;
esac
exit 0
STUB
chmod +x "$stubs/docker" "$stubs/openssl" "$stubs/curl"

# --- Runner and assertions ---------------------------------------------------
passed=0
failed=0
failed_cases=()
case_name=""
case_ok=true
out=""
status=0
log=""
cwd=""
inst=""

new_cwd() {
  cwd="$work/cwd.$RANDOM$RANDOM"
  mkdir -p "$cwd"
  inst="$cwd/zenitcast"
}

run_timeout() {
  local secs="$1"
  shift
  if command -v timeout >/dev/null 2>&1; then
    timeout "$secs" "$@"
  elif command -v gtimeout >/dev/null 2>&1; then
    gtimeout "$secs" "$@"
  else
    "$@"
  fi
}

# run [ENV=VALUE ...] -- ARGS...: runs the copy without compose.json beside it
# (like curl | bash) in the current case directory.
run() {
  local envs=()
  while [ $# -gt 0 ] && [ "$1" != -- ]; do
    envs+=("$1")
    shift
  done
  [ $# -eq 0 ] || shift
  log="$work/log"
  : >"$log"
  out="$(cd "$cwd" && run_timeout 20 env -u ZENITCAST_DATABASE_URL -u ZENITCAST_REDIS_URL \
    PATH="$stubs:$PATH" STUB_LOG="$log" STUB_COMPOSE_DIR="$compose_dir" \
    ZENITCAST_SETUP_TTY="$work/no-tty" ZENITCAST_SETUP_WAIT=0 \
    ${envs[@]+"${envs[@]}"} bash "$work/outside/setup.sh" "$@" 2>&1)"
  status=$?
}

# answers LINE...: writes an answers file for the tty seam, prints its path.
answers() {
  local f="$work/answers.$RANDOM"
  printf '%s\n' "$@" >"$f"
  printf '%s' "$f"
}

fail() {
  case_ok=false
  echo "  FAIL: $*"
}

begin() {
  case_name="$1"
  case_ok=true
  new_cwd
}

finish() {
  if [ "$case_ok" = true ]; then
    passed=$((passed + 1))
    echo "ok   $case_name"
  else
    failed=$((failed + 1))
    failed_cases+=("$case_name")
    echo "FAIL $case_name"
    echo "  --- output ---"
    printf '%s\n' "$out" | sed 's/^/  | /'
    echo "  --- commands ---"
    sed 's/^/  | /' "$log"
    if [ -f "$inst/.env" ]; then
      echo "  --- .env (settings) ---"
      grep -v '^#' "$inst/.env" | grep . | sed 's/^/  | /'
    fi
  fi
}

mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }
env_val() { sed -n "s/^$2=//p" "$1" | tail -n 1; }

expect_status() { [ "$status" -eq "$1" ] || fail "exit status $status, expected $1"; }
expect_fail() { [ "$status" -ne 0 ] || fail "exit status 0, expected a failure"; }
expect_out() { printf '%s' "$out" | grep -qF -- "$1" || fail "output lacks: $1"; }
expect_no_out() { printf '%s' "$out" | grep -qF -- "$1" && fail "output has: $1"; return 0; }
expect_cmd() { grep -qF -- "$1" "$log" || fail "command not run: $1"; }
expect_no_cmd() { grep -qF -- "$1" "$log" && fail "command run: $1"; return 0; }
# expect_env KEY VALUE: the installation's .env sets KEY to exactly VALUE.
expect_env() {
  local v
  v="$(env_val "$inst/.env" "$1")"
  [ "$v" = "$2" ] || fail ".env $1='$v', expected '$2'"
}
expect_env_set() {
  [ -n "$(env_val "$inst/.env" "$1")" ] || fail ".env $1 is empty"
}
expect_mode() {
  [ -e "$1" ] || { fail "missing: $1"; return 0; }
  [ "$(mode "$1")" = "$2" ] || fail "mode of $1 is $(mode "$1"), expected $2"
}

selected() { [ -z "$filter" ] || case "$1" in *"$filter"*) return 0 ;; *) return 1 ;; esac; }

t() {
  selected "$1" || return 0
  begin "$1"
  "$2"
  finish
}

# --- Cases -------------------------------------------------------------------
case_fresh() {
  run -- --yes
  expect_status 0
  expect_mode "$inst/.env" 600
  for f in compose.json example.env Caddyfile; do
    [ -f "$inst/$f" ] || fail "not downloaded: $f"
  done
  [ -d "$inst/presets" ] || fail "presets directory missing"
  expect_env_set ZENITCAST_ENCRYPTION_KEY
  expect_env_set POSTGRES_PASSWORD
  expect_env_set REDIS_PASSWORD
  expect_env_set ZENITCAST_SETUP_KEY
  expect_env ZENITCAST_VERSION v0.10.0
  expect_env ZENITCAST_PUBLIC_URL http://localhost:8080
  expect_env COMPOSE_FILE compose.json
  expect_env COMPOSE_PROFILES deps
  expect_env ZENITCAST_HTTP_BIND 127.0.0.1
  expect_env ZENITCAST_METRICS_ADDR :9090
  expect_no_out "/metrics is now served"
  expect_cmd "openssl rand -base64 32"
  expect_cmd "openssl rand -hex 24"
  expect_cmd "raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/v0.10.0/deploy/compose/compose.json"
  expect_cmd "docker compose pull"
  expect_cmd "docker compose up -d"
  expect_cmd "http://127.0.0.1:8080/readyz"
  expect_out "http://localhost:8080/setup"
  expect_out "Setup key: $(env_val "$inst/.env" ZENITCAST_SETUP_KEY)"
  expect_out "back up ${inst}/.env"
  expect_out "OAuth platforms need an HTTPS address"
  expect_no_cmd "compose exec"
  [ ! -d "$inst/backups" ] || fail "fresh setup made a backup"
}

case_rerun_keeps_secrets() {
  run -- --yes
  expect_status 0
  local key pw rpw sk
  key="$(env_val "$inst/.env" ZENITCAST_ENCRYPTION_KEY)"
  pw="$(env_val "$inst/.env" POSTGRES_PASSWORD)"
  rpw="$(env_val "$inst/.env" REDIS_PASSWORD)"
  sk="$(env_val "$inst/.env" ZENITCAST_SETUP_KEY)"
  run STUB_TAGS="v0.10.0 v0.11.0" -- --yes
  expect_status 0
  expect_env ZENITCAST_ENCRYPTION_KEY "$key"
  expect_env POSTGRES_PASSWORD "$pw"
  expect_env REDIS_PASSWORD "$rpw"
  expect_env ZENITCAST_SETUP_KEY "$sk"
  expect_env ZENITCAST_VERSION v0.11.0
  expect_mode "$inst/.env" 600
  expect_no_cmd "openssl rand"
  expect_out "v0.10.0 -> v0.11.0"
  expect_cmd "pg_dump"
  expect_cmd "docker compose pull"
  expect_cmd "docker compose up -d"
  # The backup is made before the pull.
  [ "$(grep -n 'pg_dump' "$log" | cut -d: -f1)" -lt "$(grep -n 'compose pull' "$log" | cut -d: -f1)" ] ||
    fail "backup not before pull"
  ls "$inst"/backups/zenitcast-*.dump >/dev/null 2>&1 || fail "no database dump"
  # Downloaded files follow the new version.
  expect_cmd "ZenitCast/v0.11.0/deploy/compose/compose.json"
}

case_rerun_no_downgrade() {
  run -- --yes --version v0.12.0
  run -- --yes
  expect_status 0
  expect_env ZENITCAST_VERSION v0.12.0
  expect_out "Keeping v0.12.0"
}

case_rerun_registry_down_keeps_version() {
  run -- --yes
  run STUB_REGISTRY=down -- --yes
  expect_status 0
  expect_env ZENITCAST_VERSION v0.10.0
  expect_out "keeping version v0.10.0"
}

case_domain() {
  run -- --yes --domain Cast.Example.org
  expect_status 0
  expect_env ZENITCAST_PUBLIC_URL https://cast.example.org
  expect_env ZENITCAST_DOMAIN cast.example.org
  expect_env COMPOSE_PROFILES deps,proxy
  expect_env ZENITCAST_TRUSTED_PROXIES 172.28.83.0/24
  expect_out "https://cast.example.org/setup"
  expect_out "Caddy gets the certificate"
  expect_no_out "OAuth platforms need an HTTPS address"
}

case_domain_on_rerun() {
  run -- --yes
  run -- --yes --domain cast.example.org
  expect_status 0
  expect_env COMPOSE_PROFILES deps,proxy
  expect_env ZENITCAST_PUBLIC_URL https://cast.example.org
  run -- --yes --domain cast.example.org
  expect_env COMPOSE_PROFILES deps,proxy
}

case_invalid_domain() {
  run -- --yes --domain 'bad host'
  expect_fail
  expect_out "invalid --domain"
  [ ! -e "$inst/.env" ] || fail ".env written"
}

case_port() {
  run -- --yes --port 9090
  expect_status 0
  expect_env ZENITCAST_HTTP_PORT 9090
  expect_env ZENITCAST_PUBLIC_URL http://localhost:9090
  expect_cmd "http://127.0.0.1:9090/readyz"
}

case_invalid_port() {
  run -- --yes --port 70000
  expect_fail
  expect_out "invalid --port"
}

case_registry_down_edge() {
  run STUB_REGISTRY=down -- --yes
  expect_status 0
  expect_env ZENITCAST_VERSION edge
  expect_out "NOTICE: no release found"
  expect_cmd "ZenitCast/main/deploy/compose/compose.json"
}

case_no_release_tag_edge() {
  run STUB_TAGS="edge sha-abc" -- --yes
  expect_status 0
  expect_env ZENITCAST_VERSION edge
  expect_out "NOTICE: no release found"
}

case_version_flag() {
  run -- --yes --version 1.2.3
  expect_status 0
  expect_env ZENITCAST_VERSION v1.2.3
  expect_no_cmd "ghcr.io/token"
  expect_cmd "ZenitCast/v1.2.3/deploy/compose/compose.json"
}

case_tag_files_missing_fails() {
  run STUB_RAW_MISSING=v0.10.0 -- --yes
  expect_fail
  expect_out "refusing to mix release v0.10.0 with files from main"
  expect_no_cmd "ZenitCast/main/deploy/compose/compose.json"
  [ ! -e "$inst/.env" ] || fail ".env written"
}

case_compose_too_old() {
  run STUB_COMPOSE_VERSION=2.19.1 -- --yes
  expect_fail
  expect_out "Docker Compose 2.19.1 is too old; 2.20 or newer"
  [ ! -e "$inst/.env" ] || fail ".env written"
  expect_no_cmd "compose up"
}

case_compose_v_prefix_and_new_major() {
  run STUB_COMPOSE_VERSION=v5.7.1 -- --yes
  expect_status 0
}

case_compose_1_rejected() {
  run STUB_COMPOSE_VERSION=1.29.2 -- --yes
  expect_fail
  expect_out "too old"
}

case_backup() {
  run -- --yes
  run -- --backup --dir "$inst"
  expect_status 0
  local dump envcopy
  dump="$(find "$inst/backups" -name 'zenitcast-*.dump' 2>/dev/null | head -n 1)"
  envcopy="$(find "$inst/backups" -name 'zenitcast-*.env' 2>/dev/null | head -n 1)"
  [ -n "$dump" ] || fail "no dump"
  [ -n "$envcopy" ] || fail "no .env copy"
  [ -z "$dump" ] || expect_mode "$dump" 600
  [ -z "$envcopy" ] || expect_mode "$envcopy" 600
  expect_mode "$inst/backups" 700
  [ -z "$dump" ] || [ "$(cat "$dump")" = PGDMP-test ] || fail "dump content"
  [ -z "$envcopy" ] || cmp -s "$envcopy" "$inst/.env" || fail ".env copy differs"
  # shellcheck disable=SC2016 # the stub log holds the literal command
  expect_cmd 'docker compose exec -T postgres sh -c pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc'
  expect_no_cmd "compose up"
}

case_backup_postgres_stopped() {
  run -- --yes
  run STUB_RUNNING="app worker" -- --backup --dir "$inst"
  expect_fail
  expect_out "not running"
}

case_backup_dump_fails() {
  run -- --yes
  run STUB_DUMP_FAIL=yes -- --yes
  expect_fail
  expect_out "database dump failed"
  expect_no_cmd "compose pull"
  ls "$inst"/backups/*.part >/dev/null 2>&1 && fail "partial dump left"
  return 0
}

case_backup_without_install() {
  run -- --backup --dir "$cwd/nothing"
  expect_fail
  expect_out "no ZenitCast installation"
}

case_status() {
  run -- --yes
  run -- --status --dir "$inst"
  expect_status 0
  expect_cmd "docker compose ps"
  expect_out "readyz: ready"
  run STUB_NOT_READY=yes -- --status --dir "$inst"
  expect_fail
  expect_out "NOT ready"
}

case_yes_without_tty() {
  # No terminal (ZENITCAST_SETUP_TTY names a missing file), --yes: no questions.
  run -- --yes
  expect_status 0
  expect_no_out "Continue?"
  expect_no_out "No terminal for questions"
  # Without --yes, the defaults are used as well.
  new_cwd
  run --
  expect_status 0
  expect_out "No terminal for questions"
  expect_env_set ZENITCAST_ENCRYPTION_KEY
}

case_interactive() {
  local a
  a="$(answers "cast.example.org" "n" "y")"
  run ZENITCAST_SETUP_TTY="$a" --
  expect_status 0
  expect_out "Domain (empty: none)"
  expect_out "Continue? [Y/n]"
  expect_env ZENITCAST_PUBLIC_URL https://cast.example.org
  expect_env COMPOSE_PROFILES deps,proxy
}

case_interactive_abort() {
  local a
  a="$(answers "" "8081" "n" "n")"
  run ZENITCAST_SETUP_TTY="$a" --
  expect_status 0
  expect_out "Nothing was changed."
  [ ! -e "$inst/.env" ] || fail ".env written"
  expect_no_cmd "compose up"
}

case_external_db() {
  run ZENITCAST_DATABASE_URL='postgres://u:p@db.internal:5432/zc?sslmode=require' \
    ZENITCAST_REDIS_URL='redis://:p@redis.internal:6379/0' -- --yes --external-db
  expect_status 0
  expect_env COMPOSE_PROFILES ""
  expect_env ZENITCAST_DATABASE_URL 'postgres://u:p@db.internal:5432/zc?sslmode=require'
  expect_env ZENITCAST_REDIS_URL 'redis://:p@redis.internal:6379/0'
  expect_env_set POSTGRES_PASSWORD
  [ -z "$(env_val "$inst/.env" REDIS_PASSWORD)" ] || fail ".env REDIS_PASSWORD should stay empty for external db"
}

case_external_db_needs_urls() {
  run -- --yes --external-db
  expect_fail
  expect_out "--external-db needs ZENITCAST_DATABASE_URL"
}

case_existing_volume_without_env() {
  run STUB_VOLUME=yes -- --yes
  expect_fail
  expect_out "found the database volume zenitcast_postgres-data"
  [ ! -e "$inst/.env" ] || fail ".env written"
  new_cwd
  run COMPOSE_PROJECT_NAME=custom STUB_VOLUME=yes STUB_VOLUME_NAME=custom_postgres-data -- --yes
  expect_fail
  expect_out "found the database volume custom_postgres-data"
  [ ! -e "$inst/.env" ] || fail ".env written"
}

case_old_env_upgraded() {
  # An .env from an earlier example.env: no COMPOSE_* keys, no bind, no password.
  mkdir -p "$inst"
  cp "$compose_dir/compose.json" "$compose_dir/example.env" "$compose_dir/Caddyfile" "$inst/"
  printf 'ZENITCAST_VERSION=v0.1.0\nZENITCAST_ENCRYPTION_KEY=old-key\nZENITCAST_PUBLIC_URL=https://old.example.org\n' >"$inst/.env"
  chmod 644 "$inst/.env"
  run STUB_VOLUME=yes -- --yes
  expect_status 0
  expect_mode "$inst/.env" 600
  expect_env ZENITCAST_ENCRYPTION_KEY old-key
  expect_env POSTGRES_PASSWORD zenitcast
  expect_env_set REDIS_PASSWORD
  expect_env COMPOSE_FILE compose.json
  expect_env COMPOSE_PROFILES deps
  expect_env ZENITCAST_PUBLIC_URL https://old.example.org
  expect_out "published on 127.0.0.1 only"
  expect_env ZENITCAST_METRICS_ADDR :9090
  expect_out "/metrics is now served on port 9090"
  expect_no_cmd "raw.githubusercontent.com"
  # The bundled database is dumped before the update although the old .env
  # had no COMPOSE_PROFILES.
  expect_cmd "docker compose exec -T postgres"
  expect_no_out "External database"
  ls "$inst"/backups/zenitcast-*.dump >/dev/null 2>&1 || fail "no database dump"
  [ "$(grep -n 'pg_dump' "$log" | cut -d: -f1)" -lt "$(grep -n 'compose pull' "$log" | cut -d: -f1)" ] ||
    fail "backup not before pull"
}

case_metrics_opt_out_kept() {
  # An explicit empty ZENITCAST_METRICS_ADDR keeps /metrics on the web port.
  run -- --yes
  sed -i.bak 's/^ZENITCAST_METRICS_ADDR=.*/ZENITCAST_METRICS_ADDR=/' "$inst/.env" && rm -f "$inst/.env.bak"
  run -- --yes
  expect_status 0
  expect_env ZENITCAST_METRICS_ADDR ""
  expect_no_out "/metrics is now served"
}

case_caddy_blocks_metrics() {
  local caddy="$compose_dir/Caddyfile"
  grep -qE '^[[:space:]]*@metrics path /metrics /metrics/\*[[:space:]]*$' "$caddy" || fail "Caddyfile lacks the @metrics matcher"
  grep -qE '^[[:space:]]*respond @metrics 404[[:space:]]*$' "$caddy" || fail "Caddyfile does not answer @metrics with 404"
  local respond proxy
  respond="$(grep -nE 'respond @metrics' "$caddy" | head -n 1 | cut -d: -f1)"
  proxy="$(grep -nE 'reverse_proxy' "$caddy" | head -n 1 | cut -d: -f1)"
  [ -n "$respond" ] && [ -n "$proxy" ] && [ "$respond" -lt "$proxy" ] || fail "respond @metrics must come before reverse_proxy"
  grep -qE '^ZENITCAST_METRICS_ADDR=:9090$' "$compose_dir/example.env" || fail "example.env does not set ZENITCAST_METRICS_ADDR=:9090"
  grep -v 'ZENITCAST_METRICS_ADDR' "$compose_dir/compose.json" | grep -qF '9090' && fail "compose.json publishes the metrics port"
  return 0
}

case_update_starts_stopped_postgres() {
  run -- --yes
  run STUB_RUNNING="" -- --yes
  expect_status 0
  expect_cmd "docker compose up -d --wait postgres"
  expect_cmd "docker compose exec -T postgres"
  ls "$inst"/backups/zenitcast-*.dump >/dev/null 2>&1 || fail "no database dump"
  [ "$(grep -n 'pg_dump' "$log" | cut -d: -f1)" -lt "$(grep -n 'compose pull' "$log" | cut -d: -f1)" ] ||
    fail "backup not before pull"
  # The database does not start: no update without a dump.
  run STUB_RUNNING="" STUB_PG_START_FAIL=yes -- --yes
  expect_fail
  expect_out "could not start the bundled PostgreSQL"
  expect_no_cmd "compose pull"
}

case_domain_without_caddy() {
  # A checkout without a Caddyfile: --domain stops before changing .env.
  mkdir -p "$inst"
  cp "$compose_dir/compose.json" "$compose_dir/example.env" "$inst/"
  run -- --yes --dir "$inst"
  expect_status 0
  run -- --yes --dir "$inst" --domain cast.example.org
  expect_fail
  expect_out "needs the Caddyfile"
  expect_env ZENITCAST_PUBLIC_URL http://localhost:8080
  expect_env COMPOSE_PROFILES deps
  expect_no_cmd "compose pull"
}

case_checkout_no_download() {
  # Run from a directory that already holds the compose files (a checkout).
  mkdir -p "$inst"
  cp "$compose_dir/compose.json" "$compose_dir/example.env" "$compose_dir/Caddyfile" "$inst/"
  run -- --yes --dir "$inst"
  expect_status 0
  expect_no_cmd "raw.githubusercontent.com"
  [ ! -e "$inst/.setup-ref" ] || fail ".setup-ref written in a checkout"
}

case_not_ready() {
  run STUB_NOT_READY=yes -- --yes
  expect_fail
  expect_out "did not become ready"
}

case_setup_done() {
  run -- --yes
  run STUB_SETUP=false -- --yes
  expect_status 0
  expect_out "Log in at: http://localhost:8080"
  expect_no_out "Setup key:"
}

case_unknown_option() {
  run -- --nope
  expect_fail
  expect_out "unknown option --nope"
}

case_status_rejects_setup_options() {
  run -- --status --domain x.example.org
  expect_fail
  expect_out "--status takes only --dir"
}

case_help() {
  run -- --help
  expect_status 0
  expect_out "Usage: setup.sh [options]"
}

t "fresh setup creates .env with secrets" case_fresh
t "re-run keeps secrets and updates" case_rerun_keeps_secrets
t "re-run does not downgrade" case_rerun_no_downgrade
t "re-run keeps version when registry is down" case_rerun_registry_down_keeps_version
t "--domain sets https, proxy profile, trusted proxies" case_domain
t "--domain on re-run" case_domain_on_rerun
t "invalid --domain is rejected" case_invalid_domain
t "--port" case_port
t "invalid --port is rejected" case_invalid_port
t "registry unreachable falls back to edge" case_registry_down_edge
t "no release tag falls back to edge" case_no_release_tag_edge
t "--version pins the tag" case_version_flag
t "missing tag files fail instead of mixing main" case_tag_files_missing_fails
t "Compose older than 2.20 is rejected" case_compose_too_old
t "Compose v-prefixed and newer major accepted" case_compose_v_prefix_and_new_major
t "Compose v1 is rejected" case_compose_1_rejected
t "--backup writes dump and .env with mode 600" case_backup
t "--backup with stopped PostgreSQL fails" case_backup_postgres_stopped
t "failed dump aborts the update" case_backup_dump_fails
t "--backup without installation fails" case_backup_without_install
t "--status" case_status
t "--yes without a TTY" case_yes_without_tty
t "interactive answers" case_interactive
t "interactive abort changes nothing" case_interactive_abort
t "--external-db" case_external_db
t "--external-db needs URLs" case_external_db_needs_urls
t "existing volume without .env is refused" case_existing_volume_without_env
t "old .env is completed, secrets kept" case_old_env_upgraded
t "checkout files are not downloaded" case_checkout_no_download
t "update starts a stopped PostgreSQL for the dump" case_update_starts_stopped_postgres
t "explicit empty metrics address is kept" case_metrics_opt_out_kept
t "Caddyfile blocks /metrics, metrics port stays internal" case_caddy_blocks_metrics
t "--domain without Caddyfile leaves .env alone" case_domain_without_caddy
t "app not ready fails" case_not_ready
t "setup already done" case_setup_done
t "unknown option" case_unknown_option
t "--status rejects setup options" case_status_rejects_setup_options
t "--help" case_help

echo
echo "passed: $passed, failed: $failed"
if [ "$failed" -gt 0 ]; then
  printf '  %s\n' "${failed_cases[@]}"
  exit 1
fi
