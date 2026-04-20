{{/*
Common labels and names shared by every template in this chart.
*/}}

{{- define "k8s-mas.name" -}}
k8s-mas
{{- end -}}

{{- define "k8s-mas.fullname" -}}
{{ include "k8s-mas.name" . }}
{{- end -}}

{{- define "k8s-mas.labels" -}}
app.kubernetes.io/name: {{ include "k8s-mas.name" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}

{{- define "k8s-mas.selectorLabels" -}}
app.kubernetes.io/name: {{ include "k8s-mas.name" . }}
{{- end -}}

{{/*
Render the shared env block. Every agent reads the same settings, so we
keep them in a single ConfigMap and splice them in via envFrom.
*/}}
{{- define "k8s-mas.envFrom" -}}
- configMapRef:
    name: {{ include "k8s-mas.fullname" . }}-config
{{- end -}}

{{- define "k8s-mas.image" -}}
{{ .registry }}/{{ .binary }}:{{ .tag }}
{{- end -}}
