#!/usr/bin/env bash
# Sets up or updates ZenitCast on a single host with Docker Compose, in one
# command and without a checkout:
#
#   curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/compose/setup.sh | bash
#
# It downloads compose.json, example.env and the Caddyfile when they are not
# there yet, creates .env (mode 600) with generated secrets (encryption key,
# PostgreSQL password, setup key), pins the newest release, starts the stack
# and prints the address and the setup key for the first admin account.
# The web UI is published on 127.0.0.1 only; --domain adds the Caddy HTTPS
# proxy (Let's Encrypt).
#
# Run it again to update: it backs up the database and .env first, then pulls
# the newest release and restarts. Secrets in .env are never replaced.
#
# Usage: setup.sh [options]   (see --help)
set -euo pipefail

# The whole script is one compound command: bash reads it completely before
# running anything, so "curl ... | bash" never runs a truncated download and no
# command can swallow the rest of the script from stdin.
{

repo_slug=Zenit-Hosting-de/ZenitCast
raw_base="https://raw.githubusercontent.com/${repo_slug}"
image_path=zenit-hosting-de/zenitcast
default_subnet=172.28.83.0/24
min_compose_major=2
min_compose_minor=20

domain=""
port=""
version=""
external_db=false
dir=""
assume_yes=false
action=setup

usage() {
  cat <<EOF
Set up or update ZenitCast with Docker Compose on this host.

Usage: setup.sh [options]
       setup.sh --status [--dir DIR]
       setup.sh --backup [--dir DIR]

Without options and with a terminal, the script asks a few questions (Enter
accepts the default shown in [brackets]). Options answer them in advance;
--yes asks nothing and uses defaults for the rest. Run it again to update.

Options:
  --domain HOST     serve https://HOST through the bundled Caddy proxy (profile
                    "proxy", Let's Encrypt). HOST must resolve to this host and
                    ports 80 and 443 must be reachable from the internet
  --port N          host port of the web UI on 127.0.0.1 (default: 8080)
  --version TAG     image tag, e.g. v1.2.3 or edge (default: the newest release
                    on ghcr.io, else edge)
  --external-db     use existing PostgreSQL and Redis instead of the bundled ones;
                    the URLs are asked, or taken from ZENITCAST_DATABASE_URL and
                    ZENITCAST_REDIS_URL in the environment
  --dir DIR         installation directory (default: the directory of this
                    script if it holds compose.json, else the current directory
                    if it does, else ./zenitcast)
  -y, --yes         ask nothing, use options and defaults
  -h, --help        show this help

Other actions:
  --status          show the containers and whether the app is ready
  --backup          dump the bundled PostgreSQL to backups/zenitcast-DATE.dump and
                    copy .env next to it (both mode 600)

Environment:
  ZENITCAST_SETUP_TTY   file the answers are read from (default: /dev/tty)
  ZENITCAST_SETUP_WAIT  seconds to wait for the app to become ready (default: 180)

Examples:
  curl -fsSL ${raw_base}/main/deploy/compose/setup.sh | bash
  curl -fsSL ${raw_base}/main/deploy/compose/setup.sh | bash -s -- --domain cast.example.org --yes
  ./setup.sh --status
  ./setup.sh --backup
EOF
}

die() {
  echo "error: $*" >&2
  exit 1
}

warn() {
  echo "warning: $*" >&2
}

need_value() {
  if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then
    die "$1 needs a value (see --help)"
  fi
}

while [ $# -gt 0 ]; do
  opt="$1"
  case "$opt" in
    --*=*)
      set -- "${opt%%=*}" "${opt#*=}" "${@:2}"
      continue
      ;;
  esac
  case "$opt" in
    -h | --help)
      usage
      exit 0
      ;;
    -y | --yes | --non-interactive)
      assume_yes=true
      shift
      continue
      ;;
    --external-db)
      external_db=true
      shift
      continue
      ;;
    --status | --backup)
      [ "$action" = setup ] || [ "$action" = "${opt#--}" ] || die "use either --status or --backup"
      action="${opt#--}"
      shift
      continue
      ;;
    --domain | --port | --version | --dir) need_value "$opt" "${2:-}" ;;
    *) die "unknown option $opt (see --help)" ;;
  esac
  case "$opt" in
    --domain) domain="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')" ;;
    --port) port="$2" ;;
    --version) version="$2" ;;
    --dir) dir="$2" ;;
  esac
  shift 2
done

valid_domain() {
  printf '%s' "$1" | grep -Eq '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'
}
valid_port() {
  case "$1" in '' | *[!0-9]*) return 1 ;; esac
  [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}
# Plain URLs only: they end up in .env unquoted.
valid_url() {
  case "$1" in
    *[[:space:]\"\'\`\$\\]*) return 1 ;;
    postgres://* | postgresql://* | redis://* | rediss://*) return 0 ;;
  esac
  return 1
}

[ -z "$domain" ] || valid_domain "$domain" || die "invalid --domain: $domain"
[ -z "$port" ] || valid_port "$port" || die "invalid --port: $port"
if [ -n "$version" ]; then
  case "$version" in [0-9]*) version="v${version}" ;; esac
  printf '%s' "$version" | grep -Eq '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$' || die "invalid --version: $version"
fi
if [ "$action" != setup ] && { [ -n "$domain$port$version" ] || [ "$external_db" = true ]; }; then
  die "--${action} takes only --dir"
fi

# --- Requirements --------------------------------------------------------------
command -v docker >/dev/null 2>&1 || die "docker not found; install Docker Engine with the Compose plugin first"
compose_version="$(docker compose version --short 2>/dev/null)" ||
  die "the Docker Compose plugin (docker compose) is missing; install Compose ${min_compose_major}.${min_compose_minor} or newer"
compose_version="${compose_version#v}"
cv_major="${compose_version%%.*}"
cv_rest="${compose_version#*.}"
cv_minor="${cv_rest%%.*}"
case "${cv_major}${cv_minor}" in
  '' | *[!0-9]*) die "cannot read the Docker Compose version: ${compose_version}" ;;
esac
if [ "$cv_major" -lt "$min_compose_major" ] ||
  { [ "$cv_major" -eq "$min_compose_major" ] && [ "$cv_minor" -lt "$min_compose_minor" ]; }; then
  die "Docker Compose ${compose_version} is too old; ${min_compose_major}.${min_compose_minor} or newer is needed"
fi
command -v curl >/dev/null 2>&1 || die "curl not found"
if [ "$action" = setup ]; then
  command -v openssl >/dev/null 2>&1 || die "openssl not found (needed to generate the secrets)"
fi

# --- Directory -----------------------------------------------------------------
if [ -z "$dir" ]; then
  src="${BASH_SOURCE[0]:-}"
  if [ -n "$src" ] && [ -f "$src" ] && [ -f "$(dirname "$src")/compose.json" ]; then
    dir="$(dirname "$src")"
  elif [ -f compose.json ]; then
    dir=.
  else
    dir=zenitcast
  fi
fi
if [ "$action" = setup ]; then
  mkdir -p "$dir"
elif [ ! -f "$dir/.env" ]; then
  die "no ZenitCast installation in $dir (.env missing); use --dir"
fi
cd "$dir"
dir="$PWD"

# --- .env helpers --------------------------------------------------------------
env_get() {
  [ -f .env ] || return 0
  sed -n "s/^$1=//p" .env | tail -n 1 | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'\$/\1/"
}
env_has() { [ -f .env ] && grep -q "^$1=" .env; }
# env_set KEY VALUE: replaces KEY=... (or the commented example "# KEY=...")
# in place, else appends it. The file stays mode 600.
env_set() {
  local tmp
  tmp="$(mktemp .env.XXXXXX)"
  K="$1" V="$2" awk '
    BEGIN { k = ENVIRON["K"]; v = ENVIRON["V"]; done = 0 }
    index($0, k "=") == 1 { if (!done) { print k "=" v; done = 1 }; next }
    !done && $0 ~ ("^# *" k "=") { print k "=" v; done = 1; next }
    { print }
    END { if (!done) print k "=" v }
  ' .env >"$tmp"
  chmod 600 "$tmp"
  mv "$tmp" .env
}
profile_on() {
  case ",$(env_get COMPOSE_PROFILES)," in *",$1,"*) return 0 ;; esac
  return 1
}
profile_add() {
  local p
  p="$(env_get COMPOSE_PROFILES)"
  profile_on "$1" || env_set COMPOSE_PROFILES "${p:+${p},}$1"
}
profile_remove() {
  local p
  p="$(printf ',%s,' "$(env_get COMPOSE_PROFILES)" | sed "s/,$1,/,/g; s/^,//; s/,\$//")"
  env_set COMPOSE_PROFILES "$p"
}

# --- App status ----------------------------------------------------------------
app_base() {
  local bind
  bind="$(env_get ZENITCAST_HTTP_BIND)"
  case "$bind" in '' | 0.0.0.0 | '::' | '[::]') bind=127.0.0.1 ;; esac
  case "$bind" in *:*) bind="[${bind#[}" && bind="${bind%]}]" ;; esac
  printf 'http://%s:%s' "$bind" "$(env_get ZENITCAST_HTTP_PORT | grep . || echo 8080)"
}
app_ready() { curl -fsS --max-time 5 "$(app_base)/readyz" >/dev/null 2>&1; }
wait_ready() {
  local deadline=$((SECONDS + ${ZENITCAST_SETUP_WAIT:-180}))
  while :; do
    app_ready && return 0
    [ "$SECONDS" -lt "$deadline" ] || return 1
    sleep 3
  done
}

show_status() {
  echo "ZenitCast in ${dir}"
  echo "  version: $(env_get ZENITCAST_VERSION)"
  echo "  address: $(env_get ZENITCAST_PUBLIC_URL)"
  echo
  docker compose ps
  echo
  if app_ready; then
    echo "readyz: ready ($(app_base)/readyz)"
  else
    echo "readyz: NOT ready ($(app_base)/readyz); see: docker compose logs app"
    return 1
  fi
}

# --- Backup --------------------------------------------------------------------
postgres_running() {
  docker compose ps --status running --services 2>/dev/null | grep -qx postgres
}
# backup [strict]: copies .env and, with the bundled PostgreSQL running, dumps
# the database into ./backups. strict: a stopped PostgreSQL is an error.
backup() {
  local stamp base
  stamp="$(date +%Y-%m-%d-%H%M%S)"
  (umask 077 && mkdir -p backups)
  chmod 700 backups
  base="backups/zenitcast-${stamp}"
  (umask 077 && cp .env "${base}.env")
  chmod 600 "${base}.env"
  echo "Saved .env to ${dir}/${base}.env"
  if ! profile_on deps; then
    echo "External database: back it up with your own tools (pg_dump -Fc)."
    return 0
  fi
  if ! postgres_running; then
    [ "${1:-}" != strict ] || die "the bundled PostgreSQL is not running; start it with: docker compose up -d postgres"
    warn "the bundled PostgreSQL is not running; no database dump made"
    return 0
  fi
  # shellcheck disable=SC2016 # expanded inside the container
  if ! (umask 077 && docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"${base}.dump.part"); then
    rm -f "${base}.dump.part"
    die "database dump failed; nothing was changed"
  fi
  chmod 600 "${base}.dump.part"
  mv "${base}.dump.part" "${base}.dump"
  echo "Saved the database to ${dir}/${base}.dump (restore: see docs/DEPLOYMENT.md)"
}

case "$action" in
  status)
    show_status
    exit $?
    ;;
  backup)
    backup strict
    exit 0
    ;;
esac

# --- Questions -----------------------------------------------------------------
# Answers are read from the terminal (fd 3), also when the script itself comes
# from a pipe (curl ... | bash). ZENITCAST_SETUP_TTY names another file.
interactive=false
tty_file="${ZENITCAST_SETUP_TTY:-/dev/tty}"
if [ "$assume_yes" = false ] && { exec 3<"$tty_file"; } 2>/dev/null; then
  interactive=true
fi
echo_answers=false
[ "$interactive" = false ] || [ -t 3 ] || echo_answers=true
if [ "$assume_yes" = false ] && [ "$interactive" = false ]; then
  echo "No terminal for questions: using options and defaults (as with --yes)."
fi

# ask VAR QUESTION [DEFAULT]: Enter keeps DEFAULT.
ask() {
  local _q="$2" _def="${3:-}" _a=""
  if [ -n "$_def" ]; then printf '%s [%s]: ' "$_q" "$_def"; else printf '%s: ' "$_q"; fi
  if ! IFS= read -r _a <&3; then
    if [ -z "$_a" ]; then
      echo
      die "no answer (input closed); use --yes to set up without questions"
    fi
  fi
  _a="$(printf '%s' "$_a" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')"
  [ "$echo_answers" = false ] || echo "$_a"
  [ -n "$_a" ] || _a="$_def"
  printf -v "$1" '%s' "$_a"
}

# ask_yn QUESTION Y|N: succeeds for yes.
ask_yn() {
  local _yn _hint=y/N
  [ "$2" = Y ] && _hint=Y/n
  while :; do
    ask _yn "$1 [${_hint}]" ""
    [ -n "$_yn" ] || _yn="$2"
    case "$_yn" in
      [Yy] | [Yy][Ee][Ss] | [Jj] | [Jj][Aa]) return 0 ;;
      [Nn] | [Nn][Oo] | [Nn][Ee][Ii][Nn]) return 1 ;;
    esac
    echo "  please answer y or n"
  done
}

# --- Version -------------------------------------------------------------------
# Newest vX.Y.Z tag of the image on ghcr.io (anonymous pull token).
newest_release() {
  local token tags
  token="$(curl -fsS --max-time 10 "https://ghcr.io/token?scope=repository:${image_path}:pull" 2>/dev/null |
    sed -n 's/.*"token" *: *"\([^"]*\)".*/\1/p')" || return 1
  [ -n "$token" ] || return 1
  tags="$(curl -fsS --max-time 15 -H "Authorization: Bearer ${token}" \
    "https://ghcr.io/v2/${image_path}/tags/list?n=10000" 2>/dev/null)" || return 1
  tags="$(printf '%s' "$tags" | grep -oE '"v[0-9]+\.[0-9]+\.[0-9]+"' | tr -d '"' | sed 's/^v//' |
    sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" || return 1
  [ -n "$tags" ] || return 1
  printf 'v%s' "$tags"
}

# semver_gt A B: succeeds if release A (vX.Y.Z) is newer than release B.
semver_gt() {
  local a="${1#v}" b="${2#v}"
  [ "$a" != "$b" ] && [ "$(printf '%s\n%s\n' "$a" "$b" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" = "$a" ]
}
is_release() { printf '%s' "$1" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; }

fresh=true
[ ! -f .env ] || fresh=false
current_version="$(env_get ZENITCAST_VERSION)"

compose_project() {
  local p
  p="${COMPOSE_PROJECT_NAME:-$(env_get COMPOSE_PROJECT_NAME)}"
  if [ -z "$p" ] && [ -f compose.json ]; then
    p="$(sed -n 's/^[[:space:]]*"name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' compose.json | head -n 1)"
  fi
  printf '%s' "${p:-zenitcast}"
}
postgres_volume_name() {
  local project found
  project="$(compose_project)"
  found="$(docker volume ls -q --filter "label=com.docker.compose.project=${project}" --filter "label=com.docker.compose.volume=postgres-data" 2>/dev/null | head -n 1 || true)"
  if [ -n "$found" ]; then
    printf '%s' "$found"
    return 0
  fi
  if docker volume inspect "${project}_postgres-data" >/dev/null 2>&1; then
    printf '%s' "${project}_postgres-data"
    return 0
  fi
  return 1
}

# A new .env next to an existing database volume would get a new encryption
# key and password that do not match the stored data.
if [ "$fresh" = true ] && [ "$external_db" = false ] &&
  pg_vol="$(postgres_volume_name)"; then
  proj="$(compose_project)"
  die "found the database volume ${pg_vol} of an earlier installation, but no .env in ${dir}.
       Restore the backed-up .env into ${dir} and run this script again (it then updates),
       or, to start from scratch and LOSE ALL DATA: docker volume rm ${pg_vol} ${proj}_redis-data ${proj}_zenitcast-data"
fi

if [ -z "$version" ]; then
  echo "Looking up the newest release on ghcr.io ..."
  if version="$(newest_release)"; then
    if [ "$fresh" = false ] && is_release "$current_version" && semver_gt "$current_version" "$version"; then
      echo "Keeping ${current_version} (newer than the newest release ${version})."
      version="$current_version"
    fi
  elif [ "$fresh" = false ] && [ -n "$current_version" ]; then
    warn "cannot reach ghcr.io; keeping version ${current_version}"
    version="$current_version"
  else
    version=edge
    echo
    echo "NOTICE: no release found on ghcr.io (no vX.Y.Z tag, or the registry is not"
    echo "        reachable). Using the development image 'edge', which changes with"
    echo "        every commit. Pin a release later with: setup.sh --version vX.Y.Z"
    echo
  fi
fi

# Files come from the release tag; edge and other tags use the main branch.
ref=main
case "$version" in v[0-9]*.[0-9]*.[0-9]*) ref="$version" ;; esac

# --- Fresh setup: questions ----------------------------------------------------
existing_domain="$(env_get ZENITCAST_DOMAIN)"
db_url="${ZENITCAST_DATABASE_URL:-}"
redis_url="${ZENITCAST_REDIS_URL:-}"
if [ "$fresh" = true ] && [ "$interactive" = true ]; then
  echo
  echo "ZenitCast setup in ${dir}"
  if [ -z "$domain" ] && [ -z "$port" ]; then
    echo
    echo "With a domain, Caddy serves the web UI over HTTPS (Let's Encrypt); the DNS"
    echo "name must point to this host and ports 80 and 443 must be open. Without a"
    echo "domain, the web UI is only reachable on this host (http://localhost)."
    while :; do
      ask domain "Domain (empty: none)" ""
      domain="$(printf '%s' "$domain" | tr '[:upper:]' '[:lower:]')"
      [ -z "$domain" ] || valid_domain "$domain" && break
      echo "  not a valid host name"
    done
  fi
  if [ -z "$domain" ] && [ -z "$port" ]; then
    while :; do
      ask port "Port of the web UI on 127.0.0.1" 8080
      valid_port "$port" && break
      echo "  please enter a number between 1 and 65535"
    done
  fi
  if [ "$external_db" = false ] && ask_yn "Use existing PostgreSQL and Redis servers instead of the bundled ones?" N; then
    external_db=true
  fi
fi

if [ "$external_db" = true ]; then
  [ -n "$db_url" ] || db_url="$(env_get ZENITCAST_DATABASE_URL)"
  [ -n "$redis_url" ] || redis_url="$(env_get ZENITCAST_REDIS_URL)"
  if [ "$interactive" = true ]; then
    while [ -z "$db_url" ] || ! valid_url "$db_url"; do
      ask db_url "PostgreSQL URL (postgres://user:pass@host:5432/db?sslmode=require)" "$db_url"
    done
    while [ -z "$redis_url" ] || ! valid_url "$redis_url"; do
      ask redis_url "Redis URL (redis://:pass@host:6379/0)" "$redis_url"
    done
  fi
  [ -n "$db_url" ] && [ -n "$redis_url" ] ||
    die "--external-db needs ZENITCAST_DATABASE_URL and ZENITCAST_REDIS_URL (in the environment or in .env)"
  valid_url "$db_url" || die "invalid ZENITCAST_DATABASE_URL (postgres://...; no spaces or quotes)"
  valid_url "$redis_url" || die "invalid ZENITCAST_REDIS_URL (redis://...; no spaces or quotes)"
fi

# --- .env completion -----------------------------------------------------------
generated=""
# metrics_moved: complete_env added ZENITCAST_METRICS_ADDR to an existing .env.
metrics_moved=false
# complete_env: settings that older .env files lack. COMPOSE_FILE and
# COMPOSE_PROFILES make plain "docker compose" commands (and the backup) find
# compose.json and the bundled database; POSTGRES_PASSWORD is required by
# compose.json. Only missing or empty values are set.
complete_env() {
  if ! env_has COMPOSE_FILE; then
    env_set COMPOSE_FILE compose.json
  fi
  if ! env_has COMPOSE_PROFILES; then
    if [ -n "$(env_get ZENITCAST_DATABASE_URL)" ]; then
      env_set COMPOSE_PROFILES ""
    else
      env_set COMPOSE_PROFILES deps
    fi
  fi
  if ! env_has ZENITCAST_METRICS_ADDR; then
    # /metrics moves off the web port to its own address, which compose.json
    # does not publish: only the compose network can scrape it. An explicit
    # empty value in .env keeps /metrics on the web port.
    env_set ZENITCAST_METRICS_ADDR ":9090"
    metrics_moved=true
  fi
  if [ -z "$(env_get POSTGRES_PASSWORD)" ]; then
    if postgres_volume_name >/dev/null; then
      # Earlier versions of compose.json used "zenitcast" for an empty password;
      # the existing database keeps that password.
      warn "POSTGRES_PASSWORD was empty; setting the earlier default 'zenitcast' that the existing database uses (change it with ALTER USER and in .env)"
      env_set POSTGRES_PASSWORD zenitcast
    else
      env_set POSTGRES_PASSWORD "$(openssl rand -hex 24)"
      generated="${generated} postgres-password"
    fi
  fi
  if [ "$external_db" = false ] && profile_on deps && [ -z "$(env_get REDIS_PASSWORD)" ]; then
    env_set REDIS_PASSWORD "$(openssl rand -hex 24)"
    generated="${generated} redis-password"
  fi
}

# update_backup: the backup before an update. A stopped bundled PostgreSQL is
# started first, so the forward-only migrations never run without a dump.
update_backup() {
  if profile_on deps && ! postgres_running; then
    echo "Starting the bundled PostgreSQL for the backup ..."
    docker compose up -d --wait postgres ||
      die "could not start the bundled PostgreSQL for the backup; nothing was updated (see: docker compose logs postgres)"
  fi
  backup strict
}

# --- Summary -------------------------------------------------------------------
if [ "$fresh" = true ]; then
  if [ -n "$domain" ]; then
    web="https://${domain} (Caddy with Let's Encrypt)"
  else
    web="http://localhost:${port:-8080} (this host only)"
  fi
  echo
  echo "Summary:"
  echo "  directory:  ${dir}"
  echo "  version:    ${version}"
  echo "  web UI:     ${web}"
  if [ "$external_db" = true ]; then
    echo "  databases:  external PostgreSQL and Redis"
  else
    echo "  databases:  bundled PostgreSQL and Redis"
  fi
  echo "  secrets:    generated into ${dir}/.env (mode 600)"
  if [ "$interactive" = true ] && ! ask_yn "Continue?" Y; then
    echo "Nothing was changed."
    exit 0
  fi
else
  echo
  echo "Update of ZenitCast in ${dir}"
  echo "  version:    ${current_version:-unknown} -> ${version}"
  [ -z "$domain" ] || echo "  domain:     ${domain}"
  [ -z "$port" ] || echo "  port:       ${port}"
  echo "  .env and the bundled database are backed up to ${dir}/backups first."
  if [ "$interactive" = true ] && ! ask_yn "Continue?" Y; then
    echo "Nothing was changed."
    exit 0
  fi
  echo
  chmod 600 .env
  complete_env
  update_backup
fi

# --- Files ---------------------------------------------------------------------
fetch_files() {
  local files=(compose.json example.env Caddyfile) temps=() f tmp i
  echo "Downloading compose.json, example.env and Caddyfile (${ref}) ..."
  for f in "${files[@]}"; do
    tmp="$(mktemp "${f}.XXXXXX")"
    if ! curl -fsSL --max-time 30 -o "$tmp" "${raw_base}/${ref}/deploy/compose/${f}"; then
      rm -f -- "$tmp" ${temps[@]+"${temps[@]}"}
      die "download of ${raw_base}/${ref}/deploy/compose/${f} failed (refusing to mix release ${ref} with files from main)"
    fi
    temps+=("$tmp")
  done
  for i in "${!files[@]}"; do
    chmod 644 "${temps[$i]}"
    mv "${temps[$i]}" "${files[$i]}"
  done
  printf '%s\n' "$ref" >.setup-ref
}

# Downloaded files (marked by .setup-ref) follow the version on update; files
# of a checkout are left alone.
if [ ! -f compose.json ]; then
  fetch_files
elif [ -f .setup-ref ] && [ "$(cat .setup-ref)" != "$ref" ]; then
  fetch_files
fi
mkdir -p presets
if [ -n "$domain" ] && { [ ! -f Caddyfile ] || ! grep -q '"caddy"' compose.json; }; then
  die "--domain needs the Caddyfile and the caddy service in compose.json, which ${dir} lacks; update the checkout (git pull) or delete compose.json so this script downloads the current files. .env was not changed for the domain."
fi

# --- .env ----------------------------------------------------------------------
if [ "$fresh" = true ]; then
  [ -f example.env ] || die "example.env missing in ${dir}"
  (umask 077 && cp example.env .env)
fi
chmod 600 .env

complete_env
if [ "$fresh" = false ] && ! env_has ZENITCAST_HTTP_BIND; then
  warn "the web UI port is now published on 127.0.0.1 only; set ZENITCAST_HTTP_BIND=0.0.0.0 in .env to publish it on all interfaces again"
fi
if [ "$fresh" = false ] && [ "$metrics_moved" = true ]; then
  warn "/metrics is now served on port 9090 inside the compose network only (ZENITCAST_METRICS_ADDR=:9090 in .env); point your scraper there or set ZENITCAST_METRICS_ADDR= to keep it on the web port"
fi

# Secrets: only empty values are filled, existing ones are never replaced.
if [ -z "$(env_get ZENITCAST_ENCRYPTION_KEY)" ]; then
  # The app does not start without a key, so no data can be encrypted yet.
  env_set ZENITCAST_ENCRYPTION_KEY "$(openssl rand -base64 32)"
  generated="${generated} encryption-key"
fi
if [ "$fresh" = true ] && [ -z "$(env_get ZENITCAST_SETUP_KEY)" ]; then
  env_set ZENITCAST_SETUP_KEY "$(openssl rand -hex 24)"
  generated="${generated} setup-key"
fi
[ -z "$generated" ] || echo "Generated secrets in .env:${generated}"

env_set ZENITCAST_VERSION "$version"

if [ "$external_db" = true ]; then
  env_set ZENITCAST_DATABASE_URL "$db_url"
  env_set ZENITCAST_REDIS_URL "$redis_url"
  profile_remove deps
fi

if [ -n "$port" ]; then
  env_set ZENITCAST_HTTP_PORT "$port"
fi
if [ -n "$domain" ]; then
  subnet="$(env_get ZENITCAST_SUBNET)"
  [ -n "$subnet" ] || {
    subnet="$default_subnet"
    env_set ZENITCAST_SUBNET "$subnet"
  }
  env_set ZENITCAST_DOMAIN "$domain"
  env_set ZENITCAST_PUBLIC_URL "https://${domain}"
  env_set ZENITCAST_TRUSTED_PROXIES "$subnet"
  profile_add proxy
elif [ -z "$existing_domain" ] && { [ "$fresh" = true ] || [ -n "$port" ]; }; then
  env_set ZENITCAST_PUBLIC_URL "http://localhost:$(env_get ZENITCAST_HTTP_PORT | grep . || echo 8080)"
fi

# --- Start ---------------------------------------------------------------------
echo
echo "Pulling images ..."
docker compose pull
echo "Starting ZenitCast ..."
docker compose up -d

echo "Waiting for the app to become ready ($(app_base)/readyz) ..."
if ! wait_ready; then
  echo
  docker compose ps || true
  die "the app did not become ready in time; see: docker compose logs app"
fi

public_url="$(env_get ZENITCAST_PUBLIC_URL)"
setup_key="$(env_get ZENITCAST_SETUP_KEY)"
setup_state="$(curl -fsS --max-time 5 "$(app_base)/api/setup/status" 2>/dev/null || true)"

echo
echo "ZenitCast ${version} is running in ${dir}."
case "$setup_state" in
  *'"setupRequired":false'*)
    echo "   Log in at: ${public_url}"
    ;;
  *)
    echo "   Create the first admin account at: ${public_url%/}/setup"
    if [ -n "$setup_key" ]; then
      echo "   Setup key: ${setup_key}"
    else
      echo "   Setup key: see docker compose logs app | grep -i 'setup key'"
    fi
    ;;
esac
case "$public_url" in
  http://*)
    echo
    echo "Note: the web UI is only reachable on this host (or through an SSH tunnel)."
    echo "      OAuth platforms need an HTTPS address for their callbacks: run this"
    echo "      script again with --domain HOST, or put your own HTTPS proxy in front."
    ;;
  https://*)
    if profile_on proxy; then
      echo
      echo "Note: Caddy gets the certificate on the first request; this needs the DNS"
      echo "      record of ${public_url#https://} and open ports 80 and 443."
    fi
    ;;
esac
echo
echo "IMPORTANT: back up ${dir}/.env and keep it private. It holds the encryption"
echo "           key; without it the stored OAuth tokens cannot be decrypted."
echo "           Database backup: run this script with --backup --dir ${dir}"
echo
echo "Commands (in ${dir}): docker compose ps | docker compose logs -f app | docker compose down"
exit 0
}
