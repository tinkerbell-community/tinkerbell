package conversion

import (
	"encoding/json"
	"slices"
	"testing"

	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestProviderNameToV1Alpha2(t *testing.T) {
	got, ok := ProviderNameToV1Alpha2("IPMI")
	if !ok || !slices.Equal(got, []bmcv2.ProviderName{bmcv2.ProviderNameIPMITool, bmcv2.ProviderNameIPMI}) {
		t.Fatalf("ipmi = %v, %v", got, ok)
	}
	if got, ok := ProviderNameToV1Alpha2("gofish"); !ok || !slices.Equal(got, []bmcv2.ProviderName{bmcv2.ProviderNameRedfish}) {
		t.Fatalf("gofish = %v, %v", got, ok)
	}
	if _, ok := ProviderNameToV1Alpha2("nope"); ok {
		t.Fatal("unknown provider name was accepted")
	}
}

func TestActionsToV1Alpha2Operations(t *testing.T) {
	on := bmcv1.PowerOn
	ops := ActionsToV1Alpha2Operations([]bmcv1.Action{{PowerAction: &on}})
	if len(ops) != 1 || ops[0].Power == nil || *ops[0].Power != bmcv2.PowerOperationOn {
		t.Fatalf("ops = %+v", ops)
	}
}

func TestAttributesPatternToV1Alpha2(t *testing.T) {
	got, err := AttributesPatternToV1Alpha2(`{"cpu":{"totalCores":[8]}}`)
	if err != nil || string(got) != `{"cpu":{"totalCores":[8]}}` {
		t.Fatalf("got %s, %v", got, err)
	}
	if _, err := AttributesPatternToV1Alpha2(`{"cpu":{"nope":[8]}}`); err == nil {
		t.Fatal("an unknown attribute was accepted")
	}
}

func TestMigrateStash(t *testing.T) {
	type spec struct{ A int }
	oldSpec, newSpec := spec{1}, spec{2}
	oldHash, _ := hashOf(oldSpec)
	mk := func(specHash string) *metav1.ObjectMeta {
		b, _ := json.Marshal(map[string]any{"spec": map[string]any{"x": 1}, "specHash": specHash, "status": map[string]any{"state": "S"}})
		return &metav1.ObjectMeta{Annotations: map[string]string{AnnotationV1Alpha1: string(b)}}
	}
	read := func(o *metav1.ObjectMeta) (s struct {
		Schema, SpecHash string
		Spec, Status     map[string]any
	},
	) {
		if err := json.Unmarshal([]byte(o.Annotations[AnnotationV1Alpha1]), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	t.Run("matching hash moves to the new spec", func(t *testing.T) {
		o := mk(oldHash)
		if ok, err := MigrateStash(o, AnnotationV1Alpha1, StashHashes{OldSpec: oldSpec, NewSpec: newSpec}); err != nil || !ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		want, _ := hashOf(newSpec)
		s := read(o)
		if s.Schema != StashSchema || s.SpecHash != want || s.Spec["x"] != float64(1) || s.Status["state"] != "S" {
			t.Fatalf("stash = %+v", s)
		}
	})
	t.Run("stale hash is cleared", func(t *testing.T) {
		o := mk("stale")
		if _, err := MigrateStash(o, AnnotationV1Alpha1, StashHashes{OldSpec: oldSpec, NewSpec: newSpec}); err != nil {
			t.Fatal(err)
		}
		if s := read(o); s.Schema != StashSchema || s.SpecHash != "" {
			t.Fatalf("stash = %+v", s)
		}
	})
	t.Run("current schema and absent stashes are left alone", func(t *testing.T) {
		o := &metav1.ObjectMeta{Annotations: map[string]string{AnnotationV1Alpha1: `{"schema":"2","spec":{},"specHash":"h","status":{}}`}}
		if ok, err := MigrateStash(o, AnnotationV1Alpha1, StashHashes{OldSpec: oldSpec, NewSpec: newSpec}); err != nil || ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if ok, err := MigrateStash(&metav1.ObjectMeta{}, AnnotationV1Alpha1, StashHashes{}); err != nil || ok {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
	})
	t.Run("status hash", func(t *testing.T) {
		oldSt, newSt := spec{10}, spec{20}
		sh, _ := hashOf(oldSt)
		b, _ := json.Marshal(map[string]any{"spec": map[string]any{}, "specHash": oldHash, "status": map[string]any{"status": 1, "statusHash": sh}})
		o := &metav1.ObjectMeta{Annotations: map[string]string{AnnotationV1Alpha1: string(b)}}
		if _, err := MigrateStash(o, AnnotationV1Alpha1, StashHashes{OldSpec: oldSpec, NewSpec: newSpec, OldStatus: oldSt, NewStatus: newSt}); err != nil {
			t.Fatal(err)
		}
		want, _ := hashOf(newSt)
		if s := read(o); s.Status["statusHash"] != want {
			t.Fatalf("status = %+v, want hash %s", s.Status, want)
		}
	})
}
