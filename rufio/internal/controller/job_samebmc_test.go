package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	"k8s.io/client-go/tools/events"
)

// Jobs name their BMC through a Hardware (as the Tink controller does) or by the host of a
// connection of their own (as a Job made from a v1alpha1 bmc Task does). Both are the same BMC when
// the host is the Hardware's BMC host, in the Job's namespace: they wait for each other.
func TestJobsThatNameOneBMCDifferentlyShareItsQueue(t *testing.T) {
	tests := map[string]struct {
		hardware    func() *v1alpha2.Hardware
		old, new    func(hw *v1alpha2.Hardware) *bmcv2.Job
		wantWaiting bool
	}{
		"a Job with its own connection waits for a Job of the Hardware with that host": {
			hardware: hardwareWithConnection,
			old: func(hw *v1alpha2.Hardware) *bmcv2.Job {
				return hardwareJob("old", hw, time.Hour, powerOp(bmcv2.PowerOperationOn))
			},
			new:         func(*v1alpha2.Hardware) *bmcv2.Job { return queuedJob("new", "10.0.0.1", time.Minute) },
			wantWaiting: true,
		},
		"a Job of a Hardware waits for a Job with its own connection to the Hardware's host": {
			hardware: hardwareWithConnection,
			old:      func(*v1alpha2.Hardware) *bmcv2.Job { return queuedJob("old", "10.0.0.1", time.Hour) },
			new: func(hw *v1alpha2.Hardware) *bmcv2.Job {
				return hardwareJob("new", hw, time.Minute, powerOp(bmcv2.PowerOperationOn))
			},
			wantWaiting: true,
		},
		"another host is another BMC": {
			hardware: hardwareWithConnection,
			old: func(hw *v1alpha2.Hardware) *bmcv2.Job {
				return hardwareJob("old", hw, time.Hour, powerOp(bmcv2.PowerOperationOn))
			},
			new: func(*v1alpha2.Hardware) *bmcv2.Job { return queuedJob("new", "10.0.0.2", time.Minute) },
		},
		"a Hardware in another namespace is not the Job's": {
			hardware: func() *v1alpha2.Hardware {
				hw := hardwareWithConnection()
				hw.Namespace = "other-namespace"
				return hw
			},
			old: func(hw *v1alpha2.Hardware) *bmcv2.Job {
				job := hardwareJob("old", hw, time.Hour, powerOp(bmcv2.PowerOperationOn))
				job.Namespace = hw.Namespace
				return job
			},
			new: func(*v1alpha2.Hardware) *bmcv2.Job { return queuedJob("new", "10.0.0.1", time.Minute) },
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			hw := tt.hardware()
			old, next := tt.old(hw), tt.new(hw)
			cl := newClientBuilder().WithObjects(createSecret(), hw, old, next).Build()
			provider := &testProvider{Powerstate: "on", PowerSetOK: true}
			r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

			result, err := r.Reconcile(context.Background(), jobRequest(next))
			queued := condition(getJob(t, cl, next).Status.Conditions, bmcv2.ConditionTypeQueued)
			calls, _ := provider.recorded()

			if !tt.wantWaiting {
				if err != nil {
					t.Fatal(err)
				}
				if queued != nil && queued.Status == bmcv2.ConditionStatusTrue {
					t.Errorf("Queued = %+v, want the Job to run", queued)
				}
				if len(calls) == 0 {
					t.Error("no BMC calls: the Job did not run")
				}
				return
			}
			if err != nil || result.RequeueAfter <= 0 {
				t.Errorf("Reconcile() = %+v, %v, want a requeue", result, err)
			}
			if queued == nil || queued.Status != bmcv2.ConditionStatusTrue || !strings.Contains(queued.Message, old.Namespace+"/old") {
				t.Errorf("Queued = %+v, want True naming %s/old", queued, old.Namespace)
			}
			if len(calls) != 0 {
				t.Errorf("BMC calls = %v: a waiting Job must not touch the BMC", calls)
			}
		})
	}
}

// A Hardware's spec.bmc.jobs.disabled disables Jobs on its BMC, including those that name it by
// the host of a connection of their own.
func TestJobWithItsOwnConnectionToADisabledHardwareFails(t *testing.T) {
	hw := jobsHardware(boolPtr(true))
	job := queuedJob("job", "10.0.0.1", time.Minute)
	cl := newClientBuilder().WithObjects(createSecret(), hw, job).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewJobReconciler(cl, cl, newTestClient(provider)).WithEventRecorder(events.NewFakeRecorder(4))

	_, err := r.Reconcile(context.Background(), jobRequest(job))
	if !errorsIsTerminal(err) {
		t.Fatalf("err = %v, want a terminal error", err)
	}
	failed := condition(getJob(t, cl, job).Status.Conditions, bmcv2.ConditionTypeFailed)
	if failed == nil || failed.Status != bmcv2.ConditionStatusTrue {
		t.Fatalf("Failed = %+v, want True", failed)
	}
	for _, want := range []string{"test-namespace/test-hw", "Job execution is disabled on its BMC"} {
		if !strings.Contains(failed.Message, want) {
			t.Errorf("message %q does not contain %q", failed.Message, want)
		}
	}
	if calls, _ := provider.recorded(); len(calls) != 0 {
		t.Errorf("BMC calls = %v, want none", calls)
	}
}
