package migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1alpha1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/tinkerbell"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// fixture decodes a fixture of this package, or else of the legacy package, into a legacy type.
func fixture[T any](t *testing.T, name string) *T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		b, err = os.ReadFile(filepath.Join("..", "legacy", "testdata", name))
	}
	if err != nil {
		t.Fatal(err)
	}
	out := new(T)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

// fixtureWith decodes a fixture after replacing text in its JSON.
func fixtureWith[T any](t *testing.T, name string, replace ...string) *T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		b, err = os.ReadFile(filepath.Join("..", "legacy", "testdata", name))
	}
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(replace); i += 2 {
		if !bytes.Contains(b, []byte(replace[i])) {
			t.Fatalf("%s does not contain %q", name, replace[i])
		}
		b = bytes.ReplaceAll(b, []byte(replace[i]), []byte(replace[i+1]))
	}
	out := new(T)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func lossyPaths(l []Lossy) []string {
	var out []string
	for _, x := range l {
		out = append(out, x.Path)
	}
	return out
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHardware(t *testing.T) {
	in := fixture[legacy.Hardware](t, "hardware-bmc.json")
	out, lossy, err := Hardware(in)
	if err != nil {
		t.Fatal(err)
	}
	s := out.Spec
	if out.APIVersion != "tinkerbell.org/v1alpha2" || out.Kind != "Hardware" || out.Name != "node-1" || out.UID != in.UID {
		t.Errorf("meta = %+v %+v", out.TypeMeta, out.ObjectMeta)
	}
	if s.Agent == nil || s.Agent.ID != "00:11:22:33:44:55" {
		t.Errorf("agent = %+v", s.Agent)
	}
	if s.Platform == nil || s.Platform.Arch != "amd64" || s.Platform.Firmware != v1alpha2.FirmwareInterfaceUEFI {
		t.Errorf("platform = %+v", s.Platform)
	}
	b := s.BMC
	if b == nil || b.Host != "10.0.80.1" {
		t.Fatalf("bmc = %+v", b)
	}
	if b.CredentialsSecretRef == nil || b.CredentialsSecretRef.Name != "node-1-bmc" {
		t.Errorf("credentials = %+v", b.CredentialsSecretRef)
	}
	if b.TLS == nil || b.TLS.VerificationDisabled == nil || !*b.TLS.VerificationDisabled {
		t.Errorf("insecureTLS true must be tls.verificationDisabled true: %+v", b.TLS)
	}
	if sel := b.ProviderSelection; sel == nil || sel.Policy != bmc.ProviderSelectionPolicyPrefer ||
		len(sel.Providers) != 2 || sel.Providers[0] != bmc.ProviderNameRedfish || sel.Providers[1] != bmc.ProviderNameIntelAMT {
		t.Errorf("selection = %+v", sel)
	}
	if a := b.ProviderOptions.IntelAMT; a == nil || a.Port != 16993 || a.HostScheme != "https" || a.PinnedCertSHA256 != "ab12" {
		t.Errorf("intelAMT = %+v (pinnedCertSHA256 is carried unchanged)", a)
	}
	if r := b.ProviderOptions.Redfish; r == nil || r.Port != 443 || r.UseBasicAuth == nil || !*r.UseBasicAuth {
		t.Errorf("redfish = %+v", r)
	}
	keys := []string{"ssh-ed25519 AAAA key-1", "ssh-ed25519 BBBB key-2"}
	if b.SerialConsole != nil {
		t.Errorf("serialConsole = %+v: the console falls back to instance.sshKeys, and a copy would outlive the removal of a key", b.SerialConsole)
	}
	if s.Instance == nil || !cmp.Equal(s.Instance.SSHKeys, keys) {
		t.Errorf("instance.sshKeys is a fork extension and stays: %+v", s.Instance)
	}
	if s.Instance.LookupID != "node-1" || s.Instance.UserData == nil || *s.Instance.UserData != "#cloud-config\n" {
		t.Errorf("instance = %+v", s.Instance)
	}
	if s.Vars["role"] != "worker" {
		t.Errorf("instance.vars must move to spec.vars: %+v", s.Vars)
	}
	ni := s.NetworkInterfaces["00:11:22:33:44:55"]
	if ni.IPAM == nil || ni.IPAM.IPv4 == nil || ni.IPAM.IPv4.Prefix != 24 {
		t.Fatalf("ipam = %+v", ni.IPAM)
	}
	if ni.IPAM.VLANID == nil || *ni.IPAM.VLANID != 100 {
		t.Errorf("vlanID = %v", ni.IPAM.VLANID)
	}
	if ni.IPAM.Hostname == nil || *ni.IPAM.Hostname != "node-1" {
		t.Errorf("hostname = %v", ni.IPAM.Hostname)
	}
	if ni.IPAM.IPv4.Address != "10.0.1.20" || ni.IPAM.IPv4.Gateway != "10.0.1.1" || len(ni.IPAM.IPv4.Nameservers) != 1 {
		t.Errorf("ipv4 = %+v", ni.IPAM.IPv4)
	}
	if ni.DHCP == nil || ni.DHCP.IPv4 == nil || *ni.DHCP.IPv4.LeaseTimeSeconds != 86400 {
		t.Errorf("dhcp = %+v", ni.DHCP)
	}
	if ni.Netboot == nil || ni.Netboot.IPXE == nil || ni.Netboot.IPXE.Binary != "ipxe.efi" {
		t.Errorf("netboot = %+v", ni.Netboot)
	}
	// The top-level port (8443 in the fixture) matches no provider's port, and is dropped without a report.
	if len(lossy) != 0 {
		t.Errorf("lossy = %v", lossy)
	}

	t.Run("the top-level port never becomes a provider port", func(t *testing.T) {
		in := fixture[legacy.Hardware](t, "hardware-bmc.json")
		in.Spec.BMC.Connection.Port = 623
		in.Spec.BMC.Connection.ProviderOptions = &legacy.ProviderOptions{PreferredOrder: []legacy.ProviderName{"ipmi"}}
		out, lossy, err := Hardware(in)
		if err != nil {
			t.Fatal(err)
		}
		if o := out.Spec.BMC.ProviderOptions; o != nil && (o.IPMITool != nil && o.IPMITool.Port != 0 || o.Redfish != nil && o.Redfish.Port != 0 || o.IntelAMT != nil && o.IntelAMT.Port != 0) {
			t.Errorf("providerOptions = %+v", o)
		}
		if len(lossy) != 0 {
			t.Errorf("lossy = %v", lossy)
		}
	})
	t.Run("insecureTLS false is no tls", func(t *testing.T) {
		in := fixture[legacy.Hardware](t, "hardware-bmc.json")
		in.Spec.BMC.Connection.InsecureTLS = false
		out, _, err := Hardware(in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Spec.BMC.TLS != nil {
			t.Errorf("tls = %+v", out.Spec.BMC.TLS)
		}
	})
	t.Run("credentials in another namespace are lossy and never re-pointed", func(t *testing.T) {
		in := fixture[legacy.Hardware](t, "hardware-bmc.json")
		in.Spec.BMC.Connection.Port = 0
		in.Spec.BMC.Connection.CredentialsRef.Namespace = "elsewhere"
		out, lossy, err := Hardware(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := lossyPaths(lossy); len(got) != 1 || got[0] != "spec.bmc.connection.credentialsRef" {
			t.Errorf("lossy = %v", lossy)
		}
		if out.Spec.BMC.CredentialsSecretRef != nil {
			t.Errorf("credentials = %+v", out.Spec.BMC.CredentialsSecretRef)
		}
	})
	t.Run("sshKeys without a bmc stay on the instance only", func(t *testing.T) {
		in := fixture[legacy.Hardware](t, "hardware-bmc.json")
		in.Spec.BMC = nil
		out, _, err := Hardware(in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Spec.BMC != nil || len(out.Spec.Instance.SSHKeys) != 2 {
			t.Errorf("spec = %+v", out.Spec)
		}
	})
	t.Run("string prefix and vlan that do not parse are lossy", func(t *testing.T) {
		in := fixture[legacy.Hardware](t, "hardware-bmc.json")
		ip := in.Spec.NetworkInterfaces["00:11:22:33:44:55"].IPAM.IPv4
		ip.Prefix = "255.255.255.0"
		v := "5000"
		ip.VLANID = &v
		in.Spec.BMC.Connection.Port = 0
		out, lossy, err := Hardware(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(lossy) < 2 {
			t.Errorf("lossy = %v", lossy)
		}
		if ni := out.Spec.NetworkInterfaces["00:11:22:33:44:55"]; ni.IPAM != nil && ni.IPAM.VLANID != nil {
			t.Errorf("vlan = %v", *ni.IPAM.VLANID)
		}
	})
}

func TestWorkflowRunning(t *testing.T) {
	in := fixture[legacy.Workflow](t, "workflow-running-two-tasks.json")
	out, lossy, err := Workflow(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(lossy) != 0 {
		t.Errorf("lossy = %v", lossy)
	}
	st := out.Status
	if len(st.Tasks) != 2 {
		t.Fatalf("tasks = %+v", st.Tasks)
	}
	if st.Tasks[0].State != v1alpha2.WorkflowTaskStateSucceeded || st.Tasks[1].State != v1alpha2.WorkflowTaskStateRunning {
		t.Errorf("task states = %v, %v", st.Tasks[0].State, st.Tasks[1].State)
	}
	if st.Tasks[0].ID != "01JTASKULIDPREPARE00000000" || st.Tasks[1].ID != "01JTASKULIDTASK00000000000" {
		t.Errorf("task ids = %v, %v", st.Tasks[0].ID, st.Tasks[1].ID)
	}
	if st.Tasks[1].AgentID != "00:11:22:33:44:55" {
		t.Errorf("agent id = %q", st.Tasks[1].AgentID)
	}
	for _, a := range st.Tasks[0].Actions {
		if a.State != v1alpha2.ActionStateSucceeded {
			t.Errorf("action of the finished task = %v", a.State)
		}
	}
	// The agent reports the old ULIDs: the current action keeps its ID and is still Running.
	acts := st.Tasks[1].Actions
	if len(acts) != 3 {
		t.Fatalf("actions = %+v", acts)
	}
	wantID := in.Status.RenderedTasks[1].Actions[1].Metadata.ID
	if acts[0].State != v1alpha2.ActionStateSucceeded || acts[1].State != v1alpha2.ActionStateRunning || acts[2].State != v1alpha2.ActionStatePending {
		t.Errorf("action states = %v %v %v", acts[0].State, acts[1].State, acts[2].State)
	}
	if acts[1].ID != wantID || wantID != in.Status.Metadata.Action.ID || acts[1].Message != "rebooting" {
		t.Errorf("current action = %+v", acts[1])
	}
	if a := acts[0]; a.Command != "sh" || len(a.Args) != 2 || a.Retries == nil || *a.Retries != 2 || a.TimeoutSeconds == nil || *a.TimeoutSeconds != 90 || a.Background == nil || !*a.Background {
		t.Errorf("action fields = %+v", a)
	}
	if a := st.Tasks[0].Actions[0]; a.Env["A"] != "1" || a.Env["B"] != "2" || len(a.Volumes) != 2 {
		t.Errorf("task env and volumes merge into the action: %+v", a)
	}

	// The deadline is unchanged: start = stop - timeout.
	if st.StartTime == nil || !st.StartTime.Time.Equal(in.Status.GlobalExecutionStop.Add(-3600*time.Second)) {
		t.Errorf("startTime = %v", st.StartTime)
	}
	// Job names survive, on the task that booted (numeric suffix), as does the time netboot went on.
	if _, ok := st.Tasks[0].Boot.Jobs["netboot-node-1-two"]; !ok {
		t.Errorf("task 0 boot = %+v", st.Tasks[0].Boot)
	}
	if j, ok := st.Tasks[1].Boot.Jobs["iso-mount-node-1-two-1"]; !ok || j.UID != "9d3c8a1e-0000-4000-8000-000000000002" {
		t.Errorf("task 1 boot = %+v", st.Tasks[1].Boot)
	}
	if bt := st.Tasks[0].Boot.NetbootEnabledTime; bt == nil || !bt.Time.Equal(mustTime(t, "2025-12-06T05:48:30Z")) {
		t.Errorf("netbootEnabledTime = %v", bt)
	}
	// D22: a started, unfinished Workflow holds the Hardware; it has a startTime and no Succeeded verdict yet.
	var succeeded, rendered *metav1.Condition
	for i := range st.Conditions {
		switch st.Conditions[i].Type {
		case v1alpha2.WorkflowConditionSucceeded:
			succeeded = &st.Conditions[i]
		case v1alpha2.TemplateRenderedSuccess:
			rendered = &st.Conditions[i]
		}
	}
	if succeeded == nil || succeeded.Status != metav1.ConditionUnknown || succeeded.Reason != v1alpha2.ReasonRunning {
		t.Errorf("Succeeded = %+v", succeeded)
	}
	if rendered == nil || rendered.Status != metav1.ConditionTrue {
		t.Errorf("TemplateRenderedSuccess = %+v", rendered)
	}
	for _, c := range st.Conditions {
		if c.Type == "AllowNetbootTrue" || c.Reason == "" || c.LastTransitionTime.IsZero() {
			t.Errorf("condition = %+v", c)
		}
	}

	// The spec: names match the status, targets and boot map, renderPolicy is explicit.
	sp := out.Spec
	if len(sp.Tasks) != 2 || sp.Tasks[0].Name != "prepare" || sp.Tasks[1].Name != "install" || st.Tasks[0].Name != "prepare" || st.Tasks[1].Name != "install" {
		t.Fatalf("spec tasks = %+v", sp.Tasks)
	}
	if h := sp.Tasks[0].Target.HardwareRef; h == nil || h.Name != "node-1" {
		t.Errorf("target = %+v", sp.Tasks[0].Target)
	}
	if sp.Tasks[0].RenderPolicy != v1alpha2.RenderPolicyOnCreate || sp.Tasks[0].TaskRef == nil || sp.Tasks[0].TaskRef.Name != "prepare" {
		t.Errorf("task = %+v", sp.Tasks[0])
	}
	if b := sp.Tasks[0].Boot; b == nil || b.Method != v1alpha2.BootMethodNetboot || b.NetbootPolicy != v1alpha2.NetbootPolicyEnabledDuringTask {
		t.Errorf("boot = %+v", b)
	}
	if sp.TimeoutSeconds == nil || *sp.TimeoutSeconds != 3600 || sp.Vars["x"] != "y" {
		t.Errorf("spec = %+v", sp)
	}

	t.Run("the action the Agent holds is the one status.metadata.action names", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-running-two-tasks.json")
		in.Status.Metadata.Action.ID = "01JACTIONVERIFY0000000000"
		out, _, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		acts := out.Status.Tasks[1].Actions
		if acts[0].State != v1alpha2.ActionStateSucceeded || acts[1].State != v1alpha2.ActionStateSucceeded || acts[2].State != v1alpha2.ActionStateRunning {
			t.Errorf("action states = %v %v %v", acts[0].State, acts[1].State, acts[2].State)
		}
	})
	t.Run("single task fixture, no globalExecutionStop", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-running.json")
		out, _, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Status.Tasks) != 1 {
			t.Fatalf("tasks = %+v", out.Status.Tasks)
		}
		a := out.Status.Tasks[0].Actions[0]
		if out.Status.Tasks[0].State != v1alpha2.WorkflowTaskStateRunning || a.State != v1alpha2.ActionStateRunning || a.ID != "01JTASKULIDACTION000000000" {
			t.Errorf("task = %+v", out.Status.Tasks[0])
		}
		if _, ok := out.Status.Tasks[0].Boot.Jobs["node-1-install-0"]; !ok {
			t.Errorf("boot = %+v", out.Status.Tasks[0].Boot)
		}
		// With no stop recorded, the start the status itself records is kept.
		if out.Status.StartTime == nil || !out.Status.StartTime.Time.Equal(mustTime(t, "2025-12-06T05:48:20Z")) {
			t.Errorf("startTime = %v", out.Status.StartTime)
		}
	})
	t.Run("failed and timed out", func(t *testing.T) {
		for state, reason := range map[string]string{"Failed": v1alpha2.ReasonActionFailed, "Timeout": v1alpha2.ReasonTimedOut} {
			in := fixtureWith[legacy.Workflow](t, "workflow-running-two-tasks.json", `"state": "Running"`, `"state": "`+state+`"`)
			out, _, err := Workflow(in)
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Status.Tasks[1]; got.State != v1alpha2.WorkflowTaskStateFailed || got.Reason != reason {
				t.Errorf("%s: task = %+v", state, got)
			}
			var c *metav1.Condition
			for i := range out.Status.Conditions {
				if out.Status.Conditions[i].Type == v1alpha2.WorkflowConditionSucceeded {
					c = &out.Status.Conditions[i]
				}
			}
			if c == nil || c.Status != metav1.ConditionFalse || c.Reason != reason {
				t.Errorf("%s: Succeeded = %+v", state, c)
			}
		}
	})
	t.Run("disabled before it started is the annotation", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-compat.json")
		d := true
		in.Spec.Disabled = &d
		out, _, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Annotations["tinkerbell.org/disabled"] == "" {
			t.Errorf("annotations = %v", out.Annotations)
		}
		// Once started, the fork ignored spec.disabled, so it is dropped.
		run := fixture[legacy.Workflow](t, "workflow-running.json")
		run.Spec.Disabled = &d
		out, _, err = Workflow(run)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := out.Annotations["tinkerbell.org/disabled"]; ok {
			t.Errorf("a started Workflow was held: %v", out.Annotations)
		}
	})
}

func TestWorkflowNumericState(t *testing.T) {
	named := fixture[legacy.Workflow](t, "workflow-numeric-state.json")
	if named.Status.Metadata.Workflow.State != legacy.StateSuccess {
		t.Fatalf("fixture state = %v", named.Status.Metadata.Workflow.State)
	}
	out, _, err := Workflow(named)
	if err != nil {
		t.Fatal(err)
	}
	var c *metav1.Condition
	for i := range out.Status.Conditions {
		if out.Status.Conditions[i].Type == v1alpha2.WorkflowConditionSucceeded {
			c = &out.Status.Conditions[i]
		}
	}
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != v1alpha2.ReasonSucceeded {
		t.Errorf("Succeeded = %+v", c)
	}

	// Every state, by name and by number, in a Workflow in flight, maps to the same status.
	names := map[string]string{"Preparing": "1", "Pending": "2", "Running": "3", "Post": "4", "Success": "5", "Failed": "6", "Timeout": "7"}
	for name, num := range names {
		byName := fixtureWith[legacy.Workflow](t, "workflow-running-two-tasks.json", `"state": "Running"`, `"state": "`+name+`"`)
		byNum := fixtureWith[legacy.Workflow](t, "workflow-running-two-tasks.json", `"state": "Running"`, `"state": `+num)
		a, _, err := Workflow(byName)
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := Workflow(byNum)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(a, b); d != "" {
			t.Errorf("%s vs %s: %s", name, num, d)
		}
	}
}

func TestWorkflowCompat(t *testing.T) {
	t.Run("annotation is kept", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-compat.json")
		out, _, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Annotations[conversion.AnnotationTemplate] != "tpl-1" {
			t.Errorf("annotations = %v", out.Annotations)
		}
	})
	t.Run("status tasks are the Template's tasks", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-compat-running.json")
		out, lossy, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(lossy) != 0 {
			t.Errorf("lossy = %v", lossy)
		}
		if out.Annotations[conversion.AnnotationTemplate] != "tpl-1" {
			t.Errorf("annotations = %v", out.Annotations)
		}
		if len(out.Spec.Tasks) != 1 || out.Spec.Tasks[0].Name != "template" || out.Spec.Tasks[0].TaskRef != nil || out.Spec.Tasks[0].Target.HardwareRef.Name != "node-1" {
			t.Errorf("spec tasks = %+v", out.Spec.Tasks)
		}
		if b := out.Spec.Tasks[0].Boot; b == nil || b.Method != v1alpha2.BootMethodISOBoot || b.ISOBoot == nil || b.ISOBoot.URL != "http://x/y.iso" || b.NetbootPolicy != v1alpha2.NetbootPolicyEnabledDuringTask {
			t.Errorf("boot = %+v", b)
		}
		st := out.Status.Tasks
		if len(st) != 2 || st[0].Name != "first" || st[1].Name != "second" || st[0].ID != "01JCTASK1" || st[1].ID != "01JCTASK2" {
			t.Fatalf("status tasks = %+v", st)
		}
		if st[0].State != v1alpha2.WorkflowTaskStateSucceeded || st[1].State != v1alpha2.WorkflowTaskStateRunning || st[1].Actions[0].ID != "01JCACT2" {
			t.Errorf("status tasks = %+v", st)
		}
		// Compat boot status is on the first task, whatever the Job suffix says.
		if len(st[0].Boot.Jobs) != 2 || st[1].Boot != nil {
			t.Errorf("boot = %+v / %+v", st[0].Boot, st[1].Boot)
		}
		if out.Status.StartTime == nil || !out.Status.StartTime.Time.Equal(mustTime(t, "2025-12-06T05:48:20Z")) {
			t.Errorf("startTime = %v", out.Status.StartTime)
		}
	})
	t.Run("no hardware means no task", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-compat-running.json")
		in.Spec.Tasks[0].Hardware = nil
		out, lossy, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Spec.Tasks) != 0 || len(lossy) != 0 {
			t.Errorf("spec = %+v lossy = %v", out.Spec, lossy)
		}
	})
}

func TestWorkflowAgentOverrideLossy(t *testing.T) {
	in := fixture[legacy.Workflow](t, "workflow-running-two-tasks.json")
	same := map[string]string{"node-1": "00:11:22:33:44:55"}
	if _, lossy, err := Workflow(in, WithHardwareAgents(same)); err != nil || len(lossy) != 0 {
		t.Fatalf("same agent: lossy = %v, err = %v", lossy, err)
	}
	if _, lossy, err := Workflow(in); err != nil || len(lossy) != 0 {
		t.Fatalf("no lookup: lossy = %v, err = %v", lossy, err)
	}
	out, lossy, err := Workflow(in, WithHardwareAgents(map[string]string{"node-1": "aa:bb:cc:dd:ee:ff"}))
	if err != nil {
		t.Fatal(err)
	}
	got := lossyPaths(lossy)
	if len(got) != 2 || got[0] != "spec.tasks[0].agentID" || got[1] != "spec.tasks[1].agentID" {
		t.Errorf("lossy = %v", lossy)
	}
	// D9: a Hardware target runs on the Hardware's agent; the task is never given an agentID target as well.
	if out.Spec.Tasks[0].Target.AgentID != "" || out.Spec.Tasks[0].Target.HardwareRef == nil {
		t.Errorf("target = %+v", out.Spec.Tasks[0].Target)
	}
	// The in-flight status keeps the agent the task was handed to.
	if out.Status.Tasks[1].AgentID != "00:11:22:33:44:55" {
		t.Errorf("status agent = %q", out.Status.Tasks[1].AgentID)
	}

	t.Run("a task without hardware targets its agent", func(t *testing.T) {
		in := fixture[legacy.Workflow](t, "workflow-running.json")
		in.Spec.Tasks[0].Hardware = nil
		out, lossy, err := Workflow(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(lossy) != 0 || out.Spec.Tasks[0].Target.AgentID != "00:11:22:33:44:55" {
			t.Fatalf("target = %+v lossy = %v", out.Spec.Tasks[0].Target, lossy)
		}
		if len(out.Spec.Agents) != 1 || out.Spec.Agents[0].ID != "00:11:22:33:44:55" || out.Spec.Agents[0].Authentication.Enrollment == nil {
			t.Errorf("agents = %+v", out.Spec.Agents)
		}
	})
}

func TestTask(t *testing.T) {
	in := fixture[legacy.Task](t, "task.json")
	out, lossy, err := Task(in)
	if err != nil {
		t.Fatal(err)
	}
	a := out.Spec.Actions[0]
	if !strings.Contains(a.Args[1], ".hardware.spec.platform.arch") || !strings.Contains(a.Args[1], ".hardware.spec.instance.userData") {
		t.Errorf("args = %v", a.Args)
	}
	if out.Spec.Env["IMG"] != "{{ .workflow.spec.vars.x }}" {
		t.Errorf("env = %v", out.Spec.Env)
	}
	if a.Retries == nil || *a.Retries != 3 || a.TimeoutSeconds == nil || *a.TimeoutSeconds != 600 || a.Command != "sh" {
		t.Errorf("action = %+v", a)
	}
	if out.Spec.Vars["disk"] != "/dev/sda" || out.Spec.Volumes[0] != "/dev:/dev" {
		t.Errorf("spec = %+v", out.Spec)
	}
	if r := out.Spec.References["cfg"]; r.Name != "cfg" || r.Resource != "configmaps" {
		t.Errorf("references = %+v", out.Spec.References)
	}
	if len(lossy) != 0 {
		t.Errorf("lossy = %v", lossy)
	}

	t.Run("a reference in another namespace is lossy", func(t *testing.T) {
		in := fixture[legacy.Task](t, "task.json")
		r := in.Spec.References["cfg"]
		r.Namespace = "elsewhere"
		in.Spec.References["cfg"] = r
		out, lossy, err := Task(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := lossyPaths(lossy); len(got) != 1 || got[0] != "spec.references.cfg.namespace" {
			t.Errorf("lossy = %v", lossy)
		}
		if _, ok := out.Spec.References["cfg"]; ok {
			t.Errorf("references = %v", out.Spec.References)
		}
	})
	t.Run("duplicate action names get a suffix", func(t *testing.T) {
		in := fixture[legacy.Task](t, "task.json")
		in.Spec.Actions = append(in.Spec.Actions, in.Spec.Actions[0])
		out, lossy, err := Task(in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Spec.Actions[1].Name != "stream-2" || len(lossy) != 1 {
			t.Errorf("names = %q lossy = %v", out.Spec.Actions[1].Name, lossy)
		}
	})
}

func TestPolicySplit(t *testing.T) {
	in := fixture[legacy.Policy](t, "policy.json")
	out, lossy, err := Policy(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(lossy) != 0 {
		t.Errorf("lossy = %v", lossy)
	}
	rules := out.Spec.WorkflowAutoCreation.Rules
	if len(rules) != 2 {
		t.Fatalf("rules = %+v", rules)
	}
	if rules[0].Name != "autoenroll-0-0" || rules[1].Name != "autoenroll-0-1" {
		t.Errorf("names = %q %q", rules[0].Name, rules[1].Name)
	}
	if string(rules[0].AttributesPattern.Raw) != `{"cpu":{"totalCores":["8"]}}` || string(rules[1].AttributesPattern.Raw) != `{"memory":{"totalBytes":["16"]}}` {
		t.Errorf("patterns = %s, %s", rules[0].AttributesPattern.Raw, rules[1].AttributesPattern.Raw)
	}
	c := rules[1].Config
	if !c.AddAttributes || *c.TimeoutSeconds != 900 || len(c.Tasks) != 1 || c.Tasks[0].Name != "install" || c.Tasks[0].TaskRef.Name != "install" {
		t.Errorf("config = %+v", c)
	}
	if rules[0].Priority != 2 {
		t.Errorf("priority = %d", rules[0].Priority)
	}

	t.Run("config.namespace elsewhere is lossy and the rule, which the fork skipped, is not migrated", func(t *testing.T) {
		in := fixture[legacy.Policy](t, "policy.json")
		in.Spec.Rules.WorkflowAutoCreation[0].Config.Namespace = "elsewhere"
		out, lossy, err := Policy(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := lossyPaths(lossy); len(got) != 1 || got[0] != "spec.rules.workflowAutoCreation[0].config.namespace" {
			t.Errorf("lossy = %v", lossy)
		}
		if out.Spec.WorkflowAutoCreation != nil {
			t.Errorf("rules = %+v", out.Spec.WorkflowAutoCreation)
		}
	})
	t.Run("globals and a pattern the Policy cannot match", func(t *testing.T) {
		in := fixture[legacy.Policy](t, "policy.json")
		r := &in.Spec.Rules.WorkflowAutoCreation[0]
		r.Config.Globals = &legacy.Extra{Env: map[string]string{"E": "1"}, TemplateMap: map[string]string{"k": "v"}, Volumes: []legacy.Volume{"/a:/a"}}
		r.Rules[0] = legacy.AgentAttributes{CPU: &legacy.CPU{Processors: &legacy.Processor{ID: legacy.FieldPattern{{Raw: []byte("0")}}}}}
		out, _, err := Policy(in)
		if err != nil {
			t.Fatal(err)
		}
		got := out.Spec.WorkflowAutoCreation.Rules
		if got[0].Config.Env["E"] != "1" || got[0].Config.Vars["k"] != "v" || got[0].Config.Volumes[0] != "/a:/a" {
			t.Errorf("config = %+v", got[0].Config)
		}
		if string(got[0].AttributesPattern.Raw) != `{"cpu":{"sockets":{"slot":["0"]}}}` {
			t.Errorf("pattern = %s", got[0].AttributesPattern.Raw)
		}
	})
}

func TestJobFinishedDropped(t *testing.T) {
	in := fixture[legacy.Job](t, "job-inflight.json")
	out, drop, lossy, err := Job(in)
	if err != nil || drop || len(lossy) != 0 {
		t.Fatalf("drop = %v lossy = %v err = %v", drop, lossy, err)
	}
	if out.Spec.HardwareRef == nil || out.Spec.HardwareRef.Name != "node-1" {
		t.Errorf("hardwareRef = %+v", out.Spec.HardwareRef)
	}
	if out.Spec.Connection == nil || out.Spec.Connection.Host != "10.0.80.1" || out.Spec.Connection.CredentialsSecretRef.Name != "node-1-bmc" {
		t.Errorf("connection = %+v", out.Spec.Connection)
	}
	op := out.Spec.Operations
	if len(op) != 1 || op[0].Power == nil || *op[0].Power != bmc.PowerOperationOn || op[0].TimeoutSeconds == nil || *op[0].TimeoutSeconds != 60 {
		t.Errorf("operations = %+v", op)
	}
	if out.Status.StartTime == nil || len(out.Status.Conditions) != 1 || out.Status.Conditions[0].Type != bmc.ConditionTypeRunning {
		t.Errorf("status = %+v", out.Status)
	}

	done := fixture[legacy.Job](t, "job-inflight.json")
	now := metav1.NewTime(mustTime(t, "2025-12-06T05:49:00Z"))
	done.Status.CompletionTime = &now
	if out, drop, _, err := Job(done); err != nil || !drop || out != nil {
		t.Errorf("completed: out = %v drop = %v err = %v", out, drop, err)
	}
	failed := fixtureWith[legacy.Job](t, "job-inflight.json", `"type": "Running"`, `"type": "Failed"`)
	if _, drop, _, err := Job(failed); err != nil || !drop {
		t.Errorf("failed: drop = %v err = %v", drop, err)
	}
	completed := fixtureWith[legacy.Job](t, "job-inflight.json", `"type": "Running"`, `"type": "Completed"`)
	if _, drop, _, err := Job(completed); err != nil || !drop {
		t.Errorf("completed condition: drop = %v err = %v", drop, err)
	}

	t.Run("completed operations count the migrated operations", func(t *testing.T) {
		in := fixture[legacy.Job](t, "job-inflight.json")
		off, on := legacy.PowerAction("off"), legacy.PowerAction("on")
		status := legacy.PowerAction("status")
		in.Spec.Operations = []legacy.Operations{{PowerAction: &status}, {PowerAction: &off}, {PowerAction: &on}}
		in.Status.CompletedOperations = 2
		out, drop, lossy, err := Job(in)
		if err != nil || drop {
			t.Fatal(drop, err)
		}
		if len(out.Spec.Operations) != 2 || out.Status.CompletedOperations != 1 {
			t.Errorf("operations = %d completed = %d", len(out.Spec.Operations), out.Status.CompletedOperations)
		}
		if got := lossyPaths(lossy); len(got) != 1 || got[0] != "spec.operations[0]" {
			t.Errorf("lossy = %v", lossy)
		}
	})
}

// TestHardwareInstanceTextThatIsNotAGoTemplate: cloud-init Jinja contains "{{" and is no Go template. Hardware
// rendering is opt-in, so it never rendered as one: it moves unchanged, and is not lossy.
func TestHardwareInstanceTextThatIsNotAGoTemplate(t *testing.T) {
	jinja := "## template: jinja\n#cloud-config\nhostname: {{ v1['local-hostname'] }}\n"
	in := fixture[legacy.Hardware](t, "hardware-bmc.json")
	in.Spec.Instance.Userdata = &jinja
	in.Spec.Instance.Metadata = &jinja
	in.Spec.Instance.NetworkConfig = &jinja
	in.Spec.Instance.Vendordata = &jinja
	in.Spec.Instance.OSIE = &legacy.OSIE{Files: []legacy.OSIEFile{{Path: "/a", Contents: jinja}}}
	out, lossy, err := Hardware(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lossy {
		if strings.Contains(l.Reason, "valid template") {
			t.Errorf("lossy = %v", l)
		}
	}
	i := out.Spec.Instance
	for name, got := range map[string]*string{"userData": i.UserData, "metaData": i.MetaData, "networkConfig": i.NetworkConfig, "vendorData": i.VendorData} {
		if got == nil || *got != jinja {
			t.Errorf("%s = %v, want it unchanged", name, got)
		}
	}
	if o := out.Spec.OSIE; o == nil || len(o.Files) != 1 || o.Files[0].Contents != jinja {
		t.Errorf("osie = %+v", o)
	}

	// A Go template that names an old path is still rewritten, and one that names a path with no equivalent is
	// still reported.
	rewritten, gone := "{{ .hardware.spec.arch }}", "{{ .hardware.spec.bmc.connection.insecureTLS }}"
	in.Spec.Instance.Userdata, in.Spec.Instance.Metadata = &rewritten, &gone
	out, lossy, err = Hardware(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.Spec.Instance.UserData; got == nil || *got != "{{ .hardware.spec.platform.arch }}" {
		t.Errorf("userData = %v", got)
	}
	if paths := lossyPaths(lossy); !slices.Contains(paths, "spec.instance.metadata") {
		t.Errorf("lossy = %v", paths)
	}
}

func TestRewriteTemplatePaths(t *testing.T) {
	cases := []struct {
		name, in, want string
		lossy          int
	}{
		{"template map", "{{ .workflow.spec.globals.templateMap.x }}", "{{ .workflow.spec.vars.x }}", 0},
		{"globals env and volumes", "{{ .workflow.spec.globals.env.A }} {{ .workflow.spec.globals.volumes }}", "{{ .workflow.spec.env.A }} {{ .workflow.spec.volumes }}", 0},
		{"arch", "{{ .hardware.spec.arch }}", "{{ .hardware.spec.platform.arch }}", 0},
		{"agent id", "{{ .hardware.spec.agentID }}", "{{ .hardware.spec.agent.id }}", 0},
		{"instance", "{{ .hardware.spec.instance.userdata }}|{{ .hardware.spec.instance.vendordata }}|{{ .hardware.spec.instance.metadata }}", "{{ .hardware.spec.instance.userData }}|{{ .hardware.spec.instance.vendorData }}|{{ .hardware.spec.instance.metaData }}", 0},
		{"instance vars and osie", "{{ .hardware.spec.instance.vars.k }} {{ .hardware.spec.instance.osie.kernelURL }}", "{{ .hardware.spec.vars.k }} {{ .hardware.spec.osie.kernelURL }}", 0},
		{"bmc", "{{ .hardware.spec.bmc.connection.host }} {{ .hardware.spec.bmc.bootMode }}", "{{ .hardware.spec.bmc.host }} {{ .hardware.spec.platform.firmware }}", 0},
		{"credentials", "{{ .hardware.spec.bmc.connection.credentialsRef.name }}", "{{ .hardware.spec.bmc.credentialsSecretRef.name }}", 0},
		{"per interface", "{{ .hardware.spec.networkInterfaces.m.ipam.ipv4.hostname }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv6.vlanID }} {{ .hardware.spec.networkInterfaces.m.netboot.rpi.serialNum }}", "{{ .hardware.spec.networkInterfaces.m.ipam.hostname }} {{ .hardware.spec.networkInterfaces.m.ipam.vlanID }} {{ .hardware.spec.networkInterfaces.m.netboot.rpi.serialNumber }}", 0},
		{"unmoved paths", "{{ .hardware.spec.instance.lookupID }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv4.address }}", "{{ .hardware.spec.instance.lookupID }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv4.address }}", 0},
		{"in pipelines and variables", `{{ with $x := .hardware.spec.arch }}{{ $x | printf "%s" }}{{ end }}{{- if eq .hardware.spec.arch "amd64" -}}a{{- end }}`, `{{ with $x := .hardware.spec.platform.arch }}{{ $x | printf "%s" }}{{ end }}{{- if eq .hardware.spec.platform.arch "amd64" -}}a{{- end }}`, 0},
		{"text outside actions", "echo .hardware.spec.arch {{ .hardware.spec.arch }}", "echo .hardware.spec.arch {{ .hardware.spec.platform.arch }}", 0},
		{"functions the engine adds", `{{ .hardware.spec.arch | toYaml | nindent 2 }}`, `{{ .hardware.spec.platform.arch | toYaml | nindent 2 }}`, 0},
		{"no templates", "plain text", "plain text", 0},
		{"dynamic path", `{{ index .hardware.spec.instance "userdata" }}`, `{{ index .hardware.spec.instance "userdata" }}`, 1},
		{"dynamic path in a chain", `{{ (index .hardware.spec.networkInterfaces "m").ipam.ipv4.hostname }}`, `{{ (index .hardware.spec.networkInterfaces "m").ipam.ipv4.hostname }}`, 1},
		{"range over a moved subtree", `{{ range $m, $i := .hardware.spec.networkInterfaces }}{{ $i.ipam.ipv4.hostname }}{{ end }}`, `{{ range $m, $i := .hardware.spec.networkInterfaces }}{{ $i.ipam.ipv4.hostname }}{{ end }}`, 1},
		{"index that stays valid", `{{ index .hardware.spec.vars "k" }}`, `{{ index .hardware.spec.vars "k" }}`, 0},
		{"no equivalent", `{{ .hardware.spec.bmc.connection.insecureTLS }}`, `{{ .hardware.spec.bmc.connection.insecureTLS }}`, 1},
		{"reference namespace", `{{ .hardware.spec.references.cfg.namespace }}`, `{{ .hardware.spec.references.cfg.namespace }}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, lossy, err := RewriteTemplatePaths(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if len(lossy) != tc.lossy {
				t.Errorf("lossy = %v, want %d", lossy, tc.lossy)
			}
		})
	}

	t.Run("IsTemplate", func(t *testing.T) {
		for in, want := range map[string]bool{
			"plain text":                         false,
			"{{ .hardware.spec.arch }}":          true,
			"{{ v1['local-hostname'] }}":         false,
			"{{ .hardware.spec.arch ":            false,
			"{{ .hardware.spec.arch | toYaml }}": true,
		} {
			if got := IsTemplate(in); got != want {
				t.Errorf("IsTemplate(%q) = %v", in, got)
			}
		}
	})

	t.Run("text that is not a template is left alone", func(t *testing.T) {
		in := "{{ .hardware.spec.arch "
		got, lossy, err := RewriteTemplatePaths(in)
		if err != nil || got != in || len(lossy) != 1 {
			t.Errorf("got %q lossy = %v err = %v", got, lossy, err)
		}
	})
}

// stashFixture returns the fork-shape Hardware of hardware-bmc.json carrying the stash the old conversion
// wrote on it (no schema, the hash of the old spec), and the v1alpha1 spec that stash holds.
func stashFixture(t *testing.T, hash func(any) string) (*legacy.Hardware, v1alpha1.HardwareSpec) {
	t.Helper()
	in := fixture[legacy.Hardware](t, "hardware-bmc.json")
	v1 := v1alpha1.HardwareSpec{
		Metadata: &v1alpha1.HardwareMetadata{Instance: &v1alpha1.MetadataInstance{ID: "node-1"}},
	}
	b, err := json.Marshal(map[string]any{"spec": v1, "specHash": hash(in.Spec), "status": map[string]any{"state": "provisioning"}})
	if err != nil {
		t.Fatal(err)
	}
	in.Annotations = map[string]string{conversion.AnnotationV1Alpha1: string(b)}
	return in, v1
}

func TestStashRehashed(t *testing.T) {
	hash := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return sha256Hex(b)
	}
	in, v1 := stashFixture(t, hash)
	out, _, err := Hardware(in)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Schema   string
		SpecHash string
		Spec     v1alpha1.HardwareSpec
	}
	if err := json.Unmarshal([]byte(out.Annotations[conversion.AnnotationV1Alpha1]), &s); err != nil {
		t.Fatal(err)
	}
	if s.Schema != conversion.StashSchema {
		t.Errorf("schema = %q", s.Schema)
	}
	if want := hash(out.Spec); s.SpecHash != want {
		t.Errorf("specHash = %s, want the hash of the migrated spec %s", s.SpecHash, want)
	}
	if _, ok := out.Annotations[conversion.AnnotationV1Alpha2]; ok {
		t.Errorf("the other version's stash is not kept on a stored object: %v", out.Annotations)
	}

	// The migrated object, unchanged, converts back to exactly the v1alpha1 spec it was converted from.
	var view v1alpha1.Hardware
	if err := conversion.HardwareToV1Alpha1(out, &view); err != nil {
		t.Fatal(err)
	}
	if view.Spec.Metadata == nil || view.Spec.Metadata.Instance == nil || view.Spec.Metadata.Instance.ID != v1.Metadata.Instance.ID {
		t.Errorf("v1alpha1 view = %+v", view.Spec)
	}
	if view.Spec.UserData == nil || *view.Spec.UserData != "#cloud-config\n" {
		t.Errorf("the large fields are refilled: %+v", view.Spec.UserData)
	}
	if view.Status.State != "provisioning" {
		t.Errorf("state = %q", view.Status.State)
	}
	// A stash with a stale hash (the v1alpha2 spec changed after the conversion) must not claim to match.
	stale, _ := stashFixture(t, hash)
	stale.Annotations[conversion.AnnotationV1Alpha1] = strings.Replace(stale.Annotations[conversion.AnnotationV1Alpha1], hash(stale.Spec), "stale", 1)
	out, _, err = Hardware(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out.Annotations[conversion.AnnotationV1Alpha1]), &s); err != nil || s.Schema != conversion.StashSchema || s.SpecHash != "" {
		t.Errorf("stash = %s (%v)", out.Annotations[conversion.AnnotationV1Alpha1], err)
	}

	t.Run("workflow and job stashes", func(t *testing.T) {
		wf := fixture[legacy.Workflow](t, "workflow-running.json")
		b, _ := json.Marshal(map[string]any{"spec": map[string]any{}, "specHash": hash(wf.Spec), "status": map[string]any{"status": map[string]any{}, "statusHash": hash(wf.Status)}})
		wf.Annotations = map[string]string{conversion.AnnotationV1Alpha1: string(b)}
		out, _, err := Workflow(wf)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Schema, SpecHash string
			Status           struct{ StatusHash string }
		}
		if err := json.Unmarshal([]byte(out.Annotations[conversion.AnnotationV1Alpha1]), &got); err != nil {
			t.Fatal(err)
		}
		if got.Schema != "2" || got.SpecHash != hash(out.Spec) || got.Status.StatusHash != hash(out.Status) {
			t.Errorf("stash = %+v", got)
		}

		job := fixture[legacy.Job](t, "job-inflight.json")
		b, _ = json.Marshal(map[string]any{"spec": map[string]any{}, "specHash": hash(job.Spec), "status": map[string]any{}})
		job.Annotations = map[string]string{conversion.AnnotationV1Alpha1: string(b)}
		jout, _, _, err := Job(job)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(jout.Annotations[conversion.AnnotationV1Alpha1]), &got); err != nil || got.Schema != "2" || got.SpecHash != hash(jout.Spec) {
			t.Errorf("job stash = %s (%v)", jout.Annotations[conversion.AnnotationV1Alpha1], err)
		}
	})
}
