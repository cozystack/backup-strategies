package backupcontroller

import (
	corev1 "k8s.io/api/core/v1"

	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
	"github.com/cozystack/cozystack/pkg/backups"
)

// The class resolver is the platform's: the core controller and every driver
// must read a BackupClass and its fragments the same way.

type ResolvedBackupConfig = backups.ResolvedBackupConfig

var (
	ResolveBackupClass    = backups.ResolveBackupClass
	ErrNoMatchingStrategy = backups.ErrNoMatchingStrategy
)

func NormalizeApplicationRef(ref corev1.TypedLocalObjectReference) corev1.TypedLocalObjectReference {
	return backupsv1alpha1.NormalizeApplicationRef(ref)
}
