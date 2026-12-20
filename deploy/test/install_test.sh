#!/usr/bin/env bash
# Scenario tests for deploy/install.sh without a cluster: stub kubectl and
# helm record their command lines and answer from environment variables; the
# tests assert on those command lines and on the installer's output.
#
# Usage: bash deploy/test/install_test.sh [CASE-NAME-SUBSTRING]
set -uo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
installer="$repo/deploy/install.sh"
filter="${1:-}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
stubs="$work/bin"
mkdir -p "$stubs" "$work/outside"
# A copy without a chart beside it behaves like "curl ... | bash".
cp "$installer" "$work/outside/install.sh"

# --- Stubs -------------------------------------------------------------------
# Configuration (all optional):
#   STUB_INGRESSCLASSES  "name:controller:true|" entries, space separated
#   STUB_ISSUERS         ClusterIssuers "name" (Ready) or "name:False", space separated
#                        (empty: cert-manager is not installed)
#   STUB_STORAGECLASSES  "name:true|" entries, space separated
#   STUB_RELEASE         yes: namespace and release exist (upgrade)
#   STUB_NS              yes: the namespace exists (without STUB_RELEASE: no release in it)
#   STUB_VALUES          JSON of "helm get values --all -o json" (default: {})
#   STUB_PUBLIC_URL      ZENITCAST_PUBLIC_URL of the app Deployment
#   STUB_TEST_FAIL       yes: helm test fails
#   STUB_KEPT_SECRETS    Secrets labelled with the release, space separated
#   STUB_KEPT_PVCS       PVCs labelled with the release, space separated
#   STUB_KEY_SECRETS     Secrets with an encryption-key (default: STUB_KEPT_SECRETS)
#   STUB_FOREIGN         pods/PVCs without the release label, e.g. "pod/other-1"
#   STUB_OTHER_RELEASES  other Helm releases in the namespace, space separated
#   STUB_LIST_FAIL       yes: "helm list -q" fails (RBAC)
#   STUB_STABLE          newest release version (empty: none published)
#   STUB_DEVEL           newest pre-release version
#   STUB_SVC_TYPE        type of the installed Service
#   STUB_INGRESS_HOST    host of the installed Ingress (empty: no Ingress)
#   STUB_NODEPORT        node port of the installed Service
#   STUB_LB              external address of the LoadBalancer
#   STUB_FORBIDDEN       resource types kubectl may not list (RBAC), e.g. "ingressclasses storageclasses"
#   STUB_RELEASE_STATUS  .info.status of "helm status" (default: deployed)
#   STUB_CHART           chart of the installed release (default: zenitcast-0.3.0)
#   STUB_APP_VERSION     appVersion of "helm show chart --version" (default: v0.2.0)
#   STUB_INSTALL_FAIL    yes: helm upgrade --install fails
#   STUB_PODS            pod lines "name|phase|ready|reasons|scheduling message", space separated
#   STUB_PVC_PHASES      phases of the release's PVCs (default: Bound)
#   STUB_READYZ          body of /readyz
#   STUB_TLS_SECRET_TYPE type of the Secret asked for with -o jsonpath={.type} (empty: none)
#   STUB_NO_PG           yes: no bundled PostgreSQL StatefulSet
#   STUB_DUMP_FAIL       yes: pg_dump fails
#   STUB_SETUP           setupRequired of /api/setup/status: true (default), false or error
#   STUB_INGRESS_LB      address of the Ingress (default: 192.0.2.10)
#   STUB_CERT_FAIL       yes: the certificate does not become Ready
cat >"$stubs/kubectl" <<'STUB'
#!/usr/bin/env bash
echo "kubectl $*" >>"${STUB_LOG:?}"
for r in ${STUB_FORBIDDEN:-}; do
  case "$*" in "get ${r}"*)
    echo "Error from server (Forbidden): ${r} is forbidden" >&2
    exit 1
    ;;
  esac
done
case "$*" in
  "config current-context") echo test-ctx ;;
  version*) ;;
  "get namespace "*)
    [ "${STUB_RELEASE:-no}" = yes ] || [ "${STUB_NS:-no}" = yes ] || exit 1
    case "$*" in *jsonpath*) echo restricted ;; esac
    ;;
  "get ingressclasses"*)
    [ "${STUB_INGRESSCLASSES_FORBIDDEN:-no}" = no ] || { echo "Error from server (Forbidden): ingressclasses.networking.k8s.io is forbidden" >&2; exit 1; }
    for e in ${STUB_INGRESSCLASSES:-}; do printf '%s\n' "$e" | tr ':' '|'; done
    ;;
  "get clusterissuers"*)
    [ -n "${STUB_ISSUERS:-}" ] || { echo "error: the server doesn't have a resource type \"clusterissuers\"" >&2; exit 1; }
    for e in $STUB_ISSUERS; do
      case "$e" in
        *:*) printf '%s\t%s\n' "${e%%:*}" "${e#*:}" ;;
        *) printf '%s\tTrue\n' "$e" ;;
      esac
    done
    ;;
  "get storageclasses"*)
    for e in ${STUB_STORAGECLASSES:-}; do printf '%s\n' "$e" | tr ':' ' '; done
    ;;
  "get nodes"*) printf 'Hostname n1\nInternalIP 10.0.0.5\nInternalIP 10.0.0.6\n' ;;
  *"get svc zenitcast-app -o jsonpath={.spec.type}") echo "${STUB_SVC_TYPE:-ClusterIP}" ;;
  *"get svc zenitcast-app -o jsonpath={.spec.ports[0].nodePort}") echo "${STUB_NODEPORT:-}" ;;
  *"get svc zenitcast-app -o jsonpath={.status"*) echo "${STUB_LB:-}" ;;
  *"get secrets -l app.kubernetes.io/instance=zenitcast -o name")
    for e in ${STUB_KEPT_SECRETS:-}; do echo "secret/$e"; done
    ;;
  *"get pvc -l app.kubernetes.io/instance=zenitcast -o name")
    for e in ${STUB_KEPT_PVCS:-}; do echo "persistentvolumeclaim/$e"; done
    ;;
  *"get pods,pvc -l app.kubernetes.io/instance!=zenitcast -o name")
    for e in ${STUB_FOREIGN:-}; do echo "$e"; done
    ;;
  *"get secrets -o go-template="*)
    for e in ${STUB_KEY_SECRETS-${STUB_KEPT_SECRETS:-}}; do echo "$e"; done
    ;;
  *"get pods -l app.kubernetes.io/instance=zenitcast")
    printf 'NAME READY STATUS\nzenitcast-app-1 1/1 Running\n'
    ;;
  *"get pods,pvc -l app.kubernetes.io/instance=zenitcast")
    printf 'NAME READY STATUS\npod/zenitcast-app-1 0/1 Pending\n'
    ;;
  *"get pods -l app.kubernetes.io/instance=zenitcast -o jsonpath="*)
    for e in ${STUB_PODS:-}; do printf '%s\n' "$e" | tr '_' ' '; done
    ;;
  *"get pvc -l app.kubernetes.io/instance=zenitcast -o jsonpath="*) echo "${STUB_PVC_PHASES:-Bound}" ;;
  *"get events "*)
    printf 'LAST SEEN TYPE REASON OBJECT MESSAGE\n1m Warning FailedScheduling pod/zenitcast-app-1 0/1 nodes are available\n'
    ;;
  *"get statefulset zenitcast-postgresql"*) [ "${STUB_NO_PG:-no}" != yes ] || exit 1 ;;
  *"exec zenitcast-postgresql-0 -- sh -c pg_dump"*)
    [ "${STUB_DUMP_FAIL:-no}" != yes ] || { echo "error: unable to upgrade connection" >&2; exit 1; }
    printf 'PGDMP-test'
    ;;
  *"exec deploy/zenitcast-app -- curl"*"/api/setup/status")
    case "${STUB_SETUP:-true}" in
      error) exit 1 ;;
      *) printf '{"setupRequired":%s}' "${STUB_SETUP:-true}" ;;
    esac
    ;;
  *"exec deploy/zenitcast-app -- curl"*"/readyz") printf '%s' "${STUB_READYZ:-}" ;;
  *"get ingress zenitcast-app -o jsonpath={.status"*) echo "${STUB_INGRESS_LB-192.0.2.10}" ;;
  *"get ingress zenitcast-app -o jsonpath={.spec.tls"*) echo zenitcast-tls ;;
  *"wait certificate/"*) [ "${STUB_CERT_FAIL:-no}" != yes ] || { echo "error: timed out" >&2; exit 1; } ;;
  *"get certificate "*) echo "Issuing certificate as Secret does not exist" ;;
  *"get secret my-db -o go-template="*) printf 'database-url\nencryption-key\nredis-url\n' ;;
  *"get secret "*" -o jsonpath={.type}")
    [ -n "${STUB_TLS_SECRET_TYPE:-}" ] || exit 1
    echo "$STUB_TLS_SECRET_TYPE"
    ;;
  *"delete "*) ;;
  *"get ingress"*)
    [ -n "${STUB_INGRESS_HOST:-}" ] || exit 1
    case "$*" in *jsonpath*) echo "$STUB_INGRESS_HOST" ;; esac
    ;;
  *"get deploy"*)
    if [ -n "${STUB_PUBLIC_URL:-}" ]; then
      echo "$STUB_PUBLIC_URL"
    elif [ -n "${STUB_INGRESS_HOST:-}" ]; then
      echo "https://${STUB_INGRESS_HOST}"
    fi
    ;;
  *"get secret"*) printf 'dGVzdC1zZXR1cC1rZXk=' ;;
esac
exit 0
STUB
cat >"$stubs/helm" <<'STUB'
#!/usr/bin/env bash
echo "helm $*" >>"${STUB_LOG:?}"
# "helm -n NS list ...": the subcommand after the namespace.
[ "$1" != -n ] || shift 2
case "$1" in
  version) echo v3.16.2 ;;
  status)
    [ "${STUB_RELEASE:-no}" = yes ] || exit 1
    printf '{"name":"zenitcast","info":{"first_deployed":"x","description":"Upgrade complete","status":"%s","notes":"x"},"version":4}\n' "${STUB_RELEASE_STATUS:-deployed}"
    ;;
  show)
    case "$*" in
      *"--version "*)
        v="${*##*--version }"
        printf 'version: %s\nappVersion: "%s"\n' "${v%% *}" "${STUB_APP_VERSION:-v0.2.0}"
        ;;
      *--devel*) echo "version: ${STUB_DEVEL:-0.3.0-edge.20}" ;;
      *)
        [ -n "${STUB_STABLE:-}" ] || { echo 'Error: no chart version found' >&2; exit 1; }
        echo "version: ${STUB_STABLE}"
        ;;
    esac
    ;;
  list)
    case "$*" in
      *" -q"*)
        [ "${STUB_LIST_FAIL:-no}" != yes ] || exit 1
        [ "${STUB_RELEASE:-no}" != yes ] || echo zenitcast
        for e in ${STUB_OTHER_RELEASES:-}; do echo "$e"; done
        exit 0
        ;;
    esac
    printf '[{"name":"zenitcast","namespace":"zenitcast","revision":"4","updated":"2026-12-01 10:00:00 +0000 UTC","status":"deployed","chart":"%s","app_version":"v0.1.0"}]\n' "${STUB_CHART:-zenitcast-0.3.0}"
    ;;
  upgrade)
    case "$*" in
      *--dry-run*) ;;
      *"--install"*)
        if [ "${STUB_INSTALL_FAIL:-no}" = yes ]; then
          echo "Error: UPGRADE FAILED: context deadline exceeded" >&2
          exit 1
        fi
        ;;
    esac
    ;;
  history) printf 'REVISION STATUS CHART\n3 superseded zenitcast-0.3.0\n4 failed zenitcast-0.3.0\n' ;;
  get) echo "${STUB_VALUES:-"{}"}" ;;
  test)
    if [ "${STUB_TEST_FAIL:-no}" = yes ]; then
      echo "Phase: Failed"
      echo "Error: pod zenitcast-test-ready failed" >&2
      exit 1
    fi
    echo "Phase: Succeeded"
    ;;
  uninstall) echo 'release "zenitcast" uninstalled' ;;
esac
exit 0
STUB
chmod +x "$stubs/kubectl" "$stubs/helm"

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

# run [ENV=VALUE ...] -- ARGS...: runs the installer from the checkout with the
# stubs; "run_outside" runs the copy without a chart beside it.
run_with() {
  local script="$1" envs=()
  shift
  while [ $# -gt 0 ] && [ "$1" != -- ]; do
    envs+=("$1")
    shift
  done
  [ $# -eq 0 ] || shift
  log="$work/log"
  : >"$log"
  # A fresh working directory per run: database dumps land there.
  cwd="$work/cwd.$RANDOM$RANDOM"
  mkdir -p "$cwd"
  out="$(cd "$cwd" && run_timeout 20 env PATH="$stubs:$PATH" STUB_LOG="$log" ZENITCAST_INSTALL_TTY="$work/no-tty" \
    ZENITCAST_INSTALL_LB_WAIT=0 ZENITCAST_INSTALL_CERT_WAIT=1 \
    STUB_INGRESSCLASSES="nginx:k8s.io/ingress-nginx:true traefik:traefik.io/ingress-controller:" \
    STUB_ISSUERS="letsencrypt" STUB_STORAGECLASSES="local-path:true other:" \
    ${envs[@]+"${envs[@]}"} bash "$script" "$@" 2>&1)"
  status=$?
}
run() { run_with "$installer" "$@"; }
run_outside() { run_with "$work/outside/install.sh" "$@"; }

# answers LINE...: writes an answers file for the tty seam, prints its path.
answers() {
  local f="$work/answers.$RANDOM"
  printf '%s\n' "$@" >"$f"
  printf '%s' "$f"
}
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }

fail() {
  case_ok=false
  echo "  FAIL: $*"
}

begin() {
  case_name="$1"
  case_ok=true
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
  fi
}

# The helm command that installs (not the dry run).
install_line() { grep -E '^helm upgrade --install ' "$log" | grep -v -- '--dry-run' || true; }

expect_status() { [ "$status" -eq "$1" ] || fail "exit status $status, expected $1"; }
expect_fail() { [ "$status" -ne 0 ] || fail "exit status 0, expected a failure"; }
expect_out() { printf '%s' "$out" | grep -qF -- "$1" || fail "output lacks: $1"; }
expect_no_out() { printf '%s' "$out" | grep -qF -- "$1" && fail "output has: $1"; return 0; }
expect_install() {
  local line
  line="$(install_line)"
  [ -n "$line" ] || { fail "no helm upgrade --install"; return 0; }
  local w
  for w in "$@"; do
    case " $line " in *" $w "*) ;; *) fail "helm install lacks: $w" ;; esac
  done
}
expect_no_install_arg() {
  local line w
  line="$(install_line)"
  for w in "$@"; do
    case " $line " in *" $w"*) fail "helm install has: $w" ;; esac
  done
}
expect_no_install() { [ -z "$(install_line)" ] || fail "helm upgrade --install was run"; }
expect_cmd() { grep -qF -- "$1" "$log" || fail "command not run: $1"; }
expect_no_cmd() { grep -qF -- "$1" "$log" && fail "command run: $1"; return 0; }

selected() { [ -z "$filter" ] || case "$1" in *"$filter"*) return 0 ;; *) return 1 ;; esac; }

t() {
  selected "$1" || return 0
  begin "$1"
  "$2"
  finish
}

# --- Cases -------------------------------------------------------------------
case_defaults() {
  run -- --yes
  expect_status 0
  expect_install "$repo/deploy/helm/zenitcast" -n zenitcast --reset-then-reuse-values --wait
  expect_no_install_arg ingress. service. publicUrl= oci://
  expect_cmd "kubectl create namespace zenitcast"
  expect_cmd "kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted"
  expect_out "port-forward svc/zenitcast-app 8080:80"
  expect_out "Setup key: test-setup-key"
  expect_no_cmd "get ingressclasses"
  expect_cmd "helm test zenitcast -n zenitcast"
  expect_no_cmd "--reuse-values"
}

case_no_tty_without_yes() {
  run -- --namespace demo
  expect_status 0
  expect_install -n demo
  expect_no_out "Answer the questions"
}

case_domain_issuer() {
  run STUB_INGRESS_HOST=cast.example.org -- --yes --domain=Cast.Example.org --cert-manager-issuer letsencrypt
  expect_status 0
  expect_install --set ingress.enabled=true --set-string ingress.host=cast.example.org \
    --set-string ingress.tls.clusterIssuer=letsencrypt --set-string publicUrl=https://cast.example.org
  # The cluster default class is named explicitly, with its controller check.
  expect_install --set-string ingress.className=nginx --set-string ingress.nginxAnnotations=true
  expect_no_install_arg service.type
  expect_out "https://cast.example.org"
  expect_cmd "kubectl -n zenitcast wait certificate/zenitcast-tls --for=condition=Ready --timeout=1s"
  expect_out "Certificate zenitcast-tls is ready."
}

case_domain_no_tls() {
  run -- --yes --domain cast.example.org --ingress-class traefik --no-tls
  expect_status 0
  expect_install --set-string ingress.className=traefik --set-string ingress.nginxAnnotations=false \
    --set-string publicUrl=http://cast.example.org \
    --set-string ingress.tls.secretName= --set-string ingress.tls.clusterIssuer=
}

case_nodeport() {
  # Non-interactive: publicUrl is set to the address found after the install.
  run STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 -- --yes --service-type NodePort --node-port 30080
  expect_status 0
  expect_install --set-string service.type=NodePort --set service.nodePort=30080 --set-string publicUrl=
  expect_no_install_arg ingress.enabled
  expect_out "Public URL:  the address found after the install"
  expect_cmd "helm upgrade zenitcast $repo/deploy/helm/zenitcast -n zenitcast --reuse-values --set-string publicUrl=http://10.0.0.5:30080 --wait"
  expect_out "http://10.0.0.5:30080"
  expect_no_out "--public-url"
}

case_nodeport_explicit_url() {
  run STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 -- --yes --node-port 30080 --public-url https://cast.lan
  expect_status 0
  expect_install --set-string publicUrl=https://cast.lan
  expect_no_cmd "--reuse-values"
}

case_nodeport_unknown_address() {
  # No node port reported: nothing set, the hint stays.
  run STUB_SVC_TYPE=NodePort STUB_NODEPORT= -- --yes --service-type NodePort
  expect_status 0
  expect_no_cmd "--reuse-values"
  expect_out "--public-url http://10.0.0.5:<node port> --yes"
}

case_node_port_implies_type() {
  run -- --yes --node-port auto
  expect_status 0
  expect_install --set-string service.type=NodePort --set service.nodePort=null
}

case_loadbalancer() {
  run_outside STUB_SVC_TYPE=LoadBalancer STUB_LB=203.0.113.7 STUB_STABLE=0.3.0 -- --yes --service-type LoadBalancer
  expect_status 0
  expect_install --set-string service.type=LoadBalancer --version 0.3.0 --set service.nodePort=null --set-string publicUrl=
  expect_cmd "helm upgrade zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version 0.3.0 -n zenitcast --reuse-values --set-string publicUrl=http://203.0.113.7 --wait"
  expect_out "http://203.0.113.7"
}

case_loadbalancer_pending() {
  run STUB_SVC_TYPE=LoadBalancer STUB_LB= -- --yes --service-type LoadBalancer
  expect_status 0
  expect_no_cmd "--reuse-values"
  expect_out "No external address yet"
  expect_out "--public-url http://<external address> --yes"
}

case_loadbalancer_ipv6() {
  run STUB_SVC_TYPE=LoadBalancer STUB_LB=2001:db8::7 -- --yes --service-type LoadBalancer
  expect_status 0
  expect_cmd "--set-string publicUrl=http://[2001:db8::7] --wait"
}

case_upgrade_nodeport_to_loadbalancer() {
  # A fixed node port of the earlier installation must not be reused.
  run STUB_RELEASE=yes -- --yes --service-type LoadBalancer
  expect_status 0
  expect_install --set-string service.type=LoadBalancer --set service.nodePort=null
}

case_interactive_reconfigure_ingress() {
  local a
  # Upgrade with --reconfigure: namespace, access 1 (nginx), host, TLS 1, version,
  # database backup, confirm.
  a="$(answers "" 1 cast.example.org 1 "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes -- --reconfigure
  expect_status 0
  expect_out "How should the web UI be reached?"
  expect_install --set ingress.enabled=true --set-string ingress.className=nginx \
    --set-string service.type=ClusterIP --set service.nodePort=null
}

case_forbidden_lists() {
  local a
  # No permission for IngressClasses and StorageClasses: no StorageClass
  # question, Ingress with the default class is still offered.
  a="$(answers "" 1 cast.example.org "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_FORBIDDEN="ingressclasses storageclasses" --
  expect_status 0
  expect_no_out "no default StorageClass"
  expect_out "IngressClasses could not be listed"
  expect_install --set ingress.enabled=true --set-string ingress.host=cast.example.org
  expect_no_install_arg ingress.className service.
}

case_piped_script() {
  # "curl ... | bash" from inside the checkout's deploy directory: no local chart.
  log="$work/log"
  : >"$log"
  out="$(cd "$repo/deploy" && run_timeout 20 env PATH="$stubs:$PATH" STUB_LOG="$log" ZENITCAST_INSTALL_TTY="$work/no-tty" \
    STUB_STABLE=0.3.0 STUB_STORAGECLASSES="local-path:true" bash -s -- --yes <"$installer" 2>&1)"
  status=$?
  expect_status 0
  expect_install oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version 0.3.0
  expect_out "curl -fsSL https://raw.githubusercontent.com/"
}

case_no_ingress() {
  run -- --yes --no-ingress
  expect_status 0
  expect_install --set ingress.enabled=false --set-string publicUrl=
  expect_no_install_arg service.type ingress.host
  expect_out "port-forward"
}

case_interactive_ingress() {
  local a
  # namespace, access (traefik), bad host then good host, TLS (issuer 1 of 2),
  # chart version (local), confirm.
  a="$(answers "" 2 "bad_host!" cast.example.org 1 "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_ISSUERS="letsencrypt staging" STUB_INGRESS_HOST=cast.example.org --
  expect_status 0
  expect_out "Ingress via IngressClass nginx (k8s.io/ingress-nginx, cluster default)"
  expect_out "not a valid host name"
  expect_no_out "[bad_host!]"
  expect_out "certificate from cert-manager ClusterIssuer staging"
  expect_out "--ingress-class traefik --cert-manager-issuer letsencrypt"
  expect_install "$repo/deploy/helm/zenitcast" --set ingress.enabled=true \
    --set-string ingress.host=cast.example.org --set-string ingress.className=traefik \
    --set-string ingress.tls.clusterIssuer=letsencrypt --set-string publicUrl=https://cast.example.org
  expect_no_install_arg service.
}

case_interactive_defaults() {
  local a
  # Enter everywhere: default class nginx, single issuer is the TLS default.
  a="$(answers "" "" cast.example.org "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" --
  expect_status 0
  expect_install --set-string ingress.className=nginx --set-string ingress.tls.clusterIssuer=letsencrypt
}

case_interactive_domain_given() {
  local a
  # --domain given: only the class (2 = traefik), TLS (3 = no TLS), version, confirm.
  a="$(answers "" 2 3 "" "")"
  run ZENITCAST_INSTALL_TTY="$a" -- --domain cast.example.org
  expect_status 0
  expect_out "IngressClass for cast.example.org:"
  expect_no_out "How should the web UI be reached?"
  expect_install --set-string ingress.className=traefik --set-string ingress.nginxAnnotations=false \
    --set-string publicUrl=http://cast.example.org \
    --set-string ingress.tls.secretName= --set-string ingress.tls.clusterIssuer=
}

case_interactive_nodeport() {
  local a
  # namespace, access 3 = NodePort (after two classes), bad port, port, version,
  # confirm, public URL (Enter = yes).
  a="$(answers demo 3 99999 30080 "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 --
  expect_status 0
  expect_out "enter a number between 30000 and 32767"
  expect_install -n demo --set ingress.enabled=false --set-string service.type=NodePort --set service.nodePort=30080
  expect_out "Set public URL to http://10.0.0.5:30080? [Y/n]"
  expect_cmd "-n demo --reuse-values --set-string publicUrl=http://10.0.0.5:30080"
  expect_out "http://10.0.0.5:30080"
}

case_interactive_nodeport_keep_url() {
  local a
  # As above, but "n" to the public URL: the hint is printed instead.
  a="$(answers "" 3 "" "" "" n)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_SVC_TYPE=NodePort STUB_NODEPORT=31234 --
  expect_status 0
  expect_no_cmd "--reuse-values"
  expect_out "--public-url http://10.0.0.5:31234 --yes"
}

case_interactive_none_resets_url() {
  local a
  # Upgrade with --reconfigure to "none" (5): the old Ingress URL is dropped.
  a="$(answers "" 5 "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes \
    STUB_VALUES='{"ingress":{"annotations":{},"className":"","enabled":true,"host":"old.example.org","tls":{"clusterIssuer":"le","secretName":""}},"publicUrl":"https://old.example.org"}' \
    -- --reconfigure
  expect_status 0
  expect_install --set ingress.enabled=false --set-string service.type=ClusterIP --set-string publicUrl=
  expect_out "Public URL:  chart default"
}

case_interactive_no_ingressclass() {
  local a
  # No classes: menu is NodePort, LoadBalancer, none (default).
  a="$(answers "" "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_INGRESSCLASSES="" --
  expect_status 0
  expect_out "No IngressClass found in the cluster"
  expect_no_out "Ingress via IngressClass"
  expect_install --set ingress.enabled=false
  expect_no_install_arg service.
}

case_interactive_abort() {
  local a
  a="$(answers "" 5 "" n)"
  run ZENITCAST_INSTALL_TTY="$a" --
  expect_fail
  expect_out "aborted, nothing changed"
  expect_no_install
  expect_no_cmd "kubectl create namespace"
}

case_interactive_input_closed() {
  local a
  a="$(answers "")"
  run ZENITCAST_INSTALL_TTY="$a" --
  expect_fail
  expect_out "no answer (input closed)"
  expect_no_install
}

case_no_storageclass_warning() {
  local a
  a="$(answers "" n)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_STORAGECLASSES="" --
  expect_fail
  expect_out "no default StorageClass found"
  expect_no_install
}

case_upgrade_keeps_access() {
  local a
  # namespace, chart version, database backup, confirm: no access menu on upgrade.
  a="$(answers "" "" "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes --
  expect_status 0
  expect_out "upgrade of release zenitcast"
  expect_no_out "How should the web UI be reached?"
  expect_no_install_arg ingress. service.
  expect_no_cmd "kubectl create namespace"
}

case_devel_fallback() {
  run_outside STUB_STABLE= STUB_DEVEL=0.3.0-edge.20 -- --yes
  expect_status 0
  expect_out "No chart release published yet, using the newest pre-release 0.3.0-edge.20"
  expect_install oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version 0.3.0-edge.20
  expect_cmd "helm show chart oci://ghcr.io/zenit-hosting-de/charts/zenitcast --devel"
  expect_out "curl -fsSL https://raw.githubusercontent.com/"
}

case_stable_release() {
  run_outside STUB_STABLE=0.3.0 -- --yes
  expect_status 0
  expect_install oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version 0.3.0
  expect_no_cmd "--devel"
}

case_explicit_version() {
  run -- --yes --version v0.2.0-edge.15
  expect_status 0
  expect_install oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version 0.2.0-edge.15
  expect_no_cmd "helm show chart"
}

case_invalid_host() {
  run -- --yes --domain "bad_host!"
  expect_fail
  expect_out "invalid --domain"
  expect_no_install
}

case_public_url_forms() {
  run -- --yes --public-url "http://[2001:db8::1]:30080/zc" --dry-run
  expect_status 0
  run -- --yes --public-url "http://cast lan"
  expect_fail
  expect_out "invalid --public-url"
}

case_invalid_node_port() {
  run -- --yes --node-port 99999
  expect_fail
  expect_out "invalid --node-port: 99999"
  expect_no_install
}

case_node_port_wrong_type() {
  run -- --yes --service-type LoadBalancer --node-port 30080
  expect_fail
  expect_out "--node-port needs --service-type NodePort"
}

case_two_tls_options() {
  run -- --yes --domain cast.example.org --tls-secret tls --cert-manager-issuer letsencrypt
  expect_fail
  expect_out "use only one of --tls-secret, --cert-manager-issuer, --no-tls and --tls-upstream"
  run -- --yes --domain cast.example.org --no-tls --tls-upstream
  expect_fail
  expect_out "use only one of"
  expect_no_install
}

case_tls_without_domain() {
  run -- --yes --cert-manager-issuer letsencrypt
  expect_fail
  expect_out "need --domain"
}

case_domain_and_no_ingress() {
  run -- --yes --domain cast.example.org --no-ingress
  expect_fail
  expect_out "use either --domain or --no-ingress"
}

case_version_and_devel() {
  run -- --yes --version 0.3.0 --devel
  expect_fail
  expect_out "use either --version or --devel"
}

case_bad_service_type() {
  run -- --yes --service-type Foo
  expect_fail
  expect_out "invalid --service-type: Foo"
}

case_unknown_option() {
  run -- --frobnicate
  expect_fail
  expect_out "unknown option --frobnicate"
}

case_dry_run() {
  run -- --yes --dry-run --domain cast.example.org
  expect_status 0
  expect_out "Dry run: would create namespace zenitcast"
  expect_cmd "--dry-run=client --hide-secret"
  expect_no_install
  expect_no_cmd "kubectl create"
  expect_no_cmd "kubectl label"
  expect_no_cmd "rollout"
}

# Values of an installed release with an Ingress: $1 TLS object, $2 publicUrl.
ingress_values() {
  printf '{"image":{"tag":""},"ingress":{"annotations":{"a":"b"},"className":"nginx","enabled":true,"host":"old.example.org","tls":%s},"publicUrl":"%s","service":{"nodePort":null,"type":"ClusterIP"}}' "$1" "$2"
}

case_upgrade_domain_without_tls() {
  # The existing Ingress has no TLS: the new host gets http://.
  run STUB_RELEASE=yes STUB_VALUES="$(ingress_values '{"clusterIssuer":"","secretName":""}' "")" -- --yes --domain new.example.org
  expect_status 0
  expect_install --set-string ingress.host=new.example.org --set-string publicUrl=http://new.example.org
  expect_no_install_arg ingress.tls
  expect_out "TLS:         none (http only, unchanged)"
}

case_upgrade_domain_with_issuer() {
  run STUB_RELEASE=yes STUB_VALUES="$(ingress_values '{"clusterIssuer":"letsencrypt","secretName":""}' "")" -- --yes --domain new.example.org
  expect_status 0
  expect_install --set-string publicUrl=https://new.example.org
  expect_out "certificate from ClusterIssuer letsencrypt (unchanged)"
}

case_upgrade_domain_tls_in_front() {
  # No TLS on the Ingress, but the old public URL was https: TLS ends in front.
  run STUB_RELEASE=yes STUB_VALUES="$(ingress_values '{"clusterIssuer":"","secretName":""}' https://old.example.org)" -- --yes --domain new.example.org
  expect_status 0
  expect_install --set-string publicUrl=https://new.example.org
}

case_upgrade_domain_explicit_tls_wins() {
  run STUB_RELEASE=yes STUB_VALUES="$(ingress_values '{"clusterIssuer":"","secretName":""}' "")" -- --yes --domain new.example.org --tls-secret cast-tls
  expect_status 0
  expect_install --set-string ingress.tls.secretName=cast-tls --set-string publicUrl=https://new.example.org
}

case_upgrade_stale_ingress_url() {
  # An earlier run switched to NodePort but kept https://old-host: it is replaced.
  run STUB_RELEASE=yes STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 STUB_PUBLIC_URL=https://old.example.org \
    STUB_VALUES='{"ingress":{"annotations":{},"className":"","enabled":false,"host":"old.example.org","tls":{"clusterIssuer":"","secretName":""}},"publicUrl":"https://old.example.org","service":{"nodePort":30080,"type":"NodePort"}}' \
    -- --yes
  expect_status 0
  expect_install --set-string publicUrl=
  expect_cmd "--reuse-values --set-string publicUrl=http://10.0.0.5:30080"
}

case_upgrade_keeps_custom_url() {
  # A public URL of your own (e.g. a DNS name for the node) is kept.
  run STUB_RELEASE=yes STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 STUB_PUBLIC_URL=http://cast.lan:30080 \
    STUB_VALUES='{"ingress":{"annotations":{},"className":"","enabled":false,"host":"","tls":{"clusterIssuer":"","secretName":""}},"publicUrl":"http://cast.lan:30080"}' \
    -- --yes
  expect_status 0
  expect_no_install_arg publicUrl
  expect_no_cmd "--reuse-values"
  expect_out "--public-url http://10.0.0.5:30080 --yes"
}

case_upgrade_nodeport_keeps_ingress() {
  # NodePort added while the Ingress stays: the Ingress URL stays.
  run STUB_RELEASE=yes STUB_INGRESS_HOST=old.example.org STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 \
    STUB_VALUES="$(ingress_values '{"clusterIssuer":"le","secretName":""}' https://old.example.org)" -- --yes --service-type NodePort
  expect_status 0
  expect_no_install_arg publicUrl
  expect_no_cmd "--reuse-values"
}

case_helm_test_fails() {
  run STUB_TEST_FAIL=yes -- --yes
  expect_fail
  expect_cmd "helm test zenitcast -n zenitcast"
  expect_out "helm test failed"
  expect_out "kubectl -n zenitcast logs zenitcast-test-ready"
  expect_no_out "Setup key"
}

case_skip_test() {
  run STUB_TEST_FAIL=yes -- --yes --skip-test
  expect_status 0
  expect_no_cmd "helm test"
}

case_status() {
  run STUB_RELEASE=yes STUB_SVC_TYPE=LoadBalancer STUB_LB=203.0.113.7 STUB_PUBLIC_URL=http://203.0.113.7 -- --status
  expect_status 0
  expect_out "Release:     zenitcast, revision 4, deployed"
  expect_out "Chart:       zenitcast-0.3.0 (app v0.1.0)"
  expect_out "Public URL:  http://203.0.113.7"
  expect_out "zenitcast-app-1 1/1 Running"
  expect_out "   http://203.0.113.7"
  expect_no_out "--public-url"
  expect_no_out "Answer the questions"
  expect_no_install
  expect_no_cmd "helm upgrade"
}

case_status_not_installed() {
  run -- --status --namespace demo
  expect_status 1
  expect_out "ZenitCast is not installed in namespace demo"
  expect_no_install
}

case_status_with_install_option() {
  run -- --status --domain cast.example.org
  expect_fail
  expect_out "--status takes only --namespace, --yes and --dry-run"
}

kept=(STUB_KEPT_SECRETS=zenitcast "STUB_KEPT_PVCS=data-zenitcast-postgresql-0 data-zenitcast-redis-0 zenitcast-data")

case_uninstall_yes() {
  run STUB_RELEASE=yes "${kept[@]}" -- --uninstall --yes
  expect_status 0
  expect_cmd "helm uninstall zenitcast -n zenitcast --wait"
  expect_cmd "kubectl -n zenitcast delete pod zenitcast-test-ready --ignore-not-found"
  expect_no_cmd "delete secret"
  expect_no_cmd "delete pvc"
  expect_no_cmd "delete namespace"
  expect_out "Secret zenitcast: encryption key"
  expect_out "(umask 077; kubectl -n zenitcast get secret zenitcast -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)"
  expect_out "kubectl -n zenitcast delete secret zenitcast"
  expect_out "kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0"
  expect_no_out "zenitcast-redis-0 zenitcast-data"
  expect_out "kubectl delete namespace zenitcast"
  expect_out "--uninstall --purge"
}

case_uninstall_needs_confirmation() {
  run STUB_RELEASE=yes "${kept[@]}" -- --uninstall
  expect_fail
  expect_out "add --yes to uninstall"
  expect_no_cmd "helm uninstall"
}

case_uninstall_interactive() {
  local a
  a="$(answers n)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes "${kept[@]}" -- --uninstall
  expect_fail
  expect_out "Uninstall ZenitCast from namespace zenitcast? [y/N]"
  expect_out "aborted, nothing changed"
  expect_no_cmd "helm uninstall"
  a="$(answers y)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes "${kept[@]}" -- --uninstall
  expect_status 0
  expect_cmd "helm uninstall zenitcast -n zenitcast"
  expect_no_cmd "delete secret"
}

case_uninstall_purge_yes() {
  run STUB_RELEASE=yes "${kept[@]}" -- --uninstall --purge --yes --namespace zenitcast
  expect_status 0
  expect_cmd "helm uninstall zenitcast -n zenitcast"
  expect_cmd "kubectl -n zenitcast delete secret zenitcast --ignore-not-found"
  expect_cmd "kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0 --ignore-not-found"
  expect_cmd "kubectl delete namespace zenitcast --ignore-not-found"
  expect_out "ALL DATA IS LOST"
}

case_uninstall_purge_typed() {
  local a
  a="$(answers zenit)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes "${kept[@]}" -- --uninstall --purge
  expect_fail
  expect_out "Type the namespace name (zenitcast)"
  expect_out "the name did not match"
  expect_no_cmd "helm uninstall"
  expect_no_cmd "kubectl delete"
  a="$(answers zenitcast)"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes "${kept[@]}" -- --uninstall --purge
  expect_status 0
  expect_cmd "delete secret zenitcast"
  expect_cmd "kubectl delete namespace zenitcast"
}

case_uninstall_purge_system_namespace() {
  run STUB_RELEASE=yes "${kept[@]}" -- --uninstall --purge --yes --namespace default
  expect_status 0
  expect_cmd "kubectl -n default delete secret zenitcast"
  expect_no_cmd "delete namespace"
  expect_out "namespace default is kept"
}

case_uninstall_leftovers() {
  # Release already gone, Secret and volumes left: only the commands are shown.
  run STUB_NS=yes "${kept[@]}" -- --uninstall --yes
  expect_status 0
  expect_out "zenitcast is not installed"
  expect_no_cmd "helm uninstall"
  expect_no_cmd "kubectl -n zenitcast delete"
  expect_out "kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0 zenitcast-data"
}

case_uninstall_dry_run() {
  run STUB_RELEASE=yes "${kept[@]}" -- --uninstall --purge --dry-run
  expect_status 0
  expect_out "Dry run: nothing changed"
  expect_no_cmd "helm uninstall"
  expect_no_cmd "delete"
}

case_uninstall_no_namespace() {
  run -- --uninstall --yes
  expect_status 0
  expect_out "does not exist: nothing to uninstall"
  expect_no_cmd "helm uninstall"
}

case_uninstall_purge_keeps_shared_namespace() {
  # Another release, a foreign pod or a Secret of your own: the namespace stays.
  local env
  for env in STUB_OTHER_RELEASES=other STUB_FOREIGN=pod/other-1 "STUB_KEY_SECRETS=zenitcast my-db" STUB_LIST_FAIL=yes; do
    run STUB_RELEASE=yes "${kept[@]}" "$env" -- --uninstall --purge --yes
    expect_status 0
    expect_cmd "kubectl -n zenitcast delete secret zenitcast --ignore-not-found"
    expect_no_cmd "delete secret zenitcast my-db"
    expect_no_cmd "delete namespace"
    expect_out "namespace zenitcast is kept (it holds other objects:"
  done
}

case_uninstall_purge_nothing_ours() {
  # A namespace without anything of ZenitCast is never deleted.
  run STUB_NS=yes -- --uninstall --purge --yes --namespace other
  expect_status 0
  expect_out "nothing to uninstall"
  expect_no_cmd "delete"
}

case_uninstall_external_secret_untouched() {
  # The --external-db Secret carries the release label: it is still not deleted.
  run STUB_RELEASE=yes "STUB_KEPT_SECRETS=zenitcast my-db" STUB_KEPT_PVCS= \
    STUB_VALUES='{"publicUrl":"","secrets":{"existingSecret":"my-db"}}' -- --uninstall --purge --yes
  expect_status 0
  expect_cmd "kubectl -n zenitcast delete secret zenitcast --ignore-not-found"
  expect_no_cmd "my-db --ignore-not-found"
  expect_no_cmd "delete namespace"
  expect_out "Not touched: Secret my-db (--external-db)"
}

case_upgrade_no_ingress_keeps_nodeport_url() {
  # --no-ingress alone leaves the NodePort: its address stays the public URL.
  run STUB_RELEASE=yes STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 STUB_PUBLIC_URL=http://10.0.0.5:30080 \
    STUB_VALUES='{"ingress":{"annotations":{},"className":"","enabled":true,"host":"old.example.org","tls":{"clusterIssuer":"","secretName":""}},"publicUrl":"http://10.0.0.5:30080","service":{"nodePort":30080,"type":"NodePort"}}' \
    -- --yes --no-ingress
  expect_status 0
  expect_install --set ingress.enabled=false
  expect_no_install_arg publicUrl=
  expect_no_cmd "--reuse-values"
  # The Ingress URL of before is replaced by the node address.
  run STUB_RELEASE=yes STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 STUB_PUBLIC_URL=https://old.example.org \
    STUB_VALUES='{"ingress":{"annotations":{},"className":"","enabled":true,"host":"old.example.org","tls":{"clusterIssuer":"le","secretName":""}},"publicUrl":"https://old.example.org","service":{"nodePort":30080,"type":"NodePort"}}' \
    -- --yes --no-ingress
  expect_status 0
  expect_install --set-string publicUrl=
  expect_cmd "--reuse-values --set-string publicUrl=http://10.0.0.5:30080"
}

case_values_file_public_url() {
  # publicUrl from --values is neither reset nor replaced by the address.
  local f="$work/values-url.yaml"
  printf 'publicUrl: https://cast.example.org\n' >"$f"
  run STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 -- --yes --service-type NodePort --values "$f"
  expect_status 0
  expect_no_install_arg publicUrl=
  expect_no_cmd "--reuse-values"
}

case_purge_needs_uninstall() {
  run -- --purge --yes
  expect_fail
  expect_out "--purge needs --uninstall"
  expect_no_install
}

case_help() {
  run -- --help
  expect_status 0
  expect_out "ZENITCAST_INSTALL_TTY"
  expect_out "--service-type TYPE"
  expect_out "--uninstall"
  expect_out "--status"
  expect_out "--skip-test"
  expect_out "--tls-upstream"
  expect_out "--backup FILE"
  expect_out "--no-backup"
  expect_out "ZENITCAST_INSTALL_CERT_WAIT"
  [ ! -s "$log" ] || fail "--help ran commands"
}

# --- Failures, TLS, IngressClass, upgrades and next steps ----------------------
case_install_fails_diagnose() {
  run STUB_INSTALL_FAIL=yes STUB_PVC_PHASES="Bound Pending" \
    "STUB_PODS=zenitcast-app-1|Running|false|_CrashLoopBackOff| zenitcast-worker-1|Pending||_|0/1_nodes_are_available:_insufficient_memory. zenitcast-redis-0|Running|false|_ImagePullBackOff|" \
    STUB_READYZ='{"checks":{"database":"ok","encryption_key":"mismatch","redis":"ok"},"status":"unavailable"}' \
    -- --yes
  expect_fail
  expect_out "error: helm upgrade failed"
  expect_cmd "kubectl -n zenitcast get pods,pvc -l app.kubernetes.io/instance=zenitcast"
  expect_out "zenitcast-app-1: CrashLoopBackOff (Running)"
  expect_out "zenitcast-redis-0: ImagePullBackOff (Running)"
  expect_out "FailedScheduling: 0/1 nodes are available: insufficient memory."
  expect_cmd "get events --field-selector type=Warning --sort-by=.lastTimestamp"
  expect_cmd "helm history zenitcast -n zenitcast --max 3"
  expect_out "PVC Pending: no (default) StorageClass"
  expect_out "--pull-secret NAME"
  expect_out "kubectl -n zenitcast logs deploy/zenitcast-app"
  expect_out "kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key"
  expect_no_out "NetworkPolicy"
  expect_no_cmd "rollout status"
  expect_no_cmd "helm test"
  expect_no_out "Setup key"
}

case_install_fails_external_db() {
  run STUB_INSTALL_FAIL=yes STUB_NS=yes -- --yes --external-db my-db
  expect_fail
  expect_out "NetworkPolicy lets the app reach PostgreSQL and Redis only in private"
  expect_no_out "check-key"
}

case_pending_release() {
  run STUB_RELEASE=yes STUB_RELEASE_STATUS=pending-upgrade -- --yes
  expect_fail
  expect_out "is pending-upgrade"
  expect_out "helm rollback zenitcast -n zenitcast"
  expect_no_install
  expect_no_cmd "exec zenitcast-postgresql-0"
  run STUB_RELEASE=yes STUB_RELEASE_STATUS=pending-install -- --yes
  expect_fail
  expect_out "helm uninstall zenitcast -n zenitcast"
  expect_no_install
  # --status still reports a pending release.
  run STUB_RELEASE=yes STUB_RELEASE_STATUS=pending-upgrade -- --status
  expect_no_out "helm rollback"
}

case_tls_choice_required() {
  # Two Ready issuers, none chosen: no silent http-only Ingress.
  run STUB_ISSUERS="letsencrypt staging" -- --yes --domain cast.example.org
  expect_fail
  expect_out "choose TLS: --cert-manager-issuer NAME, --tls-secret NAME, --no-tls, or --tls-upstream (TLS terminated in front of the cluster)"
  expect_no_install
  # No cert-manager at all.
  run STUB_ISSUERS= -- --yes --domain cast.example.org
  expect_fail
  expect_out "choose TLS:"
}

case_tls_single_ready_issuer() {
  # Only one issuer is Ready: it is used and named in the summary.
  run STUB_ISSUERS="letsencrypt staging:False" -- --yes --domain cast.example.org
  expect_status 0
  expect_out "TLS:         certificate from ClusterIssuer letsencrypt (the only Ready ClusterIssuer)"
  expect_install --set-string ingress.tls.clusterIssuer=letsencrypt --set-string publicUrl=https://cast.example.org
  expect_out "--cert-manager-issuer letsencrypt --yes"
}

case_tls_upstream() {
  run -- --yes --domain cast.example.org --tls-upstream
  expect_status 0
  expect_out "TLS:         none on the Ingress (terminated in front of the cluster)"
  expect_install --set-string publicUrl=https://cast.example.org --set-string ingress.tls.secretName= \
    --set-string ingress.tls.clusterIssuer=
  expect_out "--tls-upstream --yes"
  expect_no_cmd "wait certificate"
}

case_issuer_checks() {
  run STUB_ISSUERS="letsencrypt staging" -- --yes --domain cast.example.org --cert-manager-issuer prod
  expect_fail
  expect_out "ClusterIssuer prod not found (available: letsencrypt staging)"
  expect_no_install
  run STUB_ISSUERS= -- --yes --domain cast.example.org --cert-manager-issuer letsencrypt
  expect_fail
  expect_out "cert-manager is not installed"
  expect_no_install
  run STUB_ISSUERS="letsencrypt:False" -- --yes --domain cast.example.org --cert-manager-issuer letsencrypt
  expect_status 0
  expect_out "warning: ClusterIssuer letsencrypt is not Ready"
  # A dry run checks nothing.
  run STUB_ISSUERS= -- --yes --dry-run --domain cast.example.org --cert-manager-issuer letsencrypt
  expect_status 0
}

case_issuer_not_ready_label() {
  local a
  a="$(answers "" "" cast.example.org 1 "" "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_ISSUERS="letsencrypt:False staging" --
  expect_status 0
  expect_out "certificate from cert-manager ClusterIssuer letsencrypt (not ready)"
  expect_out "certificate from cert-manager ClusterIssuer staging"
  expect_no_out "ClusterIssuer staging (not ready)"
}

case_certificate_timeout() {
  run STUB_INGRESS_HOST=cast.example.org STUB_CERT_FAIL=yes -- --yes --domain cast.example.org --cert-manager-issuer letsencrypt
  expect_status 0
  expect_out "certificate zenitcast-tls is not ready yet: Issuing certificate as Secret does not exist"
  expect_out "kubectl -n zenitcast describe certificate zenitcast-tls"
  expect_out "kubectl -n zenitcast get challenges"
  expect_out "works once DNS points to the ingress controller"
}

case_tls_secret_missing() {
  run -- --yes --domain cast.example.org --tls-secret cast-tls
  expect_status 0
  expect_out "warning: no Secret cast-tls of type kubernetes.io/tls in namespace zenitcast"
  run STUB_TLS_SECRET_TYPE=kubernetes.io/tls -- --yes --domain cast.example.org --tls-secret cast-tls
  expect_status 0
  expect_no_out "no Secret cast-tls"
}

case_ingress_class_resolution() {
  run -- --yes --domain cast.example.org --ingress-class haproxy --no-tls
  expect_fail
  expect_out "IngressClass haproxy not found (available: nginx traefik"
  expect_no_install
  # No default class: the only class is used, with a warning.
  run STUB_INGRESSCLASSES="traefik:traefik.io/ingress-controller:" -- --yes --domain cast.example.org --no-tls
  expect_status 0
  expect_install --set-string ingress.className=traefik
  expect_out "no IngressClass is marked as cluster default: using the only one, traefik"
  # Two classes, none the default: warn, no class set.
  run STUB_INGRESSCLASSES="a:x: b:y:" -- --yes --domain cast.example.org --no-tls
  expect_status 0
  expect_out "none is the cluster default (available: a b)"
  expect_no_install_arg ingress.className ingress.nginxAnnotations
  # IngressClasses not readable (namespace admin): the chart's name-based
  # default decides, so it never needs the cluster-scoped lookup.
  run STUB_INGRESSCLASSES_FORBIDDEN=yes -- --yes --domain cast.example.org --ingress-class nginx --no-tls
  expect_status 0
  expect_install --set-string ingress.className=nginx
  expect_no_install_arg ingress.nginxAnnotations
}

case_ingress_not_picked_up() {
  run STUB_INGRESS_HOST=cast.example.org STUB_INGRESS_LB= -- --yes --domain cast.example.org --no-tls
  expect_status 0
  expect_out "no ingress controller has picked it up"
  expect_out "kubectl get ingressclass"
  run STUB_INGRESS_HOST=cast.example.org -- --yes --domain cast.example.org --no-tls
  expect_no_out "no ingress controller has picked it up"
}

case_upgrade_backup() {
  run STUB_RELEASE=yes -- --yes
  expect_status 0
  expect_out "Chart:       0.3.0 -> 0.3.0 (app v0.1.0 -> v0.1.0)"
  expect_cmd "kubectl -n zenitcast exec zenitcast-postgresql-0 -- sh -c pg_dump -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -Fc"
  local f
  f="$(find "$cwd" -name 'zenitcast-zenitcast-*.dump' | head -n 1)"
  if [ -z "$f" ]; then
    fail "no dump file in the working directory"
  else
    case "$(basename "$f")" in
      zenitcast-zenitcast-[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]-[0-9][0-9][0-9][0-9].dump) ;;
      *) fail "unexpected dump name $(basename "$f")" ;;
    esac
    [ "$(mode "$f")" = 600 ] || fail "dump mode $(mode "$f"), expected 600"
    [ "$(cat "$f")" = PGDMP-test ] || fail "dump content"
  fi
  expect_out "Database backup: ./zenitcast-zenitcast-"
  expect_out "pg_restore -U"
  # The dump comes before the upgrade.
  local dump_line install_line_no
  dump_line="$(grep -n 'exec zenitcast-postgresql-0' "$log" | head -n 1 | cut -d: -f1)"
  install_line_no="$(grep -n '^helm upgrade --install' "$log" | head -n 1 | cut -d: -f1)"
  [ -n "$dump_line" ] && [ -n "$install_line_no" ] && [ "$dump_line" -lt "$install_line_no" ] ||
    fail "dump not before helm upgrade"
}

case_upgrade_backup_options() {
  run STUB_RELEASE=yes -- --yes --backup "$work/my.dump"
  expect_status 0
  [ -f "$work/my.dump" ] || fail "--backup file missing"
  expect_out "Backup:      database dump to $work/my.dump"
  # An existing file is never overwritten or deleted.
  run STUB_RELEASE=yes -- --yes --backup "$work/my.dump"
  expect_fail
  expect_out "exists already"
  expect_no_install
  [ -f "$work/my.dump" ] && [ "$(cat "$work/my.dump")" = PGDMP-test ] || fail "existing backup was modified or deleted"
  run STUB_RELEASE=yes -- --yes --no-backup
  expect_status 0
  expect_out "Backup:      none (--no-backup)"
  expect_no_cmd "pg_dump"
  run STUB_RELEASE=yes -- --yes --dry-run
  expect_status 0
  expect_out "Dry run: the database would be backed up first"
  expect_no_cmd "exec zenitcast-postgresql-0"
  [ -z "$(ls "$cwd")" ] || fail "dry run wrote a file"
  run STUB_RELEASE=yes STUB_DUMP_FAIL=yes -- --yes
  expect_fail
  expect_out "database backup failed: upgrade aborted"
  expect_no_install
  [ -z "$(ls "$cwd")" ] || fail "failed dump left a file"
  run STUB_RELEASE=yes -- --yes --backup x.dump --no-backup
  expect_fail
  expect_out "use either --backup or --no-backup"
}

case_upgrade_backup_interactive() {
  local a
  # namespace, chart version, backup: n, confirm.
  a="$(answers "" "" n "")"
  run ZENITCAST_INSTALL_TTY="$a" STUB_RELEASE=yes --
  expect_status 0
  expect_out "before the upgrade? [Y/n]"
  expect_out "Backup:      none (declined)"
  expect_no_cmd "pg_dump"
}

case_upgrade_external_db_reminder() {
  run STUB_RELEASE=yes STUB_NO_PG=yes STUB_VALUES='{"publicUrl":"","secrets":{"existingSecret":"my-db"}}' -- --yes
  expect_status 0
  expect_out "external database: back it up yourself"
  expect_out "Reminder: back up your external database"
  expect_no_cmd "pg_dump"
}

case_upgrade_downgrade_warning() {
  run STUB_RELEASE=yes STUB_CHART=zenitcast-0.4.0 -- --yes --version 0.3.0 --no-backup
  expect_status 0
  expect_out "Chart:       0.4.0 -> 0.3.0 (app v0.1.0 -> v0.2.0)"
  expect_out "warning: this is a downgrade (chart 0.4.0 -> 0.3.0)"
  run STUB_RELEASE=yes STUB_CHART=zenitcast-0.3.0-edge.9 -- --yes --version 0.3.0-edge.20 --no-backup
  expect_no_out "downgrade"
  run STUB_RELEASE=yes STUB_CHART=zenitcast-0.3.0 -- --yes --version 0.3.0-edge.20 --no-backup
  expect_out "this is a downgrade"
}

case_setup_status() {
  run STUB_SETUP=false -- --yes
  expect_status 0
  expect_cmd "kubectl -n zenitcast exec deploy/zenitcast-app -- curl -fsS --max-time 10 http://127.0.0.1:8080/api/setup/status"
  expect_out "2. Setup already done: sign in with your admin account"
  expect_no_out "test-setup-key"
  expect_no_cmd "jsonpath={.data.setup-key}"
  run STUB_SETUP=true -- --yes
  expect_out "Setup key: test-setup-key"
  # Status unknown: the key is shown.
  run STUB_SETUP=error -- --yes
  expect_out "Setup key: test-setup-key"
}

case_redirect_uris() {
  run STUB_INGRESS_HOST=cast.example.org -- --yes --domain cast.example.org --cert-manager-issuer letsencrypt
  expect_status 0
  expect_out "3. Connect platforms"
  local p
  for p in linkedin x reddit meta; do
    expect_out "https://cast.example.org/api/oauth/${p}/callback"
  done
  expect_out "Mastodon registers itself"
  expect_out "docs/USER_GUIDE.md, section 10"
  expect_no_out "need an HTTPS redirect URL"
  # Port-forward (localhost): no warning.
  run -- --yes
  expect_out "http://localhost:8080/api/oauth/linkedin/callback"
  expect_no_out "need an HTTPS redirect URL"
}

case_http_redirect_warning() {
  run STUB_SVC_TYPE=NodePort STUB_NODEPORT=30080 -- --yes --service-type NodePort --node-port 30080
  expect_status 0
  expect_out "http://10.0.0.5:30080/api/oauth/x/callback"
  expect_out "warning: LinkedIn, X and Meta need an HTTPS redirect URL"
}

start=$SECONDS
t "non-interactive defaults" case_defaults
t "no terminal behaves like --yes" case_no_tty_without_yes
t "--domain with --cert-manager-issuer" case_domain_issuer
t "--domain with --ingress-class and --no-tls" case_domain_no_tls
t "--service-type NodePort --node-port 30080" case_nodeport
t "NodePort with --public-url sets no address" case_nodeport_explicit_url
t "NodePort without a known port keeps the hint" case_nodeport_unknown_address
t "--node-port auto implies NodePort" case_node_port_implies_type
t "LoadBalancer outside a checkout" case_loadbalancer
t "LoadBalancer without an address yet" case_loadbalancer_pending
t "LoadBalancer with an IPv6 address" case_loadbalancer_ipv6
t "--no-ingress" case_no_ingress
t "upgrade: NodePort to LoadBalancer drops the node port" case_upgrade_nodeport_to_loadbalancer
t "interactive: upgrade with --reconfigure" case_interactive_reconfigure_ingress
t "interactive: IngressClasses and StorageClasses not listable" case_forbidden_lists
t "piped script (curl | bash) inside the checkout" case_piped_script
t "interactive: IngressClass and issuer" case_interactive_ingress
t "interactive: Enter accepts defaults" case_interactive_defaults
t "interactive: --domain given, class and no TLS" case_interactive_domain_given
t "interactive: NodePort" case_interactive_nodeport
t "interactive: NodePort, public URL declined" case_interactive_nodeport_keep_url
t "interactive: --reconfigure to none resets the public URL" case_interactive_none_resets_url
t "upgrade: --domain, existing Ingress without TLS" case_upgrade_domain_without_tls
t "upgrade: --domain, existing ClusterIssuer" case_upgrade_domain_with_issuer
t "upgrade: --domain, TLS in front of the cluster" case_upgrade_domain_tls_in_front
t "upgrade: --domain, explicit TLS option wins" case_upgrade_domain_explicit_tls_wins
t "upgrade: stale Ingress URL with NodePort is replaced" case_upgrade_stale_ingress_url
t "upgrade: own public URL is kept" case_upgrade_keeps_custom_url
t "upgrade: NodePort beside the Ingress keeps the URL" case_upgrade_nodeport_keeps_ingress
t "helm test fails" case_helm_test_fails
t "--skip-test" case_skip_test
t "--status" case_status
t "--status: not installed" case_status_not_installed
t "--status with install options" case_status_with_install_option
t "--uninstall --yes keeps data" case_uninstall_yes
t "--uninstall without terminal needs --yes" case_uninstall_needs_confirmation
t "interactive: --uninstall" case_uninstall_interactive
t "--uninstall --purge --yes" case_uninstall_purge_yes
t "interactive: --uninstall --purge typed confirmation" case_uninstall_purge_typed
t "--uninstall --purge in a system namespace" case_uninstall_purge_system_namespace
t "--uninstall: release gone, leftovers listed" case_uninstall_leftovers
t "--uninstall --dry-run" case_uninstall_dry_run
t "--uninstall: no namespace" case_uninstall_no_namespace
t "invalid: --purge without --uninstall" case_purge_needs_uninstall
t "--uninstall --purge keeps a shared namespace" case_uninstall_purge_keeps_shared_namespace
t "--uninstall --purge: nothing of ZenitCast in namespace" case_uninstall_purge_nothing_ours
t "--uninstall --purge: --external-db Secret untouched" case_uninstall_external_secret_untouched
t "upgrade: --no-ingress with NodePort" case_upgrade_no_ingress_keeps_nodeport_url
t "--values with publicUrl" case_values_file_public_url
t "interactive: no IngressClass in cluster" case_interactive_no_ingressclass
t "interactive: answer no at confirmation" case_interactive_abort
t "interactive: input closed" case_interactive_input_closed
t "interactive: no default StorageClass" case_no_storageclass_warning
t "interactive: upgrade keeps access" case_upgrade_keeps_access
t "outside checkout: --devel fallback" case_devel_fallback
t "outside checkout: newest release" case_stable_release
t "explicit --version" case_explicit_version
t "invalid: bad host" case_invalid_host
t "--public-url with port and IPv6, invalid URL" case_public_url_forms
t "invalid: node port 99999" case_invalid_node_port
t "invalid: node port with LoadBalancer" case_node_port_wrong_type
t "invalid: --tls-secret and --cert-manager-issuer" case_two_tls_options
t "invalid: TLS option without --domain" case_tls_without_domain
t "invalid: --domain and --no-ingress" case_domain_and_no_ingress
t "invalid: --version and --devel" case_version_and_devel
t "invalid: service type" case_bad_service_type
t "invalid: unknown option" case_unknown_option
t "--dry-run changes nothing" case_dry_run
t "--help" case_help
t "helm install fails: diagnosis" case_install_fails_diagnose
t "helm install fails with --external-db: NetworkPolicy hint" case_install_fails_external_db
t "pending release is refused with the recovery command" case_pending_release
t "--yes --domain needs a TLS choice" case_tls_choice_required
t "--yes --domain uses the single Ready ClusterIssuer" case_tls_single_ready_issuer
t "--tls-upstream" case_tls_upstream
t "cert-manager: unknown issuer, missing CRD, not Ready" case_issuer_checks
t "interactive: not-ready ClusterIssuer is marked" case_issuer_not_ready_label
t "certificate not ready in time: warning" case_certificate_timeout
t "--tls-secret that does not exist: warning" case_tls_secret_missing
t "IngressClass: unknown, only class, no default" case_ingress_class_resolution
t "Ingress without an address: warning" case_ingress_not_picked_up
t "upgrade: database dump before helm upgrade" case_upgrade_backup
t "upgrade: --backup, --no-backup, --dry-run, failed dump" case_upgrade_backup_options
t "interactive: upgrade, backup declined" case_upgrade_backup_interactive
t "upgrade with an external database: reminder" case_upgrade_external_db_reminder
t "upgrade: downgrade warning" case_upgrade_downgrade_warning
t "next steps: setupRequired true, false, unknown" case_setup_status
t "next steps: OAuth redirect URIs" case_redirect_uris
case_newline_injection() {
  run -- --yes --namespace $'zenitcast\nbad'
  expect_fail
  expect_out "invalid --namespace"
  expect_no_install
  run -- --yes --domain $'cast.example.org\nbad'
  expect_fail
  expect_out "invalid --domain"
  expect_no_install
}

t "next steps: http public URL warning" case_http_redirect_warning
t "invalid: newline injection in names" case_newline_injection

echo
echo "$passed passed, $failed failed ($((SECONDS - start))s)"
if [ "$failed" -gt 0 ]; then
  printf 'failed: %s\n' "${failed_cases[@]}"
  exit 1
fi
