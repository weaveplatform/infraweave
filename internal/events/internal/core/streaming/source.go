package streaming

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Kind is what a stream follows.
type Kind string

// The kinds of streams.
const (
	RunLogs    Kind = "run-logs"
	Run        Kind = "run"
	StackRuns  Kind = "stack-runs"
	WorkerPool Kind = "worker-pool"
	PublicPool Kind = "public-worker-pool"
)

// Subject is what one stream follows: the run, stack or private pool ID, none
// for the public pool. Sanitize strips escape sequences from a log's lines.
type Subject struct {
	Kind     Kind
	ID       kernel.ULID
	Sanitize bool
}

// matches are the events that a stream of subject sends.
func (s Subject) matches() []outbox.Match {
	match := func(kind string, document any) outbox.Match {
		// A map of strings and booleans always encodes.
		b, _ := json.Marshal(document)
		return outbox.Match{Kind: kind, Document: b}
	}
	type object = map[string]any
	switch s.Kind {
	case Run:
		run := object{"run": object{"id": s.ID.String()}}
		return []outbox.Match{
			match(runsapi.UpdatedKind, run), match(runsapi.DriftDetectedKind, run),
			match(policyapi.EvaluatedKind, object{"run": s.ID.String()}),
		}
	case StackRuns:
		stack := object{"stack": object{"ulid": s.ID.String()}}
		return []outbox.Match{
			match(runsapi.UpdatedKind, stack), match(runsapi.DriftDetectedKind, stack),
			match(policyapi.EvaluatedKind, object{"target": object{"kind": "stack", "id": s.ID.String()}}),
		}
	case WorkerPool:
		pool := object{"worker_pool": object{"id": s.ID.String()}}
		return []outbox.Match{match(runsapi.UpdatedKind, pool), match(workersapi.WorkerUpdatedKind, pool)}
	default:
		return []outbox.Match{match(runsapi.UpdatedKind, object{"worker_pool": object{"public": true}})}
	}
}

// Message is one message of a stream, or only the place a client goes on
// after when it has no Type. space is that of its event, zero for a message
// that the stream's own subject decides alone.
type Message struct {
	ID, Type string
	Data     []byte

	space kernel.ULID
}

// size is what the message takes of a stream's buffer.
func (m Message) size() int { return len(m.ID) + len(m.Type) + len(m.Data) }

// batch is how many events one read answers.
const batch = 100

// source answers what a stream sends next, nothing when nothing more is
// stored yet, and whether it has all been answered.
type source interface {
	next(ctx context.Context) (messages []Message, done bool, err error)
}

// begin reads where the stream starts: after last, or at the log's first step
// or the account's last event.
func (st *Stream) begin(ctx context.Context, last string) error {
	if st.subject.Kind == RunLogs {
		log := &logSource{logs: st.s.d.Logs, account: st.account, run: st.subject.ID.String(), sanitize: st.subject.Sanitize, token: last}
		st.source = log
		var err error
		st.first, st.complete, err = log.next(ctx)
		return err
	}
	events := &eventSource{events: st.s.d.Events, account: st.account.ULID, matches: st.subject.matches()}
	st.source = events
	if last != "" {
		found, err := events.resume(ctx, last, st.s.d.Now().Add(-st.s.d.Settings.Retention))
		if err != nil || found {
			return err
		}
	}
	at, err := events.head(ctx, st.s.d.Now())
	if err != nil {
		return err
	}
	if last == "" {
		st.start = at
		return nil
	}
	reset, err := message(at, "reset", struct {
		LastEventID string `json:"lastEventId"`
	}{last})
	st.first = []Message{reset}
	return err
}

// eventSource reads the account's stored events that matches select.
type eventSource struct {
	events  Events
	account kernel.ULID
	matches []outbox.Match
	at      outbox.Place
}

// head goes on after the account's last event and answers its ID. An account
// that has none is given an ID made of the time alone, which resume knows.
func (e *eventSource) head(ctx context.Context, now time.Time) (string, error) {
	at, err := e.events.Head(ctx, e.account)
	if err != nil {
		return "", err //nolint:wrapcheck // the outbox names the read
	}
	e.at = at
	if at.Position == 0 {
		return before(now).String(), nil
	}
	return at.ID.String(), nil
}

// resume goes on after the event last, and answers false when what followed
// it may no longer be stored.
func (e *eventSource) resume(ctx context.Context, last string, oldest time.Time) (bool, error) {
	id, err := kernel.ParseULID(last)
	if err != nil {
		return false, nil //nolint:nilerr // no event has such an ID
	}
	at, found, err := e.events.Locate(ctx, e.account, id)
	if err != nil {
		return false, err //nolint:wrapcheck // the outbox names the read
	}
	e.at = at
	return found || id == before(id.Time()) && id.Time().After(oldest), nil
}

// before is the first ID of the millisecond of t. NewULID never makes it: its
// random part is not zero.
func before(t time.Time) kernel.ULID {
	var id kernel.ULID
	//nolint:gosec // a time after 1970
	ms := uint64(t.UnixMilli())
	for i := range 6 {
		id[i] = byte(ms >> (40 - 8*i)) //nolint:gosec // the byte at i
	}
	return id
}

func (e *eventSource) next(ctx context.Context) ([]Message, bool, error) {
	events, through, err := e.events.After(ctx, e.account, e.at, e.matches, batch)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // the outbox names the read
	}
	advanced := through.Position != e.at.Position
	e.at = through
	out := make([]Message, 0, len(events)+1)
	for _, ev := range events {
		space, err := kernel.ParseULID(ev.Space)
		if err != nil {
			return nil, false, fmt.Errorf("event %s names no space: %w", ev.ID, err)
		}
		out = append(out, Message{ID: ev.ID.String(), Type: ev.Kind, Data: ev.Document, space: space})
	}
	if n := len(events); advanced && (n == 0 || events[n-1].ID != through.ID) {
		out = append(out, Message{ID: through.ID.String()})
	}
	return out, false, nil
}

// logSource reads a run's log step by step.
type logSource struct {
	logs     runsapi.LogFollower
	account  kernel.AccountID
	run      string
	token    string
	sanitize bool
}

// The log's messages as the API describes them.
type (
	stateEntered struct {
		State        kernel.RunState `json:"state"`
		StateVersion int32           `json:"stateVersion"`
		Timestamp    int32           `json:"timestamp"`
	}
	logLines struct {
		State        kernel.RunState `json:"state"`
		StateVersion int32           `json:"stateVersion"`
		Messages     []logLine       `json:"messages"`
		NextToken    string          `json:"nextToken"`
		Finished     bool            `json:"finished"`
		Expired      bool            `json:"expired"`
		Deleted      bool            `json:"deleted"`
	}
	logLine struct {
		Message   string `json:"message"`
		Timestamp int32  `json:"timestamp"`
	}
)

func (l *logSource) next(ctx context.Context) ([]Message, bool, error) {
	step, err := l.logs.Follow(ctx, l.account, l.run, l.token, l.sanitize)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // a problem before the stream opens, or named by the follower
	}
	var m Message
	switch {
	case step.Entered != nil:
		m, err = message(step.Token, "state", stateEntered{State: step.Entered.State, StateVersion: int32of(step.Entered.Version), Timestamp: int32of(step.Entered.At.Unix())})
	case step.Lines != nil:
		lines := logLines{
			State: step.Lines.State, StateVersion: int32of(step.Lines.Version), Messages: make([]logLine, len(step.Lines.Lines)), NextToken: step.Token,
			Finished: step.Lines.Finished, Expired: step.Lines.Expired, Deleted: step.Lines.Deleted,
		}
		for i, line := range step.Lines.Lines {
			lines.Messages[i] = logLine{Message: line.Message, Timestamp: int32of(line.At.Unix())}
		}
		m, err = message(step.Token, "log", lines)
	default:
		return nil, step.Ended, nil
	}
	l.token = step.Token
	return []Message{m}, step.Ended, err
}

func message(id, kind string, data any) (Message, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return Message{}, fmt.Errorf("encode a %s message: %w", kind, err)
	}
	return Message{ID: id, Type: kind, Data: b}, nil
}

func int32of(n int64) int32 {
	//nolint:gosec // bounded
	return int32(min(max(n, math.MinInt32), math.MaxInt32))
}
