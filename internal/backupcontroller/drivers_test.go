// SPDX-License-Identifier: Apache-2.0
package backupcontroller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	strategyv1alpha1 "github.com/cozystack/backup-strategies/api/strategy/v1alpha1"
	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	velerov1 "github.com/vmware-tanzu/velero/pkg/apis/velero/v1"
)

const (
	driversNS = "tenant-acme"

	kindJob        = strategyv1alpha1.JobStrategyKind
	kindVelero     = strategyv1alpha1.VeleroStrategyKind
	kindKubernetes = strategyv1alpha1.KubernetesStrategyKind
)

// TestStrategyKinds lists the kinds by hand: a driver dropped from the table
// would otherwise go unnoticed, since every other test selects kinds from it.
func TestStrategyKinds(t *testing.T) {
	want := []string{
		strategyv1alpha1.AltinityStrategyKind,
		strategyv1alpha1.CNPGStrategyKind,
		strategyv1alpha1.EtcdStrategyKind,
		strategyv1alpha1.FoundationDBStrategyKind,
		strategyv1alpha1.JobStrategyKind,
		strategyv1alpha1.KafkaStrategyKind,
		strategyv1alpha1.KubernetesStrategyKind,
		strategyv1alpha1.MariaDBStrategyKind,
		strategyv1alpha1.MongoDBStrategyKind,
		strategyv1alpha1.RabbitmqStrategyKind,
		strategyv1alpha1.RedisStrategyKind,
		strategyv1alpha1.SnapshotStrategyKind,
		strategyv1alpha1.VeleroStrategyKind,
	}
	slices.Sort(want)
	if got := StrategyKinds(); !slices.Equal(got, want) {
		t.Fatalf("StrategyKinds() = %v, want %v", got, want)
	}
}

func TestParseStrategyKinds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		csv     string
		want    []string
		wantErr string
	}{
		{name: "a list is sorted", csv: "Velero,Job", want: []string{kindJob, kindVelero}},
		{name: "spaces around a kind are ignored", csv: " Velero , Job ", want: []string{kindJob, kindVelero}},
		{name: "empty selects every driver", csv: "", want: StrategyKinds()},
		{name: "blank selects every driver", csv: "  ", want: StrategyKinds()},
		{name: "duplicates collapse", csv: "Job,Velero,Job", want: []string{kindJob, kindVelero}},
		{name: "an unknown kind is an error", csv: "Job,MadeUpKind", wantErr: `"MadeUpKind"`},
		{name: "kinds are case-sensitive", csv: "job", wantErr: `"job"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseStrategyKinds(tc.csv)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseStrategyKinds(%q) = %v, %v; want an error naming %s", tc.csv, got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseStrategyKinds(%q): %v", tc.csv, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ParseStrategyKinds(%q) = %v, want %v", tc.csv, got, tc.want)
			}
		})
	}
}

func driversScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = scheme.AddToScheme(s)
	_ = backupsv1alpha1.AddToScheme(s)
	_ = strategyv1alpha1.AddToScheme(s)
	_ = velerov1.AddToScheme(s)
	return s
}

func driversClient(objs ...client.Object) client.Client {
	return clientfake.NewClientBuilder().
		WithScheme(driversScheme()).
		WithObjects(objs...).
		WithStatusSubresource(&backupsv1alpha1.BackupJob{}, &backupsv1alpha1.RestoreJob{}).
		Build()
}

func strategyRef(group, kind string) corev1.TypedLocalObjectReference {
	ref := corev1.TypedLocalObjectReference{Kind: kind, Name: "s"}
	if group != "" {
		ref.APIGroup = &group
	}
	return ref
}

func ownStrategyRef(kind string) corev1.TypedLocalObjectReference {
	return strategyRef(strategyv1alpha1.GroupVersion.Group, kind)
}

// driversClass binds Postgres to the given strategy.
func driversClass(ref corev1.TypedLocalObjectReference) *backupsv1alpha1.BackupClass {
	return &backupsv1alpha1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: "class"},
		Spec: backupsv1alpha1.BackupClassSpec{
			Strategies: []backupsv1alpha1.BackupClassStrategy{{
				Application: backupsv1alpha1.ApplicationSelector{APIGroup: new("apps.cozystack.io"), Kind: "Postgres"},
				StrategyRef: ref,
			}},
		},
	}
}

func driversBackupJob(appKind string) *backupsv1alpha1.BackupJob {
	return &backupsv1alpha1.BackupJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: driversNS, Name: "bj"},
		Spec: backupsv1alpha1.BackupJobSpec{
			BackupClassName: "class",
			ApplicationRef:  corev1.TypedLocalObjectReference{APIGroup: new("apps.cozystack.io"), Kind: appKind, Name: "app"},
		},
	}
}

func credentialsProjected(t *testing.T, c client.Client) bool {
	t.Helper()
	err := c.Get(context.Background(), client.ObjectKey{Namespace: driversNS, Name: defaultCfg().TargetSecretName}, &corev1.Secret{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("get projected Secret: %v", err)
	}
	return err == nil
}

// Two processes see every BackupJob. The one that runs the resolved kind
// starts the run; the other must not leave a trace, or the two would fight
// over the status and both project credentials.
func TestBackupJobReconcile_OnlyTheProcessRunningTheKindActs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kinds    []string
		wantActs bool
	}{
		{name: "the process running the kind", kinds: []string{kindJob}, wantActs: true},
		{name: "a process running several kinds, this one among them", kinds: []string{kindJob, kindVelero}, wantActs: true},
		{name: "every driver", kinds: nil, wantActs: true},
		{name: "a process running another kind", kinds: []string{kindVelero}},
		{name: "a process running no driver", kinds: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bj := driversBackupJob("Postgres")
			c := driversClient(bj, driversClass(ownStrategyRef(kindJob)), flatSourceSecret())
			before := &backupsv1alpha1.BackupJob{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(bj), before); err != nil {
				t.Fatalf("get BackupJob: %v", err)
			}

			r := &BackupJobReconciler{Kinds: tc.kinds, Client: c, CredentialsConfig: defaultCfg(), Recorder: record.NewFakeRecorder(8)}
			res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(bj)})
			if err != nil {
				t.Fatalf("Reconcile: %v", err)
			}

			after := &backupsv1alpha1.BackupJob{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(bj), after); err != nil {
				t.Fatalf("get BackupJob: %v", err)
			}
			if tc.wantActs {
				if after.Status.StartedAt == nil || after.Status.Phase != backupsv1alpha1.BackupJobPhaseRunning {
					t.Errorf("status = %+v, want the run started", after.Status)
				}
				if !credentialsProjected(t, c) {
					t.Errorf("credentials were not projected into the job's namespace")
				}
				return
			}
			if res != (reconcile.Result{}) {
				t.Errorf("result = %+v, want empty", res)
			}
			if !apiequality.Semantic.DeepEqual(before, after) {
				t.Errorf("BackupJob changed:\nbefore %+v\nafter  %+v", before, after)
			}
			if credentialsProjected(t, c) {
				t.Errorf("credentials were projected for a job of another process")
			}
		})
	}
}

// A job no driver can call its own is the core controller's to report. Every
// driver process sees it, so a write from any of them is a write from all.
func TestBackupJobReconcile_UnattributedJobIsNotWritten(t *testing.T) {
	for _, tc := range []struct {
		name        string
		class       *backupsv1alpha1.BackupClass
		appKind     string
		wantRequeue time.Duration
	}{
		{name: "the class does not exist", appKind: "Postgres", wantRequeue: CredentialsProjectionRequeue},
		{name: "the class binds no strategy to the application", class: driversClass(ownStrategyRef(kindJob)), appKind: "Harbor"},
		{name: "a kind of the group that has no driver", class: driversClass(ownStrategyRef("MadeUpKind")), appKind: "Postgres"},
		{name: "a known kind name in a foreign group", class: driversClass(strategyRef("third-party.example.com", kindJob)), appKind: "Postgres"},
		{name: "a known kind name without a group", class: driversClass(strategyRef("", kindJob)), appKind: "Postgres"},
	} {
		for _, kinds := range [][]string{nil, {kindJob}} {
			name := tc.name + "/every driver"
			if kinds != nil {
				name = tc.name + "/a subset"
			}
			t.Run(name, func(t *testing.T) {
				bj := driversBackupJob(tc.appKind)
				objs := []client.Object{bj, flatSourceSecret()}
				if tc.class != nil {
					objs = append(objs, tc.class)
				}
				c := driversClient(objs...)
				before := &backupsv1alpha1.BackupJob{}
				if err := c.Get(context.Background(), client.ObjectKeyFromObject(bj), before); err != nil {
					t.Fatalf("get BackupJob: %v", err)
				}

				r := &BackupJobReconciler{Kinds: kinds, Client: c, CredentialsConfig: defaultCfg(), Recorder: record.NewFakeRecorder(8)}
				res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(bj)})
				if err != nil {
					t.Fatalf("Reconcile: %v", err)
				}
				if res != (reconcile.Result{RequeueAfter: tc.wantRequeue}) {
					t.Errorf("result = %+v, want RequeueAfter %s and nothing else", res, tc.wantRequeue)
				}

				after := &backupsv1alpha1.BackupJob{}
				if err := c.Get(context.Background(), client.ObjectKeyFromObject(bj), after); err != nil {
					t.Fatalf("get BackupJob: %v", err)
				}
				if !apiequality.Semantic.DeepEqual(before, after) {
					t.Errorf("BackupJob changed:\nbefore %+v\nafter  %+v", before, after)
				}
				if credentialsProjected(t, c) {
					t.Errorf("credentials were projected for a job that belongs to no driver")
				}
			})
		}
	}
}

// A Failed job's leftovers are swept by the driver its class names. When the
// class no longer resolves, only the Velero driver can still find its own by
// the job's labels.
func TestBackupJobReconcile_FailedJobSweepFollowsTheDriver(t *testing.T) {
	for _, tc := range []struct {
		name       string
		class      *backupsv1alpha1.BackupClass
		kinds      []string
		wantSweeps bool
	}{
		{name: "class gone, Velero process", kinds: []string{kindVelero}, wantSweeps: true},
		{name: "class gone, every driver", kinds: nil, wantSweeps: true},
		{name: "class gone, process without Velero", kinds: []string{kindJob, kindKubernetes}},
		{name: "Velero class, Velero process", class: driversClass(ownStrategyRef(kindVelero)), kinds: []string{kindVelero}, wantSweeps: true},
		{name: "Velero class, another process", class: driversClass(ownStrategyRef(kindVelero)), kinds: []string{kindKubernetes}},
		{name: "Kubernetes class, Kubernetes process", class: driversClass(ownStrategyRef(kindKubernetes)), kinds: []string{kindKubernetes}, wantSweeps: true},
		{name: "Kubernetes class, Velero process", class: driversClass(ownStrategyRef(kindKubernetes)), kinds: []string{kindVelero}},
		{name: "class of a driver that leaves nothing to sweep", class: driversClass(ownStrategyRef(kindJob)), kinds: nil},
		{name: "class of an unknown strategy", class: driversClass(strategyRef("third-party.example.com", "Custom")), kinds: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bj := veleroCleanupJob(backupsv1alpha1.BackupJobPhaseFailed)
			bj.Spec = driversBackupJob("Postgres").Spec
			objs := []client.Object{bj, ownedVeleroBackup(failedVeleroBackup, velerov1.BackupPhaseFailed)}
			if tc.class != nil {
				objs = append(objs, tc.class)
			}
			r, c := newVeleroCleanupReconciler(t, objs...)
			r.Kinds = tc.kinds

			reconcileCleanupJob(t, r)

			if got := len(listDeleteBackupRequests(t, c)); (got > 0) != tc.wantSweeps {
				t.Errorf("got %d DeleteBackupRequests, want a sweep: %v", got, tc.wantSweeps)
			}
		})
	}
}

func driversBackup(ref corev1.TypedLocalObjectReference) *backupsv1alpha1.Backup {
	return &backupsv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Namespace: driversNS, Name: "bk"},
		Spec: backupsv1alpha1.BackupSpec{
			ApplicationRef: corev1.TypedLocalObjectReference{APIGroup: new("apps.cozystack.io"), Kind: "Postgres", Name: "app"},
			StrategyRef:    ref,
		},
	}
}

func driversRestoreJob(finalizers ...string) *backupsv1alpha1.RestoreJob {
	return &backupsv1alpha1.RestoreJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: driversNS, Name: "rj", Finalizers: finalizers},
		Spec:       backupsv1alpha1.RestoreJobSpec{BackupRef: corev1.LocalObjectReference{Name: "bk"}},
	}
}

func TestRestoreJobReconcile_Claim(t *testing.T) {
	jobFinalizer := restoreJobFinalizerFor(kindJob)
	veleroFinalizer := restoreJobFinalizerFor(kindVelero)
	if jobFinalizer != "strategy.backups.cozystack.io/job" {
		t.Fatalf("restoreJobFinalizerFor(%q) = %q", kindJob, jobFinalizer)
	}

	for _, tc := range []struct {
		name       string
		kinds      []string
		finalizers []string
		// nil leaves the RestoreJob pointing at a Backup that does not exist.
		backup *backupsv1alpha1.Backup

		// untouched expects the object exactly as seeded; the other
		// expectations are then ignored.
		untouched      bool
		wantFinalizers []string
		wantPhase      backupsv1alpha1.RestoreJobPhase
		wantMessage    string
	}{
		{
			name:           "a fresh job is claimed with the driver's own finalizer",
			kinds:          []string{kindJob},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{jobFinalizer},
			wantPhase:      backupsv1alpha1.RestoreJobPhaseRunning,
		},
		{
			name:           "the claim replaces the shared finalizer",
			kinds:          []string{kindJob},
			finalizers:     []string{restoreJobFinalizer},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{jobFinalizer},
			wantPhase:      backupsv1alpha1.RestoreJobPhaseRunning,
		},
		{
			name:           "the shared finalizer is dropped from a job already claimed",
			kinds:          []string{kindJob},
			finalizers:     []string{jobFinalizer, restoreJobFinalizer},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{jobFinalizer},
			wantPhase:      backupsv1alpha1.RestoreJobPhaseRunning,
		},
		{
			name:           "every driver",
			kinds:          nil,
			finalizers:     []string{restoreJobFinalizer},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{jobFinalizer},
			wantPhase:      backupsv1alpha1.RestoreJobPhaseRunning,
		},
		{
			name:      "a process running another kind adds nothing",
			kinds:     []string{kindVelero},
			backup:    driversBackup(ownStrategyRef(kindJob)),
			untouched: true,
		},
		{
			name:       "a process running another kind keeps the shared finalizer",
			kinds:      []string{kindVelero},
			finalizers: []string{restoreJobFinalizer},
			backup:     driversBackup(ownStrategyRef(kindJob)),
			untouched:  true,
		},
		{
			name:      "a Backup of an unknown strategy",
			kinds:     nil,
			backup:    driversBackup(strategyRef("third-party.example.com", kindJob)),
			untouched: true,
		},
		{
			name:      "Backup missing, no claim",
			kinds:     []string{kindJob},
			untouched: true,
		},
		{
			name:       "Backup missing, shared finalizer only",
			kinds:      nil,
			finalizers: []string{restoreJobFinalizer},
			untouched:  true,
		},
		{
			name:       "Backup missing, claimed by a driver of another process",
			kinds:      []string{kindJob},
			finalizers: []string{veleroFinalizer},
			untouched:  true,
		},
		{
			name:           "Backup missing, claimed by a driver of this process",
			kinds:          []string{kindJob},
			finalizers:     []string{jobFinalizer},
			wantFinalizers: []string{jobFinalizer},
			wantPhase:      backupsv1alpha1.RestoreJobPhaseFailed,
			wantMessage:    "failed to get Backup",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rj := driversRestoreJob(tc.finalizers...)
			objs := []client.Object{rj, flatSourceSecret()}
			if tc.backup != nil {
				objs = append(objs, tc.backup)
			}
			c := driversClient(objs...)
			before := &backupsv1alpha1.RestoreJob{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(rj), before); err != nil {
				t.Fatalf("get RestoreJob: %v", err)
			}

			r := &RestoreJobReconciler{Kinds: tc.kinds, Client: c, CredentialsConfig: defaultCfg(), Recorder: record.NewFakeRecorder(8)}
			res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(rj)})
			if err != nil {
				t.Fatalf("Reconcile: %v", err)
			}

			after := &backupsv1alpha1.RestoreJob{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(rj), after); err != nil {
				t.Fatalf("get RestoreJob: %v", err)
			}
			if tc.untouched {
				if res != (reconcile.Result{}) {
					t.Errorf("result = %+v, want empty", res)
				}
				if !apiequality.Semantic.DeepEqual(before, after) {
					t.Errorf("RestoreJob changed:\nbefore %+v\nafter  %+v", before, after)
				}
				if credentialsProjected(t, c) {
					t.Errorf("credentials were projected for a job this process does not run")
				}
				return
			}
			if !slices.Equal(after.Finalizers, tc.wantFinalizers) {
				t.Errorf("finalizers = %v, want %v", after.Finalizers, tc.wantFinalizers)
			}
			if after.Status.Phase != tc.wantPhase {
				t.Errorf("phase = %q, want %q", after.Status.Phase, tc.wantPhase)
			}
			if !strings.Contains(after.Status.Message, tc.wantMessage) {
				t.Errorf("message = %q, want it to contain %q", after.Status.Message, tc.wantMessage)
			}
		})
	}
}

// An unreadable Backup is not a missing one: the job may well be this
// process's, so the error is retried rather than swallowed, and still nothing
// is written to a job that carries no claim.
func TestRestoreJobReconcile_BackupReadErrorWithoutAClaimIsReturned(t *testing.T) {
	readErr := errors.New("apiserver unavailable")
	rj := driversRestoreJob()
	c := clientfake.NewClientBuilder().
		WithScheme(driversScheme()).
		WithObjects(rj, driversBackup(ownStrategyRef(kindJob))).
		WithStatusSubresource(&backupsv1alpha1.RestoreJob{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*backupsv1alpha1.Backup); ok {
					return readErr
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	before := &backupsv1alpha1.RestoreJob{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(rj), before); err != nil {
		t.Fatalf("get RestoreJob: %v", err)
	}

	r := &RestoreJobReconciler{Kinds: []string{kindJob}, Client: c, Recorder: record.NewFakeRecorder(8)}
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(rj)}); !errors.Is(err, readErr) {
		t.Fatalf("Reconcile error = %v, want %v", err, readErr)
	}

	after := &backupsv1alpha1.RestoreJob{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(rj), after); err != nil {
		t.Fatalf("get RestoreJob: %v", err)
	}
	if !apiequality.Semantic.DeepEqual(before, after) {
		t.Errorf("RestoreJob changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

func strayVeleroRestore() *velerov1.Restore {
	return &velerov1.Restore{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: veleroNamespace,
			Name:      "stray",
			Labels: map[string]string{
				backupsv1alpha1.OwningJobNameLabel:      "rj",
				backupsv1alpha1.OwningJobNamespaceLabel: driversNS,
			},
		},
	}
}

func TestRestoreJobReconcile_DeletionReleasesOnlyWhatTheProcessOwns(t *testing.T) {
	jobFinalizer := restoreJobFinalizerFor(kindJob)
	veleroFinalizer := restoreJobFinalizerFor(kindVelero)

	for _, tc := range []struct {
		name                string
		kinds               []string
		releaseUnattributed bool
		finalizers          []string
		// nil leaves the RestoreJob pointing at a Backup that does not exist.
		backup *backupsv1alpha1.Backup
		// deletedFor is how long ago the RestoreJob was deleted.
		deletedFor time.Duration

		// wantFinalizers empty means the RestoreJob is gone.
		wantFinalizers []string
		wantRequeue    bool
		// wantVeleroRestoreReaped is whether a Velero Restore labelled as the
		// job's is deleted.
		wantVeleroRestoreReaped bool
	}{
		{
			name:       "own finalizer",
			kinds:      []string{kindJob},
			finalizers: []string{jobFinalizer},
			backup:     driversBackup(ownStrategyRef(kindJob)),
		},
		{
			name:       "own finalizer, Backup already gone",
			kinds:      []string{kindJob},
			finalizers: []string{jobFinalizer},
		},
		{
			name:                    "own finalizer of a driver that leaves a Velero Restore",
			kinds:                   []string{kindVelero},
			finalizers:              []string{veleroFinalizer},
			wantVeleroRestoreReaped: true,
		},
		{
			name:           "finalizer of a driver of another process",
			kinds:          []string{kindVelero},
			finalizers:     []string{jobFinalizer},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{jobFinalizer},
		},
		{
			name:           "own finalizer beside another process's",
			kinds:          []string{kindJob},
			finalizers:     []string{jobFinalizer, veleroFinalizer},
			wantFinalizers: []string{veleroFinalizer},
		},
		{
			name:       "shared finalizer, Backup of this process's kind",
			kinds:      []string{kindJob},
			finalizers: []string{restoreJobFinalizer},
			backup:     driversBackup(ownStrategyRef(kindJob)),
		},
		{
			name:                    "shared finalizer, Velero Backup, Velero process",
			kinds:                   []string{kindVelero},
			finalizers:              []string{restoreJobFinalizer},
			backup:                  driversBackup(ownStrategyRef(kindVelero)),
			wantVeleroRestoreReaped: true,
		},
		{
			name:           "shared finalizer, Backup of another process's kind, Velero process",
			kinds:          []string{kindVelero},
			finalizers:     []string{restoreJobFinalizer},
			backup:         driversBackup(ownStrategyRef(kindJob)),
			wantFinalizers: []string{restoreJobFinalizer},
		},
		{
			name:                "shared finalizer, Backup of another process's kind, base process long after the grace",
			kinds:               []string{kindJob},
			releaseUnattributed: true,
			finalizers:          []string{restoreJobFinalizer},
			backup:              driversBackup(ownStrategyRef(kindVelero)),
			deletedFor:          10 * unattributedRestoreGrace,
			wantFinalizers:      []string{restoreJobFinalizer},
		},
		{
			name:                    "shared finalizer, Backup gone, Velero process",
			kinds:                   []string{kindVelero},
			finalizers:              []string{restoreJobFinalizer},
			wantVeleroRestoreReaped: true,
		},
		{
			name:                    "shared finalizer, Backup of an unknown strategy, Velero process",
			kinds:                   []string{kindVelero},
			finalizers:              []string{restoreJobFinalizer},
			backup:                  driversBackup(strategyRef("third-party.example.com", "Custom")),
			wantVeleroRestoreReaped: true,
		},
		{
			name:                    "shared finalizer, Backup gone, every driver",
			kinds:                   nil,
			finalizers:              []string{restoreJobFinalizer},
			wantVeleroRestoreReaped: true,
		},
		{
			name:                "shared finalizer, Backup gone, base process within the grace",
			kinds:               []string{kindJob},
			releaseUnattributed: true,
			finalizers:          []string{restoreJobFinalizer},
			wantFinalizers:      []string{restoreJobFinalizer},
			wantRequeue:         true,
		},
		{
			name:                "shared finalizer, Backup gone, base process after the grace",
			kinds:               []string{kindJob},
			releaseUnattributed: true,
			finalizers:          []string{restoreJobFinalizer},
			deletedFor:          unattributedRestoreGrace + time.Minute,
		},
		{
			name:           "shared finalizer, Backup gone, any other process",
			kinds:          []string{kindJob},
			finalizers:     []string{restoreJobFinalizer},
			deletedFor:     unattributedRestoreGrace + time.Minute,
			wantFinalizers: []string{restoreJobFinalizer},
		},
		{
			name:       "own and shared finalizers",
			kinds:      []string{kindJob},
			finalizers: []string{jobFinalizer, restoreJobFinalizer},
			backup:     driversBackup(ownStrategyRef(kindJob)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rj := driversRestoreJob(tc.finalizers...)
			deleted := metav1.NewTime(time.Now().Add(-tc.deletedFor))
			rj.DeletionTimestamp = &deleted
			objs := []client.Object{rj, strayVeleroRestore()}
			if tc.backup != nil {
				objs = append(objs, tc.backup)
			}
			c := driversClient(objs...)

			r := &RestoreJobReconciler{
				Kinds:               tc.kinds,
				ReleaseUnattributed: tc.releaseUnattributed,
				Client:              c,
				Recorder:            record.NewFakeRecorder(8),
			}
			res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(rj)})
			if err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if tc.wantRequeue {
				if res.RequeueAfter <= 0 || res.RequeueAfter > unattributedRestoreGrace {
					t.Errorf("RequeueAfter = %s, want what is left of the %s grace", res.RequeueAfter, unattributedRestoreGrace)
				}
			} else if res != (reconcile.Result{}) {
				t.Errorf("result = %+v, want empty", res)
			}

			after := &backupsv1alpha1.RestoreJob{}
			err = c.Get(context.Background(), client.ObjectKeyFromObject(rj), after)
			switch {
			case len(tc.wantFinalizers) == 0:
				if !apierrors.IsNotFound(err) {
					t.Errorf("RestoreJob still exists with finalizers %v (err=%v), want it released", after.Finalizers, err)
				}
			case err != nil:
				t.Errorf("get RestoreJob: %v, want it held by %v", err, tc.wantFinalizers)
			case !slices.Equal(after.Finalizers, tc.wantFinalizers):
				t.Errorf("finalizers = %v, want %v", after.Finalizers, tc.wantFinalizers)
			}

			err = c.Get(context.Background(), client.ObjectKeyFromObject(strayVeleroRestore()), &velerov1.Restore{})
			if reaped := apierrors.IsNotFound(err); reaped != tc.wantVeleroRestoreReaped {
				t.Errorf("Velero Restore reaped = %v (err=%v), want %v", reaped, err, tc.wantVeleroRestoreReaped)
			}
		})
	}
}

func TestBackupReconcile_OnlyTheOwnerHoldsTheFinalizer(t *testing.T) {
	foreign := strategyRef("third-party.example.com", "Custom")

	for _, tc := range []struct {
		name                string
		kinds               []string
		releaseUnattributed bool
		ref                 corev1.TypedLocalObjectReference
		wantFinalizer       bool
	}{
		{name: "the process running the kind", kinds: []string{kindJob}, ref: ownStrategyRef(kindJob), wantFinalizer: true},
		{name: "every driver", kinds: nil, ref: ownStrategyRef(kindJob), wantFinalizer: true},
		{name: "a process running another kind", kinds: []string{kindVelero}, ref: ownStrategyRef(kindJob)},
		{name: "the base process, another process's kind", kinds: []string{kindVelero}, releaseUnattributed: true, ref: ownStrategyRef(kindJob)},
		{name: "foreign strategy, every driver", kinds: nil, ref: foreign},
		{name: "foreign strategy, a driver process", kinds: []string{kindJob}, ref: foreign},
		{name: "foreign strategy, the base process", kinds: []string{kindJob}, releaseUnattributed: true, ref: foreign},
		{name: "a kind of the group that has no driver", kinds: nil, ref: ownStrategyRef("MadeUpKind")},
		{name: "a known kind name in a foreign group", kinds: nil, ref: strategyRef("third-party.example.com", kindJob)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backup := driversBackup(tc.ref)
			c := driversClient(backup)
			before := &backupsv1alpha1.Backup{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(backup), before); err != nil {
				t.Fatalf("get Backup: %v", err)
			}

			r := &BackupReconciler{Kinds: tc.kinds, ReleaseUnattributed: tc.releaseUnattributed, Client: c, Recorder: record.NewFakeRecorder(8)}
			if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(backup)}); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}

			after := &backupsv1alpha1.Backup{}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(backup), after); err != nil {
				t.Fatalf("get Backup: %v", err)
			}
			if tc.wantFinalizer {
				if !slices.Equal(after.Finalizers, []string{backupFinalizer}) {
					t.Errorf("finalizers = %v, want [%s]", after.Finalizers, backupFinalizer)
				}
				return
			}
			if !apiequality.Semantic.DeepEqual(before, after) {
				t.Errorf("Backup changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

func TestBackupReconcile_DeletionIsReleasedOnlyByTheOwner(t *testing.T) {
	foreign := strategyRef("third-party.example.com", "Custom")
	veleroMetadata := map[string]string{veleroBackupNameMetadataKey: "vb"}

	for _, tc := range []struct {
		name                string
		kinds               []string
		releaseUnattributed bool
		ref                 corev1.TypedLocalObjectReference
		finalizer           string
		driverMetadata      map[string]string

		wantReleased bool
		// wantVeleroDeletion is whether deletion of the Velero backup the
		// metadata names is requested.
		wantVeleroDeletion bool
	}{
		{name: "own kind, the process running it", kinds: []string{kindJob}, ref: ownStrategyRef(kindJob), finalizer: backupFinalizer, wantReleased: true},
		{name: "own kind, a process running another", kinds: []string{kindVelero}, ref: ownStrategyRef(kindJob), finalizer: backupFinalizer},
		{name: "own kind, the base process not running it", kinds: []string{kindVelero}, releaseUnattributed: true, ref: ownStrategyRef(kindJob), finalizer: backupFinalizer},
		{
			name: "Velero kind, the Velero process", kinds: []string{kindVelero}, ref: ownStrategyRef(kindVelero), finalizer: backupFinalizer,
			driverMetadata: veleroMetadata, wantReleased: true, wantVeleroDeletion: true,
		},
		// The metadata does not decide for a known kind: only the driver the
		// strategyRef names owns the Backup.
		{
			name: "another kind with Velero metadata, the Velero process", kinds: []string{kindVelero}, ref: ownStrategyRef(kindJob), finalizer: backupFinalizer,
			driverMetadata: veleroMetadata,
		},

		{name: "foreign strategy, the base process", kinds: []string{kindJob}, releaseUnattributed: true, ref: foreign, finalizer: backupFinalizer, wantReleased: true},
		{name: "foreign strategy, every driver", kinds: nil, ref: foreign, finalizer: backupFinalizer, wantReleased: true},
		{name: "foreign strategy, a driver process", kinds: []string{kindJob}, ref: foreign, finalizer: backupFinalizer},
		{name: "foreign strategy, the Velero process", kinds: []string{kindVelero}, ref: foreign, finalizer: backupFinalizer},

		{
			name: "foreign strategy with Velero metadata, the Velero process", kinds: []string{kindVelero}, ref: foreign, finalizer: backupFinalizer,
			driverMetadata: veleroMetadata, wantReleased: true, wantVeleroDeletion: true,
		},
		{
			name: "foreign strategy with Velero metadata, every driver", kinds: nil, ref: foreign, finalizer: backupFinalizer,
			driverMetadata: veleroMetadata, wantReleased: true, wantVeleroDeletion: true,
		},
		{
			name: "foreign strategy with Velero metadata, the base process without Velero", kinds: []string{kindJob}, releaseUnattributed: true, ref: foreign, finalizer: backupFinalizer,
			driverMetadata: veleroMetadata,
		},
		{
			name: "foreign strategy with Velero metadata, a driver process", kinds: []string{kindJob}, ref: foreign, finalizer: backupFinalizer,
			driverMetadata: veleroMetadata,
		},

		{name: "foreign strategy with the legacy Velero finalizer, the Velero process", kinds: []string{kindVelero}, ref: foreign, finalizer: legacyVeleroBackupFinalizer, wantReleased: true},
		{name: "foreign strategy with the legacy Velero finalizer, the base process without Velero", kinds: []string{kindJob}, releaseUnattributed: true, ref: foreign, finalizer: legacyVeleroBackupFinalizer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backup := driversBackup(tc.ref)
			now := metav1.Now()
			backup.DeletionTimestamp = &now
			backup.Finalizers = []string{tc.finalizer}
			backup.Spec.DriverMetadata = tc.driverMetadata
			veleroBackup := &velerov1.Backup{ObjectMeta: metav1.ObjectMeta{Namespace: veleroNamespace, Name: "vb"}}
			c := driversClient(backup, veleroBackup)

			r := &BackupReconciler{Kinds: tc.kinds, ReleaseUnattributed: tc.releaseUnattributed, Client: c, Recorder: record.NewFakeRecorder(8)}
			res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(backup)})
			if err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			if res != (reconcile.Result{}) {
				t.Errorf("result = %+v, want empty", res)
			}

			after := &backupsv1alpha1.Backup{}
			err = c.Get(context.Background(), client.ObjectKeyFromObject(backup), after)
			if tc.wantReleased {
				if !apierrors.IsNotFound(err) {
					t.Errorf("Backup still exists with finalizers %v (err=%v), want it released", after.Finalizers, err)
				}
			} else if err != nil || !slices.Equal(after.Finalizers, []string{tc.finalizer}) {
				t.Errorf("Backup finalizers = %v (err=%v), want it held by %s", after.Finalizers, err, tc.finalizer)
			}

			requests := &velerov1.DeleteBackupRequestList{}
			if err := c.List(context.Background(), requests, client.InNamespace(veleroNamespace)); err != nil {
				t.Fatalf("list DeleteBackupRequests: %v", err)
			}
			if got := len(requests.Items) > 0; got != tc.wantVeleroDeletion {
				t.Errorf("Velero deletion requested = %v, want %v", got, tc.wantVeleroDeletion)
			}
		})
	}
}
