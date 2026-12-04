package workflow

import (
	"context"
	"fmt"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/journal"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// WorkflowHardwareIndex indexes Workflows by every Hardware their Tasks reference
// (spec.tasks[].hardware.hardwareRef), as "namespace/name". A Hardware is always in
// its Workflow's namespace.
const WorkflowHardwareIndex = ".spec.tasks.hardware.hardwareRef"

// queueRequeue is how soon a queued Workflow looks again, in case the event that
// released it was missed.
const queueRequeue = 30 * time.Second

// WorkflowHardwareKeys returns the index keys of the Hardware a Workflow references.
func WorkflowHardwareKeys(obj ctrlclient.Object) []string {
	wf, ok := obj.(*v1alpha2.Workflow)
	if !ok {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	for _, t := range wf.Spec.Tasks {
		if t.Hardware == nil || t.Hardware.HardwareRef == nil || t.Hardware.HardwareRef.Name == "" {
			continue
		}
		k := wf.Namespace + "/" + t.Hardware.HardwareRef.Name
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

// blocksOthers reports whether wf holds its Hardware: it has not finished and is not disabled
// or being deleted.
func blocksOthers(wf *v1alpha2.Workflow) bool {
	if wf.DeletionTimestamp != nil || (wf.Spec.Disabled != nil && *wf.Spec.Disabled) {
		return false
	}
	return !wf.Status.Metadata.Workflow.State.Terminal()
}

// olderThan reports whether a was created before b, ties broken by name.
func olderThan(a, b *v1alpha2.Workflow) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	return a.Name < b.Name
}

// hardwareWorkflows returns the Workflows that reference any Hardware wf references, wf included.
func (r *Reconciler) hardwareWorkflows(ctx context.Context, wf *v1alpha2.Workflow) ([]v1alpha2.Workflow, error) {
	var out []v1alpha2.Workflow
	for _, key := range WorkflowHardwareKeys(wf) {
		list := &v1alpha2.WorkflowList{}
		if err := r.client.List(ctx, list, ctrlclient.InNamespace(wf.Namespace), ctrlclient.MatchingFields{WorkflowHardwareIndex: key}); err != nil {
			return nil, fmt.Errorf("listing Workflows of Hardware %s: %w", key, err)
		}
		out = append(out, list.Items...)
	}
	return out, nil
}

// blockingWorkflow returns the oldest Workflow older than wf that holds any Hardware wf
// references, or nil when wf may start.
func (r *Reconciler) blockingWorkflow(ctx context.Context, wf *v1alpha2.Workflow) (*v1alpha2.Workflow, error) {
	peers, err := r.hardwareWorkflows(ctx, wf)
	if err != nil {
		return nil, err
	}
	var blocker *v1alpha2.Workflow
	for i := range peers {
		p := &peers[i]
		if p.UID == wf.UID && p.Name == wf.Name || !blocksOthers(p) || !olderThan(p, wf) {
			continue
		}
		if blocker == nil || olderThan(p, blocker) {
			blocker = p
		}
	}
	return blocker, nil
}

// queue holds wf, a new Workflow that must not touch its Hardware yet, in its initial state
// with a Queued condition that names blocker.
func (r *Reconciler) queue(ctx context.Context, stored, wf, blocker *v1alpha2.Workflow) (reconcile.Result, error) {
	journal.Log(ctx, "workflow queued behind an older Workflow", "blocker", blocker.Namespace+"/"+blocker.Name)
	wf.Status.SetConditionIfDifferent(v1alpha2.WorkflowCondition{
		Type:    v1alpha2.Queued,
		Status:  metav1.ConditionTrue,
		Reason:  v1alpha2.QueuedReasonWaitingForWorkflow,
		Message: fmt.Sprintf("waiting for Workflow %s/%s, which targets the same Hardware, to finish", blocker.Namespace, blocker.Name),
		Time:    &metav1.Time{Time: r.nowFunc()},
	})
	return reconcile.Result{RequeueAfter: queueRequeue}, mergePatchStatus(ctx, r.client, stored, wf)
}

// queuedPeers maps a Workflow event to the new Workflows of the same Hardware, so that one of
// them starts when wf no longer holds it. A Workflow that still holds its Hardware maps to none.
func (r *Reconciler) queuedPeers(ctx context.Context, obj ctrlclient.Object) []reconcile.Request {
	if wf, ok := obj.(*v1alpha2.Workflow); ok && blocksOthers(wf) {
		return nil
	}
	return r.waitingPeers(ctx, obj)
}

// waitingPeers maps a Workflow event to the new Workflows of the same Hardware.
func (r *Reconciler) waitingPeers(ctx context.Context, obj ctrlclient.Object) []reconcile.Request {
	wf, ok := obj.(*v1alpha2.Workflow)
	if !ok {
		return nil
	}
	peers, err := r.hardwareWorkflows(ctx, wf)
	if err != nil {
		return nil // the queued Workflows look again on their own
	}
	var reqs []reconcile.Request
	seen := map[types.NamespacedName]bool{}
	for i := range peers {
		p := &peers[i]
		key := types.NamespacedName{Namespace: p.Namespace, Name: p.Name}
		if key == ctrlclient.ObjectKeyFromObject(wf) || seen[key] || p.Status.Metadata.Workflow.State != 0 || !blocksOthers(p) {
			continue
		}
		seen[key] = true
		reqs = append(reqs, reconcile.Request{NamespacedName: key})
	}
	return reqs
}
