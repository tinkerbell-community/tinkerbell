package grpc

import (
	"testing"

	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
)

func TestActionRetries(t *testing.T) {
	if got := actionRetries(tinkerbell.Action{}); got != nil {
		t.Errorf("an Action without retries sends none, got %d", *got)
	}

	if got := actionRetries(tinkerbell.Action{Retries: toPtr(int32(3))}); got == nil || *got != 3 {
		t.Errorf("an Action with 3 retries must send 3, got %v", got)
	}

	if got := actionRetries(tinkerbell.Action{Retries: toPtr(int32(0))}); got != nil {
		t.Errorf("an Action with no retries sends none, got %d", *got)
	}
}
