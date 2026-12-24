package gcpfake

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// Fault is how the fake answers a request it fails.
type Fault int

const (
	// FaultNone answers the request.
	FaultNone Fault = iota
	// FaultServerError answers 500 INTERNAL.
	FaultServerError
	// FaultThrottle answers 429 RESOURCE_EXHAUSTED, Google's quota
	// refusal.
	FaultThrottle
	// FaultMalformed answers 200 with a body that is not JSON.
	FaultMalformed
	// FaultTimeout answers nothing until the request's context ends.
	FaultTimeout
	// FaultDenied answers 403 PERMISSION_DENIED, as IAM answers a caller
	// whose roles lack the permission.
	FaultDenied
	// FaultNotFound answers 404 NOT_FOUND, as IAM answers for an account
	// it has not yet replicated.
	FaultNotFound
)

// The token exchange's grant and token types, as RFC 8693 names them;
// they name kinds of token, and hold none.
//
//nolint:gosec // type names, not credentials
const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeJWT       = "urn:ietf:params:oauth:token-type:jwt"
	tokenTypeIDToken   = "urn:ietf:params:oauth:token-type:id_token"
	tokenTypeAccess    = "urn:ietf:params:oauth:token-type:access_token"
)

// maxSubject is the most bytes Google Cloud lets a mapped google.subject hold.
const maxSubject = 127

// impersonator is the role that lets a federated principal impersonate a
// service account.
const impersonator = "roles/iam.workloadIdentityUser"

// iamPrefix starts a member's principal identifier and the audience of a
// workload identity provider.
const iamPrefix = "//iam.googleapis.com/"

// ErrProvider is a workload identity provider the fake cannot hold: a name
// that is not a provider's resource name, or a mapping or condition that
// is not CEL over the assertion.
var ErrProvider = errors.New("invalid workload identity provider")

// OIDC is a provider's OpenID Connect issuer and the audiences its tokens
// may carry.
type OIDC struct {
	IssuerURI        string   `json:"issuerUri"`
	AllowedAudiences []string `json:"allowedAudiences"`
}

// Provider is a workload identity pool provider as Google's REST resource
// holds it: Name is
// projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<id>,
// AttributeMapping maps google.subject and attribute.<name> to CEL over
// assertion, the token's claims, and AttributeCondition is CEL over
// assertion, `google` and attribute that must hold, none when empty.
type Provider struct {
	Name               string            `json:"name"`
	DisplayName        string            `json:"displayName,omitempty"`
	Description        string            `json:"description,omitempty"`
	AttributeMapping   map[string]string `json:"attributeMapping"`
	AttributeCondition string            `json:"attributeCondition,omitempty"`
	OIDC               OIDC              `json:"oidc"`
}

// Binding grants Role to Members.
type Binding struct {
	Role    string   `json:"role"`
	Members []string `json:"members"`
}

// Policy is a service account's IAM policy: its bindings of
// roles/iam.workloadIdentityUser let principal://…/subject/<subject>,
// principalSet://…/attribute.<name>/<value> and principalSet://…/* members
// of a pool impersonate it.
type Policy struct {
	Bindings []Binding `json:"bindings"`
}

// Call is a request as the fake answered it. Action is "token" for an STS
// token exchange, "generateAccessToken" for an impersonation, and
// "create", "get", "list" and "delete" for IAM's service account operations;
// Provider is the provider the exchange's audience names, or the one that
// issued the impersonating token; ServiceAccount is the account
// impersonated, or the one an IAM operation names, and Project the
// project of the IAM operation's path. Scopes and Lifetime are what an
// impersonation asked for, and Token the access token an exchange or an
// impersonation issued, empty unless it answered 200.
// Claims are the subject token's: verified against the issuer's discovery
// document and JWKS when Verified, and otherwise as the token holds them.
// Subject and Attributes are what the provider mapped. Status is the
// answer's HTTP status, zero for a FaultTimeout request, and Error the
// refusal's description, empty on success.
type Call struct {
	Action         string
	Provider       string
	ServiceAccount string
	Claims         federationtest.Claims
	Verified       bool
	Subject        string
	Attributes     map[string]string
	Project        string
	Scopes         []string
	Lifetime       string
	Token          string
	Status         int
	Error          string
}

// provider is a Provider with its CEL compiled.
type provider struct {
	Provider
	mapping   map[string]cel.Program
	condition cel.Program
}

// principal is a federated access token's holder.
type principal struct {
	provider   string
	subject    string
	attributes map[string]string
	claims     federationtest.Claims
}

// Options name the installation whose service accounts the fake's IAM
// creates: Project, the project it creates them in, with those AddProject
// adds; Account, the
// installation's own service account, whose access tokens, issued by
// impersonation, act as the installation; and Token, a fixed access token
// that acts as the installation too, as a Google Cloud host's metadata
// server issues one to its default service account.
type Options struct {
	Project string
	Account string
	Token   string
}

// Fake is Google's Security Token Service token exchange, IAM Credentials'
// generateAccessToken and IAM's service account create, get and delete.
type Fake struct {
	router   chi.Router
	verifier *federationtest.Verifier
	opts     Options

	mu         sync.Mutex
	providers  map[string]*provider
	accounts   map[string]Policy
	principals map[string]principal
	// created are the accounts IAM created, by email, and issued the
	// access tokens impersonation issued, with the email each acts as.
	created map[string]ServiceAccount
	// projects are the further projects AddProject added.
	projects []string
	issued   map[string]string
	// named are the issued access tokens that carry EmailScope.
	named map[string]bool
	// objects are the Cloud Storage objects by bucket/name.
	objects map[string]object
	calls   []Call
	next    Fault
	nextN   int
	// delay is how many reads of each account created from now on answer
	// 404, and unread how many remain by email.
	delay  int
	unread map[string]int
	// inflight counts the requests still being answered, whose calls are
	// recorded after their answers are written; idle is signalled when it
	// reaches zero, so Calls and Reset never see a call land after them.
	inflight int
	idle     *sync.Cond
}

// New returns a fake with no provider and no service account for the
// installation o names, which reaches issuers through http.DefaultClient.
func New(o Options) *Fake {
	f := &Fake{
		verifier: federationtest.NewVerifier(), opts: o, providers: map[string]*provider{},
		accounts: map[string]Policy{}, principals: map[string]principal{},
		created: map[string]ServiceAccount{}, issued: map[string]string{}, named: map[string]bool{}, objects: map[string]object{}, unread: map[string]int{},
	}
	f.idle = sync.NewCond(&f.mu)
	r := chi.NewRouter()
	r.Use(f.track)
	r.Post("/v1/token", f.token)
	r.Post("/v1/projects/{project}/serviceAccounts", f.create)
	r.Get("/v1/projects/{project}/serviceAccounts", f.list)
	r.Post("/v1/projects/{project}/serviceAccounts/{account}", f.impersonate)
	r.Get("/v1/projects/{project}/serviceAccounts/{account}", f.get)
	r.Delete("/v1/projects/{project}/serviceAccounts/{account}", f.remove)
	f.storageRoutes(r)
	f.router = r
	return f
}

// impersonate answers POST on an account's path, whose only method the
// fake serves is generateAccessToken; Google Cloud names it after a colon.
func (f *Fake) impersonate(w http.ResponseWriter, r *http.Request) {
	account, ok := strings.CutSuffix(chi.URLParam(r, "account"), ":generateAccessToken")
	if !ok {
		gcpError(w, http.StatusNotFound, "NOT_FOUND", "The method is not found.")
		return
	}
	f.generateAccessToken(w, r, account)
}

// track counts a request in flight until its handler, which records its
// call last, returns.
func (f *Fake) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.inflight++
		f.mu.Unlock()
		defer func() {
			f.mu.Lock()
			f.inflight--
			if f.inflight == 0 {
				f.idle.Broadcast()
			}
			f.mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

// settle waits, holding f.mu, until no request is in flight. A client
// can read an answer, or give up on a timed-out one, before its handler
// records the call.
func (f *Fake) settle() {
	for f.inflight > 0 {
		f.idle.Wait()
	}
}

// ServeHTTP answers a request to STS or IAM Credentials.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.router.ServeHTTP(w, r) }

// SetIssuerClient makes the fake discover a provider's issuer, and read
// its keys, through c.
func (f *Fake) SetIssuerClient(c *http.Client) { f.verifier.SetClient(c) }

// SetClock makes the fake read the time a token's exp and nbf are checked
// at from now.
func (f *Fake) SetClock(now func() time.Time) { f.verifier.SetClock(now) }

// celEnv declares what a provider's CEL reads: assertion, the token's
// claims, and for a condition, `google` and attribute, what it mapped.
func celEnv() (*cel.Env, error) {
	env, err := cel.NewEnv(
		cel.Variable("assertion", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("google", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("attribute", cel.MapType(cel.StringType, cel.DynType)),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProvider, err)
	}
	return env, nil
}

func compile(env *cel.Env, expr string) (cel.Program, error) {
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrProvider, expr, iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrProvider, expr, err)
	}
	return prg, nil
}

// AddProvider registers p, replacing a provider of its name. Its mapping
// must map google.subject, and only google.subject, google.groups and
// attribute.<name>.
func (f *Fake) AddProvider(p Provider) error {
	parts := strings.Split(p.Name, "/")
	if len(parts) != 8 || parts[0] != "projects" || parts[2] != "locations" ||
		parts[4] != "workloadIdentityPools" || parts[6] != "providers" {
		return fmt.Errorf("%w: the name %q", ErrProvider, p.Name)
	}
	if _, ok := p.AttributeMapping["google.subject"]; !ok {
		return fmt.Errorf("%w: the mapping maps no google.subject", ErrProvider)
	}
	env, err := celEnv()
	if err != nil {
		return err
	}
	held := &provider{Provider: p, mapping: map[string]cel.Program{}}
	held.AttributeMapping = maps.Clone(p.AttributeMapping)
	held.OIDC.AllowedAudiences = slices.Clone(p.OIDC.AllowedAudiences)
	for key, expr := range p.AttributeMapping {
		if key != "google.subject" && key != "google.groups" && !strings.HasPrefix(key, "attribute.") {
			return fmt.Errorf("%w: the mapped attribute %q", ErrProvider, key)
		}
		if held.mapping[key], err = compile(env, expr); err != nil {
			return err
		}
	}
	if p.AttributeCondition != "" {
		if held.condition, err = compile(env, p.AttributeCondition); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers[p.Name] = held
	return nil
}

// AddServiceAccount registers the service account email with policy,
// replacing its policy when it exists.
func (f *Fake) AddServiceAccount(email string, policy Policy) {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := Policy{}
	for _, b := range policy.Bindings {
		held.Bindings = append(held.Bindings, Binding{Role: b.Role, Members: slices.Clone(b.Members)})
	}
	f.accounts[email] = held
}

// FailNext answers the next n requests, of either service, with fault.
func (f *Fake) FailNext(fault Fault, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next, f.nextN = fault, n
}

// DelayReads makes IAM answer 404 to the first n reads of each account it
// creates from now on, as it does until it has replicated one.
func (f *Fake) DelayReads(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = n
}

// Calls returns a copy of every request answered since New or Reset,
// faulted ones among them, in arrival order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settle()
	out := slices.Clone(f.calls)
	for i := range out {
		out[i].Claims = maps.Clone(out[i].Claims)
		out[i].Attributes = maps.Clone(out[i].Attributes)
	}
	return out
}

// Reset forgets the recorded calls and pending faults, keeping providers,
// service accounts, the accounts IAM created and the tokens issued.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settle()
	f.calls = nil
	f.next, f.nextN = FaultNone, 0
}

func (f *Fake) record(c Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

// faulted takes the fault the request meets and answers it, reporting
// whether it did.
func (f *Fake) faulted(w http.ResponseWriter, r *http.Request, c *Call) bool {
	f.mu.Lock()
	fault := FaultNone
	if f.nextN > 0 {
		f.nextN--
		fault = f.next
	}
	f.mu.Unlock()
	switch fault {
	case FaultNone:
		return false
	case FaultServerError:
		c.Status, c.Error = gcpError(w, http.StatusInternalServerError, "INTERNAL", "Internal error encountered.")
	case FaultThrottle:
		c.Status, c.Error = gcpError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "Quota exceeded.")
	case FaultDenied:
		c.Status, c.Error = gcpError(w, http.StatusForbidden, "PERMISSION_DENIED", "Permission denied on resource (or it may not exist).")
	case FaultNotFound:
		c.Status, c.Error = gcpError(w, http.StatusNotFound, "NOT_FOUND", "Not found.")
	case FaultMalformed:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token": `))
		c.Status = http.StatusOK
	case FaultTimeout:
		// The server notices the client has gone only once the body is
		// read.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	return true
}

// form reads the request's parameters from a form or a JSON object, as
// STS takes either.
func form(r *http.Request) (url.Values, error) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "application/json" {
		if err := r.ParseForm(); err != nil {
			return nil, fmt.Errorf("the body: %w", err)
		}
		return r.PostForm, nil
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("the body: %w", err)
	}
	out := url.Values{}
	for k, v := range body {
		if s, ok := v.(string); ok {
			out.Set(k, s)
		}
	}
	return out, nil
}

// errExchange is STS's refusal of an exchange: its OAuth error and its
// description, which never holds the token.
type errExchange struct {
	status     int
	code, desc string
}

func (e *errExchange) Error() string { return e.code + ": " + e.desc }

func invalidGrant(desc string) *errExchange {
	return &errExchange{http.StatusBadRequest, "invalid_grant", desc}
}

// token answers an RFC 8693 token exchange of a run's OIDC token for a
// federated access token, as STS does for a workload identity provider.
func (f *Fake) token(w http.ResponseWriter, r *http.Request) {
	c := Call{Action: "token"}
	defer func() { f.record(c) }()
	if f.faulted(w, r, &c) {
		return
	}
	in, err := form(r)
	if err != nil {
		c.Status, c.Error = oauthError(w, &errExchange{http.StatusBadRequest, "invalid_request", "Invalid request body."})
		return
	}
	p, err := f.exchange(r, in, &c)
	if err != nil {
		var refused *errExchange
		errors.As(err, &refused)
		c.Status, c.Error = oauthError(w, refused)
		return
	}
	tok := "ya29.sts-" + random()
	f.mu.Lock()
	f.principals[tok] = principal{provider: p.Name, subject: c.Subject, attributes: maps.Clone(c.Attributes), claims: c.Claims}
	f.mu.Unlock()
	c.Token, c.Status = tok, http.StatusOK
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": tok, "issued_token_type": tokenTypeAccess, "token_type": "Bearer", "expires_in": 3600,
	})
}

// exchange checks the request and its subject token as STS does: the
// grant and token types, a provider the audience names, a token whose
// iss is the provider's issuer and that verifies against its discovery
// document and JWKS, an aud among the allowed audiences, a mapping whose
// google.subject is at most 127 bytes, and a condition that holds. It
// records the claims, the mapped subject and attributes on c.
func (f *Fake) exchange(r *http.Request, in url.Values, c *Call) (*provider, error) {
	if in.Get("grant_type") != grantTokenExchange {
		return nil, &errExchange{http.StatusBadRequest, "unsupported_grant_type", "Invalid value for \"grant_type\"."}
	}
	if tt := in.Get("subject_token_type"); tt != tokenTypeJWT && tt != tokenTypeIDToken {
		return nil, &errExchange{http.StatusBadRequest, "invalid_request", "Invalid value for \"subject_token_type\"."}
	}
	raw := in.Get("subject_token")
	claims, err := federationtest.Unverified(raw)
	if err != nil {
		return nil, invalidGrant("The ID Token is not a valid JWT.")
	}
	c.Claims = claims
	name, _ := strings.CutPrefix(in.Get("audience"), iamPrefix)
	f.mu.Lock()
	p, ok := f.providers[name]
	f.mu.Unlock()
	if !ok {
		return nil, &errExchange{http.StatusBadRequest, "invalid_target", "The target service indicated by the \"audience\" " +
			"parameters is invalid. This might either be because the pool or provider is disabled or deleted or because it doesn't exist."}
	}
	c.Provider = p.Name
	if claims.String("iss") != p.OIDC.IssuerURI {
		return nil, invalidGrant(fmt.Sprintf("The issuer in ID Token %s does not match the expected ones: %s.",
			claims.String("iss"), p.OIDC.IssuerURI))
	}
	verified, err := f.verifier.Verify(r.Context(), p.OIDC.IssuerURI, raw)
	switch {
	case errors.Is(err, federationtest.ErrExpired):
		return nil, invalidGrant("The ID Token has expired.")
	case errors.Is(err, federationtest.ErrUnknown):
		return nil, invalidGrant("The OIDC discovery document or the JWKS of the issuer could not be retrieved.")
	case err != nil:
		return nil, invalidGrant("Invalid JWT signature.")
	}
	c.Claims, c.Verified = verified, true
	if !verified.Contains(p.OIDC.AllowedAudiences) {
		return nil, invalidGrant(fmt.Sprintf("The audience in ID Token %v does not match the expected audience.", verified.Audiences()))
	}
	builtin, attributes, err := p.mapClaims(verified)
	if err != nil {
		return nil, err
	}
	c.Subject, c.Attributes = builtin["subject"], attributes
	if len(c.Subject) > maxSubject {
		return nil, invalidGrant(fmt.Sprintf("The size of mapped attribute google.subject exceeds the %d bytes limit. "+
			"Either modify your attribute mapping or the incoming assertion to produce a mapped attribute that is less than %d bytes.",
			maxSubject, maxSubject))
	}
	if p.condition == nil {
		return p, nil
	}
	out, _, err := p.condition.Eval(map[string]any{"assertion": map[string]any(verified), "google": builtin, "attribute": attributes})
	if err != nil || out.Value() != true {
		return nil, invalidGrant("The given credential is rejected by the attribute condition.")
	}
	return p, nil
}

// mapClaims evaluates the provider's mapping over claims: the built-in
// attributes by their name after `google.`, and the custom ones by theirs
// after attribute.. Each must evaluate to a string.
func (p *provider) mapClaims(claims federationtest.Claims) (builtin, attributes map[string]string, err error) {
	builtin, attributes = map[string]string{}, map[string]string{}
	for key, prg := range p.mapping {
		out, _, err := prg.Eval(map[string]any{"assertion": map[string]any(claims)})
		var s string
		if err == nil {
			s, _ = out.Value().(string)
		}
		if s == "" {
			return nil, nil, invalidGrant(fmt.Sprintf("The mapped attribute %s is not a non-empty string.", key))
		}
		if name, ok := strings.CutPrefix(key, "google."); ok {
			builtin[name] = s
		} else {
			attributes[strings.TrimPrefix(key, "attribute.")] = s
		}
	}
	return builtin, attributes, nil
}

// EmailScope is the OAuth scope an access token must carry for tokeninfo
// to name the service account it acts as.
const EmailScope = "https://www.googleapis.com/auth/userinfo.email"

// generateAccessToken answers IAM Credentials' generateAccessToken of
// account: for a federated access token whose principal the account's
// policy lets impersonate it, and for the installation's own token on an
// account the fake's IAM created.
func (f *Fake) generateAccessToken(w http.ResponseWriter, r *http.Request, account string) {
	c := Call{Action: "generateAccessToken", ServiceAccount: account}
	defer func() { f.record(c) }()
	if f.faulted(w, r, &c) {
		return
	}
	var body struct {
		Scope    []string `json:"scope"`
		Lifetime string   `json:"lifetime"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body) // an empty body asks for no scope
	c.Scopes, c.Lifetime = body.Scope, body.Lifetime
	tok := bearer(r)
	f.mu.Lock()
	who, known := f.principals[tok]
	policy, exists := f.accounts[c.ServiceAccount]
	_, created := f.created[c.ServiceAccount]
	installation := f.installation(tok)
	f.mu.Unlock()
	switch {
	case installation && created:
	case !known:
		c.Status, c.Error = gcpError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Request had invalid authentication credentials.")
		return
	case !exists:
		c.Provider, c.Claims, c.Verified, c.Subject, c.Attributes = who.provider, who.claims, true, who.subject, who.attributes
		c.Status, c.Error = gcpError(w, http.StatusNotFound, "NOT_FOUND", "Not found; Gaia id not found for email "+c.ServiceAccount)
		return
	case !policy.admits(who):
		c.Provider, c.Claims, c.Verified, c.Subject, c.Attributes = who.provider, who.claims, true, who.subject, who.attributes
		c.Status, c.Error = gcpError(w, http.StatusForbidden, "PERMISSION_DENIED",
			"Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist).")
		return
	default:
		c.Provider, c.Claims, c.Verified, c.Subject, c.Attributes = who.provider, who.claims, true, who.subject, who.attributes
	}
	c.Token, c.Status = "ya29.sa-"+random(), http.StatusOK
	f.mu.Lock()
	f.issued[c.Token] = c.ServiceAccount
	f.named[c.Token] = slices.Contains(body.Scope, EmailScope)
	f.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": c.Token, "expireTime": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	})
}

// bearer is the request's bearer token, empty without one.
func bearer(r *http.Request) string {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return tok
}

// installation reports, holding f.mu, whether tok acts as the
// installation: Options.Token, or a token issued for Options.Account.
func (f *Fake) installation(tok string) bool {
	switch {
	case tok == "":
		return false
	case f.opts.Token != "" && tok == f.opts.Token:
		return true
	}
	email, ok := f.issued[tok]
	return ok && f.opts.Account != "" && email == f.opts.Account
}

// admits reports whether a workloadIdentityUser binding names the
// principal: its subject, an attribute it was mapped with, or its whole
// pool.
func (p Policy) admits(who principal) bool {
	for _, b := range p.Bindings {
		if b.Role == impersonator && slices.ContainsFunc(b.Members, who.is) {
			return true
		}
	}
	return false
}

// is reports whether the IAM member m names the federated principal: its
// subject, an attribute it was mapped with, or its whole pool.
func (who principal) is(m string) bool {
	name, _, _ := strings.Cut(who.provider, "/providers/")
	pool := iamPrefix + name
	if m == "principal:"+pool+"/subject/"+who.subject || m == "principalSet:"+pool+"/*" {
		return true
	}
	rest, ok := strings.CutPrefix(m, "principalSet:"+pool+"/attribute.")
	if !ok {
		return false
	}
	attribute, value, _ := strings.Cut(rest, "/")
	v, mapped := who.attributes[attribute]
	return mapped && v == value
}

// oauthError answers STS's error shape.
func oauthError(w http.ResponseWriter, e *errExchange) (int, string) {
	writeJSON(w, e.status, map[string]any{"error": e.code, "error_description": e.desc})
	return e.status, e.desc
}

// gcpError answers the error shape of Google's JSON APIs.
func gcpError(w http.ResponseWriter, status int, code, msg string) (int, string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": status, "message": msg, "status": code}})
	return status, msg
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client gone mid-answer is its own failure
}

func random() string { return strings.ToLower(rand.Text() + rand.Text()) }
