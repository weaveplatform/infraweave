package gcp_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

// A Cloud Run service whose logging read answers the staged start lines,
// one kept as its JSON payload and one as text, holds to the providers'
// server log contract.
func TestUnitServerLogContract(t *testing.T) {
	refused := false
	c := &cloudRun{answer: func(args []string, _ int) (string, string, int) {
		if args[0] != "logging" || args[1] != "read" {
			t.Errorf("unexpected gcloud %v", args)
			return "", "", 2
		}
		if refused {
			return "", "ERROR: (gcloud.logging.read) PERMISSION_DENIED", 1
		}
		raw, _ := json.MarshalIndent([]any{
			map[string]any{"jsonPayload": json.RawMessage(providertest.ServerStartLine)},
			map[string]any{"textPayload": providertest.OtherServerStartLine + "\n"},
		}, "", "  ")
		return string(raw), "", 0
	}}
	providertest.RunServerLog(t, providertest.ServerLogSubject{
		Provider: coverageAdapter(c), Deployment: coverageDeployment(t),
		Arrange: func(_ *testing.T, r bool) { refused = r },
		Whole: func(since time.Time) bool {
			f := c.calls[len(c.calls)-1][2]
			return strings.Contains(f, `timestamp>="`+since.Format(time.RFC3339)+`"`) && !strings.Contains(f, "jsonPayload.msg")
		},
	})
	args := c.calls[0]
	filter := `resource.type="cloud_run_revision" AND resource.labels.service_name="` + runService + `" AND resource.labels.location="` + where +
		`" AND jsonPayload.msg="server starting"`
	if !slices.Equal(args[:3], []string{"logging", "read", filter}) || !slices.Contains(args, project) || !slices.Contains(args, "asc") {
		t.Errorf("gcloud %q", args)
	}
}

func TestUnitAServerLogOfAnotherProjectsServiceIsRefused(t *testing.T) {
	c := &cloudRun{answer: func([]string, int) (string, string, int) { return "", "", 2 }}
	d := coverageDeployment(t)
	d.Platform = json.RawMessage(`{"service":"projects/other-project-1/locations/` + where + `/services/` + runService + `"}`)
	if _, err := coverageAdapter(c).ServerLog(t.Context(), d, time.Time{}); !errors.Is(err, gcp.ErrCoverageDeployment) || len(c.calls) != 0 {
		t.Errorf("ServerLog = %v after %v", err, c.calls)
	}
	c = &cloudRun{answer: func([]string, int) (string, string, int) { return `[{"jsonPayload":{"msg":`, "", 0 }}
	if _, err := coverageAdapter(c).ServerLog(t.Context(), coverageDeployment(t), time.Time{}); !errors.Is(err, provider.ErrUnavailable) ||
		strings.Contains(err.Error(), project) {
		t.Errorf("ServerLog of a malformed answer = %v", err)
	}
}
