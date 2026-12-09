package webhttp

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	webtpl "github.com/tinkerbell/tinkerbell/ui/templates"
	"sigs.k8s.io/yaml"
)

const (
	nameSingularTemplate = "Template"
	namePluralTemplate   = "Templates"
)

// HandleTemplateList handles the template list page route.
func HandleTemplateList(c *gin.Context, log logr.Logger) { serveTemplates(c, log, true) }

// HandleTemplateData handles the template data endpoint (HTMX partial).
func HandleTemplateData(c *gin.Context, log logr.Logger) { serveTemplates(c, log, false) }

func serveTemplates(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []webtpl.Template
	list, err := req.client.ListTemplates(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralTemplate, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for _, tpl := range list.Items {
			data := ""
			if tpl.Spec.Data != nil {
				data = *tpl.Spec.Data
			}
			rows = append(rows, webtpl.Template{
				Name:      tpl.Name,
				Namespace: tpl.Namespace,
				State:     string(tpl.Status.State),
				Data:      data,
				CreatedAt: tpl.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
			})
		}
	}
	var data webtpl.TemplatePageData
	data.Templates, data.Pagination = paginate(rows, req.page, req.perPage, "/templates", "#templates-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, webtpl.TemplateTableContent(data), log)
		return
	}
	renderHTML(c, webtpl.TemplatePage(pageConfig(c, req.namespaces), data), log)
}

// HandleTemplateDetail handles the template detail page route.
func HandleTemplateDetail(c *gin.Context, log logr.Logger) {
	kubeClient, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	namespace, name := c.Param("namespace"), c.Param(keyName)

	tpl, err := kubeClient.GetTemplate(ctx, namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularTemplate, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFound(c, log, namespaces, nameSingularTemplate, namePluralTemplate, GetBaseURL(c)+"/templates", namespace, name)
		}
		return
	}

	yamlBytes, _ := yaml.Marshal(tpl)
	specYAML, _ := yaml.Marshal(&tpl.Spec)
	statusYAML, _ := yaml.Marshal(&tpl.Status)

	data := ""
	if tpl.Spec.Data != nil {
		data = *tpl.Spec.Data
		data = strings.ReplaceAll(data, "\\n", "\n")
		data = strings.ReplaceAll(data, "\\t", "\t")
	}

	tplDetail := webtpl.TemplateDetail{
		Name:        tpl.Name,
		Namespace:   tpl.Namespace,
		State:       string(tpl.Status.State),
		Data:        data,
		CreatedAt:   tpl.GetCreationTimestamp().Format("2006-01-02 15:04:05"),
		Labels:      tpl.Labels,
		Annotations: tpl.Annotations,
		Tasks:       templateTasks(ctx, kubeClient, log, tpl.Namespace, tpl.Name),
		SpecYAML:    string(specYAML),
		StatusYAML:  string(statusYAML),
		YAML:        string(yamlBytes),
	}
	if len(tplDetail.Tasks) == 0 {
		tplDetail.TranslationIssue = tpl.Annotations[annotationTranslation]
	}
	renderHTML(c, webtpl.TemplateDetailPage(pageConfig(c, namespaces), tplDetail), log)
}
