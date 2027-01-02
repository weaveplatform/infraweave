package streaming

import (
	"context"
	"errors"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Why a stream ended. The first four are sent as its end message.
const (
	Finished        = "finished"
	Shutdown        = "shutdown"
	SlowConsumer    = "slow-consumer"
	Unauthenticated = "unauthenticated"
	Disconnected    = "disconnected"
	Refused         = "refused"
	Failed          = "failed"
)

// Comment is how often an open connection is written to.
const Comment = 15 * time.Second

// Sink writes to the client. Each error is the connection's.
type Sink interface {
	// Open answers the request, and that the client goes on after id, when it
	// is not empty.
	Open(id string) error
	Send(m Message) error
	// Comment writes what no client reads, with id as Open does.
	Comment(id string) error
}

// Stream is one open stream.
type Stream struct {
	s        *Service
	subject  Subject
	account  kernel.AccountID
	identity string
	source   source
	// start is the place the stream starts at, which no message has.
	start    string
	first    []Message
	complete bool
	queue    *queue
	// woken holds the wake of a read that has not begun.
	woken chan struct{}
}

// Run sends the stream to sink until it ends. ctx is the request's, which
// Recheck reads. The error is what the stream failed to read, for the log; the
// client only sees the connection close, and goes on after its last message.
func (st *Stream) Run(ctx context.Context, sink Sink) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	failed := make(chan error, 1)
	go func() { failed <- st.read(ctx) }()
	w := &writer{st: st, sink: sink}
	reason, err := w.run(ctx)
	st.release(context.WithoutCancel(ctx), reason)
	cancel()
	if reading := <-failed; reason == Failed && err == nil {
		err = reading
	}
	return err
}

// read queues what the source answers until it is done.
func (st *Stream) read(ctx context.Context) error {
	for messages, done := st.first, st.complete; ; {
		for _, m := range messages {
			if !st.queue.push(ctx, m) {
				return nil
			}
		}
		if done {
			st.queue.end(Finished)
			return nil
		}
		var err error
		if messages, done, err = st.source.next(ctx); err != nil {
			st.queue.end(Failed)
			return err
		}
		if len(messages) > 0 || done {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-st.woken:
		}
	}
}

// writer sends one stream's queue to its client.
type writer struct {
	st   *Stream
	sink Sink
	// caller and expires are what the last check of the credential found.
	caller  kernel.Principal
	expires *time.Timer
	// at is the place the client is not told of yet, which no message has.
	at string
}

func (w *writer) run(ctx context.Context) (string, error) {
	if err := w.sink.Open(w.st.start); err != nil {
		return Disconnected, nil //nolint:nilerr // the client is gone
	}
	w.expires = time.NewTimer(0)
	defer w.expires.Stop()
	comment := time.NewTicker(Comment)
	defer comment.Stop()
	q := w.st.queue
	for {
		// A stopping server does not send the rest first.
		select {
		case <-w.st.s.stopped:
			return w.end(Shutdown)
		default:
		}
		m, more, ended := q.peek()
		switch {
		case ended == SlowConsumer:
			return w.end(SlowConsumer)
		case ended == Failed:
			return Failed, nil
		case (more || ended == Finished) && !q.held.Load():
			if reason, err := w.check(ctx); reason != "" {
				return reason, err
			}
			if q.held.Load() {
				continue
			}
			if !more {
				return w.end(Finished)
			}
			if reason, err := w.forward(ctx, m); reason != "" {
				return reason, err
			}
			continue
		}
		select {
		case <-ctx.Done():
			return Disconnected, nil
		case <-w.st.s.stopped:
		case <-q.filled:
		case <-w.expires.C:
			if reason, err := w.check(ctx); reason != "" {
				return reason, err
			}
		case <-comment.C:
			if reason, err := w.check(ctx); reason != "" {
				return reason, err
			}
			if err := w.sink.Comment(w.at); err != nil {
				return Disconnected, nil //nolint:nilerr // the client is gone
			}
			w.at = ""
		}
	}
}

// check authenticates and authorizes the caller again. It answers why the
// stream ends, and holds the messages while the caller has no access.
func (w *writer) check(ctx context.Context) (string, error) {
	p, expires, err := w.st.s.d.Recheck(ctx)
	switch {
	case errors.Is(err, accessapi.ErrCredentialEnded):
		return w.end(Unauthenticated)
	case errors.Is(err, accessapi.ErrNotAllowed):
		w.st.queue.held.Store(true)
	case err != nil:
		return w.failed(ctx, err)
	default:
		w.st.queue.held.Store(false)
	}
	w.caller = p
	if !expires.IsZero() {
		// Not at once again for a credential that outlives its expiry.
		w.expires.Reset(max(time.Until(expires), time.Second))
	}
	return "", nil
}

// forward sends m, unless it is of a space the caller may not read.
func (w *writer) forward(ctx context.Context, m Message) (string, error) {
	send := m.Type != ""
	if send && !m.space.IsZero() {
		var err error
		if send, err = w.st.s.d.Authz.Authorize(ctx, w.caller, accessapi.ActionSpaceRead, m.space); err != nil {
			return w.failed(ctx, err)
		}
	}
	if !send {
		w.at = m.ID
		w.st.queue.drop()
		return "", nil
	}
	if err := w.sink.Send(m); err != nil {
		if _, _, ended := w.st.queue.peek(); ended == SlowConsumer {
			return SlowConsumer, nil
		}
		return Disconnected, nil
	}
	w.at = ""
	w.st.queue.drop()
	return "", nil
}

// end sends reason as the last message. It has no ID, so a client goes on
// after the message before it.
func (w *writer) end(reason string) (string, error) {
	m, err := message("", "end", struct {
		Reason string `json:"reason"`
	}{reason})
	if err == nil {
		_ = w.sink.Send(m) // the stream is over whether or not it arrives
	}
	return reason, err
}

// failed is err, unless the client left meanwhile.
func (*writer) failed(ctx context.Context, err error) (string, error) {
	if ctx.Err() != nil {
		return Disconnected, nil
	}
	return Failed, err
}
