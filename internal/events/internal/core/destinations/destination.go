package destinations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Reason is why a destination is paused, as the API names it. An active one
// has none.
type Reason string

// The reasons.
const (
	Requested        Reason = "REQUESTED"
	SettingsRejected Reason = "SETTINGS_REJECTED"
	DeliveryFailing  Reason = "DELIVERY_FAILING"
)

// The bounds of a batch, and its size when a caller names none.
const (
	DefaultBatch = 100
	largestBatch = 1000
)

// Destination is a collector. Headers are in lower case and sorted. Their
// values are there only when one destination was read. Rejections counts the
// answers in a row that refused its settings, and Version the changes of its
// settings and state.
type Destination struct {
	ID             kernel.ULID
	Account        kernel.AccountID
	Endpoint       string
	HeaderNames    []string
	Headers        []webhooks.Header
	BatchSize      int
	Paused         Reason
	PauseError     *Failure
	Rejections     int
	CreatedAt      time.Time
	StateChangedAt time.Time
	DeliveredAt    *time.Time
	Version        int64
}

func (d Destination) line() shipping.Line {
	return shipping.Line{Account: d.Account, Receiver: d.ID, Kind: shipping.ToDestination}
}

// Failure is a request the collector refused or did not answer, for which
// Status is 0. Message holds no secret of the destination's.
type Failure struct {
	Status  int
	Message string
	At      time.Time
}

func (f *Failure) Error() string {
	if f.Status == 0 {
		return f.Message
	}
	return fmt.Sprintf("HTTP %d: %s", f.Status, f.Message)
}

// ErrNotFound is a destination the account does not have.
var ErrNotFound = errors.New("no such audit trail destination")

// ErrChanged is a destination another caller changed while its new settings
// were tried.
var ErrChanged = errors.New("the audit trail destination was changed meanwhile")

// Input is a new destination. A nil BatchSize is DefaultBatch.
type Input struct {
	Endpoint  string
	Headers   []webhooks.Header
	BatchSize *int32
}

// Update changes the settings it names. A name in both Set and Remove is
// set.
type Update struct {
	Endpoint  *string
	BatchSize *int32
	Set       []webhooks.Header
	Remove    []string
}

// Store keeps destinations. Its writes join the caller's transaction.
type Store interface {
	// Destinations are account's, oldest first, without header values.
	Destinations(ctx context.Context, account kernel.AccountID) ([]Destination, error)
	Destination(ctx context.Context, account kernel.AccountID, id kernel.ULID, lock webhooks.Lock) (Destination, error)
	CreateDestination(ctx context.Context, d Destination) error
	// WriteDestination writes everything but d's time of the last delivery.
	WriteDestination(ctx context.Context, d Destination) error
	// DeleteDestination also ends its place in the trail.
	DeleteDestination(ctx context.Context, account kernel.AccountID, id kernel.ULID) error
	// Delivered records a delivery at at, which ends a row of rejections.
	Delivered(ctx context.Context, account kernel.AccountID, id kernel.ULID, at time.Time) error
	// StartLine ships to l from the next entry of the transaction on.
	StartLine(ctx context.Context, l shipping.Line) error
	// HoldLine ships nothing to l and keeps its place, or goes on from there with
	// a first attempt.
	HoldLine(ctx context.Context, l shipping.Line, held bool) error
}

// fixed are the headers that describe the request itself.
var fixed = []string{"connection", "content-encoding", "content-length", "content-type", "host", "trailer", "transfer-encoding"}

func checkHeaders(under string, headers []webhooks.Header) []kernel.FieldError {
	errs := webhooks.CheckHeaders(under, headers)
	for i, h := range headers {
		if slices.Contains(fixed, strings.ToLower(h.Name)) {
			errs = append(errs, kernel.FieldError{
				Pointer: fmt.Sprintf("%s/entries/%d/key", under, i), Reason: kernel.ReasonFormat,
				Message: fmt.Sprintf("the header %q is set by infraweave", h.Name),
			})
		}
	}
	return errs
}

func checkBatch(size int32) []kernel.FieldError {
	if size >= 1 && size <= largestBatch {
		return nil
	}
	return []kernel.FieldError{{Pointer: "/batchSize", Reason: kernel.ReasonFormat, Message: fmt.Sprintf("batchSize must be between 1 and %d", largestBatch)}}
}

func refuse(errs []kernel.FieldError) error {
	if len(errs) == 0 {
		return nil
	}
	return &kernel.Invalid{Detail: "The audit trail destination is refused.", Errors: errs}
}

// lower is headers by their names in lower case, sorted. The last of a name
// counts.
func lower(headers []webhooks.Header) []webhooks.Header {
	var out []webhooks.Header
	for _, h := range headers {
		h.Name = strings.ToLower(h.Name)
		out = webhooks.Merge(out, []webhooks.Header{h})
	}
	slices.SortFunc(out, func(a, b webhooks.Header) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func names(headers []webhooks.Header) []string {
	out := make([]string, 0, len(headers))
	for _, h := range headers {
		out = append(out, h.Name)
	}
	return out
}

// with is d with the settings u names, and whether its collector has to take
// a test event first. A header is sent to another server only when the
// caller gives it again.
func (d Destination) with(u Update) (out Destination, test bool, err error) {
	var errs []kernel.FieldError
	out = d
	if u.BatchSize != nil {
		errs = append(errs, checkBatch(*u.BatchSize)...)
		out.BatchSize = int(*u.BatchSize)
	}
	errs = append(errs, checkHeaders("/setHeaders", u.Set)...)
	set := lower(u.Set)
	given := names(set)
	var kept []webhooks.Header
	for _, h := range d.Headers {
		if !slices.ContainsFunc(u.Remove, func(name string) bool { return strings.EqualFold(name, h.Name) }) {
			kept = append(kept, h)
		}
	}
	out.Headers = lower(webhooks.Merge(kept, set))
	out.HeaderNames = names(out.Headers)
	if u.Endpoint != nil {
		if e := webhooks.CheckEndpoint(*u.Endpoint); e != nil {
			errs = append(errs, *e)
		} else if server(*u.Endpoint) != server(d.Endpoint) {
			for _, name := range out.HeaderNames {
				if !slices.Contains(given, name) {
					errs = append(errs, kernel.FieldError{
						Pointer: "/setHeaders", Reason: kernel.ReasonRequired,
						Message: fmt.Sprintf("the endpoint moves to another server, so the header %q must be given again or removed", name),
					})
				}
			}
		}
		out.Endpoint = *u.Endpoint
	}
	test = out.Endpoint != d.Endpoint || len(set) > 0 || len(kept) != len(d.Headers)
	return out, test, refuse(errs)
}

// server is the scheme, host and port of endpoint.
func server(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}
