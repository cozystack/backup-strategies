{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["kafkas"]
  verbs: ["get"]
# Read only, as a readiness precondition. The metadata is exported and
# imported through the Kafka Admin API from a batch Job.
- apiGroups: ["kafka.strimzi.io"]
  resources: ["kafkas"]
  verbs: ["get", "list", "watch"]
# The broker Pods name the image the Job runs: only it ships the Admin CLI.
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
