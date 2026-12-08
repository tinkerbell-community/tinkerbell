package controller_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// TestJobTakeoverMatchesTasksByJobUID covers a Job created under the name of a deleted Job that
// left its Tasks behind. Upstream Rufio's Job reconciler created Tasks and had to handle the Task of
// its predecessor already existing (tinkerbell/rufio#235); here, Jobs run their operations
// themselves and only read the Tasks an older Rufio created for a Job, to continue from them.
// Those Tasks are the Job's by the UID of their owner, not the name: a Task of a deleted Job of
// the same name, completed or failed, says nothing about this Job.
func TestJobTakeoverMatchesTasksByJobUID(t *testing.T) {
	completed := bmc.TaskCondition{Type: bmc.TaskCompleted, Status: bmc.ConditionTrue}
	failed := bmc.TaskCondition{Type: bmc.TaskFailed, Status: bmc.ConditionTrue}

	tests := map[string]struct {
		taskOwnerUID string
		conditions   []bmc.TaskCondition
		wantCalls    []string
		wantStatus   []string
	}{
		"a completed Task of this Job": {
			taskOwnerUID: "job-uid",
			conditions:   []bmc.TaskCondition{completed},
			wantCalls:    []string{"PowerSet(on)", "PowerStateGet"},
			wantStatus:   []string{"Running=True", "Completed=True"},
		},
		"a completed Task of a deleted Job of the same name": {
			taskOwnerUID: "old-job-uid",
			conditions:   []bmc.TaskCondition{completed},
			wantCalls:    []string{"BootDeviceSet(pxe, persistent=false, efi=false)", "PowerSet(on)", "PowerStateGet"},
			wantStatus:   []string{"Running=True", "Completed=True"},
		},
		"a failed Task of a deleted Job of the same name": {
			taskOwnerUID: "old-job-uid",
			conditions:   []bmc.TaskCondition{failed},
			wantCalls:    []string{"BootDeviceSet(pxe, persistent=false, efi=false)", "PowerSet(on)", "PowerStateGet"},
			wantStatus:   []string{"Running=True", "Completed=True"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			old := v1alpha1Job(getAction("BootPXE"), getAction("PowerOn"))
			now := metav1.Now()
			old.Status = bmc.JobStatus{StartTime: &now, Conditions: []bmc.JobCondition{{Type: bmc.JobRunning, Status: bmc.ConditionTrue}}}
			job := toV1Alpha2(t, old)
			task := v1alpha1Task(old, 0, tt.conditions...)
			task.OwnerReferences[0].UID = types.UID(tt.taskOwnerUID)
			cl := newClientBuilder().WithObjects(job, task, createMachine(), biosHardwareForMachine(), createSecret()).Build()
			provider := &testProvider{Powerstate: "on", PowerSetOK: true, BootdeviceOK: true}
			r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

			// The first Task runs to its end.
			_, _ = r.Reconcile(context.Background(), jobRequest(job))

			calls, _ := provider.recorded()
			if diff := cmp.Diff(tt.wantCalls, calls); diff != "" {
				t.Errorf("BMC calls (-want +got):\n%s", diff)
			}
			got := getJob(t, cl, job)
			if diff := cmp.Diff(tt.wantStatus, conditionSummary(got.Status.Conditions)); diff != "" {
				t.Errorf("conditions (-want +got):\n%s", diff)
			}
		})
	}
}

// TestTaskOwnerIndexFuncIsTheOwnerUID checks what the index the Job reconciler lists Tasks by holds.
func TestTaskOwnerIndexFuncIsTheOwnerUID(t *testing.T) {
	job := v1alpha1Job(getAction("PowerOn"))
	task := v1alpha1Task(job, 0)
	var obj client.Object = task
	if diff := cmp.Diff([]string{"job-uid"}, controller.TaskOwnerIndexFunc(obj)); diff != "" {
		t.Errorf("index values (-want +got):\n%s", diff)
	}
}
