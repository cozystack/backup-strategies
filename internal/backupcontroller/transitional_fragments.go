package backupcontroller

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
)

// TransitionalFragmentAnnotation marks a BackupClass fragment that only
// bridges an upgrade. hack/handover-strategy-releases.sh copies the bindings
// of the class the single controller's chart rendered into such a fragment,
// so the class keeps resolving while the strategy charts install their own
// fragments one release at a time.
const TransitionalFragmentAnnotation = "backups.cozystack.io/transitional"

// TransitionalFragmentReaper deletes a transitional fragment once every
// application kind it binds is bound by another part of its class. Left in
// place it would keep answering for kinds whose chart has since changed its
// binding. The base controller runs it.
type TransitionalFragmentReaper struct {
	Client client.Client
	Period time.Duration
}

var (
	_ manager.Runnable               = (*TransitionalFragmentReaper)(nil)
	_ manager.LeaderElectionRunnable = (*TransitionalFragmentReaper)(nil)
)

func (r *TransitionalFragmentReaper) NeedLeaderElection() bool { return true }

// Start never returns an error: a fragment that cannot be deleted must not
// take the controller down with it.
func (r *TransitionalFragmentReaper) Start(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("transitional-fragment-reaper")
	period := r.Period
	if period == 0 {
		period = time.Minute
	}
	wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := r.reap(ctx); err != nil {
			logger.Error(err, "reaping transitional BackupClass fragments")
		}
	}, period)
	return nil
}

func (r *TransitionalFragmentReaper) reap(ctx context.Context) error {
	classes := &backupsv1alpha1.BackupClassList{}
	if err := r.Client.List(ctx, classes); err != nil {
		return err
	}

	type appKind struct{ group, kind string }
	bound := map[string]map[appKind]bool{}
	var transitional []*backupsv1alpha1.BackupClass
	for i := range classes.Items {
		c := &classes.Items[i]
		if c.Annotations[TransitionalFragmentAnnotation] == "true" {
			transitional = append(transitional, c)
			continue
		}
		// A class is part of itself and of the class its label names.
		for _, class := range []string{c.Name, c.Labels[backupsv1alpha1.BackupClassFragmentLabel]} {
			if class == "" {
				continue
			}
			if bound[class] == nil {
				bound[class] = map[appKind]bool{}
			}
			for _, s := range c.Spec.Strategies {
				bound[class][appKindOf(s.Application)] = true
			}
		}
	}

	for _, fragment := range transitional {
		class := fragment.Labels[backupsv1alpha1.BackupClassFragmentLabel]
		covered := true
		for _, s := range fragment.Spec.Strategies {
			if !bound[class][appKindOf(s.Application)] {
				covered = false
				break
			}
		}
		if !covered {
			continue
		}
		if err := r.Client.Delete(ctx, fragment); client.IgnoreNotFound(err) != nil {
			return err
		}
		log.FromContext(ctx).Info("deleted transitional BackupClass fragment: every kind it bound is bound elsewhere in the class",
			"fragment", fragment.Name, "class", class)
	}
	return nil
}

func appKindOf(sel backupsv1alpha1.ApplicationSelector) struct{ group, kind string } {
	group := backupsv1alpha1.DefaultApplicationAPIGroup
	if sel.APIGroup != nil && *sel.APIGroup != "" {
		group = *sel.APIGroup
	}
	return struct{ group, kind string }{group, sel.Kind}
}
