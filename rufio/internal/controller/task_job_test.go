package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// standaloneTask is a bmc Task that a person created, to power on the BMC at 10.0.0.1.
func standaloneTask() *bmc.Task {
	on := bmc.PowerOn
	return &bmc.Task{
		TypeMeta:   metav1.TypeMeta{APIVersion: bmc.GroupVersion.String(), Kind: "Task"},
		ObjectMeta: metav1.ObjectMeta{Name: "power-on", Namespace: "test-namespace", UID: types.UID("task-uid")},
		Spec: bmc.TaskSpec{
			Task: bmc.Action{PowerAction: &on},
			Connection: bmc.Connection{
				Host:          "10.0.0.1",
				AuthSecretRef: corev1.SecretReference{Name: "test-bm-auth", Namespace: "test-namespace"},
			},
		},
	}
}

// translated returns task annotated with the Job it was translated into, and that Job with status.
func translated(t *testing.T, task *bmc.Task, status bmcv2.JobStatus) (*bmc.Task, *bmcv2.Job) {
	t.Helper()
	job, err := conversion.TaskToV1Alpha2Job(task)
	if err != nil {
		t.Fatal(err)
	}
	job.Status = status
	task.Annotations = map[string]string{conversion.AnnotationTaskJob: job.Name}
	return task, job
}

func taskRequest(task *bmc.Task) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Namespace: task.Namespace, Name: task.Name}}
}

func getTask(t *testing.T, cl client.Client, task *bmc.Task) *bmc.Task {
	t.Helper()
	got := &bmc.Task{}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(task), got); err != nil {
		t.Fatal(err)
	}
	return got
}

func taskCondition(task *bmc.Task, ct bmc.TaskConditionType) *bmc.TaskCondition {
	for i := range task.Status.Conditions {
		if task.Status.Conditions[i].Type == ct {
			return &task.Status.Conditions[i]
		}
	}
	return nil
}

// v1alpha2 has no bmc Task. A Task a person created runs as the v1alpha2 Job it translates into,
// which the Task controls; the Task does not touch the BMC itself.
func TestTaskRunsAsAJob(t *testing.T) {
	task := standaloneTask()
	cl := newClientBuilder().WithObjects(createSecret(), task).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewTaskReconciler(cl, newTestClient(provider))

	if _, err := r.Reconcile(context.Background(), taskRequest(task)); err != nil {
		t.Fatal(err)
	}

	want, err := conversion.TaskToV1Alpha2Job(task)
	if err != nil {
		t.Fatal(err)
	}
	job := &bmcv2.Job{}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(want), job); err != nil {
		t.Fatalf("the Task's Job: %v", err)
	}
	if diff := cmp.Diff(want.Spec, job.Spec); diff != "" {
		t.Errorf("Job spec (-want +got):\n%s", diff)
	}
	if ref := metav1.GetControllerOf(job); ref == nil || ref.UID != task.UID || ref.Kind != "Task" {
		t.Errorf("Job controller = %+v, want the Task", ref)
	}
	got := getTask(t, cl, task)
	if name := got.Annotations[conversion.AnnotationTaskJob]; name != job.Name {
		t.Errorf("annotation %s = %q, want %q", conversion.AnnotationTaskJob, name, job.Name)
	}
	if len(got.Status.Conditions) != 0 || got.Status.StartTime != nil {
		t.Errorf("Task status = %+v, want none before its Job starts", got.Status)
	}
	if calls, opens := provider.recorded(); len(calls) != 0 || opens != 0 {
		t.Errorf("BMC calls = %v: the Job runs the action, not the Task", calls)
	}
}

// The Task's status follows its Job's.
func TestTaskFollowsItsJob(t *testing.T) {
	start := metav1.NewTime(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC))
	end := metav1.NewTime(start.Add(time.Minute))
	tests := map[string]struct {
		job           bmcv2.JobStatus
		wantCondition bmc.TaskConditionType
		wantMessage   string
		wantEnd       bool
	}{
		"running": {
			job: bmcv2.JobStatus{StartTime: &start},
		},
		"completed": {
			job: bmcv2.JobStatus{StartTime: &start, CompletionTime: &end, Conditions: []bmcv2.Condition{
				{Type: bmcv2.ConditionTypeCompleted, Status: bmcv2.ConditionStatusTrue},
			}},
			wantCondition: bmc.TaskCompleted,
			wantEnd:       true,
		},
		"failed": {
			job: bmcv2.JobStatus{StartTime: &start, Conditions: []bmcv2.Condition{
				{Type: bmcv2.ConditionTypeFailed, Status: bmcv2.ConditionStatusTrue, Message: "Failed to connect to BMC: refused"},
			}},
			wantCondition: bmc.TaskFailed,
			wantMessage:   "Failed to connect to BMC: refused",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			task, job := translated(t, standaloneTask(), tt.job)
			cl := newClientBuilder().WithObjects(createSecret(), task, job).Build()
			provider := &testProvider{}
			r := controller.NewTaskReconciler(cl, newTestClient(provider))

			if _, err := r.Reconcile(context.Background(), taskRequest(task)); err != nil {
				t.Fatal(err)
			}
			got := getTask(t, cl, task)
			if got.Status.StartTime == nil || !got.Status.StartTime.Equal(&start) {
				t.Errorf("startTime = %v, want the Job's %v", got.Status.StartTime, start)
			}
			if tt.wantEnd && (got.Status.CompletionTime == nil || !got.Status.CompletionTime.Equal(&end)) {
				t.Errorf("completionTime = %v, want the Job's %v", got.Status.CompletionTime, end)
			}
			if tt.wantCondition == "" {
				if len(got.Status.Conditions) != 0 {
					t.Errorf("conditions = %+v, want none while the Job runs", got.Status.Conditions)
				}
				return
			}
			c := taskCondition(got, tt.wantCondition)
			if c == nil || c.Status != bmc.ConditionTrue || !strings.Contains(c.Message, tt.wantMessage) {
				t.Errorf("%s = %+v, want True with message containing %q", tt.wantCondition, c, tt.wantMessage)
			}
			if calls, opens := provider.recorded(); len(calls) != 0 || opens != 0 {
				t.Errorf("BMC calls = %v, want none", calls)
			}
		})
	}
}

// A translated Task whose Job was deleted before it finished fails: running the action again
// could repeat it.
func TestTaskFailsWhenItsJobIsDeleted(t *testing.T) {
	task, _ := translated(t, standaloneTask(), bmcv2.JobStatus{})
	cl := newClientBuilder().WithObjects(createSecret(), task).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewTaskReconciler(cl, newTestClient(provider))

	if _, err := r.Reconcile(context.Background(), taskRequest(task)); err != nil {
		t.Fatal(err)
	}
	got := getTask(t, cl, task)
	if c := taskCondition(got, bmc.TaskFailed); c == nil || c.Status != bmc.ConditionTrue || !strings.Contains(c.Message, "deleted") {
		t.Errorf("Failed = %+v, want True saying the Job was deleted", c)
	}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(task), &bmcv2.Job{}); err == nil {
		t.Error("a new Job was created")
	}
	if calls, _ := provider.recorded(); len(calls) != 0 {
		t.Errorf("BMC calls = %v, want none", calls)
	}
}

// Tasks that do not translate into a Job run themselves, as before.
func TestTaskThatDoesNotRunAsAJobRunsItself(t *testing.T) {
	controllerTrue := true
	tests := map[string]struct {
		task  func() *bmc.Task
		other []client.Object
		// wantErr: the Task fails as it did before, which is not under test here.
		wantErr bool
	}{
		"a Task that a v1alpha1 Job created": {
			task: func() *bmc.Task {
				task := standaloneTask()
				task.OwnerReferences = []metav1.OwnerReference{{
					APIVersion: bmc.GroupVersion.String(), Kind: "Job", Name: "job", UID: "job-uid", Controller: &controllerTrue,
				}}
				return task
			},
		},
		"a Task that started running itself": {
			task: func() *bmc.Task {
				task := standaloneTask()
				now := metav1.Now()
				task.Status.StartTime = &now
				return task
			},
		},
		"a Task whose action has no v1alpha2 operation": {
			task: func() *bmc.Task {
				task := standaloneTask()
				status := bmc.PowerStatus
				task.Spec.Task.PowerAction = &status
				return task
			},
			wantErr: true,
		},
		"a Task with the name of a Job that is not its own": {
			task: standaloneTask,
			other: []client.Object{func() *bmcv2.Job {
				job := newJob(powerOp(bmcv2.PowerOperationOff))
				job.Name = "power-on"
				return job
			}()},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			task := tt.task()
			cl := newClientBuilder().WithObjects(append([]client.Object{createSecret(), task}, tt.other...)...).Build()
			provider := &testProvider{Powerstate: "on", PowerSetOK: true}
			r := controller.NewTaskReconciler(cl, newTestClient(provider))

			if _, err := r.Reconcile(context.Background(), taskRequest(task)); (err != nil) != tt.wantErr {
				t.Fatalf("Reconcile() error = %v, want error %v", err, tt.wantErr)
			}
			if _, opens := provider.recorded(); opens == 0 {
				t.Error("the Task did not reach the BMC: it did not run itself")
			}
			got := getTask(t, cl, task)
			if name, ok := got.Annotations[conversion.AnnotationTaskJob]; ok {
				t.Errorf("annotation %s = %q, want none", conversion.AnnotationTaskJob, name)
			}
			jobs := &bmcv2.JobList{}
			if err := cl.List(context.Background(), jobs); err != nil {
				t.Fatal(err)
			}
			if len(jobs.Items) != len(tt.other) {
				t.Errorf("%d Jobs, want %d: no Job may be created", len(jobs.Items), len(tt.other))
			}
		})
	}
}

// The point of running a Task as a Job: it waits for the Jobs of its BMC, here one of the Hardware
// that the Tink controller created.
func TestTaskJobWaitsForTheJobsOfItsBMC(t *testing.T) {
	hw := hardwareWithConnection()
	running := started(hardwareJob("provisioning", hw, time.Hour, powerOp(bmcv2.PowerOperationOn)))
	task := standaloneTask()
	cl := newClientBuilder().WithObjects(createSecret(), hw, running, task).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}

	if _, err := controller.NewTaskReconciler(cl, newTestClient(provider)).Reconcile(context.Background(), taskRequest(task)); err != nil {
		t.Fatal(err)
	}
	job := &bmcv2.Job{}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(task), job); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.NewJobReconciler(cl, cl, newTestClient(provider)).Reconcile(context.Background(), jobRequest(job)); err != nil {
		t.Fatal(err)
	}
	queued := condition(getJob(t, cl, job).Status.Conditions, bmcv2.ConditionTypeQueued)
	if queued == nil || queued.Status != bmcv2.ConditionStatusTrue || !strings.Contains(queued.Message, "test-namespace/provisioning") {
		t.Errorf("Queued = %+v, want True naming test-namespace/provisioning", queued)
	}
	if calls, _ := provider.recorded(); len(calls) != 0 {
		t.Errorf("BMC calls = %v, want none while queued", calls)
	}
}
