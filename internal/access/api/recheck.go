package api

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// The refusals of a Recheck.
var (
	// ErrCredentialEnded reports a credential that no longer authenticates.
	ErrCredentialEnded = errors.New("the credential expired or was revoked")
	// ErrNotAllowed reports an operation its caller may no longer perform.
	ErrNotAllowed = errors.New("the caller may no longer perform the operation")
)

// Reauthenticate authenticates a request's credential again: the principal it
// acts as now, and when it expires, or ErrCredentialEnded.
type Reauthenticate func(context.Context) (kernel.Principal, time.Time, error)

// Redecide decides a request's operation again for a principal, answering
// ErrNotAllowed when it may no longer perform it.
type Redecide func(context.Context, kernel.Principal) error

type (
	reauthenticateKey struct{}
	redecideKey       struct{}
)

// WithReauthenticate is ctx carrying f, which Authenticator's middleware sets.
func WithReauthenticate(ctx context.Context, f Reauthenticate) context.Context {
	return context.WithValue(ctx, reauthenticateKey{}, f)
}

// WithRedecide is ctx carrying f, which Requirer's middleware sets.
func WithRedecide(ctx context.Context, f Redecide) context.Context {
	return context.WithValue(ctx, redecideKey{}, f)
}

// Recheck repeats, for an answer that takes longer than a request, what
// admitted the request that ctx is of: the credential's authentication, and
// then the operation's decision. The principal and the expiry are answered
// with ErrNotAllowed too. A request that none admitted is ErrCredentialEnded.
func Recheck(ctx context.Context) (kernel.Principal, time.Time, error) {
	again, ok := ctx.Value(reauthenticateKey{}).(Reauthenticate)
	if !ok {
		return kernel.Principal{}, time.Time{}, ErrCredentialEnded
	}
	p, expires, err := again(ctx)
	if err != nil {
		return kernel.Principal{}, time.Time{}, err
	}
	decide, ok := ctx.Value(redecideKey{}).(Redecide)
	if !ok {
		return p, expires, ErrNotAllowed
	}
	return p, expires, decide(ctx, p)
}
