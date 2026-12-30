package webhttp

import (
	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/ui/templates"
	"sigs.k8s.io/yaml"
)

const (
	nameSingularHardware = "Hardware"
	namePluralHardware   = "Hardware"
)

// HandleHome handles the home page route.
func HandleHome(c *gin.Context, log logr.Logger) { serveHardware(c, log, true) }

// HandleHardwareList handles the hardware list page route.
func HandleHardwareList(c *gin.Context, log logr.Logger) { serveHardware(c, log, true) }

// HandleHardwareData handles the hardware data endpoint (HTMX partial).
func HandleHardwareData(c *gin.Context, log logr.Logger) { serveHardware(c, log, false) }

func serveHardware(c *gin.Context, log logr.Logger, fullPage bool) {
	req, ok := newListRequest(c, log, fullPage)
	if !ok {
		return
	}
	var rows []templates.Hardware
	list, err := req.client.ListHardware(req.ctx, req.namespace)
	if err != nil {
		log.V(1).Info("Failed to list "+namePluralHardware, "error", err)
		if HandleAuthError(c, err, log) {
			return
		}
	} else {
		for i := range list.Items {
			rows = append(rows, hardwareRow(&list.Items[i]))
		}
	}
	var data templates.HardwarePageData
	data.Hardware, data.Pagination = paginate(rows, req.page, req.perPage, "/hardware", "#hardware-content")

	if !fullPage || IsHTMXRequest(c) {
		renderHTML(c, templates.HardwareTableContent(data), log)
		return
	}
	renderHTML(c, templates.Homepage(pageConfig(c, req.namespaces), data), log)
}

// HandleHardwareDetail handles the hardware detail page route.
func HandleHardwareDetail(c *gin.Context, log logr.Logger) {
	client, namespaces, ok := detailRequest(c, log)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	namespace, name := c.Param("namespace"), c.Param(keyName)

	hw, err := client.GetHardware(ctx, namespace, name)
	if err != nil {
		log.V(1).Info("Failed to fetch "+nameSingularHardware, "namespace", namespace, "name", name, "error", err)
		if !HandleAuthError(c, err, log) {
			renderNotFound(c, log, namespaces, nameSingularHardware, namePluralHardware, GetBaseURL(c)+"/hardware", namespace, name)
		}
		return
	}

	yamlBytes, err := yaml.Marshal(hw)
	if err != nil {
		log.V(1).Info("Failed to marshal "+nameSingularHardware+" to YAML", "namespace", namespace, "name", name, "error", err)
		c.Status(500)
		return
	}
	specYAML, err := yaml.Marshal(&hw.Spec)
	if err != nil {
		log.V(1).Info("Failed to marshal "+nameSingularHardware+" spec to YAML", "namespace", namespace, "name", name, "error", err)
		c.Status(500)
		return
	}
	statusYAML, err := yaml.Marshal(&hw.Status)
	if err != nil {
		log.V(1).Info("Failed to marshal "+nameSingularHardware+" status to YAML", "namespace", namespace, "name", name, "error", err)
		c.Status(500)
		return
	}

	hwDetail := hardwareDetail(hw, GetBaseURL(c))
	hwDetail.SpecYAML = string(specYAML)
	hwDetail.StatusYAML = string(statusYAML)
	hwDetail.YAML = string(yamlBytes)

	renderHTML(c, templates.HardwareDetailPage(pageConfig(c, namespaces), hwDetail), log)
}
