package migrate

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
)

var invalidNameChars = regexp.MustCompile(`[^a-z0-9-]+`)

// slug returns s as a DNS label of at most 63 characters, or "" when nothing is left of it.
func slug(s string) string {
	s = strings.Trim(invalidNameChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-")
	}
	return s
}

// uniqueName returns name, or name with the first suffix -2, -3, ... that is not in seen, and records it.
func uniqueName(name string, seen map[string]bool) string {
	n, i := name, 1
	for seen[n] {
		i++
		suffix := fmt.Sprintf("-%d", i)
		base := name
		if len(base)+len(suffix) > 63 {
			base = strings.TrimRight(base[:63-len(suffix)], "-")
		}
		n = base + suffix
	}
	seen[n] = true
	return n
}

// text returns s with its template paths rewritten, reporting the ones that cannot be.
func text(path, s string, l *lossy) string {
	out, lost, _ := RewriteTemplatePaths(s)
	for _, x := range lost {
		if x.Path == "" {
			l.addf(path, "%s", x.Reason)
			continue
		}
		l.addf(path, "template path %s %s", x.Path, x.Reason)
	}
	return out
}

func textMap(path string, in map[string]string, l *lossy) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = text(path+"."+k, v, l)
	}
	return out
}

func volumes(path string, in []legacy.Volume, l *lossy) []v1alpha2.Volume {
	var out []v1alpha2.Volume
	for i, v := range in {
		out = append(out, v1alpha2.Volume(text(fmt.Sprintf("%s[%d]", path, i), string(v), l)))
	}
	return out
}

// references converts references to upstream's, which have no namespace: they are the object's own.
func references(path, namespace string, in map[string]legacy.Reference, l *lossy) map[string]v1alpha2.Reference {
	var out map[string]v1alpha2.Reference
	for _, k := range slices.Sorted(maps.Keys(in)) {
		ref := in[k]
		if ref.Namespace != "" && ref.Namespace != namespace {
			l.addf(path+"."+k+".namespace", "the reference names %s/%s in another namespace, which upstream cannot; it is left out", ref.Namespace, ref.Name)
			continue
		}
		if out == nil {
			out = map[string]v1alpha2.Reference{}
		}
		out[k] = v1alpha2.Reference{Group: ref.Group, Name: ref.Name, Resource: ref.Resource, Version: ref.Version}
	}
	return out
}

// Task converts a Task stored in the fork's earlier v1alpha2 shape (WF 2.3). The template text in its
// actions is rewritten to the new paths.
func Task(in *legacy.Task) (*v1alpha2.Task, []Lossy, error) {
	var l lossy
	out := &v1alpha2.Task{TypeMeta: typeMeta("Task"), ObjectMeta: *in.DeepCopy()}
	s := in.Spec

	seen := map[string]bool{}
	for i, a := range s.Actions {
		p := fmt.Sprintf("spec.actions[%d]", i)
		name := a.Name
		if name == "" {
			name = fmt.Sprintf("action-%d", i)
			l.addf(p+".name", "an action has to be named; it is called %q", name)
		}
		if seen[name] {
			unique := uniqueName(name, seen)
			l.addf(p+".name", "upstream needs unique action names; %q is renamed %q", name, unique)
			name = unique
		}
		seen[name] = true

		act := v1alpha2.Action{
			Name:    name,
			If:      text(p+".if", a.If, &l),
			Image:   text(p+".image", a.Image, &l),
			Command: text(p+".command", a.Command, &l),
			Env:     textMap(p+".env", a.Env, &l),
			Volumes: volumes(p+".volumes", a.Volumes, &l),
			Namespaces: v1alpha2.Namespaces{
				Network: a.Namespaces.Network,
				PID:     a.Namespaces.PID,
			},
		}
		for j, arg := range a.Args {
			act.Args = append(act.Args, text(fmt.Sprintf("%s.args[%d]", p, j), arg, &l))
		}
		if a.Retries > 0 {
			act.Retries = ptr(int32(a.Retries)) //nolint:gosec // retries are small
		}
		if a.TimeoutSeconds != nil && *a.TimeoutSeconds > 0 {
			act.TimeoutSeconds = ptr(*a.TimeoutSeconds)
		}
		if a.Background {
			act.Background = ptr(true)
		}
		out.Spec.Actions = append(out.Spec.Actions, act)
	}
	out.Spec.Env = textMap("spec.env", s.Env, &l)
	out.Spec.Vars = textMap("spec.vars", s.Vars, &l)
	out.Spec.Volumes = volumes("spec.volumes", s.Volumes, &l)
	out.Spec.References = references("spec.references", in.Namespace, s.References, &l)
	return out, l, nil
}
