package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// deliveries holds the webhook receivers a scenario names.
type deliveries struct {
	w         *harness.World
	receivers map[string]*receiver
}

func registerDeliveries(sc *godog.ScenarioContext, w *harness.World) {
	s := &deliveries{w: w, receivers: map[string]*receiver{}}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, r := range s.receivers {
			_ = r.server.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, whose jobs are leased for (\d+) seconds$`, func(ctx context.Context, seconds string) error {
		w.Settings["queue"] = map[string]any{"lease": seconds + "s"}
		return w.TwoReplicas(ctx)
	})
	harness.ProcessOnly(sc, `^a webhook receiver "(\w+)"$`, func(ctx context.Context, name string) error {
		addr, err := ownAddress()
		if err != nil {
			return err
		}
		return s.open(ctx, name, addr)
	})
	harness.ProcessOnly(sc, `^a webhook receiver "(\w+)" on the loopback address$`, func(ctx context.Context, name string) error {
		return s.open(ctx, name, netip.AddrFrom4([4]byte{127, 0, 0, 1}))
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" repeats what it is sent with the status (\d+)$`, func(name string, status int) {
		s.receivers[name].answers(answer{status: status, repeat: true})
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" answers (\d+)$`, func(name string, status int) { s.receivers[name].answers(answer{status: status}) })
	harness.ProcessOnly(sc, `^the receiver "(\w+)" answers (\d+) with the Retry-After "(\d+)", then holds its answer, then answers (\d+)$`,
		func(name string, first int, after string, last int) {
			s.receivers[name].answers(answer{status: first, after: after}, answer{hold: true}, answer{status: last})
		})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" answers (\d+) (\d+) times with the Retry-After "(\d+)", then answers (\d+)$`,
		func(name string, first, times int, after string, last int) {
			s.receivers[name].answers(append(slices.Repeat([]answer{{status: first, after: after}}, times), answer{status: last})...)
		})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" is eventually sent the audit trail's "([\w.]+)" of the run "(\w+)" in the states "([A-Z,]+)"$`, s.runStates)
	harness.ProcessOnly(sc, `^an audit shipment of the account has eventually ended$`, func(ctx context.Context) error {
		var before int
		if err := w.Row(ctx, shipments, []any{harness.UUIDOf(harness.AccountAdmin.Account)}, &before); err != nil {
			return err
		}
		return deps.Eventually(ctx, "an audit shipment", func(ctx context.Context) (bool, error) {
			var now int
			err := w.Row(ctx, shipments, []any{harness.UUIDOf(harness.AccountAdmin.Account)}, &now)
			return now > before, err
		})
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" is eventually told, in this order, of "([^"]+)"$`, s.inOrder)
	registerCollected(sc, s)
	harness.ProcessOnly(sc, `^the receiver "(\w+)" eventually got (\d+) requests?$`, func(ctx context.Context, name string, want int) error {
		return deps.Eventually(ctx, "the receiver's requests", func(context.Context) (bool, error) { return len(s.receivers[name].requests()) == want, nil })
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" got (\d+) requests$`, func(name string, want int) error {
		if got := len(s.receivers[name].requests()); got != want {
			return fmt.Errorf("%w: it got %d requests", harness.ErrStep, got)
		}
		return nil
	})
	harness.ProcessOnly(sc, `^request (\d+) of the receiver "(\w+)" is a "([A-Z]+)" to "([^"]+)" signed with "([^"]+)"$`, s.signed)
	harness.ProcessOnly(sc, `^request (\d+) of the receiver "(\w+)" has the header "([^"]+)" '([^']*)'$`, s.header)
	harness.ProcessOnly(sc, `^the body of request (\d+) of the receiver "(\w+)" has ([\w.]+) '([^']*)'$`, s.body)
	harness.ProcessOnly(sc, `^the receiver "(\w+)" always answers (\d+) with the Retry-After "(\d+)"$`, func(name string, status int, after string) {
		s.receivers[name].answers(answer{status: status, after: after})
	})
	harness.ProcessOnly(sc, `^the receiver "(\w+)" is eventually told once each that the run "(\w+)" is "([A-Z,]+)"$`, s.told)
	harness.ProcessOnly(
		sc,
		`^the (\d+) deliveries to (webhook|pull_request)s are eventually skipped because "([^"]+)"$`,
		func(ctx context.Context, want int, sink, reason string) error {
			return deps.Eventually(ctx, "the skipped deliveries", func(ctx context.Context) (bool, error) {
				var skipped int
				err := w.Row(ctx, `SELECT count(*) FROM event_deliveries WHERE account_id = $1 AND sink = $2 AND state = 'skipped' AND reason = $3`,
					[]any{harness.UUIDOf(harness.AccountAdmin.Account), sink, reason}, &skipped)
				return skipped == want, err
			})
		},
	)
	harness.ProcessOnly(sc, `^no webhook with the ID "(\w+)" is kept$`, func(ctx context.Context, name string) error {
		var n int
		if err := w.Row(ctx, `SELECT count(*) FROM webhooks WHERE id = $1`, []any{harness.UUIDOf(w.IDs[name])}, &n); err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("%w: it is kept", harness.ErrStep)
		}
		return nil
	})
	harness.ProcessOnly(sc, `^every request of the receiver "(\w+)" has the same "([^"]+)"$`, s.same)
	harness.ProcessOnly(sc, `^the server sending to a webhook is killed$`, s.kill)
	harness.ProcessOnly(sc, `^the attempts recorded are "([^"]*)"$`, func(ctx context.Context, want string) error {
		return deps.Eventually(ctx, "the attempts recorded", func(ctx context.Context) (bool, error) {
			var got string
			err := w.Row(ctx, `SELECT coalesce(string_agg(status::text, ',' ORDER BY created_at DESC, id DESC), '') FROM webhook_deliveries WHERE account_id = $1`,
				[]any{harness.UUIDOf(harness.AccountAdmin.Account)}, &got)
			return got == want, err
		})
	})
	harness.ProcessOnly(sc, `^a webhook delivery eventually failed with '([^']+)'$`, func(ctx context.Context, reason string) error {
		return deps.Eventually(ctx, "a failed delivery", func(ctx context.Context) (bool, error) {
			var n int
			err := w.Row(ctx, `SELECT count(*) FROM event_deliveries WHERE account_id = $1 AND sink = 'webhook' AND state = 'failed' AND position($2 IN reason) > 0`,
				[]any{harness.UUIDOf(harness.AccountAdmin.Account), reason}, &n)
			return n > 0, err
		})
	})
	harness.ProcessOnly(sc, `^the account's inbox eventually holds (\d+) entry titled '([^']+)'$`, func(ctx context.Context, want int, title string) error {
		return deps.Eventually(ctx, "the inbox entry", func(ctx context.Context) (bool, error) {
			var n int
			err := w.Row(ctx, `SELECT count(*) FROM notifications WHERE account_id = $1 AND title = $2`, []any{harness.UUIDOf(harness.AccountAdmin.Account), title}, &n)
			return n == want, err
		})
	})
	sc.Step(
		`^token "(\w+)" eventually reads (\d+) deliveries of the audit webhook, newest first with the statuses "([^"]*)", through ([AB])$`,
		func(ctx context.Context, token string, want int, statuses, replica string) error {
			return s.list(ctx, token, want, "audit-trail/webhook", statuses, replica)
		},
	)
	sc.Step(
		`^token "(\w+)" eventually reads (\d+) deliver(?:y|ies) of the webhook "([\w-]+)", newest first with the statuses "([^"]*)", through ([AB])$`,
		func(ctx context.Context, token string, want int, slug, statuses, replica string) error {
			return s.list(ctx, token, want, "named-webhooks-integrations/"+slug, statuses, replica)
		},
	)
	sc.Step(
		`^token "(\w+)" eventually reads (\d+) deliveries of the webhook "(\w+)" of "([\w-]+)", newest first with the statuses "([^"]*)", through ([AB])$`,
		func(ctx context.Context, token string, want int, name, owner, statuses, replica string) error {
			return s.list(ctx, token, want, "stacks/"+owner+"/webhooks-integrations/"+w.IDs[name], statuses, replica)
		},
	)
	sc.Step(`^token "(\w+)" eventually reads that the webhook "([\w-]+)" is switched off through ([AB])$`, func(ctx context.Context, token, slug, replica string) error {
		return deps.Eventually(ctx, "the webhook to be off", func(ctx context.Context) (bool, error) {
			hook := api.NamedWebhooksIntegration{Enabled: true}
			err := read(ctx, w, token, replica, "/api/v1/named-webhooks-integrations/"+slug, &hook)
			return !hook.Enabled, err
		})
	})
	sc.Step(`^the delivery answered has the (request|response) header "([^"]+)" "([^"]+)"$`, s.kept)
	sc.Step(`^the delivery answered has no answer because "([^"]+)"$`, func(why string) error {
		d, err := s.last()
		if err == nil && (d.ResponseError == nil || *d.ResponseError != why) {
			err = fmt.Errorf("%w: the delivery is %+v", harness.ErrStep, d)
		}
		return err
	})
	sc.Step(`^the delivery answered has bodies that hold "([^"]+)"$`, func(text string) error {
		d, err := s.last()
		if text = w.Resolve(text); err == nil && (!strings.Contains(d.RequestBody, text) || !strings.Contains(d.ResponseBody, text)) {
			err = fmt.Errorf("%w: the bodies are %q and %q", harness.ErrStep, d.RequestBody, d.ResponseBody)
		}
		return err
	})
}

func (s *deliveries) open(ctx context.Context, name string, addr netip.Addr) error {
	r, err := listen(ctx, addr)
	if err != nil {
		return err
	}
	s.receivers[name], s.w.IDs[name] = r, r.url
	return nil
}

func (s *deliveries) signed(n int, name, method, path, secret string) error {
	r, err := s.receivers[name].request(n)
	if err != nil {
		return err
	}
	if r.method != method || r.path != path || !r.verified(secret) {
		return fmt.Errorf("%w: it is a %s to %s signed %q", harness.ErrStep, r.method, r.path, r.header.Get("X-Signature-256"))
	}
	return nil
}

func (s *deliveries) header(n int, name, header, want string) error {
	r, err := s.receivers[name].request(n)
	if err != nil {
		return err
	}
	got, err := json.Marshal(r.header.Values(header))
	if err == nil && string(got) != want {
		err = fmt.Errorf("%w: the header is %s", harness.ErrStep, got)
	}
	return err
}

func (s *deliveries) body(n int, name, path, want string) error {
	r, err := s.receivers[name].request(n)
	if err != nil {
		return err
	}
	got, err := member(r.body, path)
	if err == nil && got != s.w.Resolve(want) {
		err = fmt.Errorf("%w: it is %s in %s", harness.ErrStep, got, r.body)
	}
	return err
}

// told waits until the receiver got one request for each of states of run,
// in any order: each is a delivery of its own.
func (s *deliveries) told(ctx context.Context, name, run, states string) error {
	var got []string
	if err := deps.Eventually(ctx, "the run's states at the receiver", func(context.Context) (bool, error) {
		got = got[:0]
		for _, r := range s.receivers[name].requests() {
			var body struct {
				State string `json:"state"`
				Run   struct {
					ID string `json:"id"`
				} `json:"run"`
			}
			if err := json.Unmarshal(r.body, &body); err != nil {
				return false, fmt.Errorf("%w: decode %q: %w", deps.ErrPermanent, r.body, err)
			}
			if body.Run.ID == s.w.IDs[run] {
				got = append(got, body.State)
			}
		}
		slices.Sort(got)
		return strings.Join(got, ",") == states, nil
	}); err != nil {
		return fmt.Errorf("%w; it was told %v", err, got)
	}
	return nil
}

// shipments counts an account's shipments that ended.
const shipments = `SELECT count(*) FROM jobs WHERE kind = 'audit.ship' AND account_id = $1 AND state = 'succeeded'`

// runStates waits until the receiver got one entry of action for each of
// states of run, in any order.
func (s *deliveries) runStates(ctx context.Context, name, action, run, states string) error {
	var got []string
	if err := deps.Eventually(ctx, "the run's states at the receiver", func(context.Context) (bool, error) {
		got = got[:0]
		for _, r := range s.receivers[name].requests() {
			var body struct {
				Action string `json:"action"`
				Data   struct {
					State string `json:"state"`
					Run   struct {
						ID string `json:"id"`
					} `json:"run"`
				} `json:"data"`
			}
			if err := json.Unmarshal(r.body, &body); err != nil {
				return false, fmt.Errorf("%w: decode %q: %w", deps.ErrPermanent, r.body, err)
			}
			if body.Action == action && body.Data.Run.ID == s.w.IDs[run] {
				got = append(got, body.Data.State)
			}
		}
		slices.Sort(got)
		return strings.Join(got, ",") == states, nil
	}); err != nil {
		return fmt.Errorf("%w; it was told of %v", err, got)
	}
	return nil
}

// inOrder waits until the audit entries the receiver got are actions. An
// entry sent again right after itself counts once, and one sent again later
// counts again.
func (s *deliveries) inOrder(ctx context.Context, name, actions string) error {
	var got []string
	if err := deps.Eventually(ctx, "the audit entries at the receiver", func(context.Context) (bool, error) {
		got = got[:0]
		last := ""
		for _, r := range s.receivers[name].requests() {
			var body struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(r.body, &body); err != nil {
				return false, fmt.Errorf("%w: decode %q: %w", deps.ErrPermanent, r.body, err)
			}
			if id := r.header.Get("X-Infraweave-Delivery"); id != last {
				got, last = append(got, body.Action), id
			}
		}
		return strings.Join(got, ",") == actions, nil
	}); err != nil {
		return fmt.Errorf("%w; it was told of %v", err, got)
	}
	return nil
}

func (s *deliveries) same(name, header string) error {
	seen := map[string]bool{}
	for _, r := range s.receivers[name].requests() {
		seen[r.header.Get(header)] = true
	}
	if len(seen) != 1 || seen[""] {
		return fmt.Errorf("%w: the requests have the values %v", harness.ErrStep, seen)
	}
	return nil
}

// kill ends, without a chance to hand its job back, the server whose worker
// is sending; a worker names itself host:pid on the job.
func (s *deliveries) kill(ctx context.Context) error {
	var owner string
	if err := s.w.Row(ctx, `SELECT coalesce(max(lease_owner), '') FROM jobs WHERE kind IN ('events.deliver', 'audit.ship') AND state = 'running'`, nil, &owner); err != nil {
		return err
	}
	pid, err := strconv.Atoi(owner[strings.LastIndex(owner, ":")+1:])
	if err != nil {
		return fmt.Errorf("%w: the delivery's owner is %q", harness.ErrStep, owner)
	}
	i := slices.IndexFunc(s.w.Servers, func(srv *harness.Server) bool { return srv.Pid() == pid })
	if i < 0 {
		return fmt.Errorf("%w: no server has the process ID %d", harness.ErrStep, pid)
	}
	return s.w.Servers[i].Signal(os.Kill)
}

func (s *deliveries) list(ctx context.Context, token string, want int, webhook, statuses, replica string) error {
	var last api.WebhookDeliveries
	if err := deps.Eventually(ctx, "the webhook's deliveries", func(ctx context.Context) (bool, error) {
		answer, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/"+webhook+"/deliveries", nil)
		if err != nil {
			return false, fmt.Errorf("%w: %w", deps.ErrPermanent, err)
		}
		if err := json.Unmarshal(answer.Body, &last); err != nil {
			return false, fmt.Errorf("decode the deliveries: %w", err)
		}
		got := make([]string, 0, len(last.Nodes))
		for _, n := range last.Nodes {
			got = append(got, strconv.Itoa(int(n.Status)))
		}
		return len(got) == want && strings.Join(got, ",") == statuses, nil
	}); err != nil {
		return fmt.Errorf("%w; the last answer was %+v", err, last)
	}
	if want > 0 {
		s.w.IDs["delivery"] = last.Nodes[0].Id
	}
	return nil
}

func (s *deliveries) last() (api.WebhookDeliveryDetails, error) {
	var out api.WebhookDeliveryDetails
	if err := json.Unmarshal(s.w.Last().Body, &out); err != nil {
		return out, fmt.Errorf("decode the delivery: %w", err)
	}
	return out, nil
}

func (s *deliveries) kept(side, name, want string) error {
	d, err := s.last()
	if err != nil {
		return err
	}
	headers := d.RequestHeaders
	if side == "response" {
		headers = d.ResponseHeaders
	}
	for _, h := range headers {
		if h.Name == name && slices.Equal(h.Values, []string{want}) {
			return nil
		}
	}
	return fmt.Errorf("%w: the headers are %+v", harness.ErrStep, headers)
}
