package entrafake

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// FederatedCredential is an application's federated identity credential,
// as Graph's federatedIdentityCredential resource holds it: the issuer
// and subject an assertion must name exactly, and the one audience its
// aud must hold.
type FederatedCredential struct {
	Name        string   `json:"name"`
	Issuer      string   `json:"issuer"`
	Subject     string   `json:"subject"`
	Audiences   []string `json:"audiences"`
	Description string   `json:"description,omitempty"`
}

// AddFederatedCredentials registers the client id of tenant, keeping a
// secret or an assertion it was registered with, and adds creds to the
// federated credentials whose assertions it accepts.
func (f *Fake) AddFederatedCredentials(tenant, id string, creds ...FederatedCredential) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.clients[tenant] == nil {
		f.clients[tenant] = map[string]client{}
	}
	c := f.clients[tenant][id]
	for _, cred := range creds {
		cred.Audiences = slices.Clone(cred.Audiences)
		c.federated = append(c.federated, cred)
	}
	f.clients[tenant][id] = c
}

// SetIssuerClient makes the fake discover a federated credential's
// issuer, and read its keys, through c.
func (f *Fake) SetIssuerClient(c *http.Client) { f.verifier.SetClient(c) }

// SetClock makes the fake read the time an assertion's exp and nbf are
// checked at from now.
func (f *Fake) SetClock(now func() time.Time) { f.verifier.SetClock(now) }

// FailTokens answers the next n token requests with fault; FaultCommitted
// answers as FaultServerError does.
func (f *Fake) FailTokens(fault Fault, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenFault, f.tokenFaultN = fault, n
}

// errAssertion is Entra's refusal of a federated assertion, an AADSTS
// error whose description never holds the assertion.
type errAssertion string

func (e errAssertion) Error() string { return string(e) }

// federated matches assertion to one of creds as Entra does: the
// credentials whose issuer is the assertion's iss exactly, an assertion
// whose signature, alg, exp and nbf verify against that issuer's
// discovery document and JWKS, a credential among them whose subject is
// its sub exactly, and of those one whose audience its aud holds. It
// records the claims on c, verified or as the assertion holds them, and
// answers the matching credential's name.
func (f *Fake) federated(ctx context.Context, creds []FederatedCredential, assertion string, c *Call) (string, error) {
	claims, err := federationtest.Unverified(assertion)
	if err != nil {
		return "", errAssertion("AADSTS50027: JWT token is invalid or malformed.")
	}
	c.Claims = claims
	iss := claims.String("iss")
	issued := slices.DeleteFunc(slices.Clone(creds), func(cr FederatedCredential) bool { return cr.Issuer != iss })
	if len(issued) == 0 {
		return "", errAssertion("AADSTS700211: No matching federated identity record found for presented assertion issuer '" +
			iss + "'. Please check your federated identity credential Subject, Audience and Issuer against the presented assertion.")
	}
	verified, err := f.verifier.Verify(ctx, iss, assertion)
	switch {
	case errors.Is(err, federationtest.ErrExpired):
		return "", errAssertion("AADSTS700024: Client assertion is not within its valid time range. Current time: " +
			f.verifier.Now().UTC().Format(time.RFC3339) + ", assertion valid to: " + claims.Expiry().Format(time.RFC3339) + ".")
	case errors.Is(err, federationtest.ErrUnknown):
		return "", errAssertion("AADSTS50166: Request to External OIDC endpoint failed.")
	case err != nil:
		return "", errAssertion("AADSTS700027: Client assertion failed signature validation.")
	}
	c.Claims, c.Verified = verified, true
	sub := verified.String("sub")
	subjects := slices.DeleteFunc(issued, func(cr FederatedCredential) bool { return cr.Subject != sub })
	if len(subjects) == 0 {
		return "", errAssertion("AADSTS700213: No matching federated identity record found for presented assertion subject '" +
			sub + "'. Please check your federated identity credential Subject, Audience and Issuer against the presented assertion.")
	}
	for _, cr := range subjects {
		if verified.Contains(cr.Audiences) {
			return cr.Name, nil
		}
	}
	return "", errAssertion("AADSTS700212: No matching federated identity record found for presented assertion audience '" +
		strings.Join(verified.Audiences(), ",") + "'. Please check your federated identity credential Subject, Audience and Issuer against the presented assertion.")
}

// tokenFault takes the fault a token request meets, answering it unless
// it is FaultNone; ok is false once it has answered.
func (f *Fake) tokenFaulted(w http.ResponseWriter, r *http.Request, c *Call) bool {
	f.mu.Lock()
	fault := FaultNone
	if f.tokenFaultN > 0 {
		f.tokenFaultN--
		fault = f.tokenFault
	}
	retryAfter := f.retryAfter
	f.mu.Unlock()
	switch fault {
	case FaultNone:
		return false
	case FaultServerError, FaultCommitted:
		c.Status = oauthError(w, http.StatusInternalServerError, "server_error",
			"AADSTS90033: A transient error has occurred. Please try again.")
	case FaultUnavailable:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		c.Status = oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable",
			"AADSTS90033: The service is temporarily unavailable.")
	case FaultThrottle:
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		c.Status = oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable",
			"AADSTS50196: The server terminated an operation because it encountered a client request loop.")
	case FaultMalformed:
		c.Status = malformed(w)
	case FaultTimeout:
		hang(r)
	}
	return true
}

// malformed answers 200 with a body that is not JSON.
func malformed(w http.ResponseWriter) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"access_token": `))
	return http.StatusOK
}

// hang answers nothing until the request's context ends, then drops the
// connection; its call is recorded with status zero. It reads the body
// first, since the server notices the client has gone only once the body
// is read. Returning instead of aborting would let the server write an
// empty 200, which a client still reading after its TLS close_notify
// receives as an answer.
func hang(r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body) // a body cut short ends the wait as the client does
	<-r.Context().Done()
	panic(http.ErrAbortHandler)
}
