{{/*
Expand the name of the chart.
*/}}
{{- define "vibed.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "vibed.fullname" -}}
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

{{/*
Common labels
*/}}
{{- define "vibed.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "vibed.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "vibed.selectorLabels" -}}
app.kubernetes.io/name: {{ include "vibed.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Service account name
*/}}
{{- define "vibed.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "vibed.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Warm-pool image reference. An untagged repo gets the chart's appVersion
appended, so runner images track the release automatically instead of being
pinned by hand (they drifted to 0.4.4 across two releases, shipping sandbox
agents that predated the v0.5.1 fetch/extract hardening). A ref that already
carries a tag or digest is used verbatim, so deliberate pins still work.
The tag check looks only at the final path segment — a registry host may
legitimately contain a port, e.g. registry.local:5000/vibed-runner-node.
*/}}
{{- define "vibed.warmPoolImage" -}}
{{- $img := .image -}}
{{- $lastSegment := regexReplaceAll ".*/" $img "" -}}
{{- if or (contains ":" $lastSegment) (contains "@" $lastSegment) -}}
{{- $img -}}
{{- else -}}
{{- printf "%s:%s" $img .root.Chart.AppVersion -}}
{{- end -}}
{{- end -}}

{{/*
Auth mode of the workerd loaders: workerd.agentAuth, else agentAuth.mode.
*/}}
{{- define "vibed.workerdAuthMode" -}}
{{- .Values.workerd.agentAuth | default .Values.agentAuth.mode | default "jwt" -}}
{{- end }}

{{/*
Reference the controller resolves to the agent signing key: the configured
secret reference (agentAuth.*.ref, e.g. "openbao:..."), else a file: ref to the
mounted Secret. Args: dict "cfg" (signingKey/nextSigningKey values) "mount".
*/}}
{{- define "vibed.agentSigningKeyRef" -}}
{{- if .cfg.ref -}}
{{ .cfg.ref }}
{{- else -}}
file:{{ .mount }}/{{ .cfg.key | default "signing-key.pem" }}
{{- end -}}
{{- end }}

{{/*
Egress proxy engine: "squid" (default) or "envoy". Fails the render on
anything else so a typo can't silently fall back to one engine.
*/}}
{{- define "vibed.egressEngine" -}}
{{- $e := .Values.egressControl.engine | default "squid" -}}
{{- if not (has $e (list "squid" "envoy")) -}}
{{- fail (printf "egressControl.engine must be \"squid\" or \"envoy\", got %q" $e) -}}
{{- end -}}
{{- $e -}}
{{- end }}

{{/*
Ports a plain-HTTP forward request may use through the egress proxy (Squid's
Safe_ports). The served source store listens on service.port, so it is added
only when tarball.backend=served.
*/}}
{{- define "vibed.egressSafePorts" -}}
{{- if eq (.Values.config.storage.tarball.backend | default "served") "served" -}}
80,443,{{ .Values.service.port | default 8080 }}
{{- else -}}
80,443
{{- end -}}
{{- end }}

{{/*
"true" when egress credentials (TLS inspection) are on. They need the Envoy
engine; fail the render instead of silently not inspecting under Squid.
*/}}
{{- define "vibed.egressCredentials" -}}
{{- if and .Values.egressControl.enabled (.Values.egressControl.credentials | default dict).enabled -}}
{{- if ne (include "vibed.egressEngine" .) "envoy" -}}
{{- fail "egressControl.credentials.enabled requires egressControl.engine=envoy" -}}
{{- end -}}
true
{{- end -}}
{{- end }}

{{/* Name of the egress CA Secret and of the trust bundle ConfigMap. */}}
{{- define "vibed.egressCAName" -}}
{{ include "vibed.fullname" . }}-egress-ca
{{- end }}
