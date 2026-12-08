package migrate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

// Policy converts a Policy stored in the fork's earlier v1alpha2 shape (WF 2.4, D12). Each pattern of a
// workflow rule, which were alternatives, becomes a rule of its own named <policy>-<rule>-<pattern>.
//
// The fork chose among the rules that matched the one that matched most patterns. Upstream chooses the
// highest priority, so each rule gets its number of patterns as its priority: the same order for the
// event that matches every pattern, and the nearest the fork's counting has.
//
// A rule whose config.namespace is not the Policy's namespace is not migrated: the fork skipped it, and
// upstream cannot create a Workflow elsewhere. A rule whose Task is in another namespace is skipped too.
func Policy(in *legacy.Policy) (*v1alpha2.Policy, []Lossy, error) {
	var l lossy
	out := &v1alpha2.Policy{TypeMeta: typeMeta("Policy"), ObjectMeta: *in.DeepCopy()}

	var rules []v1alpha2.WorkflowRule
	for r, rule := range in.Spec.Rules.WorkflowAutoCreation {
		p := fmt.Sprintf("spec.rules.workflowAutoCreation[%d]", r)
		if ns := rule.Config.Namespace; ns != "" && ns != in.Namespace {
			l.addf(p+".config.namespace", "the rule creates Workflows in %q, not in the namespace of the Policy; the fork skipped it, and it is not migrated", ns)
			continue
		}
		config, ok := workflowConfig(rule.Config, in.Namespace, p+".config", &l)
		if !ok {
			continue
		}
		for i, pattern := range rule.Rules {
			raw, err := json.Marshal(pattern)
			if err != nil {
				return nil, nil, fmt.Errorf("%s.rules[%d]: %w", p, i, err)
			}
			rewritten, err := conversion.AttributesPatternToV1Alpha2(string(raw))
			if err != nil {
				l.addf(fmt.Sprintf("%s.rules[%d]", p, i), "the pattern has no equivalent over upstream's attributes and is left out: %v", err)
				continue
			}
			rules = append(rules, v1alpha2.WorkflowRule{
				Name:              fmt.Sprintf("%s-%d-%d", in.Name, r, i),
				AttributesPattern: v1alpha2.AttributesPattern{Raw: rewritten},
				Config:            *config.DeepCopy(),
				Priority:          int32(len(rule.Rules)), //nolint:gosec // a handful of patterns
			})
		}
	}
	if len(rules) > 0 {
		out.Spec.WorkflowAutoCreation = &v1alpha2.WorkflowAutoCreationRules{Rules: rules}
	}
	if ra := in.Spec.Rules.ReferenceAccess; ra != nil {
		if rules := referenceAccess(in, ra, &l); len(rules) > 0 {
			out.Spec.ReferenceAccess = &v1alpha2.ReferenceAccessRules{Rules: rules}
		}
	}
	return out, l, nil
}

func workflowConfig(c legacy.WorkflowConfig, namespace, path string, l *lossy) (*v1alpha2.WorkflowConfig, bool) {
	out := &v1alpha2.WorkflowConfig{AddAttributes: c.AddAttributes}
	if c.Disabled != nil {
		out.Disabled = ptr(*c.Disabled)
	}
	if c.TimeoutSeconds != nil && *c.TimeoutSeconds > 0 {
		out.TimeoutSeconds = ptr(*c.TimeoutSeconds)
	}
	if g := c.Globals; g != nil {
		out.Env, out.Vars = textMap(path+".globals.env", g.Env, l), textMap(path+".globals.templateMap", g.TemplateMap, l)
		out.Volumes = volumes(path+".globals.volumes", g.Volumes, l)
	}
	out.References = references(path+".references", namespace, c.References, l)

	seen := map[string]bool{}
	for i, t := range c.Tasks {
		tp := fmt.Sprintf("%s.tasks[%d]", path, i)
		if ns := t.TaskRef.Namespace; ns != "" && ns != namespace {
			l.addf(tp+".taskRef.namespace", "the Task %s/%s is in another namespace, which upstream cannot name; the rule is not migrated", ns, t.TaskRef.Name)
			return nil, false
		}
		name := slug(t.TaskRef.Name)
		if name == "" {
			name = fmt.Sprintf("task-%d", i)
		}
		task := v1alpha2.WorkflowTaskConfig{Name: uniqueName(name, seen), TaskRef: v1alpha2.SimpleReference{Name: t.TaskRef.Name}}
		if t.TimeoutSeconds != nil && *t.TimeoutSeconds > 0 {
			task.TimeoutSeconds = ptr(*t.TimeoutSeconds)
		}
		if e := t.Extra; e != nil {
			task.Env, task.Vars = textMap(tp+".extra.env", e.Env, l), textMap(tp+".extra.templateMap", e.TemplateMap, l)
			task.Volumes = volumes(tp+".extra.volumes", e.Volumes, l)
		}
		out.Tasks = append(out.Tasks, task)
	}
	return out, true
}

// literals returns the strings of a pattern that is a list of literal strings.
func literals(p legacy.FieldPattern) ([]string, bool) {
	var out []string
	for _, v := range p {
		var s string
		if err := json.Unmarshal(v.Raw, &s); err != nil {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func namePattern(p legacy.FieldPattern) v1alpha2.FieldPattern {
	var out v1alpha2.FieldPattern
	for _, v := range p {
		out = append(out, v1alpha2.PatternValue(v))
	}
	return out
}

// referenceAccess converts the reference access rules. The fork never enforced them, so a rule that
// upstream's cannot say exactly (a label or namespace pattern on the source, a pattern on the group,
// version or resource that is not a list of literals, a missing name) is left out and reported, rather
// than widened or narrowed.
func referenceAccess(in *legacy.Policy, ra *legacy.ReferenceRules, l *lossy) []v1alpha2.ReferenceAccessRule {
	var out []v1alpha2.ReferenceAccessRule
	for _, kind := range []struct {
		name  string
		kind  v1alpha2.SourceKind
		lists *legacy.RuleLists
	}{{"hardware", v1alpha2.SourceKindHardware, ra.Hardware}, {"task", v1alpha2.SourceKindTask, ra.Task}, {"workflow", v1alpha2.SourceKindWorkflow, ra.Workflow}} {
		if kind.lists == nil {
			continue
		}
		for _, eff := range []struct {
			name   string
			effect v1alpha2.Effect
			rules  []legacy.AccessRule
		}{{"allow", v1alpha2.EffectAllow, kind.lists.Allow}, {"deny", v1alpha2.EffectDeny, kind.lists.Deny}} {
			for i, r := range eff.rules {
				path := fmt.Sprintf("spec.rules.referenceAccess.%s.%s[%d]", kind.name, eff.name, i)
				converted, why := accessRule(r)
				if why != "" {
					l.addf(path, "%s; the rule is not migrated", why)
					continue
				}
				for n, c := range converted {
					c.Name = strings.ToLower(fmt.Sprintf("%s-%s-%s-%d-%d", in.Name, kind.name, eff.name, i, n))
					c.Effect = eff.effect
					c.Source.Kind = kind.kind
					out = append(out, c)
				}
			}
		}
	}
	return out
}

func accessRule(r legacy.AccessRule) ([]v1alpha2.ReferenceAccessRule, string) {
	if r.Source == nil || r.Reference == nil {
		return nil, "it has no source or no reference"
	}
	s, ref := r.Source, r.Reference
	switch {
	case len(s.Labels) > 0:
		return nil, "a label pattern on the source has no equivalent"
	case len(s.Namespace) > 0 || len(ref.Namespace) > 0:
		return nil, "a namespace pattern has no equivalent, upstream's rules are within the namespace"
	case len(s.Name) == 0 || len(ref.Name) == 0:
		return nil, "upstream's rules need a name pattern on both sides"
	}
	versions, ok1 := literals(ref.Version)
	resources, ok2 := literals(ref.Resource)
	groups, ok3 := literals(ref.Group)
	if !ok1 || !ok2 || !ok3 || len(versions) == 0 || len(resources) == 0 {
		return nil, "the group, version and resource must be lists of literal strings"
	}
	if len(groups) == 0 {
		groups = []string{""}
	}
	var out []v1alpha2.ReferenceAccessRule
	for _, g := range groups {
		for _, v := range versions {
			for _, res := range resources {
				out = append(out, v1alpha2.ReferenceAccessRule{
					Source:    v1alpha2.ReferenceSource{Match: v1alpha2.Matcher{NamePattern: namePattern(s.Name)}},
					Reference: v1alpha2.ReferenceMatcher{Group: g, Version: v, Resource: res, Match: v1alpha2.Matcher{NamePattern: namePattern(ref.Name)}},
				})
			}
		}
	}
	return out, ""
}
