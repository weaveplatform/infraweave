package api

import (
	"errors"
	"fmt"
	"testing"
)

// TestUnitPushRefusedIsItsReason checks that a refused push reads as its
// reason alone, which the push's commit reports, and is found through a
// wrapped error.
func TestUnitPushRefusedIsItsReason(t *testing.T) {
	err := fmt.Errorf("release: %w", &PushRefused{Reason: "banana is no version"})
	refused, ok := errors.AsType[*PushRefused](err)
	if !ok || refused.Error() != "banana is no version" {
		t.Errorf("the refusal = %v, found %t; want its reason alone", refused, ok)
	}
}
