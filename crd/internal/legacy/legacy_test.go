// The fixtures in testdata were written from the fork's v1alpha2 types at 8c090ce5, before they were
// replaced by upstream's. They record what live clusters may store.

package legacy_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

func asAny(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

// newLegacy returns an empty legacy object for a fixture name.
func newLegacy(name string) any {
	switch {
	case strings.HasPrefix(name, "hardware"):
		return &legacy.Hardware{}
	case strings.HasPrefix(name, "workflow"):
		return &legacy.Workflow{}
	case strings.HasPrefix(name, "task"):
		return &legacy.Task{}
	case strings.HasPrefix(name, "policy"):
		return &legacy.Policy{}
	case strings.HasPrefix(name, "job"):
		return &legacy.Job{}
	}
	return nil
}

func TestLegacyFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 7 {
		t.Fatalf("got %d fixtures, want 7: %v", len(files), files)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			obj := newLegacy(name)
			if err := json.Unmarshal(raw, obj); err != nil {
				t.Fatalf("decode: %v", err)
			}
			out, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			// A numeric state is read, then written by name.
			want := strings.ReplaceAll(string(raw), `"state": 5`, `"state": "Success"`)
			if d := cmp.Diff(asAny(t, []byte(want)), asAny(t, out)); d != "" {
				t.Errorf("legacy changed the fixture (-file +legacy):\n%s", d)
			}
		})
	}
	// Spot checks that the types carry what the migration needs.
	var hw legacy.Hardware
	mustRead(t, "testdata/hardware-bmc.json", &hw)
	if hw.Spec.BMC == nil || hw.Spec.BMC.Connection == nil || hw.Spec.BMC.Connection.ProviderOptions.IntelAMT.PinnedCertSHA256 != "ab12" {
		t.Errorf("hardware fixture lost the AMT pin: %+v", hw.Spec.BMC)
	}
	var wf legacy.Workflow
	mustRead(t, "testdata/workflow-numeric-state.json", &wf)
	if wf.Status.Metadata.Workflow.State != legacy.StateSuccess {
		t.Errorf("numeric state decoded as %v", wf.Status.Metadata.Workflow.State)
	}
}

func mustRead(t *testing.T, path string, into any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}
