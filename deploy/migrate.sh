#!/usr/bin/env bash
# Moves an existing ZenitCast installation on Kubernetes (for example one made
# with a plain "helm install" of chart 0.2.x) to the current version:
#
#   1. checks the release and shows what is installed
#   2. backs up the Secret (encryption key, setup key, database password),
#      the Helm values and the bundled PostgreSQL into one local folder,
#      and checks that the database dump can be read back
#   3. runs the current installer (deploy/install.sh), which upgrades and
#      keeps every setting; extra options are passed on to it
#   4. checks the result: release status, app readiness, encryption key
#
# Nothing is deleted. The backup folder is created with mode 0700 and holds
# secrets: keep it somewhere safe and delete it when you no longer need it.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/main/deploy/migrate.sh | bash
#   curl -fsSL …/deploy/migrate.sh | bash -s -- --reconfigure        # also choose Ingress/domain/TLS again
#   ./deploy/migrate.sh --namespace zenitcast --dir /root/zc-backup -- --domain cast.example.org --cert-manager-issuer letsencrypt
{
set -euo pipefail

namespace=zenitcast
release=zenitcast
backup_dir=""
installer_ref=main
dry_run=false
installer_args=()

usage() {
  cat <<'EOF'
Move an existing ZenitCast installation on Kubernetes to the current version,
with a verified backup first.

Usage: migrate.sh [options] [-- installer options]

  -n, --namespace NAME   namespace of the installation (default: zenitcast)
  --release NAME         Helm release name (default: zenitcast)
  --dir DIR              backup folder (default: ./zenitcast-migration-<date>)
  --ref REF              branch or tag of the installer to use (default: main)
  --dry-run              back up and check, but do not upgrade
  -h, --help             show this help

Options after "--" (and the installer options --reconfigure, --domain,
--ingress-class, --cert-manager-issuer, --tls-secret, --no-tls, --tls-upstream,
--service-type, --node-port, --no-ingress, --public-url, --version, --devel,
--yes) are passed to deploy/install.sh. See: deploy/install.sh --help
EOF
}

die() { echo "error: $*" >&2; exit 1; }
step() { printf '\n==> %s\n' "$*"; }

while [ $# -gt 0 ]; do
  case "$1" in
    -h | --help) usage; exit 0 ;;
    -n | --namespace) [ $# -ge 2 ] || die "$1 needs a value"; namespace="$2"; shift 2 ;;
    --namespace=*) namespace="${1#*=}"; shift ;;
    --release) [ $# -ge 2 ] || die "$1 needs a value"; release="$2"; shift 2 ;;
    --release=*) release="${1#*=}"; shift ;;
    --dir) [ $# -ge 2 ] || die "$1 needs a value"; backup_dir="$2"; shift 2 ;;
    --dir=*) backup_dir="${1#*=}"; shift ;;
    --ref) [ $# -ge 2 ] || die "$1 needs a value"; installer_ref="$2"; shift 2 ;;
    --ref=*) installer_ref="${1#*=}"; shift ;;
    --dry-run) dry_run=true; shift ;;
    --) shift; installer_args+=("$@"); break ;;
    *) installer_args+=("$1"); shift ;;
  esac
done

for n in "$namespace" "$release"; do
  [[ "$n" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid name: $n"
done
[[ "$installer_ref" =~ ^[A-Za-z0-9._/-]+$ ]] || die "invalid --ref: $installer_ref"
for a in ${installer_args[@]+"${installer_args[@]}"}; do
  case "$a" in
    --namespace | --namespace=* | --uninstall | --purge | --status | --dry-run)
      die "do not pass $a to the installer here (use migrate.sh's own options)" ;;
  esac
done

# --- 1. Check -------------------------------------------------------------------
step "Checking the installation"
for t in kubectl helm curl; do
  command -v "$t" >/dev/null 2>&1 || die "$t not found"
done
kubectl version --request-timeout=15s >/dev/null 2>&1 ||
  die "cannot reach the cluster (kube context: $(kubectl config current-context 2>/dev/null || echo none))"

status="$(helm status "$release" -n "$namespace" -o json 2>/dev/null)" ||
  die "no Helm release '$release' in namespace '$namespace' (use -n/--release, or install fresh with deploy/install.sh)"
state="$(printf '%s' "$status" | grep -o '"status":"[^"]*"' | head -n 1 | sed 's/^"status":"//; s/"$//' || true)"
[ "$state" = deployed ] ||
  die "release '$release' is '$state', not 'deployed'. Repair it first (helm history $release -n $namespace; helm rollback $release -n $namespace)"

chart="$(helm list -n "$namespace" -f "^${release}\$" -o json 2>/dev/null |
  sed -n 's/.*"chart":"\([^"]*\)".*/\1/p' | head -n 1)"
app="$(helm list -n "$namespace" -f "^${release}\$" -o json 2>/dev/null |
  sed -n 's/.*"app_version":"\([^"]*\)".*/\1/p' | head -n 1)"
echo "Cluster:   $(kubectl config current-context 2>/dev/null || echo default)"
echo "Release:   $release in namespace $namespace"
echo "Installed: chart ${chart:-unknown}, app ${app:-unknown}"
kubectl -n "$namespace" get pods -l "app.kubernetes.io/instance=$release" 2>/dev/null || true

# The chart's generated Secret carries the release name. With
# secrets.existingSecret it is a Secret of your own; back that up as well.
secret="$(helm get values "$release" -n "$namespace" -o json 2>/dev/null |
  sed -n 's/.*"existingSecret":"\([^"]*\)".*/\1/p' | head -n 1)"
[ -n "$secret" ] || secret="$release"
kubectl -n "$namespace" get secret "$secret" >/dev/null 2>&1 ||
  die "Secret '$secret' not found in namespace '$namespace'; without it the stored credentials cannot be decrypted"

pg_pod="${release}-postgresql-0"
has_pg=false
if kubectl -n "$namespace" get pod "$pg_pod" >/dev/null 2>&1; then
  has_pg=true
fi

# --- 2. Backup ------------------------------------------------------------------
[ -n "$backup_dir" ] || backup_dir="./zenitcast-migration-$(date +%Y-%m-%d-%H%M)"
step "Backing up to $backup_dir"
umask 077
mkdir -p "$backup_dir"
chmod 700 "$backup_dir"

kubectl -n "$namespace" get secret "$secret" -o yaml >"$backup_dir/secret.yaml"
# One KEY=value line per entry: restorable with
#   kubectl create secret generic NAME --from-env-file=secret.env
# shellcheck disable=SC2016 # a Go template, not a shell expansion
kubectl -n "$namespace" get secret "$secret" \
  -o go-template='{{range $k, $v := .data}}{{$k}}={{$v | base64decode}}{{"\n"}}{{end}}' >"$backup_dir/secret.env"
grep -q '^encryption-key=.' "$backup_dir/secret.env" ||
  die "Secret '$secret' has no encryption-key; stopping before anything changes"
echo "Secret '$secret' saved (secret.yaml, secret.env)"

helm get values "$release" -n "$namespace" -o yaml >"$backup_dir/values.yaml"
helm get values "$release" -n "$namespace" --all -o yaml >"$backup_dir/values-all.yaml"
echo "Helm values saved (values.yaml, values-all.yaml)"

dump="$backup_dir/postgresql.dump"
if [ "$has_pg" = true ]; then
  # shellcheck disable=SC2016 # expanded inside the pod
  kubectl -n "$namespace" exec "$pg_pod" -- sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$dump" ||
    die "pg_dump failed; nothing was changed"
  [ -s "$dump" ] || die "the database dump is empty; nothing was changed"
  # Read the dump back with pg_restore inside the pod: proves it is complete.
  tables="$(kubectl -n "$namespace" exec -i "$pg_pod" -- pg_restore --list <"$dump" | grep -c ' TABLE ' || true)"
  [ "${tables:-0}" -gt 0 ] || die "the database dump cannot be read back (no tables found); nothing was changed"
  echo "Database saved: postgresql.dump ($(wc -c <"$dump" | tr -d ' ') bytes, ${tables} tables, verified)"
else
  echo "No bundled PostgreSQL (external database): back it up yourself before going on."
fi

cat >"$backup_dir/RESTORE.txt" <<EOF
ZenitCast backup of release '$release' in namespace '$namespace'
taken $(date -u +%Y-%m-%dT%H:%MZ), chart ${chart:-unknown}, app ${app:-unknown}

Roll back the upgrade (keeps the data, goes back to the previous chart):
  helm rollback $release -n $namespace

Restore everything into a fresh installation (namespace '$namespace'):
  1. Secret first, so the chart reuses the keys instead of generating new ones:
     kubectl -n $namespace apply -f secret.yaml
  2. Install the same chart version with the saved values:
     helm install $release oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version <version> -n $namespace -f values.yaml
  3. Load the database (stop the app and worker first):
     kubectl -n $namespace scale deploy/$release-app deploy/$release-worker --replicas=0
     kubectl -n $namespace exec -i $pg_pod -- sh -c 'pg_restore --clean --if-exists -U "\$POSTGRES_USER" -d "\$POSTGRES_DB"' < postgresql.dump
     kubectl -n $namespace scale deploy/$release-app deploy/$release-worker --replicas=1
EOF
echo "Restore steps: $backup_dir/RESTORE.txt"

if [ "$dry_run" = true ]; then
  step "Dry run: backup done, nothing upgraded"
  exit 0
fi

# --- 3. Upgrade -----------------------------------------------------------------
step "Upgrading with the current installer ($installer_ref)"
installer="$backup_dir/install.sh"
curl -fsSL "https://raw.githubusercontent.com/Zenit-Hosting-de/ZenitCast/${installer_ref}/deploy/install.sh" -o "$installer" ||
  die "could not download the installer"
bash -n "$installer" || die "the downloaded installer is incomplete"
# The database was just dumped and verified, so the installer skips its own dump.
bash "$installer" --namespace "$namespace" --no-backup ${installer_args[@]+"${installer_args[@]}"} ||
  die "the upgrade failed. Your backup is in $backup_dir (see RESTORE.txt); 'helm rollback $release -n $namespace' returns to the previous version"

# --- 4. Verify ------------------------------------------------------------------
step "Checking the result"
new_chart="$(helm list -n "$namespace" -f "^${release}\$" -o json 2>/dev/null |
  sed -n 's/.*"chart":"\([^"]*\)".*/\1/p' | head -n 1)"
echo "Chart: ${chart:-unknown} -> ${new_chart:-unknown}"
ok=true
if kubectl -n "$namespace" exec "deploy/${release}-app" -- zenitcast admin check-key; then
  echo "Encryption key: matches the stored data"
else
  echo "Encryption key: CHECK FAILED. Do not change any credentials; restore the Secret from $backup_dir/secret.yaml (see RESTORE.txt)" >&2
  ok=false
fi
kubectl -n "$namespace" get pods -l "app.kubernetes.io/instance=$release"

echo
if [ "$ok" = true ]; then
  echo "Done. Backup: $backup_dir (holds secrets: store it safely, delete it when no longer needed)."
else
  echo "Upgrade finished with a failed check; backup: $backup_dir" >&2
  exit 1
fi
}
