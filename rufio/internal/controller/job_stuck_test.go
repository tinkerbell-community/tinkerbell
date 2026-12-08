package controller_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// fakeClock is a clock tests move by hand.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func TestJobUnresolvedConnectionFailsAfterTheOperationTimeout(t *testing.T) {
	stuck := newJob(powerOp(bmcv2.PowerOperationOn))
	stuck.Name = "stuck"
	stuck.CreationTimestamp = metav1.NewTime(queueEpoch.Add(-time.Hour).Truncate(time.Second))
	sixty := int64(60)
	stuck.Spec.Operations[0].TimeoutSeconds = &sixty
	stuck.Spec.Connection = newConnection("10.0.0.1")
	stuck.Spec.Connection.CredentialsSecretRef = &bmcv2.CredentialsSecretReference{Name: "missing"}
	started(stuck)

	next := queuedJob("next", "10.0.0.1", time.Minute)

	cl := newClientBuilder().WithObjects(stuck, next, createSecret()).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewJobReconciler(cl, cl, newTestClient(provider))
	clock := &fakeClock{now: queueEpoch}
	r.SetNowFunc(clock.Now)

	clock.Advance(59 * time.Second)
	_, err := r.Reconcile(context.Background(), jobRequest(stuck))
	if err == nil || errors.Is(err, reconcile.TerminalError(nil)) {
		t.Fatalf("before the timeout: Reconcile() error = %v, want a retryable error", err)
	}
	if bmcv2.HasConditionStatus(getJob(t, cl, stuck).Status.Conditions, bmcv2.ConditionTypeFailed, bmcv2.ConditionStatusTrue) {
		t.Fatal("the Job failed before its operation timeout")
	}

	// The Job waiting behind it still waits.
	if _, err := r.Reconcile(context.Background(), jobRequest(next)); err != nil {
		t.Fatal(err)
	}
	if q := condition(getJob(t, cl, next).Status.Conditions, bmcv2.ConditionTypeQueued); q == nil || q.Status != bmcv2.ConditionStatusTrue {
		t.Fatalf("Queued = %+v, want True while the stuck Job has not failed", q)
	}

	clock.Advance(time.Second)
	_, err = r.Reconcile(context.Background(), jobRequest(stuck))
	if !errors.Is(err, reconcile.TerminalError(nil)) {
		t.Fatalf("at the timeout: Reconcile() error = %v, want a terminal error", err)
	}
	failed := condition(getJob(t, cl, stuck).Status.Conditions, bmcv2.ConditionTypeFailed)
	if failed == nil || failed.Status != bmcv2.ConditionStatusTrue || !strings.Contains(failed.Message, "missing") {
		t.Fatalf("Failed condition = %+v, want True naming the resolution error", failed)
	}

	if _, err := r.Reconcile(context.Background(), jobRequest(next)); err != nil {
		t.Fatal(err)
	}
	if !bmcv2.HasConditionStatus(getJob(t, cl, next).Status.Conditions, bmcv2.ConditionTypeCompleted, bmcv2.ConditionStatusTrue) {
		t.Errorf("status = %+v, want the queued Job to run once the stuck one failed", getJob(t, cl, next).Status)
	}
}
