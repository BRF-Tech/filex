{{- /*
The bundled S3 gateway's environment, as two manifests: rendered once into
versitygw.yaml and hashed as rendered into the gateway pod's
checksum/versitygw-env, so the pod restarts exactly when what it reads changes.
*/ -}}
{{- define "filex.versitygw.config" -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "filex.fullname" . }}-versitygw-config
  labels:
    {{- include "filex.labels" . | nindent 4 }}
data:
  ROOT_ACCESS_KEY: {{ .Values.versitygw.accessKey | quote }}
  S3_BUCKET: {{ .Values.versitygw.bucket | quote }}
{{- end }}

{{- define "filex.versitygw.secret" -}}
apiVersion: v1
kind: Secret
metadata:
  name: {{ include "filex.fullname" . }}-versitygw-secret
  labels:
    {{- include "filex.labels" . | nindent 4 }}
type: Opaque
stringData:
  ROOT_SECRET_KEY: {{ .Values.versitygw.secretKey | quote }}
{{- end }}
