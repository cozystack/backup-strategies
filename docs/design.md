# Backup strategies outside the platform

Status: experimental. This document describes the split of Cozystack's backup subsystem into a core controller that stays in `cozystack/cozystack` and strategy drivers that live in this repository. It implements the backup part of step 1 of the [platform and catalogs split](https://github.com/cozystack/community/pull/106) and jumps to its step 3 (a separate repository) for the drivers, and it follows the [platform design principles](https://github.com/cozystack/community/pull/140): the platform does not name applications, read their files or repeat their behaviour.

## Summary

- The core `backup-controller` keeps the `backups.cozystack.io` API, the `Plan` scheduler and a dispatcher that fails the jobs no driver will ever pick up. It imports no strategy code and has no `case` on a strategy or application kind.
- A driver is a controller for one strategy kind. It claims the `BackupJob`, `RestoreJob` and `Backup` objects whose strategy reference has its group and kind, and nothing else.
- All drivers are built into one image, `backupstrategy-controller`, and each is started by `--strategies=<Kind>` from its own chart with its own ServiceAccount, RBAC, CRD and default objects.
- The default `BackupClass` is assembled from fragments, one per strategy chart, so no single object lists every application.
- The strategy API group stays `strategy.backups.cozystack.io`, so stored `Backup`, `BackupClass` and Strategy objects need no conversion.

## The contract between the core and a driver

The contract has three parts: the CRDs of `backups.cozystack.io`, the resolver in `github.com/cozystack/cozystack/pkg/backups`, and the rules below. The object shapes are described in [`api/backups/v1alpha1/DESIGN.md`](https://github.com/cozystack/cozystack/blob/main/api/backups/v1alpha1/DESIGN.md) in cozystack; this section adds what the split made necessary.

### Selecting a strategy

A `BackupJob` names an application and a `BackupClass`. `backups.ResolveBackupClass` turns the pair into a strategy reference (`apiGroup`, `kind`, `name`) and a parameter map. The reference is a `TypedLocalObjectReference` to a cluster-scoped object whose schema only the driver knows. A `RestoreJob` takes the reference from `Backup.spec.strategyRef`, which the driver recorded when it created the `Backup`.

A class is the `BackupClass` of the given name together with its fragments: every `BackupClass` labelled `backups.cozystack.io/class=<name>`. The named object's own bindings are matched first, then the fragments' in name order, and the first binding for the application's group and kind wins. A class may consist of fragments alone. The core and every driver call the same function, so they cannot disagree about what a class binds.

### Who acts on a job

| Situation | Who acts | What happens |
| --- | --- | --- |
| The class and its fragments do not exist | core | `Ready=False`, reason `BackupClassNotFound`, retried |
| The class binds no strategy to the application kind | core | the job is failed |
| The referenced strategy kind is not served by the API server | core | `Ready=False`, reason `DriverNotInstalled`; failed after 30 minutes |
| A `RestoreJob` references a `Backup` that does not exist | core | the job is failed |
| The strategy kind is served | the driver of that group and kind | everything else |

The core never writes to a job whose `status.startedAt` is set, and a driver sets it on its first pass, so the two do not write to the same job. A driver stays silent on a job it cannot attribute to itself: it does not fail a job for a missing class, a missing binding or a foreign kind.

A driver ships the CRD of its strategy kind, which is what lets the core tell "driver not installed" from "driver busy" without a registry: an unserved kind has no driver. A served kind whose driver is not running leaves the job waiting, as any controller outage does.

### Finalizers

Several drivers watch the same `Backup` and `RestoreJob` objects, so every finalizer has exactly one owner.

- `Backup` keeps the finalizer `backups.cozystack.io/cleanup`. Its owner is the driver named by `spec.strategyRef`, which is immutable and on the object itself.
- `RestoreJob` gets a finalizer per driver, `strategy.backups.cozystack.io/<kind in lower case>`, because its owner is only known through the `Backup` it references, and that `Backup` can be deleted first. A driver that meets the previous shared finalizer `backups.cozystack.io/cleanup` on a job it owns replaces it with its own.
- A `Backup` whose strategy is not one of this repository's kinds and still carries the shared finalizer is released by the Velero driver when it carries Velero metadata, and by the base controller otherwise. This reproduces the fallback the single controller had.

Removing a strategy chart while `Backup` objects of its kind exist leaves their finalizers in place until the chart is back. That is deliberate: the driver is the only component that knows how to delete the artifact.

### What a driver may assume from the platform

- The `backups.cozystack.io` CRDs at the version the driver was built against.
- The system bucket `cozy-backups`, provisioned as an `apps.cozystack.io/Bucket` in `tenant-root`, and its credentials Secret `bucket-cozy-backups-system-credentials`. The base chart of this repository creates the `Bucket`; the names are the ones the platform and catalogs split lists under contract K2.
- The projected Secret `cozy-backups-creds` with the keys `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `cloud` and the endpoint and region keys the projector writes. Drivers project it themselves, per job, into the job's namespace.

## Packaging

### One image, one entrypoint per strategy

The drivers share a large amount of code: the job state machine, the restore locks, credential projection, the S3 client, the batch-Job runner, and Velero helpers used by both the Velero and the Kubernetes driver. They are one Go package and one binary. `--strategies` selects which drivers a process runs, registers only their API types, and derives the leader-election lease from the selection, so each chart runs an independent controller with only the informers and permissions its driver needs.

Rejected: one binary per strategy. It needs the shared code split into an importable runtime and twelve driver packages. That is the right end state once third parties write drivers against it, but it changes every driver and its tests at once and buys nothing for packaging, which the per-chart deployment already provides. The driver table in `internal/backupcontroller/drivers.go` is the seam where that split would be made.

Without `--strategies` the binary runs every driver, which is the previous single-controller behaviour and is what local development uses.

### Charts

| Chart | Strategy kind | Ships besides the controller |
| --- | --- | --- |
| `backupstrategy-controller` | `Job` | the `cozy-backups` Bucket, the `cozy-default` BackupClass (no bindings of its own), the check that forces the bucket release to render its credentials Secret |
| `backup-strategy-cnpg` | `CNPG` | `cozy-default-cnpg`, binding for `Postgres` |
| `backup-strategy-mariadb` | `MariaDB` | `cozy-default-mariadb`, binding for `MariaDB` |
| `backup-strategy-mongodb` | `MongoDB` | `cozy-default-mongodb`, binding for `MongoDB` |
| `backup-strategy-etcd` | `Etcd` | `cozy-default-etcd`, binding for `Etcd` |
| `backup-strategy-foundationdb` | `FoundationDB` | `cozy-default-foundationdb`, no binding (restore cannot reach the credentials yet) |
| `backup-strategy-altinity` | `Altinity` | `cozy-default-altinity`, binding for `ClickHouse` |
| `backup-strategy-rabbitmq` | `Rabbitmq` | `cozy-default-rabbitmq`, binding for `RabbitMQ` |
| `backup-strategy-redis` | `Redis` | `cozy-default-redis`, bindings for `Redis` and `Valkey` |
| `backup-strategy-kafka` | `Kafka` | `cozy-default-kafka`, binding for `Kafka` |
| `backup-strategy-kubernetes` | `Kubernetes` | `cozy-default-kubernetes`, binding for `Kubernetes` |
| `backup-strategy-velero` | `Velero` | the `cozy-default` BackupStorageLocation, `cozy-default-velero-vminstance` and `-vmdisk`, bindings for `VMInstance` and `VMDisk`, credentials for `cozy-velero` |
| `backup-strategy-snapshot` | `Snapshot` | `cozy-default-snapshot` and the `snapshot` class, bindings for `VMInstance` and `VMDisk`; not part of `cozy-default`, since a snapshot stays in the storage it was taken from |

Every chart owns the CRD of its kind, a ServiceAccount, a ClusterRole with only the rules its driver uses, its default Strategy object and a `BackupClass` fragment labelled `backups.cozystack.io/class=cozy-default`. The base chart keeps the name, namespace and release name of the chart it replaces, which keeps the `Bucket` under the same Helm release across the upgrade.

The base chart carries the generic `Job` strategy because it names no application and every other default depends on the storage the base chart sets up.

### Shipping a strategy with its application

The repository publishes one OCI artifact, `ghcr.io/cozystack/backup-strategies/packages`, with the same layout as `cozystack-packages`: charts under `system/` and a `PackageSource` per chart under `core/platform/sources/`. Each strategy `PackageSource` depends on the base one, on `cozystack.backup-controller` and on the operator package of its application, so a strategy installs when, and only when, the operator whose objects it drives is installed.

A `PackageSource` has one `sourceRef`, so a strategy chart from this artifact cannot be a component of an application's `PackageSource` in another artifact. Until catalogs are separate artifacts (step 2 of the split proposal), cozystack's platform chart declares the OCIRepository of this artifact and emits each strategy `Package` next to the application's. After that, the catalog that owns the application lists the strategy next to it and the platform chart lists neither.

### Default objects and the bucket name

The default Strategy objects embed the COSI-assigned bucket name and the S3 endpoint, which exist only after the `Bucket` is provisioned. As before, the templates read them with a `lookup` and each controller runs the check that forces a Helm upgrade of its own release when its default objects are missing or carry a stale endpoint. The check reads the list of expected objects from the chart's own `BackupClass` fragment.

This is carried over unchanged. A template variable for the platform storage, filled by the driver at run time from `cozy-backups-creds`, would make the default objects static and remove both the `lookup` and the check; it changes the template language of every strategy kind, which is an API change, and is not part of this split.

## Upgrade of an existing installation

Before the upgrade one Helm release, `backupstrategy-controller` in `cozy-backup-controller`, owns all twelve strategy CRDs, every default Strategy object, the `cozy-default` BackupClass, the `cozy-backups` Bucket, the Velero BackupStorageLocation and one Deployment that runs every driver. After it, the same release owns the base chart and eleven new releases own the rest. Helm deletes what a release stops rendering, and deleting a CRD deletes every object of its kind, including Strategy objects an administrator created. The handover is therefore done before any chart changes, by a platform migration that runs as the pre-upgrade hook of the platform chart:

1. **Stop the single controller.** The migration deletes the `backupstrategy-controller` Deployment. Running jobs stop being reconciled and resume under the new controllers; a job's state is in its status and in the operator objects the driver created, so nothing is lost. This also guarantees the old controller and a new driver never reconcile the same job.
2. **Protect what must survive.** It sets `helm.sh/resource-policy: keep` on the twelve CRDs, the default Strategy objects and the BackupStorageLocation. Helm checks this annotation on the live object when an upgrade drops a resource from a release.
3. **Hand over ownership.** It rewrites `meta.helm.sh/release-name` and `meta.helm.sh/release-namespace` on those objects to the release that will render them, so the new charts adopt them instead of failing on a resource they do not own.
4. **Keep the class resolving.** It copies the bindings of the existing `cozy-default` BackupClass into a fragment `cozy-default-legacy`. The base chart then renders `cozy-default` without bindings, and the class keeps resolving through the fragment until every strategy chart has installed its own. The base controller deletes `cozy-default-legacy` once every binding in it is provided by another part of the class.

The `Bucket` is not touched: it stays in the release that already owns it.

What stays valid without any action: `Backup`, `BackupJob`, `RestoreJob` and `Plan` objects; custom `BackupClass` and Strategy objects; the shared finalizer on `Backup` objects. `RestoreJob` finalizers are converted by the owning driver on its first pass.

Rolling back means reverting the platform version: the previous chart renders every object again and adopts them by the same annotations pointing back at `backupstrategy-controller`, which the rollback has to restore by hand or by a reverse migration. The eleven strategy releases must be removed with their Deployments scaled down first, since their charts would otherwise delete the CRDs.

## Tests

- Go unit tests of every driver run in this repository. The core dispatcher and the resolver are tested in cozystack with a strategy kind that exists nowhere, so the platform's tests name no application.
- The backup and restore round-trips move here from cozystack's e2e suite with the walkthroughs under `examples/backups/` they execute. Cozystack's suite keeps the application tests that have no backup step.
- A nightly workflow installs the newest released Cozystack in the same container sandbox cozystack's CI uses, replaces the release's built-in strategy controller with the charts from this repository, and runs the round-trips.

## Known limits

- A restore and a backup of the same application are serialised through the jobs' statuses, which works across drivers. Two restores into one application from backups of two different strategy kinds are reconciled by two processes and are not serialised against each other.
- Each driver that uses the platform bucket can create and update Secrets in any namespace, as the single controller could. Narrowing that needs one projector with that permission and drivers that wait for the Secret.
- The dispatcher's messages replace three the drivers used to write; tests and dashboards that match on `strategy Kind ... is not supported by this controller` need the new text.
