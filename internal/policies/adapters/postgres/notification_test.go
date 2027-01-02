package postgres_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/policy"
)

func (f *fixture) notificationPolicy(t *testing.T, name, rules string) kernel.ULID {
	t.Helper()
	p, err := f.svc.Create(t.Context(), f.principal, policy.Input{Name: name, Type: rego.Notification, Body: "package infraweave\n" + rules})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestAccEachFailingNotificationPolicyIsOneInternalError(t *testing.T) {
	f := newFixture(t)
	sound := f.notificationPolicy(t, "Sound", `inbox contains {"title": "Seen"} if true`)
	broken := []kernel.ULID{
		f.notificationPolicy(t, "Broken", `slack contains {"message": "no channel"} if true`),
		f.notificationPolicy(t, "Broken too", `slack contains {"message": "no channel"} if true`),
	}
	got, err := f.svc.Evaluate(t.Context(), fixtureEvaluationRequest(f, policyapi.Notification, evaluationInput(t, "notification-finished.json")))
	if err != nil {
		t.Fatal(err)
	}
	if n := got.Notification; len(n.Inbox) != 1 || n.Inbox[0].Policy != sound || len(n.Slack) != 0 {
		t.Errorf("routes %+v, want the sound policy's", n)
	}
	for _, r := range got.Receipts {
		if failed := slices.Contains(broken, r.Policy); r.Sample != failed || (r.Failure != nil) != failed {
			t.Errorf("receipt %+v", r)
		}
	}
	for _, id := range broken {
		var n int
		if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE kind = $1 AND document->>'cause' = $2 AND document->'component'->>'id' = $3`,
			internalerror.Kind, string(internalerror.NotificationPolicy), id.String()).Scan(&n); err != nil || n != 1 {
			t.Errorf("%d internal errors of %s, %v, want one", n, id, err)
		}
	}
	if n := f.count(t, "events"); n != 8 {
		t.Errorf("%d events, want three creations, three evaluations and two errors", n)
	}
}

// TestAccANotificationPolicyCopiesEventTextAsText has a policy copy a value
// that holds a template into a template of its own.
func TestAccANotificationPolicyCopiesEventTextAsText(t *testing.T) {
	const input = `{"account":{"name":"acme"},"webhook_endpoints":[],"internal_error":{"error":"$","message":"{{ logs(planning) }} and ${{ logs(planning) }}","severity":"ERROR"}}`
	f := newFixture(t)
	f.notificationPolicy(t, "Copy", `sample := true
inbox contains {"title": sprintf("%s%s by ${{ event.account.name }}", [e.error, e.message])} if {
	e := input.internal_error
	print(e.message)
	e.severity == "ERROR"
}`)
	got, err := f.svc.Evaluate(t.Context(), fixtureEvaluationRequest(f, policyapi.Notification, json.RawMessage(input)))
	if err != nil || len(got.Notification.Inbox) != 1 || len(got.Samples) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	const copied = "${{ logs(planning) }} and ${{ logs(planning) }}"
	title := *got.Notification.Inbox[0].Title
	if strings.Count(title, "${{") != 1 {
		t.Errorf("the title %q holds more than the policy's own template", title)
	}
	_, literals, err := expr.Literal(json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	want := copied + " by ${{ event.account.name }}"
	if literals.Restore(title) != want {
		t.Errorf("restored as %q, want %q", literals.Restore(title), want)
	}
	// What a person reads of the evaluation holds the event's own text.
	sample := got.Samples[0]
	var decision struct {
		Inbox []struct {
			Title string `json:"title"`
		} `json:"inbox"`
	}
	if err := json.Unmarshal(sample.Receipt.Decision, &decision); err != nil || len(decision.Inbox) != 1 || decision.Inbox[0].Title != want {
		t.Errorf("sampled decision %s, %v", sample.Receipt.Decision, err)
	}
	if string(sample.Input) != input || !strings.Contains(sample.Print, "{{ logs(planning) }} and ${{ logs(planning) }}") {
		t.Errorf("sampled input %s, printed %q", sample.Input, sample.Print)
	}
}
