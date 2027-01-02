package assembly

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	nethttp "net/http"
	"os"
	"time"

	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/githuboauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/oidc"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/saml"
	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/scimserver"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/apikey"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authz"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/group"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/holder"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/linking"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/operator"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/reviewmeta"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/role"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/settings"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/space"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/user"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/signer"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
)

// AccessAPI is the access domain's partial of the API's strict server,
// named after the domain because an embedded field takes its type's name.
type AccessAPI = http.Server

// AccessOperatorAPI is the access domain's partial of the operator API's
// strict server, named as AccessAPI is.
type AccessOperatorAPI = http.OperatorServer

// RotateKeys is authn.keys.rotate, the daily signing key rotation. It
// runs on the maintenance queue with policy Ignore, so a slow run never
// overlaps the next.
//
// ref: decision 0006 § "Signing keys"
var RotateKeys = queue.Kind{
	Name:   "authn.keys.rotate",
	Queue:  queue.Maintenance,
	Policy: queue.Ignore,
}

// ExpireSessions is authn.sessions.expire, the hourly deletion of the
// sessions that ended authn.Retention ago.
//
// ref: decision 0006 § "Sessions"
var ExpireSessions = queue.Kind{
	Name:   "authn.sessions.expire",
	Queue:  queue.Maintenance,
	Policy: queue.Ignore,
}

// expireEvery is how often authn.sessions.expire runs.
const expireEvery = time.Hour

// refreshEvery is how often a replica compares its authorization
// snapshots' versions with the accounts': the bound on how long a lost
// authz:<account> message delays a revocation. A grant does not wait for
// it, since a refusal compares the version at once.
//
// ref: decision 0007 § "Snapshots and caching"
const refreshEvery = 5 * time.Second

// RegisterEvents adds the domain's event kinds to kinds, before the
// scheduler starts.
func RegisterEvents(kinds *outbox.Kinds) error {
	if err := kinds.Register(accessapi.DeletedKind, accessapi.DeletedVersion, accessapi.DeletedSchema); err != nil {
		return err //nolint:wrapcheck // names the kind
	}
	//nolint:wrapcheck // names the kind
	return kinds.Register(accessapi.SchemeChangedKind, accessapi.SchemeChangedVersion,
		[]byte(accessapi.SchemeChangedSchema))
}

// Stream is the access domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// SealedColumns are the access domain's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// Keys are how the access domain finds the accounts, organizations and
// spaces other domains hold by ID, for the nightly orphan count.
func Keys() []integrity.Key { return pg.Keys() }

// Deps are what the access domain takes from the platform.
type Deps struct {
	DB pg.DB
	// Features is the features domain's entitlements, which check the
	// seats limit.
	Features featuresapi.Entitlements
	// Events receives an accessapi.Deleted for each account a deletion
	// removes.
	Events *outbox.Outbox
	// Keys seals the signing keys' private halves and identity providers'
	// secrets; crypt.Keyring is one.
	Keys pg.Sealer
	// KMS are the opened keys of auth.signing.kms_keys and
	// auth.federation.kms_keys under the kms backend, each opened for its
	// purpose's algorithm.
	KMS      []signer.KMS
	Settings Settings
	// PublicURL is server.public_url, the issuer when auth.api_issuer is
	// empty.
	PublicURL string
	// Audience is the API's base URL, server.public_url and the API's
	// prefix: every API token's aud.
	Audience string
	// OperatorAudience is the operator API's base URL: every operator
	// token's aud.
	OperatorAudience string
	// Version, Commit and BuildDate are the build the server runs, as
	// buildinfo reports it, which GET /version answers.
	Version, Commit, BuildDate string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Domain is the access domain, constructed once per process.
type Domain struct {
	store      *pg.Store
	tokens     *token.Service
	federation *token.FederationService
	authn      *authn.Service
	// exchanges keeps the tokens of API keys the state backend's clients
	// send with every request.
	exchanges      *authn.Exchanges
	authz          *authz.Service
	subjects       *http.Subjects
	keys           *apikey.Service
	orgs           *operator.Service
	orgAdmin       *orgadmin.Service
	providers      *sso.Service
	signIn         *sso.SignIn
	linking        *linking.Service
	mfa            *mfa.Service
	settings       *settings.Service
	users          *user.Service
	groups         *group.Service
	roles          *role.Service
	reviewMetadata *reviewmeta.Service
	bindings       *binding.Service
	holders        *holder.Service
	chat           *chat.Service
	oauth          *oauth.Service
	terraformLogin *terraformlogin.Service
	scim           *scim.Clients
	// scimServer is the SCIM v2 service provider at accessapi.SCIMBaseURL.
	scimServer nethttp.Handler
	spaces     *space.Service
	manual     bool
	// publicURL is server.public_url, whose origin a browser session's
	// write must carry.
	publicURL string
	// federationIssuer is auth.federation.issuer, or server.public_url
	// when it is empty, and federationJWKSURI auth.federation.jwks_uri.
	federationIssuer, federationJWKSURI string
	// build is the build GET /version answers.
	build http.Build
}

// BindLoginEvaluator supplies account-entry evaluation after policies exists.
func (d *Domain) BindLoginEvaluator(e accessapi.LoginEvaluator) { d.store.WithLoginEvaluator(e) }

// LoginPolicyChanges supplies the synchronous security effects of LOGIN CRUD.
func (d *Domain) LoginPolicyChanges() accessapi.LoginPolicyChanges { return d.store }

// New constructs the domain on d. It fails only when
// auth.oidc_api_keys.ca_file cannot be read or holds no certificate.
func New(d Deps) (*Domain, error) {
	issuer := d.Settings.APIIssuer
	if issuer == "" {
		issuer = d.PublicURL
	}
	runIssuer := d.Settings.RunAPIToken.Issuer
	if runIssuer == "" {
		runIssuer = d.PublicURL
	}
	federationIssuer := d.Settings.Federation.Issuer
	if federationIssuer == "" {
		federationIssuer = d.PublicURL
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	manual := d.Settings.Signing.Rotation == RotationManual
	store := pg.New(d.DB).WithFeatures(d.Features).WithEvents(d.Events).WithSealer(d.Keys)
	decide := authz.NewService(store)
	store.WithSnapshots(decide.Drop)
	signingKeys := pg.NewSigningKeys(d.DB, d.Keys, d.KMS)
	tokens := token.New(signingKeys, issuer, token.Policy{
		Manual:    manual,
		TokenLife: d.Settings.Tokens.longest(),
		Refs:      kmsRefs(d.Settings.Signing.KMSKeys),
	}, now).WithRunIssuer(runIssuer)
	federation := token.NewFederation(signingKeys, token.Policy{
		Manual:    manual,
		TokenLife: d.Settings.Tokens.Federation.TTL,
		Refs:      kmsRefs(d.Settings.Federation.KMSKeys),
		Algorithm: jose.SignatureAlgorithm(d.Settings.Federation.Algorithm),
	}, now)
	var roots []byte
	if f := d.Settings.OIDCAPIKeys.CAFile; f != "" {
		var err error
		if roots, err = os.ReadFile(f); err != nil {
			return nil, fmt.Errorf("%w: auth.oidc_api_keys.ca_file: %w", ErrConfig, err)
		}
	}
	verifier, err := oidc.New(oidc.Options{RootCAs: roots, Now: now})
	if err != nil {
		return nil, fmt.Errorf("%w: auth.oidc_api_keys.ca_file %s: %w",
			ErrConfig, d.Settings.OIDCAPIKeys.CAFile, err)
	}
	// A metadata URL is fetched through the verifier's client, so a SAML
	// identity provider under a private CA is trusted by the same ca_file.
	samlParty := saml.New(saml.Options{
		Client: verifier.Client(outbound.SAML), Replay: store,
		OnFetchError: func(err error) { slog.Warn("SAML identity provider metadata refresh failed", "err", err) },
	})
	auth := authn.New(authn.Deps{
		Keys:             store,
		OrganizationKeys: store,
		Sessions:         store,
		Tokens:           tokens,
		Verifying:        tokens,
		OIDC:             verifier,
		IssuerAllowed: func(issuer string) bool {
			return apikey.IssuerAllowed(d.Settings.OIDCAPIKeys.AllowedIssuers, issuer)
		},
		Audience:           d.Audience,
		Operators:          d.Settings.Operator.operators(),
		OperatorAudience:   d.OperatorAudience,
		SCIMAudience:       scim.Audience(d.PublicURL),
		TTL:                d.Settings.Tokens.API.TTL,
		WorkerTTL:          d.Settings.Tokens.Worker.TTL,
		RunTTL:             d.Settings.Tokens.Run.TTL,
		RunAPITTL:          d.Settings.Tokens.RunAPI.TTL,
		Accounts:           store,
		Federation:         federation,
		Subjects:           store,
		FederationIssuer:   federationIssuer,
		FederationAudience: d.Settings.Federation.Audience,
		FederationTTL:      d.Settings.Tokens.Federation.TTL,
		BreakGlass:         store,
		Admission:          store,
		Entry:              store,
		AccountAdmin:       decide.Admin,
		Idle:               d.Settings.Session.IdleTimeout,
		MaxAge:             d.Settings.Session.MaxAge,
		Now:                now,
	})
	store.WithSessionInvalidations(auth.Cache().Drop)
	keys := apikey.NewService(apikey.Deps{
		Store:          store,
		Authz:          decide,
		Drop:           auth.Cache().Drop,
		AllowedIssuers: d.Settings.OIDCAPIKeys.AllowedIssuers,
		Now:            now,
	})
	orgs := operator.NewService(operator.Deps{Store: store, Drop: auth.Cache().Drop, Now: now})
	orgAdmin := orgadmin.NewService(orgadmin.Deps{
		Store: store, Features: d.Features, Drop: auth.Cache().Drop,
		SessionMaxAge: d.Settings.Session.MaxAge, SessionIdle: d.Settings.Session.IdleTimeout, Now: now,
	})
	// Without a public URL whose host is a domain name there is no relying
	// party, so security keys are unavailable and the service refuses their
	// ceremonies and enforcement; the rest of the server still serves, as
	// a lab or local setup reached at an IP address needs.
	var party *mfa.RelyingParty
	if d.PublicURL != "" {
		party, err = mfa.NewRelyingParty(d.PublicURL, "infraweave")
		switch {
		case errors.Is(err, mfa.ErrNoRelyingParty):
			slog.Warn("security keys are unavailable: server.public_url's host is an IP address, not a domain name",
				"public_url", d.PublicURL)
		case err != nil:
			return nil, fmt.Errorf("%w: server.public_url: %w", ErrConfig, err)
		}
	}
	securityKeys := mfa.NewService(mfa.Deps{
		Store: store, Party: party, Sessions: store, Admins: orgAdmin, Drop: auth.Cache().Drop, Now: now,
	})
	scimClients := scim.NewClients(scim.ClientDeps{
		Store: store, Admins: orgAdmin, Tokens: tokens, Features: d.Features,
		Drop: auth.Cache().Drop, PublicURL: d.PublicURL, Now: now,
	})
	grants := oauth.NewService(oauth.Deps{
		Store:        store,
		Tokens:       tokens,
		Confidential: scimClients,
		Drop:         auth.Cache().Drop,
		PublicURL:    d.PublicURL,
		AccessTTL:    d.Settings.Tokens.OAuthAccess.TTL,
		RefreshTTL:   d.Settings.Tokens.OAuthRefresh.TTL,
		CodeTTL:      d.Settings.Tokens.OAuthCode.TTL,
		Now:          now,
	})
	// GitHub is reached through the verifier's client, so a GitHub
	// Enterprise Server under a private CA is trusted by the same ca_file.
	signIn := sso.NewSignIn(sso.SignInDeps{
		Store: store, Party: verifier, SAML: samlParty, GitHub: githuboauth.New(verifier.Client(outbound.GitHubOAuth)),
		Admins: orgAdmin, Features: d.Features,
		Drop: auth.Cache().Drop, PublicURL: d.PublicURL,
		Idle: d.Settings.Session.IdleTimeout, MaxAge: d.Settings.Session.MaxAge, Now: now,
	})
	scimServer, err := scimserver.New(scim.NewProvisioner(scim.Deps{
		Store: store, Features: d.Features, Drop: auth.Cache().Drop, Now: now,
	}), scim.Audience(d.PublicURL), slog.Default())
	if err != nil {
		return nil, fmt.Errorf("access: SCIM service provider: %w", err)
	}
	links := linking.NewService(linking.Deps{
		Store: store, Admins: orgAdmin, SignIn: signIn, Drop: auth.Cache().Drop,
		PublicURL: d.PublicURL, Now: now,
	})
	subjects := http.NewSubjects()
	// A request names a space by its slug, as the API's Space ID is.
	subjects.Register(accessapi.EntitySpace, func(ctx context.Context, acct kernel.AccountID, slug string) (kernel.ULID, error) {
		sp, err := store.Space(ctx, acct, slug)
		if errors.Is(err, port.ErrNotFound) {
			return kernel.ULID{}, accessapi.ErrNoSubject
		}
		return sp.ID, err //nolint:wrapcheck // the store names the read
	})
	for entity, kind := range bindingEntities {
		subjects.Register(entity, bindingSpace(store, kind))
	}
	return &Domain{
		store:      store,
		tokens:     tokens,
		federation: federation,
		authn:      auth,
		exchanges:  authn.NewExchanges(auth),
		authz:      decide,
		subjects:   subjects,
		keys:       keys,
		orgs:       orgs,
		orgAdmin:   orgAdmin,
		providers: sso.NewService(sso.Deps{
			Store: store, Admins: orgAdmin, Features: d.Features, Discovery: verifier, SAML: samlParty,
			Drop: auth.Cache().Drop, Now: now,
		}),
		signIn:  signIn,
		linking: links,
		mfa:     securityKeys,
		settings: settings.NewService(
			settings.Deps{Store: store, Authz: decide, Admins: orgAdmin, Drop: auth.Cache().Drop, Now: now},
		),
		users:          user.NewService(user.Deps{Store: store, Drop: auth.Cache().Drop, Now: now}),
		groups:         group.NewService(group.Deps{Store: store, Now: now}),
		roles:          role.NewService(role.Deps{Store: store}),
		reviewMetadata: reviewmeta.New(reviewmeta.Deps{DB: d.DB, Store: store}),
		bindings: binding.NewService(
			binding.Deps{Store: store, Authz: decide},
		),
		holders: holder.NewService(store, decide),
		chat:    chat.NewService(chat.Deps{Store: store, Snapshots: decide, Now: now}),
		oauth:   grants,
		terraformLogin: terraformlogin.NewService(terraformlogin.Deps{
			Store: store, Tokens: tokens, Audience: d.Audience, Drop: auth.Cache().Drop,
			CodeTTL: d.Settings.Tokens.OAuthCode.TTL, TokenTTL: d.Settings.Tokens.TerraformCLI.TTL, Now: now,
		}),
		scim:       scimClients,
		scimServer: scimServer,
		spaces: space.NewService(
			space.Deps{Store: store, Authz: decide, Now: now},
		),
		manual:            manual,
		publicURL:         d.PublicURL,
		build:             http.Build{Version: d.Version, Commit: d.Commit, BuildDate: d.BuildDate},
		federationIssuer:  federationIssuer,
		federationJWKSURI: d.Settings.Federation.JWKSURI,
	}, nil
}

// kmsRefs are keys as signing_keys.kms_key_ref stores them, oldest first.
func kmsRefs(keys []KMSKey) []string {
	refs := make([]string, 0, len(keys))
	for _, k := range keys {
		refs = append(refs, k.String())
	}
	return refs
}

// API is the domain's partial of the API's strict server; a nil domain's
// serves nothing it can answer, for tests that construct none.
func (d *Domain) API() AccessAPI {
	if d == nil {
		return AccessAPI{}
	}
	return http.NewServer(http.Services{
		Auth: d.authn, Keys: d.keys, Authz: d.authz, Spaces: d.spaces, Accounts: d.store,
		Settings: d.settings, Orgs: d.orgAdmin, Providers: d.providers, SignIn: d.signIn, Users: d.users,
		Groups: d.groups, Roles: d.roles,
		Bindings: d.bindings, Holders: d.holders, Chat: d.chat, OAuth: d.oauth, Linking: d.linking, SCIM: d.scim,
		MFA: d.mfa, Build: d.build, Atomic: d.store.Atomic,
	})
}

// OperatorAPI is the domain's partial of the operator API's strict
// server; a nil domain's serves nothing it can answer.
func (d *Domain) OperatorAPI() AccessOperatorAPI {
	if d == nil {
		return AccessOperatorAPI{}
	}
	return http.NewOperatorServer(d.orgs)
}

// OrganizationID resolves an organization's slug for another domain's
// operator operations, which name organizations as the operator does;
// ok is false when no organization has it.
func (d *Domain) OrganizationID(ctx context.Context, slug string) (id kernel.OrganizationID, ok bool, err error) {
	o, err := d.orgs.Get(ctx, slug)
	switch {
	case errors.Is(err, port.ErrNotFound):
		return id, false, nil
	case err != nil:
		return id, false, fmt.Errorf("access: %w", err)
	}
	return o.ID, true, nil
}

// OrganizationAccounts lists an organization's accounts for another
// domain's operator operations, oldest first; ok is false when no
// organization has the slug.
func (d *Domain) OrganizationAccounts(ctx context.Context, slug string) ([]accessapi.OrganizationAccount, bool, error) {
	o, err := d.orgs.Get(ctx, slug)
	switch {
	case errors.Is(err, port.ErrNotFound):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("access: %w", err)
	}
	out := make([]accessapi.OrganizationAccount, 0, len(o.Accounts))
	for _, a := range o.Accounts {
		out = append(out, accessapi.OrganizationAccount{ID: a.ID, Slug: string(a.Slug), Name: a.Name})
	}
	return out, true, nil
}

// Seats counts the seats in use in org and in acct for another domain's
// reads: each active member and each API key holding a seat, as the seats
// limit counts them.
func (d *Domain) Seats(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID) (featuresapi.Usage, error) {
	return d.store.Seats(ctx, org, acct) //nolint:wrapcheck // the store names itself
}

// AccountSeats reads who uses an account, for the usage the runs domain
// reports.
func (d *Domain) AccountSeats() accessapi.AccountSeats { return d.store }

// InstallationAccounts lists every account, by slug, for the metrics an
// operator scrapes of all of them.
func (d *Domain) InstallationAccounts(ctx context.Context) ([]accessapi.InstallationAccount, error) {
	return d.store.InstallationAccounts(ctx) //nolint:wrapcheck // the store names the read
}

// BindUsage binds the runs domain's reads of what an account used, which an
// organization's usage carries beside its limits.
func (d *Domain) BindUsage(f accessapi.UsageFigures) { d.orgAdmin.BindUsage(f) }

// Routes mounts the domain's pages and protocols beside the APIs on r:
// the break-glass login at accessapi.LoginPattern, the sign-in through an
// organization's identity providers at the sign-in and OIDC patterns, an
// identity link's page and its sign-ins at the link patterns, the security
// key page and ceremonies at accessapi.MFAPatterns, the
// authorization server's endpoints at the OAuth patterns, Terraform's login
// protocol at the Terraform patterns, and the
// federation issuer's discovery document and JWKS at
// FederationDiscoveryPatterns. A nil domain's answer 501, as its API
// partial's operations do, so the routes the controls know of exist.
func (d *Domain) Routes(r chi.Router) {
	if d == nil {
		for _, p := range append([]string{
			accessapi.LoginPattern, accessapi.SignInPattern, accessapi.SignInOrganizationPattern,
			accessapi.SignInProviderPattern, accessapi.OIDCCallbackPattern,
			accessapi.OIDCBackchannelLogoutPattern, accessapi.OAuthMetadataPattern,
			accessapi.OAuthRegisterPattern, accessapi.OAuthAuthorizePattern,
			accessapi.OAuthTokenPattern, accessapi.LinkPattern, accessapi.LinkProviderPattern,
			accessapi.SAMLMetadataPattern, accessapi.SAMLACSPattern, accessapi.GitHubCallbackPattern,
			accessapi.TerraformLoginPattern, accessapi.TerraformTokenPattern,
		}, append(accessapi.MFAPatterns, d.FederationDiscoveryPatterns()...)...) {
			r.HandleFunc(p, func(w nethttp.ResponseWriter, _ *nethttp.Request) {
				problem.Write(w, problem.NotImplemented.New("No access domain serves this route."))
			})
		}
		for _, p := range accessapi.SCIMPatterns {
			r.HandleFunc(p, func(w nethttp.ResponseWriter, _ *nethttp.Request) {
				scimserver.Write(w, scimerrors.ScimError{
					Status: nethttp.StatusNotImplemented, Detail: "No access domain serves this route.",
				})
			})
		}
		return
	}
	for _, p := range accessapi.SCIMPatterns {
		r.Handle(p, d.scimServer)
	}
	http.NewLogin(d.authn, d.publicURL).Routes(r)
	http.NewSignIn(d.signIn, d.authn).Routes(r)
	http.NewMFA(d.mfa, d.signIn, d.authn, d.publicURL).Routes(r)
	http.NewLinking(d.linking, d.authn).Routes(r)
	http.NewOAuth(d.oauth).Routes(r)
	http.NewTerraformLogin(d.terraformLogin, d.authn, d.publicURL).Routes(r)
	http.NewFederationDiscovery(d.federation, d.federationIssuer, d.federationJWKSURI).Routes(r)
}

// Discovery is the domain's entry of the service discovery document,
// login.v1: Terraform's login protocol, through which terraform login and
// tofu login sign a member in, with the client ID terraform-cli and the
// authorization code grant alone. A nil domain's is the same, so the
// document names the routes Routes answers 501 at.
//
// ref: decision 0014 § "Host and discovery"
// ref: report 15 § 9.2
func (*Domain) Discovery() map[string]accessapi.LoginService {
	return map[string]accessapi.LoginService{"login.v1": {
		Authz:      accessapi.TerraformLoginPattern,
		Client:     terraformlogin.ClientID,
		GrantTypes: []string{terraformlogin.GrantType},
		Token:      accessapi.TerraformTokenPattern,
	}}
}

// FederationDiscoveryPatterns are the routes Routes serves the federation
// issuer's discovery document and JWKS at, for GET and HEAD:
// accessapi's federation patterns and, for an issuer with a path, both
// under that path too. A nil domain's are accessapi's.
func (d *Domain) FederationDiscoveryPatterns() []string {
	if d == nil {
		return http.FederationDiscoveryPatterns("")
	}
	return http.FederationDiscoveryPatterns(d.federationIssuer)
}

// Authenticator is the middleware that authenticates the API's requests.
func (d *Domain) Authenticator() accessapi.Authenticator {
	return http.NewAuthenticator(d.authn, d.publicURL)
}

// OperatorAuthenticator is the middleware that authenticates the operator
// API's requests, accepting operator tokens alone.
func (d *Domain) OperatorAuthenticator() accessapi.Authenticator {
	return http.NewOperatorAuthenticator(d.authn)
}

// WorkerAuthenticator is the middleware that authenticates the worker
// API's requests, accepting worker session tokens alone.
func (d *Domain) WorkerAuthenticator() accessapi.Authenticator {
	return http.NewWorkerAuthenticator(d.authn)
}

// SCIMAuthenticator is the middleware that authenticates the SCIM service
// provider's requests, accepting SCIM client tokens alone; a nil domain's
// refuses every request.
func (d *Domain) SCIMAuthenticator() accessapi.Authenticator {
	if d == nil {
		return scimserver.NewAuthenticator(func(context.Context, string) (kernel.Principal, token.Claims, error) {
			return kernel.Principal{}, token.Claims{}, authn.ErrUnauthenticated
		})
	}
	return scimserver.NewAuthenticator(d.authn.AuthenticateSCIM)
}

// StateAuthenticator is the middleware that authenticates the state
// backend's requests, accepting run tokens, API keys and the API's bearer
// tokens as HTTP Basic passwords alone.
func (d *Domain) StateAuthenticator() accessapi.Authenticator {
	return http.NewStateAuthenticator(d.authn, d.exchanges)
}

// RegistryAuthenticator is the middleware that authenticates the module
// registry protocol's requests, which it never challenges: a request it
// cannot authenticate passes with no principal. It shares the state
// backend's exchanges, so an API key keeps one token across both.
func (d *Domain) RegistryAuthenticator() accessapi.Authenticator {
	return http.NewRegistryAuthenticator(d.authn, d.exchanges)
}

// WatchSessions keeps the replica's session cache in step with
// revocations until ctx ends: a session:<id> message on sub, a
// subscription to infraweave_invalidate, drops that session, and a Resync,
// after which messages may have been lost, drops them all.
func (d *Domain) WatchSessions(ctx context.Context, sub *notify.Subscription) {
	cache := d.authn.Cache()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-sub.C:
			if m.Resync {
				cache.Flush()
			} else if id, ok := session.ParseKey(m.Payload); ok {
				cache.Drop(id)
			}
		}
	}
}

// ChatAuthorizer decides what requests from Slack and Microsoft Teams may do.
func (d *Domain) ChatAuthorizer() accessapi.ChatAuthorizer { return d.chat }

// Authorizer decides the authorization checks for every domain, from this
// replica's snapshots, which WatchAuthorization keeps current.
//
// ref: decision 0007
func (d *Domain) Authorizer() accessapi.Authorizer { return d.authz }

// StateReader decides a read of a stack's state by any caller but a run
// on its own stack, for the state backend.
func (d *Domain) StateReader() accessapi.StateReader { return d.authz }

// Requirer is the middleware internal/app puts after authentication in
// front of every API operation, deciding its action on its subject.
func (d *Domain) Requirer() accessapi.Requirer { return http.NewRequire(d.authz, d.subjects) }

// ResolveSubjects registers how the middleware finds the space of an
// entity kind another domain owns, such as a stack, by the ID a request
// names. internal/app registers each domain's before the API serves; the
// domain registers its own spaces'.
func (d *Domain) ResolveSubjects(entity string, f accessapi.SpaceOf) {
	d.subjects.Register(entity, f)
}

// WatchAuthorization keeps the replica's authorization snapshots in step
// with every replica's writes until ctx ends: an authz:<account> message
// on sub, a subscription to infraweave_invalidate, drops that account's
// snapshot, a Resync drops them all, and every refreshEvery the held
// snapshots whose account's version moved are dropped, in case a message
// was lost. A failed comparison is logged and the next one retries.
func (d *Domain) WatchAuthorization(ctx context.Context, sub *notify.Subscription, log *slog.Logger) {
	watchAuthorization(ctx, d.authz, sub.C, log)
}

func watchAuthorization(ctx context.Context, svc *authz.Service, msgs <-chan notify.Message, log *slog.Logger) {
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-msgs:
			if m.Resync {
				svc.Flush()
			} else if acct, ok := authz.ParseKey(m.Payload); ok {
				svc.Drop(acct)
			}
		case <-tick.C:
			if err := svc.Refresh(ctx); err != nil && ctx.Err() == nil {
				log.ErrorContext(ctx, "authorization versions unread", "error", err)
			}
		}
	}
}

// GuardSpaces registers g, by which another domain refuses deleting a
// space its rows name and a move that would cut a stack off an entity it
// reaches. internal/app registers each domain's guard before the API
// serves.
func (d *Domain) GuardSpaces(g accessapi.SpaceGuard) { d.spaces.Guard(g) }

// Spaces is what a domain that stores a space's ID calls to hold the
// space in its own transaction.
func (d *Domain) Spaces() accessapi.Spaces { return d.spaces }

// ClaimSpaces supplies nonblocking owner fences for worker assignment.
func (d *Domain) ClaimSpaces() accessapi.ClaimSpaces { return d.spaces }

// Accounts names each account by its slug to a domain that keeps only its
// ID.
func (d *Domain) Accounts() accessapi.Accounts { return accountSlugs{d.store} }

// accountSlugs is Accounts over the store.
type accountSlugs struct{ store *pg.Store }

func (a accountSlugs) Slug(ctx context.Context, acct kernel.AccountID) (string, error) {
	acc, err := a.store.Account(ctx, acct)
	if errors.Is(err, port.ErrNotFound) {
		return "", fmt.Errorf("%w: %s", accessapi.ErrNoAccount, acct)
	}
	return acc.Slug.String(), err //nolint:wrapcheck // the store names the read
}

// Find finds the account slug of any organization; accessapi.ErrNoAccount
// when no account has it.
func (a accountSlugs) Find(ctx context.Context, slug string) (accessapi.OwnerAccount, error) {
	acc, err := a.store.AccountWithSlug(ctx, kernel.Slug(slug))
	switch {
	case errors.Is(err, port.ErrNotFound):
		return accessapi.OwnerAccount{}, fmt.Errorf("%w: %s", accessapi.ErrNoAccount, slug)
	case err != nil:
		return accessapi.OwnerAccount{}, err //nolint:wrapcheck // the store names the read
	}
	return accessapi.OwnerAccount{ID: acc.ID, Organization: acc.OrganizationID}, nil
}

// AccountsBySlug finds an account by its slug for a domain that names
// accounts by their subdomains.
func (d *Domain) AccountsBySlug() accessapi.AccountsBySlug { return accountSlugs{d.store} }

// AccountOrganization is the organization that holds acct, for work
// outside a request that knows only its account, as a queued job does;
// the zero ID when no account acct exists.
func (d *Domain) AccountOrganization(ctx context.Context, acct kernel.AccountID) (kernel.OrganizationID, error) {
	a, err := d.store.Account(ctx, acct)
	switch {
	case errors.Is(err, port.ErrNotFound):
		return kernel.OrganizationID{}, nil
	case err != nil:
		return kernel.OrganizationID{}, err //nolint:wrapcheck // the store names the read
	}
	return a.OrganizationID, nil
}

// Cron is the domain's periodic tasks: authn.sessions.expire, hourly,
// which also deletes the authorization server's ended requests and unused
// clients, the ended OIDC sign-in requests and the expired back-channel
// logout tokens, and authn.keys.rotate, daily, unless auth.signing.rotation
// is manual, which rotates the api-token keys and then the federation keys,
// each in its own transaction, the second whether or not the first fails.
func (d *Domain) Cron() []cron.Task {
	tasks := make([]cron.Task, 0, 2)
	tasks = append(tasks, cron.Task{
		Kind:  ExpireSessions,
		Every: expireEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			//nolint:wrapcheck // each names itself
			return errors.Join(d.authn.Expire(ctx), d.oauth.Expire(ctx), d.signIn.Expire(ctx),
				d.terraformLogin.Expire(ctx))
		},
	})
	if d.manual {
		return tasks
	}
	return append(tasks, cron.Task{
		Kind:  RotateKeys,
		Every: token.RotateEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			//nolint:wrapcheck // each names its purpose
			return errors.Join(d.tokens.Rotate(ctx), d.federation.Rotate(ctx))
		},
	})
}

// LoadSigningKeys opens the keys that sign API and federation tokens.
func (d *Domain) LoadSigningKeys(ctx context.Context) error {
	return errors.Join(d.tokens.Load(ctx), d.federation.Load(ctx)) //nolint:wrapcheck // each names its purpose
}

// ReviewMetadata supplies the access-owned immutable context of run reviewers.
func (d *Domain) ReviewMetadata() accessapi.ReviewMetadataReader {
	if d == nil {
		return nil
	}
	return d.reviewMetadata
}
