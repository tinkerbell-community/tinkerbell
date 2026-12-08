package conversion

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// secureBootActions has every operation a Secure Boot action can be.
func secureBootActions() []bmcv1.Action {
	cert := &bmcv1.SecureBootCertificateImportAction{
		Database:                   "db",
		CertificatePEMConfigMapRef: bmcv1.ConfigMapKeyReference{Name: "certs", Key: "db.pem"},
	}
	return []bmcv1.Action{
		{SecureBoot: &bmcv1.SecureBootAction{Enable: ptr(true)}},
		{SecureBoot: &bmcv1.SecureBootAction{Enable: ptr(false)}},
		{SecureBoot: &bmcv1.SecureBootAction{AllowCustomKeys: ptr(true)}},
		{SecureBoot: &bmcv1.SecureBootAction{ResetKeys: &bmcv1.SecureBootResetKeysAction{ResetType: "DeletePK"}}},
		{SecureBoot: &bmcv1.SecureBootAction{DatabaseResetKeys: &bmcv1.SecureBootDatabaseResetKeysAction{Database: "dbx", ResetType: "DeleteAllKeys"}}},
		{SecureBoot: &bmcv1.SecureBootAction{CertificateImport: cert}},
	}
}

// TestSecureBootOperations checks that a v1alpha1 secureBoot action reaches v1alpha2 and comes back
// without the stash that hides a lossy mapping: each action is one operation.
func TestSecureBootOperations(t *testing.T) {
	actions := secureBootActions()
	ops := actionsToOperations(actions)
	if len(ops) != len(actions) {
		t.Fatalf("got %d operations for %d actions", len(ops), len(actions))
	}
	for i, op := range ops {
		if op.SecureBoot == nil {
			t.Errorf("operation %d has no secureBoot: %+v", i, op)
		}
	}
	if got := ops[5].SecureBoot.CertificateImport; got == nil || got.CertificatePEMConfigMapRef != (bmcv2.ConfigMapKeyReference{Name: "certs", Key: "db.pem"}) || got.Database != "db" {
		t.Errorf("certificateImport = %+v", got)
	}
	if d := cmp.Diff(actions, operationsToActions(ops), cmpOpts...); d != "" {
		t.Errorf("actions after a round trip (-want +got):\n%s", d)
	}
}

// TestSecureBootJobWithoutStash converts Jobs whose other version has no record of them: a v1alpha1
// Job reaches v1alpha2 with its operations, and a v1alpha2 Job created there shows its secureBoot
// operations to a v1alpha1 client.
func TestSecureBootJobWithoutStash(t *testing.T) {
	v1 := &bmcv1.Job{
		TypeMeta:   metav1.TypeMeta{APIVersion: "bmc.tinkerbell.org/v1alpha1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{Name: "sb", Namespace: "tink"},
		Spec: bmcv1.JobSpec{
			MachineRef: bmcv1.MachineRef{Name: "m1", Namespace: "tink"},
			Tasks:      secureBootActions(),
		},
	}
	hub := &bmcv2.Job{}
	if err := JobToV1Alpha2(apiRoundTrip(t, v1), hub); err != nil {
		t.Fatal(err)
	}
	if len(hub.Spec.Operations) != len(v1.Spec.Tasks) || hub.Spec.Operations[0].SecureBoot == nil || !*hub.Spec.Operations[0].SecureBoot.Enabled {
		t.Fatalf("v1alpha2 operations: %+v", hub.Spec.Operations)
	}

	v2 := &bmcv2.Job{
		TypeMeta:   metav1.TypeMeta{APIVersion: "bmc.tinkerbell.org/v1alpha2", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{Name: "sb2", Namespace: "tink"},
		Spec: bmcv2.JobSpec{
			HardwareRef: &bmcv2.SimpleReference{Name: "hw"},
			Operations:  actionsToOperations(secureBootActions()),
		},
	}
	spoke := &bmcv1.Job{}
	if err := JobToV1Alpha1(apiRoundTrip(t, v2), spoke); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(secureBootActions(), spoke.Spec.Tasks, cmpOpts...); d != "" {
		t.Errorf("v1alpha1 tasks of a v1alpha2 Job (-want +got):\n%s", d)
	}
}

// TestSecureBootCustomboot checks the same conversion for the actions of a Workflow's customboot.
func TestSecureBootCustomboot(t *testing.T) {
	pre := secureBootActions()[:2]
	post := secureBootActions()[5:]
	ops := actionsToOperations(pre)
	ops = append(ops, actionsToOperations(post)...)
	if len(ops) != 3 {
		t.Fatalf("got %d operations", len(ops))
	}
	if d := cmp.Diff(append(append([]bmcv1.Action{}, pre...), post...), operationsToActions(ops), cmpOpts...); d != "" {
		t.Errorf("(-want +got):\n%s", d)
	}
}

// TestMachineConnectionKeepsDisableEtagMatch checks that a v1alpha1 Machine's redfish.disableEtagMatch
// reaches Hardware.spec.bmc and the connection of Jobs and Tasks as redfish.etagMatchDisabled.
func TestMachineConnectionKeepsDisableEtagMatch(t *testing.T) {
	got, err := MachineConnectionToV1Alpha2(bmcv1.Connection{
		Host:            "10.0.80.1",
		AuthSecretRef:   corev1.SecretReference{Name: "creds", Namespace: "tink"},
		ProviderOptions: &bmcv1.ProviderOptions{Redfish: &bmcv1.RedfishOptions{Port: 8443, DisableEtagMatch: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &bmcv2.RedfishOptions{Port: 8443, EtagMatchDisabled: ptr(true)}
	if d := cmp.Diff(want, got.ProviderOptions.Redfish); d != "" {
		t.Errorf("redfish options (-want +got):\n%s", d)
	}
}

// TestMachineConnectionInNamespace checks that Secret references without a namespace refer to the
// namespace of the object holding the connection, and that one in another namespace, which v1alpha2
// cannot name, is refused rather than pointed at a Secret of the same name here.
func TestMachineConnectionInNamespace(t *testing.T) {
	in := bmcv1.Connection{
		Host:          "10.0.80.1",
		AuthSecretRef: corev1.SecretReference{Name: "creds"},
		ProviderOptions: &bmcv1.ProviderOptions{RPC: &bmcv1.RPCOptions{
			ConsumerURL: "http://consumer",
			HMAC: &bmcv1.HMACOpts{Secrets: bmcv1.HMACSecrets{
				"sha256": {{Name: "bare"}, {Name: "same", Namespace: "tink"}},
			}},
		}},
	}
	got, err := MachineConnectionToV1Alpha2InNamespace(in, "tink")
	if err != nil {
		t.Fatal(err)
	}
	if want := (&bmcv2.CredentialsSecretReference{Name: "creds"}); !cmp.Equal(got.CredentialsSecretRef, want) {
		t.Errorf("credentialsSecretRef = %+v, want %+v", got.CredentialsSecretRef, want)
	}
	wantSecrets := bmcv2.HMACSecretRefs{"sha256": {{Name: "bare", Key: "secret"}, {Name: "same", Key: "secret"}}}
	if d := cmp.Diff(wantSecrets, got.ProviderOptions.RPC.HMAC.SecretRefs); d != "" {
		t.Errorf("hmac secretRefs (-want +got):\n%s", d)
	}
	// The input is not changed.
	if in.AuthSecretRef.Namespace != "" || in.ProviderOptions.RPC.HMAC.Secrets["sha256"][0].Namespace != "" {
		t.Errorf("the connection passed in was changed: %+v", in)
	}

	// Another namespace: not convertible, for the credentials and for the HMAC Secrets.
	elsewhere := in
	elsewhere.AuthSecretRef = corev1.SecretReference{Name: "creds", Namespace: "elsewhere"}
	if _, err := MachineConnectionToV1Alpha2InNamespace(elsewhere, "tink"); !IsNotConvertible(err) {
		t.Errorf("credentials in another namespace: want NotConvertibleError, got %v", err)
	}
	elsewhere = in
	elsewhere.ProviderOptions = &bmcv1.ProviderOptions{RPC: &bmcv1.RPCOptions{
		ConsumerURL: "http://consumer",
		HMAC:        &bmcv1.HMACOpts{Secrets: bmcv1.HMACSecrets{"sha256": {{Name: "other", Namespace: "elsewhere"}}}},
	}}
	if _, err := MachineConnectionToV1Alpha2InNamespace(elsewhere, "tink"); !IsNotConvertible(err) {
		t.Errorf("HMAC Secret in another namespace: want NotConvertibleError, got %v", err)
	}

	// No credentials, no name to invent.
	empty, err := MachineConnectionToV1Alpha2InNamespace(bmcv1.Connection{Host: "h"}, "tink")
	if err != nil {
		t.Fatal(err)
	}
	if empty.CredentialsSecretRef != nil {
		t.Errorf("credentialsSecretRef = %+v, want nil", empty.CredentialsSecretRef)
	}
}
