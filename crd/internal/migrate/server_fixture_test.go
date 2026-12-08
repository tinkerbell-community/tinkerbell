package migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

// serverFixture is workflow-running.json after Workflow, as the Tink server's tests read it. The server
// cannot import this package (it is internal to crd/), so its test reads this file; this test keeps the
// file equal to what Workflow produces. Run it with UPDATE_SERVER_FIXTURE=1 to rewrite the file.
const serverFixture = "../../../tink/server/internal/grpc/testdata/workflow-running.upstream.json"

func TestServerFixtureIsMigratedWorkflow(t *testing.T) {
	in := fixture[legacy.Workflow](t, "workflow-running.json")
	out, _, err := Workflow(in)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.FromSlash(serverFixture)
	if os.Getenv("UPDATE_SERVER_FIXTURE") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from migrate.Workflow(workflow-running.json); rerun with UPDATE_SERVER_FIXTURE=1", serverFixture)
	}
}
