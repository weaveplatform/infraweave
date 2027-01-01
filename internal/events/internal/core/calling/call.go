package calling

import (
	"context"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// Call is one request of a caller that keeps its own schedule. Delivery is
// the ID the receiver is given, the same for every attempt, and Kind what
// X-Infraweave-Event names.
type Call struct {
	Delivery kernel.ULID
	Kind     string
	Body     []byte
}

// Answer is what a Call came to. Failure is nil for a 2xx, and After is how
// long the endpoint asked to wait. Unsendable is a request that no attempt
// can send, which has no Attempt.
type Answer struct {
	Attempt    Attempt
	Failure    error
	After      time.Duration
	Unsendable bool
}

// Call sends c to ep once, without retries or a count of failures. The
// caller keeps the attempt with Record.
func (s *Service) Call(ctx context.Context, ep Endpoint, c Call) Answer {
	if int64(len(c.Body)) > s.d.MaxBody {
		return Answer{Failure: failure(fmt.Sprintf("the body of %d bytes is over the limit of %d", len(c.Body), s.d.MaxBody)), Unsendable: true}
	}
	r, err := s.compose(ep, c.Delivery, c.Kind, policyapi.WebhookMessage{}, c.Body)
	if err != nil {
		return Answer{Failure: err, Unsendable: true}
	}
	started := s.d.Now()
	out := s.send(ctx, ep, r)
	attempt := s.keep(ctx, ep, c.Delivery, r, out)
	attempt.At = started
	return Answer{Attempt: attempt, Failure: out.failure, After: out.after}
}
