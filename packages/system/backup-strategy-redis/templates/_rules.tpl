{{- define "backup-strategy.rules" -}}
- apiGroups: ["apps.cozystack.io"]
  resources: ["redises", "valkeys"]
  verbs: ["get"]
- apiGroups: ["batch"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "delete"]
{{- end -}}

{{- define "backup-strategy.env" -}}
{{- end -}}
