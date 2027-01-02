{{/* Chart name. */}}
{{- define "zenitcast.name" -}}
{{- .Chart.Name | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Fully qualified name prefix. */}}
{{- define "zenitcast.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := .Chart.Name }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "zenitcast.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Common labels. */}}
{{- define "zenitcast.labels" -}}
helm.sh/chart: {{ include "zenitcast.chart" . }}
{{ include "zenitcast.selectorLabels" . }}
app.kubernetes.io/part-of: zenitcast
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "zenitcast.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zenitcast.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "zenitcast.serviceAccountName" -}}
{{- include "zenitcast.fullname" . }}
{{- end }}

{{- define "zenitcast.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
{{- end }}

{{- define "zenitcast.chromeImage" -}}
{{- if .Values.chrome.image.digest }}
{{- printf "%s@%s" .Values.chrome.image.repository .Values.chrome.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.chrome.image.repository .Values.chrome.image.tag }}
{{- end }}
{{- end }}

{{- define "zenitcast.appFullname" -}}
{{- printf "%s-app" (include "zenitcast.fullname" . | trunc 59 | trimSuffix "-") }}
{{- end }}

{{- define "zenitcast.workerFullname" -}}
{{- printf "%s-worker" (include "zenitcast.fullname" . | trunc 56 | trimSuffix "-") }}
{{- end }}

{{- define "zenitcast.chromeFullname" -}}
{{- printf "%s-chrome" (include "zenitcast.fullname" . | trunc 56 | trimSuffix "-") }}
{{- end }}

{{- define "zenitcast.dataClaimName" -}}
{{- printf "%s-data" (include "zenitcast.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zenitcast.appDataClaimName" -}}
{{- printf "%s-app-data" (include "zenitcast.fullname" . | trunc 54 | trimSuffix "-") }}
{{- end }}

{{/* Secret env var. Args: dict "root" $ "env" NAME "key" KEY "optional" bool */}}
{{- define "zenitcast.secretEnv" -}}
- name: {{ .env }}
  valueFrom:
    secretKeyRef:
      name: {{ include "zenitcast.secretName" .root | quote }}
      key: {{ .key | quote }}
      {{- if .optional }}
      optional: true
      {{- end }}
{{- end }}

{{/* Derive GOMEMLIMIT (~70% of limits.memory) for Go pods that spawn ffmpeg side-processes. Args: resources map. */}}
{{- define "zenitcast.goMemLimit" -}}
{{- $lim := toString (dig "limits" "memory" "" .) | trim -}}
{{- if regexMatch "^[0-9]+Gi$" $lim -}}
{{- $mib := mul (atoi (trimSuffix "Gi" $lim)) 1024 -}}
{{- $soft := int (div (mul $mib 7) 10) -}}
{{- if gt $soft 64 -}}
{{- printf "%dMiB" $soft -}}
{{- end -}}
{{- else if regexMatch "^[0-9]+Mi$" $lim -}}
{{- $mib := atoi (trimSuffix "Mi" $lim) -}}
{{- $soft := int (div (mul $mib 7) 10) -}}
{{- if gt $soft 64 -}}
{{- printf "%dMiB" $soft -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/* Env shared by app and worker. */}}
{{- define "zenitcast.commonEnv" -}}
- name: ZENITCAST_REDIS_PREFIX
  value: "zc:"
- name: ZENITCAST_LISTEN_ADDR
  value: ":8080"
- name: ZENITCAST_METRICS_ADDR
  value: ":9090"
- name: ZENITCAST_LOG_LEVEL
  value: {{ .Values.logLevel | quote }}
- name: ZENITCAST_LOG_FORMAT
  value: json
{{- end }}

{{/* Ports and probes shared by app and worker. */}}
{{- define "zenitcast.portsAndProbes" -}}
ports:
  - name: http
    containerPort: 8080
    protocol: TCP
  - name: metrics
    containerPort: 9090
    protocol: TCP
startupProbe:
  httpGet:
    path: /healthz
    port: http
  periodSeconds: 2
  # 600s: the app migrates (and may wait up to 300s for the migration lock)
  # before its HTTP listener starts.
  failureThreshold: 300
livenessProbe:
  httpGet:
    path: /healthz
    port: http
  periodSeconds: 20
  timeoutSeconds: 3
  failureThreshold: 3
readinessProbe:
  httpGet:
    path: /readyz
    port: http
  periodSeconds: 10
  timeoutSeconds: 3
  failureThreshold: 3
{{- end }}

{{/* Scheduling of all pods. */}}
{{- define "zenitcast.scheduling" -}}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{/* DNS egress rule. */}}
{{- define "zenitcast.dnsEgress" -}}
{{- with .Values.networkPolicy.dnsPodLabels }}
- to:
    {{- range . }}
    - namespaceSelector: {}
      podSelector:
        matchLabels:
          {{- toYaml . | nindent 10 }}
    {{- end }}
  ports:
    - protocol: UDP
      port: 53
    - protocol: TCP
      port: 53
{{- end }}
{{- end }}

{{/* Name of the Secret with all keys. */}}
{{- define "zenitcast.secretName" -}}
{{- default (include "zenitcast.fullname" .) .Values.secrets.existingSecret }}
{{- end }}

{{/*
"true" when the chart generates the Secret <fullname>: no existingSecret, and no
Secret <fullname> that this release did not create (e.g. made with kubectl for
chart 0.1; it is never taken over, the pods simply use it).
*/}}
{{- define "zenitcast.generateSecret" -}}
{{- if not .Values.secrets.existingSecret -}}
{{- $cur := lookup "v1" "Secret" .Release.Namespace (include "zenitcast.fullname" .) -}}
{{- $ann := dig "metadata" "annotations" (dict) $cur -}}
{{- if or (not $cur) (eq (get $ann "meta.helm.sh/release-name") .Release.Name) -}}
true
{{- end -}}
{{- end -}}
{{- end }}

{{- define "zenitcast.postgresql.fullname" -}}
{{- printf "%s-postgresql" (include "zenitcast.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zenitcast.redis.fullname" -}}
{{- printf "%s-redis" (include "zenitcast.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Selector labels of a component. Args: dict "root" $ "component" NAME */}}
{{- define "zenitcast.componentSelectorLabels" -}}
{{ include "zenitcast.selectorLabels" .root }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/* Restricted pod security context. Args: uid gid */}}
{{- define "zenitcast.restrictedPod" -}}
runAsNonRoot: true
runAsUser: {{ .uid }}
runAsGroup: {{ .gid }}
fsGroup: {{ .gid }}
fsGroupChangePolicy: OnRootMismatch
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{/* Restricted container security context. Args: uid gid */}}
{{- define "zenitcast.restrictedContainer" -}}
runAsNonRoot: true
runAsUser: {{ .uid }}
runAsGroup: {{ .gid }}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop:
    - ALL
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{/* Name of the presets ConfigMap, empty without extra presets. */}}
{{- define "zenitcast.presetsConfigMap" -}}
{{- if .Values.presets -}}
{{- printf "%s-presets" (include "zenitcast.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{/* TLS Secret of the Ingress, empty without TLS. */}}
{{- define "zenitcast.tlsSecret" -}}
{{- $t := .Values.ingress.tls -}}
{{- if $t.secretName -}}
{{- $t.secretName -}}
{{- else if $t.clusterIssuer -}}
{{- printf "%s-tls" (include "zenitcast.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{/* Redis egress of app and worker: the bundled Valkey pods or networkPolicy.redisEgress. */}}
{{- define "zenitcast.redisEgress" -}}
{{- if .Values.redis.enabled }}
- to:
    - podSelector:
        matchLabels:
          {{- include "zenitcast.componentSelectorLabels" (dict "root" . "component" "redis") | nindent 10 }}
  ports:
    - protocol: TCP
      port: 6379
{{- else }}
{{- with .Values.networkPolicy.redisEgress }}
{{- toYaml . }}
{{- end }}
{{- end }}
{{- end }}

{{/* HTTPS egress and networkPolicy.extraEgress of app and worker. */}}
{{- define "zenitcast.httpsEgress" -}}
- to:
    - ipBlock:
        cidr: 0.0.0.0/0
        except:
          - 169.254.0.0/16
          - 100.100.100.200/32
          - 168.63.129.16/32
          {{- if .Values.sourcesBlockPrivate }}
          - 10.0.0.0/8
          - 172.16.0.0/12
          - 192.168.0.0/16
          - 100.64.0.0/10
          {{- end }}
    - ipBlock:
        cidr: ::/0
        except:
          - fe80::/10
          - fd00:ec2::254/128
          {{- if .Values.sourcesBlockPrivate }}
          - fc00::/7
          {{- end }}
  ports:
    - protocol: TCP
      port: 443
{{- with .Values.networkPolicy.extraEgress }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{/* Public HTTPS egress only for headless Chrome: always blocks private/RFC1918 and link-local ranges, never inherits extraEgress. */}}
{{- define "zenitcast.chromeHttpsEgress" -}}
- to:
    - ipBlock:
        cidr: 0.0.0.0/0
        except:
          - 169.254.0.0/16
          - 100.100.100.200/32
          - 168.63.129.16/32
          - 10.0.0.0/8
          - 172.16.0.0/12
          - 192.168.0.0/16
          - 100.64.0.0/10
    - ipBlock:
        cidr: ::/0
        except:
          - fe80::/10
          - fd00:ec2::254/128
          - fc00::/7
  ports:
    - protocol: TCP
      port: 443
{{- end }}

{{/*
Public URL: publicUrl, else from ingress.host, else the port-forward URL. With
service.type NodePort or LoadBalancer the address is only known after the
install; NOTES.txt asks to set publicUrl then.
*/}}
{{- define "zenitcast.publicUrl" -}}
{{- if .Values.publicUrl -}}
{{- .Values.publicUrl -}}
{{- else if .Values.ingress.enabled -}}
{{- printf "%s://%s" (ternary "https" "http" (ne (include "zenitcast.tlsSecret" .) "")) (required "ingress.host is required with ingress.enabled=true (e.g. --set ingress.host=cast.example.org)" .Values.ingress.host) -}}
{{- else -}}
http://localhost:8080
{{- end -}}
{{- end }}

{{/*
"true" when the Ingress needs the ingress-nginx annotations (body size,
timeouts), else "". ingress.nginxAnnotations: true/false force it; name
(default) needs no cluster access: any ingress.className containing "nginx"
counts. auto (opt-in, needs get/list on the cluster-scoped IngressClasses)
asks the cluster for the IngressClass (ingress.className or the default
class) and checks for the ingress-nginx controller; without cluster access
(helm template, dry runs) the lookup is empty and the class name decides.
*/}}
{{- define "zenitcast.ingressNginx" -}}
{{- $mode := "name" -}}
{{- if not (kindIs "invalid" .Values.ingress.nginxAnnotations) -}}
{{- $mode = toString .Values.ingress.nginxAnnotations -}}
{{- end -}}
{{- if eq $mode "true" -}}
true
{{- else if eq $mode "name" -}}
{{- if contains "nginx" (default "" .Values.ingress.className) -}}
true
{{- end -}}
{{- else if eq $mode "auto" -}}
{{- $name := default "" .Values.ingress.className -}}
{{- $controller := "" -}}
{{- if $name -}}
{{- with lookup "networking.k8s.io/v1" "IngressClass" "" $name -}}
{{- $controller = dig "spec" "controller" "" . -}}
{{- end -}}
{{- else -}}
{{- range (dig "items" (list) (lookup "networking.k8s.io/v1" "IngressClass" "" "")) -}}
{{- if eq (dig "metadata" "annotations" "ingressclass.kubernetes.io/is-default-class" "" .) "true" -}}
{{- $controller = dig "spec" "controller" "" . -}}
{{- $name = dig "metadata" "name" "" . -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if or (eq $controller "k8s.io/ingress-nginx") (and (not $controller) (contains "nginx" $name)) -}}
true
{{- end -}}
{{- end -}}
{{- end }}

{{/*
ZENITCAST_TRUSTED_PROXIES: trustedProxies when set; with an Ingress and no
explicit value the private ranges (RFC 1918) where ingress controller pods
usually run, so the client IP comes from X-Forwarded-For. Comma-separated
CIDRs, the format ZENITCAST_TRUSTED_PROXIES accepts.
*/}}
{{- define "zenitcast.trustedProxies" -}}
{{- if .Values.trustedProxies -}}
{{- .Values.trustedProxies -}}
{{- else if .Values.ingress.enabled -}}
10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
{{- end -}}
{{- end }}
