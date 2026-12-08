package controller_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// rebootTestClient is the inventory test client that can also hold v1alpha2 bmc Jobs.
func rebootTestClient(t *testing.T, objs ...ctrlclient.Object) ctrlclient.Client {
	t.Helper()
	cl := newInventoryTestClient(objs...)
	if err := bmcv2.AddToScheme(cl.Scheme()); err != nil {
		t.Fatal(err)
	}
	return cl
}

func reconcileReboot(t *testing.T, hw *v1alpha2.Hardware) (ctrlclient.Client, *events.FakeRecorder) {
	t.Helper()
	cl := rebootTestClient(t, hw, createSecret())
	recorder := events.NewFakeRecorder(8)
	r := controller.NewHardwareReconciler(cl, recorder, newTestClient(&testProvider{Powerstate: "on"}), time.Minute, 0, false)
	if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	return cl, recorder
}

func rebootJobs(t *testing.T, cl ctrlclient.Client) []bmcv2.Job {
	t.Helper()
	jobs := &bmcv2.JobList{}
	if err := cl.List(context.Background(), jobs); err != nil {
		t.Fatal(err)
	}
	return jobs.Items
}

func TestHardwareRebootAnnotation(t *testing.T) {
	for value, want := range map[string][]bmcv2.PowerOperation{
		"":     {bmcv2.PowerOperationOff, bmcv2.PowerOperationOn},
		"hard": {bmcv2.PowerOperationOff, bmcv2.PowerOperationOn},
		"Soft": {bmcv2.PowerOperationGracefulShutdown, bmcv2.PowerOperationOn},
	} {
		t.Run("value="+value, func(t *testing.T) {
			hw := hardwareWithConnection()
			hw.Annotations = map[string]string{controller.RebootAnnotation: value}
			cl, _ := reconcileReboot(t, hw)

			jobs := rebootJobs(t, cl)
			if len(jobs) != 1 {
				t.Fatalf("got %d Jobs, want 1", len(jobs))
			}
			job := jobs[0]
			if job.Spec.HardwareRef == nil || job.Spec.HardwareRef.Name != hw.Name || job.Namespace != hw.Namespace {
				t.Errorf("Job %s/%s references %+v, want the Hardware", job.Namespace, job.Name, job.Spec.HardwareRef)
			}
			var got []bmcv2.PowerOperation
			for _, op := range job.Spec.Operations {
				if op.Power != nil {
					got = append(got, *op.Power)
				}
			}
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Errorf("operations = %v, want %v", got, want)
			}
			if _, still := getHardware(t, cl, hw).Annotations[controller.RebootAnnotation]; still {
				t.Error("the reboot annotation must be removed once the Job is created")
			}
		})
	}
}

func TestHardwareRebootRejected(t *testing.T) {
	for name, hw := range map[string]*v1alpha2.Hardware{
		"invalid value": func() *v1alpha2.Hardware {
			hw := hardwareWithConnection()
			hw.Annotations = map[string]string{controller.RebootAnnotation: "please"}
			return hw
		}(),
		"no BMC": func() *v1alpha2.Hardware {
			hw := hardwareWithConnection()
			hw.Spec.BMC = nil
			hw.Annotations = map[string]string{controller.RebootAnnotation: "hard"}
			return hw
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			cl, recorder := reconcileReboot(t, hw)
			if jobs := rebootJobs(t, cl); len(jobs) != 0 {
				t.Errorf("got %d Jobs, want none", len(jobs))
			}
			if _, still := getHardware(t, cl, hw).Annotations[controller.RebootAnnotation]; still {
				t.Error("a request that cannot be carried out is removed too")
			}
			select {
			case <-recorder.Events:
			default:
				t.Error("want a Warning event saying why")
			}
		})
	}
}

func TestHardwareBMCChangedLetsRebootRequestsThrough(t *testing.T) {
	base := hardwareWithConnection()
	newer := base.DeepCopy()
	newer.Annotations = map[string]string{controller.RebootAnnotation: "hard"}
	if !controller.HardwareBMCChanged.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: newer}) {
		t.Error("a reboot request must reach the reconciler")
	}
}

func TestHardwareReportsComponentHealth(t *testing.T) {
	hw := hardwareWithConnection()
	now := metav1.Now()
	hw.Status.Attributes = &inventory.HardwareAttributes{OutOfBand: &inventory.Attributes{
		LastUpdated: &now,
		PSUs:        []inventory.PSU{{Model: "PWS-1K", Status: &inventory.ComponentStatus{Health: "Critical"}}},
	}}
	// Inventory collection on, as health is only reported where it is collected; not yet due.
	cl := rebootTestClient(t, hw, createSecret())
	r := controller.NewHardwareReconciler(cl, events.NewFakeRecorder(8), newTestClient(&testProvider{Powerstate: "on"}), time.Minute, 0, true)
	if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}

	healthy := meta.FindStatusCondition(getHardware(t, cl, hw).Status.Conditions, v1alpha2.HardwareConditionHealthy)
	if healthy == nil || healthy.Status != metav1.ConditionFalse || healthy.Reason != v1alpha2.HardwareReasonComponentCritical || healthy.Message == "" {
		t.Errorf("Healthy = %+v, want False naming the PSU", healthy)
	}
}

func TestHardwareRebootSurvivesAFailedJobCreate(t *testing.T) {
	hw := hardwareWithConnection()
	hw.Annotations = map[string]string{controller.RebootAnnotation: "hard"}

	base := rebootTestClient(t, hw, createSecret())
	var failCreate atomic.Bool
	failCreate.Store(true)
	cl := interceptor.NewClient(base.(ctrlclient.WithWatch), interceptor.Funcs{
		Create: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.CreateOption) error {
			if _, isJob := obj.(*bmcv2.Job); isJob && failCreate.Load() {
				return errors.New("webhook timeout")
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	r := controller.NewHardwareReconciler(cl, events.NewFakeRecorder(8), newTestClient(&testProvider{Powerstate: "on"}), time.Minute, 0, false)

	if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err == nil {
		t.Fatal("a failed Job create must be retried, so Reconcile returns an error")
	}
	if len(rebootJobs(t, cl)) != 0 {
		t.Fatal("no Job yet")
	}

	failCreate.Store(false)
	if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
		t.Fatalf("retry: Reconcile() error = %v", err)
	}
	if got := len(rebootJobs(t, cl)); got != 1 {
		t.Fatalf("got %d Jobs after the retry, want exactly 1", got)
	}

	// Once done, nothing is left to retry.
	if _, err := r.Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if got := len(rebootJobs(t, cl)); got != 1 {
		t.Fatalf("got %d Jobs, want still 1", got)
	}
	for key := range getHardware(t, cl, hw).Annotations {
		if strings.HasPrefix(key, "bmc.tinkerbell.org/reboot") {
			t.Errorf("annotation %s left on the Hardware", key)
		}
	}
}

func TestHardwareRebootJobIsOwnedByTheHardware(t *testing.T) {
	hw := hardwareWithConnection()
	hw.UID = "hw-uid"
	hw.Annotations = map[string]string{controller.RebootAnnotation: "hard"}
	cl, _ := reconcileReboot(t, hw)

	jobs := rebootJobs(t, cl)
	if len(jobs) != 1 || len(jobs[0].OwnerReferences) != 1 || jobs[0].OwnerReferences[0].Name != hw.Name || jobs[0].OwnerReferences[0].Kind != "Hardware" {
		t.Errorf("want one Job owned by the Hardware, got %+v", jobs)
	}
}

// spec.bmc.jobs.disabled stops the Jobs Rufio creates: a reboot request is dropped with a Warning
// event, and no Job is created, however many times the Hardware is reconciled.
func TestHardwareRebootWithJobsDisabledCreatesNoJob(t *testing.T) {
	disabled := true
	hw := hardwareWithConnection()
	hw.Spec.BMC.Jobs = &v1alpha2.BMCJobs{Disabled: &disabled}
	hw.Annotations = map[string]string{controller.RebootAnnotation: "hard"}

	cl, recorder := reconcileReboot(t, hw)

	if got := rebootJobs(t, cl); len(got) != 0 {
		t.Errorf("got %d Jobs, want none while jobs are disabled", len(got))
	}
	for key := range getHardware(t, cl, hw).Annotations {
		if strings.HasPrefix(key, "bmc.tinkerbell.org/reboot") {
			t.Errorf("annotation %s left on the Hardware", key)
		}
	}
	select {
	case e := <-recorder.Events:
		if !strings.Contains(e, "RebootJobsDisabled") {
			t.Errorf("event = %q, want a RebootJobsDisabled warning", e)
		}
	default:
		t.Error("no event, want a warning that the reboot was not done")
	}

	// A jobs.disabled that is false does not stop it.
	enabled := false
	hw2 := hardwareWithConnection()
	hw2.Spec.BMC.Jobs = &v1alpha2.BMCJobs{Disabled: &enabled}
	hw2.Annotations = map[string]string{controller.RebootAnnotation: "hard"}
	cl2, _ := reconcileReboot(t, hw2)
	if got := len(rebootJobs(t, cl2)); got != 1 {
		t.Errorf("got %d Jobs with jobs.disabled false, want 1", got)
	}
}
