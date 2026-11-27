package backupcontroller

import (
	"context"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	strategyv1alpha1 "github.com/cozystack/backup-strategies/api/strategy/v1alpha1"
	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

func newReconcilerScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := scheme.AddToScheme(s); err != nil {
		t.Fatalf("add clientgoscheme: %v", err)
	}
	if err := backupsv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add backupsv1alpha1: %v", err)
	}
	if err := strategyv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add strategyv1alpha1: %v", err)
	}
	if err := velerov1.AddToScheme(s); err != nil {
		t.Fatalf("add velerov1: %v", err)
	}
	return s
}

// hasFinalizer is a small wrapper so the assertions read naturally.
func hasFinalizer(haystack []string, needle string) bool {
	return slices.Contains(haystack, needle)
}

// -----------------------------------------------------------------------
// BackupReconciler
// -----------------------------------------------------------------------

// TestBackupReconciler_NotFoundIsNoop pins the early-exit path: when
// the reconciled Backup has been deleted, Reconcile must return an
// empty Result without error.
func TestBackupReconciler_NotFoundIsNoop(t *testing.T) {
	s := newReconcilerScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	res, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "tenant-foo", Name: "missing"},
	})
	if err != nil || res.RequeueAfter != 0 {
		t.Fatalf("expected (nil, empty Result), got (%v, %+v)", err, res)
	}
}

// TestBackupReconciler_AddsFinalizer pins finalizer-add: a fresh Backup
// of a strategy this controller runs must come back with the cleanup
// finalizer.
func TestBackupReconciler_AddsFinalizer(t *testing.T) {
	s := newReconcilerScheme(t)
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "harbor-snap", Namespace: "tenant-foo"},
		Spec: backupsv1alpha1.BackupSpec{
			StrategyRef: corev1.TypedLocalObjectReference{
				APIGroup: new(strategyv1alpha1.GroupVersion.Group), Kind: strategyv1alpha1.VeleroStrategyKind, Name: "velero",
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(backup).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := &backupsv1alpha1.Backup{}
	if err := c.Get(context.TODO(), types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"}, got); err != nil {
		t.Fatalf("get backup: %v", err)
	}
	if !hasFinalizer(got.Finalizers, backupFinalizer) {
		t.Errorf("expected finalizer %q, got %v", backupFinalizer, got.Finalizers)
	}
}

// TestBackupReconciler_FinalizerAlreadyPresentNoop pins idempotency: a
// Backup that already has the finalizer must not be patched again,
// and the function must return without error.
func TestBackupReconciler_FinalizerAlreadyPresentNoop(t *testing.T) {
	s := newReconcilerScheme(t)
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "harbor-snap",
			Namespace:  "tenant-foo",
			Finalizers: []string{backupFinalizer},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(backup).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestBackupReconciler_DeletionWithoutVeleroMetadata pins the deletion
// path when there is nothing to clean up in Velero — the finalizer is
// removed and no DeleteBackupRequest is ever created.
func TestBackupReconciler_DeletionWithoutVeleroMetadata(t *testing.T) {
	s := newReconcilerScheme(t)
	now := metav1.NewTime(time.Now())
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "harbor-snap",
			Namespace:         "tenant-foo",
			Finalizers:        []string{backupFinalizer},
			DeletionTimestamp: &now,
		},
		// No driverMetadata → cleanup skips Velero entirely.
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(backup).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	dbrList := &velerov1.DeleteBackupRequestList{}
	if err := c.List(context.TODO(), dbrList); err != nil {
		t.Fatalf("list DBR: %v", err)
	}
	if len(dbrList.Items) != 0 {
		t.Errorf("expected 0 DeleteBackupRequests, got %d", len(dbrList.Items))
	}
}

// TestBackupReconciler_DeletionWithExistingVeleroBackup pins the full
// cleanup path: a DeleteBackupRequest is created so Velero purges the
// backup data from the BSL, not just the kube object.
func TestBackupReconciler_DeletionWithExistingVeleroBackup(t *testing.T) {
	s := newReconcilerScheme(t)
	now := metav1.NewTime(time.Now())
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "harbor-snap",
			Namespace:         "tenant-foo",
			Finalizers:        []string{backupFinalizer},
			DeletionTimestamp: &now,
		},
		Spec: backupsv1alpha1.BackupSpec{
			DriverMetadata: map[string]string{
				veleroBackupNameMetadataKey:      "harbor-snap-velero",
				veleroBackupNamespaceMetadataKey: "cozy-velero",
			},
		},
	}
	veleroBackup := &velerov1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "harbor-snap-velero", Namespace: "cozy-velero"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(backup, veleroBackup).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	dbrList := &velerov1.DeleteBackupRequestList{}
	if err := c.List(context.TODO(), dbrList); err != nil {
		t.Fatalf("list DBR: %v", err)
	}
	if len(dbrList.Items) != 1 {
		t.Fatalf("expected exactly one DeleteBackupRequest, got %d", len(dbrList.Items))
	}
	if dbrList.Items[0].Spec.BackupName != "harbor-snap-velero" {
		t.Errorf("DBR.Spec.BackupName=%q, want harbor-snap-velero", dbrList.Items[0].Spec.BackupName)
	}
}

// TestBackupReconciler_DeletionVeleroBackupAlreadyGone pins resilience
// when the Velero Backup was already removed (e.g. cluster restore,
// manual cleanup): finalizer comes off without erroring.
func TestBackupReconciler_DeletionVeleroBackupAlreadyGone(t *testing.T) {
	s := newReconcilerScheme(t)
	now := metav1.NewTime(time.Now())
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "harbor-snap",
			Namespace:         "tenant-foo",
			Finalizers:        []string{backupFinalizer},
			DeletionTimestamp: &now,
		},
		Spec: backupsv1alpha1.BackupSpec{
			DriverMetadata: map[string]string{
				veleroBackupNameMetadataKey: "harbor-snap-velero",
			},
		},
	}
	// No velerov1.Backup pre-seeded → Get returns NotFound.
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(backup).Build()

	r := &BackupReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error on missing Velero backup: %v", err)
	}

	got := &backupsv1alpha1.Backup{}
	err := c.Get(context.TODO(), types.NamespacedName{Name: "harbor-snap", Namespace: "tenant-foo"}, got)
	if err == nil {
		// fake client retains objects with finalizers; check finalizer was removed
		if hasFinalizer(got.Finalizers, backupFinalizer) {
			t.Errorf("expected finalizer removed, still present: %v", got.Finalizers)
		}
	} else if !apierrors.IsNotFound(err) {
		t.Errorf("unexpected error: %v", err)
	}
}

// -----------------------------------------------------------------------
// BackupJobReconciler
// -----------------------------------------------------------------------

// TestBackupJobReconciler_NotFoundIsNoop pins the early-exit on missing
// BackupJob.
func TestBackupJobReconciler_NotFoundIsNoop(t *testing.T) {
	s := newReconcilerScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).Build()

	r := &BackupJobReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	res, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "tenant-foo", Name: "missing"},
	})
	if err != nil || res.RequeueAfter != 0 {
		t.Fatalf("expected (nil, empty Result), got (%v, %+v)", err, res)
	}
}

// TestBackupJobReconciler_MissingBackupClassIsTransient pins the resolve
// behaviour for a BackupJob referencing a BackupClass that does not exist: a
// transient bootstrap condition (the cozy-default BackupClass is gated on a
// populated BucketClaim status, so it legitimately does not exist for a
// window on a fresh install) rather than a hard error. The reconcile must
// requeue, NOT return a bare apiserver error that controller-runtime logs at
// Error level on every backoff cycle, and NOT write to a job it cannot
// attribute to itself; the core controller reports BackupClassNotFound.
//
// The no-APIGroup Kind=Harbor setup keeps the apps.cozystack.io
// normalization + missing-class lookup path covered, distinct from the
// Postgres/apps.cozystack.io case in
// TestReconcile_BackupClassNotFound_RequeuesWithoutWriting.
func TestBackupJobReconciler_MissingBackupClassIsTransient(t *testing.T) {
	job := &backupsv1alpha1.BackupJob{
		ObjectMeta: metav1.ObjectMeta{Name: "harbor-job", Namespace: "tenant-foo"},
		Spec: backupsv1alpha1.BackupJobSpec{
			BackupClassName: "missing-class",
			ApplicationRef: corev1.TypedLocalObjectReference{
				Kind: "Harbor",
				Name: "harbor",
			},
		},
	}
	c := newBackupJobTestClient(t, job)

	r := &BackupJobReconciler{Client: c, Recorder: record.NewFakeRecorder(8)}
	res, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "harbor-job", Namespace: "tenant-foo"},
	})
	if err != nil {
		t.Fatalf("missing BackupClass must be handled in-band, got error %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatalf("expected requeue for a missing BackupClass, got %+v", res)
	}

	got := &backupsv1alpha1.BackupJob{}
	if err := c.Get(context.TODO(), types.NamespacedName{Name: "harbor-job", Namespace: "tenant-foo"}, got); err != nil {
		t.Fatalf("get BackupJob: %v", err)
	}
	if !apiequality.Semantic.DeepEqual(got.Status, backupsv1alpha1.BackupJobStatus{}) {
		t.Fatalf("expected no status write, got %+v", got.Status)
	}
}

// -----------------------------------------------------------------------
// RestoreJobReconciler
// -----------------------------------------------------------------------

// TestRestoreJobReconciler_NotFoundIsNoop pins early-exit on missing
// RestoreJob.
func TestRestoreJobReconciler_NotFoundIsNoop(t *testing.T) {
	s := newReconcilerScheme(t)
	c := fake.NewClientBuilder().WithScheme(s).Build()

	r := &RestoreJobReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	res, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "tenant-foo", Name: "missing"},
	})
	if err != nil || res.RequeueAfter != 0 {
		t.Fatalf("expected (nil, empty Result), got (%v, %+v)", err, res)
	}
}

// TestRestoreJobReconciler_AddsFinalizer pins finalizer-add: a fresh
// RestoreJob comes back with the finalizer of the driver its Backup names.
func TestRestoreJobReconciler_AddsFinalizer(t *testing.T) {
	s := newReconcilerScheme(t)
	backup := &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "bk", Namespace: "tenant-foo"},
		Spec: backupsv1alpha1.BackupSpec{
			StrategyRef: corev1.TypedLocalObjectReference{
				APIGroup: new(strategyv1alpha1.GroupVersion.Group), Kind: strategyv1alpha1.VeleroStrategyKind, Name: "velero",
			},
		},
	}
	rj := &backupsv1alpha1.RestoreJob{
		ObjectMeta: metav1.ObjectMeta{Name: "rj", Namespace: "tenant-foo"},
		Spec: backupsv1alpha1.RestoreJobSpec{
			BackupRef: corev1.LocalObjectReference{Name: "bk"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(rj, backup).WithStatusSubresource(rj).Build()

	r := &RestoreJobReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "rj", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := &backupsv1alpha1.RestoreJob{}
	if err := c.Get(context.TODO(), types.NamespacedName{Name: "rj", Namespace: "tenant-foo"}, got); err != nil {
		t.Fatalf("get RestoreJob: %v", err)
	}
	want := restoreJobFinalizerFor(strategyv1alpha1.VeleroStrategyKind)
	if !hasFinalizer(got.Finalizers, want) {
		t.Errorf("expected finalizer %q, got %v", want, got.Finalizers)
	}
}

// TestRestoreJobReconciler_AlreadyCompletedIsSkipped pins the
// completed-phase short-circuit: once a RestoreJob is Succeeded or
// Failed the reconciler does not touch it again (no re-running, no
// status flapping).
func TestRestoreJobReconciler_AlreadyCompletedIsSkipped(t *testing.T) {
	cases := []backupsv1alpha1.RestoreJobPhase{
		backupsv1alpha1.RestoreJobPhaseSucceeded,
		backupsv1alpha1.RestoreJobPhaseFailed,
	}
	for _, phase := range cases {
		t.Run(string(phase), func(t *testing.T) {
			s := newReconcilerScheme(t)
			rj := &backupsv1alpha1.RestoreJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:       "rj",
					Namespace:  "tenant-foo",
					Finalizers: []string{restoreJobFinalizer},
				},
				Spec: backupsv1alpha1.RestoreJobSpec{
					BackupRef: corev1.LocalObjectReference{Name: "any"},
				},
				Status: backupsv1alpha1.RestoreJobStatus{Phase: phase},
			}
			c := fake.NewClientBuilder().WithScheme(s).WithObjects(rj).WithStatusSubresource(rj).Build()

			r := &RestoreJobReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
			if _, err := r.Reconcile(context.TODO(), ctrl.Request{
				NamespacedName: types.NamespacedName{Name: "rj", Namespace: "tenant-foo"},
			}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// No status changes — Phase remains the same.
			got := &backupsv1alpha1.RestoreJob{}
			if err := c.Get(context.TODO(), types.NamespacedName{Name: "rj", Namespace: "tenant-foo"}, got); err != nil {
				t.Fatalf("get: %v", err)
			}
			if got.Status.Phase != phase {
				t.Errorf("Status.Phase changed: was %s, now %s", phase, got.Status.Phase)
			}
		})
	}
}

// TestRestoreJobReconciler_MissingBackupMarksFailed pins the failure
// path when the Backup of a RestoreJob a driver has already claimed goes
// missing — RestoreJob status moves to Failed with a descriptive Message.
func TestRestoreJobReconciler_MissingBackupMarksFailed(t *testing.T) {
	s := newReconcilerScheme(t)
	rj := &backupsv1alpha1.RestoreJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "rj",
			Namespace:  "tenant-foo",
			Finalizers: []string{restoreJobFinalizerFor(strategyv1alpha1.VeleroStrategyKind)},
		},
		Spec: backupsv1alpha1.RestoreJobSpec{
			BackupRef: corev1.LocalObjectReference{Name: "missing-backup"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(rj).WithStatusSubresource(rj).Build()

	r := &RestoreJobReconciler{Client: c, Scheme: s, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.TODO(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "rj", Namespace: "tenant-foo"},
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := &backupsv1alpha1.RestoreJob{}
	if err := c.Get(context.TODO(), types.NamespacedName{Name: "rj", Namespace: "tenant-foo"}, got); err != nil {
		t.Fatalf("get RestoreJob: %v", err)
	}
	if got.Status.Phase != backupsv1alpha1.RestoreJobPhaseFailed {
		t.Errorf("expected Phase=Failed, got %s", got.Status.Phase)
	}
	if got.Status.Message == "" {
		t.Errorf("expected non-empty Status.Message describing the failure")
	}
}
