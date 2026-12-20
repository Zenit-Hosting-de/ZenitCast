#!/usr/bin/env bash
# Installs or upgrades ZenitCast in a Kubernetes cluster with one command:
# namespace (Pod Security Standard "restricted"), Helm chart with bundled
# PostgreSQL and Valkey and generated secrets, then prints how to log in.
#
# With a terminal it asks a few questions (namespace, how the web UI is
# reached: Ingress, NodePort, LoadBalancer or port-forward, TLS, chart
# version); every answer can also be given as an option, and --yes skips all
# questions (for scripts and CI).
#
# Run it again to upgrade: earlier settings are kept, new options are added.
# --status shows the installation, --uninstall removes it (data is kept unless
# --purge is given as well).
# Nothing secret is written to files; the setup key is shown on the terminal
# of the admin running this script.
#
# Usage: deploy/install.sh [options]   (see --help)
set -euo pipefail

# The whole script is one compound command: bash reads it completely before
# running anything, so "curl ... | bash" never runs a truncated download and no
# command can swallow the rest of the script from stdin.
{

release=zenitcast
oci_chart=oci://ghcr.io/zenit-hosting-de/charts/zenitcast
raw_url=https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/install.sh

namespace=zenitcast
namespace_given=false
domain=""
ingress_class=""
tls_secret=""
issuer=""
no_tls=false
tls_upstream=false
no_ingress=false
service_type=""
node_port=""
public_url=""
version=""
devel=false
image_tag=""
external_secret=""
pull_secret=""
values_file=""
dry_run=false
assume_yes=false
reconfigure=false
skip_test=false
action=install
purge=false
backup_file=""
no_backup=false

usage() {
  cat <<EOF
Install or upgrade ZenitCast with Helm (app, worker, PostgreSQL, Valkey, secrets).

Usage: install.sh [options]
       install.sh --status [--namespace NAME]
       install.sh --uninstall [--purge] [--namespace NAME] [--yes]

Without options and with a terminal, the script asks for everything it needs
(Enter accepts the default shown in [brackets]). Options answer the matching
question in advance; --yes asks nothing and uses defaults for the rest.

Access to the web UI (default: no Ingress, reach it with kubectl port-forward):
  --domain HOST               create an Ingress for HOST, public URL https://HOST
                              (on upgrade the TLS of the existing Ingress decides
                              between https:// and http://)
  --ingress-class NAME        IngressClass, e.g. nginx or traefik (default: the cluster
                              default class, else the only class)
  --cert-manager-issuer NAME  let the cert-manager ClusterIssuer NAME issue the certificate
  --tls-secret NAME           existing TLS Secret for HOST
  --no-tls                    plain HTTP on the Ingress, public URL http://HOST
  --tls-upstream              no TLS on the Ingress, TLS is terminated in front of the
                              cluster (e.g. a load balancer); public URL https://HOST
                              A new installation with --domain and --yes needs one of
                              the four TLS options, unless exactly one cert-manager
                              ClusterIssuer is Ready (then that one is used)
  --no-ingress                remove/skip the Ingress; without NodePort or LoadBalancer
                              the public URL falls back to the chart default
                              (http://localhost:8080, port-forward)
  --service-type TYPE         ClusterIP (default), NodePort or LoadBalancer
  --node-port N               fixed NodePort 30000-32767 ("auto": let Kubernetes pick);
                              implies --service-type NodePort
  --public-url URL            public URL of the web UI if it differs from the above
                              (a publicUrl in the --values file counts as given).
                              Without it, NodePort and LoadBalancer get the address
                              found after the install (asked with a terminal)

Chart and images:
  --version X.Y.Z             chart version from ghcr.io (default: the chart of this
                              checkout, outside a checkout the newest release, or the
                              newest pre-release if no release exists yet)
  --devel                     use the newest pre-release chart from ghcr.io
  --image-tag TAG             image tag (default: the chart's appVersion)
  --pull-secret NAME          image pull secret for a private registry
  --values FILE               further chart values (see deploy/helm/zenitcast/README.md)

Other:
  --namespace NAME            namespace (default: zenitcast)
  --external-db SECRET        use an external PostgreSQL and Redis: SECRET must hold
                              database-url, redis-url and encryption-key (optional
                              setup-key); the bundled services are not installed
  --reconfigure               on upgrade, ask the access questions again
  --backup FILE               on upgrade, dump the bundled PostgreSQL to FILE first
                              (default: ./zenitcast-NAMESPACE-YYYY-MM-DD-HHMM.dump; with a
                              terminal you are asked, --yes dumps; a failed dump aborts)
  --no-backup                 on upgrade, skip the database dump
  --skip-test                 do not run "helm test" after the install
  -y, --yes, --non-interactive
                              ask nothing, use options and defaults
  --dry-run                   show what would be done, change nothing
  -h, --help                  show this help

Status and removal (only --namespace, --yes and --dry-run apply):
  --status                    show release, chart and app version, pods and the address
  --uninstall                 remove the release (asks first; --yes skips the question).
                              The Secret with the encryption key and the volumes of
                              PostgreSQL and Valkey are kept; the commands to delete
                              them are printed
  --purge                     with --uninstall: also delete that Secret, the volumes
                              and the namespace; ALL DATA IS LOST. With a terminal you
                              confirm by typing the namespace name. The namespace is
                              kept if it holds anything else (other releases, pods,
                              PVCs, the --external-db Secret)

Environment:
  ZENITCAST_INSTALL_TTY       file the answers are read from (default: /dev/tty)
  ZENITCAST_INSTALL_LB_WAIT   seconds to wait for a LoadBalancer or Ingress address (120)
  ZENITCAST_INSTALL_CERT_WAIT seconds to wait for the cert-manager certificate (180)

Examples:
  curl -fsSL ${raw_url} | bash
  curl -fsSL ${raw_url} | bash -s -- --domain cast.example.org --cert-manager-issuer letsencrypt --yes
  ./deploy/install.sh
  ./deploy/install.sh --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt
  ./deploy/install.sh --service-type NodePort --node-port 30080 --yes
  ./deploy/install.sh --service-type LoadBalancer --yes
  ./deploy/install.sh --reconfigure        (upgrade and choose the access again)
  ./deploy/install.sh --status
  ./deploy/install.sh --uninstall
EOF
}

die() {
  echo "error: $*" >&2
  exit 1
}

warn() {
  echo "warning: $*" >&2
}

# Reads the value of an option given as "--opt value" or "--opt=value".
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
    --dry-run | --no-tls | --tls-upstream | --no-ingress | --devel | -y | --yes | --non-interactive | \
      --reconfigure | --skip-test | --status | --uninstall | --purge | --no-backup)
      case "$opt" in
        --dry-run) dry_run=true ;;
        --no-tls) no_tls=true ;;
        --tls-upstream) tls_upstream=true ;;
        --no-backup) no_backup=true ;;
        --no-ingress) no_ingress=true ;;
        --devel) devel=true ;;
        --reconfigure) reconfigure=true ;;
        --skip-test) skip_test=true ;;
        --purge) purge=true ;;
        --status | --uninstall)
          [ "$action" = install ] || [ "$action" = "${opt#--}" ] || die "use either --status or --uninstall"
          action="${opt#--}"
          ;;
        *) assume_yes=true ;;
      esac
      shift
      continue
      ;;
    --namespace | --domain | --ingress-class | --tls-secret | --cert-manager-issuer | --version | \
      --image-tag | --external-db | --pull-secret | --values | --service-type | --node-port | --public-url | \
      --backup)
      need_value "$opt" "${2:-}"
      ;;
    *) die "unknown option $opt (see --help)" ;;
  esac
  case "$opt" in
    --namespace)
      namespace="$2"
      namespace_given=true
      ;;
    --domain) domain="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')" ;;
    --ingress-class) ingress_class="$2" ;;
    --tls-secret) tls_secret="$2" ;;
    --cert-manager-issuer) issuer="$2" ;;
    --version) version="${2#v}" ;;
    --image-tag) image_tag="$2" ;;
    --external-db) external_secret="$2" ;;
    --pull-secret) pull_secret="$2" ;;
    --values) values_file="$2" ;;
    --service-type) service_type="$2" ;;
    --node-port) node_port="$2" ;;
    --public-url) public_url="$2" ;;
    --backup) backup_file="$2" ;;
  esac
  shift 2
done

# Plain names only: they end up on helm and kubectl command lines.
check_name() {
  [[ $2 =~ $3 ]] || die "invalid $1: $2"
}
matches() {
  [[ $1 =~ $2 ]]
}
dns_label='^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$'
dns_name='^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$'
host_re='^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)*[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$'
version_re='^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
node_port_re='^(auto|3[0-2][0-9]{3})$'

valid_node_port() {
  matches "$1" "$node_port_re" || return 1
  [ "$1" = auto ] || { [ "$1" -ge 30000 ] && [ "$1" -le 32767 ]; }
}

check_name --namespace "$namespace" "$dns_label"
[ -z "$domain" ] || check_name --domain "$domain" "$host_re"
[ -z "$ingress_class" ] || check_name --ingress-class "$ingress_class" "$dns_name"
[ -z "$tls_secret" ] || check_name --tls-secret "$tls_secret" "$dns_name"
[ -z "$issuer" ] || check_name --cert-manager-issuer "$issuer" "$dns_name"
[ -z "$version" ] || check_name --version "$version" "$version_re"
[ -z "$image_tag" ] || check_name --image-tag "$image_tag" '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$'
[ -z "$external_secret" ] || check_name --external-db "$external_secret" "$dns_name"
[ -z "$pull_secret" ] || check_name --pull-secret "$pull_secret" "$dns_name"
[ -z "$public_url" ] || check_name --public-url "$public_url" '^https?://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$'
[ -z "$values_file" ] || [ -f "$values_file" ] || die "--values: file not found: $values_file"
[ -z "$node_port" ] || valid_node_port "$node_port" || die "invalid --node-port: $node_port (30000-32767 or auto)"
case "$service_type" in
  "" | ClusterIP | NodePort | LoadBalancer) ;;
  *) die "invalid --service-type: $service_type (ClusterIP, NodePort or LoadBalancer)" ;;
esac
if [ -n "$node_port" ]; then
  [ -n "$service_type" ] || service_type=NodePort
  [ "$service_type" = NodePort ] || die "--node-port needs --service-type NodePort"
fi
# count_tls: sets tls_options, the number of TLS choices given (0 or 1 is valid).
count_tls() {
  tls_options=0
  [ -z "$tls_secret" ] || tls_options=$((tls_options + 1))
  [ -z "$issuer" ] || tls_options=$((tls_options + 1))
  [ "$no_tls" = false ] || tls_options=$((tls_options + 1))
  [ "$tls_upstream" = false ] || tls_options=$((tls_options + 1))
}
count_tls
if [ "$tls_options" -gt 1 ]; then
  die "use only one of --tls-secret, --cert-manager-issuer, --no-tls and --tls-upstream"
fi
if [ -z "$domain" ] && { [ -n "$ingress_class" ] || [ "$tls_options" -gt 0 ]; }; then
  die "--ingress-class, --tls-secret, --cert-manager-issuer, --no-tls and --tls-upstream need --domain"
fi
if [ -n "$backup_file" ] && [ "$no_backup" = true ]; then
  die "use either --backup or --no-backup"
fi
if [ -n "$domain" ] && [ "$no_ingress" = true ]; then
  die "use either --domain or --no-ingress"
fi
if [ -n "$version" ] && [ "$devel" = true ]; then
  die "use either --version or --devel"
fi
if [ "$purge" = true ] && [ "$action" != uninstall ]; then
  die "--purge needs --uninstall"
fi
if [ "$action" != install ]; then
  if [ -n "${domain}${ingress_class}${tls_secret}${issuer}${service_type}${node_port}${public_url}${version}${image_tag}${external_secret}${pull_secret}${values_file}" ] ||
    [ "$no_tls" = true ] || [ "$tls_upstream" = true ] || [ "$no_ingress" = true ] || [ "$devel" = true ] ||
    [ "$reconfigure" = true ] || [ "$skip_test" = true ] || [ -n "$backup_file" ] || [ "$no_backup" = true ]; then
    die "--${action} takes only --namespace, --yes and --dry-run"
  fi
fi

# Was the access to the web UI given as options?
access=""
if [ -n "$domain" ]; then
  access=ingress
elif [ "$service_type" = NodePort ]; then
  access=nodeport
elif [ "$service_type" = LoadBalancer ]; then
  access=loadbalancer
elif [ "$no_ingress" = true ] || [ "$service_type" = ClusterIP ]; then
  access=none
fi

# --- Questions -----------------------------------------------------------------
# Answers are read from the terminal (fd 3), also when the script itself comes
# from a pipe (curl ... | bash). ZENITCAST_INSTALL_TTY names another file.
interactive=false
tty_file="${ZENITCAST_INSTALL_TTY:-/dev/tty}"
if [ "$assume_yes" = false ] && { exec 3<"$tty_file"; } 2>/dev/null; then
  interactive=true
fi
echo_answers=false
[ "$interactive" = false ] || [ -t 3 ] || echo_answers=true

# ask VAR QUESTION [DEFAULT]: Enter keeps DEFAULT.
ask() {
  local _q="$2" _def="${3:-}" _a=""
  if [ -n "$_def" ]; then printf '%s [%s]: ' "$_q" "$_def"; else printf '%s: ' "$_q"; fi
  if ! IFS= read -r _a <&3; then
    if [ -z "$_a" ]; then
      echo
      die "no answer (input closed); use --yes to install without questions"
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

# menu TITLE DEFAULT_INDEX ITEM...: sets menu_choice (1-based).
menu_choice=0
menu() {
  local _title="$1" _def="$2" _i=1 _item _sel
  shift 2
  echo
  echo "$_title"
  for _item in "$@"; do
    printf '  %d) %s\n' "$_i" "$_item"
    _i=$((_i + 1))
  done
  while :; do
    ask _sel "Choose 1-$#" "$_def"
    case "$_sel" in
      "" | *[!0-9]*) ;;
      *)
        if [ "$_sel" -ge 1 ] && [ "$_sel" -le $# ]; then
          menu_choice="$_sel"
          return 0
        fi
        ;;
    esac
    echo "  please enter a number between 1 and $#"
  done
}

# --- Tools and cluster ---------------------------------------------------------
command -v kubectl >/dev/null 2>&1 || die "kubectl not found (https://kubernetes.io/docs/tasks/tools/)"
command -v helm >/dev/null 2>&1 || die "helm not found (https://helm.sh/docs/intro/install/)"

# --reset-then-reuse-values and --hide-secret need Helm 3.14 or newer.
helm_version="$(helm version --template '{{.Version}}' 2>/dev/null || true)"
helm_major="$(printf '%s' "$helm_version" | sed -n 's/^v\([0-9][0-9]*\).*/\1/p')"
helm_minor="$(printf '%s' "$helm_version" | sed -n 's/^v[0-9][0-9]*\.\([0-9][0-9]*\).*/\1/p')"
if [ -z "$helm_major" ] || [ -z "$helm_minor" ] || [ "$helm_major" -lt 3 ] ||
  { [ "$helm_major" -eq 3 ] && [ "$helm_minor" -lt 14 ]; }; then
  die "helm 3.14 or newer is required (found: ${helm_version:-unknown})"
fi

context="$(kubectl config current-context 2>/dev/null || true)"
kubectl version --request-timeout=15s >/dev/null 2>&1 ||
  die "cannot reach the cluster of kube context '${context:-none}' (check kubectl config)"
echo "Cluster: kube context '${context:-default}'"

if [ "$interactive" = true ] && [ "$action" = install ]; then
  echo "Answer the questions below; Enter accepts the default in [brackets]."
  echo
fi

# --- Namespace and existing installation ---------------------------------------
if [ "$interactive" = true ] && [ "$namespace_given" = false ] && [ "$action" = install ]; then
  while :; do
    ask namespace "Namespace" "$namespace"
    matches "$namespace" "$dns_label" && break
    echo "  not a valid namespace name (lower case letters, digits and -)"
    namespace=zenitcast
  done
fi

ns_exists=false
if kubectl get namespace "$namespace" >/dev/null 2>&1; then
  ns_exists=true
fi
upgrade=false
release_status=""
if [ "$ns_exists" = true ] && release_json="$(helm status "$release" -n "$namespace" -o json 2>/dev/null)"; then
  upgrade=true
  # .info.status; "info" comes before any other object with a status key.
  if command -v jq >/dev/null 2>&1; then
    release_status="$(printf '%s' "$release_json" | jq -r '.info.status // empty' 2>/dev/null || true)"
  else
    release_status="$(printf '%s' "$release_json" | sed -n 's/.*"info":{//p' |
      grep -o '"status":"[^"]*"' | head -n 1 | sed 's/^"status":"//; s/"$//' || true)"
  fi
fi
# A release that is still pending (an interrupted helm run, or one running right
# now) blocks every further helm upgrade: say how to get out of it.
if [ "$action" = install ]; then
  case "$release_status" in
    pending-install)
      echo "error: release ${release} in namespace ${namespace} is pending-install: its first installation" >&2
      echo "never completed (interrupted, or another helm run is still busy). If no helm run is" >&2
      echo "active, remove the incomplete release and run this script again:" >&2
      echo "  helm uninstall ${release} -n ${namespace}" >&2
      exit 1
      ;;
    pending-upgrade | pending-rollback)
      echo "error: release ${release} in namespace ${namespace} is ${release_status}: an earlier helm run" >&2
      echo "was interrupted (or is still busy). If no helm run is active, return to the last good" >&2
      echo "revision and run this script again:" >&2
      echo "  helm rollback ${release} -n ${namespace}" >&2
      echo "  (helm history ${release} -n ${namespace} lists the revisions)" >&2
      exit 1
      ;;
  esac
fi

# --- Checkout, installed values and address --------------------------------------
# BASH_SOURCE is empty with "curl ... | bash": then there is no checkout (and $0
# is just "bash", so the current directory must not be taken for one).
script_path="${BASH_SOURCE[0]:-}"
script_dir=""
[ -z "$script_path" ] || [ ! -f "$script_path" ] ||
  script_dir="$(cd "$(dirname "$script_path")" 2>/dev/null && pwd || true)"
local_chart=""
if [ -n "$script_dir" ] && [ -f "$script_dir/helm/zenitcast/Chart.yaml" ]; then
  local_chart="$script_dir/helm/zenitcast"
fi
# This script as a command, for the hints printed at the end.
if [ -n "$local_chart" ]; then
  cmd_base="$(printf '%q' "$script_path")"
else
  cmd_base="curl -fsSL ${raw_url} | bash -s --"
fi
[ "$namespace" = zenitcast ] || cmd_base="${cmd_base} --namespace ${namespace}"

# json_str JSON KEY: the first string value of "KEY" in the compact JSON that
# helm prints with -o json (empty if there is none). Prefers jq when available.
json_str() {
  if command -v jq >/dev/null 2>&1; then
    printf '%s' "$1" | jq -r --arg k "$2" 'if type == "array" then (.[0][$k] // empty) else (.. | objects | select(has($k)) | .[$k] | strings) end' 2>/dev/null | head -n 1 || true
  else
    printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -n 1 | sed 's/^"[^"]*":"//; s/"$//' || true
  fi
}

# json_get JSON JQ_FILTER: evaluates JQ_FILTER when jq is available.
json_get() {
  printf '%s' "$1" | jq -r "$2" 2>/dev/null || true
}

# secret_backup_hint SECRET INDENT: prints how to save SECRET to a file that
# can be applied again (kubectl apply -f / kubectl create secret).
secret_backup_hint() {
  if command -v jq >/dev/null 2>&1; then
    echo "${2}(umask 077; kubectl -n ${namespace} get secret ${1} -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)"
    echo "${2}(restore: kubectl -n ${namespace} apply -f zenitcast-secret-backup.json)"
  else
    # Without jq: KEY=VALUE lines that kubectl create secret reads back.
    printf '%s\n' "${2}(umask 077; kubectl -n ${namespace} get secret ${1} -o go-template='{{range \$k, \$v := .data}}{{\$k}}={{\$v | base64decode}}{{\"\\n\"}}{{end}}' > zenitcast-secret-backup.env)"
    echo "${2}(restore: kubectl -n ${namespace} create secret generic ${1} --from-env-file=zenitcast-secret-backup.env,"
    echo "${2} the same as one --from-literal=KEY=VALUE per line)"
  fi
}

# Values of the installed release (all values, defaults included). Keys in
# helm's JSON are sorted, and ingress.tls is the only "tls" object.
existing_values=""
old_ingress=false
old_host=""
old_class=""
old_issuer=""
old_tls_secret=""
old_public_url=""
old_existing_secret=""
old_service_type=""
if [ "$upgrade" = true ]; then
  existing_values="$(helm get values "$release" -n "$namespace" --all -o json 2>/dev/null || true)"
  if command -v jq >/dev/null 2>&1; then
    [ "$(json_get "$existing_values" '.ingress.enabled // false')" = true ] && old_ingress=true
    old_host="$(json_get "$existing_values" '.ingress.host // empty')"
    old_class="$(json_get "$existing_values" '.ingress.className // empty')"
    old_issuer="$(json_get "$existing_values" '.ingress.tls.clusterIssuer // empty')"
    old_tls_secret="$(json_get "$existing_values" '.ingress.tls.secretName // empty')"
    old_public_url="$(json_get "$existing_values" '.publicUrl // empty')"
    old_existing_secret="$(json_get "$existing_values" '.secrets.existingSecret // empty')"
    old_service_type="$(json_get "$existing_values" '.service.type // empty')"
  else
    _ing="$(printf '%s' "$existing_values" | sed -n 's/.*"ingress":{//p' | sed 's/^"annotations":{[^}]*},//' || true)"
    case "$(printf '%s' "$_ing" | grep -o '"enabled":[a-z]*' | head -n 1 || true)" in
      *true) old_ingress=true ;;
    esac
    old_host="$(json_str "$_ing" host)"
    old_class="$(json_str "$_ing" className)"
    _tls="$(printf '%s' "$_ing" | grep -o '"tls":{[^}]*}' | head -n 1 || true)"
    old_issuer="$(json_str "$_tls" clusterIssuer)"
    old_tls_secret="$(json_str "$_tls" secretName)"
    old_public_url="$(json_str "$existing_values" publicUrl)"
    old_existing_secret="$(json_str "$existing_values" existingSecret)"
    old_service_type="$(json_str "$(printf '%s' "$existing_values" | sed -n 's/.*"service":{\([^}]*\)}.*/\1/p' || true)" type)"
  fi
fi

# First ExternalIP of a node, else the first InternalIP.
node_address() {
  kubectl get nodes \
    -o jsonpath='{range .items[*]}{range .status.addresses[*]}{.type}{" "}{.address}{"\n"}{end}{end}' 2>/dev/null |
    awk '$1 == "ExternalIP" && ext == "" {ext = $2} $1 == "InternalIP" && in_ip == "" {in_ip = $2}
      END {if (ext != "") print ext; else print in_ip}' || true
}

# url_host ADDRESS: IPv6 addresses in brackets.
url_host() {
  case "$1" in
    *:*) printf '[%s]' "$1" ;;
    *) printf '%s' "$1" ;;
  esac
}

# detect_access [SECONDS]: reads how the web UI is reached and sets url (public
# URL the app uses), svc_type, has_ingress, ingress_host, and for NodePort and
# LoadBalancer address (http://... once known, else empty) and address_shown
# (with placeholders). Waits up to SECONDS for the external address of a
# LoadBalancer.
detect_access() {
  local _wait="${1:-0}" _waited=0 _port _addr _lb
  url="$(kubectl -n "$namespace" get deploy "${release}-app" \
    -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="ZENITCAST_PUBLIC_URL")].value}' 2>/dev/null || true)"
  svc_type="$(kubectl -n "$namespace" get svc "${release}-app" -o jsonpath='{.spec.type}' 2>/dev/null || true)"
  has_ingress=false
  ingress_host=""
  if kubectl -n "$namespace" get ingress "${release}-app" >/dev/null 2>&1; then
    has_ingress=true
    ingress_host="$(kubectl -n "$namespace" get ingress "${release}-app" -o jsonpath='{.spec.rules[0].host}' 2>/dev/null || true)"
  fi
  address=""
  address_shown=""
  case "$svc_type" in
    NodePort)
      _port="$(kubectl -n "$namespace" get svc "${release}-app" -o jsonpath='{.spec.ports[0].nodePort}' 2>/dev/null || true)"
      _addr="$(node_address)"
      [ -z "$_addr" ] || _addr="$(url_host "$_addr")"
      address_shown="http://${_addr:-<node address>}:${_port:-<node port>}"
      [ -z "$_port" ] || [ -z "$_addr" ] || address="$address_shown"
      ;;
    LoadBalancer)
      case "$_wait" in "" | *[!0-9]*) _wait=0 ;; esac
      [ "$_wait" -eq 0 ] || echo "Waiting up to ${_wait}s for the external address of the LoadBalancer ..."
      while :; do
        _lb="$(kubectl -n "$namespace" get svc "${release}-app" \
          -o jsonpath='{.status.loadBalancer.ingress[0].ip}{.status.loadBalancer.ingress[0].hostname}' 2>/dev/null || true)"
        [ -z "$_lb" ] && [ "$_waited" -lt "$_wait" ] || break
        sleep 5
        _waited=$((_waited + 5))
      done
      [ -z "$_lb" ] || address="http://$(url_host "$_lb")"
      address_shown="${address:-http://<external address>}"
      ;;
  esac
}

# Suggests setting publicUrl to ADDRESS (unless the app already uses it).
public_hint() {
  [ "$url" != "$1" ] || return 0
  echo "   Tell ZenitCast its public URL (used in links, OAuth callbacks and login cookies):"
  echo "   ${cmd_base}${version:+ --version ${version}} --public-url $1 --yes"
}

# Prints how to open the web UI (after detect_access).
print_access() {
  if [ "$has_ingress" = true ]; then
    echo "   ${url:-http://${ingress_host}}"
    echo "   (the host name must point to your ingress controller)"
  elif [ "$svc_type" = NodePort ]; then
    echo "   ${address_shown}"
    echo "   (any node address works; open the node port in the firewall if needed)"
    public_hint "$address_shown"
  elif [ "$svc_type" = LoadBalancer ]; then
    if [ -n "$address" ]; then
      echo "   ${address}"
    else
      echo "   No external address yet (does the cluster provide LoadBalancers, e.g. MetalLB?). Look it up with:"
      echo "   kubectl -n ${namespace} get svc ${release}-app -o wide"
    fi
    public_hint "$address_shown"
  else
    echo "   kubectl -n ${namespace} port-forward svc/${release}-app 8080:80"
    echo "   then open http://localhost:8080"
  fi
}

# --- Status --------------------------------------------------------------------
show_status() {
  local _list _st _rev
  if [ "$upgrade" = false ]; then
    echo "ZenitCast is not installed in namespace ${namespace} (no Helm release ${release})."
    return 1
  fi
  _list="$(helm list -n "$namespace" --filter "^${release}\$" -o json 2>/dev/null || true)"
  if command -v jq >/dev/null 2>&1; then
    _st="$(json_get "$_list" '.[0].status // empty')"
    _rev="$(json_get "$_list" '.[0].revision // empty')"
    _updated="$(json_get "$_list" '.[0].updated // empty')"
    _chart="$(json_get "$_list" '.[0].chart // empty')"
    _app_ver="$(json_get "$_list" '.[0].app_version // empty')"
  else
    _st="$(json_str "$_list" status)"
    _rev="$(printf '%s' "$_list" | sed -n 's/.*"revision":"\{0,1\}\([0-9][0-9]*\).*/\1/p' || true)"
    _updated="$(json_str "$_list" updated)"
    _chart="$(json_str "$_list" chart)"
    _app_ver="$(json_str "$_list" app_version)"
  fi
  detect_access 0
  echo
  echo "ZenitCast in namespace ${namespace}"
  echo "  Release:     ${release}, revision ${_rev:-?}, ${_st:-unknown}"
  echo "  Updated:     ${_updated}"
  echo "  Chart:       ${_chart} (app ${_app_ver})"
  echo "  Public URL:  ${url:-unknown}"
  echo
  echo "Pods:"
  kubectl -n "$namespace" get pods -l "app.kubernetes.io/instance=${release}" 2>&1 | sed 's/^/   /' || true
  echo
  echo "Web UI:"
  print_access
  echo
  echo "Check: helm test ${release} -n ${namespace} --logs"
  echo "Upgrade: ${cmd_base}    Uninstall: ${cmd_base} --uninstall"
  [ "$_st" = deployed ]
}

# --- Uninstall -----------------------------------------------------------------
# What helm uninstall leaves on purpose: the generated Secret
# (helm.sh/resource-policy keep) and the PVCs of the StatefulSets.
kept_secrets=()
kept_pvcs=()
find_kept() {
  local _n
  kept_secrets=()
  kept_pvcs=()
  while IFS= read -r _n; do
    _n="${_n#*/}"
    # A Secret given with --external-db is never ZenitCast's to delete.
    [ -z "$_n" ] || [ "$_n" = "$old_existing_secret" ] || kept_secrets+=("$_n")
  done <<EOF
$(kubectl -n "$namespace" get secrets -l "app.kubernetes.io/instance=${release}" -o name 2>/dev/null || true)
EOF
  while IFS= read -r _n; do
    _n="${_n#*/}"
    [ -n "$_n" ] || continue
    # The worker volume belongs to the release and goes with it.
    [ "$upgrade" = false ] || [ "$_n" != "${release}-data" ] || continue
    kept_pvcs+=("$_n")
  done <<EOF
$(kubectl -n "$namespace" get pvc -l "app.kubernetes.io/instance=${release}" -o name 2>/dev/null || true)
EOF
}

# Objects in the namespace that are not ZenitCast's: --purge keeps the namespace
# then. Other Helm releases, pods and PVCs without the release label, and
# Secrets with an encryption-key that helm did not generate (--external-db).
# Anything that cannot be listed counts as foreign.
foreign=()
find_foreign() {
  local _n _out _x _ours
  foreign=()
  if _out="$(helm list -n "$namespace" -a -q 2>/dev/null)"; then
    while IFS= read -r _n; do
      [ -z "$_n" ] || [ "$_n" = "$release" ] || foreign+=("Helm release ${_n}")
    done <<EOF
$_out
EOF
  else
    foreign+=("(Helm releases could not be listed)")
  fi
  if _out="$(kubectl -n "$namespace" get pods,pvc -l "app.kubernetes.io/instance!=${release}" -o name 2>/dev/null)"; then
    while IFS= read -r _n; do
      [ -z "$_n" ] || foreign+=("$_n")
    done <<EOF
$_out
EOF
  else
    foreign+=("(pods and PVCs could not be listed)")
  fi
  # shellcheck disable=SC2016 # a Go template, not a shell expansion
  if _out="$(kubectl -n "$namespace" get secrets \
    -o go-template='{{range .items}}{{$n := .metadata.name}}{{with .data}}{{if index . "encryption-key"}}{{$n}}{{"\n"}}{{end}}{{end}}{{end}}' 2>/dev/null)"; then
    while IFS= read -r _n; do
      [ -n "$_n" ] || continue
      _ours=false
      for _x in ${kept_secrets[@]+"${kept_secrets[@]}"}; do
        [ "$_x" != "$_n" ] || _ours=true
      done
      [ "$_ours" = true ] || foreign+=("secret/${_n} (holds an encryption-key)")
    done <<EOF
$_out
EOF
  else
    foreign+=("(Secrets could not be listed)")
  fi
}

pvc_desc() {
  case "$1" in
    *postgresql*) echo "database of the bundled PostgreSQL" ;;
    *redis*) echo "queues of the bundled Valkey" ;;
    *) echo "ZenitCast data" ;;
  esac
}

print_kept() {
  local _x
  if [ ${#kept_secrets[@]} -eq 0 ] && [ ${#kept_pvcs[@]} -eq 0 ]; then
    echo "Nothing of ZenitCast is left in namespace ${namespace}. If it held nothing else:"
    echo "  kubectl delete namespace ${namespace}"
    return 0
  fi
  echo "Kept on purpose, so a new installation in namespace ${namespace} finds its data again:"
  for _x in ${kept_secrets[@]+"${kept_secrets[@]}"}; do
    echo "  Secret ${_x}: encryption key, setup key and passwords"
  done
  for _x in ${kept_pvcs[@]+"${kept_pvcs[@]}"}; do
    echo "  PVC ${_x}: $(pvc_desc "$_x")"
  done
  echo
  echo "To remove everything (ALL DATA IS LOST; delete the Secret and the volumes together,"
  echo "an old database cannot be read with a new key):"
  for _x in ${kept_secrets[@]+"${kept_secrets[@]}"}; do
    echo "  # back up first:"
    secret_backup_hint "$_x" "  "
  done
  [ ${#kept_secrets[@]} -eq 0 ] || echo "  kubectl -n ${namespace} delete secret ${kept_secrets[*]}"
  [ ${#kept_pvcs[@]} -eq 0 ] || echo "  kubectl -n ${namespace} delete pvc ${kept_pvcs[*]}"
  echo "  kubectl delete namespace ${namespace}   # if it held nothing else"
  echo "or all at once: ${cmd_base} --uninstall --purge"
}

uninstall() {
  local _keep_ns=false _ns_why="system namespace" _typed _x
  if [ "$ns_exists" = false ]; then
    echo "Namespace ${namespace} does not exist: nothing to uninstall."
    return 0
  fi
  case "$namespace" in
    default | kube-* ) _keep_ns=true ;;
  esac
  find_kept
  if [ "$upgrade" = false ] && [ ${#kept_secrets[@]} -eq 0 ] && [ ${#kept_pvcs[@]} -eq 0 ]; then
    # Nothing of ZenitCast here: never delete a namespace that is not ours.
    echo "Namespace ${namespace} holds no ZenitCast release, Secret or volume: nothing to uninstall."
    return 0
  fi
  if [ "$purge" = true ] && [ "$_keep_ns" = false ]; then
    find_foreign
    if [ ${#foreign[@]} -gt 0 ]; then
      _keep_ns=true
      _ns_why="it holds other objects: ${foreign[*]}"
    fi
  fi

  echo
  echo "Uninstall"
  echo "  Namespace:   ${namespace}"
  if [ "$upgrade" = true ]; then
    echo "  Release:     ${release} (helm uninstall: app, worker, bundled services, worker volume)"
  else
    echo "  Release:     ${release} is not installed"
  fi
  if [ "$purge" = true ]; then
    for _x in ${kept_secrets[@]+"${kept_secrets[@]}"}; do echo "  Delete:      Secret ${_x} (encryption key)"; done
    for _x in ${kept_pvcs[@]+"${kept_pvcs[@]}"}; do echo "  Delete:      PVC ${_x} ($(pvc_desc "$_x"))"; done
    if [ "$_keep_ns" = true ]; then
      echo "  Namespace:   ${namespace} is kept (${_ns_why})"
    else
      echo "  Delete:      namespace ${namespace} with everything else in it"
    fi
    echo "  ALL DATA IS LOST."
  else
    for _x in ${kept_secrets[@]+"${kept_secrets[@]}"}; do echo "  Kept:        Secret ${_x} (encryption key)"; done
    for _x in ${kept_pvcs[@]+"${kept_pvcs[@]}"}; do echo "  Kept:        PVC ${_x} ($(pvc_desc "$_x"))"; done
  fi
  [ -z "$old_existing_secret" ] ||
    echo "  Not touched: Secret ${old_existing_secret} (--external-db)"

  if [ "$upgrade" = false ] && [ "$purge" = false ]; then
    echo
    print_kept
    return 0
  fi
  if [ "$dry_run" = true ]; then
    echo
    echo "Dry run: nothing changed."
    return 0
  fi

  echo
  if [ "$interactive" = true ]; then
    if [ "$purge" = true ]; then
      ask _typed "Type the namespace name (${namespace}) to delete ZenitCast with all its data" ""
      [ "$_typed" = "$namespace" ] || die "aborted, nothing changed (the name did not match)"
    else
      ask_yn "Uninstall ZenitCast from namespace ${namespace}?" N || die "aborted, nothing changed"
    fi
    exec 3<&-
  elif [ "$assume_yes" = false ]; then
    if [ "$purge" = true ]; then
      die "no terminal to confirm: add --yes to uninstall and delete all data"
    fi
    die "no terminal to confirm: add --yes to uninstall"
  fi

  if [ "$upgrade" = true ]; then
    echo "Uninstalling release ${release} ..."
    helm uninstall "$release" -n "$namespace" --wait --timeout 10m >/dev/null
  fi
  # The helm test pod is a hook, not part of the release.
  kubectl -n "$namespace" delete pod "${release}-test-ready" --ignore-not-found >/dev/null 2>&1 || true

  if [ "$purge" = false ]; then
    echo "ZenitCast is uninstalled from namespace ${namespace}."
    echo
    print_kept
    return 0
  fi
  [ ${#kept_secrets[@]} -eq 0 ] || kubectl -n "$namespace" delete secret "${kept_secrets[@]}" --ignore-not-found >/dev/null
  [ ${#kept_pvcs[@]} -eq 0 ] || kubectl -n "$namespace" delete pvc "${kept_pvcs[@]}" --ignore-not-found >/dev/null
  if [ "$_keep_ns" = true ]; then
    echo "ZenitCast and its data are removed; namespace ${namespace} is kept (${_ns_why})."
  else
    echo "Deleting namespace ${namespace} ..."
    kubectl delete namespace "$namespace" --ignore-not-found --timeout=5m >/dev/null
    echo "ZenitCast, its data and namespace ${namespace} are removed."
  fi
}

case "$action" in
  status)
    show_status
    exit $?
    ;;
  uninstall)
    uninstall
    exit 0
    ;;
esac

# Bundled PostgreSQL and Valkey store their data in PersistentVolumeClaims
# without a storageClassName: they need a default StorageClass.
# Nothing is checked without permission to list StorageClasses (RBAC limited
# to the namespace).
if [ "$upgrade" = false ] && [ -z "$external_secret" ] &&
  sc_list="$(kubectl get storageclasses.storage.k8s.io \
    -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.metadata.annotations.storageclass\.kubernetes\.io/is-default-class}{.metadata.annotations.storageclass\.beta\.kubernetes\.io/is-default-class}{"\n"}{end}' \
    2>/dev/null)"; then
  default_sc="$(printf '%s\n' "$sc_list" | awk '$2 == "true" {print $1; exit}')"
  if [ -z "$default_sc" ]; then
    echo
    warn "no default StorageClass found: the volumes of the bundled PostgreSQL and Valkey"
    warn "stay Pending until one exists (or set persistence storage classes with --values)."
    if [ "$interactive" = true ] && [ "$dry_run" = false ]; then
      ask_yn "Continue anyway?" N || die "aborted, nothing changed"
    fi
  fi
fi

# --- Access to the web UI --------------------------------------------------------
# IngressClasses as lines "name|controller|default-annotation"; fails
# without permission to list them.
ingress_classes() {
  kubectl get ingressclasses.networking.k8s.io \
    -o jsonpath='{range .items[*]}{.metadata.name}{"|"}{.spec.controller}{"|"}{.metadata.annotations.ingressclass\.kubernetes\.io/is-default-class}{"\n"}{end}' \
    2>/dev/null
}

# cert-manager ClusterIssuers: sets issuers_state (ok, missing: cert-manager
# is not installed, unknown: not allowed to list them), issuer_names and
# issuer_ready (True when the Ready condition is True).
issuers_state=""
issuer_names=()
issuer_ready=()
load_issuers() {
  local _out _n _r
  issuer_names=()
  issuer_ready=()
  if ! _out="$(kubectl get clusterissuers.cert-manager.io \
    -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' 2>&1)"; then
    case "$_out" in
      *"doesn't have a resource type"* | *"no matches for kind"* | *"could not find the requested resource"*)
        issuers_state=missing ;;
      *) issuers_state=unknown ;;
    esac
    return 0
  fi
  issuers_state=ok
  while IFS="$(printf '\t')" read -r _n _r; do
    [ -n "$_n" ] || continue
    matches "$_n" "$dns_name" || continue
    issuer_names+=("$_n")
    issuer_ready+=("${_r:-Unknown}")
  done <<EOF
$_out
EOF
}

# ready_issuers: the names of all Ready ClusterIssuers (after load_issuers).
ready_issuers() {
  local _i=0
  while [ "$_i" -lt ${#issuer_names[@]} ]; do
    [ "${issuer_ready[$_i]}" != True ] || printf '%s\n' "${issuer_names[$_i]}"
    _i=$((_i + 1))
  done
}

class_names=()
class_labels=()
default_class=0
load_ingress_classes() {
  local _name _ctrl _def _list
  class_names=()
  class_labels=()
  default_class=0
  if ! _list="$(ingress_classes)"; then
    # Not allowed to list them: still offer an Ingress with the default class.
    class_names=("")
    class_labels=("Ingress with the cluster's default IngressClass (IngressClasses could not be listed)")
    return 0
  fi
  while IFS='|' read -r _name _ctrl _def; do
    [ -n "$_name" ] || continue
    matches "$_name" "$dns_name" || continue
    class_names+=("$_name")
    if [ "$_def" = true ]; then
      class_labels+=("Ingress via IngressClass ${_name} (${_ctrl:-unknown controller}, cluster default)")
      [ "$default_class" -ne 0 ] || default_class=${#class_names[@]}
    else
      class_labels+=("Ingress via IngressClass ${_name} (${_ctrl:-unknown controller})")
    fi
  done <<EOF
$_list
EOF
  if [ "$default_class" -eq 0 ] && [ ${#class_names[@]} -eq 1 ]; then
    default_class=1
  fi
}

ask_host() {
  while :; do
    ask domain "Host name for the web UI (DNS name pointing to the ingress controller, e.g. cast.example.org)" "$domain"
    domain="$(printf '%s' "$domain" | tr '[:upper:]' '[:lower:]')"
    if [ -n "$domain" ] && matches "$domain" "$host_re"; then
      return 0
    fi
    echo "  not a valid host name"
    domain=""
  done
}

ask_tls() {
  local _issuers=() _labels=() _i=0 _def
  load_issuers
  while [ "$_i" -lt ${#issuer_names[@]} ]; do
    _issuers+=("${issuer_names[$_i]}")
    if [ "${issuer_ready[$_i]}" = True ]; then
      _labels+=("certificate from cert-manager ClusterIssuer ${issuer_names[$_i]}")
    else
      _labels+=("certificate from cert-manager ClusterIssuer ${issuer_names[$_i]} (not ready)")
    fi
    _i=$((_i + 1))
  done
  _labels+=("existing TLS Secret" "no TLS (http only)"
    "no TLS on the Ingress, TLS is terminated in front of the cluster (https)")
  _def=$((${#_labels[@]} - 1))
  [ ${#_issuers[@]} -ne 1 ] || _def=1
  if [ ${#_issuers[@]} -eq 0 ]; then
    echo
    echo "No cert-manager ClusterIssuer found (cert-manager not installed or not configured)."
  fi
  menu "TLS for https://${domain}:" "$_def" "${_labels[@]}"
  if [ "$menu_choice" -le ${#_issuers[@]} ]; then
    issuer="${_issuers[$((menu_choice - 1))]}"
  elif [ "$menu_choice" -eq $((${#_issuers[@]} + 1)) ]; then
    while :; do
      ask tls_secret "Name of the TLS Secret in namespace ${namespace}" "${release}-tls"
      matches "$tls_secret" "$dns_name" && break
      echo "  not a valid Secret name"
    done
  elif [ "$menu_choice" -eq $((${#_issuers[@]} + 2)) ]; then
    no_tls=true
  else
    tls_upstream=true
  fi
}

ask_node_port() {
  local _p
  while :; do
    ask _p "NodePort 30000-32767 (empty: Kubernetes picks a free one)" ""
    if [ -z "$_p" ]; then
      # On upgrade drop a fixed port of the earlier installation.
      [ "$upgrade" = false ] || node_port=auto
      return 0
    fi
    if valid_node_port "$_p" && [ "$_p" != auto ]; then
      node_port="$_p"
      return 0
    fi
    echo "  enter a number between 30000 and 32767 or leave it empty"
  done
}

ask_access() {
  local _labels _n
  load_ingress_classes
  _n=${#class_names[@]}
  _labels=(${class_labels[@]+"${class_labels[@]}"}
    "NodePort (http://<node address>:<port>)"
    "LoadBalancer (external IP from the cloud provider or MetalLB)"
    "none: reach it with kubectl port-forward only")
  local _def=$((_n + 3))
  [ "$default_class" -eq 0 ] || _def=$default_class
  if [ "$_n" -eq 0 ]; then
    echo
    echo "No IngressClass found in the cluster: install an ingress controller (e.g."
    echo "ingress-nginx or Traefik) to use a host name, or choose one of these."
  fi
  menu "How should the web UI be reached?" "$_def" "${_labels[@]}"
  if [ "$menu_choice" -le "$_n" ]; then
    access=ingress
    ingress_class="${class_names[$((menu_choice - 1))]}"
    # ClusterIP is the chart default; on upgrade it replaces an earlier
    # NodePort or LoadBalancer.
    [ "$upgrade" = false ] || service_type=ClusterIP
    ask_host
    ask_tls
  elif [ "$menu_choice" -eq $((_n + 1)) ]; then
    access=nodeport
    no_ingress=true
    service_type=NodePort
    ask_node_port
  elif [ "$menu_choice" -eq $((_n + 2)) ]; then
    access=loadbalancer
    no_ingress=true
    service_type=LoadBalancer
  else
    access=none
    no_ingress=true
    [ "$upgrade" = false ] || service_type=ClusterIP
  fi
}

if [ "$interactive" = true ]; then
  if [ "$upgrade" = true ] && [ "$reconfigure" = false ] && [ -z "$access" ]; then
    echo
    echo "ZenitCast is already installed in namespace ${namespace}: this is an upgrade,"
    echo "the access settings stay as they are (use --reconfigure to change them)."
  elif [ -z "$access" ]; then
    ask_access
  elif [ "$access" = ingress ]; then
    # Host given as an option: ask only for what is missing.
    if [ -z "$ingress_class" ]; then
      load_ingress_classes
      if [ ${#class_names[@]} -gt 1 ]; then
        [ "$default_class" -ne 0 ] || default_class=1
        menu "IngressClass for ${domain}:" "$default_class" "${class_labels[@]}"
        ingress_class="${class_names[$((menu_choice - 1))]}"
      fi
    fi
    [ "$tls_options" -gt 0 ] || ask_tls
  elif [ "$access" = nodeport ] && [ -z "$node_port" ]; then
    ask_node_port
  fi
fi

# --- TLS and IngressClass ----------------------------------------------------------
# A new installation with a host name and no TLS answer: an Ingress without TLS
# is rarely what was meant, so it is never chosen silently.
count_tls
tls_auto=""
if [ "$access" = ingress ] && [ "$upgrade" = false ] && [ "$tls_options" -eq 0 ] && [ "$tls_upstream" = false ]; then
  load_issuers
  _ready="$(ready_issuers)"
  if [ -n "$_ready" ] && [ "$(printf '%s\n' "$_ready" | wc -l)" -eq 1 ]; then
    issuer="$_ready"
    tls_auto="certificate from ClusterIssuer ${issuer} (the only Ready ClusterIssuer)"
    echo "TLS: using cert-manager ClusterIssuer ${issuer}, the only Ready one."
  else
    die "choose TLS: --cert-manager-issuer NAME, --tls-secret NAME, --no-tls, or --tls-upstream (TLS terminated in front of the cluster)"
  fi
fi

# cert-manager must exist and know the issuer; a dry run checks nothing.
if [ -n "$issuer" ] && [ -z "$tls_auto" ] && [ "$dry_run" = false ]; then
  load_issuers
  case "$issuers_state" in
    missing) die "cert-manager is not installed (no ClusterIssuer resource type); install it or choose another TLS option" ;;
    unknown) warn "ClusterIssuers cannot be listed (permissions?): ClusterIssuer ${issuer} is not checked" ;;
    *)
      _found=""
      _i=0
      while [ "$_i" -lt ${#issuer_names[@]} ]; do
        [ "${issuer_names[$_i]}" != "$issuer" ] || _found="${issuer_ready[$_i]}"
        _i=$((_i + 1))
      done
      if [ -z "$_found" ]; then
        _avail="${issuer_names[*]+"${issuer_names[*]}"}"
        die "ClusterIssuer ${issuer} not found (available: ${_avail:-none})"
      fi
      [ "$_found" = True ] ||
        warn "ClusterIssuer ${issuer} is not Ready: the certificate is issued once it is (kubectl describe clusterissuer ${issuer})"
      ;;
  esac
fi

if [ -n "$tls_secret" ] &&
  [ "$(kubectl -n "$namespace" get secret "$tls_secret" -o jsonpath='{.type}' 2>/dev/null || true)" != kubernetes.io/tls ]; then
  warn "no Secret ${tls_secret} of type kubernetes.io/tls in namespace ${namespace}: the Ingress"
  warn "serves the controller's default certificate until you create it (kubectl -n ${namespace} create secret tls ${tls_secret} --cert=... --key=...)"
fi

# The IngressClass is always named on the Ingress: --ingress-class, else the
# class of the installed release, else the cluster default, else the only one.
# ingress_nginx (true/false, empty: unknown) is the controller check for the
# chosen class, so the chart never needs its cluster-scoped IngressClass lookup.
ingress_nginx=""
if [ "$access" = ingress ] && _list="$(ingress_classes)"; then
  _names=()
  _ctrls=()
  _default=""
  while IFS='|' read -r _n _ctrl _def; do
    [ -n "$_n" ] || continue
    matches "$_n" "$dns_name" || continue
    _names+=("$_n")
    _ctrls+=("$_ctrl")
    [ "$_def" != true ] || [ -n "$_default" ] || _default="$_n"
  done <<EOF
$_list
EOF
  _avail="${_names[*]+"${_names[*]}"}"
  _known=false
  for _n in ${_names[@]+"${_names[@]}"}; do
    [ "$_n" != "$ingress_class" ] || _known=true
  done
  if [ -n "$ingress_class" ]; then
    [ "$_known" = true ] || die "IngressClass ${ingress_class} not found (available: ${_avail:-none}; see kubectl get ingressclass)"
  elif [ -n "$old_class" ]; then
    ingress_class="$old_class"
    _known=false
    for _n in ${_names[@]+"${_names[@]}"}; do
      [ "$_n" != "$ingress_class" ] || _known=true
    done
    [ "$_known" = true ] || warn "IngressClass ${ingress_class} of the installed release no longer exists (available: ${_avail:-none})"
  elif [ -n "$_default" ]; then
    ingress_class="$_default"
  elif [ ${#_names[@]} -eq 1 ]; then
    ingress_class="${_names[0]}"
    warn "no IngressClass is marked as cluster default: using the only one, ${ingress_class}"
  elif [ ${#_names[@]} -eq 0 ]; then
    warn "no IngressClass in the cluster: no ingress controller will serve ${domain} until one is installed"
  else
    warn "no IngressClass given and none is the cluster default (available: ${_avail});"
    warn "the Ingress may not be served by any controller; give --ingress-class NAME"
  fi
  _i=0
  for _n in ${_names[@]+"${_names[@]}"}; do
    if [ -n "$ingress_class" ] && [ "$_n" = "$ingress_class" ]; then
      if [ "${_ctrls[$_i]}" = k8s.io/ingress-nginx ]; then ingress_nginx=true; else ingress_nginx=false; fi
    fi
    _i=$((_i + 1))
  done
fi

# --- Chart -------------------------------------------------------------------
# newest_chart [--devel]: newest published chart version (empty if none).
newest_chart() {
  helm show chart "$oci_chart" "$@" 2>/dev/null | sed -n 's/^version:[[:space:]]*//p' | head -n 1 | tr -d '"' || true
}

# Newest release, or the newest pre-release if no release exists yet.
newest=""
newest_kind=""
resolve_newest() {
  if [ "$devel" = false ]; then
    newest="$(newest_chart)"
    newest_kind="newest release"
  fi
  if [ -z "$newest" ]; then
    newest="$(newest_chart --devel)"
    newest_kind="newest pre-release"
    [ "$devel" = true ] || [ -z "$newest" ] || echo "No chart release published yet, using the newest pre-release ${newest}."
  fi
  [ -n "$newest" ] || die "cannot read the chart versions from ${oci_chart} (network?); give --version"
  matches "$newest" "$version_re" || die "unexpected chart version from ${oci_chart}: ${newest}"
}

if [ -z "$version" ]; then
  if [ -n "$local_chart" ] && [ "$devel" = false ]; then
    if [ "$interactive" = true ]; then
      echo
      while :; do
        ask version "Chart version from ghcr.io (local: the chart of this checkout)" local
        [ "$version" != local ] || break
        version="${version#v}"
        matches "$version" "$version_re" && break
        echo "  enter a version like 0.2.0 or 0.2.0-edge.15, or local"
      done
      [ "$version" != local ] || version=""
    fi
  else
    resolve_newest
    version="$newest"
    if [ "$interactive" = true ]; then
      echo
      while :; do
        ask version "Chart version (${newest_kind})" "$newest"
        version="${version#v}"
        matches "$version" "$version_re" && break
        echo "  enter a version like 0.2.0 or 0.2.0-edge.15"
      done
    fi
  fi
fi

chart_args=()
if [ -n "$version" ]; then
  chart_args=("$oci_chart" --version "$version")
  chart_desc="${oci_chart} ${version}"
else
  chart_args=("$local_chart")
  chart_desc="${local_chart} (this checkout)"
fi

# --- Values ------------------------------------------------------------------
# Only options given on the command line (or answers) are set; everything else
# keeps the value of the previous installation (--reset-then-reuse-values).
set_args=()
[ -z "$values_file" ] || set_args+=(-f "$values_file")
# publicUrl follows the access mode unless --public-url is given:
#   Ingress       https://HOST, http://HOST without TLS
#   none          empty, so the chart default applies
#   NodePort/LB   empty, then the address found after the install (auto_public)
# A publicUrl in the --values file counts as given.
reset_public=false
auto_public=false
tls_kept=""
values_public=false
if [ -n "$values_file" ] && grep -Eq '^publicUrl:' "$values_file"; then
  values_public=true
fi
if [ -n "$domain" ]; then
  set_args+=(--set ingress.enabled=true --set-string "ingress.host=${domain}")
  if [ -z "$public_url" ] && [ "$values_public" = false ]; then
    scheme=https
    if [ "$no_tls" = true ]; then
      scheme=http
    elif [ "$tls_options" -eq 0 ] && [ -z "$issuer" ] && [ "$upgrade" = true ]; then
      # No TLS option: the TLS of the installed release is kept
      # (--reset-then-reuse-values), so the scheme follows it.
      if [ -n "$old_issuer" ]; then
        tls_kept="certificate from ClusterIssuer ${old_issuer} (unchanged)"
      elif [ -n "$old_tls_secret" ]; then
        tls_kept="TLS Secret ${old_tls_secret} (unchanged)"
      elif [ "$old_ingress" = true ]; then
        case "$old_public_url" in
          https://*) tls_kept="terminated in front of the cluster (unchanged)" ;;
          *)
            scheme=http
            tls_kept="none (http only, unchanged)"
            ;;
        esac
      fi
    fi
    public_url="${scheme}://${domain}"
  fi
fi
# Will the release have an Ingress after this run?
ingress_after=false
if [ -n "$domain" ]; then
  ingress_after=true
elif [ "$no_ingress" = false ] && [ "$upgrade" = true ] && [ "$old_ingress" = true ]; then
  ingress_after=true
fi
# keep_public: an upgrade that leaves the Service as it is keeps publicUrl,
# unless it is empty or left over from an earlier Ingress that is gone; then
# a NodePort or LoadBalancer address is taken once it is known.
keep_public() {
  local _auto=false
  case "$old_service_type" in NodePort | LoadBalancer) _auto=true ;; esac
  if [ -z "$old_public_url" ]; then
    auto_public="$_auto"
  elif [ -n "$old_host" ] && { [ "$old_public_url" = "https://${old_host}" ] || [ "$old_public_url" = "http://${old_host}" ]; }; then
    reset_public=true
    auto_public="$_auto"
  fi
}
if [ "$ingress_after" = false ] && [ -z "$public_url" ] && [ "$values_public" = false ]; then
  case "$access" in
    none)
      if [ "$upgrade" = true ] && [ -z "$service_type" ]; then
        # Only --no-ingress: a NodePort or LoadBalancer stays.
        keep_public
      else
        reset_public=true
      fi
      ;;
    nodeport | loadbalancer)
      reset_public=true
      auto_public=true
      ;;
    "") [ "$upgrade" = false ] || keep_public ;;
  esac
fi
[ "$reset_public" = false ] || set_args+=(--set-string publicUrl=)
[ "$no_ingress" = false ] || set_args+=(--set ingress.enabled=false)
[ -z "$ingress_class" ] || set_args+=(--set-string "ingress.className=${ingress_class}")
# A --values file that sets ingress.nginxAnnotations keeps its own choice.
if [ -n "$ingress_nginx" ] && { [ -z "$values_file" ] || ! grep -q 'nginxAnnotations' "$values_file"; }; then
  set_args+=(--set-string "ingress.nginxAnnotations=${ingress_nginx}")
fi
[ -z "$tls_secret" ] || set_args+=(--set-string "ingress.tls.secretName=${tls_secret}" --set-string ingress.tls.clusterIssuer=)
[ -z "$issuer" ] || set_args+=(--set-string "ingress.tls.clusterIssuer=${issuer}" --set-string ingress.tls.secretName=)
if [ "$no_tls" = true ] || [ "$tls_upstream" = true ]; then
  set_args+=(--set-string ingress.tls.secretName= --set-string ingress.tls.clusterIssuer=)
fi
[ -z "$service_type" ] || set_args+=(--set-string "service.type=${service_type}")
case "$node_port" in
  "")
    # A fixed port of an earlier NodePort installation is kept by
    # --reset-then-reuse-values, and the chart rejects it with another type.
    if [ -n "$service_type" ] && [ "$service_type" != NodePort ]; then
      set_args+=(--set service.nodePort=null)
    fi
    ;;
  auto) set_args+=(--set service.nodePort=null) ;;
  *) set_args+=(--set "service.nodePort=${node_port}") ;;
esac
[ -z "$public_url" ] || set_args+=(--set-string "publicUrl=${public_url}")
[ -z "$image_tag" ] || set_args+=(--set-string "image.tag=${image_tag}")
[ -z "$pull_secret" ] || set_args+=(--set-string "imagePullSecrets[0].name=${pull_secret}")
if [ -n "$external_secret" ]; then
  set_args+=(--set postgresql.enabled=false --set redis.enabled=false --set-string "secrets.existingSecret=${external_secret}")
fi

# The same installation without questions.
cmd_flags=()
[ -z "$domain" ] || cmd_flags+=(--domain "$domain")
[ -z "$ingress_class" ] || cmd_flags+=(--ingress-class "$ingress_class")
[ -z "$issuer" ] || cmd_flags+=(--cert-manager-issuer "$issuer")
[ -z "$tls_secret" ] || cmd_flags+=(--tls-secret "$tls_secret")
[ "$no_tls" = false ] || cmd_flags+=(--no-tls)
[ "$tls_upstream" = false ] || cmd_flags+=(--tls-upstream)
[ "$no_ingress" = false ] || cmd_flags+=(--no-ingress)
[ -z "$service_type" ] || cmd_flags+=(--service-type "$service_type")
[ -z "$node_port" ] || cmd_flags+=(--node-port "$node_port")
if [ -n "$public_url" ] && [ "$public_url" != "https://${domain}" ] && [ "$public_url" != "http://${domain}" ]; then
  cmd_flags+=(--public-url "$public_url")
fi
[ -z "$version" ] || cmd_flags+=(--version "$version")
[ -z "$image_tag" ] || cmd_flags+=(--image-tag "$image_tag")
[ -z "$external_secret" ] || cmd_flags+=(--external-db "$external_secret")
[ -z "$pull_secret" ] || cmd_flags+=(--pull-secret "$pull_secret")
[ -z "$values_file" ] || cmd_flags+=(--values "$values_file")
[ "$skip_test" = false ] || cmd_flags+=(--skip-test)
cmd_flags+=(--yes)
cmd_line="$cmd_base"
for f in "${cmd_flags[@]}"; do
  cmd_line="${cmd_line} $(printf '%q' "$f")"
done

# --- Preflight -------------------------------------------------------------------
if [ -n "$external_secret" ]; then
  # Key names only; values are never read here.
  # shellcheck disable=SC2016 # a Go template, not a shell expansion
  keys="$(kubectl -n "$namespace" get secret "$external_secret" \
    -o go-template='{{range $k, $v := .data}}{{$k}}{{"\n"}}{{end}}' 2>/dev/null || true)"
  [ -n "$keys" ] || die "Secret '${external_secret}' not found in namespace '${namespace}' (create it first, see docs/DEPLOYMENT.md)"
  for k in database-url redis-url encryption-key; do
    printf '%s\n' "$keys" | grep -qx "$k" || die "Secret '${external_secret}' has no key '${k}'"
  done
fi

# --- Upgrade: versions and database backup ----------------------------------------
# semver_lt A B: succeeds when version A is lower than B (a pre-release is lower
# than its release).
semver_lt() {
  local _a="${1%%-*}" _b="${2%%-*}" _ap="" _bp="" _i _x _y
  [ "$_a" = "$1" ] || _ap="${1#*-}"
  [ "$_b" = "$2" ] || _bp="${2#*-}"
  for _i in 1 2 3; do
    _x="$(printf '%s' "$_a" | cut -d. -f"$_i")"
    _y="$(printf '%s' "$_b" | cut -d. -f"$_i")"
    [ "${_x:-0}" -eq "${_y:-0}" ] || { [ "${_x:-0}" -lt "${_y:-0}" ]; return; }
  done
  [ "$_ap" != "$_bp" ] || return 1
  [ -n "$_ap" ] || return 1
  [ -n "$_bp" ] || return 0
  # Compare dot-separated pre-release identifiers per SemVer 2.0.0 §11.4.
  local _ax _ay _az _bz _a_num _b_num
  local -a _as _bs
  IFS=. read -r -a _as <<<"$_ap"
  IFS=. read -r -a _bs <<<"$_bp"
  _i=0
  while [ "$_i" -lt "${#_as[@]}" ] && [ "$_i" -lt "${#_bs[@]}" ]; do
    _ax="${_as[$_i]}"
    _ay="${_bs[$_i]}"
    if [ "$_ax" != "$_ay" ]; then
      _a_num=false
      [[ $_ax =~ ^[0-9]+$ ]] && _a_num=true
      _b_num=false
      [[ $_ay =~ ^[0-9]+$ ]] && _b_num=true
      if [ "$_a_num" = true ] && [ "$_b_num" = true ]; then
        _az="${_ax#"${_ax%%[!0]*}"}"
        _bz="${_ay#"${_ay%%[!0]*}"}"
        [ "${#_az}" -eq "${#_bz}" ] || { [ "${#_az}" -lt "${#_bz}" ]; return; }
        local LC_ALL=C
        [[ $_az < $_bz ]]
        return
      elif [ "$_a_num" = true ]; then
        return 0
      elif [ "$_b_num" = true ]; then
        return 1
      else
        local LC_ALL=C
        [[ $_ax < $_ay ]]
        return
      fi
    fi
    _i=$((_i + 1))
  done
  [ "${#_as[@]}" -lt "${#_bs[@]}" ]
}

# chart_field TEXT KEY: the value of "KEY: value" in Chart.yaml text.
chart_field() {
  printf '%s\n' "$1" | sed -n "s/^$2:[[:space:]]*//p" | head -n 1 | tr -d "\"'" || true
}

version_desc=""
downgrade=false
if [ "$upgrade" = true ]; then
  _list="$(helm list -n "$namespace" --filter "^${release}\$" -o json 2>/dev/null || true)"
  old_chart_version="$(json_str "$_list" chart | sed 's/^[a-z0-9-]*-\([0-9]\)/\1/')"
  old_app_version="$(json_str "$_list" app_version)"
  if [ -n "$version" ]; then
    _chart_yaml="$(helm show chart ${chart_args[@]+"${chart_args[@]}"} 2>/dev/null || true)"
  else
    _chart_yaml="$(cat "$local_chart/Chart.yaml" 2>/dev/null || true)"
  fi
  new_chart_version="${version:-$(chart_field "$_chart_yaml" version)}"
  new_app_version="${image_tag:-$(chart_field "$_chart_yaml" appVersion)}"
  version_desc="${old_chart_version:-?} -> ${new_chart_version:-?} (app ${old_app_version:-?} -> ${new_app_version:-?})"
  if matches "$old_chart_version" "$version_re" && matches "$new_chart_version" "$version_re" &&
    semver_lt "$new_chart_version" "$old_chart_version"; then
    downgrade=true
  fi
fi

# The bundled PostgreSQL is dumped before every upgrade (database migrations
# only go forward). backup_mode: dump, skip (--no-backup or declined),
# external (--external-db) or empty (new installation, no bundled database).
backup_mode=""
backup_why=""
pg_pod="${release}-postgresql-0"
# shellcheck disable=SC2016 # expanded in the PostgreSQL container
pg_dump_cmd='pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc'
# shellcheck disable=SC2016
pg_restore_cmd='pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists'
if [ "$upgrade" = true ]; then
  if [ -n "${external_secret}${old_existing_secret}" ]; then
    backup_mode=external
  elif kubectl -n "$namespace" get statefulset "${release}-postgresql" >/dev/null 2>&1; then
    if [ "$no_backup" = true ]; then
      backup_mode=skip
      backup_why="--no-backup"
    else
      backup_mode=dump
      [ -n "$backup_file" ] || backup_file="./zenitcast-${namespace}-$(date +%Y-%m-%d-%H%M).dump"
      if [ "$interactive" = true ] && [ "$dry_run" = false ]; then
        echo
        if ! ask_yn "Back up the database to ${backup_file} before the upgrade?" Y; then
          backup_mode=skip
          backup_why="declined"
        fi
      fi
      if [ "$backup_mode" = dump ] && [ "$dry_run" = false ] && [ -e "$backup_file" ]; then
        die "backup file ${backup_file} exists already (give another with --backup FILE)"
      fi
    fi
  fi
fi
if [ -n "$backup_file" ] && [ "$backup_mode" != dump ] && [ "$backup_mode" != skip ]; then
  warn "--backup applies only to an upgrade with the bundled PostgreSQL: ignored"
fi

# --- Summary -----------------------------------------------------------------------
case "$access" in
  ingress)
    access_desc="Ingress ${domain}"
    [ -z "$ingress_class" ] || access_desc="${access_desc} (IngressClass ${ingress_class})"
    if [ -n "$tls_auto" ]; then
      tls_desc="$tls_auto"
    elif [ -n "$issuer" ]; then
      tls_desc="certificate from ClusterIssuer ${issuer}"
    elif [ -n "$tls_secret" ]; then
      tls_desc="TLS Secret ${tls_secret}"
    elif [ "$no_tls" = true ]; then
      tls_desc="none (http only)"
    elif [ -n "$tls_kept" ]; then
      tls_desc="$tls_kept"
    else
      tls_desc="none on the Ingress (terminated in front of the cluster)"
    fi
    ;;
  nodeport) access_desc="NodePort ${node_port:-auto}" ;;
  loadbalancer) access_desc="LoadBalancer" ;;
  none) access_desc="none (kubectl port-forward)" ;;
  *)
    if [ "$upgrade" = true ]; then
      access_desc="unchanged"
    else
      access_desc="none (kubectl port-forward)"
    fi
    ;;
esac

echo
echo "Summary"
if [ "$upgrade" = true ]; then
  echo "  Action:      upgrade of release ${release}"
else
  echo "  Action:      new installation"
fi
echo "  Namespace:   ${namespace}"
echo "  Access:      ${access_desc}"
[ "$access" != ingress ] || echo "  TLS:         ${tls_desc}"
if [ -n "$public_url" ]; then
  echo "  Public URL:  ${public_url}"
elif [ "$reset_public" = true ] && [ "$auto_public" = true ]; then
  echo "  Public URL:  the address found after the install"
elif [ "$reset_public" = true ]; then
  echo "  Public URL:  chart default (http://localhost:8080, port-forward)"
fi
if [ "$upgrade" = true ]; then
  echo "  Chart:       ${version_desc}"
  echo "  Source:      ${chart_desc}"
else
  echo "  Chart:       ${chart_desc}"
fi
case "$backup_mode" in
  dump) echo "  Backup:      database dump to ${backup_file} before the upgrade" ;;
  skip) echo "  Backup:      none (${backup_why})" ;;
  external) echo "  Backup:      external database: back it up yourself before the upgrade" ;;
esac
if [ -n "$external_secret" ]; then
  echo "  Database:    external (Secret ${external_secret})"
elif [ "$upgrade" = false ]; then
  echo "  Database:    bundled PostgreSQL and Valkey"
fi
echo
echo "Same installation without questions:"
echo "  ${cmd_line}"
if [ "$downgrade" = true ]; then
  echo
  warn "this is a downgrade (chart ${old_chart_version} -> ${new_chart_version}): database migrations only"
  warn "go forward, an older app may not start on the newer schema. Restore a dump of the old"
  warn "version instead, or give --version ${old_chart_version} or newer."
fi

if [ "$interactive" = true ] && [ "$dry_run" = false ]; then
  echo
  if [ "$upgrade" = true ]; then
    ask_yn "Upgrade?" Y || die "aborted, nothing changed"
  else
    ask_yn "Install?" Y || die "aborted, nothing changed"
  fi
fi
echo

pss_labels="pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/warn=restricted pod-security.kubernetes.io/audit=restricted"

if [ "$dry_run" = true ]; then
  if [ "$ns_exists" = true ]; then
    echo "Dry run: namespace ${namespace} exists"
  else
    echo "Dry run: would create namespace ${namespace} with labels ${pss_labels}"
  fi
  mode=client
  [ "$ns_exists" = false ] || mode=server
  # --hide-secret: the rendered Secret (generated keys) is never printed; only
  # kinds and names of the objects are listed.
  echo "Dry run: helm would apply these objects (the Secret is not shown):"
  helm upgrade --install "$release" ${chart_args[@]+"${chart_args[@]}"} -n "$namespace" \
    --reset-then-reuse-values ${set_args[@]+"${set_args[@]}"} \
    --dry-run="$mode" --hide-secret |
    awk '/^kind: /{kind=$2} /^  name: /{if (kind != "") print "   " kind " " $2; kind=""}'
  [ "$reset_public" = false ] || [ "$auto_public" = false ] || echo "Dry run: publicUrl would be set to the NodePort/LoadBalancer address once it is known."
  [ "$skip_test" = true ] || echo "Dry run: helm test ${release} would check the installation."
  if [ "$backup_mode" = dump ]; then
    echo "Dry run: the database would be backed up first with:"
    echo "   (umask 077; kubectl -n ${namespace} exec ${pg_pod} -- sh -c '${pg_dump_cmd}' > ${backup_file})"
  fi
  echo "Run again without --dry-run to install."
  exit 0
fi

# --- Database backup -------------------------------------------------------------
case "$backup_mode" in
  dump)
    echo "Backing up the database to ${backup_file} ..."
    backup_rc=0
    (
      umask 077
      set -C
      if [ -e "$backup_file" ] || [ -L "$backup_file" ]; then
        exit 42
      fi
      exec >"$backup_file" || exit 43
      kubectl -n "$namespace" exec "$pg_pod" -- sh -c "$pg_dump_cmd"
    ) || backup_rc=$?
    if [ "$backup_rc" -eq 42 ]; then
      die "database backup failed: ${backup_file} already exists; upgrade aborted, nothing changed"
    elif [ "$backup_rc" -eq 43 ]; then
      die "database backup failed: could not create ${backup_file}; upgrade aborted, nothing changed"
    elif [ "$backup_rc" -ne 0 ] || [ ! -s "$backup_file" ]; then
      [ ! -f "$backup_file" ] || rm -f -- "$backup_file"
      die "database backup failed: upgrade aborted, nothing changed (check: kubectl -n ${namespace} get pod ${pg_pod}; skip with --no-backup)"
    fi
    echo "Database backup: ${backup_file} (only readable by you; keep it outside the cluster)"
    echo "   Restore: kubectl -n ${namespace} exec -i ${pg_pod} -- sh -c '${pg_restore_cmd}' < ${backup_file}"
    ;;
  external)
    echo "Reminder: back up your external database before the upgrade (migrations only go forward)."
    ;;
esac

# --- Namespace -----------------------------------------------------------------
if [ "$ns_exists" = false ]; then
  kubectl create namespace "$namespace" >/dev/null
  # shellcheck disable=SC2086 # word splitting of the label list is intended
  kubectl label namespace "$namespace" $pss_labels >/dev/null
  echo "Namespace ${namespace} created (Pod Security Standard restricted)"
else
  enforce="$(kubectl get namespace "$namespace" -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')"
  if [ -z "$enforce" ]; then
    # shellcheck disable=SC2086
    kubectl label namespace "$namespace" $pss_labels >/dev/null
    echo "Namespace ${namespace}: Pod Security Standard restricted enforced"
  elif [ "$enforce" != restricted ]; then
    warn "namespace ${namespace} enforces Pod Security Standard '${enforce}', not 'restricted'; left unchanged"
  fi
fi

# --- Install -----------------------------------------------------------------
# diagnose: why helm upgrade --wait failed, with the usual causes and fixes.
diagnose() {
  local _pods _name _phase _ready _reasons _sched _pvc _readyz
  local _pull=false _crash=false _pending_pvc=false _unscheduled=false
  echo
  echo "Diagnosis:"
  echo "--- kubectl -n ${namespace} get pods,pvc -l app.kubernetes.io/instance=${release}"
  kubectl -n "$namespace" get pods,pvc -l "app.kubernetes.io/instance=${release}" 2>&1 | sed 's/^/   /' || true
  _pods="$(kubectl -n "$namespace" get pods -l "app.kubernetes.io/instance=${release}" \
    -o jsonpath='{range .items[*]}{.metadata.name}{"|"}{.status.phase}{"|"}{.status.containerStatuses[*].ready}{"|"}{.status.initContainerStatuses[*].state.waiting.reason}{" "}{.status.containerStatuses[*].state.waiting.reason}{"|"}{.status.conditions[?(@.type=="PodScheduled")].message}{"\n"}{end}' \
    2>/dev/null || true)"
  echo "--- pods that are not ready"
  # "|" separates the fields: read would merge empty fields between tabs.
  while IFS='|' read -r _name _phase _ready _reasons _sched; do
    [ -n "$_name" ] || continue
    [ "$_phase" != Succeeded ] || continue
    case " $_ready " in *false* | "  ") ;; *) continue ;; esac
    _reasons="$(printf '%s' "$_reasons" | tr -s ' ' | sed 's/^ //; s/ $//')"
    echo "   ${_name}: ${_reasons:-not ready} (${_phase:-unknown})"
    case "$_reasons" in *ErrImagePull* | *ImagePullBackOff* | *InvalidImageName*) _pull=true ;; esac
    case "$_reasons" in *CrashLoopBackOff*) _crash=true ;; esac
    if [ "$_phase" = Pending ] && [ -n "$_sched" ]; then
      _unscheduled=true
      echo "     FailedScheduling: ${_sched}"
    fi
  done <<EOF
$_pods
EOF
  _pvc="$(kubectl -n "$namespace" get pvc -l "app.kubernetes.io/instance=${release}" \
    -o jsonpath='{.items[*].status.phase}' 2>/dev/null || true)"
  case " $_pvc " in *" Pending "*) _pending_pvc=true ;; esac
  echo "--- last Warning events"
  kubectl -n "$namespace" get events --field-selector type=Warning --sort-by=.lastTimestamp 2>&1 |
    tail -n 10 | sed 's/^/   /' || true
  echo "--- helm history ${release} -n ${namespace} --max 3"
  helm history "$release" -n "$namespace" --max 3 2>&1 | sed 's/^/   /' || true
  _readyz="$(kubectl -n "$namespace" exec "deploy/${release}-app" -- \
    curl -sS --max-time 5 "http://127.0.0.1:${app_port}/readyz" 2>/dev/null || true)"

  echo
  echo "Likely causes:"
  [ "$_pending_pvc" = false ] ||
    echo "   - PVC Pending: no (default) StorageClass; create one or set the storage classes with --values"
  [ "$_unscheduled" = false ] ||
    echo "   - Pod Pending: not enough CPU or memory, or a node selector/taint (see FailedScheduling above)"
  [ "$_pull" = false ] ||
    echo "   - ImagePullBackOff: private registry (--pull-secret NAME), a tag that does not exist (--image-tag TAG) or no release yet (--devel)"
  [ "$_crash" = false ] ||
    echo "   - CrashLoopBackOff: the app stops at start, see kubectl -n ${namespace} logs deploy/${release}-app"
  _key_state=""
  if command -v jq >/dev/null 2>&1; then
    _key_state="$(json_get "$_readyz" '.checks.encryption_key // empty')"
  else
    case "$_readyz" in *'"encryption_key":"mismatch"'*) _key_state=mismatch ;; esac
  fi
  if [ "$_key_state" = mismatch ]; then
    echo "   - The encryption key does not match the database (Secret replaced?). Check it with:"
    echo "     kubectl -n ${namespace} exec deploy/${release}-app -- zenitcast admin check-key"
  fi
  if [ -n "${external_secret}${old_existing_secret}" ]; then
    echo "   - External database: the NetworkPolicy lets the app reach PostgreSQL and Redis only in private"
    echo "     networks on ports 5432 and 6379 (networkPolicy.postgresEgress / redisEgress in --values)"
  fi
  echo "   Logs: kubectl -n ${namespace} logs deploy/${release}-app"
  echo "   Status: ${cmd_base} --status"
}

# helm_or_diagnose ARGS...: runs helm, and on failure explains why and exits.
helm_or_diagnose() {
  if ! helm "$@" >/dev/null; then
    echo "error: helm upgrade failed (see above)" >&2
    diagnose >&2
    exit 1
  fi
}

# lb_address KIND SECONDS: the load balancer address of ${release}-app (KIND
# svc or ingress), waiting up to SECONDS for it.
lb_address() {
  local _waited=0 _lb
  while :; do
    _lb="$(kubectl -n "$namespace" get "$1" "${release}-app" \
      -o jsonpath='{.status.loadBalancer.ingress[0].ip}{.status.loadBalancer.ingress[0].hostname}' 2>/dev/null || true)"
    [ -z "$_lb" ] && [ "$_waited" -lt "$2" ] || break
    sleep 5
    _waited=$((_waited + 5))
  done
  printf '%s' "$_lb"
}

app_port=8080
echo "Installing (this can take a few minutes) ..."
helm_or_diagnose upgrade --install "$release" ${chart_args[@]+"${chart_args[@]}"} -n "$namespace" \
  --reset-then-reuse-values ${set_args[@]+"${set_args[@]}"} \
  --wait --timeout 10m
echo "ZenitCast is running ($(json_str "$(helm -n "$namespace" list --filter "^${release}\$" -o json 2>/dev/null || true)" chart))."

# --- Public URL and check -------------------------------------------------------
lb_wait="${ZENITCAST_INSTALL_LB_WAIT:-120}"
case "$lb_wait" in "" | *[!0-9]*) lb_wait=120 ;; esac
detect_access "$lb_wait"
if [ "$auto_public" = true ] && [ "$has_ingress" = false ] && [ -n "$address" ] && [ "$url" != "$address" ]; then
  set_public=true
  if [ "$interactive" = true ]; then
    echo
    ask_yn "Set public URL to ${address}?" Y || set_public=false
  fi
  if [ "$set_public" = true ]; then
    echo "Setting the public URL to ${address} ..."
    helm_or_diagnose upgrade "$release" ${chart_args[@]+"${chart_args[@]}"} -n "$namespace" \
      --reuse-values --set-string "publicUrl=${address}" --wait --timeout 10m
    url="$address"
  fi
fi
[ "$interactive" = false ] || exec 3<&-

if [ "$has_ingress" = true ]; then
  [ "$lb_wait" -eq 0 ] || echo "Waiting up to ${lb_wait}s for an ingress controller to pick up the Ingress ..."
  if [ -z "$(lb_address ingress "$lb_wait")" ]; then
    warn "the Ingress ${release}-app has no address yet: no ingress controller has picked it up"
    warn "(is the IngressClass${ingress_class:+ ${ingress_class}} served by a running controller?):"
    warn "  kubectl get ingressclass"
    warn "  kubectl -n ${namespace} describe ingress ${release}-app"
  fi
fi

# cert-manager issues the certificate after the Ingress exists; DNS has to point
# to the ingress controller for the ACME HTTP-01 challenge.
cert_issuer="$issuer"
if [ -z "$cert_issuer" ] && [ "$tls_options" -eq 0 ] && [ "$ingress_after" = true ]; then
  cert_issuer="$old_issuer"
fi
if [ -n "$cert_issuer" ] && [ "$has_ingress" = true ]; then
  cert_name="$(kubectl -n "$namespace" get ingress "${release}-app" -o jsonpath='{.spec.tls[0].secretName}' 2>/dev/null || true)"
  cert_name="${cert_name:-${release}-tls}"
  cert_wait="${ZENITCAST_INSTALL_CERT_WAIT:-180}"
  case "$cert_wait" in "" | *[!0-9]*) cert_wait=180 ;; esac
  echo "Waiting up to ${cert_wait}s for the certificate ${cert_name} (ClusterIssuer ${cert_issuer}) ..."
  if kubectl -n "$namespace" wait "certificate/${cert_name}" --for=condition=Ready "--timeout=${cert_wait}s" >/dev/null 2>&1; then
    echo "Certificate ${cert_name} is ready."
  else
    cert_msg="$(kubectl -n "$namespace" get certificate "$cert_name" \
      -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}' 2>/dev/null || true)"
    warn "the certificate ${cert_name} is not ready yet${cert_msg:+: ${cert_msg}}"
    warn "https://${ingress_host:-${domain}} works once DNS points to the ingress controller and the"
    warn "certificate is issued. Follow it with:"
    warn "  kubectl -n ${namespace} describe certificate ${cert_name}"
    warn "  kubectl -n ${namespace} get challenges"
  fi
fi

if [ "$skip_test" = false ]; then
  echo "Checking the installation (helm test) ..."
  if ! test_out="$(helm test "$release" -n "$namespace" --timeout 5m 2>&1)"; then
    printf '%s\n' "$test_out" | tail -n 15 | sed 's/^/   /' >&2
    echo "error: helm test failed: the app is not ready (database or Valkey not reachable?). Logs:" >&2
    echo "   kubectl -n ${namespace} logs ${release}-test-ready" >&2
    echo "   kubectl -n ${namespace} logs deploy/${release}-app" >&2
    echo "   Status: ${cmd_base} --status" >&2
    exit 1
  fi
  echo "Check passed."
fi

# --- Next steps --------------------------------------------------------------
_vals="$(helm -n "$namespace" get values "$release" --all -o json 2>/dev/null || true)"
if command -v jq >/dev/null 2>&1; then
  secret="$(json_get "$_vals" '.secrets.existingSecret // empty')"
else
  secret="$(json_str "$_vals" existingSecret)"
fi
secret="${secret:-$release}"
base_url="${url:-http://localhost:8080}"
base_url="${base_url%/}"

echo
echo "1. Open the web UI"
print_access

echo
setup_status="$(kubectl -n "$namespace" exec "deploy/${release}-app" -- \
  curl -fsS --max-time 10 "http://127.0.0.1:${app_port}/api/setup/status" 2>/dev/null || true)"
setup_required=""
if command -v jq >/dev/null 2>&1; then
  setup_required="$(json_get "$setup_status" 'if has("setupRequired") then .setupRequired else empty end')"
else
  case "$setup_status" in *'"setupRequired":false'*) setup_required=false ;; esac
fi
if [ "$setup_required" = false ]; then
  echo "2. Setup already done: sign in with your admin account"
else
  echo "2. Create the first admin account with the setup key"
  setup_key="$(kubectl -n "$namespace" get secret "$secret" -o jsonpath='{.data.setup-key}' 2>/dev/null |
    base64 -d 2>/dev/null || true)"
  if [ -n "$setup_key" ]; then
    echo "   Setup key: ${setup_key}"
    echo "   It works only once, as long as no admin account exists."
  else
    echo "   No setup-key in Secret ${secret}: the app generated one and logged it once:"
    echo "   kubectl -n ${namespace} logs deploy/${release}-app | grep -i 'setup key'"
  fi
  setup_key=""
fi

echo
echo "3. Connect platforms"
echo "   Register these redirect URLs in the developer portals of the platforms:"
for p in linkedin x reddit meta; do
  echo "   ${base_url}/api/oauth/${p}/callback"
done
echo "   Mastodon registers itself on the instance. Details: docs/USER_GUIDE.md, section 10."
case "$base_url" in
  http://*)
    url_rest="${base_url#http://}"
    url_hostport="${url_rest%%/*}"
    case "$url_hostport" in
      \[*) url_hostname="${url_hostport%%]*}]" ;;
      *) url_hostname="${url_hostport%%:*}" ;;
    esac
    case "$url_hostname" in
      localhost | 127.0.0.1) ;;
      *) warn "LinkedIn, X and Meta need an HTTPS redirect URL; ${base_url} is http (use TLS, see --help)" ;;
    esac
    ;;
esac

echo
echo "4. Back up the encryption key now"
echo "   It is stored in Secret ${secret} (key encryption-key) in namespace ${namespace}."
echo "   Without it, stored credentials cannot be decrypted. Keep a copy outside the cluster:"
secret_backup_hint "$secret" "   "
if [ -z "$external_secret" ] && kubectl -n "$namespace" get statefulset "${release}-postgresql" >/dev/null 2>&1; then
  echo
  echo "5. Back up the database regularly"
  echo "   kubectl -n ${namespace} exec ${pg_pod} -- sh -c '${pg_dump_cmd}' > zenitcast.dump"
fi
echo
echo "Status:    ${cmd_base} --status"
echo "Upgrade:   run this script again (${cmd_base})"
echo "Uninstall: ${cmd_base} --uninstall"

exit 0
}
