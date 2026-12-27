package pg_test

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/internal/core"
)

func (f *fixture) notificationPolicy(t *testing.T, name, rules string) kernel.ULID {
	t.Helper()
	p, err := f.svc.Create(t.Context(), f.principal, core.Input{Name: name, Type: rego.Notification, Body: "package infraweave\n" + rules})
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
