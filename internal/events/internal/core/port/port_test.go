package port_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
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

func TestUnitADeliverysIDIsMadeFromWhatItNames(t *testing.T) {
	key := port.Key{Account: kernel.NewULID(), EventID: kernel.NewULID(), Sink: "webhook", Target: "pager"}
	id := key.DeliveryID()
	if id != key.DeliveryID() || !id.Time().Equal(key.EventID.Time()) {
		t.Errorf("one delivery has the IDs %s and %s", id, key.DeliveryID())
	}
	key.RuleIndex = 1
	if id == key.DeliveryID() {
		t.Error("two rules' deliveries have one ID")
	}
}

func TestUnitAChatErrorKeepsTheSystemsOwnWords(t *testing.T) {
	err := &port.ChatError{System: "Slack", Call: "chat.postMessage", Code: "channel_not_found"}
	if got := err.Error(); got != "Slack answered channel_not_found to chat.postMessage" {
		t.Errorf("a refusal reads %q", got)
	}
	err.Detail = "[ERROR] no such channel"
	if got := err.Error(); got != "Slack answered channel_not_found to chat.postMessage: [ERROR] no such channel" {
		t.Errorf("a refusal with a detail reads %q", got)
	}
}
