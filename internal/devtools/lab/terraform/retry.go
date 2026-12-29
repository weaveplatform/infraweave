package terraform

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

const (
	// RetryAttempts is how many times Retrier.Do runs an attempt whose
	// failures a later one can pass.
	RetryAttempts = 3
	// RetryWait is the wait before the second attempt, doubled before the
	// third, unless the service names a longer one.
	RetryWait = 30 * time.Second
)

// ErrFinal marks a failure no other attempt may follow, whatever caused it.
var ErrFinal = errors.New("no other attempt is made")

// ErrRetryWait is returned when the wait a service asks for is longer
// than the time an operation has left.
var ErrRetryWait = errors.New("the wait before another attempt is longer than the time left")

// Retry says why a failure can pass on a later attempt and the least time
// the service asked to wait, zero when it named none.
type Retry struct {
	Reason string
	Wait   time.Duration
}

// The reasons of a Retry.
const (
	reasonRateLimit   = "the service limits the request rate"
	reasonService     = "the service or the connection failed"
	reasonCreated     = "a resource this apply created is not readable yet"
	reasonPropagation = "a new identity has not propagated yet"
	reasonStartup     = "Cloud Run did not count the service's instances as started"
)

// serviceMarks are the marks of a failure a service or the network causes:
// a server error, a reset or timed out connection, the bare "(failed)" a
// push rejected mid-stream reports, and a resource whose read straight
// after its create found nothing.
var serviceMarks = []string{
	"500 Internal Server Error", "502 Bad Gateway", "503 Service Unavailable", "504 Gateway Timeout",
	"status code 500", "status code 502", "status code 503", "status code 504",
	"HTTP 500", "HTTP 502", "HTTP 503", "HTTP 504", "Internal Server Error",
	"connection reset by peer", "i/o timeout", "TLS handshake timeout", "unexpected EOF",
	"(failed)", "the remote end hung up unexpectedly",
	"Root object was present, but now absent",
}

// propagationMarks are the marks of a request that names an identity the
// cloud created and has yet to replicate. A plain refusal, such as
// AccessDenied, is none: it is also what a missing grant answers.
var propagationMarks = []string{
	"cannot be assumed by", "Invalid principal in policy",
	"PrincipalNotFound", "NoBackingApplicationObject", "Request_ResourceNotFound",
}

// startupMark is Cloud Run's answer when a new service's startup probes time
// out. Cloud Run also gives it for a service whose every instance passed its
// probe, when it started more instances than the service allows, and the next
// create usually passes. A container that exits or never listens gets another
// message, which is final.
const startupMark = "Container failed to become healthy. Startup probes timed out"

var (
	rateLimit = regexp.MustCompile(`(?i)(?:: |error |status(?: code)?[ :=]+|http )429\b|rate limit|too many requests|throttling|RequestLimitExceeded`)
	// rateReset and retryAfter are the waits services name: go-github's
	// "[rate reset in 12m34s]" and "retry after 30s".
	rateReset  = regexp.MustCompile(`(?i)rate reset in ((?:\d+h)?(?:\d+m)?(?:\d+s)?)`)
	retryAfter = regexp.MustCompile(`(?i)(?:retry[ -]after|try again in):? (\d+)`)
	absent     = regexp.MustCompile(`(?i)(?:: |error |status(?: code)?[ :=]+|http )404\b|couldn't find resource`)
	// create is a request that makes a resource: its 404 says the parent is
	// missing or hidden from the credential, which waiting does not change.
	create = regexp.MustCompile(`\bPOST https?://`)
)

// Retryable reports whether err is a Terraform failure a later attempt can
// pass, which it is only when every error Terraform printed is one. A 404
// counts only for a resource the same command was creating, on a request
// other than its create: any other 404, and every refusal, is final.
func Retryable(err error) (Retry, bool) {
	var f *Failure
	if errors.Is(err, ErrFinal) || !errors.As(err, &f) {
		return Retry{}, false
	}
	if len(f.Errors) < 2 {
		if len(f.Errors) == 1 {
			if r, ok := retryable(f.Errors[0].Text, f.Errors[0].Creating); ok {
				return r, true
			}
		}
		// A provisioner's output, which holds a failed push's marks,
		// precedes the one error.
		return Retry{Reason: reasonService}, marked(f.Summary+"\n"+strings.Join(f.Excerpt, "\n"), serviceMarks)
	}
	var all Retry
	for _, e := range f.Errors {
		r, ok := retryable(e.Text, e.Creating)
		if !ok {
			return Retry{}, false
		}
		if all.Reason == "" || r.Wait > all.Wait {
			all = r
		}
	}
	return all, true
}

func marked(text string, marks []string) bool {
	return slices.ContainsFunc(marks, func(mark string) bool { return strings.Contains(text, mark) })
}

func retryable(text string, creating bool) (Retry, bool) {
	switch {
	case rateLimit.MatchString(text):
		return Retry{Reason: reasonRateLimit, Wait: asked(text)}, true
	case marked(text, serviceMarks):
		return Retry{Reason: reasonService}, true
	case creating && absent.MatchString(text) && !create.MatchString(text):
		return Retry{Reason: reasonCreated}, true
	case marked(text, propagationMarks):
		return Retry{Reason: reasonPropagation}, true
	case strings.Contains(text, startupMark):
		return Retry{Reason: reasonStartup}, true
	}
	return Retry{}, false
}

// asked is the wait text names, zero when it names none.
func asked(text string) time.Duration {
	if m := rateReset.FindStringSubmatch(text); m != nil {
		if d, err := time.ParseDuration(m[1]); err == nil {
			return d
		}
	}
	if m := retryAfter.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

// Retrier runs an operation again while Retryable says a later attempt can
// pass.
type Retrier struct {
	// Now is the clock; Wait waits, or fails once its context ends.
	Now  func() time.Time
	Wait func(ctx context.Context, d time.Duration) error
	// Line, when set, receives one line for each attempt that is followed
	// by another.
	Line func(message string)
}

// Do runs attempt up to RetryAttempts times within bound, all attempts and
// waits together, handing each the time it has left; a bound of zero does
// not limit them. It waits RetryWait, doubled each time, or as long as the
// service asks when that is longer, and stops at once when that wait
// outlasts the bound.
func (r Retrier) Do(ctx context.Context, bound time.Duration, attempt func(left time.Duration) error) error {
	started, left, wait := r.Now(), bound, RetryWait
	for n := 1; ; n++ {
		err := attempt(left)
		if err == nil {
			return nil
		}
		again, ok := Retryable(err)
		if !ok || n == RetryAttempts {
			if n > 1 {
				return fmt.Errorf("after %d attempts: %w", n, err)
			}
			return err
		}
		pause := max(wait, again.Wait)
		if bound > 0 {
			if left = bound - r.Now().Sub(started) - pause; left <= 0 {
				return fmt.Errorf("%w (%s): %w", ErrRetryWait, evidence.Duration(pause), err)
			}
		}
		if r.Line != nil {
			r.Line(fmt.Sprintf("attempt %d of %d failed: %s; trying again in %s", n, RetryAttempts, again.Reason, evidence.Duration(pause)))
		}
		if werr := r.Wait(ctx, pause); werr != nil {
			return errors.Join(err, werr)
		}
		wait *= 2
	}
}
