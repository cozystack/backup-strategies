package backupcontroller

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"

	strategyv1alpha1 "github.com/cozystack/backup-strategies/api/strategy/v1alpha1"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/cnpgtypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/etcdapp"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/etcdtypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/foundationdbapp"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/foundationdbtypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/kafkatypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/mariadbapp"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/mariadbtypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/mongodbapp"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/postgresapp"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/psmdbtypes"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/rabbitmqtypes"
	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

// driver is what one strategy kind contributes to the BackupJob, RestoreJob
// and Backup reconcilers. A process runs the drivers it was started with and
// leaves every object of another kind to the process that runs that kind.
type driver struct {
	backup  func(*BackupJobReconciler, context.Context, *backupsv1alpha1.BackupJob, *ResolvedBackupConfig) (ctrl.Result, error)
	restore func(*RestoreJobReconciler, context.Context, *backupsv1alpha1.RestoreJob, *backupsv1alpha1.Backup) (ctrl.Result, error)

	// cleanupBackup releases what the driver left behind for a Backup that is
	// being deleted. A non-zero Result keeps the finalizer and requeues. Nil
	// when the driver owns nothing that outlives the Backup.
	cleanupBackup func(*BackupReconciler, context.Context, *backupsv1alpha1.Backup) (ctrl.Result, error)

	// cleanupRestore releases what the driver left behind for a RestoreJob
	// that is being deleted. It cannot hold the deletion back.
	cleanupRestore func(*RestoreJobReconciler, context.Context, *backupsv1alpha1.RestoreJob)

	// sweepFailedJob runs on every pass over a Failed BackupJob.
	sweepFailedJob func(*BackupJobReconciler, context.Context, *backupsv1alpha1.BackupJob) (ctrl.Result, error)

	// addToScheme registers the operator and application types the driver
	// reads through the typed client.
	addToScheme []func(*runtime.Scheme) error
}

func errOnly[R any, O any](f func(R, context.Context, O) error) func(R, context.Context, O) (ctrl.Result, error) {
	return func(r R, ctx context.Context, o O) (ctrl.Result, error) {
		return ctrl.Result{}, f(r, ctx, o)
	}
}

var drivers = map[string]driver{
	strategyv1alpha1.JobStrategyKind: {
		backup:  (*BackupJobReconciler).reconcileJob,
		restore: (*RestoreJobReconciler).reconcileJobRestore,
	},
	strategyv1alpha1.VeleroStrategyKind: {
		backup:         (*BackupJobReconciler).reconcileVelero,
		restore:        (*RestoreJobReconciler).reconcileVeleroRestore,
		cleanupBackup:  errOnly((*BackupReconciler).cleanupVeleroBackup),
		cleanupRestore: (*RestoreJobReconciler).cleanupVeleroRestore,
		sweepFailedJob: (*BackupJobReconciler).deleteFailedJobVeleroBackups,
		addToScheme:    []func(*runtime.Scheme) error{velerov1.AddToScheme},
	},
	strategyv1alpha1.SnapshotStrategyKind: {
		backup:         (*BackupJobReconciler).reconcileSnapshot,
		restore:        (*RestoreJobReconciler).reconcileSnapshotRestore,
		cleanupBackup:  errOnly((*BackupReconciler).cleanupSnapshotBackup),
		cleanupRestore: (*RestoreJobReconciler).cleanupSnapshotRestore,
		sweepFailedJob: (*BackupJobReconciler).deleteFailedJobSnapshot,
	},
	strategyv1alpha1.CNPGStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileCNPG,
		restore:       (*RestoreJobReconciler).reconcileCNPGRestore,
		cleanupBackup: errOnly((*BackupReconciler).cleanupCNPGBackup),
		addToScheme:   []func(*runtime.Scheme) error{cnpgtypes.AddToScheme, postgresapp.AddToScheme},
	},
	strategyv1alpha1.AltinityStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileAltinity,
		restore:       (*RestoreJobReconciler).reconcileAltinityRestore,
		cleanupBackup: (*BackupReconciler).cleanupAltinityBackup,
	},
	strategyv1alpha1.MariaDBStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileMariaDB,
		restore:       (*RestoreJobReconciler).reconcileMariaDBRestore,
		cleanupBackup: (*BackupReconciler).cleanupMariaDBBackup,
		addToScheme:   []func(*runtime.Scheme) error{mariadbtypes.AddToScheme, mariadbapp.AddToScheme},
	},
	strategyv1alpha1.MongoDBStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileMongoDB,
		restore:       (*RestoreJobReconciler).reconcileMongoDBRestore,
		cleanupBackup: (*BackupReconciler).cleanupMongoDBBackup,
		addToScheme:   []func(*runtime.Scheme) error{psmdbtypes.AddToScheme, mongodbapp.AddToScheme},
	},
	strategyv1alpha1.FoundationDBStrategyKind: {
		backup:      (*BackupJobReconciler).reconcileFoundationDB,
		restore:     (*RestoreJobReconciler).reconcileFoundationDBRestore,
		addToScheme: []func(*runtime.Scheme) error{foundationdbtypes.AddToScheme, foundationdbapp.AddToScheme},
	},
	strategyv1alpha1.EtcdStrategyKind: {
		backup:      (*BackupJobReconciler).reconcileEtcd,
		restore:     (*RestoreJobReconciler).reconcileEtcdRestore,
		addToScheme: []func(*runtime.Scheme) error{etcdtypes.AddToScheme, etcdapp.AddToScheme},
	},
	strategyv1alpha1.RabbitmqStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileRabbitmq,
		restore:       (*RestoreJobReconciler).reconcileRabbitmqRestore,
		cleanupBackup: (*BackupReconciler).cleanupRabbitmqBackup,
		addToScheme:   []func(*runtime.Scheme) error{rabbitmqtypes.AddToScheme},
	},
	strategyv1alpha1.RedisStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileRedis,
		restore:       (*RestoreJobReconciler).reconcileRedisRestore,
		cleanupBackup: (*BackupReconciler).cleanupRedisBackup,
	},
	strategyv1alpha1.KafkaStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileKafka,
		restore:       (*RestoreJobReconciler).reconcileKafkaRestore,
		cleanupBackup: (*BackupReconciler).cleanupKafkaBackup,
		addToScheme:   []func(*runtime.Scheme) error{kafkatypes.AddToScheme},
	},
	strategyv1alpha1.KubernetesStrategyKind: {
		backup:        (*BackupJobReconciler).reconcileKubernetes,
		restore:       (*RestoreJobReconciler).reconcileKubernetesRestore,
		cleanupBackup: (*BackupReconciler).cleanupKubernetesBackup,
		// Its Velero Restores are labelled like the Velero driver's, so the
		// same cleanup reaps them; a live cluster it stopped is resumed.
		cleanupRestore: func(r *RestoreJobReconciler, ctx context.Context, rj *backupsv1alpha1.RestoreJob) {
			r.cleanupVeleroRestore(ctx, rj)
			r.cleanupKubernetesRestore(ctx, rj)
		},
		sweepFailedJob: (*BackupJobReconciler).deleteFailedJobVeleroBackups,
		addToScheme:    []func(*runtime.Scheme) error{velerov1.AddToScheme},
	},
}

// StrategyKinds returns every strategy kind this binary has a driver for.
func StrategyKinds() []string {
	kinds := make([]string, 0, len(drivers))
	for kind := range drivers {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// ParseStrategyKinds validates a comma-separated list of strategy kinds. An
// empty list selects every driver.
func ParseStrategyKinds(csv string) ([]string, error) {
	if strings.TrimSpace(csv) == "" {
		return StrategyKinds(), nil
	}
	var kinds []string
	for _, kind := range strings.Split(csv, ",") {
		kind = strings.TrimSpace(kind)
		if _, ok := drivers[kind]; !ok {
			return nil, fmt.Errorf("unknown strategy kind %q (known: %s)", kind, strings.Join(StrategyKinds(), ", "))
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	sort.Strings(kinds)
	return kinds, nil
}

// AddDriverTypesToScheme registers the types the drivers of the given kinds
// read through the typed client.
func AddDriverTypesToScheme(s *runtime.Scheme, kinds []string) error {
	for _, kind := range kinds {
		for _, add := range drivers[kind].addToScheme {
			if err := add(s); err != nil {
				return err
			}
		}
	}
	return nil
}

// enabledDriver returns the driver of a strategy reference when it is one of
// this repository's kinds and this process runs it. A nil kinds list runs
// every driver.
func enabledDriver(kinds []string, apiGroup *string, kind string) (driver, bool) {
	if apiGroup == nil || *apiGroup != strategyv1alpha1.GroupVersion.Group {
		return driver{}, false
	}
	d, ok := drivers[kind]
	if !ok || (kinds != nil && !slices.Contains(kinds, kind)) {
		return driver{}, false
	}
	return d, true
}

// knownStrategy reports whether a strategy reference names one of this
// repository's kinds, whichever process runs it.
func knownStrategy(apiGroup *string, kind string) bool {
	_, ok := enabledDriver(nil, apiGroup, kind)
	return ok
}

func runsKind(kinds []string, kind string) bool {
	return kinds == nil || slices.Contains(kinds, kind)
}
