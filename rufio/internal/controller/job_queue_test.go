package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var queueEpoch = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// queuedJob returns a Job named name, created age before queueEpoch, for host.
func queuedJob(name, host string, age time.Duration) *bmcv2.Job {
	job := newJob(powerOp(bmcv2.PowerActionOn))
	job.Name = name
	job.CreationTimestamp = metav1.NewTime(queueEpoch.Add(-age).Truncate(time.Second))
	job.Spec.Connection = newConnection(host)
	return job
}

func started(job *bmcv2.Job) *bmcv2.Job {
	now := metav1.NewTime(queueEpoch)
	job.Status.StartTime = &now
	return job
}

func TestJobsOfOneBMCRunOneAtATime(t *testing.T) {
	tests := map[string]struct {
		jobs        []*bmcv2.Job
		reconcile   string
		wantWaiting string // the Job it waits for; empty: it runs
	}{
		"the oldest runs": {
			jobs:      []*bmcv2.Job{queuedJob("old", "10.0.0.1", time.Hour), queuedJob("new", "10.0.0.1", time.Minute)},
			reconcile: "old",
		},
		"a newer one waits for the oldest": {
			jobs:        []*bmcv2.Job{queuedJob("old", "10.0.0.1", time.Hour), queuedJob("new", "10.0.0.1", time.Minute)},
			reconcile:   "new",
			wantWaiting: "old",
		},
		"the name breaks a tie": {
			jobs:        []*bmcv2.Job{queuedJob("a", "10.0.0.1", time.Hour), queuedJob("b", "10.0.0.1", time.Hour)},
			reconcile:   "b",
			wantWaiting: "a",
		},
		"a started Job is not overtaken by an older unstarted one": {
			jobs:        []*bmcv2.Job{queuedJob("old", "10.0.0.1", time.Hour), started(queuedJob("new", "10.0.0.1", time.Minute))},
			reconcile:   "old",
			wantWaiting: "new",
		},
		"another BMC does not matter": {
			jobs:      []*bmcv2.Job{queuedJob("old", "10.0.0.1", time.Hour), queuedJob("new", "10.0.0.2", time.Minute)},
			reconcile: "new",
		},
		"finished Jobs do not matter": {
			jobs: []*bmcv2.Job{func() *bmcv2.Job {
				j := queuedJob("old", "10.0.0.1", time.Hour)
				j.Status.Conditions = []bmcv2.Condition{{Type: bmcv2.ConditionTypeCompleted, Status: bmcv2.ConditionStatusTrue}}
				return j
			}(), queuedJob("new", "10.0.0.1", time.Minute)},
			reconcile: "new",
		},
		"the same Hardware is the same BMC": {
			jobs: []*bmcv2.Job{
				func() *bmcv2.Job {
					j := queuedJob("old", "", time.Hour)
					j.Spec.Connection = nil
					j.Spec.HardwareRef = &bmcv2.SimpleReference{Namespace: "test-namespace", Name: "hw"}
					return j
				}(),
				func() *bmcv2.Job {
					j := queuedJob("new", "", time.Minute)
					j.Spec.Connection = nil
					j.Spec.HardwareRef = &bmcv2.SimpleReference{Namespace: "test-namespace", Name: "hw"}
					return j
				}(),
			},
			reconcile:   "new",
			wantWaiting: "old",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b := newClientBuilder().WithObjects(createSecret())
			for _, j := range tt.jobs {
				b = b.WithObjects(j)
			}
			cl := b.Build()
			provider := &testProvider{Powerstate: "on", PowerSetOK: true}
			r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

			var target *bmcv2.Job
			for _, j := range tt.jobs {
				if j.Name == tt.reconcile {
					target = j
				}
			}
			result, err := r.Reconcile(context.Background(), jobRequest(target))
			got := getJob(t, cl, target)
			queued := condition(got.Status.Conditions, bmcv2.ConditionTypeQueued)
			calls, opens := provider.recorded()

			if tt.wantWaiting == "" {
				if queued != nil && queued.Status == bmcv2.ConditionStatusTrue {
					t.Errorf("Queued = %+v, want the Job to run", queued)
				}
				// Hardware-only Jobs have no BMC to run against here, which is not under test.
				if target.Spec.Connection != nil && len(calls) == 0 {
					t.Errorf("no BMC calls, err = %v: the Job did not run", err)
				}
				return
			}
			if err != nil || result.RequeueAfter <= 0 {
				t.Errorf("Reconcile() = %+v, %v, want a requeue", result, err)
			}
			if queued == nil || queued.Status != bmcv2.ConditionStatusTrue || !strings.Contains(queued.Message, "test-namespace/"+tt.wantWaiting) {
				t.Errorf("Queued = %+v, want True naming %s", queued, tt.wantWaiting)
			}
			if len(calls) != 0 || opens != 0 {
				t.Errorf("BMC calls = %v: a waiting Job must not touch the BMC", calls)
			}
			if got.Status.StartTime != nil {
				t.Errorf("startTime = %v, want none while waiting", got.Status.StartTime)
			}
		})
	}
}

func TestQueuedJobRunsOnceTheOneAheadFinishes(t *testing.T) {
	old := queuedJob("old", "10.0.0.1", time.Hour)
	next := queuedJob("new", "10.0.0.1", time.Minute)
	cl := newClientBuilder().WithObjects(createSecret(), old, next).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

	if _, err := r.Reconcile(context.Background(), jobRequest(next)); err != nil {
		t.Fatal(err)
	}
	if q := condition(getJob(t, cl, next).Status.Conditions, bmcv2.ConditionTypeQueued); q == nil || q.Status != bmcv2.ConditionStatusTrue {
		t.Fatalf("Queued = %+v, want True", q)
	}
	// The older Job runs to completion.
	if _, err := r.Reconcile(context.Background(), jobRequest(old)); err != nil {
		t.Fatal(err)
	}
	if !bmcv2.HasConditionStatus(getJob(t, cl, old).Status.Conditions, bmcv2.ConditionTypeCompleted, bmcv2.ConditionStatusTrue) {
		t.Fatal("the older Job did not complete")
	}
	if _, err := r.Reconcile(context.Background(), jobRequest(next)); err != nil {
		t.Fatal(err)
	}
	got := getJob(t, cl, next)
	if !bmcv2.HasConditionStatus(got.Status.Conditions, bmcv2.ConditionTypeCompleted, bmcv2.ConditionStatusTrue) {
		t.Errorf("status = %+v, want the queued Job completed", got.Status)
	}
	if q := condition(got.Status.Conditions, bmcv2.ConditionTypeQueued); q == nil || q.Status != bmcv2.ConditionStatusFalse {
		t.Errorf("Queued = %+v, want False once started", q)
	}
	if diff := cmp.Diff([]string{"PowerSet(on)", "PowerStateGet", "PowerSet(on)", "PowerStateGet"}, mustCalls(provider)); diff != "" {
		t.Errorf("BMC calls (-want +got):\n%s", diff)
	}
}
