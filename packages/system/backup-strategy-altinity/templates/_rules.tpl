{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["clickhouses"]
  verbs: ["get"]
# clickhouse-backup is driven by one batch Job per BackupJob, RestoreJob and
# Backup deletion.
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
