package workflow

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/tink/internal/engine"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

var compatWorkflowsDesc = prometheus.NewDesc(
	"tinkerbell_compat_workflows",
	"Workflows that run a v1alpha1 Template in v1alpha1 compatibility mode, by whether they have finished.",
	[]string{"finished"}, nil,
)

// compatWorkflowCollector counts the Workflows that run in v1alpha1 compatibility mode (engine.Compat)
// each time it is scraped. The removal of the Template CRD waits for the ones that have not started;
// the compatibility code itself can go once none is left, finished or not.
type compatWorkflowCollector struct {
	client ctrlclient.Reader
}

// NewCompatWorkflowCollector returns a collector of the tinkerbell_compat_workflows gauge that lists
// Workflows through c, normally the manager's cache.
func NewCompatWorkflowCollector(c ctrlclient.Reader) prometheus.Collector {
	return compatWorkflowCollector{client: c}
}

func (compatWorkflowCollector) Describe(ch chan<- *prometheus.Desc) { ch <- compatWorkflowsDesc }

func (c compatWorkflowCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list := &v1alpha2.WorkflowList{}
	if err := c.client.List(ctx, list); err != nil {
		ch <- prometheus.NewInvalidMetric(compatWorkflowsDesc, err)
		return
	}
	var running, finished float64
	for i := range list.Items {
		wf := &list.Items[i]
		switch {
		case !engine.Compat(wf):
		case engine.Finished(wf):
			finished++
		default:
			running++
		}
	}
	ch <- prometheus.MustNewConstMetric(compatWorkflowsDesc, prometheus.GaugeValue, running, "false")
	ch <- prometheus.MustNewConstMetric(compatWorkflowsDesc, prometheus.GaugeValue, finished, "true")
}
