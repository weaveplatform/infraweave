package cloudauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
)

// GCPAccessToken is the variable a run receives the access token of its
// Google Cloud integration's service account in, which Google's
// Terraform provider and the gcloud CLI read.
const GCPAccessToken = "GOOGLE_OAUTH_ACCESS_TOKEN" //nolint:gosec // an environment variable's name, not a credential

// Google's own endpoints of the exchange: its Security Token Service and
// IAM Credentials.
const (
	DefaultGCPSTS            = "https://sts.googleapis.com"
	DefaultGCPIAMCredentials = "https://iamcredentials.googleapis.com" //nolint:gosec // an endpoint's URL, not a credential
)

// The token exchange's parameters, as RFC 8693 and Google's Security
// Token Service name them: they name kinds of token and a scope, and hold
// none. The federated token is asked for cloud-platform, the scope
// generateAccessToken needs; the run's token carries the integration's
// own scopes.
//
//nolint:gosec // type names and a scope, not credentials
const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	tokenTypeAccess    = "urn:ietf:params:oauth:token-type:access_token"
	tokenTypeJWT       = "urn:ietf:params:oauth:token-type:jwt"
	cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
)

// gcpCallTimeout bounds each of the exchange's two calls, which the run's
// preparation waits on.
const gcpCallTimeout = 30 * time.Second

// The stages of the exchange a GCPFailed names: the pool identity's
// exchange at the Security Token Service, and the impersonation of the
// service account at IAM Credentials.
const (
	StageExchange    = "exchange"
	StageImpersonate = "impersonate"
)

// GCPEndpoints are where the exchange reaches Google Cloud: STS, its
// Security Token Service, and IAMCredentials; each empty means Google's.
type GCPEndpoints struct {
	STS            string
	IAMCredentials string
}

// GCPFailed is a Google Cloud exchange that failed: Integration names the
// integration, Stage is StageExchange or StageImpersonate, Code is
// Google's OAuth error or error.status when it answered one, and Reason
// says what failed. Detail is Google's message as one bounded line, which
// can echo the identity token's claims, and Presented what the refused
// token says of itself: Error leaves both out, for the worker's log
// alone. It never holds a token.
type GCPFailed struct {
	Integration    string
	Stage          string
	ServiceAccount string
	Code           string
	Reason         string
	Detail         string
	Presented      *Presented
	Err            error
}

func (f *GCPFailed) Error() string {
	if f.Stage == StageImpersonate {
		return fmt.Sprintf("Google Cloud integration %s could not impersonate the service account %s: %s",
			f.Integration, f.ServiceAccount, f.Reason)
	}
	return fmt.Sprintf("Google Cloud integration %s could not exchange the worker's identity: %s", f.Integration, f.Reason)
}

func (f *GCPFailed) Unwrap() error { return f.Err }

// ErrGCPRefused is what a *GCPFailed of a call Google Cloud refused or
// did not answer unwraps to.
var ErrGCPRefused = errors.New("the Google Cloud exchange was refused or not answered")

// GCPExchanger exchanges a worker's own identity for an access token of a
// Google Cloud integration's service account. Its zero value is not
// usable; NewGCPExchanger returns one.
type GCPExchanger struct {
	identities workeridentity.Sources
	client     *http.Client
	endpoints  GCPEndpoints
}

// NewGCPExchanger returns a GCPExchanger over identities that calls
// Google Cloud through client, http.DefaultClient when nil, at endpoints.
func NewGCPExchanger(identities workeridentity.Sources, client *http.Client, endpoints GCPEndpoints) *GCPExchanger {
	if client == nil {
		client = http.DefaultClient
	}
	if endpoints.STS == "" {
		endpoints.STS = DefaultGCPSTS
	}
	if endpoints.IAMCredentials == "" {
		endpoints.IAMCredentials = DefaultGCPIAMCredentials
	}
	return &GCPExchanger{identities: identities, client: client, endpoints: endpoints}
}

// Exchange obtains a token of the worker's identity from the provider x
// names, for "https:" and x's audience, Google's default audience of a
// provider, or for x's tokenAudience from an Azure managed identity,
// which Entra ID issues only for a registered application. It exchanges
// that token at the Security Token Service for a federated token, uses
// it once to call generateAccessToken on x's service account with x's
// scopes and lifetime, and answers the access token by the name
// GCPAccessToken. The federated token is dropped. A failure is a
// *GCPFailed: the identity answered no token, or a call was refused or
// got no answer.
//
// ref: decision 0006 § "Google Cloud integration credentials"
func (e *GCPExchanger) Exchange(ctx context.Context, x wire.RunSpecGcpExchange) (map[string]string, error) {
	provider := workeridentity.Provider(x.IdentityProvider)
	audience := "https:" + x.Audience
	if provider == workeridentity.AzureManaged && x.TokenAudience != nil {
		audience = *x.TokenAudience
	}
	subject, err := e.identities.Token(ctx, provider, audience)
	if err != nil {
		return nil, &GCPFailed{
			Integration: x.Integration, Stage: StageExchange, Err: err,
			Reason: fmt.Sprintf("the worker's %s identity answered no token.", provider),
		}
	}
	federated, refused := e.federate(ctx, x, subject)
	if refused != nil {
		refused.Presented = presented(subject, audience)
		return nil, refused
	}
	token, err := e.impersonate(ctx, x, federated)
	if err != nil {
		return nil, err
	}
	return map[string]string{GCPAccessToken: token}, nil
}

// federate exchanges subject at the Security Token Service for a
// federated access token of x's provider.
func (e *GCPExchanger) federate(ctx context.Context, x wire.RunSpecGcpExchange, subject string) (string, *GCPFailed) {
	form := url.Values{
		"grant_type": {grantTokenExchange}, "audience": {x.Audience}, "scope": {cloudPlatformScope},
		"requested_token_type": {tokenTypeAccess}, "subject_token_type": {tokenTypeJWT}, "subject_token": {subject},
	}
	var answer struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // the Security Token Service's spelling
		Error       string `json:"error"`
		Description string `json:"error_description"` //nolint:tagliatelle // as above
	}
	status, err := e.call(ctx, e.endpoints.STS+"/v1/token", "application/x-www-form-urlencoded",
		[]byte(form.Encode()), "", &answer)
	f := &GCPFailed{Integration: x.Integration, Stage: StageExchange, Err: ErrGCPRefused}
	switch {
	case err != nil:
		f.Reason = "Google's Security Token Service gave no answer."
	case status != http.StatusOK && answer.Error != "":
		f.Code, f.Detail = answer.Error, oneLine(answer.Description)
		f.Reason = fmt.Sprintf("Google's Security Token Service refused it with %d %s.", status, answer.Error)
	case status != http.StatusOK || answer.AccessToken == "":
		f.Reason = "Google's Security Token Service answered " + strconv.Itoa(status) + " without a token."
	default:
		return answer.AccessToken, nil
	}
	return "", f
}

// impersonate calls generateAccessToken on x's service account with the
// federated token.
func (e *GCPExchanger) impersonate(ctx context.Context, x wire.RunSpecGcpExchange, federated string) (string, error) {
	body, _ := json.Marshal(struct { // plain fields always encode
		Scope    []string `json:"scope"`
		Lifetime string   `json:"lifetime"`
	}{x.Scopes, strconv.Itoa(int(x.LifetimeSeconds)) + "s"})
	var answer struct {
		AccessToken string `json:"accessToken"`
		Error       struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	u := e.endpoints.IAMCredentials + "/v1/projects/-/serviceAccounts/" + url.PathEscape(x.ServiceAccount) +
		":generateAccessToken"
	status, err := e.call(ctx, u, "application/json", body, federated, &answer)
	f := &GCPFailed{
		Integration: x.Integration, Stage: StageImpersonate, ServiceAccount: x.ServiceAccount, Err: ErrGCPRefused,
	}
	switch {
	case err != nil:
		f.Reason = "IAM Credentials gave no answer."
	case status != http.StatusOK && answer.Error.Status != "":
		f.Code, f.Detail = answer.Error.Status, oneLine(answer.Error.Message)
		f.Reason = fmt.Sprintf("IAM Credentials refused it with %d %s.", status, answer.Error.Status)
	case status != http.StatusOK || answer.AccessToken == "":
		f.Reason = "IAM Credentials answered " + strconv.Itoa(status) + " without a token."
	default:
		return answer.AccessToken, nil
	}
	return "", f
}

// call POSTs body of contentType to u, with bearer when set, and decodes
// the answer into out, answering its status; a body that is not JSON
// leaves out as it was. err is a call that got no answer.
func (e *GCPExchanger) call(ctx context.Context, u, contentType string, body []byte, bearer string, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, gcpCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return 0, err //nolint:wrapcheck // the caller names the call
	}
	req.Header.Set("Content-Type", contentType)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return 0, err //nolint:wrapcheck // as above
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err //nolint:wrapcheck // as above
	}
	_ = json.Unmarshal(raw, out) // a body that is not JSON answers no token and no error
	return resp.StatusCode, nil
}
