package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// GCPIntegration is a stack's Google Cloud integration: the service
// account the installation created for the stack in its own project,
// whose access tokens, with TokenScopes, the stack's runs receive.
// Worker and WorkloadIdentityProvider describe an integration whose
// stack's private worker generates the token instead; every integration
// the server mints for has Worker false and no provider.
type GCPIntegration struct {
	Account                  kernel.AccountID
	Stack                    kernel.ULID
	Worker                   bool
	ServiceAccountEmail      string
	ServiceAccountUniqueID   string
	TokenScopes              []string
	WorkloadIdentityProvider string
	Created                  time.Time
	Updated                  time.Time
	Version                  int64
}

// GCPInput is what a create of a stack's Google Cloud integration sets.
type GCPInput struct {
	TokenScopes []string
}

// ServiceAccount is a Google service account the installation created:
// its email and the unique ID Google Cloud gave it.
type ServiceAccount struct {
	Email    string
	UniqueID string
}

// AccessToken is an OAuth access token Google Cloud issued for a service
// account, and when it expires.
type AccessToken struct {
	Value   string
	Expires time.Time
}

// ServiceAccounts is the installation's Google Cloud identity in its project:
// Create creates the service account accountID, or reads it back when it
// exists already; Delete deletes one by its email, one already gone
// included; Token mints an access token of the account email with scopes,
// valid for lifetime. Each answers a *GCPRefused when Google Cloud refuses or
// fails the call; none holds a token in its error.
type ServiceAccounts interface {
	Create(ctx context.Context, accountID, displayName, description string) (ServiceAccount, error)
	Delete(ctx context.Context, email string) error
	Token(ctx context.Context, email string, scopes []string, lifetime time.Duration) (AccessToken, error)
}

// GCPRefused is Google Cloud refusing or failing a call of the installation's:
// the HTTP status, zero when no answer came, and Google's error.status,
// such as PERMISSION_DENIED, or the OAuth error of a refused token
// exchange. Err says what failed; neither holds a token.
type GCPRefused struct {
	Status int
	Reason string
	Err    error
}

func (e *GCPRefused) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("cloud: Google Cloud did not answer: %v", e.Err)
	}
	return fmt.Sprintf("cloud: Google Cloud answered %d %s: %v", e.Status, e.Reason, e.Err)
}

func (e *GCPRefused) Unwrap() error { return e.Err }

// Detail is the refusal as a problem's detail names it: Google's status
// and error.status.
func (e *GCPRefused) Detail() string {
	if e.Status == 0 {
		return "Google Cloud did not answer"
	}
	if e.Reason == "" {
		return fmt.Sprintf("Google Cloud answered %d", e.Status)
	}
	return fmt.Sprintf("Google Cloud answered %d %s", e.Status, e.Reason)
}

// ErrGCPUnsupported reports an operation of a Google Cloud integration the
// installation cannot serve because cloud.gcp names no project to create
// service accounts in.
var ErrGCPUnsupported = errors.New("cloud: the installation has no Google Cloud project in cloud.gcp")

// GCPStore is what the service needs of the storage of Google Cloud
// integrations. Every method joins the transaction its context carries.
type GCPStore interface {
	// GetGCP reads the integration of acct's stack; ErrNotFound when it
	// has none.
	GetGCP(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) (GCPIntegration, error)
	// PutGCP writes i, replacing the stack's integration when it has one.
	PutGCP(ctx context.Context, i GCPIntegration) error
	// DeleteGCP deletes the integration of acct's stack, if any.
	DeleteGCP(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error
	// GCPOf reads the integrations of those of acct's stacks that have
	// one, keyed by stack ID.
	GCPOf(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]GCPIntegration, error)
	// OldestGCP reads up to n of acct's integrations, oldest first.
	OldestGCP(ctx context.Context, acct kernel.AccountID, n int) ([]GCPIntegration, error)
}

// The service account the installation creates for a stack: an account
// ID of GCPAccountPrefix and the stack's ULID in lower case, 29
// characters of the 30 Google Cloud allows, so a create retried after a lost
// answer names the same account; a display name of the stack's slug cut
// to GCPDisplayNameMax characters, Google's limit; and DisplayName's
// description, which names the account and the stack.
const (
	GCPAccountPrefix  = "iw-"
	GCPDisplayNameMax = 100
)

// GCPAccountID is the account ID of stack's service account.
func GCPAccountID(stack kernel.ULID) string {
	return GCPAccountPrefix + strings.ToLower(stack.String())
}

// GCPDisplayName is the display name of the service account of the stack
// whose slug is slug.
func GCPDisplayName(slug string) string {
	if len(slug) > GCPDisplayNameMax {
		return slug[:GCPDisplayNameMax]
	}
	return slug
}

// The token a phase receives: its lifetime, and how long after creating
// an account a 404 for it is taken for IAM's replication delay rather
// than a deleted account, retried every gcpRetryEvery for up to
// gcpRetryFor.
//
// ref: decision 0006 § "Google Cloud integration credentials"
const (
	GCPTokenLifetime = time.Hour
	gcpPropagation   = 2 * time.Minute
	gcpRetryFor      = 60 * time.Second
	gcpRetryEvery    = 2 * time.Second
)

// scopePrefix starts every OAuth scope of Google's APIs.
const scopePrefix = "https://www.googleapis.com/auth/"

// gcpInvalidDetail is the detail of an input the rules refuse.
const gcpInvalidDetail = "The Google Cloud integration is refused."

// checkScopes refuses scopes that are none, an empty or repeated one, or
// one that is not a Google Cloud API's OAuth scope.
func checkScopes(scopes []string) error {
	var errs []kernel.FieldError
	if len(scopes) == 0 {
		errs = append(errs, kernel.FieldError{
			Pointer: "/tokenScopes", Reason: kernel.ReasonRequired,
			Message: "A Google Cloud integration needs at least one token scope.",
		})
	}
	for n, sc := range scopes {
		at := fmt.Sprintf("/tokenScopes/%d", n)
		switch {
		case strings.TrimSpace(sc) == "":
			errs = append(errs, kernel.FieldError{Pointer: at, Reason: kernel.ReasonRequired, Message: "A token scope is not empty."})
		case !strings.HasPrefix(sc, scopePrefix) || len(sc) == len(scopePrefix) || strings.ContainsAny(sc, " \t\n"):
			errs = append(errs, kernel.FieldError{
				Pointer: at, Reason: kernel.ReasonFormat,
				Message: "A token scope is a Google Cloud API's OAuth scope, " + scopePrefix + "….",
			})
		case slices.Contains(scopes[:n], sc):
			errs = append(errs, kernel.FieldError{Pointer: at, Reason: kernel.ReasonRule, Message: "The token scope " + sc + " is repeated."})
		}
	}
	if len(errs) > 0 {
		return &kernel.Invalid{Detail: gcpInvalidDetail, Errors: errs}
	}
	return nil
}

// GCPEnabled reports whether the installation creates Google Cloud
// integrations: whether cloud.gcp names a project.
func (s *Service) GCPEnabled() bool { return s.sas != nil }

// SetGCP creates the Google Cloud integration of the stack slug, or
// replaces its scopes, and answers it. A stack without one gets a
// service account the installation creates in its project, named for the
// stack, which a create retried after a lost answer finds again; a stack
// with one keeps its account. The route has decided
// STACK_GCP_INTEGRATION_CREATE on the stack; its refusals point into
// stackIntegrationGcpCreate's body.
//
// ref: report 12 § "5. GCP service-account integration (deprecated)"
func (s *Service) SetGCP(ctx context.Context, p kernel.Principal, slug string, in GCPInput) (GCPIntegration, error) {
	if s.sas == nil {
		return GCPIntegration{}, ErrGCPUnsupported
	}
	if err := checkScopes(in.TokenScopes); err != nil {
		return GCPIntegration{}, err
	}
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return GCPIntegration{}, err
	}
	var created ServiceAccount
	if _, err := s.gcpStore.GetGCP(ctx, p.AccountID, st.ID); errors.Is(err, ErrNotFound) {
		account, err := s.accounts.Slug(ctx, p.AccountID)
		if err != nil {
			return GCPIntegration{}, err //nolint:wrapcheck // the access domain names the read
		}
		created, err = s.sas.Create(ctx, GCPAccountID(st.ID), GCPDisplayName(st.Slug), DisplayName(account, st.ID))
		if err != nil {
			return GCPIntegration{}, err //nolint:wrapcheck // the adapter's errors are the answers
		}
	} else if err != nil {
		return GCPIntegration{}, err //nolint:wrapcheck // the store names the read
	}
	var i GCPIntegration
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.holdStack(ctx, st); err != nil {
			return err
		}
		now := s.now()
		var err error
		i, err = s.gcpStore.GetGCP(ctx, p.AccountID, st.ID)
		switch {
		case errors.Is(err, ErrNotFound):
			if created.Email == "" {
				// The integration was deleted between the read and this
				// transaction, with the account; the create starts over.
				return &kernel.Invalid{Detail: "The stack's Google Cloud integration changed meanwhile; send the request again."}
			}
			i = GCPIntegration{
				Account: p.AccountID, Stack: st.ID, ServiceAccountEmail: created.Email,
				ServiceAccountUniqueID: created.UniqueID, Created: now,
			}
		case err != nil:
			return err //nolint:wrapcheck // the store names the read
		}
		i.TokenScopes = slices.Clone(in.TokenScopes)
		i.Updated = now
		i.Version++
		if err := s.gcpStore.PutGCP(ctx, i); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.auditGCP(ctx, p, GCPActionCreate, "CREATE", i, st)
	})
	if err != nil {
		return GCPIntegration{}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return i, nil
}

// DeleteGCP deletes the Google Cloud integration of the stack slug with
// its service account, the account first, so a Google Cloud failure keeps the
// integration for a retry, and answers it as it was; found is false when
// the stack has none. The route has decided STACK_GCP_INTEGRATION_DELETE
// on the stack.
func (s *Service) DeleteGCP(ctx context.Context, p kernel.Principal, slug string) (GCPIntegration, bool, error) {
	if s.sas == nil {
		return GCPIntegration{}, false, ErrGCPUnsupported
	}
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return GCPIntegration{}, false, err
	}
	i, err := s.gcpStore.GetGCP(ctx, p.AccountID, st.ID)
	if errors.Is(err, ErrNotFound) {
		return GCPIntegration{}, false, nil
	} else if err != nil {
		return GCPIntegration{}, false, err //nolint:wrapcheck // the store names the read
	}
	if err := s.deleteAccount(ctx, i); err != nil {
		return GCPIntegration{}, false, err
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.gcpStore.DeleteGCP(ctx, p.AccountID, st.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.auditGCP(ctx, p, GCPActionDelete, "DELETE", i, st)
	})
	return i, err == nil, err //nolint:wrapcheck // each step in the transaction names itself
}

// deleteAccount deletes i's service account, which the installation
// created unless the stack's worker generates its tokens. Without
// cloud.gcp the installation cannot reach it, so the integration goes
// alone.
func (s *Service) deleteAccount(ctx context.Context, i GCPIntegration) error {
	if i.Worker || s.sas == nil {
		return nil
	}
	return s.sas.Delete(ctx, i.ServiceAccountEmail) //nolint:wrapcheck // the adapter's errors are the answers
}

// GCPForStack reads the Google Cloud integration of acct's stack; found
// is false when it has none.
func (s *Service) GCPForStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) (GCPIntegration, bool, error) {
	i, err := s.gcpStore.GetGCP(ctx, acct, stack)
	if errors.Is(err, ErrNotFound) {
		return GCPIntegration{}, false, nil
	}
	return i, err == nil, err //nolint:wrapcheck // the store names the read
}

// gcpPhase is the variable a phase of the stack st receives of its
// Google Cloud integration: GOOGLE_OAUTH_ACCESS_TOKEN, a token the server mints
// now for the integration's account with its scopes, for one hour, on
// either side, and keeps nowhere; nothing when the stack has none, or its
// worker generates the token. Google Cloud refusing the token is a
// *kernel.Invalid naming the integration, Google's status and
// error.status, which fails the run in preparation.
//
// ref: decision 0006 § "Google Cloud integration credentials"
func (s *Service) gcpPhase(ctx context.Context, acct kernel.AccountID, st stacksapi.Stack) ([]cloudapi.Variable, error) {
	i, found, err := s.GCPForStack(ctx, acct, st.ID)
	if err != nil || !found || i.Worker {
		return nil, err
	}
	prefix := fmt.Sprintf("Google Cloud integration of stack %s could not mint a token for %s", st.Slug, i.ServiceAccountEmail)
	if s.sas == nil {
		return nil, &kernel.Invalid{Detail: prefix + ": the installation has no Google Cloud project in cloud.gcp."}
	}
	tok, err := s.mint(ctx, i)
	if refused, ok := errors.AsType[*GCPRefused](err); ok {
		return nil, &kernel.Invalid{Detail: prefix + ": " + refused.Detail() + "."}
	} else if err != nil {
		return nil, err
	}
	return []cloudapi.Variable{{Name: cloudapi.GCPAccessToken, Value: tok.Value, Secret: true}}, nil
}

// mint is a token of i's account. IAM is eventually consistent, so a 404
// for an account created less than gcpPropagation ago is retried every
// gcpRetryEvery for up to gcpRetryFor.
func (s *Service) mint(ctx context.Context, i GCPIntegration) (AccessToken, error) {
	start := s.now()
	for {
		tok, err := s.sas.Token(ctx, i.ServiceAccountEmail, i.TokenScopes, GCPTokenLifetime)
		refused, ok := errors.AsType[*GCPRefused](err)
		if !ok || refused.Status != http.StatusNotFound || s.now().Sub(i.Created) >= gcpPropagation ||
			s.now().Sub(start) >= gcpRetryFor {
			return tok, err //nolint:wrapcheck // the adapter's errors are the answers
		}
		if err := s.wait(ctx, gcpRetryEvery); err != nil {
			return AccessToken{}, err
		}
	}
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("cloud: waiting for the service account: %w", context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// gcpVariables adds GOOGLE_OAUTH_ACCESS_TOKEN to out for each of stacks
// whose Google Cloud integration the server mints tokens for.
func (s *Service) gcpVariables(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID, out map[kernel.ULID][]string) error {
	all, err := s.gcpStore.GCPOf(ctx, acct, stacks)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for id, i := range all {
		if !i.Worker {
			out[id] = append(out[id], cloudapi.GCPVariables()...)
		}
	}
	return nil
}

// deleteStackGCP deletes the Google Cloud integration of the stack st as
// the stack is deleted, in the transaction ctx carries, and its service
// account once that commits. The transaction may end a run's destroy, so
// Google Cloud is not asked inside it; an account Google Cloud fails to delete is
// left in the installation's project, named for the stack's ULID, for the
// operator to delete.
func (s *Service) deleteStackGCP(ctx context.Context, st stacksapi.Stack) error {
	i, found, err := s.GCPForStack(ctx, st.Account, st.ID)
	if err != nil || !found {
		return err
	}
	if err := s.gcpStore.DeleteGCP(ctx, st.Account, st.ID); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	tx.AfterCommit(ctx, func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonTimeout)
		defer cancel()
		_ = s.deleteAccount(ctx, i) // the stack is gone; the account's name says whose it was
	})
	return nil
}

// PurgeGCP deletes up to batch of the deleted account acct's Google Cloud
// integrations with their service accounts, and reports true once none is
// left. A service account Google Cloud fails to delete fails the purge, which
// runs again.
func (s *Service) PurgeGCP(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	all, err := s.gcpStore.OldestGCP(ctx, acct, batch)
	if err != nil || len(all) == 0 {
		return err == nil, err //nolint:wrapcheck // the store names the read
	}
	for _, i := range all {
		if err := s.deleteAccount(ctx, i); err != nil {
			return false, err
		}
		if err := s.gcpStore.DeleteGCP(ctx, acct, i.Stack); err != nil {
			return false, err //nolint:wrapcheck // the store names the write
		}
	}
	return false, nil
}

// The audit trail's actions of a stack's Google Cloud integration's
// writes, on the stack's resource type.
const (
	GCPActionCreate = "stack.gcp_integration_create"
	GCPActionDelete = "stack.gcp_integration_delete"
)

// auditGCP records p's action on the integration i of the stack st, in
// the caller's transaction: its account and scopes, never a token.
func (s *Service) auditGCP(ctx context.Context, p kernel.Principal, action, event string, i GCPIntegration, st stacksapi.Stack) error {
	// The metadata and the body are plain fields, so they always encode.
	meta, _ := json.Marshal(struct {
		Slug                string `json:"slug"`
		ServiceAccountEmail string `json:"serviceAccountEmail"`
	}{st.Slug, i.ServiceAccountEmail})
	body, _ := json.Marshal(struct {
		TokenScopes []string `json:"tokenScopes"`
	}{i.TokenScopes})
	return s.store.Audit(ctx, kernel.AuditEntry{ //nolint:wrapcheck // the store names the write
		AccountID: p.AccountID.ULID,
		Actor:     actorOf(p),
		Action:    action,
		EventType: event,
		AffectedResource: kernel.AuditResource{
			Type: resourceStack, ID: st.ID.String(), Metadata: meta,
		},
		Body: body,
	})
}

// GCPIntegrations are the Google Cloud integrations of those of acct's
// stacks that have one, keyed by stack ID, as the stack view shows them.
func (s *Service) GCPIntegrations(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.GCPIntegration, error) {
	all, err := s.gcpStore.GCPOf(ctx, acct, stacks)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make(map[kernel.ULID]stacksapi.GCPIntegration, len(all))
	for id, i := range all {
		out[id] = stacksapi.GCPIntegration{ServiceAccountEmail: i.ServiceAccountEmail, TokenScopes: slices.Clone(i.TokenScopes)}
	}
	return out, nil
}

// noGCP is the storage of a service constructed without one: it holds no
// Google Cloud integration and refuses to store one.
type noGCP struct{}

var errNoGCPStore = errors.New("cloud: the service stores no Google Cloud integration")

func (noGCP) GetGCP(context.Context, kernel.AccountID, kernel.ULID) (GCPIntegration, error) {
	return GCPIntegration{}, ErrNotFound
}

func (noGCP) PutGCP(context.Context, GCPIntegration) error                   { return errNoGCPStore }
func (noGCP) DeleteGCP(context.Context, kernel.AccountID, kernel.ULID) error { return nil }
func (noGCP) GCPOf(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]GCPIntegration, error) {
	return map[kernel.ULID]GCPIntegration{}, nil
}

func (noGCP) OldestGCP(context.Context, kernel.AccountID, int) ([]GCPIntegration, error) {
	return nil, nil
}
