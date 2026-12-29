package core

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Entra ID is eventually consistent, and gives an application-only caller,
// as the installation is, no session consistency: a call on an application
// just created may reach a replica that does not hold it yet, a 404, or,
// as far as Graph's answers show, one that does not yet hold that the
// installation owns it. Application.ReadWrite.OwnedBy grants a call on an
// owned application alone, so that replica answers the 403 a missing
// permission also gets. Either answer on an application younger than
// azurePropagation is retried every azureRetryEvery for up to
// azureRetryFor; on an older one it is final at once, so a permission the
// installation lacks is not hidden. azureRetryFor leaves the request time
// to answer within the server's 60s default write timeout.
//
// ref: https://learn.microsoft.com/en-us/entra/architecture/architecture § "Data consistency"
// ref: https://learn.microsoft.com/en-us/graph/permissions-reference § "Application.ReadWrite.OwnedBy"
const (
	azurePropagation = 2 * time.Minute
	azureRetryFor    = 30 * time.Second
	azureRetryEvery  = 2 * time.Second
)

// graphDenied is Graph's code of a 403 for a call the caller may not make
// on the object, whether for its permissions or for not owning it.
const graphDenied = "Authorization_RequestDenied"

// replicating reports whether err may be Entra not having replicated an
// application just created.
func replicating(err error) bool {
	f, ok := errors.AsType[*GraphFailure](err)
	return ok && !f.SignIn &&
		(f.Status == http.StatusNotFound || f.Status == http.StatusForbidden && f.Code == graphDenied)
}

// secretRetryFor is how long a handover waits for Entra to know a new client
// secret. The worker gives up on a handover after 30 seconds, and the role a
// stack's AWS integration assumes is still to come within them.
const secretRetryFor = 20 * time.Second

// secretUnknown reports whether err is Entra refusing a client secret as one
// it does not hold, which a replica also answers before a secret Graph just
// added reaches it.
//
// ref: https://learn.microsoft.com/en-us/entra/architecture/architecture § "Data consistency"
func secretUnknown(err error) bool {
	f, ok := errors.AsType[*GraphFailure](err)
	return ok && f.Code == "AADSTS7000215"
}

// youngApplications is the Graph client for one application created at
// created: each call on it waits out Entra's replication of it.
type youngApplications struct {
	Applications
	s       *Service
	created time.Time
}

// appsOf is the Graph client for the calls on an application created at
// created. Its caller has checked that the installation has one.
func (s *Service) appsOf(created time.Time) Applications {
	return youngApplications{Applications: s.apps, s: s, created: created}
}

// replicated calls try until it succeeds or fails for another reason than
// replication, answering its last failure rather than a wait's.
func (y youngApplications) replicated(ctx context.Context, try func() error) error {
	start := y.s.now()
	for waited := time.Duration(0); ; waited += azureRetryEvery {
		err := try()
		now := y.s.now()
		if err == nil || !replicating(err) || now.Sub(y.created) >= azurePropagation ||
			max(waited, now.Sub(start)) >= azureRetryFor || y.s.wait(ctx, azureRetryEvery) != nil {
			return err
		}
	}
}

func (y youngApplications) Delete(ctx context.Context, id string) error {
	return y.replicated(ctx, func() error { return y.Applications.Delete(ctx, id) })
}

func (y youngApplications) AddPassword(ctx context.Context, id string, expires time.Time) (pw ClientSecret, err error) {
	err = y.replicated(ctx, func() error {
		pw, err = y.Applications.AddPassword(ctx, id, expires)
		return err //nolint:wrapcheck // the adapter's errors are the answers
	})
	return pw, err //nolint:wrapcheck // as above
}

func (y youngApplications) RemovePassword(ctx context.Context, id, key string) error {
	return y.replicated(ctx, func() error { return y.Applications.RemovePassword(ctx, id, key) })
}

func (y youngApplications) Passwords(ctx context.Context, id string) (keys []string, err error) {
	err = y.replicated(ctx, func() error {
		keys, err = y.Applications.Passwords(ctx, id)
		return err //nolint:wrapcheck // the adapter's errors are the answers
	})
	return keys, err //nolint:wrapcheck // as above
}

func (y youngApplications) FederatedCredentials(ctx context.Context, id string) (held []FederatedCredential, err error) {
	err = y.replicated(ctx, func() error {
		held, err = y.Applications.FederatedCredentials(ctx, id)
		return err //nolint:wrapcheck // the adapter's errors are the answers
	})
	return held, err //nolint:wrapcheck // as above
}

func (y youngApplications) AddFederatedCredential(ctx context.Context, id string, c FederatedCredential) error {
	return y.replicated(ctx, func() error { return y.Applications.AddFederatedCredential(ctx, id, c) })
}

func (y youngApplications) DeleteFederatedCredential(ctx context.Context, id, name string) error {
	return y.replicated(ctx, func() error { return y.Applications.DeleteFederatedCredential(ctx, id, name) })
}
