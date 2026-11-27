{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["foundationdbs"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["apps.foundationdb.org"]
  resources: ["foundationdbclusters"]
  verbs: ["get", "list", "watch"]
# patch stops the backup of an earlier BackupJob before a new one starts:
# the operator permits one running backup directory per cluster.
- apiGroups: ["apps.foundationdb.org"]
  resources: ["foundationdbbackups"]
  verbs: ["get", "list", "watch", "create", "patch"]
- apiGroups: ["apps.foundationdb.org"]
  resources: ["foundationdbrestores"]
  verbs: ["get", "list", "watch", "create"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
