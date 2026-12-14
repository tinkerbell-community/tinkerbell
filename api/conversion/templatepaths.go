package conversion

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template/parse"
)

// TemplatePathProblem is a template path RewriteTemplatePaths could not rewrite: Path is the path as the
// template writes it ("" for the whole text), Reason says why.
type TemplatePathProblem struct {
	Path   string
	Reason string
}

func (p TemplatePathProblem) String() string { return p.Path + ": " + p.Reason }

// pathRule moves the template path from (below the .hardware or .workflow root) to to. A "*" matches one
// path segment, in both. A rule without a destination marks a path that has no equivalent.
type pathRule struct {
	root     string
	from, to []string
	none     bool
}

func rule(root, from, to string) pathRule {
	r := pathRule{root: root, from: strings.Split(from, ".")}
	if to == "" {
		r.none = true
	} else {
		r.to = strings.Split(to, ".")
	}
	return r
}

// pathRules are the template paths the move to upstream's shape changed: HW 3.6 and WF 2.3. The longest
// matching rule applies, so a specific rule wins over the rule of its parent.
var pathRules = func() []pathRule {
	const h, w = "hardware", "workflow"
	rules := []pathRule{
		rule(h, "spec.agentID", "spec.agent.id"),
		rule(h, "spec.arch", "spec.platform.arch"),
		rule(h, "spec.auto.enrollmentEnabled", "spec.workflows.enrollmentEnabled"),
		rule(h, "spec.bmc.bootMode", "spec.platform.firmware"),
		rule(h, "spec.bmc.connection", "spec.bmc"),
		rule(h, "spec.bmc.connection.credentialsRef", "spec.bmc.credentialsSecretRef"),
		rule(h, "spec.bmc.connection.credentialsRef.namespace", ""),
		rule(h, "spec.bmc.connection.port", ""),
		rule(h, "spec.bmc.connection.insecureTLS", ""),
		rule(h, "spec.bmc.connection.providerOptions.preferredOrder", "spec.bmc.providerSelection.providers"),
		rule(h, "spec.bmc.connection.providerOptions.ipmi", "spec.bmc.providerOptions.ipmiTool"),
		rule(h, "spec.bmc.connection.providerOptions.homeassistant", "spec.bmc.providerOptions.homeAssistant"),
		rule(h, "spec.bmc.connection.providerOptions", "spec.bmc.providerOptions"),
		rule(h, "spec.instance.metadata", "spec.instance.metaData"),
		rule(h, "spec.instance.userdata", "spec.instance.userData"),
		rule(h, "spec.instance.vendordata", "spec.instance.vendorData"),
		rule(h, "spec.instance.vars", "spec.vars"),
		rule(h, "spec.instance.osie", "spec.osie"),
		rule(h, "spec.networkInterfaces.*.dhcp.ipv6.informationRefreshTime", "spec.networkInterfaces.*.dhcp.ipv6.informationRefreshTimeSeconds"),
		rule(h, "spec.networkInterfaces.*.dhcp.ipv6.preferredLifetime", "spec.networkInterfaces.*.dhcp.ipv6.preferredLifetimeSeconds"),
		rule(h, "spec.networkInterfaces.*.dhcp.ipv6.validLifetime", "spec.networkInterfaces.*.dhcp.ipv6.validLifetimeSeconds"),
		rule(h, "spec.networkInterfaces.*.netboot.rpi.serialNum", "spec.networkInterfaces.*.netboot.rpi.serialNumber"),
		rule(h, "spec.references.*.namespace", ""),

		rule(w, "spec.globals.templateMap", "spec.vars"),
		rule(w, "spec.globals.env", "spec.env"),
		rule(w, "spec.globals.volumes", "spec.volumes"),
		rule(w, "spec.globals", ""),
		rule(w, "spec.tasks.*.extra.templateMap", "spec.tasks.*.vars"),
		rule(w, "spec.tasks.*.extra.env", "spec.tasks.*.env"),
		rule(w, "spec.tasks.*.extra.volumes", "spec.tasks.*.volumes"),
		rule(w, "spec.tasks.*.agentID", "spec.tasks.*.target.agentID"),
		rule(w, "spec.tasks.*.hardware.hardwareRef", "spec.tasks.*.target.hardwareRef"),
	}
	for _, family := range []string{"ipv4", "ipv6"} {
		rules = append(rules,
			rule(h, "spec.networkInterfaces.*.ipam."+family+".hostname", "spec.networkInterfaces.*.ipam.hostname"),
			rule(h, "spec.networkInterfaces.*.ipam."+family+".vlanID", "spec.networkInterfaces.*.ipam.vlanID"),
		)
	}
	return rules
}()

// segmentsMatch reports whether path matches the first len(path) segments of from, a "*" of from matching
// any one segment.
func segmentsMatch(from, path []string) bool {
	for i, p := range path {
		if i >= len(from) || (from[i] != "*" && from[i] != p) {
			return false
		}
	}
	return true
}

// rewritePath returns the new segments of the path below root, whether it moved, and the reason the
// path cannot be rewritten ("" when it can).
func rewritePath(root string, path []string) (to []string, moved bool, problem string) {
	var best *pathRule
	for i := range pathRules {
		r := &pathRules[i]
		if r.root != root || len(r.from) > len(path) || !segmentsMatch(r.from, path[:len(r.from)]) {
			continue
		}
		if best == nil || len(r.from) > len(best.from) {
			best = r
		}
	}
	if best != nil {
		if best.none {
			return path, false, "has no equivalent in upstream's v1alpha2"
		}
		var out []string
		for _, s := range best.to {
			if s == "*" {
				out = append(out, path[len(out)]) // a wildcard keeps its position in rules that keep the depth
				continue
			}
			out = append(out, s)
		}
		return append(out, path[len(best.from):]...), true, ""
	}
	// A path that is the parent of paths that moved cannot be followed through index, range, with or a
	// variable.
	for i := range pathRules {
		r := &pathRules[i]
		if r.root == root && len(path) < len(r.from) && segmentsMatch(r.from, path) {
			return path, false, "is used as a whole, and fields below it moved"
		}
	}
	return path, false, ""
}

type textEdit struct {
	pos, end int
	text     string
}

type pathWalker struct {
	src      string
	edits    []textEdit
	problems []TemplatePathProblem
}

func (w *pathWalker) addf(path, format string, args ...any) {
	w.problems = append(w.problems, TemplatePathProblem{Path: path, Reason: fmt.Sprintf(format, args...)})
}

// parseTemplate reads text as a Go template, without checking the functions the engine adds.
func parseTemplate(text string) (map[string]*parse.Tree, error) {
	t := parse.New("text")
	t.Mode = parse.SkipFuncCheck
	trees := map[string]*parse.Tree{}
	if _, err := t.Parse(text, "{{", "}}", trees); err != nil {
		return nil, err
	}
	return trees, nil
}

// IsTemplate reports whether text has actions and reads as a Go template. Text with no "{{" is plain text, and
// text with one that does not parse (cloud-init Jinja, for one) is not a Go template either: it cannot have
// rendered as one.
func IsTemplate(text string) bool {
	if !strings.Contains(text, "{{") {
		return false
	}
	_, err := parseTemplate(text)
	return err == nil
}

// RewriteTemplatePaths rewrites the template paths in text that name fields the move to upstream's shape
// renamed, as listed in HW 3.6 and WF 2.3: .workflow.spec.globals.templateMap.x is .workflow.spec.vars.x,
// .hardware.spec.arch is .hardware.spec.platform.arch, and so on. It reads text as a Go template and
// rewrites the field chains it finds in actions, and the literal keys of sprig's dig on template data
// (dig "spec" "instance" "userdata" "" .hardware), so text outside actions is never touched. A path it
// cannot follow (used whole, with index, range, with or a variable, whose fields moved) or that has no
// equivalent is left as it is and reported. Text that is not a valid template is returned as it was,
// reported once.
//
// The storage migration rewrites stored Task, Workflow, Policy and Hardware text with it; clients that keep
// template text of their own (Cluster API Provider Tinkerbell's inline Tasks) rewrite it before they create
// objects from it.
func RewriteTemplatePaths(text string) (string, []TemplatePathProblem, error) {
	if !strings.Contains(text, "{{") {
		return text, nil, nil
	}
	trees, err := parseTemplate(text)
	if err != nil {
		return text, []TemplatePathProblem{{Path: "", Reason: fmt.Sprintf("is not a valid template, so its paths are not rewritten: %v", err)}}, nil
	}
	w := &pathWalker{src: text}
	names := make([]string, 0, len(trees))
	for n := range trees {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if trees[n].Root != nil {
			w.walk(trees[n].Root)
		}
	}
	if len(w.edits) == 0 {
		return text, w.problems, nil
	}
	sort.Slice(w.edits, func(i, j int) bool { return w.edits[i].pos > w.edits[j].pos })
	out := text
	for _, e := range w.edits {
		out = out[:e.pos] + e.text + out[e.end:]
	}
	return out, w.problems, nil
}

func (w *pathWalker) walk(n parse.Node) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			w.walk(c)
		}
	case *parse.ActionNode:
		w.walk(n.Pipe)
	case *parse.IfNode:
		w.branch(&n.BranchNode)
	case *parse.RangeNode:
		w.branch(&n.BranchNode)
	case *parse.WithNode:
		w.branch(&n.BranchNode)
	case *parse.TemplateNode:
		if n.Pipe != nil {
			w.walk(n.Pipe)
		}
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, c := range n.Cmds {
			w.walk(c)
		}
	case *parse.CommandNode:
		if w.dig(n) {
			return
		}
		for _, a := range n.Args {
			w.walk(a)
		}
	case *parse.ChainNode:
		w.walk(n.Node)
	case *parse.FieldNode:
		w.chain(int(n.Pos), n.Ident, "")
	case *parse.VariableNode:
		// Only $.hardware... and $.workflow... name the template data; other variables hold values this
		// walk does not follow.
		if len(n.Ident) > 1 && n.Ident[0] == "$" {
			w.chain(int(n.Pos), n.Ident[1:], "$")
		}
	}
}

func (w *pathWalker) branch(b *parse.BranchNode) {
	w.walk(b.Pipe)
	if b.List != nil {
		w.walk(b.List)
	}
	if b.ElseList != nil {
		w.walk(b.ElseList)
	}
}

// chain handles one field chain: ident is the chain's segments, and prefix what precedes its first dot in
// the source.
func (w *pathWalker) chain(pos int, ident []string, prefix string) {
	if len(ident) == 0 || (ident[0] != "hardware" && ident[0] != "workflow") {
		return
	}
	shown := prefix + "." + strings.Join(ident, ".")
	// The parser records the position of a chain at one of its later elements, so look back for its start.
	start := -1
	for back := 0; back <= len(shown) && pos-back >= 0; back++ {
		if s := pos - back; s+len(shown) <= len(w.src) && w.src[s:s+len(shown)] == shown {
			start = s
			break
		}
	}
	if start < 0 {
		w.addf(shown, "could not be located in the template")
		return
	}
	pos = start
	to, moved, problem := rewritePath(ident[0], ident[1:])
	switch {
	case problem != "":
		w.addf(shown, "%s", problem)
	case moved:
		w.edits = append(w.edits, textEdit{pos: pos, end: pos + len(shown), text: prefix + "." + ident[0] + "." + strings.Join(to, ".")})
	}
}

// dig handles a call of sprig's dig on template data: dig "spec" "instance" "userdata" "" .hardware reads
// the path .hardware.spec.instance.userdata, so its literal keys are rewritten as that path's segments are,
// and the data argument's own chain as any other chain. It reports whether cmd is such a call; any other
// command is walked as usual.
func (w *pathWalker) dig(cmd *parse.CommandNode) bool {
	// dig, at least one key, the default, and the data.
	if len(cmd.Args) < 4 {
		return false
	}
	if id, ok := cmd.Args[0].(*parse.IdentifierNode); !ok || id.Ident != "dig" {
		return false
	}
	var (
		ident  []string
		prefix string
		pos    int
	)
	switch d := cmd.Args[len(cmd.Args)-1].(type) {
	case *parse.FieldNode:
		ident, pos = d.Ident, int(d.Pos)
	case *parse.VariableNode:
		if len(d.Ident) < 2 || d.Ident[0] != "$" {
			return false
		}
		ident, prefix, pos = d.Ident[1:], "$", int(d.Pos)
	default:
		return false
	}
	if ident[0] != "hardware" && ident[0] != "workflow" {
		return false
	}
	keys := cmd.Args[1 : len(cmd.Args)-2]
	w.walk(cmd.Args[len(cmd.Args)-2])

	var (
		lits []string
		strs []*parse.StringNode
	)
	for _, k := range keys {
		s, ok := k.(*parse.StringNode)
		if !ok {
			// The path depends on data, so it is only known as far as the chain.
			for _, k := range keys {
				w.walk(k)
			}
			w.chain(pos, ident, prefix)
			return true
		}
		lits = append(lits, s.Text)
		strs = append(strs, s)
	}

	full := append(slices.Clone(ident[1:]), lits...)
	shown := prefix + "." + ident[0] + "." + strings.Join(full, ".")
	to, moved, problem := rewritePath(ident[0], full)
	switch {
	case problem != "":
		w.addf(shown, "%s", problem)
		return true
	case !moved:
		return true
	}

	chainTo, chainMoved, _ := rewritePath(ident[0], ident[1:])
	if !chainMoved {
		chainTo = ident[1:]
	}
	if len(to) <= len(chainTo) || !slices.Equal(to[:len(chainTo)], chainTo) {
		w.addf(shown, "is read with dig, whose keys cannot name its new path %s.%s.%s", prefix, ident[0], strings.Join(to, "."))
		return true
	}
	newKeys := to[len(chainTo):]
	if !slices.Equal(newKeys, lits) {
		first, last := strs[0], strs[len(strs)-1]
		start, end := int(first.Pos), int(last.Pos)+len(last.Quoted)
		if end > len(w.src) || w.src[start:start+len(first.Quoted)] != first.Quoted || w.src[int(last.Pos):end] != last.Quoted {
			w.addf(shown, "could not be located in the template")
			return true
		}
		quoted := make([]string, len(newKeys))
		for i, k := range newKeys {
			quoted[i] = strconv.Quote(k)
		}
		w.edits = append(w.edits, textEdit{pos: start, end: end, text: strings.Join(quoted, " ")})
	}
	if chainMoved {
		w.chain(pos, ident, prefix)
	}
	return true
}
