package controller

import (
	"slices"
	"testing"

	bmclib "github.com/bmc-toolbox/bmclib/v2"
	"github.com/bmc-toolbox/bmclib/v2/providers/homeassistant"
	"github.com/bmc-toolbox/bmclib/v2/providers/rpc"
	"github.com/tinkerbell/tinkerbell/api/conversion"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
)

// allProviderNames are the values of the v1alpha2 provider name enum.
var allProviderNames = []bmcv2.ProviderName{
	bmcv2.ProviderNameASRockRack, bmcv2.ProviderNameCompal, bmcv2.ProviderNameDell, bmcv2.ProviderNameHomeAssistant,
	bmcv2.ProviderNameIntelAMT, bmcv2.ProviderNameIPMI, bmcv2.ProviderNameIPMITool, bmcv2.ProviderNameLenovo,
	bmcv2.ProviderNameOpenBMC, bmcv2.ProviderNameRedfish, bmcv2.ProviderNameRPC, bmcv2.ProviderNameSupermicro,
}

// The conversion's table of v1alpha1 provider names lives in api/conversion, a module that does not
// depend on bmclib. This keeps it honest against the bmclib Rufio is built with: every provider bmclib
// registers has a v1alpha2 name, that name is the one Rufio maps back to the bmclib provider, and no
// v1alpha2 name is left without a provider.
func TestProviderNamesCoverBMCLib(t *testing.T) {
	registered := map[string]bool{}
	for _, d := range bmclib.NewClient("host", "user", "pass").Registry.Drivers {
		registered[d.Name] = true
	}
	// These two are registered only when the client is given their options.
	registered[homeassistant.ProviderName] = true
	registered[rpc.ProviderName] = true
	if len(registered) == 0 {
		t.Fatal("bmclib registered no providers")
	}

	reachable := map[bmcv2.ProviderName]bool{}
	for name := range registered {
		names, ok := conversion.ProviderNameToV1Alpha2(name)
		if !ok {
			t.Errorf("bmclib provider %q has no v1alpha2 name in api/conversion", name)
			continue
		}
		var back []string
		for _, n := range names {
			reachable[n] = true
			if !slices.Contains(allProviderNames, n) {
				t.Errorf("bmclib provider %q maps to %q, which is not in the v1alpha2 enum", name, n)
			}
			back = append(back, bmclibNames[n])
		}
		if !slices.Contains(back, name) {
			t.Errorf("bmclib provider %q maps to %v, which Rufio maps back to %v", name, names, back)
		}
	}

	for _, n := range allProviderNames {
		if _, ok := bmclibNames[n]; !ok {
			t.Errorf("v1alpha2 provider %q has no bmclib name in bmclibNames", n)
		} else if !registered[bmclibNames[n]] {
			t.Errorf("v1alpha2 provider %q maps to bmclib provider %q, which bmclib does not register", n, bmclibNames[n])
		}
		if !reachable[n] {
			t.Errorf("v1alpha2 provider %q is not the translation of any bmclib provider name", n)
		}
	}
}
