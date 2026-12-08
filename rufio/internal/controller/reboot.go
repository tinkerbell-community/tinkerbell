package controller

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RebootAnnotation asks Rufio to reboot a Hardware through its BMC. Its value is "hard" (also
// when empty: power off, then on) or "soft" (an orderly shutdown, then on). Rufio runs the reboot
// as a bmc Job named <hardware>-reboot-<time>, owned by the Hardware, which records it.
const RebootAnnotation = "bmc.tinkerbell.org/reboot"

// rebootJobAnnotation marks a reboot Rufio took on and has not yet created the Job of. Its value
// is the Job's mode and name, "<mode>:<name>". The request is swapped for it in one optimistic
// write, and the Job created under that fixed name, so a request reboots the machine exactly
// once even when creating the Job fails and is retried.
const rebootJobAnnotation = "bmc.tinkerbell.org/reboot-job"

// maxRebootJobPrefix keeps the Job name within the 253 characters of an object name.
const maxRebootJobPrefix = 200

//+kubebuilder:rbac:groups=bmc.tinkerbell.org,resources=jobs,verbs=create

// reconcileReboot carries out the reboot hw's RebootAnnotation asks for. A request that cannot
// be carried out is removed, with a Warning event saying why.
func (r *HardwareReconciler) reconcileReboot(ctx context.Context, logger logr.Logger, hw *v1alpha2.Hardware) error {
	if value, requested := hw.Annotations[RebootAnnotation]; requested {
		if err := r.takeRebootRequest(ctx, hw, value); err != nil {
			return err
		}
	}

	pending, ok := hw.Annotations[rebootJobAnnotation]
	if !ok {
		return nil
	}

	return r.createRebootJob(ctx, logger, hw, pending)
}

// takeRebootRequest swaps the request for the pending marker, or drops a request that cannot be
// carried out.
func (r *HardwareReconciler) takeRebootRequest(ctx context.Context, hw *v1alpha2.Hardware, value string) error {
	base := hw.DeepCopy()
	delete(hw.Annotations, RebootAnnotation)

	_, valid := rebootOperations(value)
	hasBMC := hasBMCConnection(hw)
	disabled := jobsDisabled(hw)

	if valid && hasBMC && !disabled {
		mode := strings.ToLower(strings.TrimSpace(value))
		if mode == "" {
			mode = "hard"
		}

		hw.Annotations[rebootJobAnnotation] = mode + ":" + r.rebootJobName(hw)
	}

	if err := r.client.Patch(ctx, hw, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("taking the reboot request of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}

	switch {
	case !valid:
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "InvalidRebootRequest", "Reboot",
			"%s=%q is neither hard nor soft; nothing was done", RebootAnnotation, value)
	case !hasBMC:
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootWithoutBMC", "Reboot",
			"the Hardware has no BMC connection to reboot it with; nothing was done")
	case disabled:
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootJobsDisabled", "Reboot",
			"spec.bmc.jobs.disabled is true, so Rufio creates no bmc Job for the Hardware; nothing was done")
	}

	return nil
}

// createRebootJob creates the Job the pending marker names, which may already exist from an
// earlier attempt, and removes the marker.
func (r *HardwareReconciler) createRebootJob(ctx context.Context, logger logr.Logger, hw *v1alpha2.Hardware, pending string) error {
	mode, name, _ := strings.Cut(pending, ":")
	if jobsDisabled(hw) {
		// Disabled after the request was taken: the marker goes, the Job is not created.
		base := hw.DeepCopy()
		delete(hw.Annotations, rebootJobAnnotation)
		if err := r.client.Patch(ctx, hw, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("dropping the reboot of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
		}
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootJobsDisabled", "Reboot",
			"spec.bmc.jobs.disabled is true, so Rufio creates no bmc Job for the Hardware; nothing was done")

		return nil
	}
	operations, _ := rebootOperations(mode)

	job := &bmc.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: hw.Namespace,
			// Garbage collected with the Hardware.
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha2.GroupVersion.String(),
				Kind:       "Hardware",
				Name:       hw.Name,
				UID:        hw.UID,
			}},
		},
		Spec: bmc.JobSpec{
			HardwareRef: &bmc.SimpleReference{Name: hw.Name},
			Operations:  operations,
		},
	}

	if err := r.client.Create(ctx, job); err != nil && !apierrors.IsAlreadyExists(err) {
		r.recorder.Eventf(hw, nil, corev1.EventTypeWarning, "RebootFailed", "Reboot", "creating bmc Job %s, will retry: %v", name, err)

		return fmt.Errorf("creating the reboot Job of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}

	base := hw.DeepCopy()
	delete(hw.Annotations, rebootJobAnnotation)

	if err := r.client.Patch(ctx, hw, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("recording the reboot of Hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}

	logger.Info("rebooting the Hardware as requested", "job", name, "mode", mode)
	r.recorder.Eventf(hw, nil, corev1.EventTypeNormal, "RebootRequested", "Reboot", "rebooting through bmc Job %s", name)

	return nil
}

// rebootJobName is the name of a new reboot Job of hw: unique per request, and within the
// length of an object name however long the Hardware's name is.
func (r *HardwareReconciler) rebootJobName(hw *v1alpha2.Hardware) string {
	prefix := hw.Name
	if len(prefix) > maxRebootJobPrefix {
		prefix = strings.TrimRight(prefix[:maxRebootJobPrefix], "-.")
	}

	return fmt.Sprintf("%s-reboot-%s", prefix, strconv.FormatInt(r.nowFunc().UnixNano(), 36))
}

// jobsDisabled reports whether hw says no bmc Job is run on its BMC: spec.bmc.jobs.disabled, which
// upstream documents as "whether Job.bmc execution on the BMC is disabled". Rufio creates no
// reboot Job for such a Hardware, and the Job controller fails every other Job for it.
func jobsDisabled(hw *v1alpha2.Hardware) bool {
	return hw.Spec.BMC != nil && hw.Spec.BMC.Jobs != nil && hw.Spec.BMC.Jobs.Disabled != nil && *hw.Spec.BMC.Jobs.Disabled
}

// rebootOperations returns the BMC operations of a reboot request's value, and whether the value
// is one.
func rebootOperations(value string) ([]bmc.Operation, bool) {
	off := bmc.PowerOperationOff

	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "hard":
	case "soft":
		off = bmc.PowerOperationGracefulShutdown
	default:
		return nil, false
	}

	on := bmc.PowerOperationOn

	return []bmc.Operation{{Power: &off}, {Power: &on}}, true
}
