package webhttp

import (
	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/ui/templates"
	"sigs.k8s.io/yaml"
)

const (
	nameSingularWorkflowRuleSet = "Ruleset"
	namePluralWorkflowRuleSet   = "Rulesets"
)

// HandleWorkflowRuleSetList handles the workflowruleset list page route.
func HandleWorkflowRuleSetList(c *gin.Context, log logr.Logger) { serveWorkflowRuleSets(c, log, true) }

// HandleWorkflowRuleSetData handles the workflowruleset data endpoint (HTMX partial).
func HandleWorkflowRuleSetData(c *gin.Context, log logr.Logger) {
	serveWorkflowRuleSets(c, log, false)
}

func serveWorkflowRuleSets(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []templates.WorkflowRuleSet
	list, err := req.client.ListWorkflowRuleSets(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralWorkflowRuleSet, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for _, rs := range list.Items {
			rules := "N/A"
			if len(rs.Spec.Rules) > 0 {
				rulesBytes, _ := yaml.Marshal(rs.Spec.Rules)
				rules = string(rulesBytes)
			}

			templateRef := "N/A"
			if rs.Spec.Workflow.Template.Ref != "" {
				templateRef = rs.Spec.Workflow.Template.Ref
			}

			rows = append(rows, templates.WorkflowRuleSet{
				Name:        rs.Name,
				Namespace:   rs.Namespace,
				Rules:       rules,
				TemplateRef: templateRef,
				CreatedAt:   rs.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
			})
		}
	}
	var data templates.WorkflowRuleSetPageData
	data.RuleSets, data.Pagination = paginate(rows, req.page, req.perPage, "/workflows/rulesets", "#workflowruleset-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, templates.WorkflowRuleSetTableContent(data), log)
		return
	}
	renderHTML(c, templates.WorkflowRuleSetPage(pageConfig(c, req.namespaces), data), log)
}

// HandleWorkflowRuleSetDetail handles the workflowruleset detail page route.
func HandleWorkflowRuleSetDetail(c *gin.Context, log logr.Logger) {
	client, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	namespace, name := c.Param("namespace"), c.Param(keyName)

	rs, err := client.GetWorkflowRuleSet(ctx, namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularWorkflowRuleSet, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFound(c, log, namespaces, nameSingularWorkflowRuleSet, namePluralWorkflowRuleSet, GetBaseURL(c)+"/workflows/rulesets", namespace, name)
		}
		return
	}

	yamlData, err := yaml.Marshal(rs)
	if err != nil {
		log.Error(err, "Failed to marshal workflowruleset to YAML")
		yamlData = []byte("Error: Could not marshal data to YAML")
	}

	// Extract workflow disabled status
	workflowDisabled := false
	if rs.Spec.Workflow.Disabled != nil {
		workflowDisabled = *rs.Spec.Workflow.Disabled
	}

	detailData := templates.WorkflowRuleSetDetail{
		Name:              rs.Name,
		Namespace:         rs.Namespace,
		YAMLData:          string(yamlData),
		CreatedAt:         rs.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
		Labels:            rs.Labels,
		Annotations:       rs.Annotations,
		Rules:             rs.Spec.Rules,
		TemplateRef:       rs.Spec.Workflow.Template.Ref,
		WorkflowNamespace: rs.Namespace,
		WorkflowDisabled:  workflowDisabled,
		AddAttributes:     rs.Spec.Workflow.AddAttributes,
		AgentValue:        rs.Spec.Workflow.Template.AgentValue,
		Policy:            ruleSetPolicy(ctx, client, log, rs.Namespace, rs.Name),
	}
	renderHTML(c, templates.WorkflowRuleSetDetailPage(pageConfig(c, namespaces), detailData), log)
}
