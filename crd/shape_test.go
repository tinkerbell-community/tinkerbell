package crd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/conversionwebhook"
	corev1 "k8s.io/api/core/v1"
	apiv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic" //nolint:depguard // tests the CRD storage migrations, which read no references
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	sigsyaml "sigs.k8s.io/yaml"
)

// The migration tests start from a cluster that runs the fork's earlier v1alpha2: its CRDs
// (testdata/legacy-crds) and its objects (the fixtures of internal/legacy), and check what
// MigrateAndReady leaves behind. They need a kube-apiserver and etcd: set KUBEBUILDER_ASSETS.

const shapeNS = "tinkerbell"

// backupNS is where Tinkerbell runs, and so where the migration keeps its backups: not the namespace of the objects.
const backupNS = "tinkerbell-system"

var (
	gvrHardware  = schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "hardware"}
	gvrWorkflows = schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "workflows"}
	gvrTasks     = schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "tasks"}
	gvrPolicies  = schema.GroupVersionResource{Group: GroupTinkerbell, Version: versionV1Alpha2, Resource: "policies"}
	gvrJobs      = schema.GroupVersionResource{Group: GroupBMC, Version: versionV1Alpha2, Resource: "jobs"}
)

// legacyFixtures maps each fixture of internal/legacy to the resource it is stored in.
var legacyFixtures = map[string]schema.GroupVersionResource{
	"hardware-bmc":           gvrHardware,
	"workflow-running":       gvrWorkflows,
	"workflow-compat":        gvrWorkflows,
	"workflow-numeric-state": gvrWorkflows,
	"task":                   gvrTasks,
	"policy":                 gvrPolicies,
	"job-inflight":           gvrJobs,
}

type shapeEnv struct {
	cfg  *rest.Config
	dyn  dynamic.Interface
	crds clientset.Interface
	web  ConversionWebhook
	// legacy are the CRDs of the earlier release. They are installed as bridges so that the fixtures, which
	// record what live clusters may store and not always what the schema accepts today, can be created, and
	// put back (seal) before the migration runs.
	legacy []*apiv1.CustomResourceDefinition
	sealed bool
}

// newShapeEnv starts a cluster with the earlier fork's CRDs installed and the conversion webhook running.
func newShapeEnv(t *testing.T) *shapeEnv {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	e := &shapeEnv{cfg: cfg}
	if e.dyn, err = dynamic.NewForConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if e.crds, err = clientset.NewForConfig(cfg); err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob("testdata/legacy-crds/*.yaml")
	if err != nil || len(files) != 5 {
		t.Fatalf("legacy CRDs: %v %v", files, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var c apiv1.CustomResourceDefinition
		if err := sigsyaml.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		e.legacy = append(e.legacy, c.DeepCopy())
		if _, err := e.crds.ApiextensionsV1().CustomResourceDefinitions().Create(ctx, bridgeCRD(&c), metav1.CreateOptions{}); err != nil {
			t.Fatalf("installing %s: %v", f, err)
		}
	}
	old, err := NewTinkerbell(WithRestConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	old.CRDs = map[string][]byte{}
	for _, name := range []string{"hardware.tinkerbell.org", "workflows.tinkerbell.org", "tasks.tinkerbell.org", "policies.tinkerbell.org", "jobs.bmc.tinkerbell.org"} {
		old.CRDs[name] = nil
	}
	if err := old.Ready(ctx); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{shapeNS, backupNS} {
		ns := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": name}}}
		if _, err := e.dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).Create(ctx, ns, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	certs := &conversionwebhook.Certs{Client: kc, Namespace: "default", SecretName: "tinkerbell-conversion-webhook", IPs: []net.IP{net.IPv4(127, 0, 0, 1)}}
	ca, err := certs.Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h, err := conversionwebhook.NewHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := &conversionwebhook.Server{Addr: "127.0.0.1:0", Handler: h, GetCertificate: certs.GetCertificate}
	l, err := srv.Listen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wctx, wcancel := context.WithCancel(context.Background())
	t.Cleanup(wcancel)
	go func() { _ = srv.Serve(wctx, l) }()
	e.web = ConversionWebhook{URL: fmt.Sprintf("https://%s%s", l.Addr().String(), conversionwebhook.Path), CABundle: ca}
	return e
}

// fixture reads a legacy fixture, lets mutate change it, and stores it as the earlier release did.
func (e *shapeEnv) store(t *testing.T, name string, mutate func(map[string]any)) *unstructured.Unstructured {
	t.Helper()
	gvr, ok := legacyFixtures[name]
	if !ok {
		t.Fatalf("unknown fixture %s", name)
	}
	raw, err := os.ReadFile(filepath.Join("internal", "legacy", "testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	obj := map[string]any{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(obj)
	}
	md := obj["metadata"].(map[string]any)
	for _, k := range []string{"uid", "resourceVersion", "generation", "creationTimestamp"} {
		delete(md, k)
	}
	status := obj["status"]
	delete(obj, "status")
	u := &unstructured.Unstructured{Object: obj}
	ctx := context.Background()
	res := e.dyn.Resource(gvr).Namespace(u.GetNamespace())
	created, err := res.Create(ctx, u, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("storing %s: %v", name, err)
	}
	if m, ok := status.(map[string]any); ok && len(m) > 0 {
		created.Object["status"] = status
		if created, err = res.UpdateStatus(ctx, created, metav1.UpdateOptions{}); err != nil {
			t.Fatalf("storing the status of %s: %v", name, err)
		}
	}
	return created
}

// lossless changes the fixtures that cannot be migrated without a loss so that they can: a task with no target.
var lossless = map[string]func(map[string]any){
	"workflow-compat": func(o map[string]any) {
		o["spec"].(map[string]any)["tasks"].([]any)[0].(map[string]any)["agentID"] = "00:11:22:33:44:55"
	},
}

// storeAll stores every fixture, once, and returns the stored objects by fixture name.
func (e *shapeEnv) storeAll(t *testing.T) map[string]*unstructured.Unstructured {
	t.Helper()
	out := map[string]*unstructured.Unstructured{}
	for name := range legacyFixtures {
		out[name] = e.store(t, name, lossless[name])
	}
	return out
}

// seal puts the earlier release's CRDs back, with the objects stored under the bridge in them.
func (e *shapeEnv) seal(t *testing.T) {
	t.Helper()
	if e.sealed {
		return
	}
	e.sealed = true
	ctx := context.Background()
	for _, want := range e.legacy {
		var err error
		for range 20 {
			var cur *apiv1.CustomResourceDefinition
			if cur, err = e.crds.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, want.Name, metav1.GetOptions{}); err != nil {
				break
			}
			cur.Spec = want.Spec
			if _, err = e.crds.ApiextensionsV1().CustomResourceDefinitions().Update(ctx, cur, metav1.UpdateOptions{}); err == nil || !isConflict(err) {
				break
			}
		}
		if err != nil {
			t.Fatalf("restoring %s: %v", want.Name, err)
		}
	}
}

func (e *shapeEnv) tinkerbell(t *testing.T, opts ...ConfigOption) Tinkerbell {
	t.Helper()
	e.seal(t)
	tb, err := NewTinkerbell(append([]ConfigOption{WithRestConfig(e.cfg), WithConversionWebhook(e.web), WithBackupNamespace(backupNS)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return tb
}

func (e *shapeEnv) crd(t *testing.T, name string) *apiv1.CustomResourceDefinition {
	t.Helper()
	c, err := e.crds.ApiextensionsV1().CustomResourceDefinitions().Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// isBridge reports whether the v1alpha2 version of c accepts anything in spec and status.
func isBridge(c *apiv1.CustomResourceDefinition) bool {
	for _, v := range c.Spec.Versions {
		if v.Name != "v1alpha2" || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		spec, status := v.Schema.OpenAPIV3Schema.Properties["spec"], v.Schema.OpenAPIV3Schema.Properties["status"]
		return spec.XPreserveUnknownFields != nil && *spec.XPreserveUnknownFields && len(spec.Properties) == 0 &&
			status.XPreserveUnknownFields != nil && *status.XPreserveUnknownFields && len(status.Properties) == 0
	}
	return false
}

var shapeCRDs = []string{"hardware.tinkerbell.org", "workflows.tinkerbell.org", "tasks.tinkerbell.org", "policies.tinkerbell.org", "jobs.bmc.tinkerbell.org"}

func (e *shapeEnv) backups(t *testing.T) []corev1.Secret {
	t.Helper()
	kc, err := kubernetes.NewForConfig(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	l, err := kc.CoreV1().Secrets(metav1.NamespaceAll).List(context.Background(), metav1.ListOptions{LabelSelector: labelBackup + "=2"})
	if err != nil {
		t.Fatal(err)
	}
	return l.Items
}

func fixtureOf(stored map[string]*unstructured.Unstructured, o *unstructured.Unstructured) string {
	for name, s := range stored {
		if s == o {
			return name
		}
	}
	return ""
}

// Nothing is written in the namespaces of the objects: the migration has no business there.
func (e *shapeEnv) secretsOutsideBackupNS(t *testing.T) int {
	t.Helper()
	kc, err := kubernetes.NewForConfig(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	l, err := kc.CoreV1().Secrets(shapeNS).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(l.Items)
}

func TestMigrateShapeAllKinds(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	stored := e.storeAll(t)

	tb := e.tinkerbell(t)
	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}

	// Every object that is migrated carries the annotation.
	for name, gvr := range legacyFixtures {
		want := stored[name]
		got, err := e.dyn.Resource(gvr).Namespace(want.GetNamespace()).Get(ctx, want.GetName(), metav1.GetOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.GetAnnotations()[AnnotationAPIShape] != "2" {
			t.Errorf("%s: annotations %v, want %s=2", name, got.GetAnnotations(), AnnotationAPIShape)
		}
		if got.GetUID() != want.GetUID() {
			t.Errorf("%s: uid changed", name)
		}
	}

	// They decode with the typed client.
	scheme, err := conversionwebhook.Scheme()
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(e.cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []client.ObjectList{&v1alpha2.HardwareList{}, &v1alpha2.WorkflowList{}, &v1alpha2.TaskList{}, &v1alpha2.PolicyList{}} {
		if err := c.List(ctx, l); err != nil {
			t.Errorf("typed list %T: %v", l, err)
		}
	}

	// The CRDs are annotated and strict.
	for _, name := range shapeCRDs {
		crd := e.crd(t, name)
		if crd.Annotations[AnnotationStorageSchema] != "2" {
			t.Errorf("%s: annotations %v, want %s=2", name, crd.Annotations, AnnotationStorageSchema)
		}
		if isBridge(crd) {
			t.Errorf("%s is still the bridge", name)
		}
	}
	// Strict: the fork's earlier fields are pruned.
	hw := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "tinkerbell.org/v1alpha2", "kind": "Hardware",
		"metadata": map[string]any{"name": "pruned", "namespace": shapeNS},
		"spec":     map[string]any{"instance": map[string]any{"userdata": "#cloud-config"}, "agentID": "x"},
	}}
	got, err := e.dyn.Resource(gvrHardware).Namespace(shapeNS).Create(ctx, hw, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedString(got.Object, "spec", "instance", "userdata"); found {
		t.Errorf("spec.instance.userdata was not pruned: %v", got.Object["spec"])
	}
	if _, found, _ := unstructured.NestedString(got.Object, "spec", "agentID"); found {
		t.Errorf("spec.agentID was not pruned: %v", got.Object["spec"])
	}

	// One backup Secret per object, with the stored JSON.
	backups := e.backups(t)
	if len(backups) != len(stored) {
		t.Fatalf("got %d backup Secrets, want %d", len(backups), len(stored))
	}
	if n := e.secretsOutsideBackupNS(t); n != 0 {
		t.Errorf("%d Secrets in the namespace of the objects, want none", n)
	}
	byName := map[string]corev1.Secret{}
	for _, b := range backups {
		byName[b.Name] = b
	}
	for _, s := range stored {
		b, ok := byName["tinkerbell-migration-backup-"+string(s.GetUID())]
		if !ok {
			t.Errorf("no backup for %s %s", s.GetKind(), s.GetName())
			continue
		}
		if b.Namespace != backupNS {
			t.Errorf("backup of %s is in %s, want %s", s.GetName(), b.Namespace, backupNS)
		}
		gvr := legacyFixtures[fixtureOf(stored, s)]
		wantLabels := map[string]string{
			labelBackup:         "2",
			labelBackupKind:     s.GetKind(),
			labelBackupGroup:    gvr.Group,
			labelBackupSourceNS: s.GetNamespace(),
		}
		for k, v := range wantLabels {
			if b.Labels[k] != v {
				t.Errorf("backup of %s: label %s = %q, want %q", s.GetName(), k, b.Labels[k], v)
			}
		}
		wantAnn := map[string]string{
			annotationBackupSourceNS:   s.GetNamespace(),
			annotationBackupSourceName: s.GetName(),
			annotationBackupAPIVersion: s.GetAPIVersion(),
			annotationBackupKind:       s.GetKind(),
			annotationBackupUID:        string(s.GetUID()),
		}
		for k, v := range wantAnn {
			if b.Annotations[k] != v {
				t.Errorf("backup of %s: annotation %s = %q, want %q", s.GetName(), k, b.Annotations[k], v)
			}
		}
		var orig map[string]any
		if err := json.Unmarshal(b.Data["object.json"], &orig); err != nil {
			t.Errorf("backup of %s: %v", s.GetName(), err)
			continue
		}
		if m, _ := orig["metadata"].(map[string]any); m["resourceVersion"] != s.GetResourceVersion() {
			t.Errorf("backup of %s holds resourceVersion %v, want %s", s.GetName(), m["resourceVersion"], s.GetResourceVersion())
		}
	}
}

// TestMigrateRunningWorkflowContinues: the Agent of a Workflow that runs during the upgrade reports with the
// ULIDs of its task and action. The report must find them in the migrated Workflow and advance the action.
// The handler-level assertion (tink/server's ReportActionStatus) belongs to Task 11, which ports that package.
func TestMigrateRunningWorkflowContinues(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.store(t, "workflow-running", nil)
	if err := e.tinkerbell(t).MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}

	scheme, err := conversionwebhook.Scheme()
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(e.cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	const taskID, actionID = "01JTASKULIDTASK00000000000", "01JTASKULIDACTION000000000"
	key := client.ObjectKey{Namespace: shapeNS, Name: "node-1-install"}
	wf := &v1alpha2.Workflow{}
	if err := c.Get(ctx, key, wf); err != nil {
		t.Fatal(err)
	}
	find := func(wf *v1alpha2.Workflow) (*v1alpha2.WorkflowTaskStatus, *v1alpha2.ActionStatus) {
		for i := range wf.Status.Tasks {
			if wf.Status.Tasks[i].ID != taskID {
				continue
			}
			for j := range wf.Status.Tasks[i].Actions {
				if wf.Status.Tasks[i].Actions[j].ID == actionID {
					return &wf.Status.Tasks[i], &wf.Status.Tasks[i].Actions[j]
				}
			}
		}
		return nil, nil
	}
	task, action := find(wf)
	if task == nil || action == nil {
		t.Fatalf("the task %s and action %s are not in the migrated status: %+v", taskID, actionID, wf.Status.Tasks)
	}
	if task.AgentID != "00:11:22:33:44:55" || task.State != v1alpha2.WorkflowTaskStateRunning || action.State != v1alpha2.ActionStateRunning || wf.Status.StartTime == nil {
		t.Fatalf("the migrated task and action lost what the Agent knows them by: %+v %+v", task, action)
	}

	// The report: the action succeeded.
	now := metav1.Now()
	action.State, action.Message, action.EndTime = v1alpha2.ActionStateSucceeded, "written", &now
	task.State, task.EndTime = v1alpha2.WorkflowTaskStateSucceeded, &now
	if err := c.Status().Update(ctx, wf); err != nil {
		t.Fatalf("the report is rejected: %v", err)
	}
	got := &v1alpha2.Workflow{}
	if err := c.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if _, a := find(got); a == nil || a.State != v1alpha2.ActionStateSucceeded || a.Message != "written" {
		t.Errorf("the action did not advance: %+v", a)
	}
}

func TestMigrateAndReadyBlocksOnUnmigrated(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.store(t, "hardware-bmc", func(o map[string]any) {
		o["spec"].(map[string]any)["bmc"].(map[string]any)["connection"].(map[string]any)["credentialsRef"].(map[string]any)["namespace"] = "elsewhere"
	})
	task := e.store(t, "task", nil)

	err := e.tinkerbell(t).MigrateAndReady(ctx)
	if err == nil {
		t.Fatal("MigrateAndReady succeeded with an object it cannot migrate")
	}
	for _, want := range []string{shapeNS + "/node-1", "credentialsSecretRef"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not mention %q: %v", want, err)
		}
	}
	// Nothing was written, the CRDs are the bridge, and no CRD claims the new schema.
	for _, name := range shapeCRDs {
		crd := e.crd(t, name)
		if !isBridge(crd) {
			t.Errorf("%s is not the bridge", name)
		}
		if crd.Annotations[AnnotationStorageSchema] != "" {
			t.Errorf("%s is annotated %v", name, crd.Annotations)
		}
	}
	got, err := e.dyn.Resource(gvrTasks).Namespace(shapeNS).Get(ctx, task.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetResourceVersion() != task.GetResourceVersion() {
		t.Errorf("the Task was written although another object blocks the migration")
	}

	// With the flag it goes through, and says what it dropped.
	if err := e.tinkerbell(t, WithLossyMigration()).MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	hw, err := e.dyn.Resource(gvrHardware).Namespace(shapeNS).Get(ctx, "node-1", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hw.GetAnnotations()[AnnotationAPIShape] != "2" || !strings.Contains(hw.GetAnnotations()[AnnotationMigrationDropped], "credentials") {
		t.Errorf("annotations of the lossy Hardware: %v", hw.GetAnnotations())
	}
	for _, name := range shapeCRDs {
		if crd := e.crd(t, name); isBridge(crd) || crd.Annotations[AnnotationStorageSchema] != "2" {
			t.Errorf("%s is not strict after the lossy migration", name)
		}
	}
	events, err := e.dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "events"}).Namespace(shapeNS).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	warned := false
	for _, ev := range events.Items {
		if typ, _, _ := unstructured.NestedString(ev.Object, "type"); typ == "Warning" {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no Warning Event for the lossy write")
	}
}

func TestMigrateShapeIdempotent(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.storeAll(t)
	tb := e.tinkerbell(t)
	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	versions := func() map[string]string {
		out := map[string]string{}
		for _, gvr := range []schema.GroupVersionResource{gvrHardware, gvrWorkflows, gvrTasks, gvrPolicies, gvrJobs} {
			l, err := e.dyn.Resource(gvr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range l.Items {
				out[gvr.Resource+"/"+o.GetNamespace()+"/"+o.GetName()] = o.GetResourceVersion()
			}
		}
		return out
	}
	before := versions()
	if len(before) == 0 {
		t.Fatal("nothing was migrated")
	}
	crdBefore := map[string]int64{}
	for _, name := range shapeCRDs {
		crdBefore[name] = e.crd(t, name).Generation
	}
	nBackups := len(e.backups(t))
	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	after := versions()
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s: resourceVersion %s became %s", k, v, after[k])
		}
	}
	if len(after) != len(before) {
		t.Errorf("objects: %d before, %d after", len(before), len(after))
	}
	for _, name := range shapeCRDs {
		if g := e.crd(t, name).Generation; g != crdBefore[name] {
			t.Errorf("the schema of CRD %s changed again", name)
		}
	}
	if n := len(e.backups(t)); n != nBackups {
		t.Errorf("%d backups, then %d", nBackups, n)
	}
}

func TestMigrateShapeRewritesTaskText(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.store(t, "task", func(o map[string]any) {
		a := o["spec"].(map[string]any)["actions"].([]any)[0].(map[string]any)
		a["args"] = []any{"-c", "echo {{ .workflow.spec.globals.templateMap.x }} {{ .hardware.spec.arch }}"}
	})
	if err := e.tinkerbell(t).MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	scheme, err := conversionwebhook.Scheme()
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(e.cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	task := &v1alpha2.Task{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: shapeNS, Name: "install"}, task); err != nil {
		t.Fatal(err)
	}
	if got, want := task.Spec.Actions[0].Args[1], "echo {{ .workflow.spec.vars.x }} {{ .hardware.spec.platform.arch }}"; got != want {
		t.Errorf("args[1] = %q, want %q", got, want)
	}
	if got := task.Spec.Env["IMG"]; got != "{{ .workflow.spec.vars.x }}" {
		t.Errorf("env IMG = %q", got)
	}
}

// TestMigrateShapeResumesInterrupted: a run that stopped between the Update and the UpdateStatus of an object left
// the new spec, the old status and the annotation tinkerbell.org/api-shape: 2-pending. The next run finishes it
// from the backup, and does not take the old status for a new one.
func TestMigrateShapeResumesInterrupted(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	stored := e.store(t, "workflow-running", nil)
	tb := e.tinkerbell(t)

	// The first run: backup, bridge, then the first write only.
	k := shapeKinds[3]
	if err := tb.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tb.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tb.backup(ctx, k.gvr, stored, false); err != nil {
		t.Fatal(err)
	}
	if err := tb.waitBridge(ctx, k); err != nil {
		t.Fatal(err)
	}
	c, err := tb.convert(k, stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.obj.SetAnnotations(map[string]string{AnnotationAPIShape: shapePending})
	c.obj.SetResourceVersion(stored.GetResourceVersion())
	half, err := e.dyn.Resource(k.gvr).Namespace(shapeNS).Update(ctx, c.obj, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedSlice(half.Object, "status", "renderedTasks"); !found {
		t.Fatalf("the interrupted state has no old status: %v", half.Object["status"])
	}

	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.dyn.Resource(k.gvr).Namespace(shapeNS).Get(ctx, "node-1-install", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetAnnotations()[AnnotationAPIShape] != "2" {
		t.Errorf("annotations: %v", got.GetAnnotations())
	}
	tasks, _, _ := unstructured.NestedSlice(got.Object, "status", "tasks")
	if _, old, _ := unstructured.NestedSlice(got.Object, "status", "renderedTasks"); old || len(tasks) != 1 {
		t.Errorf("the status was not migrated: %v", got.Object["status"])
	}
}

// storeUpstream stores an object in upstream's v1alpha2 shape, as a client does that writes it while the CRDs are
// the bridge (CAPT, or a v1alpha1 client through the conversion webhook).
func (e *shapeEnv) storeUpstream(t *testing.T, gvr schema.GroupVersionResource, kind, name string, spec map[string]any) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvr.GroupVersion().String(),
		"kind":       kind,
		"metadata":   map[string]any{"name": name, "namespace": shapeNS},
		"spec":       spec,
	}}
	created, err := e.dyn.Resource(gvr).Namespace(shapeNS).Create(context.Background(), u, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("storing %s %s: %v", kind, name, err)
	}
	return created
}

// checkUpstreamKept checks that the migration stamped the object that was stored in upstream's shape and left its
// spec as it was.
func (e *shapeEnv) checkUpstreamKept(t *testing.T, gvr schema.GroupVersionResource, stored *unstructured.Unstructured) {
	t.Helper()
	got, err := e.dyn.Resource(gvr).Namespace(shapeNS).Get(context.Background(), stored.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetAnnotations()[AnnotationAPIShape] != shapeCurrent {
		t.Errorf("%s: annotations %v", stored.GetName(), got.GetAnnotations())
	}
	if a := got.GetAnnotations()[AnnotationMigrationDropped]; a != "" {
		t.Errorf("%s: the migration dropped %s", stored.GetName(), a)
	}
	want, _ := json.Marshal(stored.Object["spec"])
	have, _ := json.Marshal(got.Object["spec"])
	if string(want) != string(have) {
		t.Errorf("%s: the spec changed:\nwas  %s\nis   %s", stored.GetName(), want, have)
	}
}

// checkMigrated checks the migration ended: every stored object is marked, and the CRDs are strict.
func (e *shapeEnv) checkMigrated(t *testing.T) {
	t.Helper()
	for _, gvr := range []schema.GroupVersionResource{gvrHardware, gvrWorkflows, gvrTasks, gvrPolicies, gvrJobs} {
		l, err := e.dyn.Resource(gvr).Namespace(metav1.NamespaceAll).List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range l.Items {
			if o.GetAnnotations()[AnnotationAPIShape] != shapeCurrent {
				t.Errorf("%s %s: annotations %v", gvr.Resource, o.GetName(), o.GetAnnotations())
			}
		}
	}
	for _, name := range shapeCRDs {
		if crd := e.crd(t, name); isBridge(crd) || crd.Annotations[AnnotationStorageSchema] != "2" {
			t.Errorf("%s is not strict", name)
		}
	}
}

// TestMigrateShapeKeepsUpstreamShapedHardware: a Hardware a client wrote in upstream's shape while the CRDs were the
// bridge has none of the legacy fields. It must be stamped and left alone, not decoded as a legacy object, which
// would drop spec.agent, spec.bmc, spec.platform and spec.vars without a word.
func TestMigrateShapeKeepsUpstreamShapedHardware(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.storeAll(t)
	hw := e.storeUpstream(t, gvrHardware, "Hardware", "upstream-hw", map[string]any{
		"agent": map[string]any{"id": "52:54:00:41:05:c6"},
		"bmc": map[string]any{
			"host":              "10.0.0.5",
			"providerSelection": map[string]any{"policy": "Prefer", "providers": []any{"redfish", "ipmitool"}},
			"tls":               map[string]any{"verificationDisabled": true},
		},
		"platform": map[string]any{"arch": "arm64", "firmware": "UEFI"},
		"vars":     map[string]any{"greeting": "hello"},
		"networkInterfaces": map[string]any{
			"52:54:00:41:05:c6": map[string]any{
				"ipam": map[string]any{"ipv4": map[string]any{"address": "192.168.1.10", "prefix": int64(24), "gateway": "192.168.1.1"}},
			},
		},
	})

	tb := e.tinkerbell(t)
	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	e.checkUpstreamKept(t, gvrHardware, hw)
	e.checkMigrated(t)

	// A second run changes nothing.
	before, err := e.dyn.Resource(gvrHardware).Namespace(shapeNS).Get(ctx, "upstream-hw", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := tb.MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := e.dyn.Resource(gvrHardware).Namespace(shapeNS).Get(ctx, "upstream-hw", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if before.GetResourceVersion() != after.GetResourceVersion() {
		t.Errorf("a second run wrote the object again")
	}
}

// TestMigrateShapeKeepsUpstreamShapedWorkflow is the same for a Workflow, whose tasks[].target no legacy Workflow has.
func TestMigrateShapeKeepsUpstreamShapedWorkflow(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	e.storeAll(t)
	wf := e.storeUpstream(t, gvrWorkflows, "Workflow", "upstream-wf", map[string]any{
		"timeoutSeconds": int64(600),
		"tasks": []any{map[string]any{
			"name": "install",
			// Set, so that the strict CRD's default does not show as a change.
			"renderPolicy": "OnCreate",
			"target":       map[string]any{"hardwareRef": map[string]any{"name": "upstream-hw"}},
			"taskRef":      map[string]any{"name": "talos"},
		}},
	})

	if err := e.tinkerbell(t).MigrateAndReady(ctx); err != nil {
		t.Fatal(err)
	}
	e.checkUpstreamKept(t, gvrWorkflows, wf)
	e.checkMigrated(t)
}

func TestEncodeBackup(t *testing.T) {
	obj := func(n int) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"userData": strings.Repeat("a", n)}}}
	}
	if key, _, err := encodeBackup(obj(10)); err != nil || key != backupKeyJSON {
		t.Errorf("a small object: %s, %v", key, err)
	}
	// Too large for a Secret as JSON, small compressed.
	if key, data, err := encodeBackup(obj(2 << 20)); err != nil || key != backupKeyGzip || len(data) > backupLimit {
		t.Errorf("a large, compressible object: %s, %d bytes, %v", key, len(data), err)
	}
	// Does not fit even compressed.
	r := rand.New(rand.NewPCG(1, 2))
	b := make([]byte, 2<<20)
	for i := range b {
		b[i] = byte('a' + r.IntN(26))
	}
	big := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"userData": base64.StdEncoding.EncodeToString(b)}}}
	if _, _, err := encodeBackup(big); err == nil {
		t.Error("an object that cannot be backed up was accepted")
	}
}

// TestMigrateShapeNeedsBackupNamespace: without a namespace for the backups the migration fails with a clear error
// before it writes anything, and does not fall back to the namespace of the object.
func TestMigrateShapeNeedsBackupNamespace(t *testing.T) {
	e := newShapeEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	stored := e.store(t, "workflow-running", nil)
	e.seal(t)
	tb, err := NewTinkerbell(WithRestConfig(e.cfg), WithConversionWebhook(e.web))
	if err != nil {
		t.Fatal(err)
	}
	err = tb.MigrateAndReady(ctx)
	if err == nil || !strings.Contains(err.Error(), "backup namespace") {
		t.Fatalf("got %v, want an error naming the backup namespace", err)
	}
	if n := len(e.backups(t)); n != 0 {
		t.Errorf("%d backups were written", n)
	}
	got, err := e.dyn.Resource(gvrWorkflows).Namespace(shapeNS).Get(ctx, stored.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetResourceVersion() != stored.GetResourceVersion() || got.GetAnnotations()[AnnotationAPIShape] != "" {
		t.Errorf("the object was written: %v", got.GetAnnotations())
	}
}
