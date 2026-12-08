package migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

// TestTootlesFixturesAreMigratedHardware keeps the Hardware Tootles' golden test reads equal to what
// Hardware produces from the fork's old-shape fixtures. Tootles cannot import this package (it is
// internal to crd/), so it reads the migrated files. Run it with UPDATE_TOOTLES_FIXTURES=1 to rewrite them.
func TestTootlesFixturesAreMigratedHardware(t *testing.T) {
	const dir = "../../../tootles/testdata"
	for _, name := range []string{"hardware-bmc", "tootles-multi", "tootles-native", "tootles-explicit"} {
		t.Run(name, func(t *testing.T) {
			out, _, err := Hardware(fixture[legacy.Hardware](t, name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			want = append(want, '\n')
			path := filepath.Join(filepath.FromSlash(dir), name+".upstream.json")
			if os.Getenv("UPDATE_TOOTLES_FIXTURES") != "" {
				if err := os.WriteFile(path, want, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from migrate.Hardware(%s.json); rerun with UPDATE_TOOTLES_FIXTURES=1", path, name)
			}
		})
	}
}
