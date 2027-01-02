# ZenitCast Helm chart

Deploys ZenitCast into one namespace: the **app** and **worker** Deployments, the app Service (ClusterIP, NodePort
or LoadBalancer), an optional Ingress,
NetworkPolicies (default deny, least privilege), the worker data PVC, a ServiceAccount without token automount, an
optional Prometheus Operator `PodMonitor` and a `helm test` pod.

By default the chart also runs a small **PostgreSQL 17** (official `postgres` image, PostgreSQL License) and a
**Valkey 8** (Redis-compatible, BSD-3-Clause) as single-instance StatefulSets and generates every secret, so it
installs without any preparation. All pods meet the Pod Security Standard `restricted`; the security settings are
fixed in the templates, not values.

## Install

The simplest way is the install script in the repository. It creates the namespace with the `restricted` label,
installs or upgrades the chart and prints the URL, the setup key and the backup command:

```sh
./deploy/install.sh                                   # port-forward access
./deploy/install.sh --domain cast.example.org --ingress-class nginx --cert-manager-issuer letsencrypt
./deploy/install.sh --help                            # all options
```

With Helm directly:

```sh
kubectl create namespace zenitcast
kubectl label namespace zenitcast pod-security.kubernetes.io/enforce=restricted
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
  --reset-then-reuse-values --server-side=false --wait --timeout 10m
# or from a checkout: helm upgrade --install zenitcast deploy/helm/zenitcast -n zenitcast ...

helm test zenitcast -n zenitcast --logs          # GET /readyz through the Service must answer "ok"
kubectl -n zenitcast port-forward svc/zenitcast-app 8080:80
# open http://localhost:8080 and sign in with the setup key:
kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo
```

> **Important when upgrading OCI edge charts (`image.digest`):** Every published edge chart pins a new default
> `image.digest`. Passing `--reuse-values` carries over the **previous** release's `image.digest` and prevents pods
> from rolling out to the new image. Always pass `--reset-then-reuse-values` or supply your explicit values explicitly
> during `helm upgrade`.

### Isolated Dev environment example (`zenitcast-dev`)

```sh
kubectl create namespace zenitcast-dev --dry-run=client -o yaml | kubectl apply -f -
kubectl label namespace zenitcast-dev \
  pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/audit=restricted \
  pod-security.kubernetes.io/warn=restricted \
  --overwrite
helm upgrade --install zenitcast-dev oci://ghcr.io/zenit-hosting-de/charts/zenitcast \
  --version X.Y.Z -n zenitcast-dev \
  --set ingress.enabled=true --set ingress.className=nginx --set ingress.nginxAnnotations=true \
  --set ingress.host=cast-dev.example.org --set ingress.tls.clusterIssuer=letsencrypt-prod \
  --set publicUrl=https://cast-dev.example.org --set logLevel=debug --set timezone=Europe/Berlin \
  --wait --timeout 5m
```

The bundled services are meant for small installations and tests. For production use a managed PostgreSQL (and
Redis/Valkey) with backups, see [External PostgreSQL and Redis](#external-postgresql-and-redis).

## Access

Choose one way to reach the web UI when installing. The app Service is always `<fullname>-app` on port 80
(`zenitcast-app` for release `zenitcast`); `helm install` prints the matching instructions for the chosen mode.

| Mode | Values | URL |
|---|---|---|
| Ingress (recommended) | `ingress.enabled=true`, `ingress.host`, optional `ingress.className`, `ingress.tls.*` | `https://<host>` (`http://` without TLS) |
| NodePort | `service.type=NodePort`, optional `service.nodePort` (30000-32767), `publicUrl` | `http://<node-ip>:<node-port>` |
| LoadBalancer | `service.type=LoadBalancer`, `publicUrl` | `http://<external-ip>` |
| none (default) | nothing | `kubectl port-forward`, `http://localhost:8080` |

**Ingress** with a certificate from cert-manager (or an existing TLS Secret, or no TLS):

```sh
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
  --reset-then-reuse-values --set ingress.enabled=true --set ingress.className=nginx \
  --set ingress.host=cast.example.org --set ingress.tls.clusterIssuer=letsencrypt
# existing certificate: --set ingress.tls.secretName=zenitcast-tls; no TLS: omit both (http://)
```

- `ingress.host` is required with `ingress.enabled=true`. An empty `ingress.className` uses the cluster's default
  IngressClass.
- With `ingress.tls.clusterIssuer` the chart adds the `cert-manager.io/cluster-issuer` annotation and cert-manager
  stores the certificate in the Secret `<fullname>-tls` (or `ingress.tls.secretName` if set).
- With ingress-nginx the chart raises the body size limit to 52m (style screenshot imports accept up to 6 × 8 MiB
  multipart / 50 MiB cap; credential archive uploads are up to 16 MiB) and
  the proxy timeouts for the WebSocket of the login console (`/api/ws/`). `ingress.nginxAnnotations` decides:
  - `name` (default): the annotations are added when `ingress.className` contains `nginx`. This needs no cluster
    access. `install.sh` sets `true` or `false` itself from the controller of the chosen class.
  - `auto`: the chart looks up the IngressClass (`ingress.className`, or the class marked as cluster default) and
    adds the annotations when its controller is `k8s.io/ingress-nginx`, whatever the class is called. IngressClasses
    are cluster-scoped: `auto` needs `get` and `list` on `ingressclasses.networking.k8s.io`, which a namespace admin
    (the `admin` ClusterRole bound by a RoleBinding) does not have; helm then fails with "forbidden". Without
    cluster access (`helm template`, Argo CD, dry runs) the lookup is empty and a class name containing `nginx`
    counts instead.
  - `true` / `false`: always / never add them, e.g. `true` for an ingress-nginx class named `public` rendered by a
    GitOps tool ([`ci/ingress-nginx-values.yaml`](ci/ingress-nginx-values.yaml)).

  Other controllers such as traefik get no extra annotations; they need no change for these limits by default,
  otherwise set the equivalent `ingress.annotations`.
- **Client IP behind the Ingress.** With `ingress.enabled=true` and an empty `trustedProxies` the app trusts
  `X-Forwarded-For` from the private ranges `10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`, where ingress controller pods
  usually run, so the login rate limit and the audit log see the real client IP. An explicit `trustedProxies`
  (comma-separated IPs/CIDRs) always wins: narrow it to the pod CIDR of your controller, e.g.
  `--set trustedProxies=10.244.0.0/16`. Without an Ingress no proxy is trusted by default.

**NodePort** (e.g. bare metal or k3s without an ingress controller):

```sh
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
  --reset-then-reuse-values --set service.type=NodePort --set service.nodePort=30080 \
  --set publicUrl=http://192.0.2.10:30080
kubectl get nodes -o wide     # node addresses
```

Without `service.nodePort` Kubernetes picks a free port; read it with
`kubectl -n zenitcast get svc zenitcast-app -o jsonpath='{.spec.ports[0].nodePort}'`. `service.nodePort` is only
allowed with `service.type=NodePort`; the chart fails otherwise.

**LoadBalancer** (cloud providers, MetalLB, k3s ServiceLB):

```sh
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
  --reset-then-reuse-values --set service.type=LoadBalancer
kubectl -n zenitcast get svc zenitcast-app -w     # wait for EXTERNAL-IP
helm upgrade zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
  --reset-then-reuse-values --set publicUrl=http://<external-ip>
```

The LoadBalancer serves plain HTTP on port 80; for HTTPS use an Ingress.

**None / port-forward** (default, for tests and a first look):

```sh
helm upgrade --install zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast
kubectl -n zenitcast port-forward svc/zenitcast-app 8080:80     # open http://localhost:8080
```

**publicUrl.** It defaults to `https://<ingress.host>` with TLS (`http://` without) and to `http://localhost:8080`
otherwise. With NodePort or LoadBalancer the address is only known after the installation: set `publicUrl` to it
then (OAuth callbacks and links use it). Set it also when the app is reached under another URL.

**NetworkPolicy.** The app accepts HTTP (container port 8080) from any source, so the ingress controller (any
namespace), NodePort and LoadBalancer traffic and port-forward all work with `networkPolicy.enabled=true`. Metrics
(9090) stay limited to `networkPolicy.metricsFrom`.

**Discord HTTP Interactions.** If you use Discord slash commands or interactive review buttons, configure a public
HTTPS Ingress (`ingress.enabled=true`, `ingress.host`, and valid TLS via `ingress.tls.clusterIssuer` or
`ingress.tls.secretName`) and register `https://<host>/api/discord/interactions` as the Interactions Endpoint URL
in the Discord Developer Portal. The chart's default Ingress rule (`path: /`, `pathType: Prefix`) already routes
`POST /api/discord/interactions` to `<fullname>-app`.

- The endpoint is stateless, CSRF-exempt, and verified via Ed25519 signatures (`X-Signature-Ed25519` and
  `X-Signature-Timestamp` against the stored Discord public key); no session cookie is required.
- Discord requires valid HTTPS and rejects plain HTTP or self-signed certificates. If you add SSO, forward-auth, or
  basic-auth annotations to your Ingress, exempt `/api/discord/interactions` so Discord's signed POST requests can
  reach the app.
- Set `trustedProxies` accurately: the endpoint enforces an IP-based rate limit (`120/min`, burst `30`).

## Secrets

Without `secrets.existingSecret` the chart creates the Secret `<fullname>` (`zenitcast` for release `zenitcast`):

| Key | Content |
|---|---|
| `encryption-key` | 32 random bytes, base64 (`ZENITCAST_ENCRYPTION_KEY`) |
| `setup-key` | 32 random characters for the first admin account |
| `postgres-password`, `database-url` | only with `postgresql.enabled` |
| `redis-password`, `redis-url` | only with `redis.enabled` |

- Values are generated once and read back with `lookup` on every upgrade, so they never change. Keys you add to
  the Secret yourself (`github-token`, `encryption-key-old`) are kept and passed to the app.
- The Secret carries `helm.sh/resource-policy: keep`: `helm uninstall` leaves it in place, because without the
  encryption key the stored credentials cannot be decrypted. A reinstall with the same release name takes it over
  again.
- **Back up the encryption key** right after the installation and store the file outside the cluster:

  ```sh
  (umask 077; kubectl -n zenitcast get secret zenitcast -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)
  ```

  The `jq` filter drops the cluster-specific metadata, so `kubectl apply -f zenitcast-secret-backup.json` restores it
  in this or a new cluster (see [Restore to a new cluster](#restore-to-a-new-cluster)).
- Tools that render without cluster access (`helm template`, Argo CD) cannot read the Secret back and would generate
  new values on every render. With them, create the Secret yourself and set `secrets.existingSecret`.
- `secrets.existingSecret=<name>`: nothing is generated; the pods read all keys from that Secret (`encryption-key`,
  `database-url`, `redis-url`; optional `setup-key`, `github-token`, `encryption-key-old`). With the bundled services
  it must also hold `postgres-password` / `redis-password` and the matching URLs
  (`postgres://zenitcast:<pw>@<fullname>-postgresql:5432/zenitcast?sslmode=disable`,
  `redis://:<pw>@<fullname>-redis:6379/0`).
- A Secret `<fullname>` that already exists and was not created by this release (for example made with kubectl for
  chart 0.1) is never taken over; the pods simply use it.
- If the stored data was encrypted with another key than `encryption-key` (for example a database restored without
  its Secret), the app logs an error at start and `/readyz` reports `"encryption_key":"mismatch"`: the pods stay
  unready and `helm test` fails. `kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key` shows
  the configured key versions and how many stored values use each one.

### Key rotation with the chart

Replace the encryption key without losing the stored credentials (release `zenitcast`; with
`secrets.existingSecret` patch that Secret instead):

```sh
(umask 077; kubectl -n zenitcast get secret zenitcast -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)' > zenitcast-secret-backup.json)
old="$(kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.encryption-key}')"
new="$(openssl rand -base64 32 | tr -d '\n' | base64 | tr -d '\n')"
# 1. the current key becomes encryption-key-old, a new key becomes encryption-key
kubectl -n zenitcast patch secret zenitcast --type merge \
  -p "{\"data\":{\"encryption-key-old\":\"$old\",\"encryption-key\":\"$new\"}}"
# 2. restart: the app re-encrypts all values with the new key at start
kubectl -n zenitcast rollout restart deploy/zenitcast-app deploy/zenitcast-worker
kubectl -n zenitcast rollout status deploy/zenitcast-app
# 3. finish and verify (exit code 1 if a value could not be re-encrypted)
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin rotate-keys
# 4. remove the old key and restart again
kubectl -n zenitcast patch secret zenitcast --type json -p '[{"op":"remove","path":"/data/encryption-key-old"}]'
kubectl -n zenitcast rollout restart deploy/zenitcast-app deploy/zenitcast-worker
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key
```

`data` values are base64 of the key, which itself is base64 of 32 random bytes, hence the second `base64`. The chart
keeps both keys on `helm upgrade` (values are read back with `lookup`). Back up the Secret again afterwards.

## External PostgreSQL and Redis

For production, disable the bundled services and provide the URLs in your own Secret:

```sh
kubectl -n zenitcast create secret generic zenitcast-prod \
  --from-literal=database-url='postgres://zenitcast:...@postgres.db.svc:5432/zenitcast?sslmode=require' \
  --from-literal=redis-url='redis://:...@redis.cache.svc:6379/0' \
  --from-literal=encryption-key="$(openssl rand -base64 32)" \
  --from-literal=setup-key="$(openssl rand -hex 24)"

./deploy/install.sh --external-db zenitcast-prod
# or: helm upgrade --install ... --set postgresql.enabled=false --set redis.enabled=false \
#       --set secrets.existingSecret=zenitcast-prod
```

Narrow `networkPolicy.postgresEgress` / `redisEgress` to your instances (egress rules with `to` and `ports`);
[`ci/external-deps-values.yaml`](ci/external-deps-values.yaml) shows this layout. The defaults only allow private
ranges and in-cluster Services on the standard ports. A hosted PostgreSQL on a public address and a Redis on a
custom port need their own rules, for example:

```yaml
networkPolicy:
  postgresEgress:
    - to:
        - ipBlock: {cidr: 203.0.113.17/32}     # public address of the hosted PostgreSQL
      ports:
        - {protocol: TCP, port: 5432}
  redisEgress:
    - to:
        - ipBlock: {cidr: 198.51.100.0/28}     # hosted Redis
      ports:
        - {protocol: TCP, port: 16379}         # custom Redis/TLS port
```

Use the provider's published address ranges if the address can change; NetworkPolicies match IPs, not host names.

## Upgrade

```sh
./deploy/install.sh --version X.Y.Z
# or: helm upgrade zenitcast oci://ghcr.io/zenit-hosting-de/charts/zenitcast --version X.Y.Z -n zenitcast \
#       --reset-then-reuse-values --server-side=false --wait --timeout 10m
```

`--reset-then-reuse-values` (Helm 3.14+/4) keeps your settings and takes the new chart's defaults (including the
new release's default `image.digest`); plain `--reuse-values` keeps the old chart's defaults, leaves a stale
`image.digest` pinned, and fails on options added since. On **Helm 4**, also pass `--server-side=false` to avoid
server-side apply (SSA) volume and field conflicts during upgrades (for example when toggling `app.persistence` or
upgrading a release previously installed with client-side apply). Back up the database first (see below): the app
migrates the schema on start and migrations only move forward. The bundled PostgreSQL stays on major version 17; a
new major version needs a dump and restore, not just a new image. After switching between bundled and external
services, restart app and worker (`kubectl -n zenitcast rollout restart deploy`).

### Upgrading from chart 0.1

Chart 0.2 keeps only the settings operators really set; fixed security settings moved into the templates. The
schema rejects removed keys, so `helm upgrade` fails with "additional properties ... not allowed" until your values
are migrated. Resource names, the Secret and its keys and all volumes stay the same.

| Chart 0.1 | Chart 0.2 |
|---|---|
| `ingress.hosts[0].host`, `ingress.tls[]` | `ingress.host`, `ingress.tls.secretName` or `ingress.tls.clusterIssuer` (one host, path `/`) |
| `worker.timezone` | `timezone` |
| `persistence.size`, `persistence.storageClass` | `worker.persistence.size`, `storageClass` (one StorageClass for all volumes) |
| `postgresql.persistence.storageClass`, `redis.persistence.storageClass` | `storageClass` |
| `postgresql.image.repository` + `.tag`, `redis.image.*` | `postgresql.image`, `redis.image` (full reference) |
| `presets.files` | `presets` |
| `podMonitor.enabled`, `podMonitor.labels` | `metrics.podMonitor.enabled`, `metrics.podMonitor.labels` |
| `networkPolicy.postgresTo` + `postgresPort`, `redisTo` + `redisPort` | `networkPolicy.postgresEgress`, `redisEgress` (rules with `to` and `ports`) |
| `networkPolicy.appExtraEgress`, `workerExtraEgress` | `networkPolicy.extraEgress` (app and worker) |
| `secrets.<item>.secretName` / `.key`, `secrets.create`, `secrets.autoGenerate` | removed: all keys live in one Secret with fixed key names, either generated or `secrets.existingSecret` |
| `nameOverride`, `serviceAccount.*`, `podSecurityContext`, `securityContext`, `podAnnotations`, `podLabels`, `affinity`, per-component `nodeSelector` / `tolerations` / `affinity`, `*.extraEnv`, `*.tmpSizeLimit`, `*.terminationGracePeriodSeconds`, `service.*` (chart 0.3 adds `service.type`, `service.nodePort` and `service.annotations`), `redisPrefix`, `logFormat`, `persistence.enabled` / `existingClaim` / `accessModes` / `annotations`, `presets.configMap`, `postgresql.auth.*`, `postgresql.resources`, `redis.resources`, `httpsTo`, `podMonitor.interval` / `scrapeTimeout`, `tests.resources` | removed (fixed in the templates) |

Check before upgrading: the bundled PostgreSQL always uses database and user `zenitcast` (as the 0.1 defaults), the
worker always gets a PVC, and a Secret key with another name than the fixed ones must be renamed. A changed
StorageClass or volume size of the bundled services is not applied to existing StatefulSets (Kubernetes does not
allow it).

## Backup of the bundled PostgreSQL

```sh
# dump (custom format) to the local machine
kubectl -n zenitcast exec zenitcast-postgresql-0 -- \
  sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' > zenitcast.dump
# restore into the running instance: stop the app first and bring back the same replica count afterwards
replicas="$(kubectl -n zenitcast get deploy/zenitcast-app -o jsonpath='{.spec.replicas}')"
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=0
kubectl -n zenitcast exec -i zenitcast-postgresql-0 -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast.dump
kubectl -n zenitcast scale deploy/zenitcast-app --replicas="$replicas"
```

Back up the Secret (encryption key) as well; Valkey only holds queues and caches and needs no backup. Volume
snapshots of the PVC `data-zenitcast-postgresql-0` are an alternative if your storage supports them.

### Restore to a new cluster

Needs both backups: `zenitcast-secret-backup.json` (see [Secrets](#secrets)) and `zenitcast.dump`.

```sh
# 1. namespace and the old Secret (with the encryption key and the database password)
kubectl create namespace zenitcast
kubectl -n zenitcast apply -f zenitcast-secret-backup.json
# 2. install with the same release name and values; lookup finds the Secret and keeps its keys
./deploy/install.sh ...        # or: helm upgrade --install zenitcast ... -n zenitcast --wait
# 3. stop the app and restore the dump
replicas="$(kubectl -n zenitcast get deploy/zenitcast-app -o jsonpath='{.spec.replicas}')"
kubectl -n zenitcast scale deploy/zenitcast-app --replicas=0
kubectl -n zenitcast exec -i zenitcast-postgresql-0 -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < zenitcast.dump
# 4. start the app again with the saved replica count
kubectl -n zenitcast scale deploy/zenitcast-app --replicas="$replicas"
kubectl -n zenitcast rollout status deploy/zenitcast-app
# 5. check: /readyz must report "encryption_key":"ok"
kubectl -n zenitcast exec deploy/zenitcast-app -- curl -fsS http://127.0.0.1:8080/readyz; echo
kubectl -n zenitcast exec deploy/zenitcast-app -- zenitcast admin check-key
```

The chart finds the Secret by its name `<fullname>`, so install with the same release name (and `fullnameOverride`)
as before. If `check-key` reports a mismatch, the Secret does not belong to the dump: apply the matching backup and
restart the app (`kubectl -n zenitcast rollout restart deploy/zenitcast-app`).

## Uninstall

```sh
./deploy/install.sh --uninstall            # or: helm uninstall zenitcast -n zenitcast
```

On purpose, this keeps the Secret `zenitcast` (encryption key, passwords) and the PVCs of the bundled services
(`data-zenitcast-postgresql-0`, `data-zenitcast-redis-0`), so a reinstall finds its data again. The worker PVC
`zenitcast-data` (installed CLIs and their logins) and, if enabled without `existingClaim`, the app PVC
`zenitcast-app-data` are deleted. To remove everything deliberately (all data is lost):

```sh
kubectl -n zenitcast delete secret zenitcast
kubectl -n zenitcast delete pvc data-zenitcast-postgresql-0 data-zenitcast-redis-0
kubectl delete namespace zenitcast   # if the namespace only held ZenitCast
# or all of it at once, after typing the namespace name: ./deploy/install.sh --uninstall --purge
```

Delete the Secret and the PostgreSQL PVC together: a new installation with an old database but a new encryption key
cannot decrypt the stored credentials, and a new password does not match the initialized database.

## Notes

- **Worker isolation.** The worker gets only `ZENITCAST_REDIS_URL`: no database URL and no encryption key, and its
  NetworkPolicy allows no PostgreSQL egress. Do not add database destinations to `networkPolicy.extraEgress`.
- **Do not scale the worker.** It runs with one replica and `strategy: Recreate` (it owns `/data`). The app can be
  scaled with `app.replicaCount` when `app.persistence.enabled=false` or `app.persistence.existingClaim` points to
  a `ReadWriteMany` PVC.
- **App media persistence (`app.persistence`) vs. S3 object storage.** Generated and uploaded AI media assets are
  stored under `<dataDir>/media` by default (backend `local`). Because the app Deployment has no persistent volume
  by default (`app.persistence.enabled=false`), local media files are lost on pod restarts. Choose one option for
  persistent media in Kubernetes:
  - **S3 object storage (recommended for multi-replica HA):** Configure S3 (or hybrid) storage in the web UI so
    media persists across restarts and is shared by all app replicas while keeping `strategy: RollingUpdate`.
  - **Optional app PVC (`app.persistence`):** Set `app.persistence.enabled=true` to mount a PVC at
    `app.persistence.mountPath` (default `/data`, also passed as `ZENITCAST_DATA_DIR`). Chart keys are `enabled`,
    `size` (default `5Gi`, ignored when `existingClaim` is set), `mountPath`, and `existingClaim`. There are no
    per-component `app.persistence.storageClass` or `app.persistence.accessModes` keys (rejected by
    `values.schema.json`): the chart-managed PVC `<fullname>-app-data` always uses the top-level `storageClass`
    (cluster default when empty) and `ReadWriteOnce`. Enabling `app.persistence` switches the app Deployment to
    `strategy: Recreate` so `ReadWriteOnce` detaches cleanly before the new pod starts. Without `existingClaim`,
    rendering fails when `app.replicaCount > 1`; to scale out with a PVC, create a `ReadWriteMany` PVC yourself
    and pass its name via `app.persistence.existingClaim`.
- **Metrics** are served on container port `metrics` (9090), which neither the Service nor the Ingress exposes.
  Narrow `networkPolicy.metricsFrom` to your Prometheus namespace.
- **NetworkPolicies.** `networkPolicy.defaultDeny` applies to *all* pods of the namespace; disable it when the
  namespace is shared. The bundled PostgreSQL accepts connections only from the app pods, Valkey only from app and
  worker; neither has egress. App and worker may reach DNS, outbound HTTPS (LLM vendors, CLI installers, sources)
  and their database/Redis. Sources on plain HTTP need an `extraEgress` rule for port 80. When `chrome.enabled=true`,
  the optional headless Chrome sidecar accepts CDP (port 9222) only from the app pods and allows egress strictly to
  DNS and public HTTPS (port 443; private RFC1918/CGNAT/ULA and link-local ranges are always blocked and
  `networkPolicy.extraEgress` is never inherited). The test pod may only reach DNS and the app.
- **Headless Chrome sidecar (`chrome.*`).** Optional isolated `chromedp/headless-shell` Deployment (`chrome.enabled=true`)
  wired to the app via `ZENITCAST_CHROME_CDP_URL` for live browser reel capture (`internal/media/browser`). Runs under
  Pod Security Standard `restricted` with `terminationGracePeriodSeconds: 15`, `--disable-dev-shm-usage` (uses `/tmp`
  instead of a memory-backed `/dev/shm`), and supports immutable pinning via `chrome.image.digest`.
- **Extra presets.** `presets` (file name to JSON) is rendered into a ConfigMap and mounted read-only at
  `<dataDir>/presets` in app (`/data/presets` by default, or `app.persistence.mountPath` + `/presets`) and
  `/data/presets` in worker, because the app validates adapter configurations against its own presets. The
  mount hides `/data/presets` on the worker volume; pods restart when presets change.
- **Source fetches.** Sources may reach private addresses (intranet feeds, in-cluster Services) unless
  `sourcesBlockPrivate=true`; loopback, link-local and metadata addresses are always refused.
- **Images.** PostgreSQL and Valkey are pinned by tag and digest. The test pod uses the app image (it ships `curl`);
  `tests.image` overrides it.
- **Validation.** `values.schema.json` checks types and rejects unknown keys. Keep your values in your own GitOps
  repository; [`ci/all-features-values.yaml`](ci/all-features-values.yaml) shows every option in use and
  [`ci/nodeport-values.yaml`](ci/nodeport-values.yaml) the NodePort mode (dummy values; CI renders and validates them).

## Values

| Key | Default | Description |
|---|---|---|
| `fullnameOverride` | `""` | Override the resource name prefix (default: the release name, plus "-zenitcast" unless it contains it). |
| `image.repository` | `"ghcr.io/zenit-hosting-de/zenitcast"` | Container image repository. |
| `image.tag` | `""` | Image tag. Empty: the chart appVersion. |
| `image.digest` | `""` | Image digest (sha256:...). Takes precedence over the tag. |
| `image.pullPolicy` | `""` | Pull policy. Empty: Kubernetes default (IfNotPresent for a version tag or digest). |
| `imagePullSecrets` | `[]` | Pull secrets for private registries, e.g. [{name: ghcr}]. |
| `publicUrl` | `""` | Public URL of the installation (OAuth callbacks and links use it). Empty: https://<ingress.host> (http:// without TLS), else http://localhost:8080. Set it for NodePort and LoadBalancer. |
| `trustedProxies` | `""` | Trusted reverse proxy IPs/CIDRs (comma-separated) for the client IP, e.g. the pod CIDR of your ingress controller. Empty with `ingress.enabled=true`: `10.0.0.0/8,172.16.0.0/12,192.168.0.0/16`; empty without Ingress: none. An explicit value always wins. |
| `service.type` | `"ClusterIP"` | Type of the app Service <fullname>-app (port 80): ClusterIP, NodePort or LoadBalancer. |
| `service.nodePort` | `null` | Fixed node port (30000-32767) with type NodePort. Empty: Kubernetes picks one. |
| `service.annotations` | `{}` | Extra annotations for the app Service. |
| `ingress.enabled` | `false` | Create an Ingress for the app. |
| `ingress.className` | `""` | IngressClass (e.g. nginx, traefik). Empty: cluster default. With ingress-nginx, upload and WebSocket limits are raised. |
| `ingress.nginxAnnotations` | `"name"` | ingress-nginx annotations (proxy-body-size 52m, proxy-read/send-timeout 3600): `name` (class name contains "nginx"), `auto` (IngressClass lookup of the controller; needs get/list on IngressClasses), `true` or `false`. |
| `ingress.host` | `""` | Host name, e.g. cast.example.org (required with enabled). |
| `ingress.tls.secretName` | `""` | Existing TLS Secret for the host. |
| `ingress.tls.clusterIssuer` | `""` | cert-manager ClusterIssuer that issues the certificate (Secret <fullname>-tls unless secretName is set). |
| `ingress.annotations` | `{}` | Extra Ingress annotations. |
| `secrets.existingSecret` | `""` | Existing Secret with all keys (encryption-key, database-url, redis-url; optional setup-key, github-token, encryption-key-old). Empty: the chart generates the Secret <fullname> once and keeps it on upgrade and uninstall. |
| `postgresql.enabled` | `true` | Run a bundled single-instance PostgreSQL 17. false: database-url comes from secrets.existingSecret. |
| `postgresql.persistence.size` | `"8Gi"` | Size of the PostgreSQL volume. |
| `postgresql.image` | `"docker.io/library/postgres:17-alpine@sha256:f9cf3e1f0066f0eb0c48707d864f0ac5941e9ff454a072077d97a4d278d07d73"` | PostgreSQL image, pinned by digest. Stay on major version 17. |
| `redis.enabled` | `true` | Run a bundled single-instance Valkey 8 (Redis-compatible). false: redis-url comes from secrets.existingSecret. |
| `redis.persistence.size` | `"1Gi"` | Size of the Valkey volume. |
| `redis.image` | `"docker.io/valkey/valkey:8-alpine@sha256:c3b7a10e8080c9de0c61791a78c791b293fa440e791d7b67bcd2be968f3446a7"` | Valkey image, pinned by digest. |
| `storageClass` | `""` | StorageClass of all volumes. Empty: cluster default. |
| `app.replicaCount` | `1` | App replicas (the app can be scaled; the worker always runs once). |
| `app.resources` | `{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"memory":"2Gi"}}` | App resources. |
| `app.publishMaxLateness` | `""` | How late a scheduled post may still be published (Go duration such as 6h or 90m; "0" turns the check off). Empty: the app default (6h). |
| `app.pdb.enabled` | `false` | Create a PodDisruptionBudget (`policy/v1`) for the app (only when `app.replicaCount > 1`). |
| `app.pdb.minAvailable` | `null` | Minimum available app pods (integer or percentage; mutually exclusive with `maxUnavailable`; effective default `1` in template when neither is set). |
| `app.pdb.maxUnavailable` | `null` | Maximum unavailable app pods (integer or percentage; mutually exclusive with `minAvailable`). |
| `app.podAntiAffinity` | `""` | Pod anti-affinity for app replicas by hostname: `""`, `"soft"`, or `"hard"`. |
| `app.topologySpreadConstraints` | `[]` | Optional `topologySpreadConstraints` for app pods. |
| `app.persistence.enabled` | `false` | Enable a persistent volume for the app pod (switches Deployment strategy to `Recreate`). |
| `app.persistence.size` | `"5Gi"` | Size of the chart-managed `ReadWriteOnce` app PVC `<fullname>-app-data` (uses top-level `storageClass`; ignored when `existingClaim` is set). |
| `app.persistence.mountPath` | `"/data"` | Mount path of the app volume (also passed as `ZENITCAST_DATA_DIR`). |
| `app.persistence.existingClaim` | `""` | Existing PVC name to mount instead of creating one (required as `ReadWriteMany` when `app.replicaCount > 1`). |
| `worker.resources` | `{"requests":{"cpu":"250m","memory":"512Mi"},"limits":{"memory":"2Gi"}}` | Worker resources. |
| `worker.persistence.size` | `"5Gi"` | Size of the worker volume (installed CLIs and their logins). |
| `worker.allowCustomCommands` | `false` | Allow custom CLI commands besides the presets (app and worker). |
| `timezone` | `""` | Time zone of app and worker pods (IANA name, e.g. Europe/Berlin). Empty: UTC. |
| `logLevel` | `"info"` | Log level: debug, info, warn or error. |
| `sourcesBlockPrivate` | `false` | Also refuse source fetches to private ranges (RFC 1918 and similar). Breaks intranet and in-cluster feeds. |
| `presets` | `{}` | Extra LLM CLI presets (file name -> JSON), mounted read-only at /data/presets in app and worker. |
| `nodeSelector` | `{}` | nodeSelector for all pods. |
| `tolerations` | `[]` | Tolerations for all pods. |
| `metrics.podMonitor.enabled` | `false` | Create a Prometheus Operator PodMonitor for app and worker (port 9090). |
| `metrics.podMonitor.labels` | `{}` | Labels of the PodMonitor, e.g. {release: prometheus}. |
| `networkPolicy.enabled` | `true` | Create NetworkPolicies (least privilege for every pod). |
| `networkPolicy.defaultDeny` | `true` | Also deny all traffic of other pods in the namespace. Disable in a shared namespace. |
| `networkPolicy.metricsFrom` | `[{"namespaceSelector":{}}]` | Who may scrape metrics (NetworkPolicyPeer list). |
| `networkPolicy.dnsPodLabels` | `[{"k8s-app":"kube-dns"},{"k8s-app":"coredns"}]` | Pod label selectors (list of label maps) for DNS egress rules. |
| `networkPolicy.postgresEgress` | `[{"to":[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}],"ports":[{"protocol":"TCP","port":5432}]}]` | Egress rules (to + ports) of the app to an external PostgreSQL. Narrow to your instance. |
| `networkPolicy.redisEgress` | `[{"to":[{"namespaceSelector":{}},{"ipBlock":{"cidr":"10.0.0.0/8"}},{"ipBlock":{"cidr":"172.16.0.0/12"}},{"ipBlock":{"cidr":"192.168.0.0/16"}}],"ports":[{"protocol":"TCP","port":6379}]}]` | Egress rules (to + ports) of app and worker to an external Redis. Narrow to your instance. |
| `networkPolicy.extraEgress` | `[]` | Extra egress rules of app and worker (e.g. plain HTTP feeds on port 80). Never add database destinations. |
| `tests.image` | `""` | Image of the helm test pod (needs sh and curl). Empty: the app image. |
| `chrome.enabled` | `false` | Deploy an isolated headless-shell sidecar reachable only by the app pod (`ZENITCAST_CHROME_CDP_URL`). |
| `chrome.image.repository` | `"chromedp/headless-shell"` | Headless Chrome container image repository. |
| `chrome.image.tag` | `"160.0.8195.45"` | Headless Chrome image tag. |
| `chrome.image.digest` | `""` | Image digest (`sha256:...`). Takes precedence over `chrome.image.tag`. |
| `chrome.image.pullPolicy` | `"IfNotPresent"` | Pull policy (`""`, `"Always"`, `"IfNotPresent"`, or `"Never"`). |
| `chrome.resources` | `{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"cpu":"1000m","memory":"1536Mi"}}` | Headless Chrome resources. |
