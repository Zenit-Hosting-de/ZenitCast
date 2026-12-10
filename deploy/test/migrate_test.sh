#!/usr/bin/env bash
# Scenario tests for deploy/migrate.sh with stub kubectl, helm and curl.
# Run: bash deploy/test/migrate_test.sh
set -uo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="$root/deploy/migrate.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

mkdir -p "$work/bin"
cat >"$work/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
echo "kubectl $*" >>"$STUB_LOG"
case "$*" in
  "version --request-timeout=15s") exit 0 ;;
  "config current-context") echo test-ctx ;;
  *"get secret"*"-o yaml"*) echo "kind: Secret" ;;
  *"get secret"*"go-template"*) [ "${STUB_NO_KEY:-}" = 1 ] || echo "encryption-key=abc"; echo "setup-key=xyz" ;;
  *"get secret"*) exit 0 ;;
  *"get pod zenitcast-postgresql-0"*) [ "${STUB_NO_PG:-}" = 1 ] && exit 1; exit 0 ;;
  *"exec zenitcast-postgresql-0"*pg_dump*) [ "${STUB_EMPTY_DUMP:-}" = 1 ] || printf 'PGDMP-data' ;;
  *"exec -i zenitcast-postgresql-0 -- pg_restore --list"*) cat >/dev/null; echo "123; 1259 16390 TABLE public draft postgres" ;;
  *"admin check-key"*) [ "${STUB_KEY_BAD:-}" = 1 ] && exit 1; exit 0 ;;
  *"get pods"*) echo "NAME READY" ;;
esac
exit 0
EOF
cat >"$work/bin/helm" <<'EOF'
#!/usr/bin/env bash
echo "helm $*" >>"$STUB_LOG"
case "$1" in
  status) [ "${STUB_NO_RELEASE:-}" = 1 ] && exit 1
    echo "{\"name\":\"zenitcast\",\"info\":{\"status\":\"${STUB_STATE:-deployed}\"}}" ;;
  list) echo '[{"name":"zenitcast","chart":"zenitcast-0.2.0-edge.15","app_version":"sha-c0fa3f8"}]' ;;
  get) [ "${4:-}" = "-o" ] && [ "${5:-}" = json ] && echo '{"image":{}}' || echo "image: {}" ;;
esac
exit 0
EOF
cat >"$work/bin/curl" <<'EOF'
#!/usr/bin/env bash
echo "curl $*" >>"$STUB_LOG"
out=""
while [ $# -gt 0 ]; do [ "$1" = -o ] && out="$2"; shift; done
printf '#!/usr/bin/env bash\necho "installer $*" >>"$STUB_LOG"\n[ "${STUB_INSTALL_FAIL:-}" = 1 ] && exit 1\nexit 0\n' >"$out"
EOF
chmod +x "$work/bin/"*

# run NAME EXPECTED_EXIT [env ...] -- args ; output in $work/out, log in $work/log
run() {
  local name="$1" want="$2"
  shift 2
  local envs=()
  while [ $# -gt 0 ] && [ "$1" != -- ]; do envs+=("$1"); shift; done
  shift
  : >"$work/log"
  rm -rf "$work/bk"
  (cd "$work" && env PATH="$work/bin:$PATH" STUB_LOG="$work/log" ${envs[@]+"${envs[@]}"} \
    bash "$script" --dir "$work/bk" "$@") >"$work/out" 2>&1
  local got=$?
  if [ "$got" != "$want" ]; then
    echo "FAIL $name: exit $got, want $want"; sed 's/^/    /' "$work/out"; fail=$((fail + 1)); return 1
  fi
  return 0
}
ok() { echo "ok   $1"; pass=$((pass + 1)); }
bad() { echo "FAIL $1: $2"; sed 's/^/    /' "$work/out"; fail=$((fail + 1)); }
has() { grep -qF -- "$2" "$1"; }

if run "full migration" 0 -- --reconfigure; then
  if has "$work/log" "installer --namespace zenitcast --no-backup --reconfigure" &&
    [ -s "$work/bk/postgresql.dump" ] && has "$work/bk/secret.env" "encryption-key=abc" &&
    [ -f "$work/bk/values.yaml" ] && [ -f "$work/bk/RESTORE.txt" ] &&
    [ "$(stat -c %a "$work/bk")" = 700 ] && [ "$(stat -c %a "$work/bk/secret.env")" = 600 ] &&
    has "$work/log" "admin check-key" && has "$work/out" "1 tables, verified"; then
    ok "full migration"
  else bad "full migration" "missing backup file, mode or installer call"; fi
fi

if run "dry run" 0 -- --dry-run; then
  if [ -s "$work/bk/postgresql.dump" ] && ! has "$work/log" "installer"; then ok "dry run"
  else bad "dry run" "installer ran or no dump"; fi
fi

run "no release" 1 STUB_NO_RELEASE=1 -- && has "$work/out" "no Helm release" && ok "no release"
run "pending release" 1 STUB_STATE=pending-upgrade -- && has "$work/out" "pending-upgrade" && ok "pending release"
if run "empty dump" 1 STUB_EMPTY_DUMP=1 --; then
  if has "$work/out" "dump is empty" && ! has "$work/log" "installer"; then ok "empty dump"
  else bad "empty dump" "installer ran"; fi
fi
if run "secret without key" 1 STUB_NO_KEY=1 --; then
  if ! has "$work/log" "installer"; then ok "secret without key"; else bad "secret without key" "installer ran"; fi
fi
if run "external database" 0 STUB_NO_PG=1 --; then
  if has "$work/out" "external database" && [ ! -e "$work/bk/postgresql.dump" ]; then ok "external database"
  else bad "external database" "dump attempted"; fi
fi
run "installer fails" 1 STUB_INSTALL_FAIL=1 -- && has "$work/out" "helm rollback zenitcast" && ok "installer fails"
run "key check fails" 1 STUB_KEY_BAD=1 -- && has "$work/out" "CHECK FAILED" && ok "key check fails"
run "uninstall refused" 1 -- -- --uninstall && has "$work/out" "do not pass --uninstall" && ok "uninstall refused"
run "bad namespace" 1 -- -n Bad_NS && has "$work/out" "invalid name" && ok "bad namespace"
if run "passthrough after --" 0 -- -- --domain cast.example.org --cert-manager-issuer le; then
  if has "$work/log" "installer --namespace zenitcast --no-backup --domain cast.example.org --cert-manager-issuer le"; then
    ok "passthrough after --"
  else bad "passthrough after --" "args not passed"; fi
fi

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
