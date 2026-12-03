package controller_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
)

// A Secret reference of a v1alpha1 Machine without a namespace refers to a Secret in the Machine's
// namespace. v1alpha2 requires a name and a namespace together, so the connection translated into
// Hardware.spec.bmc, which the API server would reject otherwise, spells the namespace out.
func TestMachineTranslationDefaultsSecretNamespaces(t *testing.T) {
	machine := withoutSecretNamespaces(createMachineWithRPC(secretInNamespace(createHMACSecret(), "")))
	machine.Spec.Connection.AuthSecretRef.Name = "test-bm-auth"
	hw := createHardwareForMachine(machine.Name)
	cl := newClientBuilder().WithObjects(hw, machine).Build()

	if _, err := controller.NewMachineTranslationReconciler(cl).Reconcile(context.Background(), hardwareRequest(hw)); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	got := getHardware(t, cl, hw)
	if got.Spec.BMC == nil || got.Spec.BMC.Connection == nil {
		t.Fatalf("spec.bmc = %+v, want the Machine's connection", got.Spec.BMC)
	}
	conn := got.Spec.BMC.Connection
	if want := (bmcv2.SimpleReference{Name: "test-bm-auth", Namespace: "test-namespace"}); conn.CredentialsRef != want {
		t.Errorf("credentialsRef = %+v, want %+v", conn.CredentialsRef, want)
	}
	want := bmcv2.HMACSecrets{"sha256": {{Name: "test-bm-hmac", Namespace: "test-namespace"}}}
	if diff := cmp.Diff(want, conn.ProviderOptions.RPC.HMAC.Secrets); diff != "" {
		t.Errorf("hmac secrets (-want +got):\n%s", diff)
	}
}

// A v1alpha1 Job names a Machine, in the namespace of the Job or not: the BMC session uses the
// Secrets that Machine refers to, found in the Machine's namespace when its references have none.
func TestJobMachineSecretWithoutNamespace(t *testing.T) {
	machine := withoutSecretNamespaces(createMachine())
	job := newJob(powerOp(bmcv2.PowerActionOn))
	job.Namespace = "other-namespace"
	job.Annotations = map[string]string{conversion.AnnotationMachine: "test-namespace/test-bm"}
	cl := newClientBuilder().WithObjects(job, machine, createSecret()).Build()
	provider := &testProvider{Powerstate: "on", PowerSetOK: true}
	r := controller.NewJobReconciler(cl, cl, newTestClient(provider))

	if _, err := r.Reconcile(context.Background(), jobRequest(job)); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if got := getJob(t, cl, job); !bmcv2.HasConditionStatus(got.Status.Conditions, bmcv2.ConditionTypeCompleted, bmcv2.ConditionStatusTrue) {
		t.Errorf("conditions = %v, want Completed", conditionSummary(got.Status.Conditions))
	}
}
