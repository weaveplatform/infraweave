package streaming

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// ErrLimit reports as many open streams as the caller or the server may have.
var ErrLimit = errors.New("too many open streams")

// Settings bound the open streams of one server: PerIdentity those of one
// caller, PerReplica all of them, and Buffer the bytes a stream holds for a
// client that reads slower than its messages arrive. Retention is how long an
// event is stored.
type Settings struct {
	PerIdentity, PerReplica int
	Buffer                  int
	Retention               time.Duration
}

// Events reads an account's stored events; the platform outbox is one.
type Events interface {
	Head(ctx context.Context, account kernel.ULID) (outbox.Place, error)
	Locate(ctx context.Context, account, id kernel.ULID) (outbox.Place, bool, error)
	After(ctx context.Context, account kernel.ULID, after outbox.Place, matches []outbox.Match, limit int) ([]outbox.Placed, outbox.Place, error)
}

// Authorizer decides whether a caller may read a space;
// accessapi.Authorizer is one.
type Authorizer interface {
	Authorize(ctx context.Context, p kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error)
}

// Metrics counts the streams that are open, and why each ended.
type Metrics interface {
	Opened(ctx context.Context, stream string)
	Ended(ctx context.Context, stream, reason string)
}

// Deps binds the service. Recheck repeats what admitted the request its
// context is of; accessapi.Recheck is one.
type Deps struct {
	Events   Events
	Logs     runsapi.LogFollower
	Authz    Authorizer
	Recheck  func(context.Context) (kernel.Principal, time.Time, error)
	Metrics  Metrics
	Settings Settings
	Now      func() time.Time
}

// Service holds the open streams of one server.
type Service struct {
	d Deps

	mu         sync.Mutex
	open       map[*Stream]struct{}
	identities map[string]int
	stopped    chan struct{}
	stop       sync.Once
}

// New returns a service with no stream open.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d, open: map[*Stream]struct{}{}, identities: map[string]int{}, stopped: make(chan struct{})}
}

// Stop ends every stream, and each opened after it, with Shutdown.
func (s *Service) Stop() { s.stop.Do(func() { close(s.stopped) }) }

// Watch wakes the streams that a message on events or logs may concern, until
// ctx ends.
func (s *Service) Watch(ctx context.Context, events, logs *notify.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-events.C:
			account, _, _ := strings.Cut(m.Payload, ":")
			s.wake(func(st *Stream) bool { return m.Resync || st.account.String() == account })
		case m := <-logs.C:
			run, _, _ := strings.Cut(m.Payload, ":")
			s.wake(func(st *Stream) bool { return m.Resync || st.subject.Kind == RunLogs && st.subject.ID.String() == run })
		}
	}
}

func (s *Service) wake(concerned func(*Stream) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for st := range s.open {
		if concerned(st) {
			signal(st.woken)
		}
	}
}

// signal is remembered in c, which holds one.
func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Open admits p's stream of subject after the message last, its first when
// last is empty. It is open, and counted, until ctx ends or Run returns.
// ErrLimit when the caller or the server has as many as it may. A last that
// is no message of the run's log is refused as invalid-cursor.
func (s *Service) Open(ctx context.Context, p kernel.Principal, subject Subject, last string) (*Stream, error) {
	st := &Stream{
		s: s, subject: subject, account: p.AccountID, identity: p.AccountID.String() + " " + p.Caller(),
		woken: make(chan struct{}, 1), queue: newQueue(s.d.Settings.Buffer),
	}
	if err := s.admit(ctx, st); err != nil {
		return nil, err
	}
	// The stream is woken from here on, so what is stored after this read is
	// read again.
	if err := st.begin(ctx, last); err != nil {
		st.release(ctx, Refused)
		return nil, err
	}
	context.AfterFunc(ctx, func() { st.release(context.WithoutCancel(ctx), Disconnected) })
	return st, nil
}

func (s *Service) admit(ctx context.Context, st *Stream) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.identities[st.identity] >= s.d.Settings.PerIdentity || len(s.open) >= s.d.Settings.PerReplica {
		return ErrLimit
	}
	s.open[st] = struct{}{}
	s.identities[st.identity]++
	s.d.Metrics.Opened(ctx, string(st.subject.Kind))
	return nil
}

// release forgets st once, for the first reason it is given.
func (st *Stream) release(ctx context.Context, reason string) {
	s := st.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, open := s.open[st]; !open {
		return
	}
	delete(s.open, st)
	if s.identities[st.identity]--; s.identities[st.identity] == 0 {
		delete(s.identities, st.identity)
	}
	s.d.Metrics.Ended(ctx, string(st.subject.Kind), reason)
}
