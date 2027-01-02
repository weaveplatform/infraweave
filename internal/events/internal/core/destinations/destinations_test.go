package destinations_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/destinations"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var (
	errDown = errors.New("away")
	now     = time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
	caller  = kernel.Principal{AccountID: kernel.NewAccountID(), ActorID: kernel.NewULID(), Source: "oidc", Identity: "octo"}
)

// fixture is an account's destinations, and the collector they all name.
// fail names the step that answers errDown, and did is what became of their
// places in the trail.
type fixture struct {
	*destinations.Service

	kept     map[kernel.ULID]destinations.Destination
	fail     string
	did      []string
	recorded []string
	reports  []internalerror.Document
	replies  []calling.Reply
	sent     []*collector.ExportLogsServiceRequest
	to       []calling.Endpoint
	onPost   func()
}

func newFixture() *fixture {
	f := &fixture{kept: map[kernel.ULID]destinations.Destination{}}
	f.Service = destinations.New(destinations.Deps{
		Store: f, Posts: f, Events: f, MaxAttempts: 4, Version: "1.2.3", Now: func() time.Time { return now },
		Atomic: func(ctx context.Context, run func(context.Context) error) error {
			return tx.Do(ctx, f, tx.Options{}, run)
		},
		Payloads: shipping.Payloads{
			Slug: func(context.Context, kernel.AccountID) (string, error) { return "acme", f.at("slug") },
			Roles: func(context.Context, kernel.AccountID, kernel.ULID) ([]string, error) {
				return []string{"space-admin"}, nil
			},
		},
	})
	return f
}

func (f *fixture) at(step string) error {
	if f.fail == step {
		return errDown
	}
	return nil
}

// trailTx takes the audit entries a change records.
type trailTx struct {
	pgx.Tx
	f *fixture
}

func (t trailTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	for _, a := range args {
		if action, ok := a.(string); ok && strings.HasPrefix(action, "audit_trail_destination.") {
			t.f.recorded = append(t.f.recorded, strings.TrimPrefix(action, "audit_trail_destination."))
		}
	}
	return pgconn.CommandTag{}, nil
}
func (trailTx) Commit(context.Context) error   { return nil }
func (trailTx) Rollback(context.Context) error { return nil }

func (f *fixture) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return trailTx{f: f}, nil }

func (f *fixture) Destinations(context.Context, kernel.AccountID) ([]destinations.Destination, error) {
	out := make([]destinations.Destination, 0, len(f.kept))
	for _, d := range f.kept {
		out = append(out, d)
	}
	return out, f.at("list")
}

func (f *fixture) Destination(_ context.Context, account kernel.AccountID, id kernel.ULID, lock webhooks.Lock) (destinations.Destination, error) {
	d, ok := f.kept[id]
	if !ok || d.Account != account {
		return d, destinations.ErrNotFound
	}
	if lock == webhooks.Update {
		return d, f.at("lock")
	}
	return d, f.at("read")
}

func (f *fixture) CreateDestination(_ context.Context, d destinations.Destination) error {
	f.kept[d.ID] = d
	return f.at("create")
}

func (f *fixture) WriteDestination(_ context.Context, d destinations.Destination) error {
	f.kept[d.ID] = d
	return f.at("write")
}

func (f *fixture) DeleteDestination(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	delete(f.kept, id)
	return f.at("delete")
}

func (f *fixture) Delivered(_ context.Context, _ kernel.AccountID, id kernel.ULID, at time.Time) error {
	d := f.kept[id]
	d.DeliveredAt, d.Rejections = &at, 0
	f.kept[id] = d
	return f.at("delivered")
}

func (f *fixture) StartLine(context.Context, shipping.Line) error {
	f.did = append(f.did, "start")
	return f.at("start")
}

func (f *fixture) HoldLine(_ context.Context, _ shipping.Line, held bool) error {
	f.did = append(f.did, map[bool]string{true: "hold", false: "go on"}[held])
	return f.at("hold")
}

func (f *fixture) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	f.reports = append(f.reports, doc)
	return ev, f.at("report")
}

func (f *fixture) Post(_ context.Context, ep calling.Endpoint, kind string, body []byte) calling.Reply {
	var in collector.ExportLogsServiceRequest
	if err := proto.Unmarshal(body, &in); err != nil || kind != "application/x-protobuf" {
		panic("not an OTLP request over protobuf")
	}
	f.sent, f.to = append(f.sent, &in), append(f.to, ep)
	if f.onPost != nil {
		f.onPost()
	}
	out := calling.Reply{Status: 200}
	if len(f.replies) > 0 {
		out, f.replies = f.replies[0], f.replies[1:]
	}
	out.Redact = func(text string) string { return strings.ReplaceAll(text, "hunter2", "[redacted]") }
	return out
}

func (f *fixture) records() []*logs.LogRecord {
	return f.sent[len(f.sent)-1].GetResourceLogs()[0].GetScopeLogs()[0].GetLogRecords()
}

func refusal(code int, kind, body string) calling.Reply {
	return calling.Reply{Status: code, Header: http.Header{"Content-Type": {kind}}, Body: []byte(body), Failure: errors.New("the endpoint answered HTTP " + http.StatusText(code))}
}

func header(name, value string) webhooks.Header {
	return webhooks.Header{Name: name, Value: crypt.NewValue([]byte(value))}
}

func ref[T any](v T) *T { return &v }

// created is a destination of f with the header x-key.
func (f *fixture) created(t *testing.T) destinations.Destination {
	t.Helper()
	d, err := f.Create(t.Context(), caller, destinations.Input{Endpoint: "https://otel.example.com/v1/logs", Headers: []webhooks.Header{header("X-Key", "one")}})
	if err != nil {
		t.Fatal(err)
	}
	f.did, f.recorded = nil, nil
	return d
}

func isInvalid(err error, pointers ...string) bool {
	invalid, ok := errors.AsType[*kernel.Invalid](err)
	if !ok {
		return false
	}
	var got []string
	for _, e := range invalid.Errors {
		got = append(got, e.Pointer)
	}
	return slices.Equal(got, pointers)
}

func TestUnitCreate(t *testing.T) {
	f := newFixture()
	d, err := f.Create(t.Context(), caller, destinations.Input{
		Endpoint: "https://otel.example.com/v1/logs", Headers: []webhooks.Header{header("X-Team", "ops"), header("X-Key", "one"), header("x-key", "two")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.BatchSize != 100 || !slices.Equal(d.HeaderNames, []string{"x-key", "x-team"}) || d.Paused != "" || !d.CreatedAt.Equal(now) {
		t.Errorf("created %+v", d)
	}
	if string(f.to[0].Headers[0].Value.Reveal()) != "two" || f.to[0].URL != d.Endpoint {
		t.Errorf("tried %+v", f.to[0])
	}
	if !slices.Equal(f.did, []string{"start"}) || !slices.Equal(f.recorded, []string{"create"}) {
		t.Errorf("did %v, recorded %v", f.did, f.recorded)
	}
	if got, err := f.List(t.Context(), caller.AccountID); err != nil || len(got) != 1 {
		t.Errorf("listed %+v, %v", got, err)
	}
	if got := f.records()[0]; got.GetAttributes()[1].GetKey() != "infraweave.audit.test" || !got.GetAttributes()[1].GetValue().GetBoolValue() {
		t.Errorf("the test event is %v", got)
	}
}

func TestUnitNothingInvalidIsCreated(t *testing.T) {
	f := newFixture()
	_, err := f.Create(t.Context(), caller, destinations.Input{
		Endpoint: "nowhere", BatchSize: ref(int32(0)), Headers: []webhooks.Header{header("X Y", "1"), header("Content-Type", "1")},
	})
	if !isInvalid(err, "/endpoint", "/batchSize", "/headers/entries/0/key", "/headers/entries/1/key") || len(f.sent) != 0 {
		t.Errorf("%v, sent %d", err, len(f.sent))
	}
	f.replies = []calling.Reply{refusal(401, "text/plain", "no hunter2")}
	_, err = f.Create(t.Context(), caller, destinations.Input{Endpoint: "https://otel.example.com"})
	if got, ok := errors.AsType[*webhooks.Unverified](err); !ok || got.Why != "HTTP 401: no [redacted]" || len(f.kept) != 0 || len(f.recorded) != 0 {
		t.Errorf("%v, kept %d", err, len(f.kept))
	}
	if _, err := f.Create(t.Context(), kernel.Principal{AccountID: caller.AccountID}, destinations.Input{Endpoint: "https://otel.example.com"}); err == nil {
		t.Error("nobody created a destination")
	}
}

func TestUnitUpdate(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	tried := len(f.sent)
	got, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{})
	if err != nil || got.Version != d.Version || len(f.recorded) != 0 {
		t.Errorf("an update of nothing makes %+v, %v", got, err)
	}
	if got, err = f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{BatchSize: ref(int32(5))}); err != nil || got.BatchSize != 5 || len(f.sent) != tried {
		t.Errorf("a new batch size makes %+v, %v", got, err)
	}
	// The same server, written another way.
	got, err = f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{Endpoint: ref("https://OTEL.example.com:443/logs")})
	if err != nil || got.Endpoint != "https://OTEL.example.com:443/logs" || len(f.sent) != tried+1 || !slices.Equal(got.HeaderNames, []string{"x-key"}) {
		t.Errorf("a new path makes %+v, %v", got, err)
	}
	for _, endpoint := range []string{"http://otel.example.com/logs", "https://otel.example.com:8443/logs", "https://other.example.com/logs"} {
		if _, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{Endpoint: &endpoint}); !isInvalid(err, "/setHeaders") {
			t.Errorf("x-key goes to %s: %v", endpoint, err)
		}
	}
	got, err = f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{
		Endpoint: ref("https://other.example.com"), Set: []webhooks.Header{header("X-Team", "ops"), header("X-Both", "1")}, Remove: []string{"X-KEY", "x-both"},
	})
	if err != nil || !slices.Equal(got.HeaderNames, []string{"x-both", "x-team"}) {
		t.Errorf("new headers make %+v, %v", got, err)
	}
	if _, err := f.Update(
		t.Context(),
		caller,
		d.ID,
		kernel.Expect{},
		destinations.Update{Endpoint: ref("nowhere"), BatchSize: ref(int32(1001)), Set: []webhooks.Header{header("Host", "a")}},
	); !isInvalid(
		err,
		"/batchSize",
		"/setHeaders/entries/0/key",
		"/endpoint",
	) {
		t.Errorf("an invalid update: %v", err)
	}
	if !slices.Equal(f.did, []string{"go on", "go on", "go on"}) || !slices.Equal(f.recorded, []string{"update", "update", "update"}) {
		t.Errorf("did %v, recorded %v", f.did, f.recorded)
	}
	f.replies = []calling.Reply{refusal(403, "text/plain", "")}
	if _, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{Remove: []string{"x-both"}}); err == nil || len(f.kept[d.ID].HeaderNames) != 2 {
		t.Errorf("headers the collector refuses are saved: %v", err)
	}
	f.onPost = func() {
		changed := f.kept[d.ID]
		changed.Version++
		f.kept[d.ID] = changed
	}
	if _, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{Remove: []string{"x-both"}}); !errors.Is(err, destinations.ErrChanged) {
		t.Errorf("a change meanwhile: %v", err)
	}
}

// TestUnitDestinationVersions refuses a write for a version the destination
// has moved past, before its collector is tried and after.
func TestUnitDestinationVersions(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	old, next := kernel.ExpectVersions(d.Version+7), destinations.Update{BatchSize: ref(int32(5))}
	tried := len(f.sent)
	if _, err := f.Update(t.Context(), caller, d.ID, old, next); !errors.Is(err, kernel.ErrStale) || len(f.sent) != tried {
		t.Errorf("an update of another version: %v, %d requests", err, len(f.sent)-tried)
	}
	if err := f.Delete(t.Context(), caller, d.ID, old); !errors.Is(err, kernel.ErrStale) || len(f.kept) != 1 {
		t.Errorf("a deletion of another version: %v", err)
	}
	f.onPost = func() {
		changed := f.kept[d.ID]
		changed.Version++
		f.kept[d.ID] = changed
	}
	moved := destinations.Update{Endpoint: ref(d.Endpoint + "/elsewhere")}
	if _, err := f.Update(t.Context(), caller, d.ID, kernel.ExpectVersions(d.Version), moved); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a change meanwhile: %v", err)
	}
}

func TestUnitPauseAndResume(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	for range 2 {
		got, err := f.Pause(t.Context(), caller, d.ID)
		if err != nil || got.Paused != destinations.Requested {
			t.Fatalf("paused %+v, %v", got, err)
		}
	}
	if got, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{BatchSize: ref(int32(5))}); err != nil || got.Paused != destinations.Requested {
		t.Errorf("an update makes %+v, %v", got, err)
	}
	for range 2 {
		if got, err := f.Resume(t.Context(), caller, d.ID); err != nil || got.Paused != "" {
			t.Fatalf("resumed %+v, %v", got, err)
		}
	}
	if !slices.Equal(f.did, []string{"hold", "start"}) || !slices.Equal(f.recorded, []string{"pause", "update", "resume"}) {
		t.Errorf("did %v, recorded %v", f.did, f.recorded)
	}
	// What infraweave paused goes on where it was, unless an admin pauses it
	// as well.
	f.did = nil
	stuck := f.kept[d.ID]
	stuck.Paused, stuck.PauseError, stuck.StateChangedAt = destinations.DeliveryFailing, &destinations.Failure{Message: "down"}, now.Add(-time.Hour)
	f.kept[d.ID] = stuck
	if got, err := f.Resume(t.Context(), caller, d.ID); err != nil || got.PauseError != nil || !got.StateChangedAt.Equal(now) {
		t.Errorf("resumed %+v, %v", got, err)
	}
	f.kept[d.ID] = stuck
	if got, err := f.Pause(
		t.Context(),
		caller,
		d.ID,
	); err != nil || got.Paused != destinations.Requested || got.PauseError != nil ||
		!got.StateChangedAt.Equal(stuck.StateChangedAt) {
		t.Errorf("paused %+v, %v", got, err)
	}
	if !slices.Equal(f.did, []string{"go on", "hold"}) {
		t.Errorf("did %v", f.did)
	}
}

func TestUnitTestChangesNothing(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	// A Status with the code 16 and a message.
	told := protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 16)
	told = protowire.AppendString(protowire.AppendTag(told, 2, protowire.BytesType), "the key is unknown")
	partial, err := proto.Marshal(
		&collector.ExportLogsServiceResponse{PartialSuccess: &collector.ExportLogsPartialSuccess{RejectedLogRecords: 1, ErrorMessage: "too old, hunter2"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	dropped, err := proto.Marshal(&collector.ExportLogsServiceResponse{PartialSuccess: &collector.ExportLogsPartialSuccess{RejectedLogRecords: 1}})
	if err != nil {
		t.Fatal(err)
	}
	const pb = "application/x-protobuf"
	ok := calling.Reply{Status: 200, Header: http.Header{"Content-Type": {pb}}}
	in := func(body []byte) calling.Reply { r := ok; r.Body = body; return r }
	for _, c := range []struct {
		reply  calling.Reply
		status int
		want   string
	}{
		{ok, 0, ""},
		{calling.Reply{Status: 204}, 0, ""},
		{refusal(401, pb, string(told)), 401, "the key is unknown"},
		{refusal(400, pb, string(told[:5])), 400, "the endpoint answered HTTP Bad Request"},
		{refusal(400, pb, "\xff"), 400, "the endpoint answered HTTP Bad Request"},
		{refusal(500, "application/json; charset=utf-8", ` {"error":"boom"} `), 500, `{"error":"boom"}`},
		{refusal(502, "", ""), 502, "the endpoint answered HTTP Bad Gateway"},
		{refusal(500, "", strings.Repeat("x", 3000)), 500, strings.Repeat("x", 1024) + "…"},
		{calling.Reply{Failure: errors.New("the address is blocked")}, 0, "the address is blocked"},
		{in(partial), 200, "too old, [redacted]"},
		{in(dropped), 200, "the collector rejected the record"},
	} {
		f.replies = []calling.Reply{c.reply}
		got, err := f.Test(t.Context(), caller, d.ID)
		if err != nil || (got == nil) != (c.want == "") || (got != nil && (got.Message != c.want || got.Status != c.status || !got.At.Equal(now))) {
			t.Errorf("the answer %+v is %+v, %v", c.reply, got, err)
		}
	}
	if got := f.kept[d.ID]; got.Version != d.Version || got.DeliveredAt != nil || len(f.did) != 0 || len(f.recorded) != 11 || f.recorded[0] != "test" {
		t.Errorf("a test makes %+v, did %v, recorded %v", got, f.did, f.recorded)
	}
}

func TestUnitDelete(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	other := caller
	other.AccountID = kernel.NewAccountID()
	if err := f.Delete(t.Context(), other, d.ID, kernel.Expect{}); !errors.Is(err, destinations.ErrNotFound) {
		t.Errorf("another account deletes it: %v", err)
	}
	if err := f.Delete(t.Context(), caller, d.ID, kernel.Expect{}); err != nil || len(f.kept) != 0 || !slices.Equal(f.recorded, []string{"delete"}) {
		t.Errorf("left %d, recorded %v, %v", len(f.kept), f.recorded, err)
	}
}

func TestUnitChangesReportWhatFails(t *testing.T) {
	type call func(*fixture, kernel.ULID) error
	create := func(f *fixture, _ kernel.ULID) error {
		_, err := f.Create(t.Context(), caller, destinations.Input{Endpoint: "https://otel.example.com"})
		return err
	}
	update := func(f *fixture, id kernel.ULID) error {
		_, err := f.Update(t.Context(), caller, id, kernel.Expect{}, destinations.Update{Remove: []string{"x-key"}})
		return err
	}
	pause := func(f *fixture, id kernel.ULID) error { _, err := f.Pause(t.Context(), caller, id); return err }
	remove := func(f *fixture, id kernel.ULID) error { return f.Delete(t.Context(), caller, id, kernel.Expect{}) }
	test := func(f *fixture, id kernel.ULID) error { _, err := f.Test(t.Context(), caller, id); return err }
	for _, c := range []struct {
		step string
		call call
	}{
		{"create", create},
		{"start", create},
		{"slug", create},
		{"read", update},
		{"slug", update},
		{"lock", update},
		{"write", update},
		{"hold", update},
		{"hold", pause},
		{"lock", remove},
		{"delete", remove},
		{"read", test},
		{"slug", test},
	} {
		f := newFixture()
		d := f.created(t)
		f.fail = c.step
		if err := c.call(f, d.ID); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", c.step, err)
		}
	}
}

func item(body string) shipping.Item {
	id := kernel.NewULID()
	return shipping.Item{ID: id, At: now, Entry: &kernel.AuditEntry{
		ID: id, Action: "stack.create", Operation: "stackCreate", Body: json.RawMessage(body), RemoteIP: "192.0.2.1",
		Actor: kernel.AuditActor{Username: "infraweave", Stack: kernel.NewULID()},
	}}
}

// open is the outlet of d, which a test expects to be active.
func (f *fixture) open(t *testing.T, d destinations.Destination) shipping.Outlet {
	t.Helper()
	out, err := f.Open(t.Context(), shipping.Line{Account: d.Account, Receiver: d.ID, Kind: shipping.ToDestination})
	if err != nil || out == nil {
		t.Fatalf("opened %v, %v", out, err)
	}
	return out
}

func TestUnitABatchIsOneRecordAnEntry(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	out := f.open(t, d)
	if out.Batch() != 100 || out.Runs() {
		t.Errorf("a batch of %d, with runs %t", out.Batch(), out.Runs())
	}
	items := []shipping.Item{item(`{"n":9007199254740993,"f":0.5,"huge":1e999,"on":true,"none":null,"list":["a<b"]}`), item(``)}
	res, err := out.Send(t.Context(), items)
	if err != nil || res.Failure != nil {
		t.Fatalf("sent %+v, %v", res, err)
	}
	if err := res.Record(t.Context()); err != nil || f.kept[d.ID].DeliveredAt == nil {
		t.Errorf("recorded %+v, %v", f.kept[d.ID], err)
	}
	batch := f.sent[len(f.sent)-1].GetResourceLogs()[0]
	if got := batch.GetResource().GetAttributes(); got[0].GetValue().GetStringValue() != "infraweave" || got[1].GetValue().GetStringValue() != "1.2.3" {
		t.Errorf("the resource is %v", got)
	}
	got := f.records()
	if len(got) != 2 || got[0].GetTimeUnixNano() != uint64(now.UnixNano()) || got[0].GetEventName() != "infraweave.audit_trail.entry" ||
		len(got[0].GetAttributes()) != 1 || got[0].GetAttributes()[0].GetValue().GetStringValue() != items[0].ID.String() {
		t.Fatalf("sent %v", got)
	}
	var body any
	raw, err := protojson.Marshal(got[0].GetBody())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	s := func(key, value string) string { return `{"key":"` + key + `","value":` + value + `}` }
	want := `{"kvlistValue":{"values":[` + strings.Join([]string{
		s("account", `{"stringValue":"acme"}`), s("action", `{"stringValue":"stack.create"}`), s("actor", `{"stringValue":"infraweave"}`),
		s("actor_roles", `{"arrayValue":{"values":[{"stringValue":"space-admin"}]}}`),
		s("context", `{"kvlistValue":{"values":[`+s("mutation", `{"stringValue":"stackCreate"}`)+`]}}`),
		s("data", `{"kvlistValue":{"values":[`+strings.Join([]string{
			s("f", `{"doubleValue":0.5}`), s("huge", `{"stringValue":"1e999"}`), s("list", `{"arrayValue":{"values":[{"stringValue":"a\u003cb"}]}}`),
			s("n", `{"intValue":"9007199254740993"}`), s("none", `{}`), s("on", `{"boolValue":true}`),
		}, ",")+`]}}`),
		s("remoteIP", `{"stringValue":"192.0.2.1"}`), s("timestamp", `{"intValue":"1777863721000"}`),
	}, ",") + `]}}`
	if string(raw) != want {
		t.Errorf("the body is\n%s\nwant\n%s", raw, want)
	}
	if _, err := out.Send(t.Context(), []shipping.Item{item(`{`)}); err == nil {
		t.Error("a body that is no JSON is sent")
	}
	f.fail = "slug"
	if _, err := out.Send(t.Context(), items); !errors.Is(err, errDown) {
		t.Errorf("without the account's name: %v", err)
	}
}

func TestUnitABatchTakenInPartIsNotSentAgain(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	body, err := proto.Marshal(&collector.ExportLogsServiceResponse{PartialSuccess: &collector.ExportLogsPartialSuccess{RejectedLogRecords: 1, ErrorMessage: "too old"}})
	if err != nil {
		t.Fatal(err)
	}
	f.replies = []calling.Reply{{Status: 200, Header: http.Header{"Content-Type": {"application/x-protobuf"}}, Body: body}}
	if res, err := f.open(t, d).Send(t.Context(), []shipping.Item{item(`{}`)}); err != nil || res.Failure != nil || res.Record == nil {
		t.Errorf("sent %+v, %v", res, err)
	}
}

// failures sends d's batch once for each code, and answers what followed the
// last.
func (f *fixture) failures(t *testing.T, d destinations.Destination, codes ...int) shipping.Next {
	t.Helper()
	next := shipping.Retry
	for i, code := range codes {
		out := f.open(t, d)
		f.replies = []calling.Reply{refusal(code, "", "no")}
		res, err := out.Send(t.Context(), []shipping.Item{item(`{}`)})
		if err != nil || res.Failure == nil {
			t.Fatalf("sent %+v, %v", res, err)
		}
		if next, err = out.Failed(t.Context(), nil, i+1, res); err != nil {
			t.Fatal(err)
		}
	}
	return next
}

func TestUnitACollectorThatKeepsFailingPausesItsDestination(t *testing.T) {
	for _, c := range []struct {
		codes []int
		next  shipping.Next
		why   destinations.Reason
	}{
		{[]int{401, 403}, shipping.Retry, ""},
		{[]int{401, 403, 400}, shipping.Stop, destinations.SettingsRejected},
		{[]int{401, 401, 500}, shipping.Retry, ""},
		{[]int{500, 500, 500}, shipping.Retry, ""},
		{[]int{500, 500, 500, 500}, shipping.Stop, destinations.DeliveryFailing},
		{[]int{401, 401, 500, 401}, shipping.Stop, destinations.DeliveryFailing},
	} {
		f := newFixture()
		d := f.created(t)
		next := f.failures(t, d, c.codes...)
		got := f.kept[d.ID]
		if next != c.next || got.Paused != c.why {
			t.Errorf("after %v it is %q and goes on with %d", c.codes, got.Paused, next)
		}
		if c.why == "" {
			continue
		}
		last := c.codes[len(c.codes)-1]
		if got.PauseError == nil || got.PauseError.Status != last || got.PauseError.Message != "no" || got.Version == d.Version || !slices.Equal(f.did, []string{"hold"}) {
			t.Errorf("after %v it is %+v, did %v", c.codes, got, f.did)
		}
		if len(f.reports) != 1 || f.reports[0].Cause != internalerror.Delivery || !strings.Contains(f.reports[0].Message, string(c.why)) {
			t.Errorf("after %v it reports %+v", c.codes, f.reports)
		}
		if out, err := f.Open(t.Context(), shipping.Line{Account: d.Account, Receiver: d.ID}); out != nil || err != nil {
			t.Errorf("a paused destination opens %v, %v", out, err)
		}
	}
}

func TestUnitAFailureDecidesNothingAboutAChangedDestination(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	out := f.open(t, d)
	failed := shipping.Result{Failure: &destinations.Failure{Status: 500, Message: "no"}}
	if _, err := f.Update(t.Context(), caller, d.ID, kernel.Expect{}, destinations.Update{BatchSize: ref(int32(5))}); err != nil {
		t.Fatal(err)
	}
	if next, err := out.Failed(t.Context(), nil, 99, failed); err != nil || next != shipping.Stop || f.kept[d.ID].Paused != "" {
		t.Errorf("goes on with %d, %v", next, err)
	}
	if err := f.Delete(t.Context(), caller, d.ID, kernel.Expect{}); err != nil {
		t.Fatal(err)
	}
	if next, err := out.Failed(t.Context(), nil, 99, failed); err != nil || next != shipping.Stop {
		t.Errorf("once deleted goes on with %d, %v", next, err)
	}
	if out, err := f.Open(t.Context(), shipping.Line{Account: d.Account, Receiver: d.ID}); out != nil || err != nil {
		t.Errorf("a deleted destination opens %v, %v", out, err)
	}
}

func TestUnitShippingReportsWhatFails(t *testing.T) {
	f := newFixture()
	d := f.created(t)
	out := f.open(t, d)
	failed := shipping.Result{Failure: &destinations.Failure{Status: 401, Message: "no"}}
	for _, c := range []struct {
		step     string
		attempts int
	}{{"lock", 1}, {"write", 1}, {"write", 9}, {"hold", 9}, {"report", 9}} {
		f.kept[d.ID], f.fail = d, c.step
		if _, err := out.Failed(t.Context(), nil, c.attempts, failed); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", c.step, err)
		}
	}
	f.kept[d.ID], f.fail = d, "read"
	if _, err := f.Open(t.Context(), shipping.Line{Account: d.Account, Receiver: d.ID}); !errors.Is(err, errDown) {
		t.Errorf("without a store: %v", err)
	}
	if destinations.New(destinations.Deps{}) == nil {
		t.Error("no service")
	}
}
