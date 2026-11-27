{{- define "backup-strategy.rules" -}}
# The Job strategy is bound to any application kind, and the driver reads the
# application to render the strategy template against it.
- apiGroups: ["apps.cozystack.io"]
  resources: ["*"]
  verbs: ["get"]
# One batch Job per BackupJob and RestoreJob, removed with its owner.
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create"]
# The base controller deletes the transitional BackupClass fragment an
# upgrade from the single controller leaves behind.
- apiGroups: ["backups.cozystack.io"]
  resources: ["backupclasses"]
  verbs: ["delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- if and .Values.backupStorage.reconcileDefaultObjects .Values.backupStorage.provisionBucket }}
# The credentials Secret named by BACKUP_STORAGE_SECRET_NAME is rendered by
# the bucket's <bucket>-system release behind an install-time lookup of the
# COSI Secret, so a first install can skip it for good. While it is missing no
# driver has credentials to project and no default Strategy can render, so the
# controller forces that release. Omitted for an external S3, where the Secret
# is managed by the administrator and no release renders it.
- name: BACKUP_CREDENTIALS_HELMRELEASE_NAME
  value: {{ printf "bucket-%s-system" .Values.backupStorage.bucketName | quote }}
- name: BACKUP_CREDENTIALS_HELMRELEASE_NAMESPACE
  value: {{ .Values.backupStorage.namespace | quote }}
{{- $cosiSecretName := printf "bucket-%s-system" .Values.backupStorage.bucketName }}
{{- if eq .Values.backupStorage.systemSecretName (printf "%s-credentials" $cosiSecretName) }}
# The COSI Secret that release renders the credentials Secret from. The
# controller compares the two endpoints and forces the release when the
# credentials Secret lags behind. Only the system user's Secret of this bucket
# is rendered by that release, so any other systemSecretName is left alone.
- name: BACKUP_CREDENTIALS_COSI_SECRET_NAME
  value: {{ $cosiSecretName | quote }}
{{- end }}
{{- end }}
{{- end -}}
