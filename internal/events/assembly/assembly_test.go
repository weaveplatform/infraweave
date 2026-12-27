package assembly

import (
	"errors"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

type feedback struct{ vcsapi.Feedback }

func (feedback) Kinds() []string { return []string{"run_updated"} }

func TestUnitDomainBindings(t *testing.T) {
	d, err := New(Deps{Feedback: feedback{}, Settings: Defaults(), Usage: DefaultUsage(), Inbox: DefaultInbox()})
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
	if len(tasks) != 3 || tasks[2].Kind != PruneInbox || tasks[2].Every != time.Hour || tasks[0].Kind != Prune || tasks[0].Every != time.Hour || tasks[1].Kind != AssessUsage ||
		tasks[1].Every != 24*time.Hour {
		t.Fatalf("periodic tasks %+v", tasks)
	}
	if s := Stream(); s.Name != "events" {
		t.Fatalf("stream %s", s.Name)
	}
	tables := make([]string, 0, len(Held()))
	for _, held := range Held() {
		tables = append(tables, held.Table)
		if held.Entity != "account" || len(held.Columns) != 1 || held.Columns[0] != "account_id" {
			t.Fatalf("held %+v", held)
		}
	}
	if want := []string{"event_deliveries", "routed_events", "worker_usage_assessments", "notifications"}; !slices.Equal(tables, want) {
		t.Fatalf("held tables %q, want %q", tables, want)
	}
	if len(SealedColumns()) != 1 || len(d.Jobs()) != 1 {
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
	if _, err := New(Deps{Feedback: feedback{}, Settings: Defaults(), Usage: DefaultUsage(), Inbox: DefaultInbox(), Meter: brokenMeter{}}); !errors.Is(err, errMeter) {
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
