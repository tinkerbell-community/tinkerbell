package workflow

import (
	"context"
	"fmt"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/backend/kube"
	"github.com/tinkerbell/tinkerbell/pkg/journal"
	"github.com/tinkerbell/tinkerbell/tink/internal/engine"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// queueRequeue is how soon a queued Workflow looks again, in case the event that
// released it was missed.
const queueRequeue = 30 * time.Second

// started reports whether wf has started without finishing: it ran a boot operation or an Agent
// picked up a Task. Such a Workflow holds its Hardware whatever its age or its disabled annotation.
func started(wf *v1alpha2.Workflow) bool {
	return engine.Started(wf) && !engine.Finished(wf)
}

// cannotRender reports whether wf failed to render its Tasks, and so cannot start.
func cannotRender(wf *v1alpha2.Workflow) bool {
	return apimeta.IsStatusConditionFalse(wf.Status.Conditions, v1alpha2.TemplateRenderedSuccess)
}

// blocks reports whether peer holds its Hardware against wf, a Workflow that has not started. A
// peer being deleted or finished never does. A started peer does, whatever its age or its disabled
// annotation. A peer that has not started does when it is older than wf, enabled and able to render:
// one that cannot render never starts, so it must not hold the Hardware.
func blocks(peer, wf *v1alpha2.Workflow) bool {
	if peer.DeletionTimestamp != nil || engine.Finished(peer) {
		return false
	}
	if started(peer) {
		return true
	}
	if _, disabled := engine.Disabled(peer); disabled {
		return false
	}
	return olderThan(peer, wf) && !cannotRender(peer)
}

// holds reports whether wf, as an event, may still block a Workflow of its Hardware, so that the
// Workflows queued behind it have no reason to look again.
func holds(wf *v1alpha2.Workflow) bool {
	if wf.DeletionTimestamp != nil || engine.Finished(wf) {
		return false
	}
	if started(wf) {
		return true
	}
	_, disabled := engine.Disabled(wf)
	return !disabled && !cannotRender(wf)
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

// queue holds wf, a Workflow that must not touch its Hardware yet, before it starts, with a
// Queued condition that names blocker.
func (r *Reconciler) queue(ctx context.Context, wf, blocker *v1alpha2.Workflow) reconcile.Result {
	journal.Log(ctx, "workflow queued behind an older Workflow", "blocker", blocker.Namespace+"/"+blocker.Name)
	now := metav1.NewTime(r.nowFunc())
	apimeta.SetStatusCondition(&wf.Status.Conditions, metav1.Condition{
		Type:               v1alpha2.Queued,
		Status:             metav1.ConditionTrue,
		Reason:             v1alpha2.QueuedReasonWaitingForWorkflow,
		Message:            fmt.Sprintf("waiting for Workflow %s/%s, which targets the same Hardware, to finish", blocker.Namespace, blocker.Name),
		ObservedGeneration: wf.Generation,
		LastTransitionTime: now,
	})
	if apimeta.FindStatusCondition(wf.Status.Conditions, v1alpha2.WorkflowConditionSucceeded) == nil {
		engine.SetSucceeded(wf, metav1.ConditionUnknown, v1alpha2.ReasonPending, "", now)
	}
	return reconcile.Result{RequeueAfter: queueRequeue}
}

// unqueue records that wf, which waited, no longer does.
func (r *Reconciler) unqueue(wf *v1alpha2.Workflow, now metav1.Time) {
	if !apimeta.IsStatusConditionTrue(wf.Status.Conditions, v1alpha2.Queued) {
		return
	}
	apimeta.SetStatusCondition(&wf.Status.Conditions, metav1.Condition{
		Type:               v1alpha2.Queued,
		Status:             metav1.ConditionFalse,
		Reason:             v1alpha2.QueuedReasonStarted,
		Message:            "no other Workflow holds the Hardware; started",
		ObservedGeneration: wf.Generation,
		LastTransitionTime: now,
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
		if key == ctrlclient.ObjectKeyFromObject(wf) || seen[key] || engine.Started(p) || engine.Finished(p) || p.DeletionTimestamp != nil || disabled(p) {
			continue
		}
		seen[key] = true
		reqs = append(reqs, reconcile.Request{NamespacedName: key})
	}
	return reqs
}

func disabled(wf *v1alpha2.Workflow) bool {
	_, d := engine.Disabled(wf)
	return d
}

// hardwareWorkflowsOf maps a Hardware to the Workflows that reference it and have not started, so that
// one held by the Hardware's spec.workflows.disabled is released, or held, when the flag changes.
func (r *Reconciler) hardwareWorkflowsOf(ctx context.Context, obj ctrlclient.Object) []reconcile.Request {
	hw, ok := obj.(*v1alpha2.Hardware)
	if !ok {
		return nil
	}
	list := &v1alpha2.WorkflowList{}
	if err := r.client.List(ctx, list, ctrlclient.InNamespace(hw.Namespace), ctrlclient.MatchingFields{kube.WorkflowHardwareIndex: hw.Namespace + "/" + hw.Name}); err != nil {
		return nil // a held Workflow looks again on its own, the Hardware watch is the fast path only
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		wf := &list.Items[i]
		if engine.Started(wf) || engine.Finished(wf) || wf.DeletionTimestamp != nil {
			continue
		}
		reqs = append(reqs, reconcile.Request{NamespacedName: ctrlclient.ObjectKeyFromObject(wf)})
	}
	return reqs
}

// hardwareWorkflowsDisabled returns the Hardware, referenced by a Task of wf, that has
// spec.workflows.disabled, or "". A Hardware that does not exist is not disabled.
func (r *Reconciler) hardwareWorkflowsDisabled(ctx context.Context, wf *v1alpha2.Workflow) (string, error) {
	seen := map[string]bool{}
	for _, t := range wf.Spec.Tasks {
		ref := t.Target.HardwareRef
		if ref == nil || ref.Name == "" || seen[ref.Name] {
			continue
		}
		seen[ref.Name] = true
		hw := &v1alpha2.Hardware{}
		if err := r.client.Get(ctx, types.NamespacedName{Namespace: wf.Namespace, Name: ref.Name}, hw); err != nil {
			if kerrors.IsNotFound(err) {
				continue
			}
			return "", fmt.Errorf("reading Hardware %s: %w", ref.Name, err)
		}
		if hw.Spec.Workflows != nil && hw.Spec.Workflows.Disabled != nil && *hw.Spec.Workflows.Disabled {
			return ref.Name, nil
		}
	}
	return "", nil
}

// hardwareDisabledChanged reports whether an update changes spec.workflows.disabled of a Hardware.
func hardwareDisabledChanged(e event.UpdateEvent) bool {
	o, ok1 := e.ObjectOld.(*v1alpha2.Hardware)
	n, ok2 := e.ObjectNew.(*v1alpha2.Hardware)
	return ok1 && ok2 && hardwareWorkflowsOff(o) != hardwareWorkflowsOff(n)
}

// hardwareWorkflowsOff reports whether hw has spec.workflows.disabled.
func hardwareWorkflowsOff(hw *v1alpha2.Hardware) bool {
	return hw.Spec.Workflows != nil && hw.Spec.Workflows.Disabled != nil && *hw.Spec.Workflows.Disabled
}
