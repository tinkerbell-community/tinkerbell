package webhttp

import (
	"path"
	"strings"

	"github.com/go-logr/logr"

	"github.com/gin-gonic/gin"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	"github.com/tinkerbell/tinkerbell/ui/templates"
	"sigs.k8s.io/yaml"
)

const (
	nameSingularTask    = "Task"
	namePluralTask      = "Tasks"
	nameSingularJob     = "Job"
	namePluralJob       = "Jobs"
	nameSingularMachine = "Machine"
	namePluralMachine   = "Machines"

	// taskTypeBootDevice is the BMC task type for boot device actions.
	taskTypeBootDevice = "BootDevice"
)

// HandleBMCMachineList handles the Machine list page route.
func HandleBMCMachineList(c *gin.Context, log logr.Logger) { serveBMCMachines(c, log, true) }

// HandleBMCMachineData handles the Machine data endpoint (HTMX partial).
func HandleBMCMachineData(c *gin.Context, log logr.Logger) { serveBMCMachines(c, log, false) }

func serveBMCMachines(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []templates.BMCMachine
	list, err := req.client.ListBMCMachines(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralMachine, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for _, machine := range list.Items {
			rows = append(rows, templates.BMCMachine{
				Name:        machine.Name,
				Namespace:   machine.Namespace,
				PowerState:  string(machine.Status.Power),
				Contactable: machineContactable(machine.Status.Conditions),
				Endpoint:    machine.Spec.Connection.Host,
				CreatedAt:   machine.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
			})
		}
	}
	var data templates.BMCMachinePageData
	data.Machines, data.Pagination = paginate(rows, req.page, req.perPage, "/bmc/machines", "#bmc-machines-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, templates.BMCMachineTableContent(data), log)
		return
	}
	renderHTML(c, templates.BMCMachinePage(pageConfig(c, req.namespaces), data), log)
}

// machineContactable returns the status of the Contactable condition, or unknown.
func machineContactable(conditions []bmc.MachineCondition) string {
	for _, condition := range conditions {
		if condition.Type == bmc.Contactable {
			return string(condition.Status)
		}
	}
	return statusUnknown
}

// HandleBMCMachineDetail handles the Machine detail page route.
func HandleBMCMachineDetail(c *gin.Context, log logr.Logger) {
	kubeClient, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	namespace, name := c.Param("namespace"), c.Param(keyName)

	machine, err := kubeClient.GetBMCMachine(ctx, namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularMachine, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFoundMessage(c, log, namespaces, nameSingularMachine, namePluralMachine, GetBaseURL(c)+"/bmc/machines", namespace, name,
				"This "+nameSingularMachine+" may have been deleted or the reference is incorrect.")
		}
		return
	}

	yamlBytes, _ := yaml.Marshal(machine)
	specYAML, _ := yaml.Marshal(&machine.Spec)
	statusYAML, _ := yaml.Marshal(&machine.Status)

	machineDetail := templates.BMCMachineDetail{
		Name:        machine.Name,
		Namespace:   machine.Namespace,
		PowerState:  string(machine.Status.Power),
		Contactable: machineContactable(machine.Status.Conditions),
		Endpoint:    machine.Spec.Connection.Host,
		CreatedAt:   machine.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
		Labels:      machine.Labels,
		Annotations: machine.Annotations,
		Hardware:    machineHardware(ctx, kubeClient, log, machine.Namespace, machine.Name),
		SpecYAML:    string(specYAML),
		StatusYAML:  string(statusYAML),
		YAML:        string(yamlBytes),
	}
	renderHTML(c, templates.BMCMachineDetailPage(pageConfig(c, namespaces), machineDetail), log)
}

// HandleBMCJobList handles the Job list page route.
func HandleBMCJobList(c *gin.Context, log logr.Logger) { serveBMCJobs(c, log, true) }

// HandleBMCJobData handles the Job data endpoint (HTMX partial).
func HandleBMCJobData(c *gin.Context, log logr.Logger) { serveBMCJobs(c, log, false) }

func serveBMCJobs(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []templates.BMCJob
	list, err := req.client.ListBMCJobs(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralJob, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for i := range list.Items {
			rows = append(rows, toBMCJobRow(&list.Items[i]))
		}
	}
	var data templates.BMCJobPageData
	data.Jobs, data.Pagination = paginate(rows, req.page, req.perPage, "/bmc/jobs", "#bmc-jobs-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, templates.BMCJobTableContent(data), log)
		return
	}
	renderHTML(c, templates.BMCJobPage(pageConfig(c, req.namespaces), data), log)
}

// HandleBMCJobDetail handles the Job detail page route.
func HandleBMCJobDetail(c *gin.Context, log logr.Logger) {
	kubeClient, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	namespace, name := c.Param("namespace"), c.Param(keyName)

	job, err := kubeClient.GetBMCJob(c.Request.Context(), namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularJob, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFound(c, log, namespaces, nameSingularJob, namePluralJob, GetBaseURL(c)+"/bmc/jobs", namespace, name)
		}
		return
	}

	yamlBytes, _ := yaml.Marshal(job)
	specYAML, _ := yaml.Marshal(&job.Spec)
	statusYAML, _ := yaml.Marshal(&job.Status)

	jobDetail := bmcJobDetail(job)
	jobDetail.SpecYAML = string(specYAML)
	jobDetail.StatusYAML = string(statusYAML)
	jobDetail.YAML = string(yamlBytes)
	renderHTML(c, templates.BMCJobDetailPage(pageConfig(c, namespaces), jobDetail), log)
}

// HandleBMCTaskList handles the Task list page route.
func HandleBMCTaskList(c *gin.Context, log logr.Logger) { serveBMCTasks(c, log, true) }

// HandleBMCTaskData handles the BMC task data endpoint (HTMX partial).
func HandleBMCTaskData(c *gin.Context, log logr.Logger) { serveBMCTasks(c, log, false) }

func serveBMCTasks(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []templates.BMCTask
	list, err := req.client.ListBMCTasks(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralTask, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for _, task := range list.Items {
			status, completedAt := bmcTaskStatus(task.Status)
			rows = append(rows, templates.BMCTask{
				Name:        task.Name,
				Namespace:   task.Namespace,
				JobRef:      bmcTaskJobRef(task.Namespace, task.Labels),
				TaskType:    bmcTaskType(task.Spec.Task),
				Status:      status,
				CompletedAt: completedAt,
				CreatedAt:   task.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
			})
		}
	}
	var data templates.BMCTaskPageData
	data.Tasks, data.Pagination = paginate(rows, req.page, req.perPage, "/bmc/tasks", "#bmc-tasks-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, templates.BMCTaskTableContent(data), log)
		return
	}
	renderHTML(c, templates.BMCTaskPage(pageConfig(c, req.namespaces), data), log)
}

// bmcTaskStatus returns the status of a Task and, once it completed, when.
func bmcTaskStatus(st bmc.TaskStatus) (status, completedAt string) {
	status = statusPending
	for _, condition := range st.Conditions {
		if condition.Type == bmc.TaskCompleted && condition.Status == bmc.ConditionTrue {
			status = statusCompleted
			if st.CompletionTime != nil {
				completedAt = st.CompletionTime.Format("2006-01-02 15:04:05")
			}
			break
		} else if condition.Type == bmc.TaskFailed && condition.Status == bmc.ConditionTrue {
			status = statusFailed
			break
		}
	}
	if status == statusPending && st.StartTime != nil {
		status = statusRunning
	}
	return status, completedAt
}

// HandleBMCTaskDetail handles the Task detail page route.
func HandleBMCTaskDetail(c *gin.Context, log logr.Logger) {
	kubeClient, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	namespace, name := c.Param("namespace"), c.Param(keyName)

	task, err := kubeClient.GetBMCTask(c.Request.Context(), namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularTask, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFound(c, log, namespaces, nameSingularTask, namePluralTask, GetBaseURL(c)+"/bmc/tasks", namespace, name)
		}
		return
	}

	yamlBytes, _ := yaml.Marshal(task)
	specYAML, _ := yaml.Marshal(&task.Spec)
	statusYAML, _ := yaml.Marshal(&task.Status)

	status, completedAt := bmcTaskStatus(task.Status)
	taskDetail := templates.BMCTaskDetail{
		Name:        task.Name,
		Namespace:   task.Namespace,
		JobRef:      bmcTaskJobRef(task.Namespace, task.Labels),
		TaskType:    bmcTaskType(task.Spec.Task),
		Status:      status,
		CompletedAt: completedAt,
		CreatedAt:   task.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
		Labels:      task.Labels,
		Annotations: task.Annotations,
		SpecYAML:    string(specYAML),
		StatusYAML:  string(statusYAML),
		YAML:        string(yamlBytes),
	}
	renderHTML(c, templates.BMCTaskDetailPage(pageConfig(c, namespaces), taskDetail), log)
}

// bmcTaskType determines the task type string from a BMC Action.
func bmcTaskType(action bmc.Action) string {
	if action.VirtualMediaAction != nil {
		return "VirtualMedia"
	}
	if action.BootDevice != nil || action.OneTimeBootDeviceAction != nil { //nolint:staticcheck // OneTimeBootDeviceAction is deprecated but not removed yet, it's still necessary.
		return taskTypeBootDevice
	}
	if action.PowerAction != nil {
		return "Power"
	}
	if action.SecureBoot != nil {
		return "SecureBoot"
	}
	return "Unknown"
}

// bmcTaskJobRef extracts the job name from the task's "owner-name" label
// and returns it in "namespace/name" format for linking.
// Returns "N/A" if the label is not present or empty.
func bmcTaskJobRef(namespace string, labels map[string]string) string {
	if name, ok := labels["owner-name"]; ok && strings.TrimSpace(name) != "" {
		return path.Join(namespace, name)
	}
	return "N/A"
}
