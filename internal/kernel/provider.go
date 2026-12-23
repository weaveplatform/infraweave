package kernel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
)

// ProviderFailure is a version control provider refusing or failing a
// call: the provider's name, the HTTP status it answered, zero when it
// gave no answer, and its own message. An adapter wraps one beside the
// error it classifies the failure as, and the HTTP layer answers a
// request that met it with Detail, so whoever sent the request reads
// what the provider said. Message never holds a credential or a URL.
type ProviderFailure struct {
	Provider string
	Status   int
	Message  string

	late bool
}

// NoAnswer is the ProviderFailure of a call err ended before provider
// answered. It keeps of err only whether time ran out: a transport's
// error names addresses, which are for the server's operator alone.
func NoAnswer(provider string, err error) *ProviderFailure {
	timeout, ok := errors.AsType[net.Error](err)
	return &ProviderFailure{Provider: provider, late: errors.Is(err, context.DeadlineExceeded) || ok && timeout.Timeout()}
}

// Detail is the failure in one line without a final period.
func (f *ProviderFailure) Detail() string {
	status := strconv.Itoa(f.Status)
	switch {
	case f.late:
		return f.Provider + " did not answer in time"
	case f.Status == 0:
		return f.Provider + " did not answer"
	case f.Message != "":
		return fmt.Sprintf("%s answered %s", f.Provider, Refusal(status, f.Message))
	case http.StatusText(f.Status) != "":
		status += " " + http.StatusText(f.Status)
	}
	return fmt.Sprintf("%s answered %s", f.Provider, status)
}

func (f *ProviderFailure) Error() string { return f.Detail() }

// Transient reports whether the same call may succeed at once: the
// provider failed or dropped it. A call that ran out of time is not, as
// another would spend the caller's time again.
func (f *ProviderFailure) Transient() bool {
	switch f.Status {
	case 0:
		return !f.late
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
