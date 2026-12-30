package conversion

import (
	"testing"

	bmcv1 "github.com/tinkerbell/tinkerbell/api/v1alpha1/bmc"
	bmcv2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
)

func TestActionsToV1Alpha2Operations(t *testing.T) {
	on := bmcv1.PowerOn
	ops := ActionsToV1Alpha2Operations([]bmcv1.Action{{PowerAction: &on}})
	if len(ops) != 1 || ops[0].Power == nil || *ops[0].Power != bmcv2.PowerOperationOn {
		t.Fatalf("ops = %+v", ops)
	}
}
