package kernel_test

import (
	"context"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitNotificationCounts(t *testing.T) {
	id := kernel.NewULID()
	if got, err := kernel.NotificationCounts(nil).Of(t.Context(), kernel.Principal{}, []kernel.ULID{id}); err != nil || got[id] != 0 {
		t.Errorf("unbound: %v, %v", got, err)
	}
	bound := kernel.NotificationCounts(func(_ context.Context, _ kernel.Principal, ids []kernel.ULID) (map[kernel.ULID]int32, error) {
		return map[kernel.ULID]int32{ids[0]: 2}, nil
	})
	if got, err := bound.Of(t.Context(), kernel.Principal{}, []kernel.ULID{id}); err != nil || got[id] != 2 {
		t.Errorf("bound: %v, %v", got, err)
	}
}
