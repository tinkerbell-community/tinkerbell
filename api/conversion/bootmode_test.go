package conversion

import (
	"testing"

	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
)

// Before v1alpha2 operations, Rufio passed a v1alpha1 boot device's efiBoot to bmclib as it was: false set a
// legacy BIOS boot, whatever Hardware the Job was for. The converted operation names the mode, so that a BIOS
// boot does not become UEFI, which an operation without a mode means for a Job with no Hardware.
func TestBootDeviceModeFollowsEFIBoot(t *testing.T) {
	tests := map[string]struct {
		action bmcv1.Action
		want   bmcv2.BootDeviceMode
	}{
		"bootDevice, efiBoot true": {
			action: bmcv1.Action{BootDevice: &bmcv1.BootDeviceConfig{Device: bmcv1.PXE, EFIBoot: true}},
			want:   bmcv2.BootDeviceModeUEFI,
		},
		"bootDevice, efiBoot false": {
			action: bmcv1.Action{BootDevice: &bmcv1.BootDeviceConfig{Device: bmcv1.PXE}},
			want:   bmcv2.BootDeviceModeBIOS,
		},
		"oneTimeBootDeviceAction, efiBoot false": {
			action: bmcv1.Action{OneTimeBootDeviceAction: &bmcv1.OneTimeBootDeviceAction{Devices: []bmcv1.BootDevice{bmcv1.PXE}}},
			want:   bmcv2.BootDeviceModeBIOS,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ops := ActionsToV1Alpha2Operations([]bmcv1.Action{tt.action})
			if len(ops) != 1 || ops[0].BootDevice == nil {
				t.Fatalf("operations = %+v, want one boot device operation", ops)
			}
			if got := ops[0].BootDevice.Mode; got != tt.want {
				t.Errorf("mode = %q, want %q", got, tt.want)
			}
		})
	}
}
