{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["kuberneteses"]
  verbs: ["get"]
# Where the tenant cluster keeps its etcd prefix.
- apiGroups: ["kamaji.clastix.io"]
  resources: ["tenantcontrolplanes", "datastores"]
  verbs: ["get"]
# An in-place restore stops and resumes the control plane, the worker pools
# and the cluster autoscaler.
- apiGroups: ["controlplane.cluster.x-k8s.io"]
  resources: ["kamajicontrolplanes"]
  verbs: ["get", "patch"]
- apiGroups: ["cluster.x-k8s.io"]
  resources: ["machinedeployments"]
  verbs: ["get", "list", "patch"]
- apiGroups: ["cluster.x-k8s.io"]
  resources: ["machines"]
  verbs: ["list", "patch"]
- apiGroups: ["apps"]
  resources: ["deployments"]
  verbs: ["get", "patch"]
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "create", "patch"]
- apiGroups: ["cdi.kubevirt.io"]
  resources: ["datavolumes"]
  verbs: ["get", "list", "delete"]
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch", "delete"]
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
# Reads go through the cache, which lists and watches cluster-wide. Writes
# are limited to the Velero namespace by the Role below.
- apiGroups: [""]
  resources: ["configmaps"]
  verbs: ["get", "list", "watch"]
# The etcd prefix is dumped and written back by a batch Job.
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
# The tenant cluster's volumes are backed up through Velero.
- apiGroups: ["velero.io"]
  resources: ["backups"]
  verbs: ["get", "list", "watch", "create"]
- apiGroups: ["velero.io"]
  resources: ["restores"]
  verbs: ["get", "list", "watch", "create", "deletecollection"]
- apiGroups: ["velero.io"]
  resources: ["datauploads"]
  verbs: ["list"]
# A Velero backup is deleted with its data through a DeleteBackupRequest.
- apiGroups: ["velero.io"]
  resources: ["deletebackuprequests"]
  verbs: ["get", "list", "watch", "create", "delete"]
- apiGroups: ["velero.io"]
  resources: ["backupstoragelocations"]
  verbs: ["get"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- if and .Values.backupStorage.reconcileDefaultObjects .Values.velero.bslEnabled }}
- name: BACKUP_DEFAULT_OBJECTS_VELERO_NAMESPACE
  value: {{ .Values.velero.namespace | quote }}
{{- end }}
{{- end -}}
