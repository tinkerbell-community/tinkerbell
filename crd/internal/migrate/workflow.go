package migrate

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	annotationDisabled = "tinkerbell.org/disabled"
	// disabledBySpec is the reason of the annotation that takes the place of spec.disabled.
	disabledBySpec = "migrated from spec.disabled"
	// compatTaskName is the one task of a Workflow that runs a v1alpha1 Template.
	compatTaskName = "template"
)

// Option adjusts Workflow.
type Option func(*options)

type options struct {
	hardwareAgents map[string]string
}

// WithHardwareAgents tells Workflow the agent ID of the Hardware of the Workflow's namespace, by name, so
// that a task whose agentID is not the agent of its Hardware is reported (D9): upstream runs a task that
// targets a Hardware on the Hardware's agent, and a stored Workflow carries no record of it.
func WithHardwareAgents(agents map[string]string) Option {
	return func(o *options) { o.hardwareAgents = agents }
}

// epoch stands for a time nothing recorded.
var epoch = metav1.Unix(0, 0)

// Workflow converts a Workflow stored in the fork's earlier v1alpha2 shape (WF 2.1, 2.2, 5.3). A Workflow in
// flight keeps what its Agent and its Jobs know it by: the ULIDs of its tasks and actions, the agent IDs,
// the time it started (so its deadline is unchanged) and the names of its Jobs. A Workflow that has not
// started has no status to carry.
//
// The fork's task names came from the Task each one referenced, which a Workflow does not hold, so a
// task is named after its taskRef (made a valid, unique name), and the status keeps those names.
func Workflow(in *legacy.Workflow, opts ...Option) (*v1alpha2.Workflow, []Lossy, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	var l lossy
	out := &v1alpha2.Workflow{TypeMeta: typeMeta("Workflow"), ObjectMeta: *in.DeepCopy()}
	st := &in.Status
	started := st.Metadata.Workflow.State != 0

	// spec.disabled held a Workflow back until it started, and was ignored afterwards.
	if d := in.Spec.Disabled; d != nil && *d && !started {
		if _, ok := out.Annotations[annotationDisabled]; !ok {
			if out.Annotations == nil {
				out.Annotations = map[string]string{}
			}
			out.Annotations[annotationDisabled] = disabledBySpec
		}
	}

	compat := in.Annotations[conversion.AnnotationTemplate] != ""
	for _, t := range in.Spec.Tasks {
		if t.TaskRef.Name != "" {
			compat = false
		}
	}
	out.Spec = workflowSpec(in, compat, &o, &l)
	out.Status = workflowStatus(in, out, compat, &l)

	if err := migrateStash(out, conversion.StashHashes{OldSpec: in.Spec, NewSpec: out.Spec, OldStatus: in.Status, NewStatus: out.Status}); err != nil {
		return nil, nil, err
	}
	return out, l, nil
}

func workflowSpec(in *legacy.Workflow, compat bool, o *options, l *lossy) v1alpha2.WorkflowSpec {
	s := in.Spec
	out := v1alpha2.WorkflowSpec{References: references("spec.references", in.Namespace, s.References, l)}
	switch {
	case s.TimeoutSeconds != nil && *s.TimeoutSeconds > 0:
		out.TimeoutSeconds = ptr(*s.TimeoutSeconds)
	case in.Status.GlobalTimeout > 0:
		// A Template's global_timeout was only in the status; the deadline has to survive.
		out.TimeoutSeconds = ptr(in.Status.GlobalTimeout)
	}
	if len(s.Vars) > 0 {
		out.Vars = maps.Clone(s.Vars)
	}
	if g := s.Globals; g != nil {
		out.Env = maps.Clone(g.Env)
		out.Volumes = volumes("spec.globals.volumes", g.Volumes, l)
		for _, k := range slices.Sorted(maps.Keys(g.TemplateMap)) {
			if had, ok := out.Vars[k]; ok && had != g.TemplateMap[k] {
				l.addf("spec.vars."+k, "spec.globals.templateMap has the same key; its value wins and %q is left out", had)
			}
			if out.Vars == nil {
				out.Vars = map[string]string{}
			}
			out.Vars[k] = g.TemplateMap[k]
		}
	}

	if compat {
		if t := compatTask(in, o, l); t != nil {
			out.Tasks = []v1alpha2.WorkflowTask{*t}
		}
		return out
	}
	seen := map[string]bool{}
	agents := map[string]bool{}
	for i, t := range s.Tasks {
		p := fmt.Sprintf("spec.tasks[%d]", i)
		name := slug(t.TaskRef.Name)
		if name == "" {
			name = fmt.Sprintf("task-%d", i)
		}
		task := v1alpha2.WorkflowTask{Name: uniqueName(name, seen), RenderPolicy: v1alpha2.RenderPolicyOnCreate}
		if t.TimeoutSeconds != nil && *t.TimeoutSeconds > 0 {
			task.TimeoutSeconds = ptr(*t.TimeoutSeconds)
		}
		switch ns := t.TaskRef.Namespace; {
		case t.TaskRef.Name == "":
		case ns != "" && ns != in.Namespace:
			l.addf(p+".taskRef.namespace", "the Task %s/%s is in another namespace, which upstream cannot name; the reference is left out", ns, t.TaskRef.Name)
		default:
			task.TaskRef = &v1alpha2.SimpleReference{Name: t.TaskRef.Name}
		}
		taskInputs(&task.TaskInputs, t.Extra, p+".extra", l)
		target(&task, &t, in.Namespace, p, o, l)
		if t.AgentID != "" && task.Target.AgentID != "" && !agents[t.AgentID] {
			agents[t.AgentID] = true
			out.Agents = append(out.Agents, v1alpha2.WorkflowAgent{ID: t.AgentID, Authentication: v1alpha2.WorkflowAgentAuthentication{Enrollment: &v1alpha2.WorkflowAgentEnrollment{}}})
		}
		if h := t.Hardware; h != nil && h.BootOptions != nil {
			task.Boot = boot(h.BootOptions, p+".hardware.bootOptions", l)
		}
		out.Tasks = append(out.Tasks, task)
	}
	return out
}

func taskInputs(out *v1alpha2.TaskInputs, e *legacy.Extra, path string, l *lossy) {
	if e == nil {
		return
	}
	out.Env = maps.Clone(e.Env)
	out.Vars = maps.Clone(e.TemplateMap)
	out.Volumes = volumes(path+".volumes", e.Volumes, l)
}

// target sets where a task runs. A Hardware runs the task on its own agent (D9); a task with only an
// agent targets the agent, which has no Hardware to say who it is, so it is enrolled.
func target(task *v1alpha2.WorkflowTask, t *legacy.WorkflowTask, namespace, path string, o *options, l *lossy) {
	if h := t.Hardware; h != nil && h.HardwareRef != nil && h.HardwareRef.Name != "" {
		ref := h.HardwareRef
		if ref.Namespace != "" && ref.Namespace != namespace {
			l.addf(path+".hardware.hardwareRef.namespace", "the Hardware %s/%s is in another namespace, which upstream cannot name; the reference is left out", ref.Namespace, ref.Name)
		} else {
			task.Target.HardwareRef = &v1alpha2.SimpleReference{Name: ref.Name}
			if want, ok := o.hardwareAgents[ref.Name]; ok && t.AgentID != "" && want != t.AgentID {
				l.addf(path+".agentID", "the task is handed to agent %q, but its Hardware %s runs tasks on agent %q, and upstream has no override; it will run on %q", t.AgentID, ref.Name, want, want)
			}
			return
		}
	}
	switch {
	case t.AgentID != "":
		task.Target.AgentID = t.AgentID
	default:
		l.addf(path+".target", "the task has neither an agentID nor a Hardware, and upstream needs one")
	}
}

// compatTask is the single task of a Workflow that runs a v1alpha1 Template: its Hardware and boot options.
// With no Hardware there is no task.
func compatTask(in *legacy.Workflow, o *options, l *lossy) *v1alpha2.WorkflowTask {
	for i, t := range in.Spec.Tasks {
		if t.Hardware == nil || t.Hardware.HardwareRef == nil || t.Hardware.HardwareRef.Name == "" {
			continue
		}
		p := fmt.Sprintf("spec.tasks[%d]", i)
		task := &v1alpha2.WorkflowTask{Name: compatTaskName, RenderPolicy: v1alpha2.RenderPolicyOnCreate}
		target(task, &t, in.Namespace, p, o, l)
		if task.Target.HardwareRef == nil {
			return nil
		}
		taskInputs(&task.TaskInputs, t.Extra, p+".extra", l)
		task.Boot = boot(t.Hardware.BootOptions, p+".hardware.bootOptions", l)
		if task.Boot == nil {
			// A task needs a Task or a boot; this one only names the Hardware.
			task.Boot = &v1alpha2.Boot{NetbootPolicy: v1alpha2.NetbootPolicyUnchanged}
		}
		return task
	}
	return nil
}

func boot(b *legacy.BootOptions, path string, l *lossy) *v1alpha2.Boot {
	if b == nil {
		return nil
	}
	out := &v1alpha2.Boot{}
	if b.ToggleNetboot {
		out.NetbootPolicy = v1alpha2.NetbootPolicyEnabledDuringTask
	}
	switch strings.ToLower(string(b.BootMode)) {
	case "":
	case "netboot":
		out.Method = v1alpha2.BootMethodNetboot
	case "isoboot", "iso":
		out.Method = v1alpha2.BootMethodISOBoot
		out.ISOBoot = &v1alpha2.ISOBoot{URL: b.ISOURL}
	case "customboot":
		out.Method = v1alpha2.BootMethodCustomBoot
		out.CustomBoot = &v1alpha2.CustomBoot{}
		if c := b.Customboot; c != nil {
			out.CustomBoot.PreOperations, _, _ = operations(c.PreOperations, path+".customboot.preOperations", l)
			out.CustomBoot.PostOperations, _, _ = operations(c.PostOperations, path+".customboot.postOperations", l)
		}
	default:
		l.addf(path+".bootMode", "boot mode %q is not one upstream knows and is left out", b.BootMode)
	}
	if out.IsZero() {
		return nil
	}
	return out
}

// ---- status ----

// taskState and reason: the state of the task a workflow state describes (WF 2.2).
func stateOf(s legacy.State, timedOutReason, failedReason string) (v1alpha2.WorkflowTaskState, string) {
	switch s {
	case legacy.StatePreparing:
		return v1alpha2.WorkflowTaskStatePreparing, ""
	case legacy.StatePending:
		return v1alpha2.WorkflowTaskStateWaitingForAgent, ""
	case legacy.StateRunning:
		return v1alpha2.WorkflowTaskStateRunning, ""
	case legacy.StatePost:
		return v1alpha2.WorkflowTaskStateFinishing, ""
	case legacy.StateSuccess:
		return v1alpha2.WorkflowTaskStateSucceeded, ""
	case legacy.StateFailed:
		return v1alpha2.WorkflowTaskStateFailed, failedReason
	case legacy.StateTimeout:
		return v1alpha2.WorkflowTaskStateFailed, timedOutReason
	}
	return v1alpha2.WorkflowTaskStatePending, ""
}

func actionState(s legacy.State) (v1alpha2.ActionState, string) {
	switch s {
	case legacy.StateRunning:
		return v1alpha2.ActionStateRunning, ""
	case legacy.StateSuccess:
		return v1alpha2.ActionStateSucceeded, ""
	case legacy.StateFailed:
		return v1alpha2.ActionStateFailed, ""
	case legacy.StateTimeout:
		return v1alpha2.ActionStateFailed, v1alpha2.ReasonTimedOut
	case legacy.StatePreparing, legacy.StatePending, legacy.StatePost:
		return v1alpha2.ActionStatePending, ""
	}
	return v1alpha2.ActionStatePending, ""
}

func hasCondition(conds []legacy.WorkflowCondition, t string) *legacy.WorkflowCondition {
	for i := range conds {
		if string(conds[i].Type) == t && conds[i].Status == metav1.ConditionTrue {
			return &conds[i]
		}
	}
	return nil
}

func conditionTime(conds []legacy.WorkflowCondition, t string) *metav1.Time {
	for _, c := range conds {
		if string(c.Type) == t && c.Time != nil {
			return c.Time.DeepCopy()
		}
	}
	return nil
}

// startTime is when the Workflow started: the deadline less its timeout, which is what its deadline was
// counted from; else when the status says it started; else, for one that is under way, the first action
// that ran, else its creation.
func startTime(in *legacy.Workflow) *metav1.Time {
	st := &in.Status
	if st.GlobalExecutionStop != nil && st.GlobalTimeout > 0 {
		return &metav1.Time{Time: st.GlobalExecutionStop.Add(-time.Duration(st.GlobalTimeout) * time.Second)}
	}
	if t := st.Metadata.Workflow.StartTime; t != nil {
		return t.DeepCopy()
	}
	if st.Metadata.Workflow.State == 0 {
		return nil
	}
	for _, t := range st.RenderedTasks {
		for _, a := range t.Actions {
			if a.Metadata.StartTime != nil {
				return a.Metadata.StartTime.DeepCopy()
			}
		}
	}
	return in.CreationTimestamp.DeepCopy()
}

func workflowStatus(in *legacy.Workflow, out *v1alpha2.Workflow, compat bool, l *lossy) v1alpha2.WorkflowStatus {
	st := &in.Status
	var res v1alpha2.WorkflowStatus
	res.StartTime = startTime(in)

	wf := st.Metadata.Workflow.State
	failedReason := v1alpha2.ReasonActionFailed
	if hasCondition(st.Conditions, "BootJobFailed") != nil || hasCondition(st.Conditions, "BootJobSetupFailed") != nil {
		failedReason = v1alpha2.ReasonBootFailed
	}

	rendered := st.RenderedTasks
	cur := currentTask(in)
	if wf == legacy.StateSuccess {
		cur = len(rendered)
	}
	if cur >= len(rendered) && len(rendered) > 0 && (wf == legacy.StateFailed || wf == legacy.StateTimeout) {
		cur = len(rendered) - 1
	}

	for j, rt := range rendered {
		name := rt.Name
		if !compat && len(rendered) == len(out.Spec.Tasks) {
			name = out.Spec.Tasks[j].Name
		}
		ts := v1alpha2.WorkflowTaskStatus{Name: name, ID: rt.Metadata.ID, AgentID: rt.Metadata.AgentID, Message: rt.Metadata.Message, State: v1alpha2.WorkflowTaskStatePending}
		if ts.Name == "" {
			ts.Name = fmt.Sprintf("task-%d", j)
		}
		ts.StartTime, ts.EndTime = rt.Metadata.StartTime.DeepCopy(), rt.Metadata.EndTime.DeepCopy()
		current := j == cur
		if current {
			m := st.Metadata.Task
			if ts.AgentID == "" {
				ts.AgentID = m.AgentID
			}
			if ts.StartTime == nil {
				ts.StartTime = m.StartTime.DeepCopy()
			}
			if ts.EndTime == nil {
				ts.EndTime = m.EndTime.DeepCopy()
			}
			if ts.Message == "" {
				ts.Message = m.Message
			}
		}
		switch {
		case wf == legacy.StateSuccess || j < cur:
			ts.State = v1alpha2.WorkflowTaskStateSucceeded
		case current:
			own := rt.Metadata.State
			use := wf
			if own == legacy.StateFailed || own == legacy.StateTimeout || own == legacy.StateRunning {
				use = own
			}
			ts.State, ts.Reason = stateOf(use, v1alpha2.ReasonTimedOut, failedReason)
		}
		ts.Actions = actions(rt, in, ts.State, current, j < cur || wf == legacy.StateSuccess)
		if n := len(ts.Actions); n > 0 {
			if ts.StartTime == nil {
				ts.StartTime = ts.Actions[0].StartTime.DeepCopy()
			}
		}
		res.Tasks = append(res.Tasks, ts)
	}

	bootStatus(in, out, &res, compat, cur, l)

	when := latestTime(st.Conditions, in.CreationTimestamp)
	if c := succeeded(in, failedReason, when); c != nil {
		res.Conditions = append(res.Conditions, *c)
	}
	if _, held := out.Annotations[annotationDisabled]; held && wf == 0 {
		res.Conditions = append(res.Conditions, metav1.Condition{
			Type: v1alpha2.WorkflowConditionDisabled, Status: metav1.ConditionTrue, Reason: v1alpha2.ReasonDisabled,
			Message: out.Annotations[annotationDisabled], LastTransitionTime: when,
		})
	}
	for _, c := range st.Conditions {
		// The other conditions describe what v1alpha2 reports in the task states and the boot status.
		if c.Type != v1alpha2.TemplateRenderedSuccess && c.Type != v1alpha2.Queued {
			continue
		}
		cond := metav1.Condition{Type: string(c.Type), Status: c.Status, Reason: c.Reason, Message: c.Message, LastTransitionTime: when}
		if cond.Reason == "" {
			cond.Reason = "Unknown"
		}
		if c.Time != nil {
			cond.LastTransitionTime = *c.Time
		}
		res.Conditions = append(res.Conditions, cond)
	}
	return res
}

// currentTask is the index of the rendered task the Workflow is at: the one its metadata names, else the first
// that has not succeeded, else len.
func currentTask(in *legacy.Workflow) int {
	st := &in.Status
	if id := st.Metadata.Task.ID; id != "" {
		for j, t := range st.RenderedTasks {
			if t.Metadata.ID == id {
				return j
			}
		}
	}
	for j, t := range st.RenderedTasks {
		if t.Metadata.State != legacy.StateSuccess {
			return j
		}
	}
	return len(st.RenderedTasks)
}

func latestTime(conds []legacy.WorkflowCondition, fallback metav1.Time) metav1.Time {
	t := fallback
	if t.IsZero() {
		t = epoch
	}
	for _, c := range conds {
		if c.Time != nil && c.Time.After(t.Time) {
			t = *c.Time
		}
	}
	return t
}

func succeeded(in *legacy.Workflow, failedReason string, when metav1.Time) *metav1.Condition {
	m := in.Status.Metadata.Workflow
	c := &metav1.Condition{Type: v1alpha2.WorkflowConditionSucceeded, Message: m.Message, LastTransitionTime: when}
	switch m.State {
	case 0:
		return nil
	case legacy.StateSuccess:
		c.Status, c.Reason = metav1.ConditionTrue, v1alpha2.ReasonSucceeded
	case legacy.StateFailed:
		c.Status, c.Reason = metav1.ConditionFalse, failedReason
	case legacy.StateTimeout:
		c.Status, c.Reason = metav1.ConditionFalse, v1alpha2.ReasonTimedOut
	case legacy.StateRunning, legacy.StatePost:
		c.Status, c.Reason = metav1.ConditionUnknown, v1alpha2.ReasonRunning
	case legacy.StatePreparing, legacy.StatePending:
		c.Status, c.Reason = metav1.ConditionUnknown, v1alpha2.ReasonPending
	default:
		c.Status, c.Reason = metav1.ConditionUnknown, v1alpha2.ReasonPending
	}
	if m.State.Terminal() && m.EndTime != nil {
		c.LastTransitionTime = *m.EndTime
	}
	return c
}

// actions converts the actions of a rendered task. Those of a finished task have succeeded. In the current
// task the one the Agent was last given, named by status.metadata.action, keeps its ID and its state (Pending
// is served and not yet reported, Running is executing): the ones before it have succeeded, the ones after
// it are pending.
func actions(rt legacy.TaskWithMetadata, in *legacy.Workflow, taskState v1alpha2.WorkflowTaskState, current, done bool) []v1alpha2.ActionStatus {
	m := in.Status.Metadata.Action
	ai := len(rt.Actions)
	if current {
		ai = -1
		for k, a := range rt.Actions {
			if m.ID != "" && a.Metadata.ID == m.ID {
				ai = k
				break
			}
		}
		if ai < 0 {
			ai = len(rt.Actions)
			for k, a := range rt.Actions {
				if a.Metadata.State != legacy.StateSuccess {
					ai = k
					break
				}
			}
		}
	}
	var out []v1alpha2.ActionStatus
	for k, a := range rt.Actions {
		as := v1alpha2.ActionStatus{
			Action: v1alpha2.Action{
				Name: a.Name, If: a.If, Image: a.Image, Command: a.Command, Args: slices.Clone(a.Args),
				Env: mergeEnv(rt.Env, a.Env), Volumes: mergeVolumes(rt.Volumes, a.Volumes),
				Namespaces: v1alpha2.Namespaces{Network: a.Namespaces.Network, PID: a.Namespaces.PID},
			},
			ID: a.Metadata.ID, Message: a.Metadata.Message,
			StartTime: a.Metadata.StartTime.DeepCopy(), EndTime: a.Metadata.EndTime.DeepCopy(),
		}
		if a.Retries > 0 {
			as.Retries = ptr(int32(a.Retries)) //nolint:gosec // retries are small
		}
		if a.TimeoutSeconds != nil && *a.TimeoutSeconds > 0 {
			as.TimeoutSeconds = ptr(*a.TimeoutSeconds)
		}
		if a.Background {
			as.Background = ptr(true)
		}
		switch {
		case done || (current && k < ai):
			as.State = v1alpha2.ActionStateSucceeded
		case current && k == ai:
			s := a.Metadata.State
			if m.ID == a.Metadata.ID && m.State != 0 {
				s = m.State
			}
			if s == 0 && (taskState == v1alpha2.WorkflowTaskStateFailed) {
				s = legacy.StateFailed
			}
			as.State, as.Reason = actionState(s)
			if as.Message == "" && m.ID == a.Metadata.ID {
				as.Message = m.Message
			}
			if as.StartTime == nil && m.ID == a.Metadata.ID {
				as.StartTime = m.StartTime.DeepCopy()
			}
		default:
			as.State = v1alpha2.ActionStatePending
		}
		out = append(out, as)
	}
	return out
}

func mergeEnv(task, action map[string]string) map[string]string {
	if len(task) == 0 && len(action) == 0 {
		return nil
	}
	out := maps.Clone(task)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, action)
	return out
}

func mergeVolumes(task, action []legacy.Volume) []v1alpha2.Volume {
	var out []v1alpha2.Volume
	for _, v := range slices.Concat(task, action) {
		out = append(out, v1alpha2.Volume(v))
	}
	return out
}

var trailingIndex = regexp.MustCompile(`^-(\d+)$`)

// jobTask is the index of the task whose boot started the Job called name. Jobs are named for the Workflow
// and, from the second task on, the task's index: netboot-<workflow>, iso-mount-<workflow>-1.
func jobTask(name, workflow string, tasks int) int {
	if i := strings.LastIndex(name, workflow); i >= 0 {
		if m := trailingIndex.FindStringSubmatch(name[i+len(workflow):]); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n < tasks {
				return n
			}
		}
	}
	return 0
}

// bootStatus puts the boot state of the Workflow, which the fork kept for the whole of it, on the tasks that
// booted: the names of their Jobs, and the times netboot was switched.
func bootStatus(in *legacy.Workflow, out *v1alpha2.Workflow, res *v1alpha2.WorkflowStatus, compat bool, cur int, l *lossy) {
	b := in.Status.BootOptions
	if !b.AllowNetboot.ToggledTrue && !b.AllowNetboot.ToggledFalse && len(b.Jobs) == 0 {
		return
	}
	if len(res.Tasks) == 0 {
		// Nothing was rendered, but the boot ran: the tasks stand in, so that its Jobs are not forgotten.
		for _, t := range out.Spec.Tasks {
			res.Tasks = append(res.Tasks, v1alpha2.WorkflowTaskStatus{Name: t.Name, State: v1alpha2.WorkflowTaskStatePending})
		}
	}
	if len(res.Tasks) == 0 {
		l.addf("status.bootOptions", "the Workflow has no task to hold the state of its boot")
		return
	}
	at := func(j int) *v1alpha2.BootStatus {
		if res.Tasks[j].Boot == nil {
			res.Tasks[j].Boot = &v1alpha2.BootStatus{}
		}
		return res.Tasks[j].Boot
	}
	for _, name := range slices.Sorted(maps.Keys(b.Jobs)) {
		j := 0
		if !compat {
			j = jobTask(name, in.Name, len(res.Tasks))
		}
		bs := at(j)
		if bs.Jobs == nil {
			bs.Jobs = map[string]v1alpha2.JobStatus{}
		}
		js := b.Jobs[name]
		bs.Jobs[name] = v1alpha2.JobStatus{UID: js.UID, Complete: js.Complete, ExistingJobDeleted: js.ExistingJobDeleted}
	}

	// Netboot is on for the task that asked for it: the last such task up to the current one.
	j := min(max(cur, 0), len(res.Tasks)-1)
	if compat {
		j = 0
	} else {
		for k := min(cur, len(out.Spec.Tasks)-1); k >= 0; k-- {
			if bt := out.Spec.Tasks[k].Boot; bt != nil && bt.NetbootPolicy == v1alpha2.NetbootPolicyEnabledDuringTask && k < len(res.Tasks) {
				j = k
				break
			}
		}
	}
	// The flags were booleans; the times come from the conditions the fork wrote when it toggled them, else
	// from when the Workflow started.
	fallback := epoch
	if res.StartTime != nil {
		fallback = *res.StartTime
	}
	if b.AllowNetboot.ToggledTrue {
		t := conditionTime(in.Status.Conditions, "AllowNetbootTrue")
		if t == nil {
			t = fallback.DeepCopy()
		}
		at(j).NetbootEnabledTime = t
	}
	if b.AllowNetboot.ToggledFalse {
		t := conditionTime(in.Status.Conditions, "AllowNetbootFalse")
		if t == nil {
			t = fallback.DeepCopy()
		}
		at(j).NetbootDisabledTime = t
	}
}
