package controller

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory"
)

// healthOK is the health a BMC reports for a component in good order (Redfish Status.Health).
const healthOK = "OK"

// componentHealth summarizes the health of the components in a BMC's out-of-band inventory:
// True when every component that reports a health reports OK, and False when any reports anything
// else, naming them in message. ok is false when there is no inventory, or nothing in it reports
// a health, as many BMCs never do: no condition is set then, rather than one that is always
// Unknown.
//
// Every component kind of the inventory is covered, including ones added later: the inventory is
// walked as JSON for status.health fields.
func componentHealth(oob *inventory.Attributes) (status bmc.ConditionStatus, message string, ok bool) {
	if oob == nil {
		return "", "", false
	}

	data, err := json.Marshal(oob)
	if err != nil {
		return bmc.ConditionStatusUnknown, fmt.Sprintf("reading the inventory: %v", err), true
	}

	var tree any
	if err := json.Unmarshal(data, &tree); err != nil {
		return bmc.ConditionStatusUnknown, fmt.Sprintf("reading the inventory: %v", err), true
	}

	var reported int

	var unhealthy []string

	walkHealth(tree, "", func(path, label, health string) {
		reported++

		if !strings.EqualFold(health, healthOK) {
			unhealthy = append(unhealthy, fmt.Sprintf("%s%s: %s", path, label, health))
		}
	})

	switch {
	case len(unhealthy) > 0:
		sort.Strings(unhealthy)

		return bmc.ConditionStatusFalse, strings.Join(unhealthy, "; "), true
	case reported == 0:
		return "", "", false
	default:
		return bmc.ConditionStatusTrue, "", true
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
func (r *HardwareReconciler) healthCondition(conditions []bmc.Condition, hw *v1alpha2.Hardware) []bmc.Condition {
	if !r.inventoryEnabledFor(hw) {
		return withoutCondition(conditions, bmc.ConditionTypeHealthy)
	}

	var oob *inventory.Attributes
	if hw.Status.Attributes != nil {
		oob = hw.Status.Attributes.OutOfBand
	}

	status, message, ok := componentHealth(oob)
	if !ok {
		return withoutCondition(conditions, bmc.ConditionTypeHealthy)
	}

	return r.setCondition(conditions, hw, bmc.ConditionTypeHealthy, status, message)
}

// withoutCondition returns conditions without the one of type t.
func withoutCondition(conditions []bmc.Condition, t bmc.ConditionType) []bmc.Condition {
	var out []bmc.Condition

	for _, c := range conditions {
		if c.Type != t {
			out = append(out, c)
		}
	}

	return out
}
