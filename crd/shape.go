package crd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	"github.com/tinkerbell/tinkerbell/crd/internal/migrate"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// AnnotationAPIShape marks an object that has upstream's v1alpha2 shape, whatever shape it was stored in before.
	AnnotationAPIShape = "tinkerbell.org/api-shape"
	// AnnotationStorageSchema marks a CRD whose stored objects all have upstream's v1alpha2 shape: it is strict.
	AnnotationStorageSchema = "tinkerbell.org/storage-schema"
	// AnnotationMigrationDropped lists, on an object, the paths of the stored object that the migration dropped
	// because upstream's shape has no place for them (see WithLossyMigration).
	AnnotationMigrationDropped = "tinkerbell.org/migration-dropped"

	versionV1Alpha2 = "v1alpha2"

	shapeCurrent = "2"
	// shapePending marks an object whose spec was rewritten and whose status was not yet: the migration was
	// interrupted, or is between its writes. It is finished from the backup.
	shapePending = "2-pending"

	migrationFieldManager = "tinkerbell-storage-migration"
	shapePageSize         = 250
	// bridgeWait bounds the wait for the API server to start serving a bridge CRD.
	bridgeWait = time.Minute
	probeField = "x-tinkerbell-bridge-probe"
)

// shapeKind is a kind whose stored objects change shape.
type shapeKind struct {
	crd  string
	gvr  schema.GroupVersionResource
	kind string
}

// shapeKinds lists the kinds in the order MigrateShape migrates them: what Workflows refer to before them.
var shapeKinds = []shapeKind{
	{"tasks.tinkerbell.org", schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "tasks"}, "Task"},
	{"policies.tinkerbell.org", schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "policies"}, "Policy"},
	{"hardware.tinkerbell.org", schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "hardware"}, "Hardware"},
	{"workflows.tinkerbell.org", schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "workflows"}, "Workflow"},
	{"jobs.bmc.tinkerbell.org", schema.GroupVersionResource{Group: GroupBMC, Version: versionV1Alpha2, Resource: "jobs"}, "Job"},
}

func isShapeCRD(name string) bool {
	return slices.ContainsFunc(shapeKinds, func(k shapeKind) bool { return k.crd == name })
}

// shapeOf says how far the migration of obj is: "" (not started), shapePending or shapeCurrent.
func shapeOf(obj *unstructured.Unstructured) string { return obj.GetAnnotations()[AnnotationAPIShape] }

// MigrateShape moves the stored objects of Tasks, Policies, Hardware, Workflows and bmc Jobs from the fork's
// earlier v1alpha2 shape to upstream's. It runs after MigrateStorage and before any controller or server
// starts, and skips the CRDs that carry the annotation AnnotationStorageSchema:
//
//  1. every object is backed up to a Secret in Tinkerbell's namespace, see WithBackupNamespace
//     (tinkerbell-migration-backup-<uid>);
//  2. the CRDs become bridges that accept anything in the v1alpha2 spec and status;
//  3. every object is converted. Nothing is written unless all of them can be: an object that cannot be
//     converted without losing data is listed in the error, or, with WithLossyMigration, written with the
//     annotation AnnotationMigrationDropped;
//  4. the objects are written in pages of 250, Tasks, Policies, Hardware, Workflows, then Jobs, each with
//     Update, then UpdateStatus, and marked with AnnotationAPIShape;
//  5. when every object is marked, the strict CRDs are applied, annotated with AnnotationStorageSchema.
//
// An interrupted run is resumed by running it again: see writeObject.
func (t Tinkerbell) MigrateShape(ctx context.Context) error {
	var todo []shapeKind
	for _, k := range shapeKinds {
		if _, ok := t.CRDs[k.crd]; !ok {
			continue
		}
		if ok, err := t.managed(ctx, k.crd); err != nil {
			return err
		} else if !ok {
			continue
		}
		c, err := t.Client.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, k.crd, metav1.GetOptions{})
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("failed to get CRD %s: %w", k.crd, err)
		}
		if c.Annotations[AnnotationStorageSchema] != shapeCurrent {
			todo = append(todo, k)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	if t.Dynamic == nil {
		return errors.New("migrating stored objects needs a dynamic client")
	}

	// 1. Back up.
	for _, k := range todo {
		if err := t.each(ctx, k.gvr, func(obj *unstructured.Unstructured) error {
			if shapeOf(obj) == shapeCurrent {
				return nil
			}
			if err := t.backup(ctx, k.gvr, obj, shapeOf(obj) == shapePending); err != nil {
				return fmt.Errorf("backing up %s %s/%s: %w", k.kind, obj.GetNamespace(), obj.GetName(), err)
			}
			return nil
		}); err != nil {
			return err
		}
	}

	// 2. Bridge.
	for _, k := range todo {
		if err := t.installCRD(ctx, k.crd, t.CRDs[k.crd], modeBridge); err != nil {
			return fmt.Errorf("applying the bridge CRD %s: %w", k.crd, err)
		}
	}
	for _, k := range todo {
		if err := t.waitBridge(ctx, k); err != nil {
			return err
		}
	}

	// 3. Convert everything, writing nothing.
	var blocked []string
	for _, k := range todo {
		agents, err := t.hardwareAgents(ctx, k)
		if err != nil {
			return err
		}
		if err := t.each(ctx, k.gvr, func(obj *unstructured.Unstructured) error {
			if shapeOf(obj) == shapeCurrent {
				return nil
			}
			src, err := t.source(ctx, obj)
			if err == nil && isUpstreamShaped(k.kind, src) {
				return nil
			}
			if err == nil {
				var c *converted
				if c, err = t.convert(k, src, agents[obj.GetNamespace()]); err == nil {
					blocked = append(blocked, t.lossyBlockers(k, obj, c)...)
					return nil
				}
			}
			blocked = append(blocked, fmt.Sprintf("%s %s/%s: %v", k.kind, obj.GetNamespace(), obj.GetName(), err))
			return nil
		}); err != nil {
			return err
		}
	}
	if len(blocked) > 0 {
		t.info("stored objects cannot be migrated", "count", len(blocked), "objects", blocked)
		return fmt.Errorf("%d stored objects cannot be moved to upstream's v1alpha2 shape without losing data. "+
			"Fix them, or start with --migration-allow-lossy to drop what has no place in the new shape (the dropped paths are noted in the annotation %s). "+
			"Nothing was changed, and the CRDs stay the bridge:\n%s", len(blocked), AnnotationMigrationDropped, strings.Join(blocked, "\n"))
	}

	// 4. Write.
	for _, k := range todo {
		agents, err := t.hardwareAgents(ctx, k)
		if err != nil {
			return err
		}
		n := 0
		if err := t.each(ctx, k.gvr, func(obj *unstructured.Unstructured) error {
			if shapeOf(obj) == shapeCurrent {
				return nil
			}
			n++
			return t.writeObject(ctx, k, obj.GetNamespace(), obj.GetName(), agents)
		}); err != nil {
			return err
		}
		t.info("migrated stored objects to upstream's v1alpha2 shape", "resource", k.gvr.String(), "objects", n)
	}

	// 5. Strict. Objects created meanwhile, which a client wrote in the new shape, would have no annotation:
	// the CRD must not claim more than is true.
	var left []string
	for _, k := range todo {
		if err := t.each(ctx, k.gvr, func(obj *unstructured.Unstructured) error {
			if shapeOf(obj) != shapeCurrent {
				left = append(left, fmt.Sprintf("%s %s/%s", k.kind, obj.GetNamespace(), obj.GetName()))
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("%d objects do not carry the annotation %s yet: %s", len(left), AnnotationAPIShape, strings.Join(left, ", "))
	}
	for _, k := range todo {
		if err := t.installCRD(ctx, k.crd, t.CRDs[k.crd], modeStrict); err != nil {
			return fmt.Errorf("applying the CRD %s: %w", k.crd, err)
		}
	}
	return nil
}

// each calls fn for every object of gvr, in pages.
func (t Tinkerbell) each(ctx context.Context, gvr schema.GroupVersionResource, fn func(*unstructured.Unstructured) error) error {
	opts := metav1.ListOptions{Limit: shapePageSize}
	for {
		list, err := t.Dynamic.Resource(gvr).Namespace(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return fmt.Errorf("listing %s: %w", gvr.Resource, err)
		}
		for i := range list.Items {
			if err := fn(&list.Items[i]); err != nil {
				return err
			}
		}
		if list.GetContinue() == "" {
			return nil
		}
		opts.Continue = list.GetContinue()
	}
}

// waitBridge waits until the API server serves the bridge of k: the CRD change reaches it a moment after the
// apply returns, and an object written before then would be pruned by the schema it replaces.
func (t Tinkerbell) waitBridge(ctx context.Context, k shapeKind) error {
	var probe *unstructured.Unstructured
	_ = t.each(ctx, k.gvr, func(obj *unstructured.Unstructured) error {
		if probe == nil && shapeOf(obj) != shapeCurrent {
			probe = obj
		}
		return nil
	})
	if probe == nil {
		return nil
	}
	res := t.Dynamic.Resource(k.gvr).Namespace(probe.GetNamespace())
	ctx, cancel := context.WithTimeout(ctx, bridgeWait)
	defer cancel()
	var last error
	for {
		cur, err := res.Get(ctx, probe.GetName(), metav1.GetOptions{})
		if isNotFound(err) {
			return nil
		}
		if err == nil {
			if err = unstructured.SetNestedField(cur.Object, true, "spec", probeField); err == nil {
				var got *unstructured.Unstructured
				if got, err = res.Update(ctx, cur, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}, FieldManager: migrationFieldManager}); err == nil {
					if _, found, _ := unstructured.NestedBool(got.Object, "spec", probeField); found {
						return nil
					}
					err = errors.New("the API server still prunes the v1alpha2 spec")
				}
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for the API server to serve the bridge CRD %s: %w", k.crd, last)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// hardwareAgents returns, for the Workflows of k, the agent ID of each Hardware by namespace and name.
func (t Tinkerbell) hardwareAgents(ctx context.Context, k shapeKind) (map[string]map[string]string, error) {
	if k.kind != "Workflow" {
		return nil, nil
	}
	out := map[string]map[string]string{}
	err := t.each(ctx, shapeKinds[2].gvr, func(obj *unstructured.Unstructured) error {
		path := []string{"spec", "agentID"}
		if shapeOf(obj) == shapeCurrent {
			path = []string{"spec", "agent", "id"}
		}
		id, _, _ := unstructured.NestedString(obj.Object, path...)
		if id == "" {
			return nil
		}
		if out[obj.GetNamespace()] == nil {
			out[obj.GetNamespace()] = map[string]string{}
		}
		out[obj.GetNamespace()][obj.GetName()] = id
		return nil
	})
	return out, err
}

// source returns the object as the earlier release stored it: the object itself, or, when its migration was
// interrupted and part of it is already new, its backup.
func (t Tinkerbell) source(ctx context.Context, cur *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	if shapeOf(cur) != shapePending {
		return cur, nil
	}
	return t.readBackup(ctx, cur)
}

// converted is the result of converting one object.
type converted struct {
	obj    *unstructured.Unstructured
	drop   bool
	lossy  []migrate.Lossy
	status map[string]any
}

func decodeInto[T any](src *unstructured.Unstructured, into *T) error {
	raw, err := json.Marshal(src.Object)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// convert turns an object in the earlier shape into upstream's.
func (t Tinkerbell) convert(k shapeKind, src *unstructured.Unstructured, agents map[string]string) (*converted, error) {
	var (
		out  any
		l    []migrate.Lossy
		drop bool
		err  error
	)
	switch k.kind {
	case "Task":
		var in legacy.Task
		if err = decodeInto(src, &in); err == nil {
			out, l, err = migrate.Task(&in)
		}
	case "Policy":
		var in legacy.Policy
		if err = decodeInto(src, &in); err == nil {
			out, l, err = migrate.Policy(&in)
		}
	case "Hardware":
		var in legacy.Hardware
		if err = decodeInto(src, &in); err == nil {
			out, l, err = migrate.Hardware(&in)
		}
	case "Workflow":
		var in legacy.Workflow
		if err = decodeInto(src, &in); err == nil {
			out, l, err = migrate.Workflow(&in, migrate.WithHardwareAgents(agents))
		}
	case "Job":
		var in legacy.Job
		if err = decodeInto(src, &in); err == nil {
			out, drop, l, err = migrate.Job(&in)
		}
	}
	if err != nil {
		return nil, err
	}
	c := &converted{drop: drop, lossy: l}
	if drop {
		return c, nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	c.obj = &unstructured.Unstructured{}
	if err := c.obj.UnmarshalJSON(raw); err != nil {
		return nil, err
	}
	c.obj.SetManagedFields(nil)
	if s, ok := c.obj.Object["status"].(map[string]any); ok && len(s) > 0 {
		c.status = s
	}
	return c, nil
}

// lossyBlockers returns why c cannot be written, one line per reason.
func (t Tinkerbell) lossyBlockers(k shapeKind, obj *unstructured.Unstructured, c *converted) []string {
	if t.AllowLossy {
		return nil
	}
	var out []string
	for _, l := range c.lossy {
		out = append(out, fmt.Sprintf("%s %s/%s: %s", k.kind, obj.GetNamespace(), obj.GetName(), l))
	}
	return out
}

func (t Tinkerbell) droppedPaths(c *converted) string {
	seen := map[string]bool{}
	var paths []string
	for _, l := range c.lossy {
		if !seen[l.Path] {
			seen[l.Path] = true
			paths = append(paths, l.Path)
		}
	}
	sort.Strings(paths)
	return strings.Join(paths, ",")
}

// writeObject moves one object to upstream's shape, with Update (everything but the status), then UpdateStatus,
// retrying when the object changed meanwhile.
//
// The object is marked AnnotationAPIShape only by the last write. Between the first and the last it carries
// shapePending, with the new spec and the old status, and an interrupted run finds it so and starts over
// from the backup, which holds the object as the earlier release stored it. An object that has no status
// is marked by the first write.
func (t Tinkerbell) writeObject(ctx context.Context, k shapeKind, namespace, name string, agents map[string]map[string]string) error {
	res := t.Dynamic.Resource(k.gvr).Namespace(namespace)
	return retry.Do(func() error {
		cur, err := res.Get(ctx, name, metav1.GetOptions{})
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if shapeOf(cur) == shapeCurrent {
			return nil
		}
		src, err := t.source(ctx, cur)
		if err != nil {
			return retry.Unrecoverable(fmt.Errorf("%s %s/%s: %w", k.kind, namespace, name, err))
		}
		if isUpstreamShaped(k.kind, src) {
			// A client wrote it in upstream's shape: only the mark is missing.
			t.info("object already in upstream's v1alpha2 shape, written while the migration ran", "kind", k.kind, "object", namespace+"/"+name)
			stamped := cur.DeepCopy()
			ann := stamped.GetAnnotations()
			if ann == nil {
				ann = map[string]string{}
			}
			ann[AnnotationAPIShape] = shapeCurrent
			stamped.SetAnnotations(ann)
			_, err := res.Update(ctx, stamped, metav1.UpdateOptions{FieldManager: migrationFieldManager})
			return err
		}
		c, err := t.convert(k, src, agents[namespace])
		if err != nil {
			return retry.Unrecoverable(fmt.Errorf("%s %s/%s: %w", k.kind, namespace, name, err))
		}
		if b := t.lossyBlockers(k, cur, c); len(b) > 0 {
			return retry.Unrecoverable(fmt.Errorf("the object changed and cannot be migrated any more:\n%s", strings.Join(b, "\n")))
		}
		if c.drop {
			uid := cur.GetUID()
			err := res.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
			if err == nil || isNotFound(err) {
				return nil
			}
			return err
		}

		_, oldStatus := src.Object["status"].(map[string]any)
		if s, _ := src.Object["status"].(map[string]any); len(s) == 0 {
			oldStatus = false
		}
		withStatus := oldStatus || c.status != nil
		ann := c.obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[AnnotationAPIShape] = shapeCurrent
		if withStatus {
			ann[AnnotationAPIShape] = shapePending
		}
		if len(c.lossy) > 0 {
			ann[AnnotationMigrationDropped] = t.droppedPaths(c)
		}
		c.obj.SetAnnotations(ann)
		c.obj.SetResourceVersion(cur.GetResourceVersion())

		updated, err := res.Update(ctx, c.obj, metav1.UpdateOptions{FieldManager: migrationFieldManager})
		if err != nil {
			return err
		}
		if withStatus {
			next := updated.DeepCopy()
			if c.status != nil {
				next.Object["status"] = c.status
			} else {
				delete(next.Object, "status")
			}
			if updated, err = res.UpdateStatus(ctx, next, metav1.UpdateOptions{FieldManager: migrationFieldManager}); err != nil {
				return err
			}
			final := updated.DeepCopy()
			a := final.GetAnnotations()
			a[AnnotationAPIShape] = shapeCurrent
			final.SetAnnotations(a)
			if updated, err = res.Update(ctx, final, metav1.UpdateOptions{FieldManager: migrationFieldManager}); err != nil {
				return err
			}
		}
		if len(c.lossy) > 0 {
			t.warn(ctx, updated, k, c)
		}
		return nil
	}, retry.Attempts(5), retry.Delay(200*time.Millisecond), retry.Context(ctx), retry.LastErrorOnly(true),
		retry.RetryIf(isConflict))
}

// warn records, as a Warning Event on obj, what the migration dropped. It is best effort.
func (t Tinkerbell) warn(ctx context.Context, obj *unstructured.Unstructured, k shapeKind, c *converted) {
	var lines []string
	for _, l := range c.lossy {
		lines = append(lines, l.String())
	}
	ev := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata": map[string]any{"generateName": obj.GetName() + ".", "namespace": obj.GetNamespace()},
		"involvedObject": map[string]any{
			"apiVersion": obj.GetAPIVersion(), "kind": k.kind, "name": obj.GetName(), "namespace": obj.GetNamespace(), "uid": string(obj.GetUID()),
		},
		"type": "Warning", "reason": "MigrationDroppedFields",
		"message":            "the migration to upstream's v1alpha2 shape dropped: " + strings.Join(lines, "; "),
		"reportingComponent": migrationFieldManager,
		"source":             map[string]any{"component": migrationFieldManager},
		"firstTimestamp":     metav1.Now().UTC().Format(time.RFC3339),
		"lastTimestamp":      metav1.Now().UTC().Format(time.RFC3339),
		"count":              int64(1),
	}}
	if _, err := t.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(obj.GetNamespace()).
		Create(ctx, ev, metav1.CreateOptions{FieldManager: migrationFieldManager}); err != nil {
		t.info("could not record the Event of a lossy migration", "object", obj.GetNamespace()+"/"+obj.GetName(), "error", err.Error())
	}
}

// crdMode says which schema installCRD applies to a CRD whose objects change shape.
type crdMode int

const (
	// modeStrict applies the embedded CRD, annotated as strict.
	modeStrict crdMode = iota
	// modeBridge applies its bridge.
	modeBridge
)

// crdModeOf says what Migrate installs for the CRD name: the bridge while the cluster has the CRD and its objects
// may still have the earlier shape, the strict CRD otherwise.
func (t Tinkerbell) crdModeOf(ctx context.Context, name string) (crdMode, error) {
	if !isShapeCRD(name) {
		return modeStrict, nil
	}
	c, err := t.Client.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, name, metav1.GetOptions{})
	if isNotFound(err) {
		return modeStrict, nil
	}
	if err != nil {
		return modeStrict, fmt.Errorf("failed to get CRD %s: %w", name, err)
	}
	if c.Annotations[AnnotationStorageSchema] == shapeCurrent {
		return modeStrict, nil
	}
	return modeBridge, nil
}

// setShapeSchema turns the CRD obj into its bridge, or annotates it as strict. Only a CRD that serves v1alpha2
// has the new shape.
func setShapeSchema(obj *unstructured.Unstructured, mode crdMode) error {
	versions, _, _ := unstructured.NestedSlice(obj.Object, "spec", "versions")
	has := false
	for _, v := range versions {
		if m, ok := v.(map[string]any); ok && m["name"] == versionV1Alpha2 {
			has = true
		}
	}
	if !has {
		return nil
	}
	if mode == modeBridge {
		return bridgeObject(obj)
	}
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann[AnnotationStorageSchema] = shapeCurrent
	obj.SetAnnotations(ann)
	return nil
}
