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
