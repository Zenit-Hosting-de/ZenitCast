# ZenitCast Helm chart

Deploys the ZenitCast **app** and **worker** into an existing namespace. It renders the same objects as the plain
manifests in [`deploy/k8s/`](../../k8s): two Deployments, the app Service, an optional Ingress, NetworkPolicies
(default deny; app: DNS, PostgreSQL, Redis, HTTPS; worker: DNS, Redis, HTTPS only), the worker data PVC, a
ServiceAccount without token automount and an optional Prometheus Operator `PodMonitor`.

PostgreSQL and Redis are **not** part of the chart; point the pods at your existing instances via the Secret.

## Install

```sh
kubectl create namespace zenitcast
kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/warn=restricted

# Secret outside of git (or Sealed Secrets / External Secrets / SOPS). Name: release fullname
# ("zenitcast" for release "zenitcast") or secrets.existingSecret.
kubectl -n zenitcast create secret generic zenitcast \
  --from-literal=database-url='postgres://zenitcast:...@postgres.db.svc:5432/zenitcast?sslmode=require' \
  --from-literal=redis-url='redis://:...@redis.cache.svc:6379/0' \
  --from-literal=encryption-key="$(openssl rand -base64 32)" \
  --from-literal=setup-key="$(openssl rand -hex 24)"

helm upgrade --install zenitcast deploy/helm/zenitcast -n zenitcast \
  --set publicUrl=https://cast.example.org \
  --set trustedProxies=10.244.0.0/16 \
  --set ingress.enabled=true --set ingress.className=nginx \
  --set 'ingress.hosts[0].host=cast.example.org' --set 'ingress.hosts[0].paths[0].path=/' \
  --set 'ingress.tls[0].secretName=zenitcast-tls' --set 'ingress.tls[0].hosts[0]=cast.example.org'
```

Keep your values in your own GitOps repository. [`ci/all-features-values.yaml`](ci/all-features-values.yaml) shows
every option in use (dummy values; CI renders and validates it).

## Notes

- **Secrets.** By default nothing secret is rendered: the pods reference keys in an existing Secret. Each key can
  come from its own Secret (`secrets.<item>.secretName` / `.key`). `secrets.create=true` renders a Secret from
  values; use it only for tests, since the values end up in the Helm release.
- **Worker isolation.** The worker gets only `ZENITCAST_REDIS_URL`: no database URL and no encryption key, and its
  NetworkPolicy allows no PostgreSQL egress. Do not add them via `worker.extraEnv`.
- **Do not scale the worker.** It runs with one replica and `strategy: Recreate` (it owns `/data`). The app can be
  scaled with `app.replicaCount`.
- **Metrics** are served on container port `metrics` (9090, `ZENITCAST_METRICS_ADDR`), which neither the Service
  nor the Ingress exposes. Narrow `networkPolicy.metricsFrom` to your Prometheus namespace.
- **NetworkPolicies.** `networkPolicy.defaultDeny` applies to *all* pods of the namespace; disable it when the
  namespace is shared. Narrow `networkPolicy.postgresTo` / `redisTo` to your instances. The worker needs outbound
  HTTPS to the LLM vendors and the CLI installers' download hosts.
- **Extra presets.** `presets.files` (rendered into a ConfigMap) or `presets.configMap` (existing ConfigMap, one
  `<id>.json` key per preset) is mounted read-only at `/data/presets` in app *and* worker, because the app validates
  adapter configurations against its own presets. The mount hides `/data/presets` on the worker volume. Pods restart
  on changes to `presets.files`; after changing an external ConfigMap, restart both Deployments. Default: none
  (built-in presets only).
- **Source fetches.** Sources may reach private addresses (intranet feeds, in-cluster Services) unless
  `sourcesBlockPrivate=true`; loopback, link-local and metadata addresses are always refused.
- **Ingress.** The login console uses WebSockets on `/api/ws/`; raise the proxy read timeout of your ingress
  controller if needed. Credential archive uploads ("Zugangsdaten hochladen") are up to 16 MiB, so raise the request
  body limit above that (ingress-nginx defaults to 1m: `nginx.ingress.kubernetes.io/proxy-body-size: "17m"` in
  `ingress.annotations`). Set `trustedProxies` to the pod CIDR of the ingress controller.

## Values

| Key | Default | Description |
|---|---|---|
| `nameOverride` | `""` | Override the chart name used in resource names. |
| `fullnameOverride` | `""` | Override the full resource name prefix. |
| `image.repository` | `"ghcr.io/zenit-hosting-de/zenitcast"` | Container image repository. |
| `image.tag` | `""` | Image tag. Defaults to the chart appVersion. |
| `image.digest` | `""` | Image digest (sha256:...). Takes precedence over the tag when set. |
| `image.pullPolicy` | `""` | Image pull policy. Empty uses the Kubernetes default: `Always` for the `latest` tag (the default appVersion), so every node runs the same image, `IfNotPresent` for a version tag or digest. |
| `imagePullSecrets` | `[]` | Image pull secrets (list of {name: ...}). |
| `publicUrl` | `"https://zenitcast.example.com"` | Public base URL of the installation (ZENITCAST_PUBLIC_URL). |
| `trustedProxies` | `""` | Trusted reverse proxy CIDRs (ZENITCAST_TRUSTED_PROXIES), e.g. the pod CIDR of your ingress controller. |
| `redisPrefix` | `"zc:"` | Redis key prefix (ZENITCAST_REDIS_PREFIX). |
| `logLevel` | `"info"` | Log level (ZENITCAST_LOG_LEVEL). |
| `logFormat` | `"json"` | Log format (ZENITCAST_LOG_FORMAT). |
| `sourcesBlockPrivate` | `false` | Also refuse source fetches to private ranges (ZENITCAST_SOURCES_BLOCK_PRIVATE, app only): RFC 1918, fc00::/7, 100.64.0.0/10. Breaks feeds on in-cluster Services or other intranet hosts. |
| `presets.configMap` | `""` | Name of an existing ConfigMap whose keys are preset files (<id>.json). Takes precedence over files. |
| `presets.files` | `{}` | Preset files rendered into a ConfigMap (file name -> JSON content), e.g. {"my-cli.json": "{...}"}. |
| `secrets.existingSecret` | `""` | Name of an existing Secret that holds all keys. Defaults to the release fullname. |
| `secrets.create` | `false` | Create the Secret from the values below. Not recommended outside of tests; prefer kubectl create secret, Sealed Secrets, External Secrets or SOPS. |
| `secrets.databaseUrl.secretName` | `""` | Secret name for ZENITCAST_DATABASE_URL (app only). Empty: existingSecret. |
| `secrets.databaseUrl.key` | `"database-url"` | Secret key for ZENITCAST_DATABASE_URL. |
| `secrets.databaseUrl.value` | `""` | Value, only used with secrets.create. |
| `secrets.redisUrl.secretName` | `""` | Secret name for ZENITCAST_REDIS_URL (app and worker). Empty: existingSecret. |
| `secrets.redisUrl.key` | `"redis-url"` | Secret key for ZENITCAST_REDIS_URL. |
| `secrets.redisUrl.value` | `""` | Value, only used with secrets.create. |
| `secrets.encryptionKey.secretName` | `""` | Secret name for ZENITCAST_ENCRYPTION_KEY (app only). Empty: existingSecret. |
| `secrets.encryptionKey.key` | `"encryption-key"` | Secret key for ZENITCAST_ENCRYPTION_KEY. |
| `secrets.encryptionKey.value` | `""` | Value, only used with secrets.create. |
| `secrets.encryptionKeyOld.secretName` | `""` | Secret name for ZENITCAST_ENCRYPTION_KEY_OLD (app only, optional). Empty: existingSecret. |
| `secrets.encryptionKeyOld.key` | `"encryption-key-old"` | Secret key for ZENITCAST_ENCRYPTION_KEY_OLD. |
| `secrets.encryptionKeyOld.value` | `""` | Value, only used with secrets.create. |
| `secrets.setupKey.secretName` | `""` | Secret name for ZENITCAST_SETUP_KEY (app only, optional). Empty: existingSecret. |
| `secrets.setupKey.key` | `"setup-key"` | Secret key for ZENITCAST_SETUP_KEY. |
| `secrets.setupKey.value` | `""` | Value, only used with secrets.create. |
| `secrets.githubToken.secretName` | `""` | Secret name for ZENITCAST_GITHUB_TOKEN (app only, optional). Empty: existingSecret. |
| `secrets.githubToken.key` | `"github-token"` | Secret key for ZENITCAST_GITHUB_TOKEN. |
| `secrets.githubToken.value` | `""` | Value, only used with secrets.create. |
| `serviceAccount.create` | `true` | Create a ServiceAccount for both pods. |
| `serviceAccount.name` | `""` | ServiceAccount name. Defaults to the fullname (or "default" when create is false). |
| `serviceAccount.annotations` | `{}` | ServiceAccount annotations. |
| `podSecurityContext` | `{"runAsNonRoot":true,"runAsUser":10001,"runAsGroup":10001,"fsGroup":10001,"fsGroupChangePolicy":"OnRootMismatch","seccompProfile":{"type":"RuntimeDefault"}}` | Pod security context (both pods). |
| `securityContext` | `{"runAsNonRoot":true,"runAsUser":10001,"runAsGroup":10001,"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true,"capabilities":{"drop":["ALL"]},"seccompProfile":{"type":"RuntimeDefault"}}` | Container security context (both containers). |
| `podAnnotations` | `{}` | Pod annotations (both pods). |
| `podLabels` | `{}` | Extra pod labels (both pods). |
| `nodeSelector` | `{}` | Default nodeSelector (both pods; app.nodeSelector / worker.nodeSelector override). |
| `tolerations` | `[]` | Default tolerations (both pods; per-component values override). |
| `affinity` | `{}` | Default affinity (both pods; per-component values override). |
| `app.replicaCount` | `1` | Number of app replicas. The app can be scaled. |
| `app.resources` | `{"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"memory":"512Mi"}}` | App resources. |
| `app.tmpSizeLimit` | `"256Mi"` | Size limit of the /tmp emptyDir. |
| `app.terminationGracePeriodSeconds` | `90` | Termination grace period. Keep it at least 30s above the 60s publish timeout, so a publish in flight finishes on shutdown instead of being retried (possible double post). |
| `app.nodeSelector` | `{}` | Per-component nodeSelector (overrides nodeSelector). |
| `app.tolerations` | `[]` | Per-component tolerations (overrides tolerations). |
| `app.affinity` | `{}` | Per-component affinity (overrides affinity). |
| `app.extraEnv` | `[]` | Extra environment variables (list of EnvVar). |
| `worker.allowCustomCommands` | `false` | Allow custom CLI commands (ZENITCAST_ALLOW_CUSTOM_COMMANDS, set on app and worker). The worker always runs with 1 replica. |
| `worker.timezone` | `""` | Time zone of the worker (IANA name, e.g. Europe/Berlin; sets TZ). Limit reset times printed without a zone are read in it. Empty = UTC. |
| `worker.resources` | `{"requests":{"cpu":"250m","memory":"512Mi"},"limits":{"memory":"2Gi"}}` | Worker resources. |
| `worker.tmpSizeLimit` | `"1Gi"` | Size limit of the /tmp emptyDir. |
| `worker.terminationGracePeriodSeconds` | `60` | Termination grace period. |
| `worker.nodeSelector` | `{}` | Per-component nodeSelector (overrides nodeSelector). |
| `worker.tolerations` | `[]` | Per-component tolerations (overrides tolerations). |
| `worker.affinity` | `{}` | Per-component affinity (overrides affinity). |
| `worker.extraEnv` | `[]` | Extra environment variables (list of EnvVar). Do not add DB credentials or the encryption key. |
| `persistence.enabled` | `true` | Persist the worker data dir (/data: installed CLIs and their logins). Without it an emptyDir is used. |
| `persistence.existingClaim` | `""` | Use an existing PVC instead of creating one. |
| `persistence.storageClass` | `""` | StorageClass of the PVC ("" = cluster default). |
| `persistence.accessModes` | `["ReadWriteOnce"]` | Access modes of the PVC. |
| `persistence.size` | `"5Gi"` | Size of the PVC. |
| `persistence.annotations` | `{}` | PVC annotations (e.g. helm.sh/resource-policy: keep). |
| `service.type` | `"ClusterIP"` | Service type of the app. |
| `service.port` | `80` | Service port (targets container port http/8080). |
| `ingress.enabled` | `false` | Create an Ingress for the app. The login console uses WebSockets on /api/ws/. |
| `ingress.className` | `""` | IngressClass name. |
| `ingress.annotations` | `{}` | Ingress annotations. |
| `ingress.hosts` | `[{"host":"zenitcast.example.com","paths":[{"path":"/","pathType":"Prefix"}]}]` | Hosts and paths. |
| `ingress.tls` | `[]` | TLS entries (list of {secretName, hosts}). |
| `networkPolicy.enabled` | `true` | Create NetworkPolicies for app and worker. |
| `networkPolicy.defaultDeny` | `true` | Also create a default-deny policy for all pods of the release namespace. |
| `networkPolicy.dnsPodLabels` | `{"k8s-app":"kube-dns"}` | Pod labels of the cluster DNS (namespaceSelector: any namespace). |
| `networkPolicy.metricsFrom` | `[{"namespaceSelector":{}}]` | Peers (NetworkPolicyPeer list) allowed to reach the metrics port 9090. |
| `networkPolicy.postgresTo` | `[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}]` | Egress destinations for PostgreSQL. Narrow to your instance. |
| `networkPolicy.postgresPort` | `5432` | PostgreSQL port. |
| `networkPolicy.redisTo` | `[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}]` | Egress destinations for Redis. Narrow to your instance. |
| `networkPolicy.redisPort` | `6379` | Redis port. |
| `networkPolicy.httpsTo` | `[{"ipBlock":{"cidr":"0.0.0.0/0"}},{"ipBlock":{"cidr":"::/0"}}]` | Destinations for outbound HTTPS (443). |
| `networkPolicy.appExtraEgress` | `[]` | Additional egress rules for the app. |
| `networkPolicy.workerExtraEgress` | `[]` | Additional egress rules for the worker. |
| `podMonitor.enabled` | `false` | Create a Prometheus Operator PodMonitor for app and worker (port metrics). |
| `podMonitor.labels` | `{}` | Extra labels (e.g. for the Prometheus podMonitorSelector). |
| `podMonitor.interval` | `""` | Scrape interval ("" = Prometheus default). |
| `podMonitor.scrapeTimeout` | `""` | Scrape timeout ("" = Prometheus default). |
