package webhttp

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	tinkv1alpha1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/tinkerbell"
	tinkv1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/constant"
	"github.com/tinkerbell/tinkerbell/ui/templates"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// workflowState returns the state of a Workflow, from its Succeeded and Queued
// conditions: Queued, Pending, Running, Succeeded or Failed. It is empty when
// the controller has not reported yet.
func workflowState(wf *tinkv1alpha2.Workflow) string {
	succeeded := apimeta.FindStatusCondition(wf.Status.Conditions, tinkv1alpha2.WorkflowConditionSucceeded)
	switch {
	case succeeded != nil && succeeded.Status == metav1.ConditionTrue:
		return "Succeeded"
	case succeeded != nil && succeeded.Status == metav1.ConditionFalse:
		return "Failed"
	case apimeta.IsStatusConditionTrue(wf.Status.Conditions, tinkv1alpha2.Queued):
		return statusQueued
	case succeeded == nil:
		return ""
	case succeeded.Reason == tinkv1alpha2.ReasonRunning:
		return statusRunning
	}
	return statusPending
}

// workflowDisabledReason returns the reason the Workflow is disabled, and
// whether it is. An annotation without a reason does not disable it.
func workflowDisabledReason(wf *tinkv1alpha2.Workflow) (string, bool) {
	reason := wf.Annotations[constant.DisabledAnnotation]
	return reason, reason != ""
}

// currentTaskAction returns the index of the first Workflow Task of the status
// that has not succeeded and, in it, of the first Action that has not (-1 when
// none is left). ok is false when every Task has succeeded, or there are none.
// It is the rule of the Tink engine's Current, which this package cannot import.
func currentTaskAction(wf *tinkv1alpha2.Workflow) (task, action int, ok bool) {
	for j := range wf.Status.Tasks {
		t := &wf.Status.Tasks[j]
		if t.State == tinkv1alpha2.WorkflowTaskStateSucceeded {
			continue
		}
		action = -1
		for k := range t.Actions {
			if t.Actions[k].State != tinkv1alpha2.ActionStateSucceeded {
				action = k
				break
			}
		}
		return j, action, true
	}
	return -1, -1, false
}

// workflowAgent returns the Agent running the Workflow's current Task, or its
// last one when it is done.
func workflowAgent(wf *tinkv1alpha2.Workflow) string {
	j, _, ok := currentTaskAction(wf)
	if !ok {
		j = len(wf.Status.Tasks) - 1
	}
	if j < 0 {
		return ""
	}
	return wf.Status.Tasks[j].AgentID
}

// workflowTemplate returns the deprecated v1alpha1 Template a Workflow created
// through v1alpha1 runs, and whether it runs it in v1alpha1 compatibility mode:
// it references no Tasks, so the Workflow engine renders the Template.
func workflowTemplate(wf *tinkv1alpha2.Workflow) (string, bool) {
	tpl := wf.Annotations[conversion.AnnotationTemplate]
	if tpl == "" {
		return "", false
	}
	for _, t := range wf.Spec.Tasks {
		if t.TaskRef != nil {
			return tpl, false
		}
	}
	return tpl, true
}

// workflowTaskRefs describes the Tasks of a Workflow.
func workflowTaskRefs(wf *tinkv1alpha2.Workflow) []templates.TaskRef {
	refs := make([]templates.TaskRef, 0, len(wf.Spec.Tasks))
	for _, t := range wf.Spec.Tasks {
		ref := templates.TaskRef{Task: t.Name, AgentID: t.Target.AgentID, Timeout: seconds(t.TimeoutSeconds)}
		if t.TaskRef != nil {
			ref.Name, ref.Namespace = t.TaskRef.Name, wf.Namespace
		}
		if r := t.Target.HardwareRef; r != nil && r.Name != "" {
			ref.Hardware = wf.Namespace + "/" + r.Name
		}
		if t.Boot != nil {
			ref.BootOptions = describeBoot(*t.Boot)
		}
		refs = append(refs, ref)
	}
	return refs
}

// describeBoot summarizes boot options, e.g. "Netboot, EnabledDuringTask".
func describeBoot(b tinkv1alpha2.Boot) string {
	var parts []string
	if b.Method != "" {
		parts = append(parts, string(b.Method))
	}
	if b.NetbootPolicy != "" {
		parts = append(parts, string(b.NetbootPolicy))
	}
	if b.ISOBoot != nil && b.ISOBoot.URL != "" {
		parts = append(parts, "ISO "+b.ISOBoot.URL)
	}
	if c := b.CustomBoot; c != nil {
		parts = append(parts, fmt.Sprintf("%d pre and %d post operations", len(c.PreOperations), len(c.PostOperations)))
	}
	return strings.Join(parts, ", ")
}

// workflowHardware lists the distinct Hardware a Workflow's Tasks run against.
func workflowHardware(wf *tinkv1alpha2.Workflow) []string {
	var out []string
	for _, t := range wf.Spec.Tasks {
		if r := t.Target.HardwareRef; r != nil && r.Name != "" {
			if hw := wf.Namespace + "/" + r.Name; !slices.Contains(out, hw) {
				out = append(out, hw)
			}
		}
	}
	return out
}

// templateRendering returns whether the Workflow's Tasks rendered, the way
// v1alpha1 reported it in status.templateRendering.
func templateRendering(wf *tinkv1alpha2.Workflow) string {
	for _, c := range wf.Status.Conditions {
		if c.Type == tinkv1alpha2.TemplateRenderedSuccess {
			if c.Status == metav1.ConditionTrue {
				return string(tinkv1alpha1.TemplateRenderingSuccessful)
			}
			return string(tinkv1alpha1.TemplateRenderingFailed)
		}
	}
	return ""
}

// toWorkflowRow converts a Workflow resource into its list-view representation.
// CanUpdate is left false; call setCanUpdatePermissions afterwards to fill it
// in for disabled rows.
func toWorkflowRow(wf tinkv1alpha2.Workflow) templates.Workflow {
	tpl, _ := workflowTemplate(&wf)
	var tasks []templates.TaskRef
	for _, t := range workflowTaskRefs(&wf) {
		if t.Name != "" {
			tasks = append(tasks, t)
		}
	}
	_, disabled := workflowDisabledReason(&wf)
	row := templates.Workflow{
		Name:        wf.Name,
		Namespace:   wf.Namespace,
		TemplateRef: tpl,
		Tasks:       tasks,
		State:       workflowState(&wf),
		Disabled:    disabled,
		Agent:       workflowAgent(&wf),
		CreatedAt:   wf.GetCreationTimestamp().Format(timeFormat),
	}
	if j, k, ok := currentTaskAction(&wf); ok {
		row.Task = wf.Status.Tasks[j].Name
		if k >= 0 {
			row.Action = wf.Status.Tasks[j].Actions[k].Name
		}
	}
	return row
}

// workflowDetail builds the workflow detail page data, without the YAML views
// and permissions.
func workflowDetail(wf *tinkv1alpha2.Workflow) templates.WorkflowDetail {
	row := toWorkflowRow(*wf)
	d := templates.WorkflowDetail{
		Name:              wf.Name,
		Namespace:         wf.Namespace,
		TemplateRef:       row.TemplateRef,
		Hardware:          workflowHardware(wf),
		State:             row.State,
		Disabled:          row.Disabled,
		Task:              row.Task,
		Action:            row.Action,
		Agent:             row.Agent,
		TemplateRendering: templateRendering(wf),
		CreatedAt:         row.CreatedAt,
		Labels:            wf.Labels,
		Annotations:       wf.Annotations,
		Tasks:             workflowTaskRefs(wf),
		Conditions:        metaConditions(wf.Status.Conditions),
	}
	_, d.CompatibilityMode = workflowTemplate(wf)
	d.Details = workflowDetailRows(wf)
	for _, t := range wf.Status.Tasks {
		task := templates.RenderedTask{Name: t.Name, AgentID: t.AgentID, State: string(t.State), Message: reasonMessage(t.Reason, t.Message)}
		for _, a := range t.Actions {
			task.Actions = append(task.Actions, templates.RenderedAction{
				Name:     a.Name,
				Image:    a.Image,
				State:    string(a.State),
				Started:  formatTime(a.StartTime),
				Duration: duration(a.StartTime, a.EndTime),
				Message:  reasonMessage(a.Reason, a.Message),
			})
		}
		d.RenderedTasks = append(d.RenderedTasks, task)
	}
	return d
}

// workflowDetailRows describes the Workflow as a whole.
func workflowDetailRows(wf *tinkv1alpha2.Workflow) []templates.InfoRow {
	agents := make([]string, 0, len(wf.Spec.Agents))
	for _, a := range wf.Spec.Agents {
		agents = append(agents, a.ID)
	}
	rows := []templates.InfoRow{
		{Name: "Timeout", Value: seconds(wf.Spec.TimeoutSeconds)},
		{Name: "Started", Value: formatTime(wf.Status.StartTime)},
		{Name: "Agents", Value: strings.Join(agents, ", ")},
		{Name: "References", Value: strings.Join(slices.Sorted(maps.Keys(wf.Spec.References)), ", ")},
		{Name: "Environment", Value: keyValues(wf.Spec.Env)},
		{Name: "Vars", Value: keyValues(wf.Spec.Vars)},
		{Name: "Volumes", Value: joinStrings(wf.Spec.Volumes)},
	}
	if reason, ok := workflowDisabledReason(wf); ok {
		rows = append(rows, templates.InfoRow{Name: "Disabled Reason", Value: reason})
	}
	if c := apimeta.FindStatusCondition(wf.Status.Conditions, tinkv1alpha2.WorkflowConditionSucceeded); c != nil && c.Status != metav1.ConditionUnknown {
		rows = append(rows, templates.InfoRow{Name: "Result", Value: reasonMessage(c.Reason, c.Message)})
	}
	return rows
}

// reasonMessage joins a reason and a message, either of which may be empty.
func reasonMessage(reason, message string) string {
	switch {
	case reason == "":
		return message
	case message == "":
		return reason
	}
	return reason + ": " + message
}

// duration formats the time between two optional times, empty when unfinished.
func duration(start, end *metav1.Time) string {
	if start == nil || end == nil {
		return ""
	}
	return end.Sub(start.Time).Round(time.Second).String()
}
