package calling

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

// pageSize is how many attempts a page of the log holds, and batch how many
// one transaction removes.
const (
	pageSize = 50
	batch    = 200
)

// ErrNoAttempt is an attempt the webhook does not have, or no longer has.
var ErrNoAttempt = errors.New("no such delivery")

// Attempts keeps the log. A removal answers the attempts it removed, whose
// bodies go with them.
type Attempts interface {
	// ListAttempts reads up to limit of webhook's attempts after the
	// position after, newest first and without their exchanges.
	ListAttempts(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, after *kernel.Cursor[time.Time], limit int) ([]Attempt, error)
	// ReadAttempt answers ErrNoAttempt for one webhook does not have.
	ReadAttempt(ctx context.Context, account kernel.AccountID, webhook, id kernel.ULID) (Attempt, error)
	PruneAttempts(ctx context.Context, before time.Time, limit int) ([]Attempt, error)
	PurgeAttempts(ctx context.Context, account kernel.AccountID, limit int) ([]Attempt, error)
}

// Details is an attempt with its bodies.
type Details struct {
	Attempt
	RequestBody, ResponseBody string
}

// Log reads and removes attempts.
type Log struct {
	store  Attempts
	bodies Bodies
	atomic func(context.Context, func(context.Context) error) error
	now    func() time.Time
}

// NewLog constructs a log. A nil now is the process clock.
func NewLog(store Attempts, bodies Bodies, atomic func(context.Context, func(context.Context) error) error, now func() time.Time) *Log {
	if now == nil {
		now = time.Now
	}
	return &Log{store: store, bodies: bodies, atomic: atomic, now: now}
}

// List reads a page of webhook's attempts and whether another follows.
func (l *Log) List(ctx context.Context, account kernel.AccountID, webhook kernel.ULID, after *kernel.Cursor[time.Time]) ([]Attempt, bool, error) {
	out, err := l.store.ListAttempts(ctx, account, webhook, after, pageSize+1)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // the store names the read
	}
	return out[:min(len(out), pageSize)], len(out) > pageSize, nil
}

// Read reads one of webhook's attempts with the bodies that were kept.
func (l *Log) Read(ctx context.Context, account kernel.AccountID, webhook, id kernel.ULID) (Details, error) {
	a, err := l.store.ReadAttempt(ctx, account, webhook, id)
	if err != nil {
		return Details{}, err //nolint:wrapcheck // the store names the read
	}
	out := Details{Attempt: a}
	request, response := BodyKeys(a)
	if out.RequestBody, err = l.body(ctx, request, a.RequestKept); err != nil {
		return Details{}, err
	}
	out.ResponseBody, err = l.body(ctx, response, a.ResponseKept)
	return out, err
}

func (l *Log) body(ctx context.Context, key string, kept bool) (string, error) {
	if !kept {
		return "", nil
	}
	r, err := l.bodies.Open(ctx, objectstore.Deliveries, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open a webhook delivery's body: %w", err)
	}
	defer func() { _ = r.Close() }()
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("read a webhook delivery's body: %w", err)
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), nil
}

// Prune removes the attempts older than retention.
func (l *Log) Prune(ctx context.Context, retention time.Duration) error {
	before := l.now().Add(-retention)
	return l.remove(ctx, func(ctx context.Context) ([]Attempt, error) { return l.store.PruneAttempts(ctx, before, batch) })
}

// Purge removes account's attempts.
func (l *Log) Purge(ctx context.Context, account kernel.AccountID) error {
	return l.remove(ctx, func(ctx context.Context) ([]Attempt, error) { return l.store.PurgeAttempts(ctx, account, batch) })
}

func (l *Log) remove(ctx context.Context, take func(context.Context) ([]Attempt, error)) error {
	for {
		var n int
		if err := l.atomic(ctx, func(ctx context.Context) error {
			taken, err := take(ctx)
			if err != nil {
				return err
			}
			n = len(taken)
			for _, a := range taken {
				if err := l.drop(ctx, a); err != nil {
					return err
				}
			}
			return nil
		}); err != nil || n < batch {
			return err
		}
	}
}

func (l *Log) drop(ctx context.Context, a Attempt) error {
	request, response := BodyKeys(a)
	for key, kept := range map[string]bool{request: a.RequestKept, response: a.ResponseKept} {
		if !kept {
			continue
		}
		if err := l.bodies.Delete(ctx, objectstore.Deliveries, key); err != nil {
			return fmt.Errorf("delete a webhook delivery's body: %w", err)
		}
	}
	return nil
}
