package sending

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Kind is the job that sends one notification.
var Kind = queue.Kind{Name: "events.deliver", Queue: queue.Deliveries, Policy: queue.Ignore}

// UniqueKey is key's job key.
func UniqueKey(key port.Key) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		key.Account.String(), key.EventID.String(), key.Sink, key.Target, strconv.Itoa(key.RuleIndex),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Deps are the sender's. Render renders a message's rule and binds its
// Text. Inbox names the sink that shows internal errors.
type Deps struct {
	Store    port.Occurrences
	Render   func(ctx context.Context, m port.Message) (port.Message, error)
	Sinks    []port.Sink
	Inbox    string
	Events   internalerror.Outbox
	Atomic   func(context.Context, func(context.Context) error) error
	Complete func(context.Context, queue.Job) error
	Metrics  port.Metrics
	Now      func() time.Time
	Log      *slog.Logger
}

// Service sends notifications.
type Service struct {
	d     Deps
	sinks map[string]port.Sink
}

// New constructs the sender on d. Its clock defaults to the process clock
// and its log to none.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	s := &Service{d: d, sinks: map[string]port.Sink{}}
	for _, sink := range d.Sinks {
		s.sinks[sink.Name()] = sink
	}
	return s
}

var errPayload = errors.New("the job names no delivery")

// Deliver sends the notification job names. It sends again when an earlier
// attempt crashed between sending and recording.
func (s *Service) Deliver(ctx context.Context, job queue.Job) error {
	var key port.Key
	if err := json.Unmarshal(job.Payload, &key); err != nil || key.Account.IsZero() || key.Account != job.Account {
		return queue.Permanent(errPayload) //nolint:wrapcheck // queue control classification
	}
	m, found, err := s.d.Store.Message(ctx, key)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if !found || m.State != port.Enqueued {
		return nil
	}
	sink := s.sinks[key.Sink]
	if sink == nil {
		return s.settle(ctx, job, m, port.Skipped, "The destination is not available.", nil)
	}
	start := s.d.Now()
	remember, err := s.send(ctx, sink, m)
	s.d.Metrics.Took(ctx, key.Sink, s.d.Now().Sub(start))
	if err == nil {
		return s.settle(ctx, job, m, port.Delivered, "", remember)
	}
	if skip, ok := errors.AsType[*port.Skip](err); ok {
		return s.settle(ctx, job, m, port.Skipped, skip.Reason, nil)
	}
	if ctx.Err() != nil || !job.Ends(err) {
		return err //nolint:wrapcheck // the queue retries the sink's own error
	}
	record := func(ctx context.Context) error {
		if remember == nil {
			return nil
		}
		return remember(ctx)
	}
	if m.Sink == s.d.Inbox && m.Target == port.ErrorTarget && m.Rule != nil {
		original, originalErr := s.original(ctx, sink, m)
		switch {
		case originalErr == nil:
			record = original
		case ctx.Err() != nil || !job.Ends(originalErr):
			return originalErr
		default:
			err = errors.Join(err, originalErr)
		}
	}
	return s.settle(ctx, job, m, port.Failed, err.Error(), func(ctx context.Context) error {
		return errors.Join(record(ctx), s.report(ctx, m, err))
	})
}

// original sends an internal error's own entry in the error's own words,
// because the policy's rule that changes them has failed. Without it the
// error would be shown nowhere.
func (s *Service) original(ctx context.Context, sink port.Sink, m port.Message) (func(context.Context) error, error) {
	m.Policy, m.Rule = kernel.ULID{}, nil
	return s.send(ctx, sink, m)
}

// Timeout bounds one attempt of a sink. It is shorter than the job's own,
// so that the last attempt still has time to record its failure.
const Timeout = 30 * time.Second

func (s *Service) send(ctx context.Context, sink port.Sink, m port.Message) (func(context.Context) error, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	if markup, ok := sink.(port.Escaper); ok {
		m.Escape = markup.Escape
	}
	m, err := s.d.Render(ctx, m)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the string that failed
	}
	return sink.Deliver(ctx, m) //nolint:wrapcheck // the sink names its failure
}

// settle records the end of m, runs then with it, and completes job. When
// another worker has settled m it only completes the job.
func (s *Service) settle(ctx context.Context, job queue.Job, m port.Message, state port.State, reason string, then func(context.Context) error) error {
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		settled, err := s.d.Store.Settle(ctx, m.Key, state, reason, s.d.Now())
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if settled {
			if then != nil {
				if err := then(ctx); err != nil {
					return fmt.Errorf("record what %s was sent: %w", m.Sink, err)
				}
			}
			tx.AfterCommit(ctx, func(ctx context.Context) { s.d.Metrics.Add(ctx, m.Sink, string(state), 1) })
		}
		if err := s.d.Complete(ctx, job); err != nil {
			return fmt.Errorf("complete the delivery: %w", err)
		}
		return nil
	})
}

// report raises an internal error for a notification that could not be
// sent. A failure of the inbox itself is only logged: its report would go
// to the inbox.
func (s *Service) report(ctx context.Context, m port.Message, failure error) error {
	s.d.Log.ErrorContext(ctx, "notification not sent", "sink", m.Sink, "event", m.EventID.String(), "error", failure)
	if m.Sink == s.d.Inbox {
		return nil
	}
	doc := internalerror.Document{
		Error: fmt.Sprintf("A notification to %s could not be sent.", m.Sink), Message: failure.Error(),
		Code: "delivery." + m.Sink, Cause: internalerror.Delivery,
	}
	if !m.Policy.IsZero() {
		doc.Component = internalerror.Component{Kind: internalerror.PolicyComponent, ID: m.Policy}
	}
	space, err := kernel.ParseULID(m.Event.Space)
	if err != nil {
		space = kernel.ULID{}
	}
	//nolint:wrapcheck // names the failure
	return internalerror.Append(ctx, s.d.Events, internalerror.Report{Account: kernel.AccountID{ULID: m.Account}, Space: space, Document: doc})
}
