package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const twoVersions = `---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: things.example.org
spec:
  group: example.org
  names:
    kind: Thing
    plural: things
  scope: Namespaced
  versions:
  - name: v1alpha1
    served: true
    storage: false
    schema:
      openAPIV3Schema:
        description: the old Thing
        type: object
        properties:
          description:
            description: a property that is named description
            type: string
          spec:
            description: the spec
            type: object
            properties:
              list:
                description: a list
                type: array
                items:
                  description: one item
                  type: string
              map:
                description: a map
                type: object
                additionalProperties:
                  description: one value
                  type: string
            x-kubernetes-validations:
            - rule: "true"
              message: keep this message
  - name: v1alpha2
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        description: the new Thing
        type: object
`

func write(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "crd.yaml")
	if err := os.WriteFile(f, []byte(twoVersions), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func read(t *testing.T, f string) (map[string]any, string) {
	t.Helper()
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	var crd map[string]any
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	return crd, string(raw)
}

func TestTrimDropsVersion(t *testing.T) {
	f := write(t)
	if err := trim(f, "v1alpha1"); err != nil {
		t.Fatal(err)
	}
	crd, _ := read(t, f)
	versions := crd["spec"].(map[string]any)["versions"].([]any)
	if len(versions) != 1 || versions[0].(map[string]any)["name"] != "v1alpha2" {
		t.Errorf("versions = %v, want only v1alpha2", versions)
	}
}

// TestTrimDescriptions strips the schema descriptions of one version and nothing else: not another
// version's, not a property that happens to be named description, and not a validation message.
func TestTrimDescriptions(t *testing.T) {
	f := write(t)
	if err := trimDescriptions(f, "v1alpha1"); err != nil {
		t.Fatal(err)
	}
	crd, raw := read(t, f)
	versions := crd["spec"].(map[string]any)["versions"].([]any)
	old := versions[0].(map[string]any)["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)
	if _, ok := old["description"]; ok {
		t.Error("the v1alpha1 root description survived")
	}
	props := old["properties"].(map[string]any)
	if _, ok := props["description"]; !ok {
		t.Error("the property named description was removed")
	}
	if _, ok := props["description"].(map[string]any)["description"]; ok {
		t.Error("the description of the property named description survived")
	}
	spec := props["spec"].(map[string]any)
	list := spec["properties"].(map[string]any)["list"].(map[string]any)
	if _, ok := list["description"]; ok {
		t.Error("a list's description survived")
	}
	if _, ok := list["items"].(map[string]any)["description"]; ok {
		t.Error("an item's description survived")
	}
	values := spec["properties"].(map[string]any)["map"].(map[string]any)["additionalProperties"].(map[string]any)
	if _, ok := values["description"]; ok {
		t.Error("a map value's description survived")
	}
	if !strings.Contains(raw, "keep this message") {
		t.Error("a validation message was removed")
	}
	if !strings.Contains(raw, "the new Thing") {
		t.Error("the v1alpha2 description was removed")
	}
}

func TestTrimDescriptionsUnknownVersion(t *testing.T) {
	if err := trimDescriptions(write(t), "v1beta1"); err == nil {
		t.Error("an unknown version was accepted")
	}
}
