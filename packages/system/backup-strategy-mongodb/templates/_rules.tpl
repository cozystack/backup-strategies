{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["mongodbs"]
  verbs: ["get", "list", "watch"]
# patch: a backup to the platform bucket adds spec.backup.storages to the
# live cluster with a server-side apply. The cluster is never deleted.
- apiGroups: ["psmdb.percona.com"]
  resources: ["perconaservermongodbs"]
  verbs: ["get", "list", "watch", "patch"]
# delete frees an archive in the platform bucket through the operator's
# finalizer; patch strips that finalizer to release a wedged cleanup.
- apiGroups: ["psmdb.percona.com"]
  resources: ["perconaservermongodbbackups"]
  verbs: ["get", "list", "watch", "create", "delete", "patch"]
- apiGroups: ["psmdb.percona.com"]
  resources: ["perconaservermongodbrestores"]
  verbs: ["get", "list", "watch", "create"]
# A restore checks the target's own credentials with a Job before it
# reports success.
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
