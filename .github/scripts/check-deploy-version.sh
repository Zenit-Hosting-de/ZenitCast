#!/usr/bin/env bash
# Checks that every shipped deployment file pins the same image version:
# deploy/k8s (app and worker), the compose default, example.env and the Helm
# chart appVersion. With an argument (a release tag such as v1.2.3), the
# version must also equal that tag.
set -euo pipefail
cd "$(dirname "$0")/../.."

image='ghcr.io/zenit-hosting-de/zenitcast'
declare -A found
found[k8s-app]="$(jq -r '.spec.template.spec.containers[] | select(.name == "app") | .image' deploy/k8s/30-deployment-app.json)"
found[k8s-worker]="$(jq -r '.spec.template.spec.containers[] | select(.name == "worker") | .image' deploy/k8s/31-deployment-worker.json)"
found[k8s-app]="${found[k8s-app]#"${image}:"}"
found[k8s-worker]="${found[k8s-worker]#"${image}:"}"
found[compose]="$(grep -o 'ZENITCAST_VERSION:-[^}]*' deploy/compose/compose.json | sort -u | sed 's/ZENITCAST_VERSION:-//' || true)"
found[example.env]="$(sed -n 's/^ZENITCAST_VERSION=//p' deploy/compose/example.env)"
found[chart]="$(sed -n "s/^appVersion:[[:space:]]*[\"']\{0,1\}\([^\"']*\)[\"']\{0,1\}[[:space:]]*$/\1/p" deploy/helm/zenitcast/Chart.yaml)"

want="${1:-${found[chart]}}"
status=0
for k in "${!found[@]}"; do
  v="${found[$k]}"
  if ! [[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "::error::${k}: image version '${v}' is not a pinned release tag vX.Y.Z"
    status=1
  elif [ "$v" != "$want" ]; then
    echo "::error::${k}: image version ${v}, expected ${want}"
    status=1
  fi
done
if [ "$status" -eq 0 ]; then echo "deployment files pin ${want}"; fi
exit "$status"
