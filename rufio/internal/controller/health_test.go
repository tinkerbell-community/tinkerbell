package controller

import (
	"strings"
	"testing"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func health(h string) *inventory.ComponentStatus {
	return &inventory.ComponentStatus{Health: h}
}

func TestComponentHealth(t *testing.T) {
	t.Run("no out-of-band inventory: no condition", func(t *testing.T) {
		if _, _, _, ok := componentHealth(nil); ok {
			t.Error("want no condition without inventory")
		}
	})

	t.Run("nothing reports health: no condition", func(t *testing.T) {
		if _, _, _, ok := componentHealth(&inventory.Attributes{PSUs: []inventory.PSU{{Model: "x"}}}); ok {
			t.Error("want no condition when no component reports its health")
		}
	})

	t.Run("all OK: True", func(t *testing.T) {
		status, reason, _, ok := componentHealth(&inventory.Attributes{
			PSUs:   []inventory.PSU{{Status: health("OK")}, {Status: health("OK")}},
			BIOS:   &inventory.BIOS{},
			TPMs:   []inventory.TPM{{Status: health("OK")}},
			Memory: &inventory.Memory{},
		})
		if !ok || status != metav1.ConditionTrue || reason != "ComponentsHealthy" {
			t.Errorf("got %v/%s (ok %v), want True/ComponentsHealthy", status, reason, ok)
		}
	})

	t.Run("warning and critical: False naming both", func(t *testing.T) {
		status, reason, message, ok := componentHealth(&inventory.Attributes{
			PSUs: []inventory.PSU{{Status: health("OK")}, {Model: "PWS-1K", Status: health("Critical")}},
			TPMs: []inventory.TPM{{Status: health("Warning")}},
		})
		if !ok || status != metav1.ConditionFalse || reason != "ComponentCritical" {
			t.Fatalf("got %v/%s (ok %v), want False/ComponentCritical", status, reason, ok)
		}
		for _, want := range []string{"psus[1]", "Critical", "tpms[0]", "Warning"} {
			if !strings.Contains(message, want) {
				t.Errorf("message %q does not name %q", message, want)
			}
		}
	})
}

func TestWithoutBMCConditionsDropsHealthy(t *testing.T) {
	got := withoutBMCConditions([]metav1.Condition{{Type: v1alpha2.HardwareConditionHealthy, Status: metav1.ConditionTrue}})
	if len(got) != 0 {
		t.Errorf("conditions = %v, want none", got)
	}
}
