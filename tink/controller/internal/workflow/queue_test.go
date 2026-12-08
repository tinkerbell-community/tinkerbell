package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/tink/internal/engine"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var queueEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// qstate is how far a Workflow of the queue tests got.
type qstate int

const (
	qNew qstate = iota
	qRunning
	qSucceeded
	qFailed
	qTimedOut
)

// queueWorkflow is a native Workflow created at queueEpoch+age that runs one Task on each Hardware named,
// in the state given: new, started and running, or finished.
func queueWorkflow(name string, age time.Duration, state qstate, hardware ...string) *v1alpha2.Workflow {
	wf := &v1alpha2.Workflow{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", UID: types.UID(name + "-uid"),
			CreationTimestamp: metav1.NewTime(queueEpoch.Add(age)),
		},
	}
	for i, hw := range hardware {
		wf.Spec.Tasks = append(wf.Spec.Tasks, v1alpha2.WorkflowTask{
			Name:    fmt.Sprintf("t%d", i),
			TaskRef: &v1alpha2.SimpleReference{Name: "queue-task"},
			Target:  v1alpha2.WorkflowTaskTarget{HardwareRef: &v1alpha2.SimpleReference{Name: hw}},
		})
	}
	start := metav1.NewTime(queueEpoch.Add(age))
	switch state {
	case qNew:
	case qRunning:
		wf.Status.StartTime = &start
		wf.Status.Conditions = []metav1.Condition{{Type: v1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionUnknown, Reason: v1alpha2.ReasonRunning, LastTransitionTime: start}}
	case qSucceeded:
		wf.Status.StartTime = &start
		wf.Status.Conditions = []metav1.Condition{{Type: v1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionTrue, Reason: v1alpha2.ReasonSucceeded, LastTransitionTime: start}}
	case qFailed, qTimedOut:
		reason := v1alpha2.ReasonActionFailed
		if state == qTimedOut {
			reason = v1alpha2.ReasonTimedOut
		}
		wf.Status.StartTime = &start
		wf.Status.Conditions = []metav1.Condition{{Type: v1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionFalse, Reason: reason, LastTransitionTime: start}}
	}
	return wf
}

// disable marks wf disabled.
func disable(wf *v1alpha2.Workflow) *v1alpha2.Workflow {
	wf.Annotations = map[string]string{engine.AnnotationDisabled: "maintenance"}
	return wf
}

func queueObjects(wfs ...*v1alpha2.Workflow) []client.Object {
	objs := []client.Object{
		&v1alpha2.Task{
			ObjectMeta: metav1.ObjectMeta{Name: "queue-task", Namespace: "default"},
			Spec:       v1alpha2.TaskSpec{Actions: []v1alpha2.Action{{Name: "a", Image: "alpine"}}},
		},
	}
	for _, hw := range []string{"hw-a", "hw-b"} {
		objs = append(objs, &v1alpha2.Hardware{ObjectMeta: metav1.ObjectMeta{Name: hw, Namespace: "default"}, Spec: v1alpha2.HardwareSpec{Agent: &v1alpha2.Agent{ID: "agent-" + hw}}})
	}
	for _, wf := range wfs {
		objs = append(objs, wf)
	}
	return objs
}

func TestReconcileWorkflowQueue(t *testing.T) {
	tests := map[string]struct {
		workflows []*v1alpha2.Workflow
		target    string
		// wantBlocker is the Workflow the target waits for; empty when it starts.
		wantBlocker string
	}{
		"older Workflow running": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qRunning, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:      "second",
			wantBlocker: "default/first",
		},
		"older Workflow itself queued": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qNew, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:      "second",
			wantBlocker: "default/first",
		},
		"older Workflow pending": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qRunning, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:      "second",
			wantBlocker: "default/first",
		},
		"older Workflow succeeded": {
			workflows: []*v1alpha2.Workflow{queueWorkflow("first", 0, qSucceeded, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:    "second",
		},
		"older Workflow failed": {
			workflows: []*v1alpha2.Workflow{queueWorkflow("first", 0, qFailed, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:    "second",
		},
		"older Workflow timed out": {
			workflows: []*v1alpha2.Workflow{queueWorkflow("first", 0, qTimedOut, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:    "second",
		},
		"older Workflow on other Hardware": {
			workflows: []*v1alpha2.Workflow{queueWorkflow("first", 0, qRunning, "hw-b"), queueWorkflow("second", time.Minute, qNew, "hw-a")},
			target:    "second",
		},
		"older Workflow disabled but not started": {
			workflows: []*v1alpha2.Workflow{
				func() *v1alpha2.Workflow {
					w := queueWorkflow("first", 0, qNew, "hw-a")
					w = disable(w)
					return w
				}(),
				queueWorkflow("second", time.Minute, qNew, "hw-a"),
			},
			target: "second",
		},
		"older Workflow running but disabled still blocks": {
			workflows: []*v1alpha2.Workflow{
				func() *v1alpha2.Workflow {
					w := queueWorkflow("first", 0, qRunning, "hw-a")
					w = disable(w)
					return w
				}(),
				queueWorkflow("second", time.Minute, qNew, "hw-a"),
			},
			target:      "second",
			wantBlocker: "default/first",
		},
		"newer Workflow running blocks an older unstarted one": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qNew, "hw-a"), queueWorkflow("second", time.Minute, qRunning, "hw-a")},
			target:      "first",
			wantBlocker: "default/second",
		},
		"same creation time, started one with the later name blocks": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("a", 0, qNew, "hw-a"), queueWorkflow("b", 0, qRunning, "hw-a")},
			target:      "a",
			wantBlocker: "default/b",
		},
		"a started Workflow is preferred over an older unstarted one": {
			workflows: []*v1alpha2.Workflow{
				queueWorkflow("oldest", 0, qNew, "hw-a"),
				queueWorkflow("running", time.Minute, qRunning, "hw-a"),
				queueWorkflow("target", time.Hour, qNew, "hw-a"),
			},
			target:      "target",
			wantBlocker: "default/running",
		},
		"older unstarted Workflow that cannot render does not block": {
			workflows: []*v1alpha2.Workflow{
				func() *v1alpha2.Workflow {
					w := queueWorkflow("first", 0, qNew, "hw-a")
					w.Status.Conditions = []metav1.Condition{{Type: v1alpha2.TemplateRenderedSuccess, Status: metav1.ConditionFalse, Reason: v1alpha2.ReasonRenderFailed, Message: "task missing"}}
					return w
				}(),
				queueWorkflow("second", time.Minute, qNew, "hw-a"),
			},
			target: "second",
		},
		"same creation time, name breaks the tie": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("a", 0, qRunning, "hw-a"), queueWorkflow("b", 0, qNew, "hw-a")},
			target:      "b",
			wantBlocker: "default/a",
		},
		"multi Hardware blocked by the second Hardware": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qRunning, "hw-b"), queueWorkflow("second", time.Minute, qNew, "hw-a", "hw-b")},
			target:      "second",
			wantBlocker: "default/first",
		},
		"multi Hardware blocked by the first Hardware": {
			workflows:   []*v1alpha2.Workflow{queueWorkflow("first", 0, qRunning, "hw-a"), queueWorkflow("second", time.Minute, qNew, "hw-a", "hw-b")},
			target:      "second",
			wantBlocker: "default/first",
		},
		"multi Hardware names the oldest blocker": {
			workflows: []*v1alpha2.Workflow{
				queueWorkflow("young", time.Minute, qRunning, "hw-b"),
				queueWorkflow("old", 0, qRunning, "hw-a"),
				queueWorkflow("third", time.Hour, qNew, "hw-a", "hw-b"),
			},
			target:      "third",
			wantBlocker: "default/old",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := NewReconciler(GetFakeClientBuilder().WithObjects(queueObjects(tt.workflows...)...).Build(), fakeReferences{})
			r.nowFunc = TestTime.Now
			key := types.NamespacedName{Name: tt.target, Namespace: "default"}

			res, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
			if err != nil {
				t.Fatal(err)
			}
			got := &v1alpha2.Workflow{}
			if err := r.client.Get(context.Background(), key, got); err != nil {
				t.Fatal(err)
			}
			cond := queuedCondition(got)
			if tt.wantBlocker == "" {
				if cond != nil {
					t.Fatalf("Queued condition = %+v; want none for a Workflow that never queued", cond)
				}
				if len(got.Status.Tasks) != 1 || got.Status.Tasks[0].State != v1alpha2.WorkflowTaskStateWaitingForAgent {
					t.Fatalf("tasks = %+v; want the Workflow rendered and released", got.Status.Tasks)
				}
				return
			}
			if len(got.Status.Tasks) != 0 || engine.Started(got) {
				t.Fatalf("tasks = %d, started %v; want an untouched new Workflow", len(got.Status.Tasks), engine.Started(got))
			}
			if c := condition(got, v1alpha2.WorkflowConditionSucceeded); c == nil || c.Status != metav1.ConditionUnknown || c.Reason != v1alpha2.ReasonPending {
				t.Fatalf("Succeeded = %+v; want Unknown/%s while queued", c, v1alpha2.ReasonPending)
			}
			if cond == nil {
				t.Fatal("no Queued condition")
			}
			if cond.Status != metav1.ConditionTrue || cond.Reason != string(v1alpha2.QueuedReasonWaitingForWorkflow) || !strings.Contains(cond.Message, tt.wantBlocker) {
				t.Fatalf("condition = %+v; want True/%s naming %s", cond, v1alpha2.QueuedReasonWaitingForWorkflow, tt.wantBlocker)
			}
			if res.RequeueAfter <= 0 {
				t.Fatalf("result = %+v; want a requeue", res)
			}
		})
	}
}

// A queued Workflow starts, and sets Queued to False, once the Workflow it waited for finishes.
func TestReconcileWorkflowQueueReleases(t *testing.T) {
	first := queueWorkflow("first", 0, qRunning, "hw-a")
	second := queueWorkflow("second", time.Minute, qNew, "hw-a")
	r := NewReconciler(GetFakeClientBuilder().WithObjects(queueObjects(first, second)...).Build(), fakeReferences{})
	r.nowFunc = TestTime.Now
	ctx := context.Background()
	key := client.ObjectKeyFromObject(second)

	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := &v1alpha2.Workflow{}
	if err := r.client.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if queuedCondition(got) == nil {
		t.Fatal("not queued")
	}

	fresh := &v1alpha2.Workflow{}
	if err := r.client.Get(ctx, client.ObjectKeyFromObject(first), fresh); err != nil {
		t.Fatal(err)
	}
	engine.SetSucceeded(fresh, metav1.ConditionTrue, v1alpha2.ReasonSucceeded, "", metav1.NewTime(TestTime.Now()))
	if err := r.client.Status().Update(ctx, fresh); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := r.client.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if c := queuedCondition(got); c == nil || c.Status != metav1.ConditionFalse || c.Reason != v1alpha2.QueuedReasonStarted || len(got.Status.Tasks) != 1 {
		t.Fatalf("condition = %+v, tasks = %+v; want started with Queued False/%s", c, got.Status.Tasks, v1alpha2.QueuedReasonStarted)
	}
}

func queuedCondition(wf *v1alpha2.Workflow) *metav1.Condition {
	return condition(wf, v1alpha2.Queued)
}

// A finished Workflow queues the Workflows waiting for its Hardware.
func TestQueuedPeers(t *testing.T) {
	done := queueWorkflow("done", 0, qSucceeded, "hw-a", "hw-b")
	waitingA := queueWorkflow("waiting-a", time.Minute, qNew, "hw-a")
	waitingB := queueWorkflow("waiting-b", time.Minute, qNew, "hw-b")
	running := queueWorkflow("running", time.Minute, qRunning, "hw-a")
	off := queueWorkflow("off", time.Minute, qNew, "hw-a")
	off = disable(off)
	other := queueWorkflow("other", time.Minute, qNew, "hw-c")
	r := NewReconciler(GetFakeClientBuilder().WithObjects(queueObjects(done, waitingA, waitingB, running, off, other)...).Build(), fakeReferences{})

	got := map[string]bool{}
	for _, req := range r.queuedPeers(context.Background(), done) {
		got[req.Name] = true
	}
	if len(got) != 2 || !got["waiting-a"] || !got["waiting-b"] {
		t.Fatalf("peers = %v; want waiting-a and waiting-b", got)
	}

	// A Workflow that still blocks the others does not release them.
	if peers := r.queuedPeers(context.Background(), running); len(peers) != 0 {
		t.Fatalf("peers of a running Workflow = %v; want none", peers)
	}
}

// A Workflow that cannot render records why in TemplateRenderedSuccess, keeps retrying, and
// records success once it renders.
func TestReconcileWorkflowRenderCondition(t *testing.T) {
	ctx := context.Background()
	wf := queueWorkflow("only", 0, qNew, "hw-a")
	wf.Spec.Tasks[0].TaskRef.Name = "late-task"
	r := NewReconciler(GetFakeClientBuilder().WithObjects(queueObjects(wf)...).Build(), fakeReferences{})
	r.nowFunc = TestTime.Now
	key := client.ObjectKeyFromObject(wf)

	res, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
	if err != nil || res.RequeueAfter != renderRetry {
		t.Fatalf("result = %+v, %v; want a retry after %v without an error", res, err, renderRetry)
	}
	got := &v1alpha2.Workflow{}
	if err := r.client.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if c := condition(got, v1alpha2.TemplateRenderedSuccess); c == nil || c.Status != metav1.ConditionFalse || c.Reason != v1alpha2.ReasonRenderFailed || engine.Started(got) {
		t.Fatalf("conditions = %+v; want TemplateRenderedSuccess False/%s and a Workflow that has not started", got.Status.Conditions, v1alpha2.ReasonRenderFailed)
	}

	late := &v1alpha2.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "late-task", Namespace: "default"},
		Spec:       v1alpha2.TaskSpec{Actions: []v1alpha2.Action{{Name: "a", Image: "alpine"}}},
	}
	if err := r.client.Create(ctx, late); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := r.client.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if c := condition(got, v1alpha2.TemplateRenderedSuccess); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("conditions = %+v; want TemplateRenderedSuccess True", got.Status.Conditions)
	}
}

// The watch mapping wakes the queued Workflows when a started peer finishes or is deleted, and
// when an unstarted older peer stops blocking.
func TestQueuedPeersFollowTheBlockingRule(t *testing.T) {
	now := metav1.NewTime(queueEpoch)
	waiting := queueWorkflow("waiting", time.Hour, qNew, "hw-a")
	tests := map[string]struct {
		event *v1alpha2.Workflow
		want  bool
	}{
		"started peer running": {event: queueWorkflow("p", 0, qRunning, "hw-a")},
		"started peer running, disabled": {event: func() *v1alpha2.Workflow {
			w := queueWorkflow("p", 0, qRunning, "hw-a")
			w = disable(w)
			return w
		}()},
		"started peer, younger than the waiting one, running": {event: queueWorkflow("p", 2*time.Hour, qRunning, "hw-a")},
		"started peer finished":                               {event: queueWorkflow("p", 0, qSucceeded, "hw-a"), want: true},
		"started peer being deleted": {event: func() *v1alpha2.Workflow {
			w := queueWorkflow("p", 0, qRunning, "hw-a")
			w.DeletionTimestamp = &now
			return w
		}(), want: true},
		"unstarted older peer": {event: queueWorkflow("p", 0, qNew, "hw-a")},
		"unstarted older peer disabled": {event: func() *v1alpha2.Workflow {
			w := queueWorkflow("p", 0, qNew, "hw-a")
			w = disable(w)
			return w
		}(), want: true},
		"unstarted older peer cannot render": {event: func() *v1alpha2.Workflow {
			w := queueWorkflow("p", 0, qNew, "hw-a")
			w.Status.Conditions = []metav1.Condition{{Type: v1alpha2.TemplateRenderedSuccess, Status: metav1.ConditionFalse, Reason: v1alpha2.ReasonRenderFailed}}
			return w
		}(), want: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := NewReconciler(GetFakeClientBuilder().WithObjects(queueObjects(waiting)...).Build(), fakeReferences{})
			got := r.queuedPeers(context.Background(), tt.event)
			if tt.want != (len(got) == 1 && got[0].Name == "waiting") || len(got) > 1 {
				t.Fatalf("peers = %v; want woken = %v", got, tt.want)
			}
		})
	}
}
