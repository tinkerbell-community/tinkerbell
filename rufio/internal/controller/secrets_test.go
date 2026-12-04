package controller_test

import (
	"context"
	"sort"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/rufio/internal/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func secretOf(namespace, name string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func credentialsConnection(namespace, name string) *bmcv2.Connection {
	return &bmcv2.Connection{Host: "10.0.0.1", CredentialsRef: bmcv2.SimpleReference{Namespace: namespace, Name: name}}
}

func requestNames(reqs []reconcile.Request) []string {
	var out []string
	for _, r := range reqs {
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

func TestSecretMapsToHardwareReferencingIt(t *testing.T) {
	hw := func(name string, conn *bmcv2.Connection) *v1alpha2.Hardware {
		h := &v1alpha2.Hardware{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name}}
		if conn != nil {
			h.Spec.BMC = &v1alpha2.BMC{Connection: conn}
		}
		return h
	}
	hmac := credentialsConnection("ns", "other")
	hmac.ProviderOptions = &bmcv2.ProviderOptions{RPC: &bmcv2.RPCOptions{HMAC: &bmcv2.HMACOpts{Secrets: bmcv2.HMACSecrets{"sha256": {{Namespace: "keys", Name: "hmac"}}}}}}

	cl := newClientBuilder().WithObjects(
		hw("a", credentialsConnection("ns", "creds")),
		hw("b", credentialsConnection("ns", "creds")),
		hw("other-secret", credentialsConnection("ns", "different")),
		hw("other-namespace", credentialsConnection("elsewhere", "creds")),
		hw("no-bmc", nil),
		hw("rpc", hmac),
	).Build()
	mapFn := controller.HardwareForSecret(cl)

	tests := map[string]struct {
		secret *corev1.Secret
		want   []string
	}{
		"credentials secret":    {secret: secretOf("ns", "creds"), want: []string{"ns/a", "ns/b"}},
		"same name elsewhere":   {secret: secretOf("elsewhere", "creds"), want: []string{"ns/other-namespace"}},
		"hmac secret":           {secret: secretOf("keys", "hmac"), want: []string{"ns/rpc"}},
		"unreferenced secret":   {secret: secretOf("ns", "unused")},
		"cross-namespace match": {secret: secretOf("other", "creds")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, requestNames(mapFn(context.Background(), tt.secret))); diff != "" {
				t.Errorf("requests (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSecretMapsToMachinesReferencingIt(t *testing.T) {
	machine := func(name, secretNS, secretName string) *bmc.Machine {
		return &bmc.Machine{
			ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name},
			Spec: bmc.MachineSpec{Connection: bmc.Connection{
				Host: "10.0.0.1", AuthSecretRef: corev1.SecretReference{Namespace: secretNS, Name: secretName},
			}},
		}
	}
	cl := newClientBuilder().WithObjects(
		machine("a", "ns", "creds"),
		machine("b", "ns", "creds"),
		machine("c", "ns", "different"),
	).Build()
	got := requestNames(controller.MachineForSecret(cl)(context.Background(), secretOf("ns", "creds")))
	if diff := cmp.Diff([]string{"ns/a", "ns/b"}, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestSecretMapsToUnfinishedJobsReferencingIt(t *testing.T) {
	job := func(name string, conn *bmcv2.Connection, conds ...bmcv2.Condition) *bmcv2.Job {
		j := newJob(powerOp(bmcv2.PowerActionOn))
		j.Name = name
		j.Spec.Connection = conn
		j.Status.Conditions = conds
		return j
	}
	done := bmcv2.Condition{Type: bmcv2.ConditionTypeCompleted, Status: bmcv2.ConditionStatusTrue}
	failed := bmcv2.Condition{Type: bmcv2.ConditionTypeFailed, Status: bmcv2.ConditionStatusTrue}
	cl := newClientBuilder().WithObjects(
		job("running", credentialsConnection("test-namespace", "creds")),
		job("completed", credentialsConnection("test-namespace", "creds"), done),
		job("failed", credentialsConnection("test-namespace", "creds"), failed),
		job("other", credentialsConnection("test-namespace", "different")),
		job("by-hardware", nil),
	).Build()
	got := requestNames(controller.JobForSecret(cl)(context.Background(), secretOf("test-namespace", "creds")))
	if diff := cmp.Diff([]string{"test-namespace/running"}, got); diff != "" {
		t.Errorf("requests (-want +got):\n%s", diff)
	}
}

func TestSecretChangedPredicate(t *testing.T) {
	old := &corev1.Secret{Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}
	tests := map[string]struct {
		updated map[string][]byte
		want    bool
	}{
		"password rotated": {updated: map[string][]byte{"username": []byte("u"), "password": []byte("q")}, want: true},
		"key removed":      {updated: map[string][]byte{"username": []byte("u")}, want: true},
		"data unchanged":   {updated: map[string][]byte{"username": []byte("u"), "password": []byte("p")}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := controller.SecretChanged.Update(event.UpdateEvent{ObjectOld: old, ObjectNew: &corev1.Secret{Data: tt.updated}})
			if got != tt.want {
				t.Errorf("Update() = %v, want %v", got, tt.want)
			}
		})
	}
	if controller.SecretChanged.Delete(event.DeleteEvent{Object: old}) {
		t.Error("Delete() = true, want false")
	}
	if !controller.SecretChanged.Create(event.CreateEvent{Object: old}) {
		t.Error("Create() = false, want true: a Secret created after a failed lookup must be noticed")
	}
}
