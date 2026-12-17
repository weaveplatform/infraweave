package aws_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

// lookupEvents is a lookup-events answer of one event per session name.
func lookupEvents(name string, sessions ...string) string {
	events := make([]any, 0, len(sessions))
	for _, s := range sessions {
		trail, _ := json.Marshal(map[string]any{"requestParameters": map[string]any{
			"roleSessionName": s, "roleArn": "arn:aws:iam::210987654321:role/iw-lab-owner-fed-token",
		}})
		events = append(events, map[string]any{"EventName": name, "EventTime": "2026-12-17T09:05:00+00:00", "CloudTrailEvent": string(trail)})
	}
	raw, _ := json.Marshal(map[string]any{"Events": events})
	return string(raw)
}

// CloudTrail's AssumeRoleWithWebIdentity and AssumeRole events whose
// session names start with the runs asked for are their audit records.
func TestUnitAWSPassesTheFederationContract(t *testing.T) {
	refused := false
	e := &ecs{answer: func(verb string, args []string, _ int) (string, int) {
		if verb != "cloudtrail lookup-events" || refused {
			return "", 254
		}
		if strings.Contains(strings.Join(args, " "), "AttributeValue=AssumeRoleWithWebIdentity") {
			return lookupEvents("AssumeRoleWithWebIdentity", providertest.AuditRun+"-plan", providertest.StrayAuditRun), 0
		}
		return lookupEvents("AssumeRole", providertest.OtherAuditRun), 0
	}}
	providertest.RunFederation(t, providertest.FederationSubject{
		Provider: coverageAdapter(e), Identifiers: ids, Arrange: func(_ *testing.T, r bool) { refused = r },
	})
	want := "cloudtrail lookup-events --lookup-attributes AttributeKey=EventName,AttributeValue=AssumeRoleWithWebIdentity " +
		"--start-time 2026-12-17T09:00:00Z --region eu-west-1 --output json"
	if e.calls[0] != want {
		t.Errorf("aws %s, want %s", e.calls[0], want)
	}
}

func TestUnitAWSAuditRecordsNeedARegionAndAWellFormedEvent(t *testing.T) {
	e := &ecs{answer: func(string, []string, int) (string, int) {
		return `{"Events":[{"EventName":"AssumeRole","CloudTrailEvent":"{"}]}`, 0
	}}
	if _, err := coverageAdapter(e).AuditRecords(t.Context(), provider.Identifiers{}, providertest.AuditSince, nil); !errors.Is(err, provider.ErrIdentifiers) || len(e.calls) != 0 {
		t.Errorf("AuditRecords without a region = %v after %v", err, e.calls)
	}
	if _, err := coverageAdapter(e).AuditRecords(t.Context(), ids, providertest.AuditSince, []string{providertest.AuditRun}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("AuditRecords of a malformed event = %v, want ErrUnavailable", err)
	}
}
