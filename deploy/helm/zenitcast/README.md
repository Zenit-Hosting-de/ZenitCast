# ZenitCast Helm chart

Deploys ZenitCast into one namespace: the **app** and **worker** Deployments, the app Service, an optional Ingress,
NetworkPolicies (default deny, least privilege), the worker data PVC, a ServiceAccount without token automount, an
optional Prometheus Operator `PodMonitor` and a `helm test` pod.

By default the chart also runs a small **PostgreSQL 17** (official `postgres` image, PostgreSQL License) and a
**Valkey 8** (Redis-compatible, BSD-3-Clause) as single-instance StatefulSets, and generates every secret. So one
command gives a working installation:

```sh
helm install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z \
  -n zenitcast --create-namespace
# or from a checkout:
helm install zenitcast deploy/helm/zenitcast -n zenitcast --create-namespace

helm test zenitcast -n zenitcast --logs          # GET /readyz through the Service must answer "ok"
kubectl -n zenitcast port-forward svc/zenitcast-app 8080:80
# open http://localhost:8080 and sign in with the setup key:
kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo
```

The bundled services are meant for small installations and tests. For production use a managed PostgreSQL (and
Redis/Valkey) with backups, see [External PostgreSQL and Redis](#external-postgresql-and-redis).

All pods (including PostgreSQL, Valkey and the test pod) satisfy the Pod Security Standard `restricted`; label the
namespace to enforce it:

```sh
kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/warn=restricted
```

## With an Ingress

```sh
helm upgrade --install zenitcast deploy/helm/zenitcast -n zenitcast --create-namespace \
  --set trustedProxies=10.244.0.0/16 \
  --set ingress.enabled=true --set ingress.className=nginx \
  --set 'ingress.hosts[0].host=cast.example.org' --set 'ingress.hosts[0].paths[0].path=/' \
  --set 'ingress.tls[0].secretName=zenitcast-tls' --set 'ingress.tls[0].hosts[0]=cast.example.org' \
  --set 'ingress.annotations.nginx\.ingress\.kubernetes\.io/proxy-body-size=17m'
```

`publicUrl` defaults to `https://<first ingress host>` (`http://` when no TLS entry covers it) and to
`http://localhost:8080` without an Ingress; set it explicitly when the app is reached under another URL.

## Secrets

With the defaults (`secrets.autoGenerate=true`, no `secrets.existingSecret`) the chart creates the Secret
`<fullname>` (`zenitcast` for release `zenitcast`) with:

| Key | Content |
|---|---|
| `encryption-key` | 32 random bytes, base64 (`ZENITCAST_ENCRYPTION_KEY`) |
| `setup-key` | 32 random characters for the first admin account |
| `postgres-password`, `database-url` | only with `postgresql.enabled` |
| `redis-password`, `redis-url` | only with `redis.enabled` |

- Values are generated once and read back with `lookup` on every upgrade, so they never change. Keys you add to
  the Secret yourself (e.g. `github-token`) are kept as well.
- The Secret carries `helm.sh/resource-policy: keep`: `helm uninstall` leaves it in place, because without the
  encryption key the stored credentials cannot be decrypted. A reinstall with the same release name takes it over
  again.
- **Back up the encryption key** right after the installation:
  `kubectl -n zenitcast get secret zenitcast -o yaml > zenitcast-secret-backup.yaml` (store it outside the cluster).
- Tools that render without cluster access (`helm template`, Argo CD) cannot read the Secret back and would generate
  new values on every render. With them, create the Secret yourself and set `secrets.existingSecret`.
- `secrets.existingSecret=<name>`: nothing is generated; the pods read all keys from that Secret. With the bundled
  services it must also hold `postgres-password` and `redis-password` and matching `database-url`
  (`postgres://zenitcast:<pw>@<fullname>-postgresql:5432/zenitcast?sslmode=disable`) and `redis-url`
  (`redis://:<pw>@<fullname>-redis:6379/0`).
- Per key, `secrets.<item>.secretName` / `.key` point at another Secret. `secrets.create=true` renders the Secret from
  `secrets.<item>.value` (tests only: the values end up in the Helm release); empty values are generated.
- A Secret `<fullname>` that already exists and was not created by this release (for example made with kubectl for
  chart 0.1) is never taken over; the pods simply use it.

## External PostgreSQL and Redis

For production, disable the bundled services and provide the URLs:

```sh
kubectl -n zenitcast create secret generic zenitcast \
  --from-literal=database-url='postgres://zenitcast:...@postgres.db.svc:5432/zenitcast?sslmode=require' \
  --from-literal=redis-url='redis://:...@redis.cache.svc:6379/0' \
  --from-literal=encryption-key="$(openssl rand -base64 32)" \
  --from-literal=setup-key="$(openssl rand -hex 24)"

helm upgrade --install zenitcast deploy/helm/zenitcast -n zenitcast \
  --set postgresql.enabled=false --set redis.enabled=false \
  --set secrets.existingSecret=zenitcast \
  --set 'networkPolicy.postgresTo[0].ipBlock.cidr=10.20.0.10/32'
```

Narrow `networkPolicy.postgresTo` / `redisTo` to your instances. [`ci/external-deps-values.yaml`](ci/external-deps-values.yaml)
shows this layout. Upgrading an installation of chart 0.1 (external services, Secret made with kubectl): set
`postgresql.enabled=false` and `redis.enabled=false`, otherwise the chart starts empty bundled services that your
Secret has no passwords for.

## Upgrade

```sh
helm upgrade zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast --reset-then-reuse-values
```

`--reset-then-reuse-values` (Helm 3.14+) keeps your settings and takes the new chart's defaults; plain
`--reuse-values` keeps the old chart's defaults and fails on options added since. Back up the database first (see below): the app migrates the schema on start and migrations only move forward. The
bundled PostgreSQL stays on major version 17; a new major version needs a dump and restore, not just a new image tag.
After switching between bundled and external services, restart app and worker
(`kubectl -n zenitcast rollout restart deploy`), since the URLs in the Secret changed.

## Backup of the bundled PostgreSQL

```sh
# dump (custom format) to the local machine
kubectl -n zenitcast exec zenitcast-postgresql-0 -- \
  sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > zenitcast.dump
# restore into the running instance (stop the app first)
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=0
kubectl -n zenitcast exec -i zenitcast-postgresql-0 -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast.dump
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=1
```

Back up the Secret (encryption key) as well; Valkey only holds queues and caches and needs no backup. Volume
snapshots of the PVC `data-zenitcast-postgresql-0` are an alternative if your storage supports them.

## Uninstall

```sh
helm uninstall zenitcast -n zenitcast
```

On purpose, this keeps the Secret `zenitcast` (encryption key, passwords) and the PVCs of the bundled services
(`data-zenitcast-postgresql-0`, `data-zenitcast-redis-0`), so a reinstall finds its data again. The worker PVC
`zenitcast-data` is deleted unless `persistence.annotations` contains `helm.sh/resource-policy: keep`. To remove
everything deliberately (all data is lost):

```sh
kubectl -n zenitcast delete secret zenitcast
kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0
kubectl delete namespace zenitcast   # if the namespace only held ZenitCast
```

Delete the Secret and the PostgreSQL PVC together: a new installation with an old database but a new encryption key
cannot decrypt the stored credentials, and a new password does not match the initialized database.

## Notes

- **Worker isolation.** The worker gets only `ZENITCAST_REDIS_URL`: no database URL and no encryption key, and its
  NetworkPolicy allows no PostgreSQL egress. Do not add them via `worker.extraEnv`.
- **Do not scale the worker.** It runs with one replica and `strategy: Recreate` (it owns `/data`). The app can be
  scaled with `app.replicaCount`.
- **Metrics** are served on container port `metrics` (9090, `ZENITCAST_METRICS_ADDR`), which neither the Service
  nor the Ingress exposes. Narrow `networkPolicy.metricsFrom` to your Prometheus namespace.
- **NetworkPolicies.** `networkPolicy.defaultDeny` applies to *all* pods of the namespace; disable it when the
  namespace is shared. The bundled PostgreSQL accepts connections only from the app pods, Valkey only from app and
  worker; neither has egress. With the bundled services, app and worker may only reach their pods; with external
  ones, `networkPolicy.postgresTo` / `redisTo` apply. The worker needs outbound HTTPS to the LLM vendors and the CLI
  installers' download hosts. The test pod may only reach DNS and the app.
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
- **Images.** PostgreSQL and Valkey are pinned by tag and digest (`postgresql.image.tag`, `redis.image.tag`). The
  test pod uses the app image (it ships `curl`); `tests.image` overrides it.
- **Validation.** `values.schema.json` checks types and rejects unknown keys in the chart's sections. Keep your
  values in your own GitOps repository; [`ci/all-features-values.yaml`](ci/all-features-values.yaml) shows every
  option in use (dummy values; CI renders and validates it).

## Values

| Key | Default | Description |
|---|---|---|
| `nameOverride` | `""` | Override the chart name used in resource names. |
| `fullnameOverride` | `""` | Override the full resource name prefix. |
| `image.repository` | `"ghcr.io/zenit-hosting-de/zenitcast"` | Container image repository. |
| `image.tag` | `""` | Image tag. Defaults to the chart appVersion. |
| `image.digest` | `""` | Image digest (sha256:...). Takes precedence over the tag when set. |
| `image.pullPolicy` | `""` | Image pull policy. Empty uses the Kubernetes default: `IfNotPresent` for a version tag (the default appVersion) or digest, `Always` for `latest`. |
| `imagePullSecrets` | `[]` | Image pull secrets (list of {name: ...}). |
| `publicUrl` | `""` | Public base URL of the installation (ZENITCAST_PUBLIC_URL). Empty: https://<first ingress host> (http:// without a TLS entry for it) with ingress.enabled, else http://localhost:8080 (for kubectl port-forward). |
| `trustedProxies` | `""` | Trusted reverse proxy CIDRs (ZENITCAST_TRUSTED_PROXIES), e.g. the pod CIDR of your ingress controller. |
| `redisPrefix` | `"zc:"` | Redis key prefix (ZENITCAST_REDIS_PREFIX). |
| `logLevel` | `"info"` | Log level (ZENITCAST_LOG_LEVEL). |
| `logFormat` | `"json"` | Log format (ZENITCAST_LOG_FORMAT). |
| `sourcesBlockPrivate` | `false` | Also refuse source fetches to private ranges (ZENITCAST_SOURCES_BLOCK_PRIVATE, app only): RFC 1918, fc00::/7, 100.64.0.0/10. Breaks feeds on in-cluster Services or other intranet hosts. |
| `presets.configMap` | `""` | Name of an existing ConfigMap whose keys are preset files (<id>.json). Takes precedence over files. |
| `presets.files` | `{}` | Preset files rendered into a ConfigMap (file name -> JSON content), e.g. {"my-cli.json": "{...}"}. |
| `secrets.existingSecret` | `""` | Name of an existing Secret that holds all keys. When set, nothing is generated. Empty: the chart manages the Secret <fullname> (see autoGenerate). |
| `secrets.autoGenerate` | `true` | Generate the Secret <fullname> (keys encryption-key, setup-key; with the bundled services also postgres-password, redis-password, database-url, redis-url). Generated values survive upgrades. Ignored when existingSecret is set. A Secret <fullname> that was created outside of Helm is left alone. |
| `secrets.create` | `false` | Create the Secret from the values below. Not recommended outside of tests; prefer kubectl create secret, Sealed Secrets, External Secrets or SOPS. Empty values are generated like with autoGenerate (database/redis URL only for the bundled services). |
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
| `postgresql.enabled` | `true` | Deploy a single-instance PostgreSQL StatefulSet (<fullname>-postgresql) and point the app at it. |
| `postgresql.image.repository` | `"docker.io/library/postgres"` | PostgreSQL image repository. |
| `postgresql.image.tag` | `"17-alpine@sha256:f9cf3e1f0066f0eb0c48707d864f0ac5941e9ff454a072077d97a4d278d07d73"` | PostgreSQL image tag, pinned by digest. Stay on major version 17: a new major needs a dump and restore. |
| `postgresql.image.pullPolicy` | `"IfNotPresent"` | Image pull policy. |
| `postgresql.auth.database` | `"zenitcast"` | Database name (only applied when the volume is initialized). |
| `postgresql.auth.username` | `"zenitcast"` | Database user (only applied when the volume is initialized). The password is generated (Secret key postgres-password). |
| `postgresql.persistence.size` | `"8Gi"` | Size of the data PVC. |
| `postgresql.persistence.storageClass` | `""` | StorageClass of the data PVC ("" = cluster default). |
| `postgresql.persistence.accessModes` | `["ReadWriteOnce"]` | Access modes of the data PVC. |
| `postgresql.resources` | `{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"memory":"1Gi"}}` | PostgreSQL resources. |
| `postgresql.nodeSelector` | `{}` | nodeSelector (overrides nodeSelector). |
| `postgresql.tolerations` | `[]` | Tolerations (overrides tolerations). |
| `postgresql.affinity` | `{}` | Affinity (overrides affinity). |
| `redis.enabled` | `true` | Deploy a single-instance Valkey StatefulSet (<fullname>-redis) with a password and AOF persistence and point app and worker at it. |
| `redis.image.repository` | `"docker.io/valkey/valkey"` | Valkey image repository. |
| `redis.image.tag` | `"8-alpine@sha256:c3b7a10e8080c9de0c61791a78c791b293fa440e791d7b67bcd2be968f3446a7"` | Valkey image tag, pinned by digest. |
| `redis.image.pullPolicy` | `"IfNotPresent"` | Image pull policy. |
| `redis.persistence.size` | `"1Gi"` | Size of the data PVC. |
| `redis.persistence.storageClass` | `""` | StorageClass of the data PVC ("" = cluster default). |
| `redis.persistence.accessModes` | `["ReadWriteOnce"]` | Access modes of the data PVC. |
| `redis.resources` | `{"requests":{"cpu":"50m","memory":"64Mi"},"limits":{"memory":"512Mi"}}` | Valkey resources. |
| `redis.nodeSelector` | `{}` | nodeSelector (overrides nodeSelector). |
| `redis.tolerations` | `[]` | Tolerations (overrides tolerations). |
| `redis.affinity` | `{}` | Affinity (overrides affinity). |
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
| `networkPolicy.postgresTo` | `[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}]` | Egress destinations for an external PostgreSQL (postgresql.enabled=false). Narrow to your instance. With the bundled PostgreSQL the app may only reach its pods. |
| `networkPolicy.postgresPort` | `5432` | Port of the external PostgreSQL. |
| `networkPolicy.redisTo` | `[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}]` | Egress destinations for an external Redis (redis.enabled=false). Narrow to your instance. With the bundled Valkey app and worker may only reach its pods. |
| `networkPolicy.redisPort` | `6379` | Port of the external Redis. |
| `networkPolicy.httpsTo` | `[{"ipBlock":{"cidr":"0.0.0.0/0"}},{"ipBlock":{"cidr":"::/0"}}]` | Destinations for outbound HTTPS (443). |
| `networkPolicy.appExtraEgress` | `[]` | Additional egress rules for the app. |
| `networkPolicy.workerExtraEgress` | `[]` | Additional egress rules for the worker. |
| `tests.image` | `""` | Image of the helm test pod (needs sh and curl). Empty: the app image (image.*), which ships both. |
| `tests.resources` | `{"requests":{"cpu":"10m","memory":"16Mi"},"limits":{"memory":"64Mi"}}` | Resources of the helm test pod. |
| `podMonitor.enabled` | `false` | Create a Prometheus Operator PodMonitor for app and worker (port metrics). |
| `podMonitor.labels` | `{}` | Extra labels (e.g. for the Prometheus podMonitorSelector). |
| `podMonitor.interval` | `""` | Scrape interval ("" = Prometheus default). |
| `podMonitor.scrapeTimeout` | `""` | Scrape timeout ("" = Prometheus default). |
