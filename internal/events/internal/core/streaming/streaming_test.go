package streaming_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/streaming"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

var errDown = errors.New("down")

// fixture is a server's streams over an account's events in memory.
type fixture struct {
	*streaming.Service
	t       *testing.T
	p       kernel.Principal
	space   kernel.ULID
	subject streaming.Subject

	mu       sync.Mutex
	events   []outbox.Placed
	matches  []outbox.Match
	log      []runsapi.LogStep
	access   error
	expires  time.Time
	hidden   kernel.ULID
	down     string
	counted  map[string]int
	outcomes []string
}

func newFixture(t *testing.T, edit func(*streaming.Settings)) *fixture {
	t.Helper()
	f := &fixture{
		t: t, p: kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), ActorID: kernel.NewULID()}, space: kernel.NewULID(),
		subject: streaming.Subject{Kind: streaming.Run, ID: kernel.NewULID()}, counted: map[string]int{},
	}
	settings := streaming.Settings{PerIdentity: 2, PerReplica: 3, Buffer: 1000, Retention: 24 * time.Hour}
	if edit != nil {
		edit(&settings)
	}
	f.Service = streaming.New(streaming.Deps{Events: f, Logs: f, Authz: f, Recheck: f.recheck, Metrics: f, Settings: settings})
	return f
}

func (f *fixture) failing(what string) error {
	if f.down == what {
		return errDown
	}
	return nil
}

func (f *fixture) Head(context.Context, kernel.ULID) (outbox.Place, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 {
		return outbox.Place{}, f.failing("head")
	}
	last := f.events[len(f.events)-1]
	return outbox.Place{ID: last.ID, Position: last.Position}, f.failing("head")
}

func (f *fixture) Locate(_ context.Context, _, id kernel.ULID) (outbox.Place, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ev := range f.events {
		if ev.ID == id {
			return outbox.Place{ID: id, Position: ev.Position}, true, f.failing("locate")
		}
	}
	return outbox.Place{}, false, f.failing("locate")
}

// After selects every event but those of the kind "other".
func (f *fixture) After(_ context.Context, _ kernel.ULID, after outbox.Place, matches []outbox.Match, limit int) ([]outbox.Placed, outbox.Place, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.matches = matches
	var out []outbox.Placed
	for _, ev := range f.events {
		if ev.Position <= after.Position {
			continue
		}
		after = outbox.Place{ID: ev.ID, Position: ev.Position}
		if ev.Kind != "other" {
			out = append(out, ev)
		}
		if len(out) == limit {
			break
		}
	}
	return out, after, f.failing("after")
}

// Follow answers the steps of log, whose tokens are their numbers.
func (f *fixture) Follow(_ context.Context, _ kernel.AccountID, _, token string, _ bool) (runsapi.LogStep, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	if token != "" {
		if _, err := fmt.Sscan(token, &n); err != nil {
			return runsapi.LogStep{}, err //nolint:wrapcheck // the test reads it
		}
	}
	if err := f.failing("follow"); err != nil || n >= len(f.log) {
		return runsapi.LogStep{}, err
	}
	step := f.log[n]
	step.Token = fmt.Sprint(n + 1)
	return step, nil
}

func (f *fixture) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if action != accessapi.ActionSpaceRead {
		f.t.Errorf("asked for %s", action)
	}
	return space != f.hidden, f.failing("authorize")
}

func (f *fixture) recheck(context.Context) (kernel.Principal, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.expires.IsZero() && !time.Now().Before(f.expires) {
		return kernel.Principal{}, time.Time{}, accessapi.ErrCredentialEnded
	}
	return f.p, f.expires, f.access
}

func (f *fixture) Opened(_ context.Context, stream string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counted[stream]++
}

func (f *fixture) Ended(_ context.Context, stream, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counted[stream]--
	f.outcomes = append(f.outcomes, reason)
}

// set changes f as the streams' goroutines read it.
func (f *fixture) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// happen stores an event of kind in space and answers its ID.
func (f *fixture) happen(kind string, space kernel.ULID) string {
	id := kernel.NewULID()
	f.set(func() {
		f.events = append(f.events, outbox.Placed{
			Event:    outbox.Event{ID: id, Kind: kind, Space: space.String(), Document: json.RawMessage(`{"n":` + fmt.Sprint(len(f.events)+1) + `}`)},
			Position: int64(len(f.events) + 1),
		})
	})
	return id.String()
}

// client is a sink that keeps what it is sent, and blocks while stuck.
type client struct {
	mu    sync.Mutex
	got   []string
	last  string
	stuck chan struct{}
	gone  bool
}

func (c *client) keep(id, text string) error {
	c.mu.Lock()
	stuck := c.stuck
	c.mu.Unlock()
	if stuck != nil {
		<-stuck
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return errDown
	}
	c.got = append(c.got, text)
	if id != "" {
		c.last = id
	}
	return nil
}

func (c *client) Open(id string) error    { return c.keep(id, "open") }
func (c *client) Comment(id string) error { return c.keep(id, "comment") }
func (c *client) Send(m streaming.Message) error {
	return c.keep(m.ID, m.Type+" "+string(m.Data))
}

func (c *client) said() string {
	synctest.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.got, "\n")
}

func (c *client) lastID() string {
	synctest.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// run opens the fixture's subject after last and runs it for c; its error
// arrives once it ends.
func (f *fixture) run(ctx context.Context, last string, c *client) <-chan error {
	f.t.Helper()
	st, err := f.Open(ctx, f.p, f.subject, last)
	if err != nil {
		f.t.Fatal(err)
	}
	out := make(chan error, 1)
	go func() { out <- st.Run(ctx, c) }()
	return out
}

// watched answers what tells the streams that an event or a log changed.
func (f *fixture) watched(ctx context.Context) (events, logs chan notify.Message) {
	events, logs = make(chan notify.Message), make(chan notify.Message)
	go f.Watch(ctx, &notify.Subscription{C: events}, &notify.Subscription{C: logs})
	return events, logs
}

func lines(want ...string) string { return strings.Join(want, "\n") }

// TestUnitEventStream checks that a stream sends what happens after it opened,
// in order, that it leaves out an event of a space its caller may not read,
// that a comment every 15 seconds tells the client the place of what it was not
// sent, and that the client's leaving frees its slot.
func TestUnitEventStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c := newFixture(t, nil), &client{}
		ctx, leave := context.WithCancel(t.Context())
		events, _ := f.watched(ctx)
		before := f.happen("run_updated", f.space)
		f.hidden = kernel.NewULID()
		ended := f.run(ctx, "", c)
		if got := c.said(); got != "open" || c.lastID() != before {
			t.Errorf("a new stream sent %q after %s", got, c.lastID())
		}
		f.happen("run_updated", f.space)
		f.happen("run_updated", f.hidden)
		sent := f.happen("drift_detected", f.space)
		unsent := f.happen("other", f.space)
		events <- notify.Message{Payload: kernel.NewAccountID().String() + ":x"}
		if got := c.said(); got != "open" {
			t.Errorf("another account's event woke it: %q", got)
		}
		events <- notify.Message{Payload: f.p.AccountID.String() + ":x"}
		want := lines("open", `run_updated {"n":2}`, `drift_detected {"n":4}`)
		if got := c.said(); got != want || c.lastID() != sent {
			t.Errorf("sent %q after %s, want %q", got, c.lastID(), want)
		}
		<-time.After(streaming.Comment)
		if got := c.said(); got != want+"\ncomment" || c.lastID() != unsent {
			t.Errorf("sent %q after %s, want a comment with %s", got, c.lastID(), unsent)
		}
		leave()
		if err := <-ended; err != nil {
			t.Errorf("a client that leaves: %v", err)
		}
		if !slices.Equal(f.outcomes, []string{streaming.Disconnected}) || f.counted["run"] != 0 {
			t.Errorf("ended as %v, %v open", f.outcomes, f.counted)
		}
	})
}

// TestUnitEventStreamResumes checks where a stream starts for each place a
// client may name.
func TestUnitEventStreamResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		empty, c := newFixture(t, nil), &client{}
		ctx, leave := context.WithCancel(t.Context())
		empty.run(ctx, "", c)
		start := c.lastID()
		leave()
		synctest.Wait()
		<-time.After(time.Hour)
		first := empty.happen("run_updated", empty.space)
		head := empty.happen("run_updated", empty.space)
		reset := func(last string) string { return lines("open", `reset {"lastEventId":"`+last+`"}`) }
		old := kernel.NewULID().String()
		for name, tt := range map[string]struct{ last, want string }{
			"an account without events": {start, lines("open", `run_updated {"n":1}`, `run_updated {"n":2}`)},
			"an event":                  {first, lines("open", `run_updated {"n":2}`)},
			"the last event":            {head, "open"},
			"an event no longer stored": {old, reset(old)},
			"no event's ID":             {"garbage", reset("garbage")},
		} {
			c := &client{}
			ctx, leave := context.WithCancel(t.Context())
			empty.run(ctx, tt.last, c)
			if got := c.said(); got != tt.want {
				t.Errorf("after %s: %q, want %q", name, got, tt.want)
			}
			if name == "no event's ID" && c.lastID() != head {
				t.Errorf("a reset goes on after %s, want %s", c.lastID(), head)
			}
			leave()
			synctest.Wait()
		}
		<-time.After(24 * time.Hour)
		c = &client{}
		ctx, leave = context.WithCancel(t.Context())
		defer leave()
		empty.run(ctx, start, c)
		if got := c.said(); got != reset(start) {
			t.Errorf("after an account without events, past the retention: %q", got)
		}
	})
}

// TestUnitLogStream checks that a run's log is sent step by step, wakes for
// its own run, and ends when the log is complete.
func TestUnitLogStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c := newFixture(t, nil), &client{}
		f.subject.Kind = streaming.RunLogs
		at := time.Unix(1800000000, 0)
		f.log = []runsapi.LogStep{{Entered: &runsapi.LogState{State: kernel.RunState("PLANNING"), Version: 5, At: at}}}
		_, logs := f.watched(t.Context())
		ended := f.run(t.Context(), "", c)
		opened := lines("open", `state {"state":"PLANNING","stateVersion":5,"timestamp":1800000000}`)
		if got := c.said(); got != opened {
			t.Errorf("the log began %q", got)
		}
		f.set(func() {
			f.log = append(f.log, runsapi.LogStep{Lines: &runsapi.LogLines{
				State: "PLANNING", Version: 5, Lines: []runsapi.LogLine{{Message: "one", At: at}}, Finished: true, Expired: true, Deleted: true,
			}}, runsapi.LogStep{Ended: true})
		})
		logs <- notify.Message{Payload: kernel.NewULID().String() + ":PLANNING:5"}
		if got := c.said(); got != opened {
			t.Errorf("another run's log woke it: %q", got)
		}
		logs <- notify.Message{Payload: f.subject.ID.String() + ":PLANNING:5"}
		want := lines(
			opened,
			`log {"state":"PLANNING","stateVersion":5,"messages":[{"message":"one","timestamp":1800000000}],"nextToken":"2","finished":true,"expired":true,"deleted":true}`,
			`end {"reason":"finished"}`,
		)
		if got := c.said(); got != want || c.lastID() != "2" {
			t.Errorf("sent %q after %s, want %q", got, c.lastID(), want)
		}
		if err := <-ended; err != nil || !slices.Equal(f.outcomes, []string{streaming.Finished}) {
			t.Errorf("ended as %v, %v", f.outcomes, err)
		}
	})
}

// TestUnitLostNotificationsLoseNoMessage checks that the listener's Resync on
// either channel makes every stream read again.
func TestUnitLostNotificationsLoseNoMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c, log := newFixture(t, nil), &client{}, &client{}
		events, logs := f.watched(t.Context())
		f.run(t.Context(), "", c)
		f.subject.Kind = streaming.RunLogs
		f.run(t.Context(), "", log)
		c.said()
		f.happen("run_updated", f.space)
		f.set(func() {
			f.log = []runsapi.LogStep{{Entered: &runsapi.LogState{State: "QUEUED", Version: 1, At: time.Unix(1, 0)}}}
		})
		events <- notify.Message{Resync: true}
		if got := c.said(); got != lines("open", `run_updated {"n":1}`) {
			t.Errorf("the event stream sent %q", got)
		}
		if got := log.said(); !strings.Contains(got, "QUEUED") {
			t.Errorf("the log stream sent %q", got)
		}
		f.set(func() { f.log = append(f.log, runsapi.LogStep{Ended: true}) })
		logs <- notify.Message{Resync: true}
		if got := log.said(); !strings.HasSuffix(got, `end {"reason":"finished"}`) {
			t.Errorf("the log stream sent %q", got)
		}
	})
}

// TestUnitStreamFollowsItsReadersAccess checks that nothing is sent while the
// caller may not perform the operation, that it goes on with what it missed
// once the caller may again, and that it ends when the credential does.
func TestUnitStreamFollowsItsReadersAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c := newFixture(t, func(s *streaming.Settings) { s.Buffer = 1 }), &client{}
		events, _ := f.watched(t.Context())
		f.expires = time.Now().Add(2 * time.Minute)
		ended := f.run(t.Context(), "", c)
		c.said()
		f.set(func() { f.access = accessapi.ErrNotAllowed })
		f.happen("run_updated", f.space)
		f.happen("run_updated", f.space)
		events <- notify.Message{Resync: true}
		<-time.After(time.Minute)
		if got := c.said(); got != lines("open", "comment", "comment", "comment", "comment") {
			t.Errorf("without access it sent %q", got)
		}
		f.set(func() { f.access = nil })
		<-time.After(streaming.Comment)
		if got := c.said(); !strings.HasSuffix(got, lines("comment", `run_updated {"n":1}`, `run_updated {"n":2}`)) {
			t.Errorf("with access again it sent %q", got)
		}
		<-time.After(time.Minute)
		if err := <-ended; err != nil || !strings.HasSuffix(c.said(), `end {"reason":"unauthenticated"}`) {
			t.Errorf("past the credential's end it sent %q, %v", c.said(), err)
		}
	})
}

// TestUnitSlowClient checks that a client that reads nothing for ten seconds
// with its buffer full is told so once it reads, without the rest of the
// buffer, and that one that reads slowly is sent everything.
func TestUnitSlowClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c := newFixture(t, func(s *streaming.Settings) { s.Buffer = 50 }), &client{stuck: make(chan struct{})}
		last := f.happen("run_updated", f.space)
		for range 5 {
			f.happen("run_updated", f.space)
		}
		ended := f.run(t.Context(), last, c)
		c.stuck <- struct{}{}
		for range 3 {
			<-time.After(4900 * time.Millisecond)
			c.stuck <- struct{}{}
		}
		if got := c.said(); got != lines("open", `run_updated {"n":2}`, `run_updated {"n":3}`, `run_updated {"n":4}`) {
			t.Errorf("a slow client was sent %q", got)
		}
		for range 20 {
			f.happen("run_updated", f.space)
		}
		events, _ := f.watched(t.Context())
		events <- notify.Message{Resync: true}
		<-time.After(11 * time.Second)
		close(c.stuck)
		if err := <-ended; err != nil {
			t.Error(err)
		}
		if got := c.said(); !strings.HasSuffix(got, lines(`run_updated {"n":5}`, `end {"reason":"slow-consumer"}`)) {
			t.Errorf("a stuck client was sent %q", got)
		}
	})
}

// TestUnitStuckConnectionEndsAsSlow checks that a connection cut while its
// buffer is full counts as a slow client, and one cut otherwise as gone.
func TestUnitStuckConnectionEndsAsSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, c := newFixture(t, func(s *streaming.Settings) { s.Buffer = 1 }), &client{}
		first := f.happen("run_updated", f.space)
		ended := f.run(t.Context(), first, c)
		c.said()
		events, _ := f.watched(t.Context())
		c.mu.Lock()
		c.stuck, c.gone = make(chan struct{}), true
		c.mu.Unlock()
		f.happen("run_updated", f.space)
		f.happen("run_updated", f.space)
		events <- notify.Message{Resync: true}
		<-time.After(11 * time.Second)
		close(c.stuck)
		<-ended
		for _, at := range []string{"open", "send", "comment"} {
			c := &client{gone: at == "open"}
			ended := f.run(t.Context(), first, c)
			if at != "open" {
				c.said()
				c.mu.Lock()
				c.gone = true
				c.mu.Unlock()
			}
			if at == "send" {
				f.happen("run_updated", f.space)
				events <- notify.Message{Resync: true}
			}
			if err := <-ended; err != nil {
				t.Errorf("gone at %s: %v", at, err)
			}
		}
		if !slices.Equal(f.outcomes, []string{streaming.SlowConsumer, streaming.Disconnected, streaming.Disconnected, streaming.Disconnected}) {
			t.Errorf("ended as %v", f.outcomes)
		}
	})
}

// TestUnitStreamLimits checks that a caller, whichever its session, and the
// server have as many streams as the settings allow, and that a stream's end
// or its refusal frees its slot.
func TestUnitStreamLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		ctx, leave := context.WithCancel(t.Context())
		other := f.p
		other.ActorID = kernel.NewULID()
		for range 2 {
			if _, err := f.Open(ctx, f.p, f.subject, ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.Open(ctx, f.p, f.subject, ""); !errors.Is(err, streaming.ErrLimit) {
			t.Errorf("a caller's third stream: %v", err)
		}
		f.down = "head"
		if _, err := f.Open(ctx, other, f.subject, ""); !errors.Is(err, errDown) {
			t.Errorf("a stream without the database: %v", err)
		}
		f.down = ""
		if _, err := f.Open(ctx, other, f.subject, ""); err != nil {
			t.Errorf("another caller's first stream: %v", err)
		}
		if _, err := f.Open(ctx, other, f.subject, ""); !errors.Is(err, streaming.ErrLimit) {
			t.Errorf("the server's fourth stream: %v", err)
		}
		leave()
		synctest.Wait()
		if _, err := f.Open(t.Context(), f.p, f.subject, ""); err != nil {
			t.Errorf("a stream after the others ended: %v", err)
		}
		if f.counted["run"] != 1 || len(f.outcomes) != 4 {
			t.Errorf("%v open, ended as %v", f.counted, f.outcomes)
		}
	})
}

// TestUnitStoppingServerEndsStreams checks that a stop ends an open stream
// before what it still holds, and one opened after it.
func TestUnitStoppingServerEndsStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, open, late := newFixture(t, nil), &client{}, &client{}
		first := f.run(t.Context(), "", open)
		open.said()
		f.Stop()
		f.Stop()
		second := f.run(t.Context(), "", late)
		if err := errors.Join(<-first, <-second); err != nil {
			t.Error(err)
		}
		want := lines("open", `end {"reason":"shutdown"}`)
		if open.said() != want || late.said() != want {
			t.Errorf("sent %q and %q", open.said(), late.said())
		}
	})
}

// TestUnitStreamFailures checks that a failing dependency closes the stream
// without an end message, so the client goes on after its last one, and that
// one before the stream opens is answered.
func TestUnitStreamFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, down := range []string{"after", "authorize", "access", "space"} {
			f, c := newFixture(t, nil), &client{}
			events, _ := f.watched(t.Context())
			ended := f.run(t.Context(), "", c)
			c.said()
			f.happen("run_updated", f.space)
			f.set(func() {
				f.down = down
				switch down {
				case "access":
					f.access = errDown
				case "space":
					f.events[0].Space = "none"
				}
			})
			events <- notify.Message{Resync: true}
			if err := <-ended; err == nil || down != "space" && !errors.Is(err, errDown) {
				t.Errorf("%s failing: %v", down, err)
			}
			if got := c.said(); got != "open" || !slices.Equal(f.outcomes, []string{streaming.Failed}) {
				t.Errorf("%s failing: sent %q, ended as %v", down, got, f.outcomes)
			}
		}
		f := newFixture(t, nil)
		for down, last := range map[string]string{"locate": kernel.NewULID().String(), "head": "garbage", "follow": "1"} {
			f.down = down
			if down == "follow" {
				f.subject.Kind = streaming.RunLogs
			} else {
				f.subject.Kind = streaming.Run
			}
			if _, err := f.Open(t.Context(), f.p, f.subject, last); !errors.Is(err, errDown) {
				t.Errorf("%s failing: %v", down, err)
			}
		}
	})
}

// TestUnitStreamSelectsItsEvents checks which events each kind of stream
// reads.
func TestUnitStreamSelectsItsEvents(t *testing.T) {
	id := kernel.NewULID()
	for kind, want := range map[streaming.Kind][]string{
		streaming.Run: {
			`run_updated {"run":{"id":"ID"}}`, `drift_detected {"run":{"id":"ID"}}`, `policy_evaluated {"run":"ID"}`,
		},
		streaming.StackRuns: {
			`run_updated {"stack":{"ulid":"ID"}}`, `drift_detected {"stack":{"ulid":"ID"}}`, `policy_evaluated {"target":{"id":"ID","kind":"stack"}}`,
		},
		streaming.WorkerPool: {`run_updated {"worker_pool":{"id":"ID"}}`, `worker_updated {"worker_pool":{"id":"ID"}}`},
		streaming.PublicPool: {`run_updated {"worker_pool":{"public":true}}`},
	} {
		synctest.Test(t, func(t *testing.T) {
			f, c := newFixture(t, nil), &client{}
			f.subject = streaming.Subject{Kind: kind, ID: id}
			f.run(t.Context(), "", c)
			c.said()
			got := make([]string, 0, len(f.matches))
			for _, m := range f.matches {
				got = append(got, strings.ReplaceAll(m.Kind+" "+string(m.Document), id.String(), "ID"))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s reads %q, want %q", kind, got, want)
			}
		})
	}
}
