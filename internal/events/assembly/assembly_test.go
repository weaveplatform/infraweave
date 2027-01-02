package assembly

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

type feedback struct{ vcsapi.Feedback }

func (feedback) Kinds() []string { return []string{"run_updated"} }

func TestUnitDomainBindings(t *testing.T) {
	d, err := New(
		Deps{
			Feedback: feedback{},
			Settings: Defaults(),
			Usage:    DefaultUsage(),
			Inbox:    DefaultInbox(), Audit: DefaultAudit(),
			Webhooks: DefaultWebhooks(),
			Streams:  DefaultStreams(),
			Slack:    DefaultSlack(), Teams: DefaultTeams(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	box := outbox.New(nil, queue.New(nil), outbox.NewKinds())
	if err := d.Subscribe(box); err != nil {
		t.Fatal(err)
	}
	if err := d.Subscribe(box); !errors.Is(err, outbox.ErrConsumer) {
		t.Fatalf("duplicate subscription = %v", err)
	}
	tasks := d.Cron()
	if len(tasks) != 5 || tasks[4].Kind.Name != "audit.sweep" || tasks[4].Every != 5*time.Second || tasks[3].Kind != PruneAudit || tasks[3].Every != 24*time.Hour ||
		tasks[2].Kind != PruneInbox ||
		tasks[2].Every != time.Hour ||
		tasks[0].Kind != Prune ||
		tasks[0].Every != time.Hour ||
		tasks[1].Kind != AssessUsage ||
		tasks[1].Every != 24*time.Hour {
		t.Fatalf("periodic tasks %+v", tasks)
	}
	if s := Stream(); s.Name != "events" {
		t.Fatalf("stream %s", s.Name)
	}
	held := make([]string, 0, len(Held()))
	for _, h := range Held() {
		held = append(held, h.Entity+" "+h.Table+" "+strings.Join(h.Columns, ","))
	}
	if want := []string{
		"account event_deliveries account_id",
		"account routed_events account_id",
		"account worker_usage_assessments account_id",
		"account notifications account_id",
		"account webhooks account_id",
		"account webhook_secret_headers account_id",
		"account webhook_deliveries account_id",
		"account webhook_failure_counts account_id",
		"account audit_ship_cursors account_id",
		"account audit_trail_destinations account_id",
		"account audit_run_state_changes account_id",
		"account slack_app_config account_id",
		"account slack_oauth_states account_id",
		"account slack_integrations account_id",
		"account slack_messages account_id",
		"account stack_slack_subscriptions account_id",
		"account slack_requests account_id",
		"account teams_app_config account_id",
		"account teams_connect_codes account_id",
		"account teams_integrations account_id",
		"account teams_channels account_id",
		"account teams_messages account_id",
		"account teams_requests account_id",
		"account stack_teams_subscriptions account_id",
		"space webhooks account_id,space_id",
		"stack webhooks account_id,stack_id",
		"module webhooks account_id,module_id",
		"stack stack_slack_subscriptions account_id,stack_id",
		"module stack_slack_subscriptions account_id,module_id",
		"stack stack_teams_subscriptions account_id,stack_id",
		"module stack_teams_subscriptions account_id,module_id",
	}; !slices.Equal(held, want) {
		t.Fatalf("held %q, want %q", held, want)
	}
	if len(SealedColumns()) != 11 || len(d.Jobs()) != 5 {
		t.Fatalf("sealed %+v, jobs %+v", SealedColumns(), d.Jobs())
	}
}

var errMeter = errors.New("meter failed")

type brokenMeter struct{ metric.Meter }

func (brokenMeter) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, errMeter
}

func TestUnitDomainConstructionRefusals(t *testing.T) {
	if _, err := New(Deps{}); !errors.Is(err, ErrConfig) {
		t.Fatalf("missing retention = %v", err)
	}
	if _, err := New(
		Deps{
			Feedback: feedback{},
			Settings: Defaults(),
			Usage:    DefaultUsage(),
			Inbox:    DefaultInbox(), Audit: DefaultAudit(),
			Webhooks: DefaultWebhooks(),
			Streams:  DefaultStreams(),
			Slack:    DefaultSlack(), Teams: DefaultTeams(),
			Meter: brokenMeter{},
		},
	); !errors.Is(
		err,
		errMeter,
	) {
		t.Fatalf("metric refusal = %v", err)
	}
}

func TestUnitSettingsRetention(t *testing.T) {
	if got := Defaults().Retention; got != 7*24*time.Hour {
		t.Fatalf("retention %s", got)
	}
	for _, retention := range []time.Duration{0, -time.Hour} {
		if err := (Settings{Retention: retention}).Validate(); !errors.Is(err, ErrConfig) {
			t.Fatalf("retention %s: %v", retention, err)
		}
	}
}

func TestUnitSettingsWorkerUsage(t *testing.T) {
	if got := DefaultUsage(); got.Limit != 0 || got.Validate() != nil {
		t.Errorf("defaults %+v, %v", got, got.Validate())
	}
	for _, s := range []UsageSettings{{Limit: -1, Percentile: 95}, {Percentile: 0}, {Percentile: 101}} {
		if err := s.Validate(); !errors.Is(err, ErrConfig) {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

func TestUnitSettingsInbox(t *testing.T) {
	if got := DefaultInbox(); got.Retention != 336*time.Hour || got.Validate() != nil {
		t.Errorf("defaults %+v, %v", got, got.Validate())
	}
	if err := (InboxSettings{}).Validate(); !errors.Is(err, ErrConfig) {
		t.Errorf("no retention: %v", err)
	}
}

func TestUnitNoDomainServesNothing(t *testing.T) {
	if (*Domain)(nil).API() != (EventsAPI{}) {
		t.Error("a nil domain serves an inbox")
	}
}

func TestAccWebhooksOfTheDomain(t *testing.T) {
	w := newWorld(t)
	d := w.server(nil).domain
	var counted api.IntegrationsCount
	if err := d.Count(t.Context(), w.account, &counted); err != nil || counted.Webhooks != 0 {
		t.Errorf("counted %+v, %v", counted, err)
	}
	if _, err := d.WebhookSpaceOf()(t.Context(), w.account, "absent"); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("an absent webhook's space: %v", err)
	}
	if used, err := d.SpaceGuard().SpaceInUse(t.Context(), w.account, kernel.NewULID()); err != nil || used {
		t.Errorf("a space without webhooks is in use: %v, %v", used, err)
	}
}

// stackRoles answers a stack's bindings.
type stackRoles struct {
	accessapi.Bindings

	held []accessapi.RoleBinding
	err  error
}

func (r stackRoles) ByActor(_ context.Context, _ kernel.AccountID, actor string, _ kernel.ULID) ([]accessapi.RoleBinding, error) {
	if actor != accessapi.ActorStack {
		return nil, errMeter
	}
	return r.held, r.err
}

func TestUnitAStacksRolesAreNamedOnce(t *testing.T) {
	held := []accessapi.RoleBinding{{Role: "space-admin"}, {Role: "space-reader"}, {Role: "space-admin"}}
	got, err := rolesOf(stackRoles{held: held})(t.Context(), kernel.NewAccountID(), kernel.NewULID())
	if err != nil || !slices.Equal(got, []string{"space-admin", "space-reader"}) {
		t.Errorf("roles %v, %v", got, err)
	}
	if _, err := rolesOf(stackRoles{err: errMeter})(t.Context(), kernel.NewAccountID(), kernel.NewULID()); !errors.Is(err, errMeter) {
		t.Errorf("without the bindings: %v", err)
	}
}
