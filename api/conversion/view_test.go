package conversion

import (
	"strings"
	"testing"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestV1Alpha1View(t *testing.T) {
	created := &v1alpha2.Hardware{}
	if err := HardwareToV1Alpha2(v1Hardware(), created); err != nil {
		t.Fatal(err)
	}
	if !CreatedThroughV1Alpha1(created) {
		t.Fatal("Hardware converted from v1alpha1 must report CreatedThroughV1Alpha1")
	}
	view, err := V1Alpha1View(created)
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "hw1" || view.Namespace != "tink" || view.Kind != "Hardware" {
		t.Errorf("view = %s/%s %s", view.Namespace, view.Name, view.Kind)
	}

	native := &v1alpha2.Hardware{ObjectMeta: metav1.ObjectMeta{Name: "n", Namespace: "ns"}}
	if CreatedThroughV1Alpha1(native) {
		t.Error("native v1alpha2 Hardware must not report CreatedThroughV1Alpha1")
	}
	if v, err := V1Alpha1View(native); err != nil || v.Name != "n" {
		t.Errorf("native view = %v, %v", v, err)
	}

	broken := &v1alpha2.Hardware{ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "ns", Annotations: map[string]string{AnnotationV1Alpha1: "{"}}}
	if _, err := V1Alpha1View(broken); err == nil || !strings.Contains(err.Error(), "ns/b") {
		t.Errorf("broken stash error = %v", err)
	}
}
