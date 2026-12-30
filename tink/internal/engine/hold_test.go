package engine

import (
	"testing"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHoldsHardware(t *testing.T) {
	started := func(w *v1alpha2.Workflow) { w.Status.StartTime = now.DeepCopy() }
	finished := func(s metav1.ConditionStatus) func(*v1alpha2.Workflow) {
		return func(w *v1alpha2.Workflow) { SetSucceeded(w, s, "r", "", now) }
	}
	deleting := func(w *v1alpha2.Workflow) { w.DeletionTimestamp = now.DeepCopy() }
	disabled := func(w *v1alpha2.Workflow) {
		w.Annotations = map[string]string{AnnotationDisabled: "maintenance"}
	}
	noRender := func(w *v1alpha2.Workflow) { SetRenderFailed(w, "bad", now) }

	tests := map[string]struct {
		mutate []func(*v1alpha2.Workflow)
		want   bool
	}{
		"not started":                {nil, true},
		"started":                    {[]func(*v1alpha2.Workflow){started}, true},
		"started, disabled":          {[]func(*v1alpha2.Workflow){started, disabled}, true},
		"started, cannot render":     {[]func(*v1alpha2.Workflow){started, noRender}, true},
		"not started, disabled":      {[]func(*v1alpha2.Workflow){disabled}, false},
		"not started, cannot render": {[]func(*v1alpha2.Workflow){noRender}, false},
		"rendered":                   {[]func(*v1alpha2.Workflow){func(w *v1alpha2.Workflow) { SetRenderSucceeded(w, now) }}, true},
		"succeeded":                  {[]func(*v1alpha2.Workflow){started, finished(metav1.ConditionTrue)}, false},
		"failed":                     {[]func(*v1alpha2.Workflow){started, finished(metav1.ConditionFalse)}, false},
		"started, Succeeded unknown": {[]func(*v1alpha2.Workflow){started, finished(metav1.ConditionUnknown)}, true},
		"deleting":                   {[]func(*v1alpha2.Workflow){deleting}, false},
		"started, deleting":          {[]func(*v1alpha2.Workflow){started, deleting}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wf := &v1alpha2.Workflow{}
			for _, m := range tt.mutate {
				m(wf)
			}
			if got := HoldsHardware(wf); got != tt.want {
				t.Errorf("HoldsHardware = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRenderConditions(t *testing.T) {
	wf := &v1alpha2.Workflow{}
	wf.Generation = 3
	if CannotRender(wf) {
		t.Fatal("a Workflow with no condition cannot render")
	}
	SetRenderFailed(wf, "boom", now)
	c := apimeta.FindStatusCondition(wf.Status.Conditions, v1alpha2.TemplateRenderedSuccess)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != v1alpha2.ReasonRenderFailed || c.Message != "boom" || c.ObservedGeneration != 3 {
		t.Fatalf("after SetRenderFailed: %+v", c)
	}
	if !CannotRender(wf) {
		t.Error("CannotRender = false after SetRenderFailed")
	}
	SetRenderSucceeded(wf, now)
	c = apimeta.FindStatusCondition(wf.Status.Conditions, v1alpha2.TemplateRenderedSuccess)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != ReasonRendered {
		t.Fatalf("after SetRenderSucceeded: %+v", c)
	}
	if CannotRender(wf) {
		t.Error("CannotRender = true after SetRenderSucceeded")
	}
}
