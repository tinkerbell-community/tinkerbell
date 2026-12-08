package inventory_test

import (
	"reflect"
	"testing"

	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory"
)

// TestAliasesAreTheMovedTypes pins the shim: code that still imports inventory gets the same types
// as code that imports tinkerbell, so values pass between them without conversion.
func TestAliasesAreTheMovedTypes(t *testing.T) {
	for name, pair := range map[string][2]reflect.Type{
		"Attributes":         {reflect.TypeFor[inventory.Attributes](), reflect.TypeFor[tinkerbell.Attributes]()},
		"HardwareAttributes": {reflect.TypeFor[inventory.HardwareAttributes](), reflect.TypeFor[tinkerbell.HardwareAttributes]()},
		"NetworkInterface":   {reflect.TypeFor[inventory.NetworkInterface](), reflect.TypeFor[tinkerbell.AttributeNetworkInterface]()},
		"BMC":                {reflect.TypeFor[inventory.BMC](), reflect.TypeFor[tinkerbell.AttributeBMC]()},
		"TPM":                {reflect.TypeFor[inventory.TPM](), reflect.TypeFor[tinkerbell.AttributeTPM]()},
		"ComponentStatus":    {reflect.TypeFor[inventory.ComponentStatus](), reflect.TypeFor[tinkerbell.ComponentStatus]()},
	} {
		if pair[0] != pair[1] {
			t.Errorf("inventory.%s is %v, want %v", name, pair[0], pair[1])
		}
	}
}
