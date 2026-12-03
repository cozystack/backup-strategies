{{- define "backup-strategy.rules" -}}
# A restore patches the Postgres application (.spec.bootstrap, .spec.backup)
# so that its chart renders the Cluster with bootstrap.recovery.
- apiGroups: ["apps.cozystack.io"]
  resources: ["postgreses"]
  verbs: ["get", "list", "watch", "patch"]
# The driver attaches the barman-cloud plugin to the live Cluster with a
# server-side apply, and a restore deletes the Cluster to bootstrap it anew.
- apiGroups: ["postgresql.cnpg.io"]
  resources: ["clusters"]
  verbs: ["get", "list", "watch", "patch", "delete"]
# One Backup per BackupJob, deleted with the Cozystack Backup.
- apiGroups: ["postgresql.cnpg.io"]
  resources: ["backups"]
  verbs: ["get", "list", "watch", "create", "delete"]
# One ObjectStore per Cluster, applied server-side and owned by the Cluster,
# so the driver never deletes it.
- apiGroups: ["barmancloud.cnpg.io"]
  resources: ["objectstores"]
  verbs: ["get", "create", "patch"]
# The events CloudNativePG records on a pending Backup explain why it does
# not start.
- apiGroups: [""]
  resources: ["events"]
  verbs: ["list"]
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
# The log of a bootstrap-recovery pod tells an unreachable point-in-time
# target from a transient crash, so the restore fails at once instead of at
# its deadline. A distinct subresource: without it the read is refused.
- apiGroups: [""]
  resources: ["pods/log"]
  verbs: ["get"]
# A restore removes the volumes of the Cluster it replaces.
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch", "delete"]
# A restore suspends the application release while it replaces the Cluster.
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "update", "patch"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
