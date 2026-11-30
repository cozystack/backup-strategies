package backupcontroller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	strategyv1alpha1 "github.com/cozystack/backup-strategies/api/strategy/v1alpha1"
	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

// restoreJobFinalizer is the finalizer every RestoreJob carried while one
// controller ran every driver. A RestoreJob's driver is only known through
// the Backup it references, which can be deleted first, so each driver now
// puts its own finalizer on the jobs it claims and replaces this one where
// it finds it.
const restoreJobFinalizer = "backups.cozystack.io/cleanup"

// unattributedRestoreGrace is how long the base controller leaves the shared
// finalizer on a deleted RestoreJob whose driver cannot be told, so that the
// Velero driver, if it runs, reaps a stray Velero Restore first.
const unattributedRestoreGrace = time.Minute

func restoreJobFinalizerFor(kind string) string {
	return strategyv1alpha1.GroupVersion.Group + "/" + strings.ToLower(kind)
}

// RestoreJobReconciler reconciles RestoreJob objects.
// It routes RestoreJobs to strategy-specific handlers based on the strategy
// referenced in the Backup that the RestoreJob is restoring from.
type RestoreJobReconciler struct {
	// Kinds lists the strategy kinds this process runs; nil runs every
	// driver.
	Kinds []string
	// ReleaseUnattributed makes this process remove the shared finalizer
	// from a deleted RestoreJob that no driver can be found for. Exactly one
	// process, the base controller, sets it.
	ReleaseUnattributed bool

	client.Client
	dynamic.Interface
	meta.RESTMapper
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
	// Clientset reads Pod logs (the controller-runtime cache client cannot);
	// the CNPG restore driver uses it to read a bootstrap-recovery pod's log
	// and tell an unreachable point-in-time target apart from a transient
	// recovery-pod failure. Wired in SetupWithManager; nil-safe at call sites.
	Clientset kubernetes.Interface
	// readPodLog is the seam the CNPG restore driver reads a recovery pod's log
	// through. Defaults to readPodContainerLog (which uses Clientset); tests
	// inject a stub so the log-classification path - including the Forbidden
	// (missing pods/log RBAC) branch - is unit-testable without a live cluster.
	readPodLog        func(ctx context.Context, namespace, podName, container string) (string, error)
	CredentialsConfig BackupCredentialsConfig
	// APIReader is the manager's uncached reader. Reconcile re-reads the
	// RestoreJob through it before dispatching to a driver, the
	// keepOriginalPVC rename reads back objects it has just written, which
	// the cache may not have seen yet, and the concurrent-restore gate must
	// see a peer's StartedAt before the cache does. Wired in
	// SetupWithManager.
	APIReader client.Reader

	// newS3ObjectLister overrides the S3 client used to check that a
	// backup's object still exists; nil means a real minio client. Set by
	// unit tests.
	newS3ObjectLister func(conn s3Connection) (s3ObjectLister, error)
}

func (r *RestoreJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	logger.Info("reconciling RestoreJob", "namespace", req.Namespace, "name", req.Name)

	restoreJob := &backupsv1alpha1.RestoreJob{}
	err := r.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.Name}, restoreJob)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.V(1).Info("RestoreJob not found, skipping")
			return ctrl.Result{}, nil
		}
		logger.Error(err, "failed to get RestoreJob")
		return ctrl.Result{}, err
	}

	if !restoreJob.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, restoreJob)
	}

	// Only the Backup says which driver a restore belongs to.
	backup := &backupsv1alpha1.Backup{}
	backupKey := types.NamespacedName{Namespace: req.Namespace, Name: restoreJob.Spec.BackupRef.Name}
	if err := r.Get(ctx, backupKey, backup); err != nil {
		if !r.claimed(restoreJob) {
			// Not attributable to any driver: the core controller's
			// dispatcher fails a RestoreJob whose Backup does not exist.
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		if restoreJobFinished(restoreJob) {
			return ctrl.Result{}, nil
		}
		return r.markRestoreJobFailed(ctx, restoreJob, fmt.Sprintf("failed to get Backup: %v", err))
	}

	drv, ok := enabledDriver(r.Kinds, backup.Spec.StrategyRef.APIGroup, backup.Spec.StrategyRef.Kind)
	if !ok {
		logger.V(1).Info("RestoreJob restores a Backup of a strategy this process has no driver for, skipping",
			"restorejob", restoreJob.Name, "strategyRef", backup.Spec.StrategyRef)
		return ctrl.Result{}, nil
	}

	finalizer := restoreJobFinalizerFor(backup.Spec.StrategyRef.Kind)
	if !controllerutil.ContainsFinalizer(restoreJob, finalizer) || controllerutil.ContainsFinalizer(restoreJob, restoreJobFinalizer) {
		controllerutil.AddFinalizer(restoreJob, finalizer)
		controllerutil.RemoveFinalizer(restoreJob, restoreJobFinalizer)
		if err := r.Update(ctx, restoreJob); err != nil {
			return ctrl.Result{}, err
		}
	}

	if restoreJobFinished(restoreJob) {
		logger.V(1).Info("RestoreJob already completed, skipping", "phase", restoreJob.Status.Phase)
		return ctrl.Result{}, nil
	}

	// Re-read past the cache for the reason BackupJobReconciler.Reconcile
	// gives. Here the step retried for a job already over can be destructive:
	// halting the VM, renaming its PVCs, deleting the Postgres cluster.
	if err := r.apiReader().Get(ctx, req.NamespacedName, restoreJob); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "failed to re-read RestoreJob")
		return ctrl.Result{}, err
	}
	if restoreJobFinished(restoreJob) {
		logger.V(1).Info("RestoreJob terminal on the apiserver ahead of the cache, skipping", "phase", restoreJob.Status.Phase)
		return ctrl.Result{}, nil
	}

	// Only a job that has not started yet is refused, so a restore already
	// rewriting the application is never failed by one created after it.
	if !restoreJobStarted(restoreJob) {
		ahead, err := restoreAhead(ctx, r.apiReader(), r.Client, restoreJob)
		if err != nil {
			return ctrl.Result{}, err
		}
		if ahead != "" {
			return r.markRestoreJobFailedReason(ctx, restoreJob, ConditionReasonConcurrentRestore, fmt.Sprintf(
				"RestoreJob %s is already restoring the same application; wait for it to finish, then create a new RestoreJob", ahead))
		}
	}

	// Step 3: Project the platform-managed S3 credentials into the tenant
	// namespace so default Strategy CRs (re-rendered at restore time) can
	// reference a deterministic Secret name. Idempotent / no-op when
	// projection is not configured. Transient errors requeue; terminal
	// misconfig (target owned by someone else, source malformed) is
	// surfaced as Failed.
	if err := ProjectBackupCredentials(ctx, r.Client, r.CredentialsConfig, restoreJob.Namespace); err != nil {
		return r.handleProjectionError(ctx, restoreJob, err)
	}

	logger.Info("processing RestoreJob", "restorejob", restoreJob.Name, "backup", backup.Name, "strategyKind", backup.Spec.StrategyRef.Kind)
	return drv.restore(r, ctx, restoreJob, backup)
}

func restoreJobFinished(rj *backupsv1alpha1.RestoreJob) bool {
	return rj.Status.Phase == backupsv1alpha1.RestoreJobPhaseSucceeded ||
		rj.Status.Phase == backupsv1alpha1.RestoreJobPhaseFailed
}

// claimed reports whether a driver of this process has put its finalizer on
// the RestoreJob.
func (r *RestoreJobReconciler) claimed(rj *backupsv1alpha1.RestoreJob) bool {
	for kind := range drivers {
		if runsKind(r.Kinds, kind) && controllerutil.ContainsFinalizer(rj, restoreJobFinalizerFor(kind)) {
			return true
		}
	}
	return false
}

// reconcileDelete releases a deleted RestoreJob: each driver of this process
// cleans up behind its own finalizer, and the shared finalizer of the former
// single controller is resolved through the Backup. Cleanup is best-effort
// and never holds the deletion back, as before.
func (r *RestoreJobReconciler) reconcileDelete(ctx context.Context, rj *backupsv1alpha1.RestoreJob) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	changed := false
	var result ctrl.Result

	for kind, drv := range drivers {
		finalizer := restoreJobFinalizerFor(kind)
		if !runsKind(r.Kinds, kind) || !controllerutil.ContainsFinalizer(rj, finalizer) {
			continue
		}
		if drv.cleanupRestore != nil {
			drv.cleanupRestore(r, ctx, rj)
		}
		controllerutil.RemoveFinalizer(rj, finalizer)
		changed = true
	}

	if controllerutil.ContainsFinalizer(rj, restoreJobFinalizer) {
		release := false
		backup := &backupsv1alpha1.Backup{}
		err := r.Get(ctx, types.NamespacedName{Namespace: rj.Namespace, Name: rj.Spec.BackupRef.Name}, backup)
		switch {
		case err == nil && knownStrategy(backup.Spec.StrategyRef.APIGroup, backup.Spec.StrategyRef.Kind):
			if drv, ok := enabledDriver(r.Kinds, backup.Spec.StrategyRef.APIGroup, backup.Spec.StrategyRef.Kind); ok {
				if drv.cleanupRestore != nil {
					drv.cleanupRestore(r, ctx, rj)
				}
				release = true
			}
		case runsKind(r.Kinds, strategyv1alpha1.VeleroStrategyKind):
			// The Backup is gone, unreadable or of a strategy no driver here
			// knows, so the job cannot be attributed. Only a Velero restore
			// leaves anything behind; reap it if it is there, quietly, since
			// this may not be a Velero job at all.
			logger.V(1).Info("RestoreJob cannot be attributed to a driver; attempting best-effort Velero cleanup", "restoreJob", rj.Name)
			r.cleanupStrayVeleroRestore(ctx, rj)
			release = true
		case r.ReleaseUnattributed:
			if wait := time.Until(rj.DeletionTimestamp.Add(unattributedRestoreGrace)); wait > 0 {
				result.RequeueAfter = wait
			} else {
				release = true
			}
		}
		if release {
			controllerutil.RemoveFinalizer(rj, restoreJobFinalizer)
			changed = true
		}
	}

	if changed {
		if err := r.Update(ctx, rj); err != nil {
			return ctrl.Result{}, err
		}
		logger.V(1).Info("removed finalizer and cleaned up strategy-owned side state", "restoreJob", rj.Name)
	}
	return result, nil
}

// SetupWithManager registers our controller with the Manager and sets up watches.
func (r *RestoreJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.APIReader = mgr.GetAPIReader()
	cfg := mgr.GetConfig()
	var err error
	if r.Interface, err = dynamic.NewForConfig(cfg); err != nil {
		return err
	}
	if r.Clientset, err = kubernetes.NewForConfig(cfg); err != nil {
		return err
	}
	var h *http.Client
	if h, err = rest.HTTPClientFor(cfg); err != nil {
		return err
	}
	if r.RESTMapper, err = apiutil.NewDynamicRESTMapper(cfg, h); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&backupsv1alpha1.RestoreJob{}).
		// One worker: restoreAhead lets exactly one of two concurrent restores
		// through only because a peer's StartedAt, written by an earlier
		// reconcile, is already on the API server when the next one reads.
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Complete(r)
}

// apiReader returns the uncached reader. Reconcilers built by hand in unit
// tests have none and fall back to their fake Client, which has no cache to
// bypass.
func (r *RestoreJobReconciler) apiReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// handleProjectionError classifies a credentials-projection error as
// transient (requeue with Ready=False/CredentialsProjectionPending) or
// terminal (markRestoreJobFailed). Mirrors the BackupJob variant — both
// rely on IsTransient + CredentialsProjectionRequeue so a single source
// of truth governs the backoff and the transient-vs-terminal split.
func (r *RestoreJobReconciler) handleProjectionError(ctx context.Context, rj *backupsv1alpha1.RestoreJob, err error) (ctrl.Result, error) {
	logger := getLogger(ctx)
	credentialsProjectionFailures.WithLabelValues(rj.Namespace, classifyReason(err)).Inc()
	if IsTransient(err) {
		meta.SetStatusCondition(&rj.Status.Conditions, metav1.Condition{
			Type:    "Ready",
			Status:  metav1.ConditionFalse,
			Reason:  "CredentialsProjectionPending",
			Message: err.Error(),
		})
		if updateErr := r.Status().Update(ctx, rj); updateErr != nil {
			logger.Error(updateErr, "failed to update RestoreJob status to projection-pending")
		}
		logger.Info("restore credentials projection transient failure; requeueing", "message", err.Error())
		return ctrl.Result{RequeueAfter: CredentialsProjectionRequeue}, nil
	}
	return r.markRestoreJobFailed(ctx, rj, fmt.Sprintf("failed to project backup credentials: %v", err))
}

// markRestoreJobFailed updates the RestoreJob status to Failed with the given message.
//
// Coupling note: a failure that fires before reconcileCNPG's StartedAt block
// has set restoreJob.Status.StartedAt leaves StartedAt nil. The CNPG path's
// deadline gates (cnpgWALArchiveDeadline, options.effectiveRestoreDeadline)
// only fire once StartedAt is set, so an early-failure retry that gets all
// the way through to the StartedAt block restarts the deadline budget from
// the retry's StartedAt - intentional, since retries are user-driven and a
// fresh budget is what users expect after correcting the cause of the
// previous failure.
func (r *RestoreJobReconciler) markRestoreJobFailed(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob, message string) (ctrl.Result, error) {
	return r.markRestoreJobFailedReason(ctx, restoreJob, "RestoreFailed", message)
}

// markRestoreJobFailedReason is markRestoreJobFailed with a caller-chosen
// Ready-condition Reason so a driver can distinguish failure classes a tenant
// acts on differently (e.g. RecoveryTargetUnreachable, which points at the
// recoverable window rather than at the controller).
func (r *RestoreJobReconciler) markRestoreJobFailedReason(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob, reason, message string) (ctrl.Result, error) {
	logger := getLogger(ctx)
	now := metav1.Now()
	restoreJob.Status.CompletedAt = &now
	restoreJob.Status.Phase = backupsv1alpha1.RestoreJobPhaseFailed
	restoreJob.Status.Message = message

	// SetStatusCondition keeps Conditions matching the +listType=map +listMapKey=type
	// CRD contract: a previously-set Ready condition (e.g. from a transient
	// retry path that flipped through ConditionFalse with a different
	// Reason) is updated in-place rather than appended, and LastTransitionTime
	// is preserved unless Status changes.
	meta.SetStatusCondition(&restoreJob.Status.Conditions, metav1.Condition{
		Type:    "Ready",
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: message,
	})

	if err := r.Status().Update(ctx, restoreJob); err != nil {
		logger.Error(err, "failed to update RestoreJob status to Failed")
		return ctrl.Result{}, err
	}
	logger.Debug("RestoreJob failed", "message", message)
	return ctrl.Result{}, nil
}

// requeueRestoreStrategyNotReady mirrors BackupJobReconciler.requeueStrategyNotReady
// for the restore path. Surfaces a transient Ready=False/StrategyNotReady
// when the Strategy CR referenced by Backup.spec.strategyRef.name is
// not (yet) present — same bootstrap-window self-heal contract as the
// backup path, and the same StrategyNotReadyDeadline bound so a permanently
// missing strategy fails closed instead of requeuing forever.
func (r *RestoreJobReconciler) requeueRestoreStrategyNotReady(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob, strategyName string) (ctrl.Result, error) {
	logger := getLogger(ctx)
	if strategyNotReadyDeadlineExceeded(restoreJob.Status.StartedAt) {
		return r.markRestoreJobFailed(ctx, restoreJob, fmt.Sprintf(
			"Strategy %q referenced by Backup was not provisioned within %s; check the strategyRef name or the platform backup-storage bootstrap",
			strategyName, StrategyNotReadyDeadline))
	}
	meta.SetStatusCondition(&restoreJob.Status.Conditions, metav1.Condition{
		Type:    "Ready",
		Status:  metav1.ConditionFalse,
		Reason:  "StrategyNotReady",
		Message: fmt.Sprintf("Strategy %q referenced by Backup is not yet provisioned; the platform may still be initialising backup storage", strategyName),
	})
	if updateErr := r.Status().Update(ctx, restoreJob); updateErr != nil {
		logger.Error(updateErr, "failed to update RestoreJob status to StrategyNotReady")
	}
	return ctrl.Result{RequeueAfter: CredentialsProjectionRequeue}, nil
}

// cleanupResourceModifierConfigMaps deletes resource modifier ConfigMaps owned
// by this RestoreJob. Called on completion (success or failure) to avoid leaking
// ConfigMaps in cozy-velero when RestoreJobs are not immediately deleted.
func (r *RestoreJobReconciler) cleanupResourceModifierConfigMaps(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob) {
	logger := log.FromContext(ctx)
	opts := []client.DeleteAllOfOption{
		client.InNamespace(veleroNamespace),
		client.MatchingLabels{
			backupsv1alpha1.OwningJobNameLabel:      restoreJob.Name,
			backupsv1alpha1.OwningJobNamespaceLabel: restoreJob.Namespace,
		},
	}
	if err := r.DeleteAllOf(ctx, &corev1.ConfigMap{}, opts...); err != nil {
		logger.Error(err, "failed to clean up resourceModifiers ConfigMap(s)")
	}
}

// cleanupVeleroRestore deletes all Velero Restores and resourceModifier
// ConfigMaps owned by this RestoreJob (identified by labels). Used on the
// known-Velero path, so a failed Restore delete is surfaced as a
// CleanupFailed event.
func (r *RestoreJobReconciler) cleanupVeleroRestore(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob) {
	r.deleteVeleroRestoreArtifacts(ctx, restoreJob, true)
}

// cleanupStrayVeleroRestore is the speculative variant used when we cannot
// positively identify the RestoreJob as Velero (Backup unreadable, or a
// readable Backup with an unrecognised strategy kind). It acts only when a
// labelled Velero Restore actually exists, so on a cluster without the
// Velero CRDs — a supported configuration, see values.yaml velero.bslEnabled
// — the List fails and we skip silently. It never emits a CleanupFailed
// event, because the RestoreJob may not be a Velero job at all.
func (r *RestoreJobReconciler) cleanupStrayVeleroRestore(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob) {
	logger := log.FromContext(ctx)
	list := &velerov1.RestoreList{}
	if err := r.List(ctx, list,
		client.InNamespace(veleroNamespace),
		client.MatchingLabels{
			backupsv1alpha1.OwningJobNameLabel:      restoreJob.Name,
			backupsv1alpha1.OwningJobNamespaceLabel: restoreJob.Namespace,
		},
	); err != nil {
		logger.V(1).Info("skipping speculative Velero cleanup (Velero absent or List failed)",
			"restoreJob", restoreJob.Name, "reason", err.Error())
		return
	}
	if len(list.Items) == 0 {
		return
	}
	// A stray labelled Velero Restore exists — this RestoreJob was a Velero
	// job after all. Reap it (and the resourceModifiers ConfigMaps), still
	// best-effort and event-free.
	r.deleteVeleroRestoreArtifacts(ctx, restoreJob, false)
}

// deleteVeleroRestoreArtifacts deletes the Velero Restores and
// resourceModifier ConfigMaps owned by this RestoreJob. When emitEvent is
// true a failed Restore delete is surfaced as a CleanupFailed Warning;
// speculative callers pass false to stay quiet.
func (r *RestoreJobReconciler) deleteVeleroRestoreArtifacts(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob, emitEvent bool) {
	logger := log.FromContext(ctx)
	opts := []client.DeleteAllOfOption{
		client.InNamespace(veleroNamespace),
		client.MatchingLabels{
			backupsv1alpha1.OwningJobNameLabel:      restoreJob.Name,
			backupsv1alpha1.OwningJobNamespaceLabel: restoreJob.Namespace,
		},
	}

	if err := r.DeleteAllOf(ctx, &velerov1.Restore{}, opts...); err != nil {
		logger.Error(err, "failed to delete Velero Restore(s)")
		if emitEvent {
			r.Recorder.Event(restoreJob, corev1.EventTypeWarning, "CleanupFailed",
				fmt.Sprintf("Failed to delete Velero Restore: %v", err))
		}
	}

	if err := r.DeleteAllOf(ctx, &corev1.ConfigMap{}, opts...); err != nil {
		logger.Error(err, "failed to delete resourceModifiers ConfigMap(s)")
	}
}

// setHelmReleaseSuspended sets spec.suspend on a HelmRelease to suspend. A
// HelmRelease that does not exist is left alone. Idempotent.
func (r *RestoreJobReconciler) setHelmReleaseSuspended(ctx context.Context, namespace, name string, suspend bool) error {
	hr, err := r.Resource(helmReleaseGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get HelmRelease %s/%s: %w", namespace, name, err)
	}
	current, _, _ := unstructured.NestedBool(hr.Object, "spec", "suspend")
	if current == suspend {
		return nil
	}
	if err := unstructured.SetNestedField(hr.Object, suspend, "spec", "suspend"); err != nil {
		return fmt.Errorf("set spec.suspend on HelmRelease %s/%s: %w", namespace, name, err)
	}
	if _, err := r.Resource(helmReleaseGVR).Namespace(namespace).Update(ctx, hr, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update HelmRelease %s/%s: %w", namespace, name, err)
	}
	return nil
}
