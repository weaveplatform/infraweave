package calling

import (
	"context"
	"fmt"
	"net/http"
	"strings"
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

// Reply is what an endpoint answered a Post. Failure is nil for a 2xx, After
// is how long the endpoint asked to wait, and Redact hides the endpoint's
// secrets in a text.
type Reply struct {
	Status  int
	Header  http.Header
	Body    []byte
	Failure error
	After   time.Duration
	Redact  func(string) string
}

// Post sends body to ep once, with ep's headers and none of a webhook's own.
func (s *Service) Post(ctx context.Context, ep Endpoint, contentType string, body []byte) Reply {
	r := request{method: http.MethodPost, body: body, fields: []field{{name: "Content-Type", value: contentType}}}
	agent := true
	for _, h := range ep.Headers {
		r.fields = append(r.fields, field{name: h.Name, value: string(h.Value.Reveal()), secret: true})
		agent = agent && !strings.EqualFold(h.Name, "User-Agent")
	}
	if agent {
		r.fields = append(r.fields, field{name: "User-Agent", value: "infraweave/" + s.d.Version})
	}
	out := s.send(ctx, ep, r)
	return Reply{Status: out.status, Header: out.header, Body: out.body, Failure: out.failure, After: out.after, Redact: redactorOf(ep).text}
}
