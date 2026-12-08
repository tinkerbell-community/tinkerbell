package webhttp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	tinkv1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	bmcv1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/pkg/constant"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const agentOne = "52:54:00:00:00:02"

// newNamedTaskWorkflow returns a Workflow as upstream's v1alpha2 has it midway: three named
// Workflow Tasks, the first done, the second running its second Action, the third not started.
func newNamedTaskWorkflow() *tinkv1alpha2.Workflow {
	timeout := int64(600)
	start := metav1.Now()
	hw := &tinkv1alpha2.SimpleReference{Name: "hw-v2"}
	return &tinkv1alpha2.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "provision", Namespace: "default", CreationTimestamp: metav1.Now()},
		Spec: tinkv1alpha2.WorkflowSpec{
			TimeoutSeconds: &timeout,
			Tasks: []tinkv1alpha2.WorkflowTask{
				{
					Name:    "partition",
					Target:  tinkv1alpha2.WorkflowTaskTarget{HardwareRef: hw},
					TaskRef: &tinkv1alpha2.SimpleReference{Name: "partition-disks"},
					Boot: &tinkv1alpha2.Boot{
						Method:        tinkv1alpha2.BootMethodNetboot,
						NetbootPolicy: tinkv1alpha2.NetbootPolicyEnabledDuringTask,
					},
				},
				{
					Name:    "install",
					Target:  tinkv1alpha2.WorkflowTaskTarget{HardwareRef: hw},
					TaskRef: &tinkv1alpha2.SimpleReference{Name: "install-os"},
				},
				{
					Name:    "finish",
					Target:  tinkv1alpha2.WorkflowTaskTarget{AgentID: agentOne},
					TaskRef: &tinkv1alpha2.SimpleReference{Name: "finish"},
				},
			},
		},
		Status: tinkv1alpha2.WorkflowStatus{
			StartTime: &start,
			Tasks: []tinkv1alpha2.WorkflowTaskStatus{
				{
					Name: "partition", State: tinkv1alpha2.WorkflowTaskStateSucceeded, AgentID: agentOne,
					Actions: []tinkv1alpha2.ActionStatus{{
						Action: tinkv1alpha2.Action{Name: "wipe", Image: "alpine"},
						State:  tinkv1alpha2.ActionStateSucceeded, StartTime: &start,
					}},
				},
				{
					Name: "install", State: tinkv1alpha2.WorkflowTaskStateRunning, AgentID: agentOne,
					Actions: []tinkv1alpha2.ActionStatus{
						{
							Action: tinkv1alpha2.Action{Name: "wipe-again", Image: "alpine"},
							State:  tinkv1alpha2.ActionStateSucceeded, StartTime: &start,
						},
						{
							Action: tinkv1alpha2.Action{Name: "stream", Image: "image2disk"},
							State:  tinkv1alpha2.ActionStateRunning, StartTime: &start, Message: "writing the image",
						},
					},
				},
				{
					Name: "finish", State: tinkv1alpha2.WorkflowTaskStatePending, AgentID: agentOne,
					Actions: []tinkv1alpha2.ActionStatus{{
						Action: tinkv1alpha2.Action{Name: "done", Image: "alpine"},
						State:  tinkv1alpha2.ActionStatePending,
					}},
				},
			},
			Conditions: []metav1.Condition{
				{Type: tinkv1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionUnknown, Reason: tinkv1alpha2.ReasonRunning},
				{Type: tinkv1alpha2.Queued, Status: metav1.ConditionFalse, Reason: tinkv1alpha2.QueuedReasonStarted},
				{Type: tinkv1alpha2.WorkflowConditionDisabled, Status: metav1.ConditionFalse, Reason: "Enabled"},
				{Type: tinkv1alpha2.TemplateRenderedSuccess, Status: metav1.ConditionTrue, Reason: "Complete"},
			},
		},
	}
}

// The rows show the names of the Workflow Tasks, their states and the current Action.
func TestWorkflowViewNamedTasks(t *testing.T) {
	wf := newNamedTaskWorkflow()

	row := toWorkflowRow(*wf)
	if row.State != "Running" || row.Task != "install" || row.Action != "stream" || row.Agent != agentOne || row.Disabled {
		t.Errorf("row = %+v; want Running at task install, action stream, on %s", row, agentOne)
	}
	if len(row.Tasks) != 3 || row.Tasks[0].Name != "partition-disks" || row.Tasks[0].Task != "partition" || row.Tasks[0].Namespace != "default" {
		t.Errorf("row tasks = %+v; want the three Workflow Tasks, each with its own name and its Task in the Workflow's namespace", row.Tasks)
	}

	d := workflowDetail(wf)
	var names, states []string
	for _, rt := range d.RenderedTasks {
		names = append(names, rt.Name)
		states = append(states, rt.State)
	}
	if got, want := strings.Join(names, ","), "partition,install,finish"; got != want {
		t.Errorf("task names = %s, want %s", got, want)
	}
	if got, want := strings.Join(states, ","), "Succeeded,Running,Pending"; got != want {
		t.Errorf("task states = %s, want %s", got, want)
	}
	if len(d.RenderedTasks) != 3 {
		t.Fatalf("rendered tasks = %+v", d.RenderedTasks)
	}
	if d.Task != "install" || d.Action != "stream" || d.State != "Running" {
		t.Errorf("detail at %q/%q in state %q; want install/stream, Running", d.Task, d.Action, d.State)
	}
	if install := d.RenderedTasks[1]; len(install.Actions) != 2 || install.Actions[1].Name != "stream" || install.Actions[1].State != "Running" || install.Actions[1].Message != "writing the image" {
		t.Errorf("install = %+v", install)
	}
	if got := d.Tasks[2]; got.Task != "finish" || got.AgentID != agentOne || got.Hardware != "" {
		t.Errorf("finish = %+v; want it on the Agent, with no Hardware", got)
	}
	if got := d.Tasks[0]; got.Hardware != "default/hw-v2" || got.BootOptions != "Netboot, EnabledDuringTask" {
		t.Errorf("partition = %+v", got)
	}
	if len(d.Hardware) != 1 || d.Hardware[0] != "default/hw-v2" {
		t.Errorf("Hardware = %v", d.Hardware)
	}
	conditions := map[string]string{}
	for _, c := range d.Conditions {
		conditions[c.Type] = c.Status + "/" + c.Reason
	}
	for typ, want := range map[string]string{"Succeeded": "Unknown/Running", "Queued": "False/Started", "Disabled": "False/Enabled", "TemplateRenderedSuccess": "True/Complete"} {
		if conditions[typ] != want {
			t.Errorf("condition %s = %q, want %q", typ, conditions[typ], want)
		}
	}
	if d.TemplateRendering != "successful" {
		t.Errorf("TemplateRendering = %q", d.TemplateRendering)
	}

	kubeClient := newFakeKubeClient(newTestNamespace("default"), wf)
	c, w := setupTestContext("/workflows/default/provision", kubeClient)
	c.Params = gin.Params{{Key: "namespace", Value: "default"}, {Key: "name", Value: "provision"}}
	HandleWorkflowDetail(c, testLog)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"partition", "install", "finish", "stream", "writing the image", "Succeeded", "Queued"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page should contain %q", want)
		}
	}
}

func TestWorkflowViewQueuedAndDisabled(t *testing.T) {
	wf := newNamedTaskWorkflow()
	wf.Status.Tasks = nil
	wf.Status.StartTime = nil
	wf.Annotations = map[string]string{constant.DisabledAnnotation: "waiting for the maintenance window"}
	wf.Status.Conditions = []metav1.Condition{
		{Type: tinkv1alpha2.WorkflowConditionSucceeded, Status: metav1.ConditionUnknown, Reason: tinkv1alpha2.ReasonPending},
		{Type: tinkv1alpha2.Queued, Status: metav1.ConditionTrue, Reason: tinkv1alpha2.QueuedReasonWaitingForWorkflow, Message: "behind other"},
	}
	if row := toWorkflowRow(*wf); !row.Disabled || row.State != "Queued" || row.Task != "" {
		t.Errorf("row = %+v; want disabled, Queued, no current task", row)
	}
	d := workflowDetail(wf)
	if got := rowValue(d.Details, "Disabled Reason"); got != "waiting for the maintenance window" {
		t.Errorf("Disabled Reason = %q", got)
	}

	wf.Annotations[constant.DisabledAnnotation] = ""
	if row := toWorkflowRow(*wf); row.Disabled {
		t.Error("an annotation without a reason does not disable the Workflow")
	}
}

// Enabling a Workflow removes the disabled annotation, and nothing else of the object changes.
func TestEnableWorkflowPatchesAnnotation(t *testing.T) {
	wf := newNamedTaskWorkflow()
	wf.Annotations = map[string]string{constant.DisabledAnnotation: "maintenance", "keep": "me"}
	k := newFakeKubeClient(newTestNamespace("default"), wf)
	ctx := context.Background()

	got, err := k.EnableWorkflow(ctx, "default", "provision")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Annotations[constant.DisabledAnnotation]; ok || got.Annotations["keep"] != "me" {
		t.Errorf("returned annotations = %v; want only keep", got.Annotations)
	}
	var stored tinkv1alpha2.Workflow
	if err := k.Get(ctx, client.ObjectKey{Namespace: "default", Name: "provision"}, &stored); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored.Annotations[constant.DisabledAnnotation]; ok || stored.Annotations["keep"] != "me" {
		t.Errorf("stored annotations = %v; want only keep", stored.Annotations)
	}
	if len(stored.Spec.Tasks) != 3 {
		t.Errorf("the spec changed: %+v", stored.Spec)
	}

	// An enabled Workflow stays enabled.
	if _, err := k.EnableWorkflow(ctx, "default", "provision"); err != nil {
		t.Errorf("enabling an enabled Workflow: %v", err)
	}
}

// Disabling needs a reason, because an annotation without one does not disable.
func TestDisableWorkflowRequiresReason(t *testing.T) {
	k := newFakeKubeClient(newTestNamespace("default"), newNamedTaskWorkflow())
	ctx := context.Background()

	for _, reason := range []string{"", "  "} {
		if _, err := k.DisableWorkflow(ctx, "default", "provision", reason); err == nil {
			t.Errorf("DisableWorkflow(%q) succeeded", reason)
		}
	}
	got, err := k.DisableWorkflow(ctx, "default", "provision", "hold on")
	if err != nil {
		t.Fatal(err)
	}
	if got.Annotations[constant.DisabledAnnotation] != "hold on" {
		t.Errorf("annotations = %v", got.Annotations)
	}
	if row := toWorkflowRow(*got); !row.Disabled {
		t.Error("the Workflow shows enabled")
	}
}

func newVocabularyJob() *bmcv1alpha2.Job {
	restart, on := bmcv1alpha2.PowerOperationForceRestart, bmcv1alpha2.PowerOperationOn
	enable, url := true, "http://boot.example/ipxe.efi"
	timeout := int64(90)
	return &bmcv1alpha2.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "vocab", Namespace: "default", CreationTimestamp: metav1.Now()},
		Spec: bmcv1alpha2.JobSpec{
			HardwareRef: &bmcv1alpha2.SimpleReference{Name: "hw-v2"},
			Operations: []bmcv1alpha2.Operation{
				{Power: &restart, TimeoutSeconds: &timeout},
				{BootDevice: &bmcv1alpha2.BootDeviceOperation{Name: bmcv1alpha2.BootDevicePXE, Override: bmcv1alpha2.BootOverrideOnce, Mode: bmcv1alpha2.BootDeviceModeUEFI}},
				{VirtualMedia: &bmcv1alpha2.VirtualMediaOperation{Kind: bmcv1alpha2.VirtualMediaCD, State: bmcv1alpha2.VirtualMediaStateInserted, URL: url}},
				{SecureBoot: &bmcv1alpha2.SecureBootOperation{Enabled: &enable}},
				{Power: &on},
			},
		},
		Status: bmcv1alpha2.JobStatus{
			CompletedOperations: 1,
			Conditions: []bmcv1alpha2.Condition{
				{Type: bmcv1alpha2.ConditionTypeQueued, Status: bmcv1alpha2.ConditionStatusTrue, Message: "waiting for Job default/ahead"},
			},
		},
	}
}

func TestJobViewOperationVocabulary(t *testing.T) {
	job := newVocabularyJob()

	want := "power ForceRestart, boot device PXE (Once, UEFI), virtual media CD Inserted: http://boot.example/ipxe.efi, secure boot on, power On"
	if got := toBMCJobRow(job).Operations; got != want {
		t.Errorf("Operations = %q\nwant %q", got, want)
	}

	d := bmcJobDetail(job)
	if len(d.Operations) != 5 {
		t.Fatalf("operations = %+v", d.Operations)
	}
	for i, want := range []struct{ kind, details string }{
		{"Power", "ForceRestart"}, {"Boot Device", "PXE (Once, UEFI)"}, {"Virtual Media", "CD Inserted: http://boot.example/ipxe.efi"}, {"Secure Boot", "on"}, {"Power", "On"},
	} {
		if op := d.Operations[i]; op.Kind != want.kind || op.Details != want.details {
			t.Errorf("operation %d = %q %q, want %q %q", i, op.Kind, op.Details, want.kind, want.details)
		}
	}
	if d.Operations[0].Timeout != "90s" || !d.Operations[0].Done || d.Operations[1].Done {
		t.Errorf("operations = %+v; want the first done with a 90s timeout", d.Operations)
	}
	if d.Status != statusQueued {
		t.Errorf("Status = %q; a queued Job has not started", d.Status)
	}
	if len(d.Conditions) != 1 || d.Conditions[0].Type != "Queued" || d.Conditions[0].Message != "waiting for Job default/ahead" {
		t.Errorf("Conditions = %+v", d.Conditions)
	}
}
