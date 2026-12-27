package port_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
)

func TestUnitASkipSaysWhyThroughAWrap(t *testing.T) {
	err := fmt.Errorf("send: %w", &port.Skip{Reason: "Slack isn't connected"})
	skip, ok := errors.AsType[*port.Skip](err)
	if !ok || skip.Reason != "Slack isn't connected" {
		t.Fatalf("a wrapped skip is read as %v, %v", skip, ok)
	}
	if got := err.Error(); got != "send: delivery skipped: Slack isn't connected" {
		t.Errorf("a skip reads %q", got)
	}
}
