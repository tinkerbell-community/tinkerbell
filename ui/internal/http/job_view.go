package webhttp

import (
	"fmt"
	"strings"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/ui/templates"
)

const (
	targetMachine  = "Machine"
	targetHardware = "Hardware"
	targetBMC      = "BMC"
)

// jobTarget returns what a Job runs against. A Job created through v1alpha1
// names its deprecated bmc Machine in an annotation; v1alpha2 Jobs name a
// Hardware or carry the BMC connection.
func jobTarget(job *bmcv1alpha2.Job) templates.JobTarget {
	if machine := job.Annotations[conversion.AnnotationMachine]; machine != "" {
		return templates.JobTarget{TargetKind: targetMachine, Target: machine, TargetPath: "/bmc/machines/" + machine}
	}
	if ref := job.Spec.HardwareRef; ref != nil && ref.Name != "" {
		hw := job.Namespace + "/" + ref.Name
		return templates.JobTarget{TargetKind: targetHardware, Target: hw, TargetPath: "/hardware/" + hw}
	}
	if c := job.Spec.Connection; c != nil {
		return templates.JobTarget{TargetKind: targetBMC, Target: c.Host}
	}
	return templates.JobTarget{}
}

// describeOperation returns the kind of a Job operation and what it does.
func describeOperation(op bmcv1alpha2.Operation) (kind, details string) {
	switch {
	case op.Power != nil:
		return "Power", string(*op.Power)
	case op.BootDevice != nil:
		b := op.BootDevice
		override := b.Override
		if override == "" {
			override = bmcv1alpha2.BootOverrideOnce
		}
		flags := []string{string(override)}
		if b.Mode != "" {
			flags = append(flags, string(b.Mode))
		}
		return "Boot Device", string(b.Name) + " (" + strings.Join(flags, ", ") + ")"
	case op.VirtualMedia != nil:
		v := op.VirtualMedia
		details = string(v.Kind) + " " + string(v.State)
		if v.URL != "" {
			details += ": " + v.URL
		}
		return "Virtual Media", details
	case op.NetworkBootConfig != nil:
		return "Network Boot", describeNetworkBoot(op.NetworkBootConfig)
	case op.SecureBoot != nil:
		return "Secure Boot", describeSecureBoot(op.SecureBoot)
	}
	return "Unknown", ""
}

// describeNetworkBoot names what a NetworkBootConfig operation changes.
func describeNetworkBoot(n *bmcv1alpha2.NetworkBootConfigOperation) string {
	var parts []string
	if n.PXE != nil && n.PXE.Enabled != nil {
		parts = append(parts, "PXE boot "+onOff(*n.PXE.Enabled))
	}
	if h := n.HTTP; h != nil {
		if h.Enabled != nil {
			parts = append(parts, "HTTP boot "+onOff(*h.Enabled))
		}
		if h.URL != nil {
			parts = append(parts, "HTTP boot URL "+*h.URL)
		}
		if h.TLSMode != nil {
			parts = append(parts, "HTTP boot TLS "+string(*h.TLSMode))
		}
	}
	return strings.Join(parts, ", ")
}

// describeSecureBoot names what a SecureBoot operation changes.
func describeSecureBoot(s *bmcv1alpha2.SecureBootOperation) string {
	var parts []string
	if s.Enabled != nil {
		parts = append(parts, onOff(*s.Enabled))
	}
	if s.Policy != "" {
		parts = append(parts, "policy "+string(s.Policy))
	}
	if r := s.ResetKeys; r != nil {
		if r.Database == "" {
			parts = append(parts, "reset keys "+r.ResetType)
		} else {
			parts = append(parts, "reset "+r.Database+" keys "+r.ResetType)
		}
	}
	if s.CertificateImport != nil {
		parts = append(parts, "import certificate into "+s.CertificateImport.Database)
	}
	return strings.Join(parts, ", ")
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// operationsSummary summarizes a Job's operations, e.g. "power off, boot device pxe".
func operationsSummary(ops []bmcv1alpha2.Operation) string {
	parts := make([]string, 0, len(ops))
	for _, op := range ops {
		kind, details := describeOperation(op)
		parts = append(parts, strings.TrimSpace(strings.ToLower(kind)+" "+details))
	}
	return strings.Join(parts, ", ")
}

func toBMCJobRow(job *bmcv1alpha2.Job) templates.BMCJob {
	return templates.BMCJob{
		Name:        job.Name,
		Namespace:   job.Namespace,
		JobTarget:   jobTarget(job),
		Operations:  operationsSummary(job.Spec.Operations),
		Status:      GetBMCJobStatus(job.Status.Conditions),
		CompletedAt: formatTime(job.Status.CompletionTime),
		CreatedAt:   job.GetCreationTimestamp().Format(timeFormat),
	}
}

// bmcJobDetail builds the Job detail page data, without the YAML views.
func bmcJobDetail(job *bmcv1alpha2.Job) templates.BMCJobDetail {
	d := templates.BMCJobDetail{
		Name:        job.Name,
		Namespace:   job.Namespace,
		JobTarget:   jobTarget(job),
		Status:      GetBMCJobStatus(job.Status.Conditions),
		StartedAt:   formatTime(job.Status.StartTime),
		CompletedAt: formatTime(job.Status.CompletionTime),
		Conditions:  bmcConditions(job.Status.Conditions),
		CreatedAt:   job.GetCreationTimestamp().Format(timeFormat),
		Labels:      job.Labels,
		Annotations: job.Annotations,
	}
	if n := len(job.Spec.Operations); n > 0 {
		d.Progress = fmt.Sprintf("%d of %d", job.Status.CompletedOperations, n)
	}
	for i, op := range job.Spec.Operations {
		kind, details := describeOperation(op)
		d.Operations = append(d.Operations, templates.BMCOperation{
			Kind:    kind,
			Details: details,
			Timeout: seconds(op.TimeoutSeconds),
			Done:    int32(i) < job.Status.CompletedOperations || d.Status == statusCompleted,
		})
	}
	return d
}
