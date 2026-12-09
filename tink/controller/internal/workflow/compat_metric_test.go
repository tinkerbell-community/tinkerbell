package workflow

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// The compatibility-mode Workflows are counted, finished or not, so that an operator can tell when
// none is left and the compatibility code can go.
func TestCompatWorkflowCollector(t *testing.T) {
	wf := func(name string, compat, finished bool) *v1alpha2.Workflow {
		w := &v1alpha2.Workflow{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
		w.Spec.Tasks = []v1alpha2.WorkflowTask{{}}
		if compat {
			w.Annotations = map[string]string{conversion.AnnotationTemplate: "tpl"}
		} else {
			w.Spec.Tasks[0].TaskRef = &v1alpha2.SimpleReference{Name: "task"}
		}
		if finished {
			w.Status.Conditions = []metav1.Condition{{Type: v1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionTrue, Reason: "Done"}}
		}
		return w
	}
	c := fake.NewClientBuilder().WithScheme(runtimescheme).WithObjects(
		wf("running", true, false),
		wf("pending", true, false),
		wf("done", true, true),
		wf("tasks", false, false),
	).Build()

	const want = `
# HELP tinkerbell_compat_workflows Workflows that run a v1alpha1 Template in v1alpha1 compatibility mode, by whether they have finished.
# TYPE tinkerbell_compat_workflows gauge
tinkerbell_compat_workflows{finished="false"} 2
tinkerbell_compat_workflows{finished="true"} 1
`
	if err := testutil.CollectAndCompare(NewCompatWorkflowCollector(c), strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}
