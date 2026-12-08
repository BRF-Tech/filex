{{/* Chart name */}}
{{- define "filex.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Fully-qualified release name */}}
{{- define "filex.fullname" -}}
{{- printf "%s-%s" .Release.Name (include "filex.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels */}}
{{- define "filex.labels" -}}
app.kubernetes.io/name: {{ include "filex.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" }}
{{- end -}}

{{/* Selector labels */}}
{{- define "filex.selectorLabels" -}}
app.kubernetes.io/name: {{ include "filex.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* Image ref */}}
{{- define "filex.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}

{{/*
The GPU for apps that convert video (values.yaml gpu, docs/INSTALLATION.md ->
GPU installation (for videos)). Each helper is the value it replaces when gpu
is off, so a release without it renders as before.

The pod's securityContext: podSecurityContext, plus gpu.supplementalGroups.
*/}}
{{- define "filex.podSecurityContext" -}}
{{- $sc := deepCopy (.Values.podSecurityContext | default dict) -}}
{{- if and .Values.gpu.enabled .Values.gpu.supplementalGroups -}}
{{- $groups := concat ($sc.supplementalGroups | default list) .Values.gpu.supplementalGroups | uniq -}}
{{- $_ := set $sc "supplementalGroups" $groups -}}
{{- end -}}
{{- toYaml $sc -}}
{{- end -}}

{{/*
The filex container's securityContext: securityContext, privileged when the
render node comes from gpu.devicePath (a hostPath). Kubernetes lets a
container open a device only through a device plugin or when privileged.
⚠ An operator's own securityContext.privileged (false included) is kept: the
chart never overrides a value somebody set; NOTES says what follows from it.
*/}}
{{- define "filex.securityContext" -}}
{{- $sc := deepCopy (.Values.securityContext | default dict) -}}
{{- if and .Values.gpu.enabled .Values.gpu.devicePath (not (hasKey $sc "privileged")) -}}
{{- $_ := set $sc "privileged" true -}}
{{- end -}}
{{- toYaml $sc -}}
{{- end -}}

{{/*
gpu.devicePath is mounted from the node into a privileged container, and
gpu.renderDevice names the node a conversion opens: anything outside /dev/dri
(a disk, /dev/mem, /, a path with "..") is refused before it reaches a node.
*/}}
{{- define "filex.gpuCheck" -}}
{{- if .Values.gpu.enabled -}}
{{- with .Values.gpu.devicePath -}}
{{- if or (contains ".." .) (and (ne . "/dev/dri") (not (hasPrefix "/dev/dri/" .))) -}}
{{- fail (printf "gpu.devicePath must be /dev/dri or a path under it, without \"..\" (got %q): it is mounted from the node into a privileged container" .) -}}
{{- end -}}
{{- end -}}
{{- with .Values.gpu.renderDevice -}}
{{- if and (ne . "off") (or (contains ".." .) (not (hasPrefix "/dev/dri/" .))) -}}
{{- fail (printf "gpu.renderDevice must be a render node under /dev/dri/ or \"off\" (got %q)" .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
"true" when gpu.devicePath makes the filex container privileged and filex
itself runs as root in it: no runAsUser (container or pod) and no PUID in
extraEnv (the entrypoint drops to PUID before filex starts).
*/}}
{{- define "filex.gpuPrivilegedRoot" -}}
{{- $sc := .Values.securityContext | default dict -}}
{{- $psc := .Values.podSecurityContext | default dict -}}
{{- $env := .Values.extraEnv | default dict -}}
{{- $privileged := and .Values.gpu.enabled .Values.gpu.devicePath (or (not (hasKey $sc "privileged")) $sc.privileged) -}}
{{- $uid := int (coalesce $sc.runAsUser $psc.runAsUser 0) -}}
{{- $puid := int (toString (index $env "PUID" | default "0")) -}}
{{- if and $privileged (eq $uid 0) (eq $puid 0) -}}true{{- end -}}
{{- end -}}

{{/*
The filex container's resources: resources, plus the device plugin's GPU in
the limits (gpu.resources; empty and no devicePath: gpu.intel.com/i915: 1).
*/}}
{{- define "filex.resources" -}}
{{- $r := deepCopy (.Values.resources | default dict) -}}
{{- if .Values.gpu.enabled -}}
{{- $gpu := .Values.gpu.resources | default dict -}}
{{- if and (not $gpu) (not .Values.gpu.devicePath) -}}
{{- $gpu = dict "gpu.intel.com/i915" 1 -}}
{{- end -}}
{{- if $gpu -}}
{{- $limits := deepCopy ($r.limits | default dict) -}}
{{- range $k, $v := $gpu -}}
{{- $_ := set $limits $k $v -}}
{{- end -}}
{{- $_ := set $r "limits" $limits -}}
{{- end -}}
{{- end -}}
{{- toYaml $r -}}
{{- end -}}

{{/*
The Ingress paths of one host: the base (or /), and under a base the two OAuth
discovery documents an MCP client asks for, which RFC 8414 and RFC 9728 put
BEFORE the base (/.well-known/oauth-protected-resource/<base>/api/ai/mcp,
/.well-known/oauth-authorization-server/<base>; docs/MCP.md -> Connecting
with OAuth). At the root of the host the base path covers them already.
*/}}
{{- define "filex.ingressPaths" -}}
{{- $paths := list (.Values.basePath | default "/") -}}
{{- if .Values.basePath -}}
{{- $paths = append $paths (printf "/.well-known/oauth-authorization-server%s" .Values.basePath) -}}
{{- $paths = append $paths (printf "/.well-known/oauth-protected-resource%s" .Values.basePath) -}}
{{- end -}}
{{- range $paths }}
- path: {{ . }}
  pathType: Prefix
  backend:
    service:
      name: {{ include "filex.fullname" $ }}
      port:
        name: http
{{- end }}
{{- end -}}

{{/*
A switch the chart passes on only when it is given (auth.*.autoCreate,
auth.ldap.protocolLogin, antivirus.enabled, storage.s3.pathStyle...): "true"
or "false" for a value given, and nothing for null, a missing key or "", so
the variable is left out and filex keeps its own default. A YAML bool and a
string ("false", "0", "off") both work. Every value of the chart that is a
bool goes through it. templates/secret.yaml writes the variable only when
this is not empty:

  {{- with include "filex.triState" .autoCreate }}
  FILEX_LDAP_AUTO_CREATE: {{ . | quote }}
  {{- end }}

Neither shorter form will do. `{{ if .autoCreate }}` drops `false`, the very
value somebody writes the key for. An unconditional `{{ .autoCreate | quote }}`
writes `KEY:` (null) for a value not given, and a Secret's stringData takes
no null (GitHub #160, task #427).
*/}}
{{- define "filex.triState" -}}
{{- if and (not (kindIs "invalid" .)) (ne (toString .) "") }}{{ toString . }}{{ end -}}
{{- end -}}

{{/*
The Secret's own lines (env: one "  NAME: value" a line) without the ones
whose NAME extraEnv also sets, so each variable is written once and
extraEnv wins: templates/secret.yaml writes extraEnv after these. It was a
single guard on gpu.renderDevice; it is every variable now, as a value the
chart has a key for (auth.ldap.groupAttr) was also the workaround people
set in extraEnv before the key existed (GitHub #160, task #427).
*/}}
{{- define "filex.envOnce" -}}
{{- $extra := .extraEnv | default dict -}}
{{- range $line := splitList "\n" .env -}}
{{- if and (trim $line) (not (hasKey $extra (trim (first (splitList ":" $line))))) }}
{{ $line }}
{{- end -}}
{{- end -}}
{{- end -}}
