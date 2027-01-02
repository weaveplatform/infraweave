package calllog

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

// Slow is how long a call may take before it is logged though it
// succeeded. Each adapter bounds a call at thirty seconds, so a call past
// this is a sixth of the way to its handler giving up.
const Slow = 5 * time.Second

// Message is the log line of a slow or failed provider call.
const Message = "provider call slow or failed"

// unnamed is the operation of a request no adapter named, which a route
// guard never lets through.
const unnamed = "unnamed"

type operationKey struct{}

// Name returns r carrying op, its route's method and path template, for
// the Transport behind it to log. A guard names a request once it has
// matched it against its routes.
func Name(r *http.Request, op string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), operationKey{}, op))
}

// Transport sends each request through Next and logs it with Message
// when it fails or takes longer than Slow: the provider, the operation a
// guard named, the response's status (0 when none came), the time to the
// response's headers and the error. A failure is a request that brought
// no response, a 429 or a 5xx; another 4xx is an answer the adapter
// classifies, such as a missing file, and stays unlogged when fast. The
// line carries neither the request's path nor its query, nor any header,
// so neither an identifier the template leaves out nor a credential
// reaches the log.
type Transport struct {
	// Provider names the version control provider, as its integrations do.
	Provider string
	// Log receives the lines; nil logs nothing.
	Log *slog.Logger
	// Next sends the request.
	Next http.RoundTripper
	// Slow, when set, replaces Slow; a test shortens it.
	Slow time.Duration
	// Clock, when set, replaces time.Now; a test fixes how long each call
	// took, so a slow call stays slow and a fast one fast on any machine.
	Clock func() time.Time
}

// RoundTrip sends r through Next and logs it when slow or failed.
func (t Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	now := t.Clock
	if now == nil {
		now = time.Now
	}
	start := now()
	resp, err := t.Next.RoundTrip(r)
	took := now().Sub(start)
	if t.Log == nil {
		return resp, err //nolint:wrapcheck // the adapter classifies the transport result
	}
	slow := t.Slow
	if slow <= 0 {
		slow = Slow
	}
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	failed := err != nil || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
	if !failed && took <= slow {
		return resp, err //nolint:wrapcheck // the adapter classifies the transport result
	}
	op, ok := r.Context().Value(operationKey{}).(string)
	if !ok {
		op = unnamed
	}
	attrs := []any{
		"provider", t.Provider,
		"operation", op,
		"status", status,
		"duration", took,
	}
	if err != nil {
		attrs = append(attrs, "error", cause(err).Error())
	}
	t.Log.WarnContext(r.Context(), Message, attrs...)
	return resp, err //nolint:wrapcheck // the adapter classifies the transport result
}

// cause is err without a url.Error's method and URL, whose query may hold
// what a template leaves out.
func cause(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
