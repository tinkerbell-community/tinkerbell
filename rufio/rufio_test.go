package rufio

import (
	"testing"

	"github.com/tinkerbell/tinkerbell/crd"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

// TestCacheOptionsSkipMigrationBackups verifies Rufio's Secret cache excludes the Secrets the CRD
// migration writes (one per object, each with the object's full JSON) and keeps every other Secret,
// with and without a namespace restriction.
func TestCacheOptionsSkipMigrationBackups(t *testing.T) {
	for name, namespaces := range map[string][]string{"all namespaces": nil, "restricted": {"tink", "other"}} {
		t.Run(name, func(t *testing.T) {
			opts := cacheOptions(namespaces)
			// ByObject is keyed by pointer: find the Secret entry by type.
			var byObject cache.ByObject
			var ok bool
			for obj, b := range opts.ByObject {
				if _, isSecret := obj.(*corev1.Secret); isSecret {
					byObject, ok = b, true
				}
			}
			if !ok {
				t.Fatalf("no cache options for Secrets: %d entries", len(opts.ByObject))
			}
			if byObject.Label == nil {
				t.Fatal("no label selector for Secrets")
			}
			credentials := labels.Set{"app": "bmc"}
			backup := labels.Set{crd.LabelMigrationBackup: "2"}
			if !byObject.Label.Matches(credentials) {
				t.Error("a credentials Secret must be cached")
			}
			if !byObject.Label.Matches(labels.Set{}) {
				t.Error("an unlabeled Secret must be cached")
			}
			if byObject.Label.Matches(backup) {
				t.Error("a migration backup Secret must not be cached")
			}
			if len(namespaces) == 0 && opts.DefaultNamespaces != nil {
				t.Errorf("DefaultNamespaces = %v, want none without namespaces", opts.DefaultNamespaces)
			}
			for _, ns := range namespaces {
				if _, ok := opts.DefaultNamespaces[ns]; !ok {
					t.Errorf("namespace %s missing from DefaultNamespaces", ns)
				}
			}
		})
	}
}
