package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// CredentialType is how an Azure integration's application authenticates
// its runs: CredentialClientSecret with a password the server holds sealed
// and rotates, handed to runs as ARM_CLIENT_SECRET; CredentialFederated
// with federated identity credentials that trust the runs' own OIDC
// federation tokens; or CredentialWorkerIdentity with federated identity
// credentials that trust the identities the worker pools of its attached
// stacks declare, whose tokens the workers exchange before each phase.
// Neither of the last two has a password.
type CredentialType string

const (
	CredentialClientSecret   CredentialType = "CLIENT_SECRET" //nolint:gosec // a mode, not a credential
	CredentialFederated      CredentialType = "FEDERATED_CREDENTIAL"
	CredentialWorkerIdentity CredentialType = "WORKER_IDENTITY"
)

// passwordless reports whether an integration of type t has federated
// identity credentials and no password.
func passwordless(t CredentialType) bool {
	return t == CredentialFederated || t == CredentialWorkerIdentity
}

// TokenExchangeAudience is the audience a federated identity credential
// that trusts a worker's own identity names, the one Entra ID's managed
// identities and Google's ID tokens are issued for when they are
// exchanged for an application's token.
//
// ref: decision 0006 § "Azure integration credentials"
const TokenExchangeAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience, not a credential

// Secret is a client secret's value. It prints as [redacted], so neither
// a log line nor an error that formats a value holding it shows it;
// string(s) reads it.
type Secret string

func (Secret) String() string   { return "[redacted]" }
func (Secret) GoString() string { return "[redacted]" }

// MarshalJSON renders the secret as [redacted].
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }

// ClientSecret is a password of an application: Graph's key ID for it,
// its value, and when it was added.
type ClientSecret struct {
	KeyID string
	Value Secret
	At    time.Time
}

// FederatedCredential is a federated identity credential of an
// application: Entra accepts, as the application, an assertion whose iss
// is Issuer, whose sub is Subject exactly and whose aud holds Audience.
// Name identifies it among the application's.
type FederatedCredential struct {
	Name, Issuer, Subject, Audience, Description string
}

// The lifetimes of a client secret integration's passwords. A password
// expires SecretLifetime after it is added, so one left behind by a
// failure expires on its own. Maintenance adds a new one once the current
// is RotateAfter old, and removes the one it replaced PreviousLifetime
// after its successor was stored: a run handed the old one before the
// rotation keeps it for the run token's longest life. A run of failures
// as long as RotationAlarm is reported to the operator.
//
// ref: report 12 § "3.1 Behaviour"
const (
	SecretLifetime   = 7 * 24 * time.Hour
	RotateAfter      = 24 * time.Hour
	PreviousLifetime = 24 * time.Hour
	RotationAlarm    = 48 * time.Hour
)

// MaxFederatedCredentials is how many federated identity credentials
// Entra lets one application hold.
//
// ref: report 12 § "3.1 Behaviour"
const MaxFederatedCredentials = 20

// credentialPrefix starts the name of every federated credential the
// installation adds, which Graph allows up to 120 letters, digits, - and
// _ for.
const credentialPrefix = "infraweave-"

// runsOf are the run types and the scope of the runs a side of an
// attachment serves: the read side a tracked run's plan and a proposed
// run; the write side a tracked run's apply, or its whole run on a stack
// that deploys automatically, a task and a destroy run.
//
// ref: decision 0006 "AWS external ID and session name"
func runsOf(side Side) []kernel.RunType {
	if side == Read {
		return []kernel.RunType{kernel.RunTypeTracked, kernel.RunTypeProposed}
	}
	return []kernel.RunType{kernel.RunTypeTracked, kernel.RunTypeTask, kernel.RunTypeDestroy}
}

// credentialName is the name of the federated credential that trusts the
// tokens of issuer, subject and audience, fixed by those claims, so the
// credential a set of attachments needs is found again by name.
func credentialName(issuer, subject, audience string) string {
	sum := sha256.Sum256([]byte(issuer + "\n" + subject + "\n" + audience))
	return credentialPrefix + hex.EncodeToString(sum[:20])
}

// graph is the Graph client for the calls on i's application, or
// ErrAzureUnsupported without cloud.azure.
func (s *Service) graph(i AzureIntegration) (Applications, error) {
	if s.apps == nil {
		return nil, ErrAzureUnsupported
	}
	return s.appsOf(i.CreatedAt), nil
}

// wantedCredentials are the federated credentials i's application needs
// for its attachments, stored and computed, read in the transaction ctx
// carries: for a federated credential integration, one for each distinct
// subject a run of each attached stack renders for each run type and
// scope its sides serve, with the account's audience; for a worker
// identity integration, one for each distinct identity the pools of its
// attached stacks declare, as poolCredentials answers them. More than
// MaxFederatedCredentials is a *Conflict, and a subject template that
// names each run's ID is one too.
func (s *Service) wantedCredentials(ctx context.Context, i AzureIntegration) ([]FederatedCredential, error) {
	if i.Credential == CredentialWorkerIdentity {
		return s.poolCredentials(ctx, i)
	}
	if s.trusts == nil {
		return nil, ErrAzureUnsupported
	}
	attached, err := s.AzureAttachedTo(ctx, i)
	if err != nil {
		return nil, err
	}
	targets, err := s.Targets(ctx, i.Account, attached)
	if err != nil {
		return nil, err
	}
	var out []FederatedCredential
	add := func(c FederatedCredential) {
		if !slices.ContainsFunc(out, func(o FederatedCredential) bool { return o.Name == c.Name }) {
			out = append(out, c)
		}
	}
	for _, a := range attached {
		st, ok := targets[a.Stack]
		if !ok {
			continue
		}
		// A module's only runs that use cloud credentials are its test
		// runs, which take the write side in every phase, so its read
		// side alone trusts no run.
		if a.Module {
			if a.Write {
				c, err := s.credentialOf(ctx, i, accessapi.FederationModule, st, kernel.RunTypeTesting, Write)
				if err != nil {
					return nil, err
				}
				add(c)
			}
			continue
		}
		for _, side := range []Side{Read, Write} {
			if (side == Read && !a.Read) || (side == Write && !a.Write) {
				continue
			}
			for _, t := range runsOf(side) {
				c, err := s.credentialFor(ctx, i, st, t, side)
				if err != nil {
					return nil, err
				}
				add(c)
			}
		}
	}
	if len(out) > MaxFederatedCredentials {
		return nil, &Conflict{Detail: fmt.Sprintf(
			"the Azure integration's application would need %d federated credentials, one per attached stack or module, "+
				"run type and scope, and Entra lets an application hold %d", len(out), MaxFederatedCredentials)}
	}
	slices.SortFunc(out, func(a, b FederatedCredential) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// credentialFor is the federated credential that trusts the runs of type
// t on side of st.
func (s *Service) credentialFor(ctx context.Context, i AzureIntegration, st stacksapi.Stack, t kernel.RunType, side Side) (FederatedCredential, error) {
	return s.credentialOf(ctx, i, accessapi.FederationStack, st, t, side)
}

// credentialOf is the federated credential that trusts the runs of type t
// on side of the caller st of the type caller: a stack, or a module in a
// stack's shape.
func (s *Service) credentialOf(ctx context.Context, i AzureIntegration, caller string, st stacksapi.Stack, t kernel.RunType, side Side) (FederatedCredential, error) {
	trust, err := s.trusts.FederationTrust(ctx, accessapi.FederationTrustRequest{
		Account: i.Account, CallerType: caller, Caller: st.Slug, Space: st.Space,
		RunType: t, Scope: string(side),
	})
	if errors.Is(err, accessapi.ErrRunSubject) {
		return FederatedCredential{}, &Conflict{Detail: "the account's OIDC subject template names each run's ID, " +
			"so no federated credential can name a run's subject before the run exists"}
	} else if err != nil {
		return FederatedCredential{}, err //nolint:wrapcheck // the access domain names the read
	}
	return FederatedCredential{
		Name: credentialName(trust.Issuer, trust.Subject, trust.Audience), Issuer: trust.Issuer,
		Subject: trust.Subject, Audience: trust.Audience,
		Description: fmt.Sprintf("infraweave: the %s runs of %s %s, scope %s", t, caller, st.Slug, side),
	}, nil
}

// poolCredentials are the federated credentials a worker identity
// integration i's application needs, read in the transaction ctx
// carries: one for each distinct identity the private pools of its
// attached stacks and modules, stored and computed, declare, trusting its
// issuer and subject with TokenExchangeAudience. A stack or a module on
// the public pool, or on a pool that declares no identity, needs none; its runs fail in
// preparation instead. More than MaxFederatedCredentials is a *Conflict.
func (s *Service) poolCredentials(ctx context.Context, i AzureIntegration) ([]FederatedCredential, error) {
	if s.pools == nil {
		return nil, ErrAzureUnsupported
	}
	attached, err := s.AzureAttachedTo(ctx, i)
	if err != nil {
		return nil, err
	}
	var pools []kernel.ULID
	for _, a := range attached {
		if a.Module {
			m, err := s.modules.Module(ctx, i.Account, a.Stack)
			if errors.Is(err, cloudapi.ErrNoModule) {
				continue
			} else if err != nil {
				return nil, err //nolint:wrapcheck // the registry names the read
			}
			if m.WorkerPool != nil {
				pools = append(pools, *m.WorkerPool)
			}
			continue
		}
		st, err := s.stacks.Settings(ctx, i.Account, a.Stack)
		if errors.Is(err, stacksapi.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err //nolint:wrapcheck // the stacks domain names the read
		}
		if st.WorkerPool != nil {
			pools = append(pools, *st.WorkerPool)
		}
	}
	identities, err := s.pools.PoolIdentities(ctx, i.Account, pools)
	if err != nil {
		return nil, err //nolint:wrapcheck // the workers domain names the read
	}
	var out []FederatedCredential
	for _, p := range identities {
		id := p.Identity
		if id == nil {
			continue
		}
		c := FederatedCredential{
			Name:   credentialName(id.Issuer, id.Subject, TokenExchangeAudience),
			Issuer: id.Issuer, Subject: id.Subject, Audience: TokenExchangeAudience,
			Description: "infraweave: the workers of the pools whose identity this is",
		}
		if !slices.ContainsFunc(out, func(o FederatedCredential) bool { return o.Name == c.Name }) {
			out = append(out, c)
		}
	}
	if len(out) > MaxFederatedCredentials {
		return nil, &Conflict{Detail: fmt.Sprintf(
			"the Azure integration's application would need %d federated credentials, one per worker identity "+
				"of the pools its stacks run on, and Entra lets an application hold %d", len(out), MaxFederatedCredentials)}
	}
	slices.SortFunc(out, func(a, b FederatedCredential) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// trustAttachments makes i's application hold exactly the federated
// credentials its attachments need, reading them in the transaction ctx
// carries: it adds each it lacks, then deletes each the installation added
// that no attachment needs. Its caller holds i's row FOR UPDATE, so no
// two of them interleave.
func (s *Service) trustAttachments(ctx context.Context, i AzureIntegration) error {
	want, err := s.wantedCredentials(ctx, i)
	if err != nil {
		return err
	}
	return s.syncCredentials(ctx, i, want)
}

// syncCredentials makes i's application hold the credentials want and no
// other credential the installation added.
func (s *Service) syncCredentials(ctx context.Context, i AzureIntegration, want []FederatedCredential) error {
	apps, err := s.graph(i)
	if err != nil {
		return err
	}
	have, err := apps.FederatedCredentials(ctx, i.ObjectID)
	if err != nil {
		return err //nolint:wrapcheck // the adapter's errors are the answers
	}
	held := func(c FederatedCredential) bool {
		return slices.ContainsFunc(have, func(h FederatedCredential) bool { return h.Name == c.Name })
	}
	for _, c := range want {
		if !held(c) {
			if err := apps.AddFederatedCredential(ctx, i.ObjectID, c); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
	}
	for _, h := range have {
		wanted := slices.ContainsFunc(want, func(c FederatedCredential) bool { return c.Name == h.Name })
		if !wanted && strings.HasPrefix(h.Name, credentialPrefix) {
			if err := apps.DeleteFederatedCredential(ctx, i.ObjectID, h.Name); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
	}
	return nil
}

// trustIfPasswordless is trustAttachments for a federated credential or
// worker identity integration, and nothing for a client secret one.
func (s *Service) trustIfPasswordless(ctx context.Context, i AzureIntegration) error {
	if !passwordless(i.Credential) {
		return nil
	}
	return s.trustAttachments(ctx, i)
}

// azureLock is how an attachment's write holds i's row: FOR UPDATE for a
// federated credential or worker identity integration, whose credentials
// the write changes in Graph, so two such writes never interleave; FOR
// SHARE otherwise.
func azureLock(i AzureIntegration) Lock {
	if passwordless(i.Credential) {
		return Update
	}
	return Share
}

// addSecret adds a password to i's application, stored at now; the
// caller stores it.
func (s *Service) addSecret(ctx context.Context, i AzureIntegration, now time.Time) (ClientSecret, error) {
	apps, err := s.graph(i)
	if err != nil {
		return ClientSecret{}, err
	}
	pw, err := apps.AddPassword(ctx, i.ObjectID, now.Add(SecretLifetime))
	if err != nil {
		return ClientSecret{}, err //nolint:wrapcheck // the adapter's errors are the answers
	}
	pw.At = now
	return pw, nil
}

// switchCredential moves i, whose row its caller holds FOR UPDATE, to the
// credential type next, in the transaction ctx carries. To a federated
// credential or a worker identity, it removes every password of the
// application and makes it hold the credentials of type next its
// attachments need, and no other the installation added; to a client
// secret, it deletes the federated credentials and adds a password, which
// a failed store removes again. An integration already of type next is
// left as it is, but a passwordless one's credentials are brought in line
// with its attachments.
func (s *Service) switchCredential(ctx context.Context, i *AzureIntegration, next CredentialType) error {
	if next == i.Credential {
		return s.trustIfPasswordless(ctx, *i)
	}
	apps, err := s.graph(*i)
	if err != nil {
		return err
	}
	if passwordless(next) {
		keys, err := apps.Passwords(ctx, i.ObjectID)
		if err != nil {
			return err //nolint:wrapcheck // the adapter's errors are the answers
		}
		for _, k := range keys {
			if err := apps.RemovePassword(ctx, i.ObjectID, k); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
		i.Credential, i.SecretKeyID, i.SecretAt = next, "", nil
		i.PreviousKeyID, i.PreviousReplacedAt, i.RotationFailing = "", nil, nil
		if err := s.azure.SetCredential(ctx, *i, nil); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.trustAttachments(ctx, *i)
	}
	if err := s.syncCredentials(ctx, *i, nil); err != nil {
		return err
	}
	pw, err := s.addSecret(ctx, *i, s.now())
	if err != nil {
		return err
	}
	i.Credential, i.SecretKeyID, i.SecretAt = next, pw.KeyID, &pw.At
	i.PreviousKeyID, i.PreviousReplacedAt, i.RotationFailing = "", nil, nil
	if err := s.azure.SetCredential(ctx, *i, &pw); err != nil {
		s.dropSecret(ctx, *i, pw.KeyID)
		return err //nolint:wrapcheck // the store names the write
	}
	return nil
}

// dropSecret removes the password key of i's application, which no
// stored integration names, within a deadline of its own. A failure
// leaves it to expire SecretLifetime after it was added.
func (s *Service) dropSecret(ctx context.Context, i AzureIntegration, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abandonTimeout)
	defer cancel()
	_ = s.appsOf(i.CreatedAt).RemovePassword(ctx, i.ObjectID, key) // the caller's own error is the answer
}

// azurePhase is what a phase on side of the stack or the module tg
// receives from the Azure attachment, stored or computed, that serves
// that side: ARM_CLIENT_ID, ARM_TENANT_ID and, from the attachment's
// subscription or else the integration's default, ARM_SUBSCRIPTION_ID;
// then the current client secret, a secret, in ARM_CLIENT_SECRET;
// ARM_USE_OIDC and ARM_OIDC_TOKEN_FILE_PATH for a federated credential
// integration; or ARM_USE_OIDC and the exchange the worker makes with its
// own identity, as workerExchange answers it, for a worker identity
// integration. Admin consent gates nothing: a tenant without it refuses
// the run's tool with Entra's own error. A client secret integration
// without a secret is a *kernel.Invalid naming it.
//
// ref: report 12 § "3.1 Behaviour"
func (s *Service) azurePhase(ctx context.Context, acct kernel.AccountID, tg phaseTarget, side Side) ([]cloudapi.Variable, *cloudapi.AzureExchange, error) {
	n := slices.IndexFunc(tg.azure, func(a Attachment) bool {
		return (side == Read && a.Read) || (side == Write && a.Write)
	})
	if n < 0 {
		return nil, nil, nil
	}
	a := tg.azure[n]
	i, err := s.azure.Get(ctx, acct, a.Integration, NoLock)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	out := []cloudapi.Variable{
		{Name: cloudapi.ARMClientID, Value: i.ApplicationID},
		{Name: cloudapi.ARMTenantID, Value: i.TenantID},
	}
	if sub := cmp.Or(a.Subscription, i.DefaultSubscription); sub != nil {
		out = append(out, cloudapi.Variable{Name: cloudapi.ARMSubscriptionID, Value: *sub})
	}
	switch i.Credential {
	case CredentialFederated:
		return append(out,
			cloudapi.Variable{Name: cloudapi.ARMUseOIDC, Value: "true"},
			cloudapi.Variable{Name: cloudapi.ARMOIDCTokenFilePath, Value: cloudapi.OIDCTokenPath},
		), nil, nil
	case CredentialWorkerIdentity:
		x, err := s.workerExchange(ctx, i, tg)
		if err != nil {
			return nil, nil, err
		}
		return append(out, cloudapi.Variable{Name: cloudapi.ARMUseOIDC, Value: "true"}), x, nil
	}
	secret, err := s.azure.Secret(ctx, acct, i.ID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, &kernel.Invalid{Detail: fmt.Sprintf(
			"Azure integration %s holds no client secret yet; its maintenance adds one within the hour.", i.Name)}
	} else if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	s.awaitSecret(ctx, i, secret)
	return append(out, cloudapi.Variable{Name: cloudapi.ARMClientSecret, Value: string(secret), Secret: true}), nil, nil
}

// workerExchange is the exchange the worker of a run of the stack or the
// module tg makes with its own identity for the worker identity
// integration i: the provider the pool its runs take declares its
// identity's token comes from. A target on the public pool, or on a pool
// that declares no identity, is a *kernel.Invalid naming the pool and the
// integration, which fails the run in preparation, since no credential of
// i's application trusts its workers.
//
// ref: decision 0006 § "Azure integration credentials"
func (s *Service) workerExchange(ctx context.Context, i AzureIntegration, tg phaseTarget) (*cloudapi.AzureExchange, error) {
	noun := targetNoun(tg.module)
	pool := tg.pool
	if !tg.module {
		st, err := s.stacks.Settings(ctx, i.Account, tg.st.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // the stacks domain names the read
		}
		pool = st.WorkerPool
	}
	if pool == nil {
		return nil, &kernel.Invalid{Detail: fmt.Sprintf("Azure integration %s trusts the identity of the worker pool "+
			"its %s runs on, and %s %s runs on the public worker pool, which declares none.", i.Name, noun, noun, tg.st.Slug)}
	}
	if s.pools == nil {
		return nil, ErrAzureUnsupported
	}
	pools, err := s.pools.PoolIdentities(ctx, i.Account, []kernel.ULID{*pool})
	if err != nil {
		return nil, err //nolint:wrapcheck // the workers domain names the read
	}
	p, ok := pools[*pool]
	if !ok || p.Identity == nil {
		name := cmp.Or(p.Name, pool.String())
		return nil, &kernel.Invalid{Detail: fmt.Sprintf("Azure integration %s trusts the identity of the worker pool "+
			"its %s runs on, and worker pool %s declares no identity.", i.Name, noun, name)}
	}
	return &cloudapi.AzureExchange{
		Integration: i.ID, IntegrationName: i.Name, TenantID: i.TenantID, ClientID: i.ApplicationID,
		Provider: cloudapi.IdentityProvider(p.Identity.Provider),
	}, nil
}

// servicePrincipalTimeout bounds one sign-in as an application at a
// handover, which the run does not wait on beyond it.
const servicePrincipalTimeout = 10 * time.Second

// awaitSecret signs in as i's application with secret, its current one,
// before a run is handed it, and tries again while Entra does not know a
// secret added within azurePropagation, for up to secretRetryFor. It reports
// nothing: a run handed a secret Entra still refuses fails with Entra's own
// error. The sign-in also reads the service principal, stored when i names
// none; an older secret whose service principal is stored needs neither.
func (s *Service) awaitSecret(ctx context.Context, i AzureIntegration, secret Secret) {
	young := func() bool { return i.SecretAt != nil && s.now().Sub(*i.SecretAt) < azurePropagation }
	if s.apps == nil || (i.ServicePrincipal != nil && !young()) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, secretRetryFor)
	defer cancel()
	start := s.now()
	for {
		err := s.recordServicePrincipal(ctx, i, secret)
		if !secretUnknown(err) || !young() || s.now().Sub(start) >= secretRetryFor || s.wait(ctx, azureRetryEvery) != nil {
			return
		}
	}
}

// recordServicePrincipal reads the object ID of i's application's service
// principal in its customer's tenant, signing in there with secret, and
// stores it when i names none. A tenant whose admin has not consented has
// none, and any failure leaves it unread for the next handover to try.
func (s *Service) recordServicePrincipal(ctx context.Context, i AzureIntegration, secret Secret) error {
	ctx, cancel := context.WithTimeout(ctx, servicePrincipalTimeout)
	defer cancel()
	id, err := s.apps.ServicePrincipal(ctx, i.TenantID, i.ApplicationID, secret)
	if err != nil || id == "" || i.ServicePrincipal != nil {
		return err //nolint:wrapcheck // the adapter's errors are the answers
	}
	return s.azure.SetServicePrincipal(ctx, i.Account, i.ID, id) //nolint:wrapcheck // the store names the write
}

// azureVariables are the computed variables the runs of each of stacks
// receive from their Azure attachments, keyed by stack ID: ARM_CLIENT_ID
// and ARM_TENANT_ID, ARM_SUBSCRIPTION_ID when an attachment or its
// integration names a subscription, and ARM_CLIENT_SECRET, or
// ARM_USE_OIDC and ARM_OIDC_TOKEN_FILE_PATH, or ARM_USE_OIDC and
// ARM_OIDC_TOKEN, by the integration's type.
func (s *Service) azureVariables(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]string, error) {
	attached, err := s.AzureAttached(ctx, acct, stacks)
	if err != nil {
		return nil, err
	}
	var ids []kernel.ULID
	for _, as := range attached {
		for _, a := range as {
			ids = append(ids, a.Integration)
		}
	}
	integrations, err := s.azure.ByIDs(ctx, acct, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := map[kernel.ULID][]string{}
	for stack, as := range attached {
		var names []string
		for _, a := range as {
			i, ok := integrations[a.Integration]
			if !ok {
				continue
			}
			names = append(names, cloudapi.ARMClientID, cloudapi.ARMTenantID)
			if cmp.Or(a.Subscription, i.DefaultSubscription) != nil {
				names = append(names, cloudapi.ARMSubscriptionID)
			}
			switch i.Credential {
			case CredentialFederated:
				names = append(names, cloudapi.ARMUseOIDC, cloudapi.ARMOIDCTokenFilePath)
			case CredentialWorkerIdentity:
				names = append(names, cloudapi.ARMUseOIDC, cloudapi.ARMOIDCToken)
			default:
				names = append(names, cloudapi.ARMClientSecret)
			}
		}
		if len(names) > 0 {
			slices.Sort(names)
			out[stack] = slices.Compact(names)
		}
	}
	return out, nil
}

// MaintenanceBatch is how many integrations one read of maintenance
// takes.
const MaintenanceBatch = 100

// Failing is an Azure integration whose maintenance has failed since
// Since, with its latest error.
type Failing struct {
	Integration AzureIntegration
	Since       time.Time
	Err         error
}

// MaintainAzure is one pass of the cloud.azure.secrets.rotate task over
// every account's Azure integrations. A client secret integration's
// password that has outlived PreviousLifetime since its successor was
// stored is removed, and one RotateAfter old is replaced: a new password
// is added, stored as current and the old one kept as previous. A
// federated credential or worker identity integration's credentials are
// brought in line with its attachments, which catches a stack moved, a
// label changed, a subject template edited or a pool's identity declared
// since. Graph is called outside each
// transaction, which then checks the row is still as read, so a pass that
// overlaps another changes each integration once; a password whose store
// lost such a race is removed again. Each integration that fails keeps
// its first failure's time; the error of the pass joins every failure, so
// the queue retries it on its backoff, and the integrations failing for
// RotationAlarm or longer are answered for the operator. No run fails
// while a secret it holds is still valid.
//
// ref: decision 0011 § "Scheduling and cron"
// ref: report 12 § "3.1 Behaviour"
func (s *Service) MaintainAzure(ctx context.Context) ([]Failing, error) {
	if s.apps == nil {
		return nil, nil
	}
	now := s.now()
	var (
		alarms []Failing
		errs   []error
		after  AzureKey
	)
	for {
		batch, err := s.azure.Maintainable(ctx, now.Add(-RotateAfter), now.Add(-PreviousLifetime), after, MaintenanceBatch)
		if err != nil {
			return alarms, err //nolint:wrapcheck // the store names the read
		}
		for _, i := range batch {
			after = AzureKey{Account: i.Account, ID: i.ID}
			err := s.maintainAzure(ctx, i, now)
			f, ferr := s.recordFailure(ctx, i, now, err)
			if err != nil {
				errs = append(errs, fmt.Errorf("cloud: maintain Azure integration %s: %w", i.ID, err))
			}
			if ferr != nil {
				errs = append(errs, ferr)
			}
			if err != nil && now.Sub(f.Since) >= RotationAlarm {
				alarms = append(alarms, f)
			}
		}
		if len(batch) < MaintenanceBatch {
			return alarms, errors.Join(errs...)
		}
	}
}

// AzureKey is an Azure integration's primary key, the order maintenance
// walks every account's integrations in.
type AzureKey struct {
	Account kernel.AccountID
	ID      kernel.ULID
}

// recordFailure stores the start of i's failures and reports err when err
// is its first, or clears it once maintenance succeeds, and answers the failure err
// continues, its zero value without one.
func (s *Service) recordFailure(ctx context.Context, i AzureIntegration, now time.Time, err error) (Failing, error) {
	switch {
	case err == nil && i.RotationFailing == nil:
		return Failing{}, nil
	case err == nil:
		return Failing{}, s.azure.SetRotationFailing(ctx, i.Account, i.ID, nil) //nolint:wrapcheck // the store names the write
	}
	since := now
	if i.RotationFailing != nil {
		since = *i.RotationFailing
	}
	f := Failing{Integration: i, Since: since, Err: err}
	if i.RotationFailing == nil {
		//nolint:wrapcheck // as above
		return f, tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
			if err := s.azure.SetRotationFailing(ctx, i.Account, i.ID, &since); err != nil {
				return err
			}
			return s.report(ctx, internalerror.Report{Account: i.Account, Space: i.Space, At: now, Document: internalerror.Document{
				Error: "The credentials of an Azure integration could not be renewed.", Message: err.Error(), Code: "cloud.azure_credentials",
				Component: internalerror.Component{Kind: internalerror.AzureIntegration, ID: i.ID},
			}})
		})
	}
	return f, nil
}

// maintainAzure maintains i at now as MaintainAzure describes.
func (s *Service) maintainAzure(ctx context.Context, i AzureIntegration, now time.Time) error {
	if passwordless(i.Credential) {
		return s.heldAs(ctx, i, s.trustIfPasswordless)
	}
	if i.PreviousKeyID != "" && !now.Before(i.PreviousReplacedAt.Add(PreviousLifetime)) {
		if err := s.appsOf(i.CreatedAt).RemovePassword(ctx, i.ObjectID, i.PreviousKeyID); err != nil {
			return err //nolint:wrapcheck // the adapter's errors are the answers
		}
		err := s.heldAs(ctx, i, func(ctx context.Context, held AzureIntegration) error {
			if held.PreviousKeyID != i.PreviousKeyID {
				return nil
			}
			return s.azure.ForgetPrevious(ctx, i.Account, i.ID) //nolint:wrapcheck // the store names the write
		})
		if err != nil {
			return err
		}
		i.PreviousKeyID, i.PreviousReplacedAt = "", nil
	}
	if i.PreviousKeyID != "" || (i.SecretAt != nil && now.Before(i.SecretAt.Add(RotateAfter))) {
		return nil
	}
	pw, err := s.addSecret(ctx, i, now)
	if err != nil {
		return err
	}
	stored := false
	err = s.heldAs(ctx, i, func(ctx context.Context, held AzureIntegration) error {
		if held.Credential != CredentialClientSecret || held.SecretKeyID != i.SecretKeyID || held.PreviousKeyID != "" {
			return nil
		}
		stored = true
		return s.azure.Rotate(ctx, held, pw) //nolint:wrapcheck // the store names the write
	})
	if !stored || err != nil {
		s.dropSecret(ctx, i, pw.KeyID)
	}
	return err
}

// heldAs runs write in a transaction holding i's row FOR UPDATE, with the
// row as it is then. A row gone meanwhile is left alone.
func (s *Service) heldAs(ctx context.Context, i AzureIntegration, write func(ctx context.Context, held AzureIntegration) error) error {
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names itself
		held, err := s.azure.Get(ctx, i.Account, i.ID, Update)
		if errors.Is(err, ErrNotFound) {
			return nil
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		return write(ctx, held)
	})
}
