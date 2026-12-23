package aws_test

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

var logGroup = arn("logs", "log-group:/iw-run/iw-lab-owner/server")

// serverLogDeployment is the coverage deployment with its server's log
// group, as the inventory lists it.
func serverLogDeployment(t *testing.T) provider.Deployment {
	t.Helper()
	d := coverageDeployment(t)
	raw, err := json.Marshal(map[string]any{"kind": "logs:log-group", "id": logGroup, "owned": true, "owner": d.Owner, "lifecycle": "run"})
	if err != nil {
		t.Fatal(err)
	}
	d.Inventory = append(d.Inventory, raw)
	return d
}

// A log group whose filter-log-events answers the staged start lines
// holds to the providers' server log contract.
func TestUnitServerLogContract(t *testing.T) {
	refused := false
	e := &ecs{answer: func(verb string, args []string, _ int) (string, int) {
		if verb != "logs filter-log-events" {
			t.Errorf("unexpected aws %v", args)
			return "", 2
		}
		if refused {
			return "", 254
		}
		raw, _ := json.Marshal(map[string]any{"events": []any{
			map[string]any{"logStreamName": "infraweave/infraweave/aaaa", "message": providertest.ServerStartLine + "\n"},
			map[string]any{"logStreamName": "infraweave/infraweave/bbbb", "message": providertest.OtherServerStartLine},
		}})
		return string(raw), 0
	}}
	providertest.RunServerLog(t, providertest.ServerLogSubject{
		Provider: coverageAdapter(e), Deployment: serverLogDeployment(t),
		Arrange: func(_ *testing.T, r bool) { refused = r },
		Whole: func(since time.Time) bool {
			call := e.calls[len(e.calls)-1]
			return strings.Contains(call, "--start-time "+strconv.FormatInt(since.UnixMilli(), 10)) && !strings.Contains(call, "--filter-pattern")
		},
	})
	want := []string{
		"logs", "filter-log-events", "--log-group-name", "/iw-run/iw-lab-owner/server", "--log-stream-name-prefix",
		"infraweave/infraweave/", "--filter-pattern", `"server starting"`, "--region", "eu-west-1", "--output", "json",
	}
	if e.calls[0] != strings.Join(want, " ") {
		t.Errorf("aws %s, want %v", e.calls[0], want)
	}
}

func TestUnitAServerLogOfADeploymentWithoutALogGroupIsRefused(t *testing.T) {
	e := &ecs{answer: func(string, []string, int) (string, int) { return "", 2 }}
	if _, err := coverageAdapter(e).ServerLog(t.Context(), coverageDeployment(t), time.Time{}); !errors.Is(err, aws.ErrServerLogDeployment) || len(e.calls) != 0 {
		t.Errorf("ServerLog = %v after %v", err, e.calls)
	}
}
