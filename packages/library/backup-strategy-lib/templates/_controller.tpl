{{/*
  The controller of one strategy chart: ServiceAccount, ClusterRole,
  ClusterRoleBinding and Deployment. The chart describes itself under
  .Values.strategy and lists the permissions only its driver needs in a
  template named "backup-strategy.rules".
*/}}
{{- define "backup-strategy.controller" -}}
{{- $name := .Values.strategy.name -}}
{{- $role := printf "backups.cozystack.io:strategy-controller:%s" (lower .Values.strategy.kind) -}}
kind: ServiceAccount
apiVersion: v1
metadata:
  name: {{ $name }}
---
kind: ClusterRole
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: {{ $role }}
rules:
- apiGroups: ["strategy.backups.cozystack.io"]
  resources: [{{ .Values.strategy.resource | quote }}]
  verbs: ["get", "list", "watch"]
- apiGroups: ["backups.cozystack.io"]
  resources: ["backupclasses"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["backups.cozystack.io"]
  resources: ["backupjobs", "restorejobs"]
  verbs: ["get", "list", "watch", "update", "patch"]
- apiGroups: ["backups.cozystack.io"]
  resources: ["backupjobs/status", "restorejobs/status"]
  verbs: ["get", "update", "patch"]
- apiGroups: ["backups.cozystack.io"]
  resources: ["backups"]
  verbs: ["create", "get", "list", "watch", "update", "patch"]
- apiGroups: [""]
  resources: ["namespaces"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["events"]
  verbs: ["create", "patch"]
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "list", "watch", "create", "update", "patch"]
# The platform bucket's credentials are copied from the backupStorage
# namespace into the namespace of each job, so the target varies. No list or
# watch: every access is a point read or write.
- apiGroups: [""]
  resources: ["secrets"]
  verbs: ["get", "create", "update", "patch"]
{{- if and .Values.backupStorage.reconcileDefaultObjects (or .Values.strategy.backupClass .Values.strategy.defaultStrategies) }}
# The default-objects check stamps this chart's own release to force the Helm
# upgrade that renders the bucket-dependent objects.
- apiGroups: ["helm.toolkit.fluxcd.io"]
  resources: ["helmreleases"]
  verbs: ["get", "patch"]
{{- end }}
{{ include "backup-strategy.rules" . }}
---
kind: ClusterRoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: {{ $role }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: {{ $role }}
subjects:
- kind: ServiceAccount
  name: {{ $name }}
  namespace: {{ .Release.Namespace }}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ $name }}
  labels:
    app: {{ $name }}
spec:
  replicas: {{ .Values.backupStrategyController.replicas }}
  selector:
    matchLabels:
      app: {{ $name }}
  template:
    metadata:
      labels:
        app: {{ $name }}
    spec:
      tolerations:
      - key: "node-role.kubernetes.io/control-plane"
        operator: "Exists"
        effect: "NoSchedule"
      - key: "node-role.kubernetes.io/master"
        operator: "Exists"
        effect: "NoSchedule"
      serviceAccountName: {{ $name }}
      containers:
      - name: controller
        image: "{{ .Values.backupStrategyController.image }}"
        args:
        - --strategies={{ .Values.strategy.kind }}
        {{- if .Values.strategy.baseController }}
        - --base-controller
        {{- end }}
        - --leader-elect
        {{- if .Values.backupStrategyController.metrics.enabled }}
        - --metrics-bind-address={{ .Values.backupStrategyController.metrics.bindAddress }}
        {{- end }}
        {{- if .Values.backupStrategyController.debug }}
        - --zap-log-level=debug
        {{- else }}
        - --zap-log-level=info
        {{- end }}
        env:
        {{- /* A strategy that keeps its data where it was taken (Snapshot)
               gets no bucket settings: with none, the controller neither
               copies the bucket credentials into tenants before a job nor
               waits for them before rendering its default objects. */}}
        {{- if ne .Values.strategy.usesBackupStorage false }}
        - name: BACKUP_STORAGE_SECRET_NAMESPACE
          value: {{ .Values.backupStorage.namespace | quote }}
        - name: BACKUP_STORAGE_SECRET_NAME
          value: {{ .Values.backupStorage.systemSecretName | quote }}
        - name: BACKUP_STORAGE_CREDS_SECRET_NAME
          value: cozy-backups-creds
        - name: BACKUP_STORAGE_ENDPOINT
          value: {{ include "backupstrategy-controller.endpoint" . | quote }}
        - name: BACKUP_STORAGE_REGION
          value: {{ .Values.backupStorage.region | quote }}
        - name: BACKUP_STORAGE_FORCE_PATH_STYLE
          value: {{ include "backupstrategy-controller.forcePathStyle" . | quote }}
        {{- with .Values.backupStorage.systemNamespaces }}
        - name: BACKUP_STORAGE_SYSTEM_NAMESPACES
          value: {{ . | join "," | quote }}
        {{- end }}
        {{- end }}
        {{- if and .Values.backupStorage.reconcileDefaultObjects (or .Values.strategy.backupClass .Values.strategy.defaultStrategies) }}
        # The default objects of this chart are rendered behind a lookup of
        # the platform bucket, so a first install renders none of them, and
        # helm-controller does not re-render an unchanged release. The
        # controller reads the objects this BackupClass routes to and forces
        # one Helm upgrade of this release when any is missing or carries a
        # stale endpoint.
        {{- with .Values.strategy.backupClass }}
        - name: BACKUP_DEFAULT_OBJECTS_BACKUPCLASS
          value: {{ . | quote }}
        {{- end }}
        {{- with .Values.strategy.defaultStrategies }}
        # Default Strategy objects that no BackupClass routes to.
        - name: BACKUP_DEFAULT_OBJECTS_STRATEGIES
          value: {{ join "," . | quote }}
        {{- end }}
        - name: BACKUP_DEFAULT_OBJECTS_HELMRELEASE_NAME
          value: {{ .Release.Name | quote }}
        - name: BACKUP_DEFAULT_OBJECTS_HELMRELEASE_NAMESPACE
          value: {{ .Release.Namespace | quote }}
        {{- end }}
        {{- include "backup-strategy.env" . | nindent 8 }}
        ports:
        {{- if .Values.backupStrategyController.metrics.enabled }}
        - name: metrics
          containerPort: {{ splitList ":" .Values.backupStrategyController.metrics.bindAddress | mustLast }}
        {{- end }}
        - name: health
          containerPort: 8081
        readinessProbe:
          httpGet:
            path: /readyz
            port: health
          initialDelaySeconds: 5
          periodSeconds: 10
        livenessProbe:
          httpGet:
            path: /healthz
            port: health
          initialDelaySeconds: 15
          periodSeconds: 20
        {{- with .Values.backupStrategyController.resources }}
        resources: {{- . | toYaml | nindent 10 }}
        {{- end }}
{{- end -}}

{{/*
  The CRD of the chart's strategy kind. It is a template and not a file under
  crds/, so that Helm upgrades it with the chart. Deleting a CRD deletes every
  object of its kind, the Strategy objects an administrator created included,
  and leaves the Backups of that kind without the driver that cleans up
  behind them, so uninstalling the chart keeps the CRD.
*/}}
{{- define "backup-strategy.crds" -}}
{{- range $path, $_ := .Files.Glob "definitions/*.yaml" }}
{{- $crd := $.Files.Get $path | fromYaml }}
{{- $_ := set $crd.metadata.annotations "helm.sh/resource-policy" "keep" }}
---
{{ toYaml $crd }}
{{- end }}
{{- end -}}

{{/*
  The chart's part of a BackupClass: the bindings in .Values.strategy.bindings,
  as a fragment of the class named by .Values.strategy.class.
*/}}
{{- define "backup-strategy.backupClass" -}}
{{- if and .Values.strategy.backupClass .Values.strategy.bindings }}
apiVersion: backups.cozystack.io/v1alpha1
kind: BackupClass
metadata:
  name: {{ .Values.strategy.backupClass }}
  labels:
    backups.cozystack.io/class: {{ .Values.strategy.class }}
spec:
  strategies:
  {{- range .Values.strategy.bindings }}
  - application:
      apiGroup: apps.cozystack.io
      kind: {{ .application }}
    strategyRef:
      apiGroup: strategy.backups.cozystack.io
      kind: {{ $.Values.strategy.kind }}
      name: {{ .strategy }}
  {{- end }}
{{- end }}
{{- end -}}
