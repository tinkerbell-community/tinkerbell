package conversion

import (
	"encoding/json"
	"fmt"
	"strings"

	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The functions below expose to the storage migration the pieces of the conversion it shares: the
// migration converts objects stored in the fork's earlier v1alpha2 shape, whose connections, BMC
// operations and agent attribute patterns are spelled as in v1alpha1.

// ProviderNameToV1Alpha2 returns the v1alpha2 provider names of a v1alpha1 provider name (case
// insensitive), and false for a name v1alpha2 does not know. One name can be several providers: "ipmi"
// is both bmclib IPMI providers.
func ProviderNameToV1Alpha2(name string) ([]bmcv2.ProviderName, bool) {
	names, ok := providerNames[strings.ToLower(name)]
	if !ok {
		return nil, false
	}
	return append([]bmcv2.ProviderName(nil), names...), true
}

// ActionsToV1Alpha2Operations converts v1alpha1 BMC actions to v1alpha2 operations, one action
// possibly becoming several operations (see JobToV1Alpha2). An action or a part of one that has no
// v1alpha2 operation (a power "status", an unknown boot device) is left out.
func ActionsToV1Alpha2Operations(actions []bmcv1.Action) []bmcv2.Operation {
	return actionsToOperations(actions)
}

// AttributesPatternToV1Alpha2 rewrites a Quamina pattern over the legacy agent attributes (the shape of
// a WorkflowRuleSet rule and of the fork's earlier Policy rules) to the same pattern over upstream's
// Attributes, which a Policy matches. A path the legacy attributes do not have returns a
// NotConvertibleError.
func AttributesPatternToV1Alpha2(rule string) (json.RawMessage, error) {
	return rewriteAttributesPattern(rule)
}

// StashHashes tells MigrateStash what the stash's hashes were computed over.
type StashHashes struct {
	// OldSpec is the spec of the object as it was stored before the migration, NewSpec as migrated.
	// A stash covers a spec while its SpecHash is the hash of OldSpec.
	OldSpec, NewSpec any
	// OldStatus and NewStatus do the same for Workflows, whose stash also covers the status. They are
	// nil for kinds that stash no status.
	OldStatus, NewStatus any
}

// MigrateStash rewrites the stash that obj carries under key (AnnotationV1Alpha1 on a v1alpha2 object)
// from the fork's earlier v1alpha2 shape to the current schema (StashSchema). The stash holds the
// v1alpha1 spec the object was converted from, which has not changed, so it is kept as it is; what
// changes are the hashes that say the other version's data is still current.
//
// A hash that matched the old object's spec (or status) is replaced by the hash of the migrated one, so
// an object that was not changed since its conversion still converts back exactly. A hash that did not
// match was already stale, and is cleared so that it cannot match: the conversion then maps field by
// field and restores only what v1alpha1 cannot represent. An object with no stash, or one already of the
// current schema, is left alone. It reports whether it rewrote a stash.
func MigrateStash(obj metav1.Object, key string, h StashHashes) (bool, error) {
	raw, ok := obj.GetAnnotations()[key]
	if !ok {
		return false, nil
	}
	var s struct {
		Schema   string          `json:"schema"`
		Spec     json.RawMessage `json:"spec"`
		SpecHash string          `json:"specHash"`
		Status   json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return false, fmt.Errorf("decoding conversion data in annotation %s: %w", key, err)
	}
	if s.Schema == StashSchema {
		return false, nil
	}

	specHash, err := rehash(s.SpecHash, h.OldSpec, h.NewSpec)
	if err != nil {
		return false, err
	}
	status, err := rehashStatus(s.Status, h)
	if err != nil {
		return false, fmt.Errorf("rewriting conversion status in annotation %s: %w", key, err)
	}
	if len(s.Spec) == 0 {
		s.Spec = json.RawMessage("null")
	}
	if len(status) == 0 {
		status = json.RawMessage("null")
	}
	out := struct {
		Schema   string          `json:"schema"`
		Spec     json.RawMessage `json:"spec"`
		SpecHash string          `json:"specHash"`
		Status   json.RawMessage `json:"status"`
	}{StashSchema, s.Spec, specHash, status}
	return true, putStash(obj, key, out)
}

// rehash returns the hash of now when had is the hash of was, and "" otherwise.
func rehash(had string, was, now any) (string, error) {
	if had == "" {
		return "", nil
	}
	old, err := hashOf(was)
	if err != nil {
		return "", err
	}
	if old != had {
		return "", nil
	}
	return hashOf(now)
}

// rehashStatus rewrites the statusHash inside a stash's status, for the kinds that have one.
func rehashStatus(status json.RawMessage, h StashHashes) (json.RawMessage, error) {
	if h.OldStatus == nil || len(status) == 0 {
		return status, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(status, &fields); err != nil {
		return nil, err
	}
	var had string
	if v, ok := fields["statusHash"]; ok {
		if err := json.Unmarshal(v, &had); err != nil {
			return nil, err
		}
	}
	statusHash, err := rehash(had, h.OldStatus, h.NewStatus)
	if err != nil {
		return nil, err
	}
	if statusHash == "" {
		delete(fields, "statusHash")
	} else if fields["statusHash"], err = json.Marshal(statusHash); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}
