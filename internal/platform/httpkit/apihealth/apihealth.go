package apihealth

import (
	"cmp"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
)

// View is h as the API answers it. The zero Health is Unknown.
func View(h health.Health) api.IntegrationHealth {
	out := api.IntegrationHealth{
		Status:        api.IntegrationHealthStatus(cmp.Or(h.Status, health.Unknown)),
		LastSuccessAt: unix(h.LastSuccess), LastFailureAt: unix(h.LastFailure),
	}
	if h.LastFailure != nil {
		out.LastError = &api.IntegrationError{Code: h.Code, Message: h.Message}
	}
	return out
}

func unix(t *time.Time) *int32 {
	if t == nil {
		return nil
	}
	return new(int32(t.Unix())) //nolint:gosec // the API's seconds are int32
}
