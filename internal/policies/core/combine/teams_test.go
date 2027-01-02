package combine

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

func TestUnitAPolicyWithOnlyATeamsRuleIsRouted(t *testing.T) {
	e, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	got := Notification(nativeReceipts(t, e, policyapi.Notification,
		`teams contains {"channel_id":"19:ops@thread.tacv2","message":"m","mention_users":["u"],"thread_key":"thread"} if true`))
	if got.Outcome != policyapi.RouteNotification || got.Receipts[0].Outcome != policyapi.RouteNotification || len(got.Failures) != 0 {
		t.Fatalf("the policy is %s with failures %+v, want it routed", got.Outcome, got.Failures)
	}
	want := []policyapi.TeamsMessage{{
		RuleOf:    policyapi.RuleOf{Policy: got.Receipts[0].Policy},
		ChannelID: "19:ops@thread.tacv2", Message: new("m"), MentionUsers: []string{"u"}, ThreadKey: new("thread"),
	}}
	if !reflect.DeepEqual(got.Notification.Teams, want) {
		t.Errorf("the rules are %+v, want %+v", got.Notification.Teams, want)
	}
}

func TestUnitAWrongTeamsRuleFailsItsPolicy(t *testing.T) {
	for name, rule := range map[string]string{
		"no channel":         `{"message":"m"}`,
		"a null channel":     `{"channel_id":null}`,
		"a null message":     `{"channel_id":"c","message":null}`,
		"a misspelt field":   `{"channel_id":"c","mesage":"m"}`,
		"a group to mention": `{"channel_id":"c","mention_groups":["g"]}`,
		"a channel list":     `{"channel_id":["c"]}`,
	} {
		got := Notification([]policyapi.Receipt{{Policy: kernel.NewULID(), Type: policyapi.Notification, Decision: json.RawMessage(`{"teams":[` + rule + `]}`)}})
		if got.Outcome != policyapi.Ignore || len(got.Failures) != 1 || len(got.Notification.Teams) != 0 {
			t.Errorf("%s: %s with failures %+v and rules %+v, want it refused", name, got.Outcome, got.Failures, got.Notification.Teams)
		}
	}
}
