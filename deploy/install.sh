#!/usr/bin/env bash
# Installs or upgrades ZenitCast in a Kubernetes cluster with one command:
# namespace (Pod Security Standard "restricted"), Helm chart with bundled
# PostgreSQL and Valkey and generated secrets, then prints how to log in.
#
# Run it again to upgrade: earlier settings are kept, new options are added.
# Nothing secret is written to files; the setup key is shown on the terminal
# of the admin running this script.
#
# Usage: deploy/install.sh [options]   (see --help)
set -euo pipefail

release=zenitcast
oci_chart=oci://ghcr.io/zenit-hosting-de/charts/zenitcast

namespace=zenitcast
domain=""
ingress_class=""
tls_secret=""
issuer=""
version=""
image_tag=""
external_secret=""
pull_secret=""
values_file=""
dry_run=false

usage() {
  cat <<'EOF'
Install or upgrade ZenitCast with Helm (app, worker, PostgreSQL, Valkey, secrets).

Usage: install.sh [options]

  --namespace NAME            namespace (default: zenitcast)
  --domain HOST               create an Ingress for HOST, public URL https://HOST
  --ingress-class NAME        IngressClass, e.g. nginx or traefik (default: cluster default)
  --tls-secret NAME           existing TLS Secret for HOST
  --cert-manager-issuer NAME  let the cert-manager ClusterIssuer NAME issue the certificate
  --version X.Y.Z             chart version from ghcr.io (default: the chart of this
                              checkout, outside a checkout the latest release)
  --image-tag TAG             image tag (default: the chart's appVersion)
  --external-db SECRET        use an external PostgreSQL and Redis: SECRET must hold
                              database-url, redis-url and encryption-key (optional
                              setup-key); the bundled services are not installed
  --pull-secret NAME          image pull secret for a private registry
  --values FILE               further chart values (see deploy/helm/zenitcast/README.md)
  --dry-run                   show what would be done, change nothing
  -h, --help                  show this help

Examples:
  ./deploy/install.sh
  ./deploy/install.sh --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt
EOF
}

die() {
  echo "error: $*" >&2
  exit 1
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
    --dry-run)
      dry_run=true
      shift
      continue
      ;;
    --namespace | --domain | --ingress-class | --tls-secret | --cert-manager-issuer | --version | --image-tag | --external-db | --pull-secret | --values)
      need_value "$opt" "${2:-}"
      ;;
    *) die "unknown option $opt (see --help)" ;;
  esac
  case "$opt" in
    --namespace) namespace="$2" ;;
    --domain) domain="$2" ;;
    --ingress-class) ingress_class="$2" ;;
    --tls-secret) tls_secret="$2" ;;
    --cert-manager-issuer) issuer="$2" ;;
    --version) version="${2#v}" ;;
    --image-tag) image_tag="$2" ;;
    --external-db) external_secret="$2" ;;
    --pull-secret) pull_secret="$2" ;;
    --values) values_file="$2" ;;
  esac
  shift 2
done

# Plain names only: they end up on helm and kubectl command lines.
check_name() {
  printf '%s' "$2" | grep -Eq "$3" || die "invalid $1: $2"
}
dns_label='^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$'
dns_name='^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$'
check_name --namespace "$namespace" "$dns_label"
[ -z "$domain" ] || check_name --domain "$domain" '^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$'
[ -z "$ingress_class" ] || check_name --ingress-class "$ingress_class" "$dns_name"
[ -z "$tls_secret" ] || check_name --tls-secret "$tls_secret" "$dns_name"
[ -z "$issuer" ] || check_name --cert-manager-issuer "$issuer" "$dns_name"
[ -z "$version" ] || check_name --version "$version" '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
[ -z "$image_tag" ] || check_name --image-tag "$image_tag" '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$'
[ -z "$external_secret" ] || check_name --external-db "$external_secret" "$dns_name"
[ -z "$pull_secret" ] || check_name --pull-secret "$pull_secret" "$dns_name"
[ -z "$values_file" ] || [ -f "$values_file" ] || die "--values: file not found: $values_file"
if [ -n "$tls_secret" ] && [ -n "$issuer" ]; then
  die "use either --tls-secret or --cert-manager-issuer"
fi
if [ -z "$domain" ] && [ -n "$ingress_class$tls_secret$issuer" ]; then
  die "--ingress-class, --tls-secret and --cert-manager-issuer need --domain"
fi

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
echo "Cluster: kube context '${context:-default}', namespace '${namespace}'"

# --- Chart -------------------------------------------------------------------
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd || true)"
chart_args=()
if [ -n "$version" ]; then
  chart_args=("$oci_chart" --version "$version")
  echo "Chart: ${oci_chart} ${version}"
elif [ -n "$script_dir" ] && [ -f "$script_dir/helm/zenitcast/Chart.yaml" ]; then
  chart_args=("$script_dir/helm/zenitcast")
  echo "Chart: ${script_dir}/helm/zenitcast (this checkout)"
else
  chart_args=("$oci_chart")
  echo "Chart: ${oci_chart} (latest release)"
fi

# --- Values ------------------------------------------------------------------
# Only options given on the command line are set; everything else keeps the
# value of the previous installation (--reset-then-reuse-values).
set_args=()
[ -z "$values_file" ] || set_args+=(-f "$values_file")
if [ -n "$domain" ]; then
  set_args+=(--set ingress.enabled=true --set-string "ingress.host=${domain}" --set-string "publicUrl=https://${domain}")
fi
[ -z "$ingress_class" ] || set_args+=(--set-string "ingress.className=${ingress_class}")
[ -z "$tls_secret" ] || set_args+=(--set-string "ingress.tls.secretName=${tls_secret}" --set-string ingress.tls.clusterIssuer=)
[ -z "$issuer" ] || set_args+=(--set-string "ingress.tls.clusterIssuer=${issuer}" --set-string ingress.tls.secretName=)
[ -z "$image_tag" ] || set_args+=(--set-string "image.tag=${image_tag}")
[ -z "$pull_secret" ] || set_args+=(--set-string "imagePullSecrets[0].name=${pull_secret}")
if [ -n "$external_secret" ]; then
  set_args+=(--set postgresql.enabled=false --set redis.enabled=false --set-string "secrets.existingSecret=${external_secret}")
fi

# --- Namespace -----------------------------------------------------------------
ns_exists=false
if kubectl get namespace "$namespace" >/dev/null 2>&1; then
  ns_exists=true
fi
pss_labels="pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/warn=restricted pod-security.kubernetes.io/audit=restricted"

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
  echo "Run again without --dry-run to install."
  exit 0
fi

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
    echo "warning: namespace ${namespace} enforces Pod Security Standard '${enforce}', not 'restricted'; left unchanged" >&2
  fi
fi

# --- Install -----------------------------------------------------------------
echo "Installing (this can take a few minutes) ..."
helm upgrade --install "$release" ${chart_args[@]+"${chart_args[@]}"} -n "$namespace" \
  --reset-then-reuse-values ${set_args[@]+"${set_args[@]}"} \
  --wait --timeout 10m >/dev/null
kubectl -n "$namespace" rollout status "deploy/${release}-app" --timeout=5m >/dev/null
kubectl -n "$namespace" rollout status "deploy/${release}-worker" --timeout=5m >/dev/null
echo "ZenitCast is running ($(helm -n "$namespace" list --filter "^${release}\$" -o json |
  sed -n 's/.*"chart":"\([^"]*\)".*/\1/p'))."

# --- Next steps --------------------------------------------------------------
secret="$(helm -n "$namespace" get values "$release" --all -o json |
  sed -n 's/.*"existingSecret":"\([^"]*\)".*/\1/p')"
secret="${secret:-$release}"
url="$(kubectl -n "$namespace" get deploy "${release}-app" \
  -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="ZENITCAST_PUBLIC_URL")].value}')"
has_ingress=false
if kubectl -n "$namespace" get ingress "${release}-app" >/dev/null 2>&1; then
  has_ingress=true
fi

echo
echo "1. Open the web UI"
if [ "$has_ingress" = true ]; then
  echo "   ${url}"
else
  echo "   kubectl -n ${namespace} port-forward svc/${release}-app 8080:80"
  echo "   then open http://localhost:8080"
fi

echo
echo "2. Create the first admin account with the setup key"
setup_key="$(kubectl -n "$namespace" get secret "$secret" -o jsonpath='{.data.setup-key}' 2>/dev/null |
  base64 --decode 2>/dev/null || true)"
if [ -n "$setup_key" ]; then
  echo "   Setup key: ${setup_key}"
  echo "   It works only once, as long as no admin account exists."
else
  echo "   No setup-key in Secret ${secret}: the app generated one and logged it once:"
  echo "   kubectl -n ${namespace} logs deploy/${release}-app | grep -i 'setup key'"
fi
setup_key=""

echo
echo "3. Back up the encryption key now"
echo "   It is stored in Secret ${secret} (key encryption-key) in namespace ${namespace}."
echo "   Without it, stored credentials cannot be decrypted. Keep a copy outside the cluster:"
echo "   kubectl -n ${namespace} get secret ${secret} -o yaml > zenitcast-secret-backup.yaml"
if [ -z "$external_secret" ] && kubectl -n "$namespace" get statefulset "${release}-postgresql" >/dev/null 2>&1; then
  echo
  echo "4. Back up the database regularly"
  echo "   kubectl -n ${namespace} exec ${release}-postgresql-0 -- sh -c 'pg_dump -U \"\$POSTGRES_USER\" -d \"\$POSTGRES_DB\" -Fc' > zenitcast.dump"
fi
echo
echo "Check: helm test ${release} -n ${namespace} --logs    Upgrade: run this script again."
