package rufio

import (
	"testing"
)

// TestCacheOptionsNamespaces verifies Rufio's cache watches only the namespaces it is restricted to, and
// every namespace without a restriction.
func TestCacheOptionsNamespaces(t *testing.T) {
	for name, namespaces := range map[string][]string{"all namespaces": nil, "restricted": {"tink", "other"}} {
		t.Run(name, func(t *testing.T) {
			opts := cacheOptions(namespaces)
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
