package controller

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// healthOK is the health a BMC reports for a component in good order (Redfish Status.Health).
const healthOK = "OK"

// healthCritical is the health a BMC reports for a component that failed (Redfish Status.Health).
const healthCritical = "Critical"

// componentHealth summarizes the health of the components in a BMC's out-of-band inventory:
// True (ComponentsHealthy) when every component that reports a health reports OK, and False when any
// reports anything else, naming them in message: ComponentCritical when any is Critical, otherwise
// ComponentWarning. ok is false when there is no inventory, or nothing in it reports a health, as
// many BMCs never do: no condition is set then, rather than one that is always Unknown.
//
// Every component kind of the inventory is covered, including ones added later: the inventory is
// walked as JSON for status.health fields.
func componentHealth(oob *inventory.Attributes) (status metav1.ConditionStatus, reason, message string, ok bool) {
	if oob == nil {
		return "", "", "", false
	}

	data, err := json.Marshal(oob)
	if err != nil {
		return metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, fmt.Sprintf("reading the inventory: %v", err), true
	}

	var tree any
	if err := json.Unmarshal(data, &tree); err != nil {
		return metav1.ConditionUnknown, v1alpha2.HardwareReasonUnknown, fmt.Sprintf("reading the inventory: %v", err), true
	}

	var reported int

	var unhealthy []string

	critical := false

	walkHealth(tree, "", func(path, label, health string) {
		reported++

		if !strings.EqualFold(health, healthOK) {
			unhealthy = append(unhealthy, fmt.Sprintf("%s%s: %s", path, label, health))
			critical = critical || strings.EqualFold(health, healthCritical)
		}
	})

	switch {
	case critical:
		sort.Strings(unhealthy)

		return metav1.ConditionFalse, v1alpha2.HardwareReasonComponentCritical, strings.Join(unhealthy, "; "), true
	case len(unhealthy) > 0:
		sort.Strings(unhealthy)

		return metav1.ConditionFalse, v1alpha2.HardwareReasonComponentWarning, strings.Join(unhealthy, "; "), true
	case reported == 0:
		return "", "", "", false
	default:
		return metav1.ConditionTrue, v1alpha2.HardwareReasonComponentsHealthy, "", true
	}
}

// walkHealth calls found for every object under node with a status.health, with its path (such
// as psus[1]) and, when it has one, its model or name in parentheses.
func walkHealth(node any, path string, found func(path, label, health string)) {
	switch v := node.(type) {
	case map[string]any:
		if status, ok := v["status"].(map[string]any); ok {
			if health, ok := status["health"].(string); ok && health != "" {
				found(path, componentLabel(v), health)
			}
		}

		for key, child := range v {
			if key == "status" {
				continue
			}

			walkHealth(child, strings.TrimPrefix(path+"."+key, "."), found)
		}
	case []any:
		for i, child := range v {
			walkHealth(child, fmt.Sprintf("%s[%d]", path, i), found)
		}
	}
}

// componentLabel names a component for a message by its model or name, when it has one.
func componentLabel(component map[string]any) string {
	for _, key := range []string{"model", "name"} {
		if s, ok := component[key].(string); ok && s != "" {
			return " (" + s + ")"
		}
	}

	return ""
}

// healthCondition sets the Healthy condition of hw in conditions from its stored out-of-band
// inventory, or removes it when there is none or the inventory is not collected.
func (r *HardwareReconciler) healthCondition(conditions []metav1.Condition, hw *v1alpha2.Hardware) []metav1.Condition {
	if !r.inventoryEnabledFor(hw) {
		return withoutCondition(conditions, v1alpha2.HardwareConditionHealthy)
	}

	var oob *inventory.Attributes
	if hw.Status.Attributes != nil {
		oob = hw.Status.Attributes.OutOfBand
	}

	status, reason, message, ok := componentHealth(oob)
	if !ok {
		return withoutCondition(conditions, v1alpha2.HardwareConditionHealthy)
	}

	return r.setCondition(conditions, hw, v1alpha2.HardwareConditionHealthy, status, reason, message)
}

// withoutCondition returns conditions without the one of type t.
func withoutCondition(conditions []metav1.Condition, t string) []metav1.Condition {
	var out []metav1.Condition

	for _, c := range conditions {
		if c.Type != t {
			out = append(out, c)
		}
	}

	return out
}
