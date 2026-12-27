package combine

import (
	"encoding/json"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

func TestUnitEachRouteNamesItsPolicyAndPlace(t *testing.T) {
	a, b := kernel.NewULID(), kernel.NewULID()
	got := Notification([]policyapi.Receipt{
		{Policy: a, Type: policyapi.Notification, Decision: json.RawMessage(`{"inbox":[{"title":"x"},{"title":"y"}],"slack":[{"channel_id":"C1"}]}`)},
		{Policy: b, Type: policyapi.Notification, Decision: json.RawMessage(`{"inbox":[{"title":"x"}],"webhook":[{"endpoint_id":"w"}],"pull_request":[{"commit":"c"}]}`)},
	}).Notification
	want := map[string]policyapi.RuleOf{
		"inbox 0": {Policy: a}, "inbox 1": {Policy: a, Index: 1}, "inbox 2": {Policy: b},
		"slack": {Policy: a}, "webhook": {Policy: b}, "pull request": {Policy: b},
	}
	if len(got.Inbox) != 3 || len(got.Slack) != 1 || len(got.Webhook) != 1 || len(got.PullRequest) != 1 {
		t.Fatalf("routes %+v", got)
	}
	for name, rule := range map[string]policyapi.RuleOf{
		"inbox 0": got.Inbox[0].RuleOf, "inbox 1": got.Inbox[1].RuleOf, "inbox 2": got.Inbox[2].RuleOf,
		"slack": got.Slack[0].RuleOf, "webhook": got.Webhook[0].RuleOf, "pull request": got.PullRequest[0].RuleOf,
	} {
		if rule != want[name] {
			t.Errorf("%s is of %+v, want %+v", name, rule, want[name])
		}
	}
}

// A failed notification policy has no run or caller to show its failure,
// so its evaluation is sampled whether or not the policy asks for it.
func TestUnitAFailedNotificationPolicyIsSampled(t *testing.T) {
	broken, sound := kernel.NewULID(), kernel.NewULID()
	got := Notification([]policyapi.Receipt{
		{Policy: broken, Type: policyapi.Notification, Failure: &policyapi.Failure{Code: "RESULT", Message: "bad"}},
		{Policy: sound, Type: policyapi.Notification, Decision: json.RawMessage(`{"inbox":[{"title":"x"}]}`)},
	})
	for _, r := range got.Receipts {
		if r.Sample != (r.Policy == broken) {
			t.Errorf("the policy that failed=%t is sampled=%t", r.Policy == broken, r.Sample)
		}
	}
	if routeCount(*got.Notification) != 0 || len(got.Failures) != 1 {
		t.Errorf("routes %+v, failures %+v", got.Notification, got.Failures)
	}
}
