# Cozystack backup strategies

Backup strategy drivers for [Cozystack](https://github.com/cozystack/cozystack): the controllers that carry out a `BackupJob` or a `RestoreJob` for one kind of application, their Helm charts, and the end-to-end tests that run a backup and a restore against a real cluster.

Cozystack's core `backup-controller` owns the `backups.cozystack.io` API (`Plan`, `BackupClass`, `BackupJob`, `Backup`, `RestoreJob`) and schedules backups. It does not know how any application is backed up. A driver from this repository does, for the strategy kind it implements, and nothing else.

[`docs/design.md`](docs/design.md) describes the contract between the core and a driver, how the drivers are packaged, and how an existing installation is upgraded.

## Strategy kinds

All kinds are in the API group `strategy.backups.cozystack.io`.

| Kind | Backs up | Chart |
| --- | --- | --- |
| `Job` | anything, by running a Pod template | `backupstrategy-controller` |
| `CNPG` | Postgres (CloudNativePG, barman-cloud plugin) | `backup-strategy-cnpg` |
| `MariaDB` | MariaDB (mariadb-operator) | `backup-strategy-mariadb` |
| `MongoDB` | MongoDB (Percona Server for MongoDB) | `backup-strategy-mongodb` |
| `Etcd` | etcd (etcd-operator) | `backup-strategy-etcd` |
| `FoundationDB` | FoundationDB | `backup-strategy-foundationdb` |
| `Altinity` | ClickHouse (clickhouse-backup) | `backup-strategy-altinity` |
| `Rabbitmq` | RabbitMQ definitions | `backup-strategy-rabbitmq` |
| `Redis` | Redis and Valkey | `backup-strategy-redis` |
| `Kafka` | Kafka metadata (Strimzi) | `backup-strategy-kafka` |
| `Kubernetes` | tenant Kubernetes clusters | `backup-strategy-kubernetes` |
| `Velero` | virtual machines and their disks | `backup-strategy-velero` |
| `Snapshot` | virtual machines and their disks, as snapshots kept in the same storage (not a backup) | `backup-strategy-snapshot` |

## Layout

| Path | Contents |
| --- | --- |
| `api/strategy/v1alpha1` | Go types of the strategy kinds |
| `cmd/backupstrategy-controller` | the controller binary; `--strategies` selects the drivers a process runs |
| `internal/backupcontroller` | the drivers and the code they share |
| `packages/system` | one chart per strategy kind, and the base chart |
| `packages/library/backup-strategy-lib` | templates the charts share |
| `packages/core/platform/sources` | a `PackageSource` per chart, for the Cozystack operator |
| `examples/backups` | walkthroughs for each application, which the end-to-end suites execute |
| `hack/e2e-chainsaw` | end-to-end suites |
| `hack/handover-strategy-releases.sh` | the upgrade step that hands objects from the former single release to the per-strategy ones |

## Images and packages

| Artifact | Contents |
| --- | --- |
| `ghcr.io/cozystack/backup-strategies/backupstrategy-controller` | the controller, used by every chart |
| `ghcr.io/cozystack/backup-strategies/backup-http-client` | client image of the Altinity and RabbitMQ strategies |
| `ghcr.io/cozystack/backup-strategies/redis-backup` | client image of the Redis strategy |
| `ghcr.io/cozystack/backup-strategies/kubernetes-backup` | client image of the Kubernetes strategy |
| `oci://ghcr.io/cozystack/backup-strategies/packages` | the charts and their `PackageSource`s, in the layout the Cozystack operator reads |

A push to `main` publishes the tag `main`; a version tag publishes that version and moves `latest`. The charts in the published artifact pin the images by digest.

## Development

```bash
make generate         # deepcopy functions and the strategy CRDs
make test             # Go unit tests
make helm-unit-tests  # helm-unittest suites of every chart
make bats-unit-tests  # tests of the shell scripts and the walkthroughs
make images           # build the images without pushing them
```

`make helm-unit-tests` needs the [helm-unittest](https://github.com/helm-unittest/helm-unittest) plugin, `make bats-unit-tests` needs [bats](https://github.com/bats-core/bats-core) 1.5 or newer, and both need [yq](https://github.com/mikefarah/yq) v4.

Run the controller against a cluster with every driver by leaving `--strategies` out:

```bash
go run ./cmd/backupstrategy-controller --zap-log-level=debug
```

### End-to-end tests

The nightly workflow installs the newest Cozystack release in the container sandbox Cozystack's CI uses, replaces the strategy controller that release ships with the charts from the `main` packages artifact, and runs the suites under `hack/e2e-chainsaw`. The suites keep the paths they have in the Cozystack tree, because the workflow copies them into a checkout of the release and runs them with the release's own harness.

## License

Apache License 2.0, see [LICENSE](LICENSE).
