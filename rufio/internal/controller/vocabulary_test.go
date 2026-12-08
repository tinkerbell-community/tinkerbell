package controller_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// conditionTriples lists the conditions of a Hardware as "Type=Status/Reason", in order.
func conditionTriples(conds []metav1.Condition) []string {
	var out []string
	for _, c := range conds {
		out = append(out, c.Type+"="+string(c.Status)+"/"+c.Reason)
	}

	return out
}

// Contactable, PoweredOn and Healthy are metav1 conditions with the reasons of decision D6, and an
// absent health report leaves no Healthy condition.
func TestHardwareConditionsVocabulary(t *testing.T) {
	psu := func(health string) []v1alpha2.PSU {
		return []v1alpha2.PSU{{Model: "PWS-1K", Status: &v1alpha2.ComponentStatus{Health: health}}}
	}
	tests := map[string]struct {
		provider *testProvider
		psus     []v1alpha2.PSU
		want     []string
	}{
		"powered on, a critical component": {
			provider: &testProvider{Powerstate: "on"},
			psus:     append(psu("OK"), psu("Critical")...),
			want:     []string{"Contactable=True/Reachable", "PoweredOn=True/On", "Healthy=False/ComponentCritical"},
		},
		"powered off, a warning": {
			provider: &testProvider{Powerstate: "off"},
			psus:     psu("Warning"),
			want:     []string{"Contactable=True/Reachable", "PoweredOn=False/Off", "Healthy=False/ComponentWarning"},
		},
		"a warning and a critical component is critical": {
			provider: &testProvider{Powerstate: "on"},
			psus:     append(psu("Warning"), psu("Critical")...),
			want:     []string{"Contactable=True/Reachable", "PoweredOn=True/On", "Healthy=False/ComponentCritical"},
		},
		"every component OK": {
			provider: &testProvider{Powerstate: "on"},
			psus:     append(psu("OK"), psu("OK")...),
			want:     []string{"Contactable=True/Reachable", "PoweredOn=True/On", "Healthy=True/ComponentsHealthy"},
		},
		"the BMC reports no health: no Healthy condition": {
			provider: &testProvider{Powerstate: "on"},
			psus:     []v1alpha2.PSU{{Model: "PWS-1K"}},
			want:     []string{"Contactable=True/Reachable", "PoweredOn=True/On"},
		},
		"a power state the BMC does not report": {
			provider: &testProvider{Powerstate: "PoweringOn"},
			want:     []string{"Contactable=True/Reachable", "PoweredOn=Unknown/Unknown"},
		},
		"the BMC does not answer": {
			provider: &testProvider{ErrOpen: errors.New("no route to host")},
			want:     []string{"Contactable=False/Unreachable", "PoweredOn=Unknown/Unknown"},
		},
		"the power state cannot be read": {
			provider: &testProvider{ErrPowerStateGet: errors.New("timeout")},
			want:     []string{"Contactable=False/Unreachable", "PoweredOn=Unknown/Unknown"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			hw := hardwareWithConnection()
			hw.Generation = 3
			now := metav1.Now()
			if tt.psus != nil {
				hw.Status.Attributes = &v1alpha2.HardwareAttributes{OutOfBand: &v1alpha2.Attributes{LastUpdated: &now, PSUs: tt.psus}}
			}
			cl := newInventoryTestClient(hw, createSecret())
			r := controller.NewHardwareReconciler(cl, events.NewFakeRecorder(8), newTestClient(tt.provider), time.Minute, 0, true)
			if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
				t.Fatalf("Reconcile() error = %v", err)
			}

			got := getHardware(t, cl, hw).Status.Conditions
			if diff := cmp.Diff(tt.want, conditionTriples(got)); diff != "" {
				t.Errorf("conditions (-want +got):\n%s", diff)
			}
			for _, c := range got {
				if c.ObservedGeneration != 3 || c.LastTransitionTime.IsZero() {
					t.Errorf("%s: observedGeneration = %d, lastTransitionTime = %v, want the Hardware's generation and a time", c.Type, c.ObservedGeneration, c.LastTransitionTime)
				}
			}
		})
	}
}

// An operation's names are the ones bmclib takes: ForceRestart is reset, and a boot device that is
// once and for UEFI is pxe, persistent=false, efi=true. A boot mode that is unset is the firmware of
// the Hardware the Job is for, or UEFI.
func TestOperationVocabulary(t *testing.T) {
	forceRestart := bmcv2.PowerOperationForceRestart
	powerCycle := bmcv2.PowerOperationPowerCycle
	graceful := bmcv2.PowerOperationGracefulShutdown
	boot := func(name bmcv2.BootDevice, override bmcv2.BootOverride, mode bmcv2.BootDeviceMode) bmcv2.Operation {
		return bmcv2.Operation{BootDevice: &bmcv2.BootDeviceOperation{Name: name, Override: override, Mode: mode}}
	}

	tests := map[string]struct {
		ops      []bmcv2.Operation
		firmware v1alpha2.FirmwareInterface // of the Hardware the Job is for; "" for a Job with a connection of its own
		want     []string
	}{
		"power and a boot device": {
			ops:  []bmcv2.Operation{{Power: &forceRestart}, boot(bmcv2.BootDevicePXE, bmcv2.BootOverrideOnce, bmcv2.BootDeviceModeUEFI)},
			want: []string{"PowerSet(reset)", "BootDeviceSet(pxe, persistent=false, efi=true)"},
		},
		"the other power operations": {
			ops:  []bmcv2.Operation{{Power: &powerCycle}, {Power: &graceful}},
			want: []string{"PowerSet(cycle)", "PowerSet(soft)", "PowerStateGet"},
		},
		"persistent BIOS boot": {
			ops:  []bmcv2.Operation{boot(bmcv2.BootDeviceUSBCDROM, bmcv2.BootOverridePersistent, bmcv2.BootDeviceModeBIOS)},
			want: []string{"BootDeviceSet(usb_cdrom, persistent=true, efi=false)"},
		},
		"unset mode of a Job without a Hardware is UEFI": {
			ops:  []bmcv2.Operation{boot(bmcv2.BootDeviceDisk, "", "")},
			want: []string{"BootDeviceSet(disk, persistent=false, efi=true)"},
		},
		"unset mode follows the Hardware's BIOS firmware": {
			ops:      []bmcv2.Operation{boot(bmcv2.BootDevicePXE, "", "")},
			firmware: v1alpha2.FirmwareInterfaceBIOS,
			want:     []string{"BootDeviceSet(pxe, persistent=false, efi=false)"},
		},
		"a set mode wins over the Hardware's firmware": {
			ops:      []bmcv2.Operation{boot(bmcv2.BootDevicePXE, "", bmcv2.BootDeviceModeUEFI)},
			firmware: v1alpha2.FirmwareInterfaceBIOS,
			want:     []string{"BootDeviceSet(pxe, persistent=false, efi=true)"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			job := newJob(tt.ops...)
			objs := []ctrlclient.Object{createSecret()}
			if tt.firmware == "" {
				job.Spec.Connection = newConnection("10.0.0.1")
			} else {
				hw := hardwareWithConnection()
				hw.Spec.Platform = &v1alpha2.Platform{Firmware: tt.firmware}
				job.Spec.HardwareRef = &bmcv2.SimpleReference{Name: hw.Name}
				objs = append(objs, hw)
			}
			cl := newClientBuilder().WithObjects(job).WithObjects(objs...).Build()
			provider := &testProvider{Powerstate: "off", PowerSetOK: true, BootdeviceOK: true}
			r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

			if _, err := r.Reconcile(context.Background(), jobRequest(job)); err != nil {
				t.Fatalf("Reconcile() error = %v", err)
			}
			got := getJob(t, cl, job)
			if !bmcv2.HasConditionStatus(got.Status.Conditions, bmcv2.ConditionTypeCompleted, bmcv2.ConditionStatusTrue) {
				t.Fatalf("conditions = %v, want the Job completed", conditionSummary(got.Status.Conditions))
			}
			if diff := cmp.Diff(tt.want, mustCalls(provider)); diff != "" {
				t.Errorf("BMC calls (-want +got):\n%s", diff)
			}
		})
	}
}
