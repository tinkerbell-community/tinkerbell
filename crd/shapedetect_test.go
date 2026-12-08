package crd

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestIsUpstreamShaped(t *testing.T) {
	obj := func(spec any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	}
	for _, tc := range []struct {
		name string
		kind string
		spec any
		want bool
	}{
		{"hardware with agent", "Hardware", map[string]any{"agent": map[string]any{"id": "x"}}, true},
		{"hardware with a numeric prefix", "Hardware", map[string]any{"networkInterfaces": map[string]any{"aa": map[string]any{"ipam": map[string]any{"ipv4": map[string]any{"prefix": int64(24)}}}}}, true},
		{"legacy hardware", "Hardware", map[string]any{"agentID": "x", "arch": "arm64"}, false},
		{"hardware valid in both shapes", "Hardware", map[string]any{"instance": map[string]any{"lookupID": "x"}}, false},
		{"hardware with no spec", "Hardware", nil, false},
		{"hardware with a stale field in neither shape", "Hardware", map[string]any{"agent": map[string]any{"id": "x"}, "stale": true}, false},
		{"workflow with a target", "Workflow", map[string]any{"tasks": []any{map[string]any{"name": "a", "target": map[string]any{"agentID": "x"}}}}, true},
		{"legacy workflow", "Workflow", map[string]any{"tasks": []any{map[string]any{"agentID": "x", "taskRef": map[string]any{"name": "t", "namespace": "n"}}}}, false},
		{"task", "Task", map[string]any{"actions": []any{map[string]any{"name": "a", "image": "i"}}}, false},
		{"upstream job", "Job", map[string]any{"connection": map[string]any{"host": "h", "credentialsSecretRef": map[string]any{"name": "s"}}, "operations": []any{}}, true},
		{"job valid in both shapes", "Job", map[string]any{"connection": map[string]any{"host": "h"}}, false},
	} {
		if got := isUpstreamShaped(tc.kind, obj(tc.spec)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
