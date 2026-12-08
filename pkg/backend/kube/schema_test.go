package kube

import (
	"context"
	"errors"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func schemaCRD(name, schema string) *apiextensionsv1.CustomResourceDefinition {
	crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if schema != "" {
		crd.Annotations = map[string]string{"tinkerbell.org/storage-schema": schema}
	}
	return crd
}

// TestStorageSchemaCurrent verifies the Tink server's readiness: the CRDs of the kinds it reads carry the
// annotation tinkerbell.org/storage-schema "2", which the startup migration sets once every stored object
// has upstream's shape.
func TestStorageSchemaCurrent(t *testing.T) {
	rs := runtime.NewScheme()
	if err := apiextensionsv1.AddToScheme(rs); err != nil {
		t.Fatal(err)
	}
	current := func() []client.Object {
		return []client.Object{
			schemaCRD("workflows.tinkerbell.org", "2"),
			schemaCRD("hardware.tinkerbell.org", "2"),
			schemaCRD("policies.tinkerbell.org", "2"),
		}
	}
	tests := map[string]struct {
		objs    []client.Object
		readErr error
		want    bool
		wantErr bool
	}{
		"all current": {objs: current(), want: true},
		"a CRD of another kind is not read": {
			objs: append(current(), schemaCRD("tasks.tinkerbell.org", "")),
			want: true,
		},
		"workflows still in the earlier shape": {
			objs: []client.Object{schemaCRD("workflows.tinkerbell.org", ""), schemaCRD("hardware.tinkerbell.org", "2"), schemaCRD("policies.tinkerbell.org", "2")},
		},
		"hardware still in the earlier shape": {
			objs: []client.Object{schemaCRD("workflows.tinkerbell.org", "2"), schemaCRD("hardware.tinkerbell.org", "1"), schemaCRD("policies.tinkerbell.org", "2")},
		},
		"policies still in the earlier shape": {
			objs: []client.Object{schemaCRD("workflows.tinkerbell.org", "2"), schemaCRD("hardware.tinkerbell.org", "2"), schemaCRD("policies.tinkerbell.org", "")},
		},
		"a CRD that is not installed": {
			objs: []client.Object{schemaCRD("workflows.tinkerbell.org", "2"), schemaCRD("hardware.tinkerbell.org", "2")},
		},
		"the CRD cannot be read": {objs: current(), readErr: errors.New("forbidden"), wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			live := fake.NewClientBuilder().WithScheme(rs).WithObjects(tt.objs...).WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if tt.readErr != nil {
						return tt.readErr
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()
			b := &Backend{cluster: readers{live: live}}
			got, err := b.StorageSchemaCurrent(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("StorageSchemaCurrent = %v, want %v", got, tt.want)
			}
		})
	}
}
