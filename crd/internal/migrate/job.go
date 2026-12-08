package migrate

import (
	"fmt"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

// finished reports whether a Job has run to the end, completed or failed.
func finished(j *legacy.Job) bool {
	if j.Status.CompletionTime != nil {
		return true
	}
	for _, c := range j.Status.Conditions {
		if (c.Type == "Completed" || c.Type == "Failed") && c.Status == "True" {
			return true
		}
	}
	return false
}

// Job converts a bmc Job stored in the fork's earlier v1alpha2 shape (HW 3.2). A finished Job, completed or
// failed, is not migrated: drop is true and the Job is nil, since nothing reads it again and the Workflow
// that created it keeps its name. A Job that has not finished migrates, with its progress.
func Job(in *legacy.Job) (out *bmc.Job, drop bool, _ []Lossy, err error) {
	if finished(in) {
		return nil, true, nil, nil
	}
	var l lossy
	out = &bmc.Job{TypeMeta: typeMeta("Job"), ObjectMeta: *in.DeepCopy()}
	out.APIVersion = bmc.GroupVersion.String()

	if r := in.Spec.HardwareRef; r != nil {
		if r.Namespace != "" && r.Namespace != in.Namespace {
			l.addf("spec.hardwareRef.namespace", "the Hardware %s/%s is in another namespace, which upstream cannot name; the reference is left out", r.Namespace, r.Name)
		} else {
			out.Spec.HardwareRef = &bmc.SimpleReference{Name: r.Name}
		}
	}
	if c := in.Spec.Connection; c != nil {
		conn, err := connection(c, in.Namespace, "spec.connection", &l)
		if err != nil {
			return nil, false, nil, err
		}
		out.Spec.Connection = conn
	}
	ops, counts, err := operations(in.Spec.Operations, "spec.operations", &l)
	if err != nil {
		return nil, false, nil, err
	}
	out.Spec.Operations = ops
	if len(ops) > 32 {
		l.addf("spec.operations", "upstream allows 32 operations and the Job has %d", len(ops))
	}

	// The operations already run are counted in the new numbering: some became none, some several.
	done := 0
	for i := 0; i < int(in.Status.CompletedOperations) && i < len(counts); i++ {
		done += counts[i]
	}
	out.Status = bmc.JobStatus{StartTime: in.Status.StartTime, CompletionTime: in.Status.CompletionTime, CompletedOperations: int32(done)}
	for _, c := range in.Status.Conditions {
		out.Status.Conditions = append(out.Status.Conditions, bmc.Condition{
			Type: bmc.ConditionType(c.Type), Status: bmc.ConditionStatus(c.Status), Message: c.Message,
			LastUpdateTime: c.LastUpdateTime, ObservedGeneration: c.ObservedGeneration,
		})
	}

	if err := migrateStash(out, conversion.StashHashes{OldSpec: in.Spec, NewSpec: out.Spec}); err != nil {
		return nil, false, nil, fmt.Errorf("job %s/%s: %w", in.Namespace, in.Name, err)
	}
	return out, false, l, nil
}
