package aws_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/aws"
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
		if strings.Contains(strings.Join(args, " "), "--region us-east-1") {
			return `{"Events":[]}`, 0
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

// signIn is one CloudTrail sign-in as lookup-events answers it.
type signIn struct{ session, subject, refusal string }

func signIns(t *testing.T, name string, all ...signIn) string {
	t.Helper()
	events := make([]any, 0, len(all))
	for _, s := range all {
		event := map[string]any{"userIdentity": map[string]any{"userName": s.subject}, "requestParameters": map[string]any{
			"roleSessionName": s.session, "roleArn": "arn:aws:iam::210987654321:role/iw-lab-owner-fed-token",
		}}
		if s.refusal != "" {
			event["errorCode"], event["requestParameters"] = s.refusal, nil
		}
		trail, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, map[string]any{"EventName": name, "EventTime": "2026-12-17T09:05:00+00:00", "CloudTrailEvent": string(trail)})
	}
	raw, err := json.Marshal(map[string]any{"Events": events})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A run that exchanges its own token chooses its session name, so its
// record names the run's stack in the token's subject and not the run. A
// refused exchange carries the same subject and proves nothing.
func TestUnitAWSMatchesATokenExchangeByTheStackOfItsSubject(t *testing.T) {
	subject := func(stack string) string {
		return "space:lab-01JFSPACE:stack:" + stack + ":run_type:PROPOSED:scope:read"
	}
	e := &ecs{answer: func(_ string, args []string, _ int) (string, int) {
		if !strings.Contains(strings.Join(args, " "), "AttributeValue=AssumeRoleWithWebIdentity") {
			return `{"Events":[]}`, 0
		}
		return signIns(t, "AssumeRoleWithWebIdentity",
			signIn{session: "infraweave", subject: subject("fed-aws-token")},
			signIn{session: "infraweave", subject: subject("fed-aws-token-other")},
			signIn{subject: subject("fed-aws-refused"), refusal: "AccessDenied"}), 0
	}}
	got, err := coverageAdapter(e).AuditRecords(t.Context(), provider.Identifiers{aws.RegionKey: "us-east-1"}, providertest.AuditSince,
		[]string{"fed-aws-token", "fed-aws-refused"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Run != "fed-aws-token" || got[0].Principal == "" {
		t.Errorf("AuditRecords = %+v, want the granted exchange of fed-aws-token alone", got)
	}
}

// A launcher outside AWS signs in through us-east-1, whose CloudTrail
// alone records it.
func TestUnitAWSReadsTheRegionALauncherOutsideAWSSignsInThrough(t *testing.T) {
	e := &ecs{answer: func(_ string, args []string, _ int) (string, int) {
		if joined := strings.Join(args, " "); strings.Contains(joined, "--region us-east-1") && strings.Contains(joined, "AttributeValue=AssumeRole ") {
			return signIns(t, "AssumeRole", signIn{session: providertest.AuditRun + "@fed-aws-worker-gcp@lab"}), 0
		}
		return `{"Events":[]}`, 0
	}}
	got, err := coverageAdapter(e).AuditRecords(t.Context(), ids, providertest.AuditSince, []string{providertest.AuditRun})
	if err != nil || len(got) != 1 || got[0].Run != providertest.AuditRun {
		t.Errorf("AuditRecords = %+v, %v; want the sign-in recorded in us-east-1", got, err)
	}
	if len(e.calls) != 4 {
		t.Errorf("%d lookups, want both events in both regions: %q", len(e.calls), e.calls)
	}
	e.calls = nil
	if _, err := coverageAdapter(e).AuditRecords(t.Context(), provider.Identifiers{aws.RegionKey: "us-east-1"}, providertest.AuditSince, nil); err != nil || len(e.calls) != 2 {
		t.Errorf("a lab in us-east-1 made %d lookups (%v), want 2", len(e.calls), err)
	}
}
