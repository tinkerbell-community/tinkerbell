package crd

import (
	"testing"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A CRD whose storage migration was interrupted still lists v1alpha1 among its stored versions while some of its
// objects are already stored in the fork's earlier v1alpha2 shape. Only the objects that this release's webhook
// converted from v1alpha1 have upstream's shape; the others must be left for MigrateShape.
func TestStampShapeOnlyMarksObjectsTheWebhookConverted(t *testing.T) {
	c := &v1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "hardware.tinkerbell.org"},
		Status:     v1.CustomResourceDefinitionStatus{StoredVersions: []string{"v1alpha1", "v1alpha2"}},
	}
	tests := map[string]struct {
		annotations map[string]string
		want        bool
	}{
		"converted from v1alpha1 by this release": {
			annotations: map[string]string{conversion.AnnotationV1Alpha1: `{"schema":"` + conversion.StashSchema + `","spec":{}}`},
			want:        true,
		},
		"stored in the earlier v1alpha2 shape, with an earlier stash": {
			annotations: map[string]string{conversion.AnnotationV1Alpha1: `{"spec":{}}`},
		},
		"stored in the earlier v1alpha2 shape, without a stash": {},
		"stash that is not JSON": {
			annotations: map[string]string{conversion.AnnotationV1Alpha1: `not json`},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			item := &unstructured.Unstructured{}
			item.SetAnnotations(tt.annotations)
			stampShape(c, item)
			if got := shapeOf(item) == shapeCurrent; got != tt.want {
				t.Errorf("marked as upstream's shape = %v, want %v (annotations %v)", got, tt.want, item.GetAnnotations())
			}
		})
	}
}
