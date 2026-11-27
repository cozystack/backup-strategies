package backupcontroller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	strategyv1alpha1 "github.com/cozystack/backup-strategies/api/strategy/v1alpha1"
	"github.com/cozystack/backup-strategies/internal/backupcontroller/cnpgtypes"
	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

// backupFinalizer guards the strategy-specific side state owned by a Backup.
// Velero artifacts (the velero.io/Backup CR plus its data on the BSL) are the
// historical reason for the finalizer, but CNPG-strategy Backups also own
// side state (a postgresql.cnpg.io/Backup CR) that must be cleaned up here.
const backupFinalizer = "backups.cozystack.io/cleanup"

// legacyVeleroBackupFinalizer is the finalizer name used by previous releases
// before the cleanup path was generalized across strategies. We still
// recognise it on existing objects so upgrades complete without leaking
// finalizers, but new Backups are stamped with backupFinalizer instead.
const legacyVeleroBackupFinalizer = "backups.cozystack.io/cleanup-velero"

// BackupReconciler reconciles Backup objects.
// It manages a finalizer that ensures strategy-owned side state (Velero or
// CNPG) is deleted when the cozystack Backup resource is deleted.
type BackupReconciler struct {
	// Kinds lists the strategy kinds this process runs; nil runs every
	// driver.
	Kinds []string
	// ReleaseUnattributed makes this process remove the finalizer from a
	// deleted Backup whose strategy is none of this repository's kinds and
	// that carries no Velero metadata. Exactly one process, the base
	// controller, sets it.
	ReleaseUnattributed bool

	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
	// CredentialsConfig locates the platform backup credentials: the Job-based
	// cleanups project them into the Backup's namespace, the MariaDB cleanup
	// reads them to reach the platform bucket, and the Altinity cleanup reads
	// from them the system bucket and when it last changed.
	CredentialsConfig BackupCredentialsConfig
	// APIReader is the manager's uncached reader. The MariaDB cleanup lists
	// the RestoreJobs and operator Restores of a Backup, and the operator
	// Backups that may own its dump, through it: a restore that started
	// before the delete, or a run that has already uploaded its dump, may
	// not be in the cache yet. Wired in SetupWithManager.
	APIReader client.Reader

	// newS3ObjectLister and newS3ObjectRemover override the S3 client the
	// MariaDB cleanup deletes a dump with; nil means a real minio client.
	// Set by unit tests.
	newS3ObjectLister  func(conn s3Connection) (s3ObjectLister, error)
	newS3ObjectRemover func(conn s3Connection) (s3ObjectRemover, error)
}

func (r *BackupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.V(1).Info("reconciling Backup", "namespace", req.Namespace, "name", req.Name)

	backup := &backupsv1alpha1.Backup{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.Name}, backup); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if _, owned := r.owner(backup); !owned {
		return ctrl.Result{}, nil
	}

	// Handle deletion: clean up strategy-specific side state.
	if !backup.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(backup, backupFinalizer) ||
			controllerutil.ContainsFinalizer(backup, legacyVeleroBackupFinalizer) {
			res, err := r.cleanupOnDelete(ctx, backup)
			if err != nil {
				logger.Error(err, "failed to clean up strategy-owned side state")
				return ctrl.Result{}, err
			}
			if res.Requeue || res.RequeueAfter > 0 {
				// Cleanup is still in progress (a delete Job has not
				// finished); keep the finalizer and requeue so no object is
				// orphaned.
				return res, nil
			}

			controllerutil.RemoveFinalizer(backup, backupFinalizer)
			controllerutil.RemoveFinalizer(backup, legacyVeleroBackupFinalizer)
			if err := r.Update(ctx, backup); err != nil {
				return ctrl.Result{}, err
			}
			logger.V(1).Info("removed finalizer and cleaned up side state", "backup", backup.Name)
		}
		return ctrl.Result{}, nil
	}

	// A Backup of a strategy that is not ours is only ever released, never
	// claimed.
	if drv, _ := r.owner(backup); drv.backup == nil {
		return ctrl.Result{}, nil
	}

	// Ensure finalizer is present
	if !controllerutil.ContainsFinalizer(backup, backupFinalizer) {
		controllerutil.AddFinalizer(backup, backupFinalizer)
		if err := r.Update(ctx, backup); err != nil {
			return ctrl.Result{}, err
		}
		logger.V(1).Info("added finalizer to Backup", "backup", backup.Name)
	}

	return ctrl.Result{}, nil
}

// owner returns the driver that cleans up behind a Backup, and whether this
// process runs it. The strategy reference on the Backup names it.
//
// The former single controller put its finalizer on every Backup, whatever
// its strategy, and ran the Velero cleanup for the ones it did not recognise:
// that cleanup is keyed on metadata only the Velero driver writes. Those
// Backups still have to be released, so the Velero driver takes the ones
// with Velero metadata and the base controller the rest, which own nothing.
func (r *BackupReconciler) owner(backup *backupsv1alpha1.Backup) (driver, bool) {
	ref := backup.Spec.StrategyRef
	// The single controller chose the cleanup by kind alone, so a Backup
	// whose reference lacks the group is still one of ours.
	if ref.APIGroup == nil || *ref.APIGroup == "" {
		ref.APIGroup = new(strategyv1alpha1.GroupVersion.Group)
	}
	if knownStrategy(ref.APIGroup, ref.Kind) {
		return enabledDriver(r.Kinds, ref.APIGroup, ref.Kind)
	}
	if backup.Spec.DriverMetadata[veleroBackupNameMetadataKey] != "" ||
		controllerutil.ContainsFinalizer(backup, legacyVeleroBackupFinalizer) {
		return drivers[strategyv1alpha1.VeleroStrategyKind], runsKind(r.Kinds, strategyv1alpha1.VeleroStrategyKind)
	}
	return driver{}, r.ReleaseUnattributed || r.Kinds == nil
}

// cleanupOnDelete has the Backup's driver release what it left behind. A
// non-zero Result asks the caller to keep the finalizer and requeue.
func (r *BackupReconciler) cleanupOnDelete(ctx context.Context, backup *backupsv1alpha1.Backup) (ctrl.Result, error) {
	drv, owned := r.owner(backup)
	if !owned || drv.cleanupBackup == nil {
		return ctrl.Result{}, nil
	}
	return drv.cleanupBackup(r, ctx, backup)
}

// cleanupVeleroBackup deletes the Velero backup and its data from storage
// by creating a Velero DeleteBackupRequest. A direct Delete of the
// backup.velero.io resource only removes the Kubernetes object; Velero's
// BSL sync will recreate it from the object store. The DeleteBackupRequest
// tells Velero to also purge the data, preventing resurrection.
func (r *BackupReconciler) cleanupVeleroBackup(ctx context.Context, backup *backupsv1alpha1.Backup) error {
	logger := log.FromContext(ctx)

	veleroBackupName, ok := backup.Spec.DriverMetadata[veleroBackupNameMetadataKey]
	if !ok || veleroBackupName == "" {
		logger.V(1).Info("no Velero backup name in driverMetadata, nothing to clean up")
		return nil
	}

	veleroBackupNamespace := backup.Spec.DriverMetadata[veleroBackupNamespaceMetadataKey]
	if veleroBackupNamespace == "" {
		veleroBackupNamespace = veleroNamespace
	}

	// Check if the Velero Backup still exists
	veleroBackup := &velerov1.Backup{}
	err := r.Get(ctx, types.NamespacedName{
		Namespace: veleroBackupNamespace,
		Name:      veleroBackupName,
	}, veleroBackup)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(1).Info("Velero backup already deleted", "name", veleroBackupName)
			return nil
		}
		return fmt.Errorf("failed to get Velero backup %s/%s: %w", veleroBackupNamespace, veleroBackupName, err)
	}

	req, err := requestVeleroBackupDeletion(ctx, r.Client, veleroBackupNamespace, veleroBackupName, true)
	if err != nil {
		return err
	}
	if req.created {
		logger.Info("created DeleteBackupRequest for Velero backup",
			"name", veleroBackupName, "namespace", veleroBackupNamespace)
	} else {
		logger.V(1).Info("deletion of Velero backup already requested", "backup", veleroBackupName)
	}
	return nil
}

// cleanupCNPGBackup deletes the postgresql.cnpg.io/Backup CR that the CNPG
// driver created for this Cozystack Backup. It does NOT purge the Barman
// archive in S3 - CNPG itself does not expose a "delete this archive"
// surface, and removing only the CR matches the operator's expectation that
// archive lifecycle is governed by spec.backup.retentionPolicy on the
// Cluster. Tenants who need point-in-time deletion must do it through the
// object store directly.
func (r *BackupReconciler) cleanupCNPGBackup(ctx context.Context, backup *backupsv1alpha1.Backup) error {
	logger := log.FromContext(ctx)

	cnpgBackupName, ok := backup.Spec.DriverMetadata[cnpgBackupNameKey]
	if !ok || cnpgBackupName == "" {
		logger.V(1).Info("no cnpg.io backup name in driverMetadata, nothing to clean up")
		return nil
	}

	cnpgBackup := &cnpgtypes.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: backup.Namespace,
			Name:      cnpgBackupName,
		},
	}
	if err := r.Delete(ctx, cnpgBackup); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete cnpg.io/Backup %s/%s: %w", backup.Namespace, cnpgBackupName, err)
	}
	logger.Info("deleted cnpg.io/Backup (or already absent)",
		"name", cnpgBackupName, "namespace", backup.Namespace)
	return nil
}

// SetupWithManager registers the BackupReconciler with the Manager.
func (r *BackupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	return ctrl.NewControllerManagedBy(mgr).
		For(&backupsv1alpha1.Backup{}).
		Complete(r)
}

// apiReader returns the uncached reader. Reconcilers built by hand in unit
// tests have none and fall back to their fake Client, which has no cache to
// bypass.
func (r *BackupReconciler) apiReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}
