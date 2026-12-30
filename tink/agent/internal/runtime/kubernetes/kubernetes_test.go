package kubernetes

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/tink/agent/internal/spec"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestJobFor(t *testing.T) {
	tests := map[string]struct {
		action             spec.Action
		serviceAccountName string
		want               *batchv1.Job
		wantErr            bool
	}{
		"basic": {
			action: spec.Action{
				ID:    "abc-123",
				Name:  "my-action",
				Image: "example.com/image:v1",
				Cmd:   "/bin/sh",
				Args:  []string{"-c", "echo hi"},
				Env:   []spec.Env{{Key: "FOO", Value: "bar"}},
			},
			want: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tinkerbell-my-action-abc-123-a1",
					Namespace: "tinkerbell",
					Labels:    map[string]string{actionIDLabel: "abc-123", attemptLabel: "1"},
				},
				Spec: batchv1.JobSpec{
					BackoffLimit: int32Ptr(0),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{
							Labels: map[string]string{actionIDLabel: "abc-123", attemptLabel: "1"},
						},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							AutomountServiceAccountToken: boolPtr(false),
							Containers: []corev1.Container{
								{
									Name:    "action",
									Image:   "example.com/image:v1",
									Command: []string{"/bin/sh"},
									Args:    []string{"-c", "echo hi"},
									Env:     []corev1.EnvVar{{Name: "FOO", Value: "bar"}},
								},
							},
						},
					},
				},
			},
		},
		"no cmd or args": {
			action: spec.Action{ID: "id2", Name: "n2", Image: "img"},
			want: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tinkerbell-n2-id2-a1",
					Namespace: "tinkerbell",
					Labels:    map[string]string{actionIDLabel: "id2", attemptLabel: "1"},
				},
				Spec: batchv1.JobSpec{
					BackoffLimit: int32Ptr(0),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{actionIDLabel: "id2", attemptLabel: "1"}},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							AutomountServiceAccountToken: boolPtr(false),
							Containers:                   []corev1.Container{{Name: "action", Image: "img"}},
						},
					},
				},
			},
		},
		"explicit service account name is set on the pod": {
			action:             spec.Action{ID: "id6", Name: "n6", Image: "img"},
			serviceAccountName: "tink-agent",
			want: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tinkerbell-n6-id6-a1",
					Namespace: "tinkerbell",
					Labels:    map[string]string{actionIDLabel: "id6", attemptLabel: "1"},
				},
				Spec: batchv1.JobSpec{
					BackoffLimit: int32Ptr(0),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{actionIDLabel: "id6", attemptLabel: "1"}},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							ServiceAccountName:           "tink-agent",
							AutomountServiceAccountToken: boolPtr(false),
							Containers:                   []corev1.Container{{Name: "action", Image: "img"}},
						},
					},
				},
			},
		},
		"timeout sets ActiveDeadlineSeconds on the job": {
			action: spec.Action{ID: "id7", Name: "n7", Image: "img", TimeoutSeconds: 90},
			want: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "tinkerbell-n7-id7-a1",
					Namespace: "tinkerbell",
					Labels:    map[string]string{actionIDLabel: "id7", attemptLabel: "1"},
				},
				Spec: batchv1.JobSpec{
					BackoffLimit:          int32Ptr(0),
					ActiveDeadlineSeconds: int64Ptr(90),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{actionIDLabel: "id7", attemptLabel: "1"}},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							AutomountServiceAccountToken: boolPtr(false),
							Containers:                   []corev1.Container{{Name: "action", Image: "img"}},
						},
					},
				},
			},
		},
		"host pid namespace rejected": {
			action:  spec.Action{ID: "id3", Namespaces: spec.Namespaces{PID: "host"}},
			wantErr: true,
		},
		"host network namespace rejected": {
			action:  spec.Action{ID: "id4", Namespaces: spec.Namespaces{Network: "host"}},
			wantErr: true,
		},
		"volumes rejected": {
			action:  spec.Action{ID: "id5", Volumes: []spec.Volume{"/etc/data:/data:ro"}},
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := &Config{Namespace: "tinkerbell", ServiceAccountName: tt.serviceAccountName}
			got, err := c.jobFor(tt.action)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Fatalf("unexpected job (-want +got):\n%s", diff)
			}
		})
	}
}

func TestJobNameTruncation(t *testing.T) {
	longName := "this-is-a-very-long-action-name-that-well-exceeds-the-limit-imposed-by-kubernetes"
	name := jobName("some-id", longName, 12)
	if len(name) > 63 {
		t.Fatalf("job name %q exceeds 63 chars: %d", name, len(name))
	}
}

func TestExecute(t *testing.T) {
	tests := map[string]struct {
		pod     *corev1.Pod
		wantErr bool
	}{
		"success": {
			pod: podWithContainerState("action-1", corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0}),
		},
		"non-zero exit code": {
			pod:     podWithContainerState("action-2", corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}),
			wantErr: true,
		},
		"failed with no container status": {
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "pod-action-3",
					Namespace: "tinkerbell",
					Labels:    map[string]string{actionIDLabel: "action-3", attemptLabel: "1"},
				},
				Status: corev1.PodStatus{Phase: corev1.PodFailed},
			},
			wantErr: true,
		},
		"success despite a terminated sidecar container listed first": {
			pod: podWithContainers("action-5", corev1.PodSucceeded,
				corev1.ContainerStatus{Name: "istio-proxy", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}},
				corev1.ContainerStatus{Name: actionContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}},
			),
		},
		"failure from the action container despite a healthy sidecar listed first": {
			pod: podWithContainers("action-6", corev1.PodFailed,
				corev1.ContainerStatus{Name: "istio-proxy", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}},
				corev1.ContainerStatus{Name: actionContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}},
			),
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			actionID := tt.pod.Labels[actionIDLabel]
			client := fake.NewSimpleClientset(tt.pod)
			c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

			err := c.Execute(context.Background(), spec.Action{ID: actionID, Name: "n", Image: "img"})
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// The Job must be cleaned up regardless of outcome.
			jobs, jerr := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
			if jerr != nil {
				t.Fatalf("listing jobs: %v", jerr)
			}
			if len(jobs.Items) != 0 {
				t.Fatalf("expected job to be deleted, found %d", len(jobs.Items))
			}
		})
	}
}

func TestExecute_ContextCancelled(t *testing.T) {
	client := fake.NewSimpleClientset()
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.Execute(ctx, spec.Action{ID: "action-4", Name: "n", Image: "img"})
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	jobs, jerr := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
	if jerr != nil {
		t.Fatalf("listing jobs: %v", jerr)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("expected job to be deleted, found %d", len(jobs.Items))
	}
}

// TestExecute_AdoptsLeftoverJobFromSameAction verifies that Execute recovers from a Jobs.Create
// AlreadyExists conflict when the existing Job belongs to this same Action: a leftover from a
// previous Agent process that crashed or restarted before its own deferred cleanup could run.
func TestExecute_AdoptsLeftoverJobFromSameAction(t *testing.T) {
	actionID, name := "action-8", "n8"
	leftoverJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName(actionID, name, 1),
			Namespace: "tinkerbell",
			Labels:    map[string]string{actionIDLabel: actionID},
		},
	}
	terminatedPod := podWithContainerState(actionID, corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})

	client := fake.NewSimpleClientset(leftoverJob, terminatedPod)
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	if err := c.Execute(context.Background(), spec.Action{ID: actionID, Name: name, Image: "img"}); err != nil {
		t.Fatalf("expected Execute to adopt the leftover job and succeed, got: %v", err)
	}

	jobs, jerr := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
	if jerr != nil {
		t.Fatalf("listing jobs: %v", jerr)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("expected the adopted job to be cleaned up, found %d", len(jobs.Items))
	}
}

// TestExecute_DoesNotAdoptDifferentActionsJob verifies that Execute does not touch an existing Job
// whose deterministic name collides but whose action-id label belongs to a different Action (see
// jobName's truncation-collision note): adopting it could mean observing, or worse deleting, a
// Job for an unrelated, possibly still-running Action.
func TestExecute_DoesNotAdoptDifferentActionsJob(t *testing.T) {
	actionID, name := "action-9", "n9"
	othersJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName(actionID, name, 1),
			Namespace: "tinkerbell",
			Labels:    map[string]string{actionIDLabel: "some-other-action"},
		},
	}

	client := fake.NewSimpleClientset(othersJob)
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	if err := c.Execute(context.Background(), spec.Action{ID: actionID, Name: name, Image: "img"}); err == nil {
		t.Fatalf("expected Execute to fail rather than adopt a job belonging to a different action")
	}

	jobs, jerr := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
	if jerr != nil {
		t.Fatalf("listing jobs: %v", jerr)
	}
	if len(jobs.Items) != 1 || jobs.Items[0].Labels[actionIDLabel] != "some-other-action" {
		t.Fatalf("expected the other action's job to be left untouched, got %+v", jobs.Items)
	}
}

// TestWaitForPod_ReconnectsAfterWatchCloses verifies that a watch closing for a benign reason
// (API server watch timeout, resourceVersion expiry, transient network blip) is not treated as a
// fatal error: waitForPod must re-list and re-establish the watch instead of failing a
// long-running Action just because its watch aged out.
func TestWaitForPod_ReconnectsAfterWatchCloses(t *testing.T) {
	runningPod := podWithContainerState("action-7", corev1.PodRunning, nil)
	terminatedPod := podWithContainerState("action-7", corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})

	client := fake.NewSimpleClientset(runningPod)

	var watches atomic.Int32
	client.PrependWatchReactor("pods", func(_ clienttesting.Action) (bool, watch.Interface, error) {
		fw := watch.NewFake()
		if watches.Add(1) == 1 {
			// First watch: close immediately, simulating a benign disconnect.
			fw.Stop()
			return true, fw, nil
		}
		// Second watch: deliver the terminated pod.
		go fw.Modify(terminatedPod)
		return true, fw, nil
	})

	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}
	got, err := c.waitForPod(context.Background(), "action-7", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !podTerminated(got) {
		t.Fatalf("expected a terminated pod, got %+v", got)
	}
	if n := watches.Load(); n < 2 {
		t.Fatalf("expected waitForPod to reconnect after the first watch closed, got %d watch call(s)", n)
	}
}

// TestWaitForPod_ReconnectsAfterWatchError verifies that a watch.Error event (e.g. a 410 Gone from
// a resourceVersion that aged out) is treated the same as a closed watch: waitForPod must re-list
// and re-establish the watch immediately instead of silently ignoring the event and waiting out
// the rest of ctx for no reason.
func TestWaitForPod_ReconnectsAfterWatchError(t *testing.T) {
	runningPod := podWithContainerState("action-11", corev1.PodRunning, nil)
	terminatedPod := podWithContainerState("action-11", corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})

	client := fake.NewSimpleClientset(runningPod)

	var watches atomic.Int32
	client.PrependWatchReactor("pods", func(_ clienttesting.Action) (bool, watch.Interface, error) {
		fw := watch.NewFake()
		if watches.Add(1) == 1 {
			// First watch: deliver a watch.Error event, simulating a resourceVersion that aged
			// out mid-watch (a 410 Gone).
			go fw.Error(&metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonGone})
			return true, fw, nil
		}
		// Second watch: deliver the terminated pod.
		go fw.Modify(terminatedPod)
		return true, fw, nil
	})

	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}
	got, err := c.waitForPod(context.Background(), "action-11", 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !podTerminated(got) {
		t.Fatalf("expected a terminated pod, got %+v", got)
	}
	if n := watches.Load(); n < 2 {
		t.Fatalf("expected waitForPod to reconnect after the watch error, got %d watch call(s)", n)
	}
}

// TestDeleteJob verifies that deleteJob blocks until the Job actually disappears rather than
// returning as soon as the Delete call is acknowledged (foreground-propagation Delete only marks
// the Job for deletion; the garbage collector removes it asynchronously). Without this, a retried
// Action reusing the same deterministic Job name could race its own predecessor's still-terminating
// Job with an AlreadyExists error.
func TestDeleteJob(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "tinkerbell"}}
	client := fake.NewSimpleClientset(job)

	var gets atomic.Int32
	client.PrependReactor("get", "jobs", func(_ clienttesting.Action) (bool, runtime.Object, error) {
		if gets.Add(1) == 1 {
			// First poll: still exists, so deleteJob must keep waiting.
			return true, job, nil
		}
		return true, nil, apierrors.NewNotFound(batchv1.Resource("jobs"), "j1")
	})

	c := &Config{Log: logr.Discard()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	c.deleteJob(ctx, client.BatchV1().Jobs("tinkerbell"), "j1")
	elapsed := time.Since(start)

	if gets.Load() < 2 {
		t.Fatalf("expected deleteJob to poll Get at least twice, got %d", gets.Load())
	}
	if elapsed < 400*time.Millisecond {
		t.Fatalf("deleteJob returned after %v, expected it to wait for the poll interval before the job disappeared", elapsed)
	}
}

func podWithContainerState(actionID string, phase corev1.PodPhase, terminated *corev1.ContainerStateTerminated) *corev1.Pod {
	return podWithContainers(actionID, phase,
		corev1.ContainerStatus{Name: actionContainerName, State: corev1.ContainerState{Terminated: terminated}},
	)
}

func podWithContainers(actionID string, phase corev1.PodPhase, statuses ...corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod-" + actionID,
			Namespace: "tinkerbell",
			Labels:    map[string]string{actionIDLabel: actionID, attemptLabel: "1"},
		},
		Status: corev1.PodStatus{
			Phase:             phase,
			ContainerStatuses: statuses,
		},
	}
}

func int32Ptr(v int32) *int32 { return &v }

// TestExecute_RetryIgnoresPreviousAttemptsFailedPod verifies that attempt 2 of an Action never
// reads attempt 1's leftover failed Pod, which a cleanup that timed out can leave behind with the
// same action-id label, and reports its own Pod's result instead.
func TestExecute_RetryIgnoresPreviousAttemptsFailedPod(t *testing.T) {
	actionID := "action-r1"
	stale := podWithContainerState(actionID, corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"})
	stale.Name = "a-stale-attempt-1"
	stale.Labels["tinkerbell.org/attempt"] = "1"
	current := podWithContainerState(actionID, corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})
	current.Name = "z-current-attempt-2"
	current.Labels["tinkerbell.org/attempt"] = "2"

	client := fake.NewSimpleClientset(stale, current)
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Execute(ctx, spec.Action{ID: actionID, Name: "n", Image: "img", Attempt: 2, WillRetry: true}); err != nil {
		t.Fatalf("attempt 2 must report its own pod's result, got: %v", err)
	}
}

// TestExecute_RetryDoesNotAdoptPreviousAttemptsJob verifies that attempt 2 creates a Job of its own
// instead of adopting the failed Job attempt 1 left behind.
func TestExecute_RetryDoesNotAdoptPreviousAttemptsJob(t *testing.T) {
	actionID := "action-r2"
	client := fake.NewSimpleClientset()
	var created []string
	client.PrependReactor("create", "jobs", func(a clienttesting.Action) (bool, runtime.Object, error) {
		created = append(created, a.(clienttesting.CreateAction).GetObject().(*batchv1.Job).Name)
		return false, nil, nil
	})
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	for attempt := 1; attempt <= 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_ = c.Execute(ctx, spec.Action{ID: actionID, Name: "n", Image: "img", Attempt: attempt})
		cancel()
	}
	if len(created) != 2 || created[0] == created[1] {
		t.Fatalf("each attempt needs its own Job name, got %v", created)
	}
}

// leftoverJob builds a Job of an Action as an earlier Agent process would have left it behind.
func leftoverJob(actionID string, attempt int, conditions ...batchv1.JobCondition) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName(actionID, "n", attempt),
			Namespace: "tinkerbell",
			Labels:    map[string]string{actionIDLabel: actionID, attemptLabel: strconv.Itoa(attempt)},
		},
		Status: batchv1.JobStatus{Conditions: conditions},
	}
}

// TestExecute_AdoptsRunningJobOfLaterAttempt verifies that after a restart (the Agent counts from
// attempt 1 again) a still-running Job of a later attempt is adopted rather than run alongside a
// new one, that its own Pod's result is returned, and that it is deleted afterwards.
func TestExecute_AdoptsRunningJobOfLaterAttempt(t *testing.T) {
	actionID, name := "action-l1", "n"
	leftover := leftoverJob(actionID, 2)
	pod := podWithContainerState(actionID, corev1.PodFailed, &corev1.ContainerStateTerminated{ExitCode: 3, Reason: "Error"})
	pod.Name = "pod-attempt-2"
	pod.Labels[attemptLabel] = "2"

	client := fake.NewSimpleClientset(leftover, pod)
	var created []string
	client.PrependReactor("create", "jobs", func(a clienttesting.Action) (bool, runtime.Object, error) {
		created = append(created, a.(clienttesting.CreateAction).GetObject().(*batchv1.Job).Name)
		return false, nil, nil
	})
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := c.Execute(ctx, spec.Action{ID: actionID, Name: name, Image: "img", Attempt: 1})
	if err == nil || !strings.Contains(err.Error(), "exited 3") {
		t.Fatalf("expected the leftover's pod result (exit 3), got: %v", err)
	}
	if len(created) != 0 {
		t.Fatalf("no new job may be created while a leftover runs, created %v", created)
	}
	jobs, _ := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
	if len(jobs.Items) != 0 {
		t.Fatalf("expected the adopted leftover to be deleted, found %d jobs", len(jobs.Items))
	}
}

// TestExecute_DeletesFinishedJobOfOtherAttempt verifies that a finished leftover Job of another
// attempt is deleted, and the current attempt's Job is created and run as usual.
func TestExecute_DeletesFinishedJobOfOtherAttempt(t *testing.T) {
	actionID, name := "action-l2", "n"
	leftover := leftoverJob(actionID, 2, batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue})
	pod := podWithContainerState(actionID, corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})

	client := fake.NewSimpleClientset(leftover, pod)
	var created []string
	client.PrependReactor("create", "jobs", func(a clienttesting.Action) (bool, runtime.Object, error) {
		created = append(created, a.(clienttesting.CreateAction).GetObject().(*batchv1.Job).Name)
		return false, nil, nil
	})
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Execute(ctx, spec.Action{ID: actionID, Name: name, Image: "img", Attempt: 1}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(created) != 1 || created[0] != jobName(actionID, name, 1) {
		t.Fatalf("expected only the -a1 job to be created, got %v", created)
	}
	jobs, _ := client.BatchV1().Jobs("tinkerbell").List(context.Background(), metav1.ListOptions{})
	if len(jobs.Items) != 0 {
		t.Fatalf("expected the finished leftover and the new job to be gone, found %d jobs", len(jobs.Items))
	}
}

// TestExecute_AdoptsHighestOfSeveralRunningJobs verifies that with several unfinished Jobs the
// highest attempt is adopted and the others are deleted.
func TestExecute_AdoptsHighestOfSeveralRunningJobs(t *testing.T) {
	actionID, name := "action-l3", "n"
	pod := podWithContainerState(actionID, corev1.PodSucceeded, &corev1.ContainerStateTerminated{ExitCode: 0})
	pod.Labels[attemptLabel] = "3"
	client := fake.NewSimpleClientset(leftoverJob(actionID, 2), leftoverJob(actionID, 3), pod)
	var deleted []string
	client.PrependReactor("delete", "jobs", func(a clienttesting.Action) (bool, runtime.Object, error) {
		deleted = append(deleted, a.(clienttesting.DeleteAction).GetName())
		return false, nil, nil
	})
	c := &Config{Log: logr.Discard(), Client: client, Namespace: "tinkerbell"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Execute(ctx, spec.Action{ID: actionID, Name: name, Image: "img", Attempt: 1}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(deleted) != 2 {
		t.Fatalf("expected both leftovers deleted, got %v", deleted)
	}
}

// TestDeleteJob_Background verifies that deleting a Job returns at once and lets the garbage
// collector remove its Pod, rather than blocking on foreground propagation.
func TestDeleteJob_Background(t *testing.T) {
	client := fake.NewSimpleClientset(&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "tinkerbell"}})
	var policy *metav1.DeletionPropagation
	client.PrependReactor("delete", "jobs", func(a clienttesting.Action) (bool, runtime.Object, error) {
		policy = a.(clienttesting.DeleteActionImpl).DeleteOptions.PropagationPolicy
		return false, nil, nil
	})

	c := &Config{Log: logr.Discard()}
	c.deleteJob(context.Background(), client.BatchV1().Jobs("tinkerbell"), "j1")

	if policy == nil || *policy != metav1.DeletePropagationBackground {
		t.Fatalf("expected background propagation, got %v", policy)
	}
}
