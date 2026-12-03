{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["rabbitmqs"]
  verbs: ["get"]
# Read only, to wait for every replica before the definitions are exported
# or imported over the management API.
- apiGroups: ["rabbitmq.com"]
  resources: ["rabbitmqclusters"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
