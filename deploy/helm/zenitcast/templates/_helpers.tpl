{{/* Chart name. */}}
{{- define "zenitcast.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Fully qualified name prefix. */}}
{{- define "zenitcast.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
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
{{- if .Values.serviceAccount.create }}
{{- default (include "zenitcast.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "zenitcast.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
{{- end }}

{{/* Name of the presets ConfigMap, empty when no extra presets are configured. */}}
{{- define "zenitcast.presetsConfigMap" -}}
{{- if .Values.presets.configMap -}}
{{- .Values.presets.configMap -}}
{{- else if .Values.presets.files -}}
{{- include "zenitcast.fullname" . }}-presets
{{- end -}}
{{- end }}

{{- define "zenitcast.dataClaimName" -}}
{{- default (printf "%s-data" (include "zenitcast.fullname" .)) .Values.persistence.existingClaim }}
{{- end }}

{{/*
Secret env var. Args: dict "root" $ "env" NAME "ref" .Values.secrets.<item> "optional" bool
*/}}
{{- define "zenitcast.secretEnv" -}}
- name: {{ .env }}
  valueFrom:
    secretKeyRef:
      name: {{ default (default (include "zenitcast.fullname" .root) .root.Values.secrets.existingSecret) .ref.secretName | quote }}
      key: {{ required (printf "secrets key for %s is required" .env) .ref.key | quote }}
      {{- if .optional }}
      optional: true
      {{- end }}
{{- end }}

{{/* Env shared by app and worker. */}}
{{- define "zenitcast.commonEnv" -}}
- name: ZENITCAST_REDIS_PREFIX
  value: {{ .Values.redisPrefix | quote }}
- name: ZENITCAST_LISTEN_ADDR
  value: ":8080"
- name: ZENITCAST_METRICS_ADDR
  value: ":9090"
- name: ZENITCAST_LOG_LEVEL
  value: {{ .Values.logLevel | quote }}
- name: ZENITCAST_LOG_FORMAT
  value: {{ .Values.logFormat | quote }}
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

{{/* Scheduling. Args: dict "root" $ "c" .Values.<component> */}}
{{- define "zenitcast.scheduling" -}}
{{- with (default .root.Values.nodeSelector .c.nodeSelector) }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with (default .root.Values.tolerations .c.tolerations) }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with (default .root.Values.affinity .c.affinity) }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{/* DNS egress rule. */}}
{{- define "zenitcast.dnsEgress" -}}
- to:
    - namespaceSelector: {}
      podSelector:
        matchLabels:
          {{- toYaml .Values.networkPolicy.dnsPodLabels | nindent 10 }}
  ports:
    - protocol: UDP
      port: 53
    - protocol: TCP
      port: 53
{{- end }}

{{/* Name of the Secret that holds all keys without their own secretName. */}}
{{- define "zenitcast.secretName" -}}
{{- default (include "zenitcast.fullname" .) .Values.secrets.existingSecret }}
{{- end }}

{{/*
How the chart handles the Secret: "create" (secrets.create, values from
values.yaml, empty ones generated), "generate" (secrets.autoGenerate without
existingSecret) or "" (the Secret is managed outside of the chart). A Secret
<fullname> that already exists and was not created by this release (e.g. made
with kubectl for chart 0.1) is never taken over.
*/}}
{{- define "zenitcast.secretMode" -}}
{{- if .Values.secrets.create -}}
create
{{- else if and .Values.secrets.autoGenerate (not .Values.secrets.existingSecret) -}}
{{- $cur := lookup "v1" "Secret" .Release.Namespace (include "zenitcast.fullname" .) -}}
{{- $ann := dig "metadata" "annotations" (dict) $cur -}}
{{- if or (not $cur) (eq (get $ann "meta.helm.sh/release-name") .Release.Name) -}}
generate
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

{{/* Restricted container security context for the bundled services. Args: uid gid */}}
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

{{/* Redis egress rule of app and worker: the bundled Valkey pods or networkPolicy.redisTo. */}}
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
- to:
    {{- toYaml .Values.networkPolicy.redisTo | nindent 4 }}
  ports:
    - protocol: TCP
      port: {{ .Values.networkPolicy.redisPort }}
{{- end }}
{{- end }}

{{/* Public URL: publicUrl, else derived from the first ingress host, else the port-forward URL. */}}
{{- define "zenitcast.publicUrl" -}}
{{- if .Values.publicUrl -}}
{{- .Values.publicUrl -}}
{{- else if and .Values.ingress.enabled .Values.ingress.hosts -}}
{{- $host := (first .Values.ingress.hosts).host -}}
{{- $tls := false -}}
{{- range .Values.ingress.tls }}{{ if has $host (default list .hosts) }}{{ $tls = true }}{{ end }}{{ end -}}
{{- printf "%s://%s" (ternary "https" "http" $tls) (required "ingress.hosts[0].host is required" $host) -}}
{{- else -}}
http://localhost:8080
{{- end -}}
{{- end }}
