{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["vminstances"]
  verbs: ["get"]
# A disk snapshot restored into a new VMDisk creates that VMDisk, and deletes
# it again only when the restore fails or its RestoreJob is deleted unfinished.
- apiGroups: ["apps.cozystack.io"]
  resources: ["vmdisks"]
  verbs: ["get", "create", "delete"]
# A VMInstance snapshot reads the address of the VM from its virt-launcher
# Pod, and an in-place revert waits for the Pods using a disk to go.
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
# A snapshot is taken of a disk's claim, and a revert keeps the claim aside
# and creates a new one from the snapshot, as does a restore into a new disk.
# The driver of a volume is read from its PersistentVolume, or from its
# StorageClass while it is unbound.
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: [""]
  resources: ["persistentvolumes"]
  verbs: ["get", "update"]
- apiGroups: ["storage.k8s.io"]
  resources: ["storageclasses"]
  verbs: ["get"]
# A VMDisk snapshot is a CSI VolumeSnapshot, of the class the strategy names
# or the default one of the disk's driver.
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshots"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshotclasses"]
  verbs: ["get", "list"]
# A VMInstance snapshot is a KubeVirt VirtualMachineSnapshot, and its revert a
# VirtualMachineRestore.
- apiGroups: ["snapshot.kubevirt.io"]
  resources: ["virtualmachinesnapshots", "virtualmachinerestores"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
# A revert suspends the releases of the VM and its disks, and resumes them.
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "update", "patch"]
# A revert halts the VM, waits for its instance to stop, and starts it again.
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachines"]
  verbs: ["get", "update"]
- apiGroups: ["kubevirt.io"]
  resources: ["virtualmachineinstances"]
  verbs: ["get"]
# A revert deletes the DataVolume so that CDI does not recreate the claim it
# replaces; the resumed release recreates it and CDI adopts the new claim.
- apiGroups: ["cdi.kubevirt.io"]
  resources: ["datavolumes"]
  verbs: ["get", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
