package workflow

import (
	"context"
	"fmt"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/backend/kube"
	"github.com/tinkerbell/tinkerbell/pkg/journal"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// queueRequeue is how soon a queued Workflow looks again, in case the event that
// released it was missed.
const queueRequeue = 30 * time.Second

// started reports whether wf has left its initial state without finishing, so it holds its
// Hardware whatever its age or spec.disabled.
func started(wf *v1alpha2.Workflow) bool {
	st := wf.Status.Metadata.Workflow.State
	return st != 0 && !st.Terminal()
}

// blocks reports whether peer holds its Hardware against wf, a Workflow in its initial state. A
// peer being deleted never does. A started peer does, whatever its age or spec.disabled. A peer
// in the initial state does when it is older than wf, enabled and able to render: one that
// cannot render never starts, so it must not hold the Hardware.
func blocks(peer, wf *v1alpha2.Workflow) bool {
	if peer.DeletionTimestamp != nil {
		return false
	}
	if started(peer) {
		return true
	}
	if peer.Status.Metadata.Workflow.State != 0 || (peer.Spec.Disabled != nil && *peer.Spec.Disabled) {
		return false
	}
	return olderThan(peer, wf) && !peer.Status.HasCondition(v1alpha2.TemplateRenderedSuccess, metav1.ConditionFalse)
}

// holds reports whether wf, as an event, may still block a Workflow of its Hardware, so that the
// Workflows queued behind it have no reason to look again.
func holds(wf *v1alpha2.Workflow) bool {
	if wf.DeletionTimestamp != nil {
		return false
	}
	if started(wf) {
		return true
	}
	return wf.Status.Metadata.Workflow.State == 0 && (wf.Spec.Disabled == nil || !*wf.Spec.Disabled) &&
		!wf.Status.HasCondition(v1alpha2.TemplateRenderedSuccess, metav1.ConditionFalse)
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
	for _, key := range kube.WorkflowHardwareKeys(wf) {
		list := &v1alpha2.WorkflowList{}
		if err := r.client.List(ctx, list, ctrlclient.InNamespace(wf.Namespace), ctrlclient.MatchingFields{kube.WorkflowHardwareIndex: key}); err != nil {
			return nil, fmt.Errorf("listing Workflows of Hardware %s: %w", key, err)
		}
		out = append(out, list.Items...)
	}
	return out, nil
}

// blockingWorkflow returns the Workflow that holds a Hardware wf references, or nil when wf may
// start. A started Workflow is preferred, then the oldest.
func (r *Reconciler) blockingWorkflow(ctx context.Context, wf *v1alpha2.Workflow) (*v1alpha2.Workflow, error) {
	peers, err := r.hardwareWorkflows(ctx, wf)
	if err != nil {
		return nil, err
	}
	var blocker *v1alpha2.Workflow
	for i := range peers {
		p := &peers[i]
		if p.UID == wf.UID && p.Name == wf.Name || !blocks(p, wf) {
			continue
		}
		if blocker == nil || (started(p) && !started(blocker)) || (started(p) == started(blocker) && olderThan(p, blocker)) {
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

// wasQueued reports whether wf has a Queued condition.
func wasQueued(wf *v1alpha2.Workflow) bool {
	for _, c := range wf.Status.Conditions {
		if c.Type == v1alpha2.Queued {
			return true
		}
	}
	return false
}

// unqueue records that wf, which waited, no longer does. Rendering replaces the status, so this
// is called after it; the caller decides, from wasQueued before rendering, whether wf ever queued.
func (r *Reconciler) unqueue(wf *v1alpha2.Workflow) {
	wf.Status.SetConditionIfDifferent(v1alpha2.WorkflowCondition{
		Type:    v1alpha2.Queued,
		Status:  metav1.ConditionFalse,
		Reason:  v1alpha2.QueuedReasonStarted,
		Message: "no other Workflow holds the Hardware; started",
		Time:    &metav1.Time{Time: r.nowFunc()},
	})
}

// queuedPeers maps a Workflow event to the new Workflows of the same Hardware, so that one of
// them starts when wf no longer holds it. A Workflow that may still hold its Hardware maps to none.
func (r *Reconciler) queuedPeers(ctx context.Context, obj ctrlclient.Object) []reconcile.Request {
	if wf, ok := obj.(*v1alpha2.Workflow); ok && holds(wf) {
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
		if key == ctrlclient.ObjectKeyFromObject(wf) || seen[key] || p.Status.Metadata.Workflow.State != 0 || p.DeletionTimestamp != nil || (p.Spec.Disabled != nil && *p.Spec.Disabled) {
			continue
		}
		seen[key] = true
		reqs = append(reqs, reconcile.Request{NamespacedName: key})
	}
	return reqs
}
