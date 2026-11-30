// SPDX-License-Identifier: Apache-2.0
package backupcontroller

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"

	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
)

// reconcileSnapshotRestore restores a Snapshot Backup.
func (r *RestoreJobReconciler) reconcileSnapshotRestore(ctx context.Context, restoreJob *backupsv1alpha1.RestoreJob, _ *backupsv1alpha1.Backup) (ctrl.Result, error) {
	return r.markRestoreJobFailed(ctx, restoreJob, "restoring a snapshot is not implemented yet")
}

// cleanupSnapshotRestore releases what a deleted RestoreJob left behind.
func (r *RestoreJobReconciler) cleanupSnapshotRestore(context.Context, *backupsv1alpha1.RestoreJob) {}
