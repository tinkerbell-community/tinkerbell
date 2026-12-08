package migrate

import (
	"encoding/json"
	"fmt"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	corev1 "k8s.io/api/core/v1"
)

func jsonCopy(src, dst any) error {
	b, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// connection converts the BMC connection of an object in namespace to upstream's. path is the connection's
// path in the stored object. The fork's connection is spelled as a v1alpha1 Machine's, so the mapping is
// the one api/conversion applies to a Machine, after the values it would refuse (a Secret in another
// namespace, D3; a provider it has no name for) are taken out and reported.
func connection(c *legacy.Connection, namespace, path string, l *lossy) (*bmc.Connection, error) {
	v1 := bmcv1.Connection{Host: c.Host, Port: c.Port, InsecureTLS: c.InsecureTLS}
	switch ref := c.CredentialsRef; {
	case ref.Name == "":
	case ref.Namespace != "" && ref.Namespace != namespace:
		l.addf(path+".credentialsRef", "the credentials Secret %s/%s is not in the namespace of the object (%s), and upstream's credentialsSecretRef cannot name another", ref.Namespace, ref.Name, namespace)
	default:
		v1.AuthSecretRef = corev1.SecretReference{Name: ref.Name}
	}

	if c.ProviderOptions != nil {
		po := &bmcv1.ProviderOptions{}
		if err := jsonCopy(c.ProviderOptions, po); err != nil {
			return nil, fmt.Errorf("%s.providerOptions: %w", path, err)
		}
		po.PreferredOrder = nil
		for i, name := range c.ProviderOptions.PreferredOrder {
			if _, ok := conversion.ProviderNameToV1Alpha2(string(name)); !ok {
				l.addf(fmt.Sprintf("%s.providerOptions.preferredOrder[%d]", path, i), "provider %q has no v1alpha2 name and is left out of the selection", name)
				continue
			}
			po.PreferredOrder = append(po.PreferredOrder, bmcv1.ProviderName(name))
		}
		if r := po.RPC; r != nil && r.HMAC != nil {
			for alg, refs := range r.HMAC.Secrets {
				var keep []corev1.SecretReference
				for i, ref := range refs {
					if ref.Namespace != "" && ref.Namespace != namespace {
						l.addf(fmt.Sprintf("%s.providerOptions.rpc.hmac.secrets[%s][%d]", path, alg, i), "the HMAC Secret %s/%s is not in the namespace of the object (%s)", ref.Namespace, ref.Name, namespace)
						continue
					}
					keep = append(keep, ref)
				}
				if len(keep) == 0 {
					delete(r.HMAC.Secrets, alg)
					continue
				}
				r.HMAC.Secrets[alg] = keep
			}
		}
		v1.ProviderOptions = po
	}

	out, err := conversion.MachineConnectionToV1Alpha2InNamespace(v1, namespace)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if out.CredentialsSecretRef != nil && c.CredentialsRef.Namespace != "" && c.CredentialsRef.Namespace != namespace {
		out.CredentialsSecretRef = nil
	}

	// c.Port, the top-level port, is dropped without a report. Rufio and SecondStar never read it (only
	// providerOptions.*.port), so dropping it changes nothing at runtime, and reporting it as Lossy would block
	// upgrades. It must not become a provider's port either: that would change which port is dialled. This
	// replaces the earlier decision D17 (user decision 2026-12-08).
	// "http" is what a connection without a hostScheme meant, and upstream spells it as unset.
	if po := out.ProviderOptions; po != nil && po.IntelAMT != nil && po.IntelAMT.HostScheme == "http" {
		po.IntelAMT.HostScheme = ""
		if *po.IntelAMT == (bmc.IntelAMTOptions{}) {
			po.IntelAMT = nil
		}
		if *po == (bmc.ProviderOptions{}) {
			out.ProviderOptions = nil
		}
	}
	return out, nil
}

// operations converts the BMC operations of a Job or a customboot, at path in the stored object. One stored
// operation can become several (one per field it sets) or none; counts[i] is how many the i-th became.
func operations(in []legacy.Operations, path string, l *lossy) (out []bmc.Operation, counts []int, err error) {
	for i, op := range in {
		action := bmcv1.Action{}
		bd := op.BootDevice
		op.BootDevice = nil
		if err := jsonCopy(op, &action); err != nil {
			return nil, nil, fmt.Errorf("%s[%d]: %w", path, i, err)
		}
		if bd != nil {
			action.BootDevice = &bmcv1.BootDeviceConfig{Device: bmcv1.BootDevice(bd.Name), Persistent: bd.Persistent, EFIBoot: bd.EFIBoot}
		}
		converted := conversion.ActionsToV1Alpha2Operations([]bmcv1.Action{action})
		if op.TimeoutSeconds > 0 {
			for j := range converted {
				converted[j].TimeoutSeconds = ptr(op.TimeoutSeconds)
			}
		}
		if len(converted) == 0 {
			l.addf(fmt.Sprintf("%s[%d]", path, i), "the operation has no v1alpha2 equivalent (a power status, or an unknown boot device) and is dropped")
		}
		counts = append(counts, len(converted))
		out = append(out, converted...)
	}
	return out, counts, nil
}
