package conversion

import (
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AnnotationTaskJob is set on a deprecated bmc.tinkerbell.org/v1alpha1 Task that Rufio translated
// into a v1alpha2 bmc Job, to the Job's name. v1alpha2 has no bmc Task: the Job runs the Task's
// action, and the Task follows the Job's status.
const AnnotationTaskJob = "bmc.tinkerbell.org/job"

// TaskToV1Alpha2Job translates a v1alpha1 bmc Task into the v1alpha2 bmc Job that runs its action:
// a Job of the Task's name and namespace, controlled by the Task, with the Task's BMC connection
// and the operations of its action (TaskActionToV1Alpha2Operations).
//
// It returns a NotConvertibleError for a Task that v1alpha2 cannot express: an action without an
// operation (a power "status"), a connection without a host, or one that MachineConnectionToV1Alpha2InNamespace
// cannot convert (such as a Secret in another namespace).
func TaskToV1Alpha2Job(task *bmcv1.Task) (*bmcv2.Job, error) {
	ops := TaskActionToV1Alpha2Operations(task.Spec.Task)
	if len(ops) == 0 {
		return nil, notConvertible("bmc Task %s/%s: its action has no v1alpha2 operation", task.Namespace, task.Name)
	}
	if task.Spec.Connection.Host == "" {
		return nil, notConvertible("bmc Task %s/%s: its connection has no host", task.Namespace, task.Name)
	}
	conn, err := MachineConnectionToV1Alpha2InNamespace(task.Spec.Connection, task.Namespace)
	if err != nil {
		return nil, err
	}
	job := &bmcv2.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      task.Name,
			Namespace: task.Namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion:         bmcv1.GroupVersion.String(),
				Kind:               "Task",
				Name:               task.Name,
				UID:                task.UID,
				Controller:         ptr(true),
				BlockOwnerDeletion: ptr(true),
			}},
		},
		Spec: bmcv2.JobSpec{Connection: conn, Operations: ops},
	}
	job.SetGroupVersionKind(bmcv2.GroupVersion.WithKind("Job"))
	return job, nil
}

// TaskActionToV1Alpha2Operations returns the operations that perform the action a v1alpha1 bmc
// Task runs, or none if v1alpha2 has none for it (a power "status", a boot device it does not
// know). A Task runs one action: should it set several fields, the one it runs is the first of
// powerAction, oneTimeBootDeviceAction, bootDevice, virtualMediaAction, networkBootConfig and
// secureBoot. A boot device that is not efiBoot boots BIOS, as a Task always did.
func TaskActionToV1Alpha2Operations(a bmcv1.Action) []bmcv2.Operation {
	var only bmcv1.Action
	switch {
	case a.PowerAction != nil:
		only.PowerAction = a.PowerAction
	case a.OneTimeBootDeviceAction != nil: //nolint:staticcheck // converting the deprecated field
		only.OneTimeBootDeviceAction = a.OneTimeBootDeviceAction //nolint:staticcheck // converting the deprecated field
	case a.BootDevice != nil:
		only.BootDevice = a.BootDevice
	case a.VirtualMediaAction != nil:
		only.VirtualMediaAction = a.VirtualMediaAction
	case a.NetworkBootConfig != nil:
		only.NetworkBootConfig = a.NetworkBootConfig
	case a.SecureBoot != nil:
		only.SecureBoot = a.SecureBoot
	default:
		return nil
	}
	return actionsToOperations([]bmcv1.Action{only})
}

// HardwareBootDeviceMode returns the boot device mode a BMC operation boots hw with: BIOS when its
// firmware is BIOS (see HardwareFirmwareMode), UEFI otherwise, and for no Hardware.
func HardwareBootDeviceMode(hw *v1alpha2.Hardware) bmcv2.BootDeviceMode {
	if hw != nil && HardwareFirmwareMode(hw) == v1alpha2.FirmwareInterfaceBIOS {
		return bmcv2.BootDeviceModeBIOS
	}
	return bmcv2.BootDeviceModeUEFI
}

// WithBootDeviceMode returns copies of ops whose boot device operations that set no mode have mode.
// It returns nil for no operations.
func WithBootDeviceMode(ops []bmcv2.Operation, mode bmcv2.BootDeviceMode) []bmcv2.Operation {
	if len(ops) == 0 {
		return nil
	}
	out := make([]bmcv2.Operation, len(ops))
	for i := range ops {
		out[i] = *ops[i].DeepCopy()
		if bd := out[i].BootDevice; bd != nil && bd.Mode == "" {
			bd.Mode = mode
		}
	}
	return out
}
