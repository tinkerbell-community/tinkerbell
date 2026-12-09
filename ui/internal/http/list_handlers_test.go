package webhttp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	bmcv1alpha1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	tinkv1alpha1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/tinkerbell"
	"k8s.io/apimachinery/pkg/runtime"
)

// listRoute is a resource served through newListRequest.
type listRoute struct {
	name    string
	list    func(*gin.Context, logr.Logger)
	data    func(*gin.Context, logr.Logger)
	detail  func(*gin.Context, logr.Logger)
	path    string
	objects []runtime.Object
	// names are the names of objects, in list order.
	names []string
	// target is the id of the element the table is swapped into.
	target string
}

func listRoutes() []listRoute {
	tplData := "version: \"0.1\""
	return []listRoute{
		{
			name: "workflows", list: HandleWorkflowList, data: HandleWorkflowData, detail: HandleWorkflowDetail,
			path: "/workflows", target: "workflow-content", names: []string{"wf-1", "wf-2"},
			objects: []runtime.Object{
				newTestWorkflow("wf-1", "template-1", tinkv1alpha1.WorkflowStateRunning),
				newTestWorkflow("wf-2", "template-2", tinkv1alpha1.WorkflowStateSuccess),
			},
		},
		{
			name: "rulesets", list: HandleWorkflowRuleSetList, data: HandleWorkflowRuleSetData, detail: HandleWorkflowRuleSetDetail,
			path: "/workflows/rulesets", target: "workflowruleset-content", names: []string{"rs-1", "rs-2"},
			objects: []runtime.Object{
				newTestWorkflowRuleSet("rs-1", "default", "template-1", nil),
				newTestWorkflowRuleSet("rs-2", "default", "template-2", nil),
			},
		},
		{
			name: "templates", list: HandleTemplateList, data: HandleTemplateData, detail: HandleTemplateDetail,
			path: "/templates", target: "templates-content", names: []string{"tpl-1", "tpl-2"},
			objects: []runtime.Object{newTestTemplate("tpl-1", &tplData), newTestTemplate("tpl-2", &tplData)},
		},
		{
			name: "hardware", list: HandleHardwareList, data: HandleHardwareData, detail: HandleHardwareDetail,
			path: "/hardware", target: "hardware-content", names: []string{"hw-1", "hw-2"},
			objects: []runtime.Object{
				newTestHardware("hw-1", "default", "00:00:00:00:00:01", "10.0.0.1"),
				newTestHardware("hw-2", "default", "00:00:00:00:00:02", "10.0.0.2"),
			},
		},
		{
			name: "bmc machines", list: HandleBMCMachineList, data: HandleBMCMachineData, detail: HandleBMCMachineDetail,
			path: "/bmc/machines", target: "bmc-machines-content", names: []string{"bmc-a", "bmc-b"},
			objects: []runtime.Object{
				newTestBMCMachine("bmc-a", "default", "10.0.1.1", bmcv1alpha1.On),
				newTestBMCMachine("bmc-b", "default", "10.0.1.2", bmcv1alpha1.Off),
			},
		},
		{
			name: "bmc jobs", list: HandleBMCJobList, data: HandleBMCJobData, detail: HandleBMCJobDetail,
			path: "/bmc/jobs", target: "bmc-jobs-content", names: []string{"job-1", "job-2"},
			objects: []runtime.Object{
				newTestBMCJob("job-1", "default", "bmc-a", nil),
				newTestBMCJob("job-2", "default", "bmc-a", nil),
			},
		},
		{
			name: "bmc tasks", list: HandleBMCTaskList, data: HandleBMCTaskData, detail: HandleBMCTaskDetail,
			path: "/bmc/tasks", target: "bmc-tasks-content", names: []string{"task-1", "task-2"},
			objects: []runtime.Object{
				newTestBMCTask("task-1", "default", bmcv1alpha1.PowerOn),
				newTestBMCTask("task-2", "default", bmcv1alpha1.PowerHardOff),
			},
		},
	}
}

func isFullPage(body string) bool { return strings.Contains(body, "<html") }

func TestListRoutes(t *testing.T) {
	for _, rt := range listRoutes() {
		objs := append([]runtime.Object{newTestNamespace("default")}, rt.objects...)

		t.Run(rt.name+"/full page", func(t *testing.T) {
			c, w := setupTestContext(rt.path, newFakeKubeClient(objs...))
			rt.list(c, testLog)
			body := w.Body.String()
			if w.Code != http.StatusOK || !isFullPage(body) {
				t.Fatalf("status = %d, full page = %v, want 200 and a full page", w.Code, isFullPage(body))
			}
			for _, n := range rt.names {
				if !strings.Contains(body, n) {
					t.Errorf("page does not list %s", n)
				}
			}
		})

		t.Run(rt.name+"/htmx list is the partial", func(t *testing.T) {
			c, w := setupTestContext(rt.path, newFakeKubeClient(objs...))
			c.Request.Header.Set("HX-Request", "true")
			rt.list(c, testLog)
			if w.Code != http.StatusOK || isFullPage(w.Body.String()) || !strings.Contains(w.Body.String(), rt.names[0]) {
				t.Errorf("status = %d, body = %q, want the table partial listing %s", w.Code, w.Body.String(), rt.names[0])
			}
		})

		t.Run(rt.name+"/data is the partial", func(t *testing.T) {
			c, w := setupTestContext(rt.path+"-data", newFakeKubeClient(objs...))
			rt.data(c, testLog)
			body := w.Body.String()
			if w.Code != http.StatusOK || isFullPage(body) {
				t.Fatalf("status = %d, full page = %v, want 200 and a partial", w.Code, isFullPage(body))
			}
			if got := w.Header().Get("Content-Type"); got != "text/html" {
				t.Errorf("Content-Type = %q, want text/html", got)
			}
			for _, n := range rt.names {
				if !strings.Contains(body, n) {
					t.Errorf("partial does not list %s", n)
				}
			}
		})

		t.Run(rt.name+"/data paginates", func(t *testing.T) {
			c, w := setupTestContext(rt.path+"-data?per_page=1&page=2", newFakeKubeClient(objs...))
			rt.data(c, testLog)
			body := w.Body.String()
			if strings.Contains(body, rt.names[0]) || !strings.Contains(body, rt.names[1]) {
				t.Errorf("page 2 of 1 should list only %s", rt.names[1])
			}
		})

		t.Run(rt.name+"/data without a kube client", func(t *testing.T) {
			c, w := setupTestContext(rt.path+"-data", nil)
			c.Set("kubeClient", nil)
			rt.data(c, testLog)
			if w.Code == http.StatusOK {
				t.Errorf("status = %d, want an error", w.Code)
			}
		})

		t.Run(rt.name+"/detail not found", func(t *testing.T) {
			c, w := setupTestContext(rt.path+"/default/missing", newFakeKubeClient(newTestNamespace("default")))
			c.Params = gin.Params{{Key: "namespace", Value: "default"}, {Key: "name", Value: "missing"}}
			rt.detail(c, testLog)
			if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Not Found") {
				t.Errorf("status = %d, want 404 with the not found page", w.Code)
			}
		})
	}
}
