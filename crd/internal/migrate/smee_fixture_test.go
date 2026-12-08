package migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

// smeeFixture is hardware-bmc.json after Hardware, as Smee's tests read it. Smee cannot import this
// package (it is internal to crd/), so its golden test reads this file; this test keeps the file equal to what
// Hardware produces. Run it with UPDATE_SMEE_FIXTURE=1 to rewrite the file.
const smeeFixture = "../../../smee/internal/dhcp/handler/reservation/testdata/hardware-bmc.upstream.json"

func TestSmeeFixtureIsMigratedHardwareBMC(t *testing.T) {
	in := fixture[legacy.Hardware](t, "hardware-bmc.json")
	out, _, err := Hardware(in)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.FromSlash(smeeFixture)
	if os.Getenv("UPDATE_SMEE_FIXTURE") != "" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from migrate.Hardware(hardware-bmc.json); rerun with UPDATE_SMEE_FIXTURE=1", smeeFixture)
	}
}
