package conversion

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func bmcTask(action bmcv1.Action) *bmcv1.Task {
	return &bmcv1.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "power-on", Namespace: "ns", UID: types.UID("task-uid")},
		Spec: bmcv1.TaskSpec{
			Task: action,
			Connection: bmcv1.Connection{
				Host:          "10.0.0.1",
				Port:          623,
				AuthSecretRef: corev1.SecretReference{Name: "creds", Namespace: "ns"},
			},
		},
	}
}

func powerAction(a bmcv1.PowerAction) *bmcv1.PowerAction { return &a }

// A v1alpha1 bmc Task becomes the v1alpha2 bmc Job that runs its action: same name and
// namespace, controlled by the Task, with the Task's BMC connection.
func TestTaskToV1Alpha2Job(t *testing.T) {
	task := bmcTask(bmcv1.Action{PowerAction: powerAction(bmcv1.PowerOn)})
	job, err := TaskToV1Alpha2Job(task)
	if err != nil {
		t.Fatal(err)
	}

	controller, block := true, true
	want := &bmcv2.Job{
		TypeMeta: metav1.TypeMeta{APIVersion: bmcv2.GroupVersion.String(), Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "power-on",
			Namespace: "ns",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion:         bmcv1.GroupVersion.String(),
				Kind:               "Task",
				Name:               "power-on",
				UID:                "task-uid",
				Controller:         &controller,
				BlockOwnerDeletion: &block,
			}},
		},
		Spec: bmcv2.JobSpec{
			Connection: &bmcv2.Connection{
				Host:                 "10.0.0.1",
				CredentialsSecretRef: &bmcv2.CredentialsSecretReference{Name: "creds"},
			},
			Operations: []bmcv2.Operation{{Power: ptr(bmcv2.PowerOperationOn)}},
		},
	}
	if diff := cmp.Diff(want, job); diff != "" {
		t.Errorf("TaskToV1Alpha2Job() (-want +got):\n%s", diff)
	}
}

// A Task runs one action. Should it set several, the one it ran is the first of: power,
// oneTimeBootDeviceAction, bootDevice, virtualMediaAction, networkBootConfig, secureBoot.
func TestTaskActionToV1Alpha2Operations(t *testing.T) {
	bootPXE := func(persistent, efi bool) bmcv2.Operation {
		op, _ := bootDeviceOperation(bmcv1.PXE, persistent, efi)
		return op
	}
	tests := map[string]struct {
		action bmcv1.Action
		want   []bmcv2.Operation
	}{
		"power": {
			action: bmcv1.Action{PowerAction: powerAction(bmcv1.PowerHardOff)},
			want:   []bmcv2.Operation{{Power: ptr(bmcv2.PowerOperationOff)}},
		},
		"bootDevice without efiBoot boots BIOS, as a Task did": {
			action: bmcv1.Action{BootDevice: &bmcv1.BootDeviceConfig{Device: bmcv1.PXE, Persistent: true}},
			want:   []bmcv2.Operation{bootPXE(true, false)},
		},
		"oneTimeBootDeviceAction sets its first device once": {
			action: bmcv1.Action{OneTimeBootDeviceAction: &bmcv1.OneTimeBootDeviceAction{Devices: []bmcv1.BootDevice{bmcv1.PXE, bmcv1.Disk}, EFIBoot: true}},
			want:   []bmcv2.Operation{bootPXE(false, true)},
		},
		"power goes before a boot device": {
			action: bmcv1.Action{PowerAction: powerAction(bmcv1.PowerOn), BootDevice: &bmcv1.BootDeviceConfig{Device: bmcv1.PXE}},
			want:   []bmcv2.Operation{{Power: ptr(bmcv2.PowerOperationOn)}},
		},
		"oneTimeBootDeviceAction goes before bootDevice": {
			action: bmcv1.Action{
				OneTimeBootDeviceAction: &bmcv1.OneTimeBootDeviceAction{Devices: []bmcv1.BootDevice{bmcv1.PXE}},
				BootDevice:              &bmcv1.BootDeviceConfig{Device: bmcv1.Disk, Persistent: true},
			},
			want: []bmcv2.Operation{bootPXE(false, false)},
		},
		"secureBoot that resets all keys and a database's keys is two operations": {
			action: bmcv1.Action{SecureBoot: &bmcv1.SecureBootAction{
				ResetKeys:         &bmcv1.SecureBootResetKeysAction{ResetType: "DeleteAllKeys"},
				DatabaseResetKeys: &bmcv1.SecureBootDatabaseResetKeysAction{Database: "db", ResetType: "ResetAllKeysToDefault"},
			}},
			want: []bmcv2.Operation{
				{SecureBoot: SecureBootToV1Alpha2(&bmcv1.SecureBootAction{ResetKeys: &bmcv1.SecureBootResetKeysAction{ResetType: "DeleteAllKeys"}})},
				{SecureBoot: SecureBootToV1Alpha2(&bmcv1.SecureBootAction{DatabaseResetKeys: &bmcv1.SecureBootDatabaseResetKeysAction{Database: "db", ResetType: "ResetAllKeysToDefault"}})},
			},
		},
		"power status has no operation": {
			action: bmcv1.Action{PowerAction: powerAction(bmcv1.PowerStatus)},
		},
		"oneTimeBootDeviceAction without a device has no operation": {
			action: bmcv1.Action{OneTimeBootDeviceAction: &bmcv1.OneTimeBootDeviceAction{}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, TaskActionToV1Alpha2Operations(tt.action)); diff != "" {
				t.Errorf("TaskActionToV1Alpha2Operations() (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTaskToV1Alpha2JobNotConvertible(t *testing.T) {
	tests := map[string]func(*bmcv1.Task){
		"an action without an operation": func(task *bmcv1.Task) {
			task.Spec.Task = bmcv1.Action{PowerAction: powerAction(bmcv1.PowerStatus)}
		},
		"no host": func(task *bmcv1.Task) { task.Spec.Connection.Host = "" },
		"a credentials Secret in another namespace": func(task *bmcv1.Task) {
			task.Spec.Connection.AuthSecretRef.Namespace = "other"
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			task := bmcTask(bmcv1.Action{PowerAction: powerAction(bmcv1.PowerOn)})
			mutate(task)
			job, err := TaskToV1Alpha2Job(task)
			if !IsNotConvertible(err) {
				t.Fatalf("TaskToV1Alpha2Job() = %v, %v, want a NotConvertibleError", job, err)
			}
		})
	}
}
