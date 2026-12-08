package crd

import (
	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// bridgeCRD returns the CRD that stands in for strict while the stored objects still have the fork's earlier
// v1alpha2 shape: the v1alpha2 spec and status accept anything, so that reading, rewriting and writing an
// object neither prunes nor rejects what the new schema does not know. v1alpha1 is untouched, and so is
// everything outside spec and status (names, subresources, the conversion webhook).
func bridgeCRD(strict *apiv1.CustomResourceDefinition) *apiv1.CustomResourceDefinition {
	out := strict.DeepCopy()
	preserve := true
	for i := range out.Spec.Versions {
		v := &out.Spec.Versions[i]
		if v.Name != versionV1Alpha2 || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		root := v.Schema.OpenAPIV3Schema
		if root.Properties == nil {
			root.Properties = map[string]apiv1.JSONSchemaProps{}
		}
		for _, field := range []string{"spec", "status"} {
			root.Properties[field] = apiv1.JSONSchemaProps{Type: "object", XPreserveUnknownFields: &preserve}
		}
		root.Required = nil
		root.XValidations = nil
	}
	return out
}

// bridgeObject turns the CRD obj, decoded from the embedded YAML, into its bridge.
func bridgeObject(obj *unstructured.Unstructured) error {
	var strict apiv1.CustomResourceDefinition
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &strict); err != nil {
		return err
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(bridgeCRD(&strict))
	if err != nil {
		return err
	}
	// Only the spec of the CRD is applied.
	delete(m, "status")
	unstructured.RemoveNestedField(m, "metadata", "creationTimestamp")
	obj.Object = m
	return nil
}
