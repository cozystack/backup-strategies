{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["vminstances", "vmdisks"]
  verbs: ["get"]
# The virt-launcher Pods of the VM being backed up.
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
# A restore renames the volumes it replaces: it deletes the old claim,
# creates the new one and retains the volume in between.
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch", "create", "delete"]
- apiGroups: [""]
  resources: ["persistentvolumes"]
  verbs: ["get", "update"]
# Reads go through the cache, which lists and watches cluster-wide. Writes
# are limited to the Velero namespace by the Role below.
- apiGroups: [""]
  resources: ["configmaps"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["velero.io"]
  resources: ["backups"]
  verbs: ["get", "list", "watch", "create"]
- apiGroups: ["velero.io"]
  resources: ["restores"]
  verbs: ["get", "list", "watch", "create", "deletecollection"]
# A failed DataUpload is quoted in the BackupJob failure message.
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
# A restore suspends the application release, and a restore to a renamed
# disk creates the new release and deletes the old.
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "create", "update", "delete", "patch"]
# A restore halts the VM and waits for its instance to stop.
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachines"]
  verbs: ["get", "update"]
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachineinstances"]
  verbs: ["get"]
# A restore deletes the DataVolume so that CDI does not recreate the claim
# it renames.
- apiGroups: ["cdi.kubevirt.io"]
  resources: ["datavolumes"]
  verbs: ["get", "delete"]
# A backup records the address and MAC each cozyplane PortClaim of the VM
# pinned; an in-place restore deletes a claim that pins another identity, so
# the restored one can pin the recorded identity again.
- apiGroups: ["sdn.cozystack.io"]
  resources: ["portclaims"]
  verbs: ["get", "list", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- if and .Values.backupStorage.reconcileDefaultObjects .Values.velero.bslEnabled }}
- name: BACKUP_DEFAULT_OBJECTS_VELERO_NAMESPACE
  value: {{ .Values.velero.namespace | quote }}
{{- end }}
{{- end -}}
