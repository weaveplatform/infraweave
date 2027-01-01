package calling_test

import (
	"bytes"
	"context"
	"crypto/fips140"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/egress"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	errStop = errors.New("stop")
	now     = time.Date(2026, 5, 4, 3, 2, 1, 500, time.UTC)
)

// received is one request as the receiver got it.
type received struct {
	method string
	header http.Header
	body   string
}

// world is an account with one webhook, a policy that sends to it and the
// receiver behind it.
type world struct {
	webhooks.Store
	stacksapi.Stacks
	registryapi.Modules
	runsapi.CheckFacts
	accessapi.Spaces

	t         *testing.T
	account   kernel.AccountID
	policy    policyapi.PolicyIdentity
	tree      []accessapi.SpaceNode
	endpoint  calling.Endpoint
	missing   bool
	forbidden bool
	sha1      bool
	transport http.RoundTripper
	timeout   time.Duration
	maxBody   int64
	fail      string
	log       bytes.Buffer

	mu       sync.Mutex
	requests []received
	answer   http.HandlerFunc

	attempts []calling.Attempt
	kept     map[string]string
	live     []string
	deleted  []string
	failures int
	reported []internalerror.Document
	spaces   []string

	run    runsapi.CheckRun
	noRun  bool
	stack  stacksapi.Stack
	module registryapi.Module
}

func secret(text string) *crypt.Value {
	v := crypt.NewValue([]byte(text))
	return &v
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, account: kernel.NewAccountID(), kept: map[string]string{}, sha1: !fips140.Enforced(), timeout: 5 * time.Second, maxBody: 5 << 20}
	w.answer = func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusNoContent) }
	receiver := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.requests = append(w.requests, received{r.Method, r.Header, string(body)})
		answer := w.answer
		w.mu.Unlock()
		answer(rw, r)
	}))
	t.Cleanup(receiver.Close)
	child := kernel.NewULID()
	w.tree = []accessapi.SpaceNode{
		{ID: w.account.ULID, Slug: "acme"},
		{ID: child, Slug: "team", Parent: w.account.ULID, Inherit: true},
		{ID: kernel.NewULID(), Slug: "sibling", Parent: w.account.ULID, Inherit: true},
	}
	w.policy = policyapi.PolicyIdentity{ID: kernel.NewULID(), Space: child}
	w.endpoint = calling.Endpoint{
		ID: kernel.NewULID(), Account: w.account, Space: w.account.ULID, Slug: "pager", URL: receiver.URL + "/hook", Enabled: true,
	}
	return w
}

func (w *world) at(step string) error {
	if w.fail == step {
		return errStop
	}
	return nil
}

func (w *world) NamedEndpoint(_ context.Context, account kernel.AccountID, slug string) (calling.Endpoint, error) {
	if w.missing || account != w.account || slug != w.endpoint.Slug {
		return calling.Endpoint{}, fmt.Errorf("%w: %q", webhooks.ErrNotFound, slug)
	}
	return w.endpoint, w.at("endpoint")
}

func (w *world) Attempts(_ context.Context, _ kernel.AccountID, delivery kernel.ULID) (int, error) {
	n := 0
	for _, a := range w.attempts {
		if a.Delivery == delivery {
			n++
		}
	}
	return n, w.at("attempts")
}

func (w *world) RecordAttempt(_ context.Context, a calling.Attempt) error {
	w.attempts = append(w.attempts, a)
	return w.at("record")
}

func (w *world) CountFailure(context.Context, kernel.AccountID, kernel.ULID) (int, error) {
	w.failures++
	return w.failures, w.at("count")
}

func (w *world) ClearFailures(context.Context, kernel.AccountID, kernel.ULID) error {
	w.failures = 0
	return w.at("clear")
}

func (w *world) SwitchOff(context.Context, kernel.AccountID, kernel.ULID, time.Time) (bool, error) {
	was := w.endpoint.Enabled
	w.endpoint.Enabled = false
	return was, w.at("switch off")
}

func (w *world) PutSealed(_ context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error) {
	body, err := io.ReadAll(r)
	if err != nil || int64(len(body)) != size || store != objectstore.Deliveries {
		w.t.Errorf("stored %d bytes declared as %d in %s: %v", len(body), size, store, err)
	}
	if err := w.at("put"); err != nil {
		return objectstore.Object{}, err
	}
	w.kept[key] = string(body)
	return objectstore.Object{}, nil
}

func (w *world) Commit(_ context.Context, _ objectstore.Name, key string) error {
	w.live = append(w.live, key)
	return w.at("commit")
}

func (w *world) Open(_ context.Context, _ objectstore.Name, key string) (io.ReadCloser, error) {
	body, ok := w.kept[key]
	if !ok {
		return nil, objectstore.ErrNotFound
	}
	return io.NopCloser(strings.NewReader(body)), w.at("open")
}

func (w *world) Delete(_ context.Context, _ objectstore.Name, key string) error {
	w.deleted = append(w.deleted, key)
	return w.at("delete")
}

func (w *world) Identities(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]policyapi.PolicyIdentity, error) {
	return map[kernel.ULID]policyapi.PolicyIdentity{w.policy.ID: w.policy}, w.at("policy")
}

func (w *world) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	w.reported, w.spaces = append(w.reported, doc), append(w.spaces, ev.Space)
	return ev, w.at("report")
}

type slugs struct{ w *world }

func (s slugs) Slug(context.Context, kernel.AccountID) (string, error) {
	return "acme", s.w.at("account")
}

type tree struct {
	accessapi.Spaces
	w *world
}

func (s tree) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return s.w.tree, s.w.at("tree")
}

type runs struct {
	runsapi.CheckFacts
	w *world
}

func (r runs) Run(context.Context, kernel.AccountID, kernel.ULID) (runsapi.CheckRun, error) {
	if r.w.noRun {
		return runsapi.CheckRun{}, runsapi.ErrCheckRunNotFound
	}
	return r.w.run, r.w.at("run")
}

type stacks struct {
	stacksapi.Stacks
	w *world
}

func (s stacks) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	if s.w.stack.ID.IsZero() {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return s.w.stack, s.w.at("stack")
}

func (s stacks) Labels(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]string, error) {
	return map[kernel.ULID][]string{ids[0]: {"current"}}, s.w.at("labels")
}

type modules struct {
	registryapi.Modules
	w *world
}

func (m modules) Get(context.Context, kernel.AccountID, kernel.ULID) (registryapi.Module, error) {
	if m.w.module.ID.IsZero() {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	return m.w.module, m.w.at("module")
}

func (w *world) sink() *calling.Service {
	transport := w.transport
	if transport == nil {
		transport = &http.Transport{DisableCompression: true, DisableKeepAlives: true}
	}
	return calling.New(calling.Deps{
		Store: w, Bodies: w, Transport: transport, Policies: w, Spaces: tree{w: w}, Accounts: slugs{w}, Stacks: stacks{w: w}, Modules: modules{w: w},
		Runs: runs{w: w}, Events: w, Allowed: func(context.Context, kernel.AccountID) (bool, error) { return !w.forbidden, w.at("allowed") },
		Atomic: func(ctx context.Context, f func(context.Context) error) error {
			return errors.Join(w.at("atomic"), f(ctx))
		},
		SHA1: w.sha1, Timeout: w.timeout, MaxBody: w.maxBody, Version: "1.2.3", Now: func() time.Time { return now },
		Log: slog.New(slog.NewTextHandler(&w.log, nil)),
	})
}

// message is a delivery of a rule to the pager.
func (w *world) message(rule string) port.Message {
	return port.Message{
		Delivery: port.Delivery{
			Key:    port.Key{Account: w.account.ULID, EventID: kernel.NewULID(), Sink: "webhook", Target: w.policy.ID.String() + "/pager"},
			Policy: w.policy.ID, Rule: json.RawMessage(rule), State: port.Enqueued,
		},
		Occurrence: port.Occurrence{
			Event: outbox.Event{Kind: internalerror.Kind, OccurredAt: now},
			Input: json.RawMessage(`{"account":{"name":"acme"},"internal_error":{"error":"It failed.","message":"HTTP 500","severity":"ERROR"}}`),
		},
	}
}

// deliver sends m and, as the sender does at a delivery's end, runs what
// the sink remembers.
func (w *world) deliver(m port.Message) error {
	w.t.Helper()
	remember, err := w.sink().Deliver(w.t.Context(), m)
	if remember != nil {
		if err := remember(w.t.Context()); err != nil {
			w.t.Fatalf("remember: %v", err)
		}
	}
	return err
}

func (w *world) statuses(codes ...int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answer = func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		code := codes[0]
		if len(codes) > 1 {
			codes = codes[1:]
		}
		rw.WriteHeader(code)
	}
}

const pager = `{"endpoint_id":"pager"}`

// TestUnitSignature is GitHub's published example of a signature.
//
// ref: https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries
func TestUnitSignature(t *testing.T) {
	const want = "sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17"
	if got := calling.Signature([]byte("It's a Secret to Everybody"), []byte("Hello, World!")); got != want {
		t.Errorf("signed %s, want %s", got, want)
	}
	w := newWorld(t)
	w.endpoint.Secret = secret("It's a Secret to Everybody")
	if err := w.deliver(w.message(`{"endpoint_id":"pager","payload":{"text":"Hello, World!"}}`)); err != nil {
		t.Fatal(err)
	}
	got := w.requests[0]
	if got.body != `{"text":"Hello, World!"}` || got.header.Get("X-Signature-256") != calling.Signature([]byte("It's a Secret to Everybody"), []byte(got.body)) {
		t.Errorf("the signature %q is not of the body %s", got.header.Get("X-Signature-256"), got.body)
	}
	if want := map[bool]string{false: "sha1=91c6abd0a69582b2f00160bea345196454de665b"}[fips140.Enforced()]; got.header.Get("X-Signature") != want {
		t.Errorf("X-Signature is %q", got.header.Get("X-Signature"))
	}
	w.sha1 = false
	if err := w.deliver(w.message(pager)); err != nil {
		t.Fatal(err)
	}
	if got := w.requests[1].header; got.Get("X-Signature-256") == "" || len(got.Values("X-Signature")) != 0 {
		t.Errorf("without SHA-1 it signs with %v", got)
	}
	w.sha1, w.endpoint.Secret = !fips140.Enforced(), nil
	if err := w.deliver(w.message(`{"endpoint_id":"pager","headers":{"X-Signature-256":"sha256=forged","x-signature":"sha1=forged"}}`)); err != nil {
		t.Fatal(err)
	}
	if got := w.requests[2].header; len(got.Values("X-Signature-256")) != 0 || len(got.Values("X-Signature")) != 0 {
		t.Errorf("without a secret it signs with %v", got)
	}
}

// TestUnitAShortSecretSendsNothingUnderFIPS has a secret from before the
// process enforced FIPS 140-3, whose HMAC takes no key under 112 bits.
func TestUnitAShortSecretSendsNothingUnderFIPS(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Secret = secret("short")
	err := w.deliver(w.message(pager))
	if !fips140.Enforced() {
		if err != nil || len(w.requests) != 1 {
			t.Errorf("sent %d, %v", len(w.requests), err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), "signing secret") || len(w.requests) != 0 {
		t.Errorf("sent %d, %v", len(w.requests), err)
	}
}

func TestUnitHeaderPrecedence(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Secret = secret("signing-secret")
	w.endpoint.Headers = []webhooks.Header{
		{Name: "Authorization", Value: *secret("Bearer the-token")},
		{Name: "X-Both", Value: *secret("upper")},
		{Name: "x-both", Value: *secret("lower")},
		{Name: "x-infraweave-event", Value: *secret("forged-by-header")},
		{Name: "user-agent", Value: *secret("secret-agent")},
	}
	m := w.message(`{"endpoint_id":"pager","headers":{"authorization":"rule","X-BOTH":"rule","X-Signature-256":"rule","X-Infraweave-Delivery":"rule","X-Rule":"rule",
		"Content-Type":"text/plain","User-Agent":"rule","Content-Length":"3","Transfer-Encoding":"chunked","Host":"other.example.com"}}`)
	if err := w.deliver(m); err != nil {
		t.Fatal(err)
	}
	got := w.requests[0].header
	for name, want := range map[string][]string{
		"Authorization": {"Bearer the-token"}, "X-Rule": {"rule"}, "Content-Type": {"text/plain"}, "User-Agent": {"secret-agent"},
		"X-Infraweave-Delivery": {m.DeliveryID().String()}, "X-Infraweave-Event": {"internal_error"},
		"X-Signature-256": {calling.Signature([]byte("signing-secret"), []byte(w.requests[0].body))},
	} {
		if !slices.Equal(got.Values(name), want) {
			t.Errorf("%s is %q, want %q", name, got.Values(name), want)
		}
	}
	if both := got.Values("X-Both"); len(both) != 2 || !slices.Contains(both, "upper") || !slices.Contains(both, "lower") {
		t.Errorf("X-Both is %q", both)
	}
	w.endpoint.Headers = nil
	if err := w.deliver(w.message(pager)); err != nil {
		t.Fatal(err)
	}
	if got := w.requests[1].header; got.Get("Content-Type") != "application/json" || got.Get("User-Agent") != "infraweave-webhooks/1.2.3" {
		t.Errorf("the defaults are %v", got)
	}
}

func TestUnitRetrySchedule(t *testing.T) {
	for i, base := range []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute} {
		for jitter, want := range map[float64]time.Duration{0: base * 8 / 10, 0.5: base, 1: base * 12 / 10} {
			if got := calling.Delay(i+1, 0, jitter); got.Round(time.Millisecond) != want {
				t.Errorf("after attempt %d with jitter %v it waits %s, want %s", i+1, jitter, got, want)
			}
		}
	}
	if got := calling.Delay(1, 42*time.Second, 1); got != 42*time.Second {
		t.Errorf("a Retry-After of 42s waits %s", got)
	}
	if got := calling.Delay(1, time.Hour, 0); got != 5*time.Minute {
		t.Errorf("a Retry-After of an hour waits %s", got)
	}

	w := newWorld(t)
	w.endpoint.Retry = true
	w.statuses(500, 429, 503, 502)
	m := w.message(pager)
	for attempt := range 3 {
		if err := w.deliver(m); err == nil || !strings.HasPrefix(err.Error(), "snoozed for ") || w.failures != 0 {
			t.Fatalf("attempt %d: %v, %d failures", attempt+1, err, w.failures)
		}
	}
	if err := w.deliver(m); err == nil || err.Error() != "the endpoint answered HTTP 502 Bad Gateway" || w.failures != 1 {
		t.Errorf("the fourth attempt: %v, %d failures", err, w.failures)
	}
	if len(w.attempts) != 4 || w.attempts[0].Status != 500 || w.attempts[3].Status != 502 {
		t.Errorf("recorded %+v", w.attempts)
	}
	ids := map[string]bool{}
	for _, r := range w.requests {
		ids[r.header.Get("X-Infraweave-Delivery")] = true
	}
	if len(ids) != 1 || !ids[m.DeliveryID().String()] {
		t.Errorf("one delivery has the IDs %v", ids)
	}
	for _, code := range []int{301, 400, 404} {
		w := newWorld(t)
		w.endpoint.Retry = true
		w.statuses(code)
		if err := w.deliver(w.message(pager)); err == nil || strings.HasPrefix(err.Error(), "snoozed") || len(w.requests) != 1 || w.failures != 1 {
			t.Errorf("HTTP %d: %v after %d requests", code, err, len(w.requests))
		}
	}
	w = newWorld(t)
	w.statuses(500)
	if err := w.deliver(w.message(pager)); err == nil || err.Error() != "the endpoint answered HTTP 500 Internal Server Error" {
		t.Errorf("a webhook that does not retry: %v", err)
	}
}

func TestUnitRetryAfterIsHonouredOnlyWhereItMeansWaiting(t *testing.T) {
	for _, c := range []struct {
		code  int
		after string
		want  string
	}{
		{429, "42", "snoozed for 42s"},
		{503, now.Add(90 * time.Second).Format(http.TimeFormat), "snoozed for 1m29"},
		{503, "9999999999999999999", ""},
		{429, now.Add(-time.Hour).Format(http.TimeFormat), ""},
		{500, "42", ""},
	} {
		w := newWorld(t)
		w.endpoint.Retry = true
		w.answer = func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Retry-After", c.after)
			rw.WriteHeader(c.code)
		}
		err := w.deliver(w.message(pager))
		if err == nil || !strings.HasPrefix(err.Error(), "snoozed for "+strings.TrimPrefix(c.want, "snoozed for ")) || c.want == "" && err.Error() == "snoozed for 42s" {
			t.Errorf("HTTP %d with Retry-After %s: %v", c.code, c.after, err)
		}
	}
}

func TestUnitAutoDisable(t *testing.T) {
	w := newWorld(t)
	send := func(times int) {
		for range times {
			_ = w.deliver(w.message(pager))
		}
	}
	w.statuses(500)
	send(calling.Limit - 1)
	w.statuses(200)
	send(1)
	w.statuses(500)
	send(calling.Limit - 1)
	if !w.endpoint.Enabled || len(w.reported) != 0 {
		t.Fatalf("nine failures, a success and nine failures: on is %v, reported %+v", w.endpoint.Enabled, w.reported)
	}
	send(1)
	if w.endpoint.Enabled || len(w.reported) != 1 {
		t.Fatalf("ten failures in a row: on is %v, reported %+v", w.endpoint.Enabled, w.reported)
	}
	if got := w.reported[0]; got.Cause != internalerror.Delivery || !got.Cause.InboxOnly() || got.Severity != internalerror.Error || got.Code != "webhook.switched_off" ||
		!strings.Contains(got.Error, `"pager"`) || !strings.Contains(got.Message, "HTTP 500") || w.spaces[0] != w.endpoint.Space.String() {
		t.Errorf("reported %+v in %q", got, w.spaces)
	}
	before := len(w.requests)
	err := w.deliver(w.message(pager))
	if _, ok := errors.AsType[*port.Skip](err); !ok || len(w.requests) != before {
		t.Errorf("a switched-off webhook: %v, %d requests", err, len(w.requests)-before)
	}
}

func TestUnitWhatIsNotSentIsNoFailureOfTheEndpoint(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*world)
		rule   string
		want   string
		skip   bool
	}{
		"a webhook that is not there": {func(w *world) { w.missing = true }, pager, `there is no webhook "pager"`, false},
		"a sibling's webhook":         {func(w *world) { w.endpoint.Space = w.tree[2].ID }, pager, `there is no webhook "pager"`, false},
		"a policy that does not inherit": {
			func(w *world) { w.tree[1].Inherit = false }, pager, `there is no webhook "pager"`, false,
		},
		"a policy that is gone":    {func(w *world) { w.policy.ID = kernel.NewULID() }, pager, "deleted", true},
		"an account without them":  {func(w *world) { w.forbidden = true }, pager, "does not have webhooks", true},
		"a body that is too large": {func(w *world) { w.maxBody = 4 }, pager, "is over the limit of 4", false},
		"a method that is none":    {func(*world) {}, `{"endpoint_id":"pager","method":"P T"}`, `"P T" is not an HTTP method`, false},
		"a header that is none":    {func(*world) {}, `{"endpoint_id":"pager","headers":{"X Y":"1"}}`, `"X Y" is not the name of an HTTP header`, false},
		"a header with a line break": {
			func(*world) {}, `{"endpoint_id":"pager","headers":{"X-Y":"hidden\r\nZ: 1"}}`, `the value of the header "X-Y" holds a character`, false,
		},
		"a rule that is none": {func(*world) {}, `[]`, "decode the webhook rule", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			m := w.message(c.rule)
			c.change(w)
			err := w.deliver(m)
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "hidden") {
				t.Errorf("answered %v", err)
			}
			if _, ok := errors.AsType[*port.Skip](err); ok != c.skip {
				t.Errorf("skipped is %v", ok)
			}
			if len(w.requests) != 0 || len(w.attempts) != 0 || w.failures != 0 {
				t.Errorf("%d requests, %d attempts, %d failures", len(w.requests), len(w.attempts), w.failures)
			}
		})
	}
}

func TestUnitARuleChoosesTheMethodAndTheBody(t *testing.T) {
	w := newWorld(t)
	if err := errors.Join(
		w.deliver(w.message(`{"endpoint_id":"pager","method":"put","payload":["a",1.50]}`)),
		w.deliver(w.message(`{"endpoint_id":"pager","payload":null}`)),
	); err != nil {
		t.Fatal(err)
	}
	if got := w.requests[0]; got.method != http.MethodPut || got.body != `["a",1.50]` {
		t.Errorf("sent %s %s", got.method, got.body)
	}
	if got := w.requests[1]; got.method != http.MethodPost || got.body != `{"title":"It failed.","body":"HTTP 500","error":"It failed.","severity":"ERROR","account":"acme"}` {
		t.Errorf("sent %s %s", got.method, got.body)
	}
}

func TestUnitAFailureToConnectIsRecordedWithItsReason(t *testing.T) {
	w := newWorld(t)
	w.timeout = 20 * time.Millisecond
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w.answer = func(http.ResponseWriter, *http.Request) { <-release }
	if err := w.deliver(w.message(pager)); err == nil || err.Error() != "the endpoint did not answer within 20ms" {
		t.Errorf("a slow endpoint: %v", err)
	}
	w.endpoint.URL = "http://127.0.0.1:1/?token=query-token"
	w.timeout = 5 * time.Second
	err := w.deliver(w.message(pager))
	if err == nil || !strings.HasPrefix(err.Error(), "the request failed: ") || strings.Contains(err.Error(), "query-token") {
		t.Errorf("a refused connection: %v", err)
	}
	if got := w.attempts[1]; got.Status != 0 || got.Exchange.Error != err.Error() || w.failures != 2 {
		t.Errorf("recorded %+v, %d failures", got, w.failures)
	}
}

func TestUnitABlockedAddressIsNotTriedAgain(t *testing.T) {
	w := newWorld(t)
	guard, err := egress.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	w.transport, w.endpoint.Retry = guard.Transport(nil), true
	if err := w.deliver(w.message(pager)); err == nil || err.Error() != "the endpoint's address is blocked" || len(w.requests) != 0 || w.failures != 1 {
		t.Errorf("a blocked address: %v, %d requests, %d failures", err, len(w.requests), w.failures)
	}
}

func TestUnitNoSecretIsRecorded(t *testing.T) {
	const signing, token, odd = "signing-secret", "Bearer token-in-header", `quote"slash/é`
	w := newWorld(t)
	w.endpoint.Secret = secret(signing)
	w.endpoint.Headers = []webhooks.Header{{Name: "Authorization", Value: *secret(token)}, {Name: "X-Odd", Value: *secret(odd)}, {Name: "X-Empty", Value: *secret("")}}
	w.answer = func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("X-Echo", r.Header.Get("Authorization"))
		rw.Header().Set("X-Safe", "safe")
		escaped, _ := json.Marshal(odd)
		fmt.Fprintf(rw, `%s|token-in-header|%s|%s|%s`, r.Header.Get("Authorization"), escaped, `quote\"slash\/\u00e9`, signing)
	}
	if err := w.deliver(w.message(`{"endpoint_id":"pager","headers":{"X-Rule":"safe"},"payload":{"copied":"signing-secret"}}`)); err != nil {
		t.Fatal(err)
	}
	all, err := json.Marshal([]any{w.attempts, w.kept})
	if err != nil {
		t.Fatal(err)
	}
	text := string(all) + w.log.String() + fmt.Sprintf("%v%v", w.attempts, w.kept)
	for _, hidden := range []string{signing, "token-in-header", "quote"} {
		if strings.Contains(text, hidden) {
			t.Errorf("%q is recorded: %s", hidden, text)
		}
	}
	got := w.attempts[0]
	find := func(headers []calling.Header, name string) []string {
		for _, h := range headers {
			if h.Name == name {
				return h.Values
			}
		}
		return nil
	}
	for name, values := range map[string][]string{
		"[redacted]": find(got.Exchange.Request, "Authorization"), "safe": find(got.Exchange.Request, "X-Rule"),
	} {
		if !slices.Equal(values, []string{name}) {
			t.Errorf("a request header is recorded as %q, want %q", values, name)
		}
	}
	if echo := find(got.Exchange.Response, "X-Echo"); !slices.Equal(echo, []string{"[redacted]"}) || !slices.Equal(find(got.Exchange.Response, "X-Safe"), []string{"safe"}) {
		t.Errorf("the answer's headers are recorded as %+v", got.Exchange.Response)
	}
	request, response := calling.BodyKeys(got)
	slices.Sort(w.live)
	if w.kept[request] != `{"copied":"[redacted]"}` || !strings.HasPrefix(w.kept[response], "[redacted]|[redacted]|") || !slices.Equal(w.live, []string{request, response}) {
		t.Errorf("the bodies are kept as %v, live %v", w.kept, w.live)
	}
}

func TestUnitALongAnswerIsCutWithoutASecretsStart(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Secret = secret("signing-secret")
	w.answer = func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(rw, strings.Repeat("a", calling.MaxKept-5)+"signing-secret"+strings.Repeat("b", 100))
	}
	if err := w.deliver(w.message(pager)); err != nil {
		t.Fatal(err)
	}
	_, response := calling.BodyKeys(w.attempts[0])
	if got := w.kept[response]; strings.Contains(got, "signi") || !strings.HasSuffix(got, "a[redacted]"[:6]) || len(got) > calling.MaxKept {
		t.Errorf("kept %d bytes that end in %q", len(got), got[max(0, len(got)-20):])
	}
}

func TestUnitAnEncodedAnswerIsNotKept(t *testing.T) {
	w := newWorld(t)
	w.answer = func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Encoding", "gzip")
		_, _ = io.WriteString(rw, "not readable")
	}
	if err := w.deliver(w.message(pager)); err != nil || w.attempts[0].ResponseKept || len(w.kept) != 1 {
		t.Errorf("kept %v, %v", w.kept, err)
	}
}

func TestUnitADeliveryIsNotRepeatedBecauseItsBodiesAreLost(t *testing.T) {
	w := newWorld(t)
	w.fail = "put"
	if err := w.deliver(w.message(pager)); err != nil || len(w.attempts) != 1 || w.attempts[0].RequestKept || w.attempts[0].ResponseKept || len(w.live) != 0 {
		t.Errorf("recorded %+v, %v", w.attempts, err)
	}
	if !strings.Contains(w.log.String(), "stop") {
		t.Errorf("logged %q", w.log.String())
	}
}

// TestUnitAnInterruptedRequestIsNoFailure is a server that stops while it
// waits for the answer: another sends the delivery again.
func TestUnitAnInterruptedRequestIsNoFailure(t *testing.T) {
	w := newWorld(t)
	ctx, stop := context.WithCancel(t.Context())
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w.answer = func(http.ResponseWriter, *http.Request) { stop(); <-release }
	remember, err := w.sink().Deliver(ctx, w.message(pager))
	if !errors.Is(err, context.Canceled) || remember != nil || len(w.attempts) != 0 || w.failures != 0 {
		t.Errorf("answered %v, %d attempts, %d failures", err, len(w.attempts), w.failures)
	}
}

func TestUnitWhatFailsOnOurSideIsTriedAgain(t *testing.T) {
	for _, step := range []string{"allowed", "endpoint", "policy", "tree", "attempts", "atomic", "record"} {
		w := newWorld(t)
		w.fail, w.endpoint.Retry = step, true
		w.statuses(500)
		if remember, err := w.sink().Deliver(t.Context(), w.message(pager)); !errors.Is(err, errStop) || remember != nil {
			t.Errorf("%s: %v", step, err)
		}
	}
	for step, status := range map[string]int{"record": 500, "commit": 200, "clear": 200, "count": 500, "switch off": 500, "report": 500} {
		w := newWorld(t)
		w.fail, w.failures = step, calling.Limit-1
		w.statuses(status)
		remember, _ := w.sink().Deliver(t.Context(), w.message(pager))
		if err := remember(t.Context()); !errors.Is(err, errStop) {
			t.Errorf("%s: %v", step, err)
		}
	}
}

func TestUnitAWebhookSwitchedOffMeanwhileIsReportedOnce(t *testing.T) {
	w := newWorld(t)
	w.failures = calling.Limit - 1
	w.statuses(500)
	remember, _ := w.sink().Deliver(t.Context(), w.message(pager))
	w.endpoint.Enabled = false
	if err := remember(t.Context()); err != nil || len(w.reported) != 0 {
		t.Errorf("reported %+v, %v", w.reported, err)
	}
}

var _ policyapi.PolicyIdentities = (*world)(nil)

func (w *world) OwnedEndpoint(_ context.Context, account kernel.AccountID, id kernel.ULID) (calling.Endpoint, error) {
	if w.missing || account != w.account || id != w.endpoint.ID {
		return calling.Endpoint{}, webhooks.ErrNotFound
	}
	ep := w.endpoint
	ep.Space, ep.Slug = kernel.ULID{}, ""
	return ep, w.at("endpoint")
}

// changed is a delivery of a run's change of state to its stack's webhook.
func (w *world) changed(doc runsapi.Updated) port.Message {
	raw, err := json.Marshal(doc)
	if err != nil {
		w.t.Fatal(err)
	}
	return port.Message{
		Delivery: port.Delivery{Key: port.Key{Account: w.account.ULID, EventID: kernel.NewULID(), Sink: "webhook", Target: w.endpoint.ID.String()}, State: port.Enqueued},
		Occurrence: port.Occurrence{
			Event: outbox.Event{Account: w.account.ULID, Space: w.tree[2].ID.String(), Kind: runsapi.UpdatedKind, OccurredAt: now, Document: raw},
			Input: json.RawMessage(`{"run_updated":{"stack":{"labels":["ops"]}}}`),
		},
	}
}

func TestUnitAStacksWebhookIsCalledWithoutAPolicy(t *testing.T) {
	w := newWorld(t)
	w.endpoint.Secret = secret("a-signing-secret")
	doc := runsapi.Updated{State: kernel.RunStateReady, Stack: runsapi.UpdatedStack{ID: "infra", ULID: kernel.NewULID()}, Run: runsapi.UpdatedRun{ID: kernel.NewULID()}}
	if err := w.deliver(w.changed(doc)); err != nil {
		t.Fatal(err)
	}
	if got := w.requests[0]; !strings.Contains(got.body, `"state":"READY"`) || !strings.Contains(got.body, `"labels":["ops"]`) ||
		got.header.Get("X-Signature-256") != calling.Signature([]byte("a-signing-secret"), []byte(got.body)) {
		t.Errorf("it got %+v", got)
	}
	w.statuses(500)
	for range calling.Limit {
		_ = w.deliver(w.changed(doc))
	}
	doc.IsModule, doc.Stack.ID = true, "vpc"
	w.endpoint.Enabled = true
	for range calling.Limit {
		_ = w.deliver(w.changed(doc))
	}
	if len(w.reported) != 2 {
		t.Fatalf("reported %+v", w.reported)
	}
	for i, want := range []string{`A webhook of the stack "infra" was switched off.`, `A webhook of the module "vpc" was switched off.`} {
		got := w.reported[i]
		if got.Error != want || got.Component.ID != doc.Stack.ULID || !got.Cause.InboxOnly() || w.spaces[i] != w.tree[2].ID.String() {
			t.Errorf("reported %+v in %v, want %q", got, w.spaces, want)
		}
	}
}

func TestUnitAStacksWebhookThatIsNotCalled(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*world, *port.Message)
		skip   string
	}{
		"deleted":        {func(w *world, _ *port.Message) { w.missing = true }, "The webhook was deleted."},
		"switched off":   {func(w *world, _ *port.Message) { w.endpoint.Enabled = false }, "The webhook is switched off."},
		"no ID":          {func(_ *world, m *port.Message) { m.Target = "pager" }, ""},
		"no document":    {func(_ *world, m *port.Message) { m.Event.Document = json.RawMessage(`[]`) }, ""},
		"no store today": {func(w *world, _ *port.Message) { w.fail = "endpoint" }, ""},
	} {
		w := newWorld(t)
		m := w.changed(runsapi.Updated{})
		tc.change(w, &m)
		err := w.deliver(m)
		skip, skipped := errors.AsType[*port.Skip](err)
		if err == nil || skipped != (tc.skip != "") || (skipped && skip.Reason != tc.skip) || len(w.requests) != 0 || w.failures != 0 {
			t.Errorf("%s: %v, %d requests, %d failures", name, err, len(w.requests), w.failures)
		}
	}
}
