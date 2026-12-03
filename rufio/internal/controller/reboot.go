package controller

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RebootAnnotation asks Rufio to reboot a Hardware through its BMC. Its value is "hard" (also
// when empty: power off, then on) or "soft" (an orderly shutdown, then on). Rufio removes the
// annotation and runs the reboot as a bmc Job named <hardware>-reboot-<unix time>, which
// records it.
const RebootAnnotation = "bmc.tinkerbell.org/reboot"

//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=jobs,verbs=create

// reconcileReboot carries out the reboot hw's RebootAnnotation asks for. The annotation is
// removed first, with an optimistic lock, so that one request never reboots the machine twice;
// a request that cannot be carried out is removed too, with a Warning event saying why.
func (r *HardwareReconciler) reconcileReboot(ctx context.Context, logger logr.Logger, hw *v1alpha2.Hardware) error {
	value, requested := hw.Annotations[RebootAnnotation]
	if !requested {
		return nil
	}

	base := hw.DeepCopy()
	delete(hw.Annotations, RebootAnnotation)

	if err := r.client.Patch(ctx, hw, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("taking the reboot request of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}

	operations, ok := rebootOperations(value)

	switch {
	case !ok:
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "InvalidRebootRequest", "Reboot",
			"%s=%q is neither hard nor soft; nothing was done", RebootAnnotation, value)

		return nil
	case hw.Spec.BMC == nil || hw.Spec.BMC.Connection == nil:
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootWithoutBMC", "Reboot",
			"the Hardware has no BMC connection to reboot it with; nothing was done")

		return nil
	}

	job := &bmc.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("%s-reboot-%d", hw.Name, r.nowFunc().Unix()),
			Namespace: hw.Namespace,
		},
		Spec: bmc.JobSpec{
			HardwareRef: &bmc.SimpleReference{Name: hw.Name, Namespace: hw.Namespace},
			Operations:  operations,
		},
	}

	if err := r.client.Create(ctx, job); err != nil {
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootFailed", "Reboot", "creating bmc Job %s: %v", job.Name, err)

		return fmt.Errorf("creating the reboot Job of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}

	logger.Info("rebooting the Hardware as requested", "job", job.Name, "mode", value)
	r.recorder.Eventf(hw, nil, corev1.EventTypeNormal, "RebootRequested", "Reboot", "rebooting through bmc Job %s", job.Name)

	return nil
}

// rebootOperations returns the BMC operations of a reboot request's value, and whether the value
// is one.
func rebootOperations(value string) ([]bmc.Operations, bool) {
	off := bmc.PowerActionHardOff

	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "hard":
	case "soft":
		off = bmc.PowerActionSoftOff
	default:
		return nil, false
	}

	on := bmc.PowerActionOn

	return []bmc.Operations{{PowerAction: &off}, {PowerAction: &on}}, true
}
