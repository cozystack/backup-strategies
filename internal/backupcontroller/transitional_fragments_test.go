package backupcontroller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupsv1alpha1 "github.com/cozystack/cozystack/api/backups/v1alpha1"
)

func TestTransitionalFragmentReaper(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := backupsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	class := func(name, fragmentOf string, transitional bool, appKinds ...string) *backupsv1alpha1.BackupClass {
		c := &backupsv1alpha1.BackupClass{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if fragmentOf != "" {
			c.Labels = map[string]string{backupsv1alpha1.BackupClassFragmentLabel: fragmentOf}
		}
		if transitional {
			c.Annotations = map[string]string{TransitionalFragmentAnnotation: "true"}
		}
		for _, kind := range appKinds {
			c.Spec.Strategies = append(c.Spec.Strategies, backupsv1alpha1.BackupClassStrategy{
				Application: backupsv1alpha1.ApplicationSelector{Kind: kind},
				StrategyRef: corev1.TypedLocalObjectReference{APIGroup: new("strategy.example.test"), Kind: "Dump", Name: "s"},
			})
		}
		return c
	}

	tests := []struct {
		name     string
		objects  []client.Object
		wantGone bool
	}{
		{
			name: "kept while a kind it binds is bound nowhere else",
			objects: []client.Object{
				class("default", "", false),
				class("default-legacy", "default", true, "Widget", "Gadget"),
				class("default-widget", "default", false, "Widget"),
			},
		},
		{
			name: "deleted once other fragments bind every kind",
			objects: []client.Object{
				class("default", "", false),
				class("default-legacy", "default", true, "Widget", "Gadget"),
				class("default-widget", "default", false, "Widget"),
				class("default-gadget", "default", false, "Gadget"),
			},
			wantGone: true,
		},
		{
			name: "the class's own binding counts",
			objects: []client.Object{
				class("default", "", false, "Widget"),
				class("default-legacy", "default", true, "Widget"),
			},
			wantGone: true,
		},
		{
			name: "a fragment of another class does not count",
			objects: []client.Object{
				class("default-legacy", "default", true, "Widget"),
				class("other-widget", "other", false, "Widget"),
			},
		},
		{
			name: "another transitional fragment does not count",
			objects: []client.Object{
				class("default-legacy", "default", true, "Widget"),
				class("default-older", "default", true, "Widget"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			if err := (&TransitionalFragmentReaper{Client: c}).reap(context.Background()); err != nil {
				t.Fatalf("reap: %v", err)
			}
			err := c.Get(context.Background(), client.ObjectKey{Name: "default-legacy"}, &backupsv1alpha1.BackupClass{})
			if gone := apierrors.IsNotFound(err); gone != tt.wantGone {
				t.Fatalf("transitional fragment gone = %v, want %v (err: %v)", gone, tt.wantGone, err)
			}
			for _, o := range tt.objects {
				if o.GetAnnotations()[TransitionalFragmentAnnotation] == "true" {
					continue
				}
				if err := c.Get(context.Background(), client.ObjectKeyFromObject(o), &backupsv1alpha1.BackupClass{}); err != nil {
					t.Errorf("%s must be left in place: %v", o.GetName(), err)
				}
			}
		})
	}
}
