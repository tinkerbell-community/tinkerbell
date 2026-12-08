package crd

import (
	"bytes"
	"encoding/json"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// strictSpec reports whether the spec of obj decodes into T with no unknown field.
func strictSpec[T any](obj *unstructured.Unstructured) bool {
	raw, err := json.Marshal(obj.Object["spec"])
	if err != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var into T
	return dec.Decode(&into) == nil
}

// isUpstreamShaped reports whether obj, which carries no AnnotationAPIShape, already has upstream's v1alpha2 shape:
// a client wrote it while the CRDs were the bridge. Such an object is not converted, and the lenient decoding of the
// legacy types would drop its fields without a report.
//
// The rule, per object: a spec that decodes strictly into the legacy spec of the kind is legacy, so an object valid
// in both shapes is migrated as before; otherwise, a spec that decodes strictly into upstream's spec is upstream's;
// otherwise it is treated as legacy, as before, with its unknown fields dropped and its errors reported.
func isUpstreamShaped(kind string, obj *unstructured.Unstructured) bool {
	switch kind {
	case "Task":
		return !strictSpec[legacy.TaskSpec](obj) && strictSpec[v1alpha2.TaskSpec](obj)
	case "Policy":
		return !strictSpec[legacy.PolicySpec](obj) && strictSpec[v1alpha2.PolicySpec](obj)
	case "Hardware":
		return !strictSpec[legacy.HardwareSpec](obj) && strictSpec[v1alpha2.HardwareSpec](obj)
	case "Workflow":
		return !strictSpec[legacy.WorkflowSpec](obj) && strictSpec[v1alpha2.WorkflowSpec](obj)
	case "Job":
		return !strictSpec[legacy.JobSpec](obj) && strictSpec[bmc.JobSpec](obj)
	}
	return false
}
