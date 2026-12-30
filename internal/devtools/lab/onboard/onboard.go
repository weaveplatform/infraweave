package onboard

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/pkg/client/api"
	"github.com/weaveplatform/infraweave/pkg/client/operator"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The tenants onboarding creates, by the names the deployment manifest's
// keyFiles and the acceptance harness give them, and the worker-pool
// controller's key.
const (
	// AccountAdmin is the space-admin key of the primary account.
	AccountAdmin = "accountAdmin"
	// NoRole is a key of the primary account with no role binding.
	NoRole = "noRole"
	// OtherAccount is the admin key of another account of the same
	// organization.
	OtherAccount = "otherAccount"
	// OtherOrg is the admin key of an account of another organization.
	OtherOrg = "otherOrg"
	// BusinessAdmin is the admin key of the account of the organization on
	// BusinessTier, which onboarding creates only when it grants private
	// workers.
	BusinessAdmin = "businessAdmin"
	// WorkerPoolController is the key the deployment stage registers
	// Managed pools with.
	WorkerPoolController = "workerPoolController"
)

// The accounts onboarding creates. Account slugs are unique across the
// installation, so each organization's account has its own.
const (
	// AccountSlug is the primary account, which a run's worker pools
	// register in.
	AccountSlug = "lab"
	// OtherAccountSlug is the second account of the primary organization.
	OtherAccountSlug = "lab-other"
	// OtherOrgAccount is the account of the other organization.
	OtherOrgAccount = "lab-other-org"
	// BusinessAccount is the account of the organization on BusinessTier.
	BusinessAccount = "lab-business"
	// BreakGlassLogin is the break-glass credential's login in every
	// organization.
	BreakGlassLogin = "lab-break-glass"
)

// The record's states, in the order onboarding reaches them.
const (
	StatusCreating  = "creating"
	StatusCreated   = "created"
	StatusOnboarded = "onboarded"
)

var ulid = regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`)

// Platform is where onboarding goes: the platform's public origin and the
// issuer of the run's identity provider (Dex).
type Platform struct {
	PublicURL string
	Issuer    string
}

// Secrets are what onboarding authenticates with. They reach only request
// bodies, never an argument, log line, journal record or error.
type Secrets struct {
	// OperatorID and OperatorSecret are an operator key of the platform.
	OperatorID, OperatorSecret string
	// BreakGlassPassword is the break-glass credential's password and
	// BreakGlassHash its PBKDF2 hash, which creates it.
	BreakGlassPassword, BreakGlassHash string
	// ClientID and ClientSecret are the platform's client of the identity
	// provider.
	ClientID, ClientSecret string
	// UserEmail and UserPassword sign the provider's test user in.
	UserEmail, UserPassword string
}

// Config is what onboarding and offboarding share.
type Config struct {
	Platform Platform
	Secrets  Secrets
	// RootCAs verifies the platform's and the provider's certificates; nil
	// is the system's roots.
	RootCAs *x509.CertPool
	// Progress, when set, is called with each request's step before it is
	// sent; a step names no value.
	Progress func(step string)
	// Dial, when set, opens every connection instead of the system's
	// resolver and any proxy: it reaches a platform or provider whose
	// issuer names a host only its own network resolves, while TLS still
	// verifies that name.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// PrivateWorkers, when greater than zero, puts the primary and the other
	// organization on the Enterprise tier with billing on, the only place
	// a limit is enforced, grants the primary organization a private-workers
	// limit of this value, and onboards a third organization on
	// BusinessTier with no grant, whose tier's own limit one
	// gherkin feature scenario reaches; zero onboards the two on the platform's default
	// tier with no operator call beyond creating and deleting them.
	PrivateWorkers int
	// RecordLeftovers, when set, receives from Offboard every stack and
	// integration whose name carries ScenarioPrefix found so far, each
	// time an account has been listed and before any of them is deleted.
	// A record it refuses stops offboarding, so a leak is never deleted
	// unrecorded.
	RecordLeftovers func(leftovers []string) error
	// Steady is how long WaitReady wants every answer to be a good one; zero is
	// content with the first.
	Steady time.Duration

	transport http.RoundTripper
	clock     clock
	unsent    time.Duration
	// fresh opens a connection for every request.
	fresh bool
}

func (c *Config) browser() *browser {
	if c.unsent == 0 {
		c.unsent = unsentWindow
	}
	return newBrowser(c)
}

// Organization is one organization onboarding created, as far as it got.
type Organization struct {
	Slug string `json:"slug"`
	ID   string `json:"id,omitempty"`
	// Provider is the OIDC provider registered for the test user, and
	// Enabled whether its enabling sign-in completed, after which the test
	// user can sign in to offboard.
	Provider string    `json:"provider,omitempty"`
	Enabled  bool      `json:"enabled,omitempty"`
	Accounts []Account `json:"accounts,omitempty"`
	// Entitlement is what onboarding set of the organization's tier,
	// billing and limits, when Config.PrivateWorkers asked for it.
	Entitlement *Entitlement `json:"entitlement,omitempty"`
}

// The tier and limit an onboarding with Config.PrivateWorkers sets.
// Enterprise is the one seeded tier holding multiple-vcs-integrations,
// which a gherkin feature scenario needs to create a non-default VCS
// integration in its own space. The tier sets no private-workers value;
// the grant sets the primary organization's alone, and the second
// organization's private workers are unlimited.
const (
	EntitledTier        = "Enterprise"
	PrivateWorkersLimit = "private-workers"
	// BusinessTier is the tier of the third organization, whose
	// private-workers value is the tier's own.
	BusinessTier = "Business"
)

// Entitlement is the tier, the billing switch and the limit grant
// onboarding set for one organization. Limit and Granted are empty for
// an organization that keeps its tier's limits.
type Entitlement struct {
	Limit   string `json:"limit,omitempty"`
	Granted int    `json:"granted,omitempty"`
	Tier    string `json:"tier"`
	Billing bool   `json:"billing"`
}

// Account is one account onboarding created or claimed, and the IDs of
// the keys it minted there by name.
type Account struct {
	Slug string            `json:"slug"`
	ID   string            `json:"id,omitempty"`
	Keys map[string]string `json:"keys,omitempty"`
}

// Record is what onboarding created, journaled as it grows so a failed
// onboarding is offboarded. It holds IDs and slugs, never a secret.
type Record struct {
	Status string `json:"status"`
	// Organizations are the primary organization, the other one and, when
	// onboarding granted private workers, the business one.
	Organizations []Organization `json:"organizations"`
	// RootSpaceID is the primary account's top space, and RunSpaceID the
	// space under it that the run creates everything in.
	RootSpaceID string `json:"rootSpaceId,omitempty"`
	RunSpaceID  string `json:"runSpaceId,omitempty"`
}

// EvidenceFile is the name a run publishes Evidence under.
const EvidenceFile = "onboarding.json"

// Evidence is the part of a record a run publishes.
type Evidence struct {
	Organization   string `json:"organization"`
	OrganizationID string `json:"organizationId"`
	Account        string `json:"account"`
	AccountID      string `json:"accountId"`
	RootSpaceID    string `json:"rootSpaceId"`
	RunSpaceID     string `json:"runSpaceId"`
	// Entitlements are each organization's entitlement, in the record's
	// order, when onboarding set any.
	Entitlements []Entitlement `json:"entitlements,omitempty"`
}

// Evidence returns the primary organization's and account's slugs and
// IDs, and the root and run spaces'.
func (r Record) Evidence() Evidence {
	e := Evidence{RootSpaceID: r.RootSpaceID, RunSpaceID: r.RunSpaceID}
	if len(r.Organizations) > 0 {
		o := r.Organizations[0]
		e.Organization, e.OrganizationID = o.Slug, o.ID
		if len(o.Accounts) > 0 {
			e.Account, e.AccountID = o.Accounts[0].Slug, o.Accounts[0].ID
		}
	}
	for _, o := range r.Organizations {
		if o.Entitlement != nil {
			e.Entitlements = append(e.Entitlements, *o.Entitlement)
		}
	}
	return e
}

// OrganizationSlug is the run's organization, derived from its owner so a
// retried offboarding finds the organization a failed onboarding created.
func OrganizationSlug(owner string) string {
	return "iwlab-" + journal.ShortID(owner)
}

// OtherOrganizationSlug is the run's second organization.
func OtherOrganizationSlug(owner string) string { return OrganizationSlug(owner) + "-other" }

// BusinessOrganizationSlug is the run's organization on BusinessTier.
func BusinessOrganizationSlug(owner string) string { return OrganizationSlug(owner) + "-business" }

// KeyFile is the file in directory that holds the key name names.
func KeyFile(directory, name string) string { return filepath.Join(directory, name+".json") }

// KeyFiles are the files in directory of every key onboarding mints, by
// name, as the deployment manifest's platform section names them.
func KeyFiles(directory string) map[string]string {
	files := map[string]string{}
	for _, name := range []string{AccountAdmin, NoRole, OtherAccount, OtherOrg, BusinessAdmin, WorkerPoolController} {
		files[name] = KeyFile(directory, name)
	}
	return files
}

// onboarding is one Onboard call's state.
type onboarding struct {
	c         *Config
	owner     string
	directory string
	journal   func(Record) error
	record    Record
	operator  string
}

// Onboard creates the run's organizations, accounts, run space and keys
// through the platform's public API alone, signing in through the run's
// identity provider as its test user. directory receives each key as
// <name>.json, created new with mode 0600, holding its id and secret.
// journal, when set, is called with the record each time it grows. The
// returned record is complete; on error, the last one journaled says what
// offboarding has to remove.
func Onboard(ctx context.Context, c Config, owner, directory string, journal func(Record) error) (Record, error) {
	o := &onboarding{c: &c, owner: owner, directory: directory, journal: journal}
	o.record = Record{Status: StatusCreating, Organizations: []Organization{{
		Slug: OrganizationSlug(owner), Accounts: []Account{{Slug: AccountSlug}},
	}}}
	if err := o.save(); err != nil {
		return o.record, err
	}
	token, err := operatorToken(ctx, c.browser(), c.Secrets)
	if err != nil {
		return o.record, err
	}
	o.operator = token
	if err := o.primary(ctx); err != nil {
		return o.record, err
	}
	o.record.Organizations = append(o.record.Organizations, Organization{
		Slug: OtherOrganizationSlug(owner), Accounts: []Account{{Slug: OtherOrgAccount}},
	})
	if err := o.save(); err != nil {
		return o.record, err
	}
	if err := o.admin(ctx, 1, OtherOrg); err != nil {
		return o.record, err
	}
	if c.PrivateWorkers > 0 {
		o.record.Organizations = append(o.record.Organizations, Organization{
			Slug: BusinessOrganizationSlug(owner), Accounts: []Account{{Slug: BusinessAccount}},
		})
		if err := o.save(); err != nil {
			return o.record, err
		}
		if err := o.admin(ctx, len(o.record.Organizations)-1, BusinessAdmin); err != nil {
			return o.record, err
		}
	}
	o.record.Status = StatusOnboarded
	return o.record, o.save()
}

func (o *onboarding) save() error {
	if o.journal == nil {
		return nil
	}
	if err := o.journal(o.record); err != nil {
		return fmt.Errorf("journal the onboarding: %w", err)
	}
	return nil
}

// primary onboards the primary organization: its AccountSlug account with
// the run space and the controller, accountAdmin and noRole keys, and its
// OtherAccountSlug account with the otherAccount key.
func (o *onboarding) primary(ctx context.Context) error {
	org := &o.record.Organizations[0]
	b, member, err := o.organization(ctx, org)
	if err != nil {
		return err
	}
	// An account the organization creates is claimed at creation, so the
	// other account is created while the session is still the
	// organization's.
	other, err := b.call("other account create", func() (*http.Response, error) {
		return b.api.OrganizationAccountCreate(ctx, &api.OrganizationAccountCreateParams{}, api.OrganizationAccountCreateRequest{
			Admin: member, Name: OtherAccountSlug, Slug: OtherAccountSlug,
		})
	}, http.StatusCreated)
	if err != nil {
		return err
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := other.decode("other account create", &created); err != nil {
		return err
	}
	if !ulid.MatchString(created.ID) {
		return refused("other account create")
	}
	org.Accounts = append(org.Accounts, Account{Slug: OtherAccountSlug, ID: created.ID})
	if err := o.save(); err != nil {
		return err
	}

	primary := &org.Accounts[0]
	root, err := o.enter(ctx, b, primary)
	if err != nil {
		return err
	}
	o.record.RootSpaceID = root
	if err := o.runSpace(ctx, b, root); err != nil {
		return err
	}
	for _, key := range []struct{ name, role string }{
		{WorkerPoolController, "worker-pool-controller"}, {AccountAdmin, "space-admin"}, {NoRole, ""},
	} {
		if err := o.mint(ctx, b, primary, key.name, key.role, root); err != nil {
			return err
		}
	}
	otherAccount := &org.Accounts[1]
	otherRoot, err := o.enter(ctx, b, otherAccount)
	if err != nil {
		return err
	}
	return o.mint(ctx, b, otherAccount, OtherAccount, "space-admin", otherRoot)
}

// admin onboards the record's i-th organization: its account and the
// space-admin key name on its top space.
func (o *onboarding) admin(ctx context.Context, i int, name string) error {
	org := &o.record.Organizations[i]
	b, _, err := o.organization(ctx, org)
	if err != nil {
		return err
	}
	account := &org.Accounts[0]
	root, err := o.enter(ctx, b, account)
	if err != nil {
		return err
	}
	return o.mint(ctx, b, account, name, "space-admin", root)
}

// organization creates org with its first account and the break-glass
// credential, registers the identity provider through the break-glass
// session, enables it by signing the test user in, and claims the account
// for the test user. It returns the browser signed in as the test user and
// the test user's member ID.
func (o *onboarding) organization(ctx context.Context, org *Organization) (*browser, string, error) {
	b := o.c.browser()
	account := org.Accounts[0].Slug
	hash := o.c.Secrets.BreakGlassHash
	a, err := b.call("organization create", func() (*http.Response, error) {
		return b.operator.OrganizationCreate(ctx, &operator.OrganizationCreateParams{}, operator.OrganizationCreateInput{
			Slug: org.Slug, Name: "infraweave lab " + org.Slug,
			Account:    operator.AccountInput{Slug: account, Name: account},
			BreakGlass: &operator.BreakGlassInput{Login: BreakGlassLogin, PasswordHash: &hash},
		}, bearer(o.operator))
	}, http.StatusOK, http.StatusCreated)
	if err != nil {
		return nil, "", err
	}
	var created operator.Organization
	if err := a.decode("organization create", &created); err != nil {
		return nil, "", err
	}
	org.ID = created.Id
	o.record.Status = StatusCreated
	if err := o.save(); err != nil {
		return nil, "", err
	}
	if err := o.entitle(ctx, b, org); err != nil {
		return nil, "", err
	}

	if _, err := b.postForm(ctx, "break-glass sign-in", b.origin+"/admin-login/"+url.PathEscape(org.Slug),
		url.Values{"login": {BreakGlassLogin}, "password": {o.c.Secrets.BreakGlassPassword}}, http.StatusSeeOther); err != nil {
		return nil, "", err
	}
	if !b.hasSession() {
		return nil, "", refused("break-glass session")
	}
	if _, err := b.call("identity provider create", func() (*http.Response, error) {
		return b.api.OidcCreate(ctx, &api.OidcCreateParams{}, api.OidcCreateRequest{
			IdentityProviderHost: o.c.Platform.Issuer, ClientId: o.c.Secrets.ClientID, ClientCredentials: o.c.Secrets.ClientSecret,
		})
	}, http.StatusOK, http.StatusCreated); err != nil {
		return nil, "", err
	}
	provider, err := oidcProvider(ctx, b)
	if err != nil {
		return nil, "", err
	}
	org.Provider = provider
	if err := o.save(); err != nil {
		return nil, "", err
	}
	// The enabling sign-in replaces the break-glass session with the test
	// user's, the provider's admin login.
	if err := b.signIn(ctx, signInURL(b, org, "enable"), o.c.Secrets.UserEmail, o.c.Secrets.UserPassword); err != nil {
		return nil, "", err
	}
	org.Enabled = true
	if err := o.save(); err != nil {
		return nil, "", err
	}
	member, err := memberID(ctx, b)
	if err != nil {
		return nil, "", err
	}
	if _, err := b.call("account claim", func() (*http.Response, error) {
		return b.api.OrganizationAccountClaim(ctx, account, &api.OrganizationAccountClaimParams{},
			api.OrganizationAccountClaimRequest{Admin: member})
	}, http.StatusOK); err != nil {
		return nil, "", err
	}
	return b, member, nil
}

// entitle puts org on EntitledTier, or the business organization on
// BusinessTier, with billing on and, for the primary organization, grants
// PrivateWorkersLimit, when Config.PrivateWorkers asks for it, recording
// each as it lands. Billing is the platform's one switch, so every later
// organization's call finds it on already.
func (o *onboarding) entitle(ctx context.Context, b *browser, org *Organization) error {
	if o.c.PrivateWorkers <= 0 {
		return nil
	}
	tier := EntitledTier
	if org.Slug == BusinessOrganizationSlug(o.owner) {
		tier = BusinessTier
	}
	if _, err := b.call("organization tier set", func() (*http.Response, error) {
		return b.operator.OrganizationTierSet(ctx, org.Slug, operator.TierChoice{Tier: tier}, bearer(o.operator))
	}, http.StatusOK); err != nil {
		return err
	}
	org.Entitlement = &Entitlement{Tier: tier}
	if err := o.save(); err != nil {
		return err
	}
	if _, err := b.call("billing set", func() (*http.Response, error) {
		return b.operator.BillingSet(ctx, operator.BillingInput{Enabled: true}, bearer(o.operator))
	}, http.StatusOK); err != nil {
		return err
	}
	org.Entitlement.Billing = true
	if err := o.save(); err != nil {
		return err
	}
	if org.Slug != OrganizationSlug(o.owner) {
		return nil
	}
	value := int64(o.c.PrivateWorkers)
	if _, err := b.call("private-workers grant", func() (*http.Response, error) {
		return b.operator.OrganizationLimitGrant(ctx, org.Slug, PrivateWorkersLimit, operator.LimitGrantInput{Value: &value},
			bearer(o.operator))
	}, http.StatusOK); err != nil {
		return err
	}
	org.Entitlement.Limit, org.Entitlement.Granted = PrivateWorkersLimit, o.c.PrivateWorkers
	return o.save()
}

func signInURL(b *browser, org *Organization, purpose string) string {
	u := b.origin + "/auth/login/" + url.PathEscape(org.Slug) + "/" + url.PathEscape(org.Provider)
	if purpose != "" {
		u += "?purpose=" + url.QueryEscape(purpose)
	}
	return u
}

func operatorToken(ctx context.Context, b *browser, s Secrets) (string, error) {
	return exchange(ctx, b, "operator token", s.OperatorID, s.OperatorSecret)
}

func exchange(ctx context.Context, b *browser, step, id, secret string) (string, error) {
	a, err := b.call(step, func() (*http.Response, error) {
		return b.api.ApiKeyUser(ctx, &api.ApiKeyUserParams{}, api.ApiKeyUserRequest{Id: id, Secret: secret})
	}, http.StatusOK, http.StatusCreated)
	if err != nil {
		return "", err
	}
	var user api.User
	if err := a.decode(step, &user); err != nil || user.Jwt == "" {
		return "", refused(step)
	}
	return user.Jwt, nil
}

// oidcProvider returns the ID of the organization's one OIDC provider.
func oidcProvider(ctx context.Context, b *browser) (string, error) {
	const step = "identity provider list"
	a, err := b.call(step, func() (*http.Response, error) { return b.api.OrganizationIdentityProviders(ctx) }, http.StatusOK)
	if err != nil {
		return "", err
	}
	var list api.OrganizationIdentityProviderList
	if err := a.decode(step, &list); err != nil {
		return "", err
	}
	var found []string
	for _, p := range list.Items {
		if p.Kind == api.OrganizationIdentityProviderKindOIDC {
			found = append(found, p.Id)
		}
	}
	if len(found) != 1 || found[0] == "" {
		return "", refused(step)
	}
	return found[0], nil
}

// memberID returns the ULID of the one active member signed in as the
// viewer. The viewer's ID is its login; a claim names the member's ULID,
// which only the organization's member list carries beside the login.
func memberID(ctx context.Context, b *browser) (string, error) {
	a, err := b.call("viewer", func() (*http.Response, error) { return b.api.Viewer(ctx) }, http.StatusOK)
	if err != nil {
		return "", err
	}
	var viewer api.User
	if err := a.decode("viewer", &viewer); err != nil {
		return "", err
	}
	var found []string
	var cursor *string
	for {
		a, err := b.call("member list", func() (*http.Response, error) {
			return b.api.OrganizationMembers(ctx, &api.OrganizationMembersParams{Cursor: cursor})
		}, http.StatusOK)
		if err != nil {
			return "", err
		}
		var page api.OrganizationMemberPage
		if err := a.decode("member list", &page); err != nil {
			return "", err
		}
		for _, m := range page.Items {
			if m.Login == viewer.Id && m.Status == api.OrganizationMemberStatusACTIVE {
				found = append(found, m.Id)
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(found) != 1 || !ulid.MatchString(found[0]) {
		return "", refused("member list")
	}
	return found[0], nil
}

// enter switches the session to account and returns its top space. A
// Managed pool's spec.account must equal what /id answers for the
// controller's key.
func (o *onboarding) enter(ctx context.Context, b *browser, account *Account) (string, error) {
	id, err := switchAccount(ctx, b, account.Slug)
	if err != nil {
		return "", err
	}
	if account.ID != "" && account.ID != id {
		return "", refused("account list")
	}
	account.ID = id
	if err := o.save(); err != nil {
		return "", err
	}
	a, err := b.call("account ID", func() (*http.Response, error) { return b.api.Id(ctx) }, http.StatusOK)
	if err != nil {
		return "", err
	}
	var answered string
	if err := a.decode("account ID", &answered); err != nil || answered != id || !ulid.MatchString(answered) {
		return "", refused("account ID")
	}
	return rootSpace(ctx, b)
}

// switchAccount starts an account session in the account slug names and
// returns its ID.
func switchAccount(ctx context.Context, b *browser, slug string) (string, error) {
	a, err := b.call("account list", func() (*http.Response, error) { return b.api.AuthAccounts(ctx) }, http.StatusOK)
	if err != nil {
		return "", err
	}
	var accounts []api.AuthAccount
	if err := a.decode("account list", &accounts); err != nil {
		return "", err
	}
	var found []string
	for _, account := range accounts {
		if account.Slug == slug {
			found = append(found, account.Id)
		}
	}
	if len(found) != 1 {
		return "", refused("account list")
	}
	if _, err := b.call("account session", func() (*http.Response, error) {
		return b.api.AuthSessionAccount(ctx, &api.AuthSessionAccountParams{}, api.AuthSessionAccountRequest{Account: found[0]})
	}, http.StatusOK); err != nil {
		return "", err
	}
	return found[0], nil
}

// rootSpace returns the ID of the account's one space without a parent.
func rootSpace(ctx context.Context, b *browser) (string, error) {
	const step = "space list"
	var roots []string
	var cursor *string
	for {
		a, err := b.call(step, func() (*http.Response, error) {
			return b.api.Spaces(ctx, &api.SpacesParams{Cursor: cursor})
		}, http.StatusOK)
		if err != nil {
			return "", err
		}
		var page api.SpacePage
		if err := a.decode(step, &page); err != nil {
			return "", err
		}
		for _, s := range page.Items {
			if s.ParentSpace == nil {
				roots = append(roots, s.Id)
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(roots) != 1 || roots[0] == "" {
		return "", refused(step)
	}
	return roots[0], nil
}

// runSpace creates the run's space under root, named for its owner. It
// inherits nothing, so the run sees only what it creates there.
func (o *onboarding) runSpace(ctx context.Context, b *browser, root string) error {
	const step = "run space create"
	a, err := b.call(step, func() (*http.Response, error) {
		return b.api.SpaceCreate(ctx, &api.SpaceCreateParams{}, api.SpaceInput{
			Name: o.owner, ParentSpace: root, InheritEntities: false,
			Description: "Everything the lab run " + o.owner + " creates.",
		})
	}, http.StatusOK, http.StatusCreated)
	if err != nil {
		return err
	}
	var space api.Space
	if err := a.decode(step, &space); err != nil || space.Id == "" {
		return refused(step)
	}
	o.record.RunSpaceID = space.Id
	return o.save()
}

// mint creates the key name names in account, bound to role on space
// unless role is empty, journals its ID and writes it to its key file.
func (o *onboarding) mint(ctx context.Context, b *browser, account *Account, name, role, space string) error {
	step := name + " key"
	input := api.ApiKeyInput{Name: "lab " + name, Teams: []string{}}
	if role != "" {
		input.RoleBindings = &[]api.RoleBindingInput{{RoleID: role, SpaceID: space}}
	}
	a, err := b.call(step, func() (*http.Response, error) {
		return b.api.ApiKeyCreate(ctx, &api.ApiKeyCreateParams{}, input)
	}, http.StatusOK, http.StatusCreated)
	if err != nil {
		return err
	}
	var key api.ApiKey
	if err := a.decode(step, &key); err != nil || key.Id == "" || key.Secret == nil || *key.Secret == "" {
		return refused(step)
	}
	if account.Keys == nil {
		account.Keys = map[string]string{}
	}
	account.Keys[name] = key.Id
	if err := o.save(); err != nil {
		return err
	}
	return writeKey(KeyFile(o.directory, name), key.Id, *key.Secret)
}

// ErrKeyFile is a key file that could not be created new and private.
var ErrKeyFile = errors.New("key file")

func writeKey(path, id, secret string) error {
	raw, err := json.Marshal(map[string]string{"id": id, "secret": secret})
	if err != nil {
		return fmt.Errorf("%w: encode", ErrKeyFile)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // onboarding writes the run's own directory
	if err != nil {
		return fmt.Errorf("%w %s: %w", ErrKeyFile, filepath.Base(path), err)
	}
	_, err = f.Write(raw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w %s: %w", ErrKeyFile, filepath.Base(path), err)
	}
	return nil
}

// PlatformSection is the deployment manifest's platform section for a
// platform record onboarded, with the key files onboarding wrote to
// directory: businessAdmin's only when the record minted it.
func (r Record) PlatformSection(provider, publicURL, directory string) deployment.Platform {
	e := r.Evidence()
	files := KeyFiles(directory)
	if !r.minted(BusinessAdmin) {
		delete(files, BusinessAdmin)
	}
	return deployment.Platform{
		Provider: provider, PublicURL: publicURL, Organization: e.Organization, Account: e.Account,
		KeyFiles: files, RunSpace: r.RunSpaceID,
	}
}

// minted reports whether an account of r holds the key name.
func (r Record) minted(name string) bool {
	for _, o := range r.Organizations {
		for _, a := range o.Accounts {
			if _, ok := a.Keys[name]; ok {
				return true
			}
		}
	}
	return false
}
