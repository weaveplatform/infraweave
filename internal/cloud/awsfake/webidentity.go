package awsfake

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// OIDCProvider is an IAM OpenID Connect identity provider: the issuer URL
// a token's iss must name and the client IDs its aud must hold one of, as
// CreateOpenIDConnectProvider takes them.
type OIDCProvider struct {
	URL       string   `json:"Url"`          //nolint:tagliatelle // the name IAM sets
	ClientIDs []string `json:"ClientIDList"` //nolint:tagliatelle // the name IAM sets
}

// ErrTrustPolicy is a trust policy the fake cannot evaluate as IAM would.
var ErrTrustPolicy = errors.New("unsupported trust policy")

// stringList is a policy value IAM accepts as a string or a list of them.
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*s = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("%w: %s is neither a string nor a list of strings", ErrTrustPolicy, b)
	}
	*s = many
	return nil
}

// condition is one key's test: StringEquals or StringLike against any of
// values.
type condition struct {
	like   bool
	key    string
	values []string
}

// statement is a trust policy's Allow of sts:AssumeRoleWithWebIdentity to
// the federated principals it names, under every condition it holds, and
// whether it allows sts:TagSession too, which a token with session tags
// needs.
type statement struct {
	federated  []string
	conditions []condition
	tagSession bool
}

// webAction is the action a statement must allow for a web identity, and
// tagAction the one it must allow too for a token that carries session
// tags.
const (
	webAction = "sts:AssumeRoleWithWebIdentity"
	tagAction = "sts:TagSession"
)

// requestTag prefixes the condition key of a session tag the request
// sets, aws:RequestTag/<key>.
const requestTag = "aws:RequestTag/"

// parseTrust reads the statements of policy that allow a web identity to
// assume the role: Allow statements naming sts:AssumeRoleWithWebIdentity,
// a Principal of Federated providers and conditions of StringEquals and
// StringLike on a provider's sub and aud keys, <host>:sub and <host>:aud,
// and on the session tags the token sets, aws:RequestTag/<key>. Another
// operator or key is refused, since the fake could not decide it as IAM
// does.
func parseTrust(policy []byte) ([]statement, error) {
	var doc struct {
		Statement []struct {
			Effect    string `json:"Effect"` //nolint:tagliatelle // the name IAM sets
			Principal struct {
				Federated stringList `json:"Federated"` //nolint:tagliatelle // the name IAM sets
			} `json:"Principal"` //nolint:tagliatelle // the name IAM sets
			Action    stringList                       `json:"Action"`    //nolint:tagliatelle // the name IAM sets
			Condition map[string]map[string]stringList `json:"Condition"` //nolint:tagliatelle // the name IAM sets
		} `json:"Statement"` //nolint:tagliatelle // the name IAM sets
	}
	if err := json.Unmarshal(policy, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTrustPolicy, err)
	}
	var out []statement
	for _, s := range doc.Statement {
		if s.Effect != "Allow" || !slices.Contains(s.Action, webAction) {
			continue
		}
		st := statement{federated: s.Principal.Federated, tagSession: slices.Contains(s.Action, tagAction)}
		for op, keys := range s.Condition {
			if op != "StringEquals" && op != "StringLike" {
				return nil, fmt.Errorf("%w: the operator %s", ErrTrustPolicy, op)
			}
			for key, values := range keys {
				if !strings.HasSuffix(key, ":sub") && !strings.HasSuffix(key, ":aud") &&
					!strings.HasSuffix(key, ":oaud") && !strings.HasPrefix(key, requestTag) {
					return nil, fmt.Errorf("%w: the condition key %s", ErrTrustPolicy, key)
				}
				st.conditions = append(st.conditions, condition{like: op == "StringLike", key: key, values: values})
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// admits reports whether s lets the token of the provider arn, at host,
// with the session tags tags, assume the role: s names the provider,
// allows sts:TagSession when tags is not nil, and each condition holds
// for one of its values, a condition on another provider's key or on a
// tag the token does not set failing.
func (s statement) admits(arn, host string, claims federationtest.Claims, tags map[string]string) bool {
	if !slices.Contains(s.federated, arn) || tags != nil && !s.tagSession {
		return false
	}
	for _, c := range s.conditions {
		var got []string
		switch c.key {
		case host + ":sub":
			got = []string{claims.String("sub")}
		case host + ":aud":
			got = clients(claims)
		case host + ":oaud":
			got = claims.Audiences()
		default:
			if v, ok := tags[strings.TrimPrefix(c.key, requestTag)]; ok && strings.HasPrefix(c.key, requestTag) {
				got = []string{v}
			}
		}
		if !slices.ContainsFunc(got, func(g string) bool {
			return slices.ContainsFunc(c.values, func(v string) bool {
				if c.like {
					return like(v, g)
				}
				return v == g
			})
		}) {
			return false
		}
	}
	return true
}

// clients are what STS matches against a provider's client IDs and a
// trust policy's aud key: the token's azp when it has one, and its aud
// otherwise. The oaud key always holds its aud.
// ref: https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_iam-condition-keys.html § "Available keys for AWS OIDC federation"
func clients(claims federationtest.Claims) []string {
	if azp := claims.String("azp"); azp != "" {
		return []string{azp}
	}
	return claims.Audiences()
}

// providerHost is a provider URL without its scheme, which names the
// provider in its ARN and its condition keys.
func providerHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.TrimSuffix(raw, "/")
	}
	return strings.TrimSuffix(u.Host+u.Path, "/")
}

// AddOIDCProvider registers p in account and answers its ARN,
// arn:aws:iam::<account>:oidc-provider/<host and path>, which a trust
// policy's Federated principal names.
func (f *Fake) AddOIDCProvider(account string, p OIDCProvider) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	p.ClientIDs = slices.Clone(p.ClientIDs)
	arn := "arn:aws:iam::" + account + ":oidc-provider/" + providerHost(p.URL)
	f.providers[arn] = p
	return arn
}

// TrustWebIdentity sets the trust policy of the role roleARN, registering
// the role when it does not exist, to policy, an IAM policy document;
// web identities assume it through the statements that allow
// sts:AssumeRoleWithWebIdentity. A policy the fake cannot evaluate is
// ErrTrustPolicy.
func (f *Fake) TrustWebIdentity(roleARN string, policy []byte) error {
	st, err := parseTrust(policy)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.roles[roleARN]; !ok {
		f.roles[roleARN] = Role{ARN: roleARN}
	}
	f.web[roleARN] = st
	return nil
}

// GCPProvider is the Federated principal of Google's identity
// provider, which IAM trusts without an OIDC provider in the account,
// and the prefix of its condition keys: accounts.google.com:sub, :aud,
// matched against the token's azp when it has one and its aud otherwise,
// and :oaud, against its aud.
const GCPProvider = "accounts.google.com"

// SetGCPIssuer makes the fake take tokens whose iss is issuer as
// Google's, as STS takes https://accounts.google.com's: a statement
// names GCPProvider for them, no OIDC provider or client ID is
// needed, and only the trust policy's conditions decide their audience.
func (f *Fake) SetGCPIssuer(issuer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gcp = issuer
}

// SetIssuerClient makes the fake discover a provider's issuer, and read
// its keys, through c.
func (f *Fake) SetIssuerClient(c *http.Client) { f.verifier.SetClient(c) }

// SetClock makes the fake read the time a token's exp and nbf are checked
// at from now.
func (f *Fake) SetClock(now func() time.Time) { f.verifier.SetClock(now) }

// refusal is an answer of STS's to a web identity it does not exchange.
type refusal struct {
	status        int
	code, message string
}

func (r *refusal) Error() string { return r.code + ": " + r.message }

func invalidIdentity(msg string) *refusal {
	return &refusal{http.StatusBadRequest, "InvalidIdentityToken", msg}
}

// webIdentity verifies the call's token as STS does: an OIDC provider of
// the role's account for its iss, a signature, alg, exp and nbf that
// verify against the provider's discovery document and JWKS, an azp, or
// without one an aud, among the provider's client IDs, and a trust policy statement that admits the
// provider and the token's claims. It records the claims on c, verified
// or, for a token it refused before verifying it, as the token holds them.
func (f *Fake) webIdentity(r *http.Request, c *Call) (provider OIDCProvider, err error) {
	raw := r.Form.Get("WebIdentityToken")
	claims, err := federationtest.Unverified(raw)
	if err != nil {
		return OIDCProvider{}, invalidIdentity("The ID Token provided is not a valid JWT. (You may see this error if you sent an Access Token)")
	}
	c.Claims = claims
	account, _ := roleParts(c.RoleARN)
	host := providerHost(claims.String("iss"))
	arn := "arn:aws:iam::" + account + ":oidc-provider/" + host
	f.mu.Lock()
	provider, known := f.providers[arn]
	statements := f.web[c.RoleARN]
	gcp := f.gcp != "" && claims.String("iss") == f.gcp
	f.mu.Unlock()
	if gcp {
		host, arn, known = GCPProvider, GCPProvider, true
		provider = OIDCProvider{URL: claims.String("iss")}
	}
	if !known {
		return OIDCProvider{}, invalidIdentity("No OpenIDConnect provider found in your account for " + claims.String("iss"))
	}
	verified, err := f.verifier.Verify(r.Context(), provider.URL, raw)
	switch {
	case errors.Is(err, federationtest.ErrExpired):
		now := f.verifier.Now().UTC()
		return provider, &refusal{http.StatusBadRequest, "ExpiredTokenException", fmt.Sprintf(
			"Token expired: current date/time %s must be before the expiration date/time %s",
			now.Format(time.RFC3339), claims.Expiry().Format(time.RFC3339))}
	case errors.Is(err, federationtest.ErrUnknown):
		return provider, &refusal{
			http.StatusBadRequest, "IDPCommunicationError",
			"Couldn't retrieve verification key from your identity provider, please reference AssumeRoleWithWebIdentity documentation for requirements",
		}
	case err != nil:
		return provider, invalidIdentity("The ID Token provided could not be verified against the provider's keys.")
	}
	c.Claims, c.Verified = verified, true
	if !gcp && !slices.ContainsFunc(clients(verified), func(c string) bool { return slices.Contains(provider.ClientIDs, c) }) {
		return provider, invalidIdentity("Incorrect token audience")
	}
	tags, transitive, err := sessionTags(verified)
	if err != nil {
		return provider, invalidIdentity(err.Error())
	}
	c.Tags, c.TransitiveTagKeys = tags, transitive
	if !slices.ContainsFunc(statements, func(s statement) bool { return s.admits(arn, host, verified, tags) }) {
		return provider, &refusal{http.StatusForbidden, "AccessDenied", "Not authorized to perform sts:AssumeRoleWithWebIdentity"}
	}
	return provider, nil
}

// tagsClaim is the claim STS reads a web identity's session tags from.
const tagsClaim = "https://aws.amazon.com/tags"

// STS's bounds on session tags: how many a session has, and the length
// in characters of a key and of a value.
const (
	maxTags     = 50
	maxTagKey   = 128
	maxTagValue = 256
)

// errInvalidTags is a token whose session tags break STS's rules.
var errInvalidTags = errors.New("the session tags in the web identity token are invalid")

// sessionTags are the session tags of claims' tagsClaim, as STS maps
// them: each principal_tags key to its one value, and the
// transitive_tag_keys, each of which must be a principal tag. A token
// without the claim has none, nil. A claim of another shape, a tag of
// more or fewer than one value, a key or value over STS's bounds, more
// than maxTags tags or a transitive key no tag has is an error, which
// STS answers as InvalidIdentityToken.
func sessionTags(claims federationtest.Claims) (map[string]string, []string, error) {
	raw, ok := claims[tagsClaim]
	if !ok {
		return nil, nil, nil
	}
	b, _ := json.Marshal(raw) // a value decoded from JSON encodes again
	var claim struct {
		Principal  map[string][]string `json:"principal_tags"`      //nolint:tagliatelle // the name STS reads
		Transitive []string            `json:"transitive_tag_keys"` //nolint:tagliatelle // as above
	}
	if err := json.Unmarshal(b, &claim); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errInvalidTags, err)
	}
	if len(claim.Principal) > maxTags {
		return nil, nil, fmt.Errorf("%w: more than %d tags", errInvalidTags, maxTags)
	}
	tags := make(map[string]string, len(claim.Principal))
	for k, values := range claim.Principal {
		switch {
		case len(values) != 1:
			return nil, nil, fmt.Errorf("%w: the tag %s has %d values, not one", errInvalidTags, k, len(values))
		case k == "" || utf8.RuneCountInString(k) > maxTagKey:
			return nil, nil, fmt.Errorf("%w: a key of %d characters", errInvalidTags, utf8.RuneCountInString(k))
		case utf8.RuneCountInString(values[0]) > maxTagValue:
			return nil, nil, fmt.Errorf("%w: the tag %s's value is over %d characters", errInvalidTags, k, maxTagValue)
		}
		tags[k] = values[0]
	}
	for _, k := range claim.Transitive {
		if _, ok := tags[k]; !ok {
			return nil, nil, fmt.Errorf("%w: the transitive key %s is no tag", errInvalidTags, k)
		}
	}
	return tags, claim.Transitive, nil
}

// assumeRoleWithWebIdentity answers AssumeRoleWithWebIdentity, an unsigned
// request whose web identity token is the credential.
func (f *Fake) assumeRoleWithWebIdentity(w http.ResponseWriter, r *http.Request, c *Call) (int, string) {
	duration := c.Duration
	if !r.Form.Has("DurationSeconds") {
		duration = defaultDuration
	}
	if msg := validate(*c, duration); msg != "" {
		writeError(w, http.StatusBadRequest, "ValidationError", msg)
		return http.StatusBadRequest, "ValidationError"
	}
	// A role that does not exist trusts no statement, so it is refused
	// as AccessDenied once the token verifies, as STS refuses it.
	provider, err := f.webIdentity(r, c)
	var refused *refusal
	if errors.As(err, &refused) {
		writeError(w, refused.status, refused.code, refused.message)
		c.Message = refused.message
		return refused.status, refused.code
	}
	f.mu.Lock()
	role := f.roles[c.RoleARN]
	f.mu.Unlock()
	if limit := cmp.Or(role.MaxDuration, defaultDuration); duration > limit {
		writeError(w, http.StatusBadRequest, "ValidationError", "The requested DurationSeconds exceeds the MaxSessionDuration set for this role.")
		return http.StatusBadRequest, "ValidationError"
	}
	account, name := roleParts(role.ARN)
	assumed := fmt.Sprintf("arn:aws:sts::%s:assumed-role/%s/%s", account, name, c.SessionName)
	c.Issued = Issued{AccessKeyID: "ASIA" + random(16), SecretAccessKey: random(40), SessionToken: random(120)}
	roleID := "AROA" + random(17)
	f.mu.Lock()
	f.callers[c.Issued.AccessKeyID] = caller{
		account: account, arn: assumed, userID: roleID + ":" + c.SessionName, role: role.ARN,
		token: c.Issued.SessionToken,
	}
	f.mu.Unlock()
	expires := time.Now().UTC().Add(duration).Format(time.RFC3339)
	writeResult(w, "AssumeRoleWithWebIdentity",
		element("SubjectFromWebIdentityToken", c.Claims.String("sub"))+
			element("Audience", strings.Join(c.Claims.Audiences(), ","))+
			"<Credentials>"+element("AccessKeyId", c.Issued.AccessKeyID)+element("SecretAccessKey", c.Issued.SecretAccessKey)+
			element("SessionToken", c.Issued.SessionToken)+element("Expiration", expires)+"</Credentials>"+
			"<AssumedRoleUser>"+element("AssumedRoleId", roleID+":"+c.SessionName)+element("Arn", assumed)+"</AssumedRoleUser>"+
			element("Provider", provider.URL))
	return http.StatusOK, ""
}
