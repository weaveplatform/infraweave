package apihealth_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apihealth"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
)

func TestUnitView(t *testing.T) {
	t.Parallel()
	worked, failed := time.Unix(1_800_000_000, 0), time.Unix(1_800_000_060, 0)
	for want, h := range map[string]health.Health{
		`{"lastError":null,"lastFailureAt":null,"lastSuccessAt":null,"status":"UNKNOWN"}`: {},
		`{"lastError":{"code":"401","message":"no"},"lastFailureAt":1800000060,"lastSuccessAt":1800000000,"status":"FAILING"}`: {
			Status: health.Failing, LastSuccess: &worked, LastFailure: &failed, Code: "401", Message: "no",
		},
	} {
		got, err := json.Marshal(apihealth.View(h))
		if err != nil || string(got) != want {
			t.Errorf("%s, %v; want %s", got, err, want)
		}
	}
}
