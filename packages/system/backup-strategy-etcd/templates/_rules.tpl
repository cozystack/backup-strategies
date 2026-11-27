{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["etcds"]
  verbs: ["get", "list", "watch"]
# A restore is in place: the driver deletes the EtcdCluster and creates it
# again with spec.bootstrap.restore pointing at the snapshot.
- apiGroups: ["etcd-operator.cozystack.io"]
  resources: ["etcdclusters"]
  verbs: ["get", "list", "watch", "create", "delete"]
- apiGroups: ["etcd-operator.cozystack.io"]
  resources: ["etcdsnapshots"]
  verbs: ["get", "list", "watch", "create"]
# A restore waits for the member volumes of the old cluster to be gone.
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch"]
# A restore suspends the application release while it replaces the cluster.
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "update", "patch"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
