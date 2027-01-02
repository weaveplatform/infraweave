package integration

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// GCPIntegration is a stack's Google Cloud integration: the service
// account whose access tokens, with TokenScopes, the stack's runs
// receive. The server mints them for an account the installation created
// for the stack in its own project, whose unique ID it keeps, when Worker
// is false; when Worker is true the stack's private worker generates them
// for the customer's own account, exchanging its pool's identity through
// the customer's WorkloadIdentityProvider, requesting an Azure managed
// identity's token for Audience.
type GCPIntegration struct {
	Account                  kernel.AccountID
	Stack                    kernel.ULID
	Worker                   bool
	ServiceAccountEmail      string
	ServiceAccountUniqueID   string
	TokenScopes              []string
	WorkloadIdentityProvider string
	Audience                 string
	Created                  time.Time
	Updated                  time.Time
	Version                  int64
}

// GCPInput is what a create of a stack's Google Cloud integration sets:
// its scopes, and with Worker, the customer's provider and service
// account and the audience of an Azure managed identity's token, which
// the server-minted mode refuses.
type GCPInput struct {
	TokenScopes              []string
	Worker                   bool
	WorkloadIdentityProvider string
	ServiceAccountEmail      string
	Audience                 string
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
// Create creates the service account accountID, answering the email alone
// of one that exists already; Get reads one by its email; Delete deletes
// one by its email, one already gone included; Token mints an access token
// of the account email with scopes, valid for lifetime. Each answers a
// *GCPRefused when Google Cloud refuses or fails the call; none holds a
// token in its error.
type ServiceAccounts interface {
	Create(ctx context.Context, accountID, displayName, description string) (ServiceAccount, error)
	Get(ctx context.Context, email string) (ServiceAccount, error)
	Delete(ctx context.Context, email string) error
	Token(ctx context.Context, email string, scopes []string, lifetime time.Duration) (AccessToken, error)
}

// GCPRefused is Google Cloud refusing or failing a call of the installation's:
// the HTTP status, zero when no answer came, and Google's error.status,
// such as PERMISSION_DENIED, or the OAuth error of a refused token
// exchange. Message is Google's own, and Err says what failed; none holds
// a token.
type GCPRefused struct {
	Status  int
	Reason  string
	Message string
	Err     error
}

func (e *GCPRefused) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("cloud: Google Cloud did not answer: %v", e.Err)
	}
	return fmt.Sprintf("cloud: Google Cloud answered %d %s: %v", e.Status, e.Reason, e.Err)
}

func (e *GCPRefused) Unwrap() error { return e.Err }

// Detail is the refusal as a problem's detail names it: Google's status,
// error.status and message.
func (e *GCPRefused) Detail() string {
	if e.Status == 0 {
		return "Google Cloud did not answer"
	}
	if e.Reason == "" {
		return "Google Cloud answered " + kernel.Refusal(strconv.Itoa(e.Status), e.Message)
	}
	return fmt.Sprintf("Google Cloud answered %d %s", e.Status, kernel.Refusal(e.Reason, e.Message))
}

// GCPUnreadable is a service account the installation created and cannot
// read: Refused is the last answer of Google Cloud, 404 for an account IAM
// has not replicated within gcpReadableFor.
type GCPUnreadable struct {
	Email   string
	Refused *GCPRefused
}

func (e *GCPUnreadable) Error() string {
	return "cloud: service account " + e.Email + " cannot be read: " + e.Refused.Error()
}

func (e *GCPUnreadable) Unwrap() error { return e.Refused }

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

// gcpReadableFor bounds a create's calls to Google Cloud, the wait for the
// account to be readable included. It leaves the answer 15 of the 60
// seconds httpkit/serve gives a response, past which the connection
// closes with no answer.
//
// ref: decision 0006 § "Google Cloud integration credentials"
const gcpReadableFor = 45 * time.Second

// scopePrefix starts every OAuth scope of Google's APIs.
const scopePrefix = "https://www.googleapis.com/auth/"

// gcpInvalidDetail is the detail of an input the rules refuse.
const gcpInvalidDetail = "The Google Cloud integration is refused."

// scopeErrors are the refusals of scopes that are none, an empty or
// repeated one, or one that is not a Google Cloud API's OAuth scope.
func scopeErrors(scopes []string) []kernel.FieldError {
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
	return errs
}

// gcpProvider is a workload identity pool provider's full resource name,
// with the pool and provider IDs Google Cloud allows: 4 to 32 lower-case
// letters, digits and hyphens.
var gcpProvider = regexp.MustCompile(`^projects/\d+/locations/global/workloadIdentityPools/[a-z0-9-]{4,32}/providers/[a-z0-9-]{4,32}$`)

// gcpEmail is a service account's email: an account ID, an @ and a domain,
// with no space.
var gcpEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// checkGCP refuses in's scopes as scopeErrors does, and its
// worker-generated members by its mode: a provider that is no provider's
// full resource name, an email that is none, or an audience with a space
// in the worker-generated mode, where the provider and the email are
// required; any of the three in the server-minted mode.
func checkGCP(in GCPInput) error {
	errs := scopeErrors(in.TokenScopes)
	if !in.Worker {
		for _, m := range []struct{ name, value string }{
			{"workloadIdentityProvider", in.WorkloadIdentityProvider},
			{"serviceAccountEmail", in.ServiceAccountEmail},
			{"audience", in.Audience},
		} {
			if m.value != "" {
				errs = append(errs, kernel.FieldError{
					Pointer: "/" + m.name, Reason: kernel.ReasonRule,
					Message: "A Google Cloud integration takes " + m.name + " only when generateCredentialsInWorker is true.",
				})
			}
		}
	} else {
		switch {
		case in.WorkloadIdentityProvider == "":
			errs = append(errs, kernel.FieldError{
				Pointer: "/workloadIdentityProvider", Reason: kernel.ReasonRequired,
				Message: "A Google Cloud integration that generates its credentials in the worker needs the workload identity provider that trusts the pool's identity.",
			})
		case !gcpProvider.MatchString(in.WorkloadIdentityProvider):
			errs = append(errs, kernel.FieldError{
				Pointer: "/workloadIdentityProvider", Reason: kernel.ReasonFormat,
				Message: "A workload identity provider is its full resource name, projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>.",
			})
		}
		switch {
		case in.ServiceAccountEmail == "":
			errs = append(errs, kernel.FieldError{
				Pointer: "/serviceAccountEmail", Reason: kernel.ReasonRequired,
				Message: "A Google Cloud integration that generates its credentials in the worker needs the service account it impersonates.",
			})
		case !gcpEmail.MatchString(in.ServiceAccountEmail):
			errs = append(errs, kernel.FieldError{
				Pointer: "/serviceAccountEmail", Reason: kernel.ReasonFormat,
				Message: "A service account is named by its email.",
			})
		}
		if strings.ContainsAny(in.Audience, " \t\n") {
			errs = append(errs, kernel.FieldError{
				Pointer: "/audience", Reason: kernel.ReasonFormat,
				Message: "An audience is an application ID URI, with no space.",
			})
		}
	}
	if len(errs) > 0 {
		return &kernel.Invalid{Detail: gcpInvalidDetail, Errors: errs}
	}
	return nil
}

// switchRefused is the refusal of a create that would switch i's mode:
// a server-minted integration's account would be orphaned, so the
// integration is deleted first, either way.
func switchRefused(i GCPIntegration) error {
	msg := "The stack's Google Cloud integration uses a service account the installation created, which switching " +
		"to generateCredentialsInWorker would leave behind; delete the integration first."
	if i.Worker {
		msg = "The stack's Google Cloud integration generates its credentials in the worker; delete the integration " +
			"before the installation creates a service account for the stack."
	}
	return &kernel.Invalid{Detail: gcpInvalidDetail, Errors: []kernel.FieldError{{
		Pointer: "/generateCredentialsInWorker", Reason: kernel.ReasonRule, Message: msg,
	}}}
}

// GCPEnabled reports whether the installation creates Google Cloud
// integrations: whether cloud.gcp names a project.
func (s *Service) GCPEnabled() bool { return s.sas != nil }

// SetGCP creates the Google Cloud integration of the stack slug, or
// replaces its scopes and members, and answers it. In the server-minted
// mode, a stack without one gets a service account the installation
// creates in its project, named for the stack, which a create retried
// after a lost answer finds again, and a stack with one keeps its
// account. It answers once Google Cloud lets the installation read a new
// account, a *GCPUnreadable when it does not in time: the integration is
// stored before the wait, so the account is never without one, and a
// create sent again waits again. In the worker-generated mode the
// installation creates nothing and needs no project: the integration names
// the customer's account and provider. A create in the other mode than the
// stack's integration is refused, so no created account is left behind.
// The route has decided STACK_GCP_INTEGRATION_CREATE on the stack; its
// refusals point into stackIntegrationGcpCreate's body.
//
// ref: report 12 § "5. GCP service-account integration (deprecated)"
// ref: decision 0006 § "Google Cloud integration credentials"
func (s *Service) SetGCP(ctx context.Context, p kernel.Principal, slug string, in GCPInput) (GCPIntegration, error) {
	if !in.Worker && s.sas == nil {
		return GCPIntegration{}, ErrGCPUnsupported
	}
	if err := checkGCP(in); err != nil {
		return GCPIntegration{}, err
	}
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return GCPIntegration{}, err
	}
	var created ServiceAccount
	until, read := s.now().Add(gcpReadableFor), false
	existing, err := s.gcpStore.GetGCP(ctx, p.AccountID, st.ID)
	switch {
	case err == nil && existing.Worker != in.Worker:
		return GCPIntegration{}, switchRefused(existing)
	case errors.Is(err, ErrNotFound) && !in.Worker:
		account, err := s.accounts.Slug(ctx, p.AccountID)
		if err != nil {
			return GCPIntegration{}, err //nolint:wrapcheck // the access domain names the read
		}
		created, err = s.sas.Create(ctx, GCPAccountID(st.ID), GCPDisplayName(st.Slug), DisplayName(account, st.ID))
		if err != nil {
			return GCPIntegration{}, err //nolint:wrapcheck // the adapter's errors are the answers
		}
		if created.UniqueID == "" {
			// The account is one a create whose answer was lost left. The
			// integration keeps its unique ID, so it waits for the read.
			if created, err = s.readAccount(ctx, created.Email, until); err != nil {
				return GCPIntegration{}, err
			}
			read = true
		}
	case err != nil && !errors.Is(err, ErrNotFound):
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
		case errors.Is(err, ErrNotFound) && in.Worker:
			i = GCPIntegration{Account: p.AccountID, Stack: st.ID, Worker: true, Created: now}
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
		case i.Worker != in.Worker:
			return switchRefused(i)
		}
		if in.Worker {
			i.ServiceAccountEmail, i.WorkloadIdentityProvider, i.Audience = in.ServiceAccountEmail, in.WorkloadIdentityProvider, in.Audience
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
	if !i.Worker && !read && s.now().Sub(i.Created) < gcpPropagation {
		if _, err := s.readAccount(ctx, i.ServiceAccountEmail, until); err != nil {
			return GCPIntegration{}, err
		}
	}
	return i, nil
}

// readAccount reads the service account email once IAM has replicated it:
// IAM is eventually consistent, so a 404 is retried every gcpRetryEvery
// until the time until, and is then the answer, as it is when ctx ends
// first. Any other refusal is answered at once.
//
// ref: https://docs.cloud.google.com/iam/docs/service-accounts-create
func (s *Service) readAccount(ctx context.Context, email string, until time.Time) (ServiceAccount, error) {
	var missing *GCPUnreadable
	for {
		call, cancel := context.WithTimeout(ctx, until.Sub(s.now()))
		a, err := s.sas.Get(call, email)
		cancel()
		refused, ok := errors.AsType[*GCPRefused](err)
		switch {
		case !ok:
			return a, err //nolint:wrapcheck // the adapter's errors are the answers
		case refused.Status == 0 && missing != nil:
			return ServiceAccount{}, missing
		case refused.Status != http.StatusNotFound:
			return ServiceAccount{}, &GCPUnreadable{Email: email, Refused: refused}
		}
		missing = &GCPUnreadable{Email: email, Refused: refused}
		if !s.now().Add(gcpRetryEvery).Before(until) || s.wait(ctx, gcpRetryEvery) != nil {
			return ServiceAccount{}, missing
		}
	}
}

// DeleteGCP deletes the Google Cloud integration of the stack slug with
// the service account the installation created for it, the account
// first, so a Google Cloud failure keeps the integration for a retry, and
// answers it as it was; found is false when the stack has none. A
// worker-generated integration names the customer's account, which stays,
// and needs no project; any other answers ErrGCPUnsupported without one.
// The route has decided STACK_GCP_INTEGRATION_DELETE on the stack.
func (s *Service) DeleteGCP(ctx context.Context, p kernel.Principal, slug string) (GCPIntegration, bool, error) {
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return GCPIntegration{}, false, err
	}
	i, err := s.gcpStore.GetGCP(ctx, p.AccountID, st.ID)
	switch {
	case err == nil && !i.Worker && s.sas == nil, errors.Is(err, ErrNotFound) && s.sas == nil:
		return GCPIntegration{}, false, ErrGCPUnsupported
	case errors.Is(err, ErrNotFound):
		return GCPIntegration{}, false, nil
	case err != nil:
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

// gcpPhase is what a phase of the stack st receives of its Google Cloud
// integration, on either side: nothing when the stack has none; the
// exchange its worker makes, as gcpExchange answers it, when its worker
// generates the token; and otherwise GOOGLE_OAUTH_ACCESS_TOKEN, a token
// the server mints now for the integration's account with its scopes,
// for one hour, and keeps nowhere. Google Cloud refusing the token is a
// *kernel.Invalid naming the integration, Google's status and
// error.status, which fails the run in preparation.
//
// ref: decision 0006 § "Google Cloud integration credentials"
func (s *Service) gcpPhase(ctx context.Context, acct kernel.AccountID, st stacksapi.Stack) ([]cloudapi.Variable, *cloudapi.GCPExchange, error) {
	i, found, err := s.GCPForStack(ctx, acct, st.ID)
	if err != nil || !found {
		return nil, nil, err
	}
	if i.Worker {
		x, err := s.gcpExchange(ctx, i, st)
		return nil, x, err
	}
	prefix := fmt.Sprintf("Google Cloud integration of stack %s could not mint a token for %s", st.Slug, i.ServiceAccountEmail)
	if s.sas == nil {
		return nil, nil, &kernel.Invalid{Detail: prefix + ": the installation has no Google Cloud project in cloud.gcp."}
	}
	tok, err := s.mint(ctx, i)
	if refused, ok := errors.AsType[*GCPRefused](err); ok {
		return nil, nil, &refusal{
			err:  &kernel.Invalid{Detail: prefix + ": " + refused.Detail() + "."},
			code: "cloud.gcp_token", text: "The Google Cloud token of a run could not be created.",
			component: internalerror.Component{Kind: internalerror.Stack, ID: st.ID}, space: st.Space,
		}
	} else if err != nil {
		return nil, nil, err
	}
	return []cloudapi.Variable{{Name: cloudapi.GCPAccessToken, Value: tok.Value, Secret: true}}, nil, nil
}

// The exchange a worker makes for a worker-generated integration: the
// prefix of its name, which the stack's slug follows, and the prefix of
// a workload identity provider's audience at Google's Security Token
// Service, which its full resource name follows.
const (
	GCPIntegrationPrefix = "gcp:"
	gcpAudiencePrefix    = "//iam.googleapis.com/"
)

// errNoPools is a service constructed without the workers domain's pool
// identities, which a worker-generated integration's exchange reads.
var errNoPools = errors.New("cloud: the service reads no worker pool's identity")

// gcpExchange is the exchange the worker of a run of st makes for the
// worker-generated integration i: its provider's audience, the
// customer's account, the scopes and one hour, with the identity
// provider the stack's pool declares and, for an Azure managed identity,
// the integration's audience, or for a Kubernetes service account the
// audience its cluster projects its token for. A stack on the public pool, on a pool that
// declares no identity, or on an AZURE_MANAGED_IDENTITY pool while i
// names no audience, is a *kernel.Invalid naming the integration, which
// fails the run in preparation, since no identity its worker holds can
// present itself to the provider.
//
// ref: decision 0006 § "Google Cloud integration credentials"
func (s *Service) gcpExchange(ctx context.Context, i GCPIntegration, stack stacksapi.Stack) (*cloudapi.GCPExchange, error) {
	name := GCPIntegrationPrefix + stack.Slug
	st, err := s.stacks.Settings(ctx, i.Account, stack.ID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	if st.WorkerPool == nil {
		return nil, &kernel.Invalid{Detail: fmt.Sprintf("Google Cloud integration %s presents the identity of the worker pool "+
			"its stack runs on, and stack %s runs on the public worker pool, which declares none.", name, st.Slug)}
	}
	if s.pools == nil {
		return nil, errNoPools
	}
	pools, err := s.pools.PoolIdentities(ctx, i.Account, []kernel.ULID{*st.WorkerPool})
	if err != nil {
		return nil, err //nolint:wrapcheck // the workers domain names the read
	}
	p, ok := pools[*st.WorkerPool]
	pool := cmp.Or(p.Name, st.WorkerPool.String())
	if !ok || p.Identity == nil {
		return nil, &kernel.Invalid{Detail: fmt.Sprintf("Google Cloud integration %s presents the identity of the worker pool "+
			"its stack runs on, and worker pool %s declares no identity.", name, pool)}
	}
	provider := cloudapi.IdentityProvider(p.Identity.Provider)
	x := &cloudapi.GCPExchange{
		Integration: stack.ID, IntegrationName: name, Audience: gcpAudiencePrefix + i.WorkloadIdentityProvider,
		ServiceAccount: i.ServiceAccountEmail, Scopes: slices.Clone(i.TokenScopes),
		LifetimeSeconds: int32(GCPTokenLifetime / time.Second), Provider: provider,
	}
	if provider == cloudapi.IdentityAzureManaged {
		if i.Audience == "" {
			return nil, &kernel.Invalid{Detail: fmt.Sprintf("Google Cloud integration %s presents the Azure managed identity "+
				"of worker pool %s, which Entra ID issues a token for only with an audience, and the integration sets none.", name, pool)}
		}
		x.TokenAudience = i.Audience
	}
	if provider == cloudapi.IdentityKubernetesServiceAccount {
		// The Pod holds one projected token, whose audience is Entra ID's.
		x.TokenAudience = TokenExchangeAudience
	}
	return x, nil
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
		return fmt.Errorf("cloud: waiting for the cloud to replicate: %w", context.Cause(ctx))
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
	GCPActionCreate = audit.StackGCPIntegrationCreate
	GCPActionDelete = audit.StackGCPIntegrationDelete
)

// auditGCP records p's action on the integration i of the stack st, in
// the caller's transaction: its account, scopes and worker-generated
// members, never a token.
func (s *Service) auditGCP(ctx context.Context, p kernel.Principal, action, event string, i GCPIntegration, st stacksapi.Stack) error {
	// The metadata and the body are plain fields, so they always encode.
	meta, _ := json.Marshal(struct {
		ID                  string `json:"id"`
		Name                string `json:"name"`
		ServiceAccountEmail string `json:"serviceAccountEmail"`
	}{st.Slug, st.Name, i.ServiceAccountEmail})
	body, _ := json.Marshal(struct {
		TokenScopes                 []string `json:"tokenScopes"`
		GenerateCredentialsInWorker bool     `json:"generateCredentialsInWorker"`
		WorkloadIdentityProvider    string   `json:"workloadIdentityProvider,omitempty"`
		Audience                    string   `json:"audience,omitempty"`
	}{i.TokenScopes, i.Worker, i.WorkloadIdentityProvider, i.Audience})
	return s.store.Audit(ctx, kernel.AuditEntry{ //nolint:wrapcheck // the store names the write
		AccountID: p.AccountID.ULID,
		Actor:     audit.ActorOf(p),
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
		out[id] = stacksapi.GCPIntegration{
			ServiceAccountEmail: i.ServiceAccountEmail, TokenScopes: slices.Clone(i.TokenScopes),
			Worker: i.Worker, WorkloadIdentityProvider: i.WorkloadIdentityProvider,
		}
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
