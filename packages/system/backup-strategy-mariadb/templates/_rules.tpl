{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["mariadbs"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["k8s.mariadb.com"]
  resources: ["mariadbs"]
  verbs: ["get", "list", "watch"]
# One operator Backup per BackupJob. It is deleted once the dump it wrote
# is, with its Cozystack Backup, or when its BackupJob gives up on it.
- apiGroups: ["k8s.mariadb.com"]
  resources: ["backups"]
  verbs: ["get", "list", "watch", "create", "delete"]
# One operator Restore per RestoreJob. A Restore is never deleted.
- apiGroups: ["k8s.mariadb.com"]
  resources: ["restores"]
  verbs: ["get", "list", "watch", "create"]
# The operator's Job and its Pods are read for the failure message.
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
