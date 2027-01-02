package gcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/compute/metadata"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google/externalaccount"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
)

// cloudPlatform is the scope the installation's own token is asked for,
// which IAM and IAM Credentials take.
const cloudPlatform = "https://www.googleapis.com/auth/cloud-platform"

// The token exchange's subject token type: the host's identity token is
// a JWT.
const subjectTokenType = "urn:ietf:params:oauth:token-type:jwt" //nolint:gosec // a type's name, not a credential

// iamPrefix starts a provider's audience at Google's Security Token
// Service; with https: in front it is the default audience a provider
// expects inside the subject token.
const iamPrefix = "//iam.googleapis.com/"

// errAnswered is Google Cloud answering a call with a refusal or a
// failure, which a *integration.GCPRefused carries with its status.
var errAnswered = errors.New("gcp: the call was answered with a refusal")

// DefaultTimeout bounds each call to Google Cloud.
const DefaultTimeout = 30 * time.Second

// Options change how a Client reaches Google Cloud, for a test.
type Options struct {
	// Transport replaces the transport every call goes through; with
	// none, one trusting Settings.CAFile.
	Transport http.RoundTripper
	// AWS is the host's IAM role that IdentityAWS exchanges, and Azure the
	// managed identity IdentityAzure exchanges; each hostidentity's own
	// when nil.
	AWS   hostidentity.Source
	Azure hostidentity.Source
	// Metadata is the HTTP client the metadata server is reached through
	// for IdentityDefault, the metadata package's own when nil, which
	// GCE_METADATA_HOST points.
	Metadata *http.Client
}

// Client is the installation's Google Cloud identity in its project: it
// creates and deletes the stacks' service accounts and mints their access
// tokens, as integration.ServiceAccounts.
type Client struct {
	settings Settings
	http     *http.Client
	token    oauth2.TokenSource
}

var _ integration.ServiceAccounts = (*Client)(nil)

// New is a client for s, which must be configured. It reaches no network:
// Ready asks for the installation's first token.
//
//nolint:contextcheck // the token sources hold a context of their own for the client's life
func New(s Settings, o Options) (*Client, error) {
	base := o.Transport
	if base == nil {
		var trusted *tls.Config
		if s.CAFile != "" {
			pool, err := roots(s.CAFile)
			if err != nil {
				return nil, err
			}
			trusted = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		}
		base = outbound.New(outbound.GCP, trusted)
	} else {
		base = outbound.Transport(outbound.GCP, base)
	}
	plain := outbound.Client(base)
	plain.Timeout = DefaultTimeout
	// The token sources keep this context for every exchange they make
	// over the client's life, so it carries only the HTTP client and is
	// never cancelled; each call's own context bounds its request.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, plain)
	var ts oauth2.TokenSource
	switch s.Identity {
	case IdentityAWS, IdentityAzure:
		src, audience := o.AWS, "https:"+iamPrefix+s.WorkloadIdentityProvider
		if s.Identity == IdentityAWS && src == nil {
			src = hostidentity.NewAWS("")
		}
		if s.Identity == IdentityAzure {
			src, audience = o.Azure, s.Audience
			if src == nil {
				src = hostidentity.NewAzure(nil)
			}
		}
		var err error
		ts, err = externalaccount.NewTokenSource(ctx, externalaccount.Config{
			Audience:         iamPrefix + s.WorkloadIdentityProvider,
			SubjectTokenType: subjectTokenType,
			TokenURL:         or(s.STSEndpoint, DefaultSTSEndpoint) + "/v1/token",
			ServiceAccountImpersonationURL: or(s.IAMCredentialsEndpoint, DefaultIAMCredentialsEndpoint) +
				"/v1/projects/-/serviceAccounts/" + url.PathEscape(s.ServiceAccount) + ":generateAccessToken",
			Scopes:               []string{cloudPlatform},
			SubjectTokenSupplier: subject{src: src, audience: audience},
		})
		if err != nil {
			return nil, fmt.Errorf("%w: cloud.gcp: %w", ErrSettings, err)
		}
	default:
		ts = oauth2.ReuseTokenSource(nil, metadataSource{md: metadata.NewClient(o.Metadata)})
	}
	return &Client{settings: s, http: oauth2.NewClient(ctx, ts), token: ts}, nil
}

// Ready reports whether the installation's identity answers a token,
// which the server checks before it serves: a refusal names
// cloud.gcp.identity and holds no token.
func (c *Client) Ready(ctx context.Context) error {
	if _, err := c.installation(ctx); err != nil {
		return fmt.Errorf("%w: cloud.gcp.identity %s answers no token: %w", ErrSettings,
			or(c.settings.Identity, IdentityDefault), err)
	}
	return nil
}

// installation is the installation's own token, read within ctx.
// A done ctx is refused before the read starts and again after it, since the
// token source answers a cached token at once and a select between two ready
// cases picks at random.
func (c *Client) installation(ctx context.Context) (*oauth2.Token, error) {
	if ctx.Err() != nil {
		return nil, &integration.GCPRefused{Err: context.Cause(ctx)}
	}
	type result struct {
		tok *oauth2.Token
		err error
	}
	// TokenSource takes no context; the token source's own HTTP client
	// bounds each call, and ctx bounds the wait for it.
	done := make(chan result, 1)
	go func() {
		tok, err := c.token.Token()
		done <- result{tok, err}
	}()
	select {
	case r := <-done:
		if ctx.Err() != nil {
			return nil, &integration.GCPRefused{Err: context.Cause(ctx)}
		}
		if r.err != nil {
			return nil, refusal(r.err)
		}
		return r.tok, nil
	case <-ctx.Done():
		return nil, &integration.GCPRefused{Err: context.Cause(ctx)}
	}
}

// subject is the host's identity token for audience, as the token
// exchange asks for it.
type subject struct {
	src      hostidentity.Source
	audience string
}

func (s subject) SubjectToken(ctx context.Context, _ externalaccount.SupplierOptions) (string, error) {
	tok, err := s.src.Token(ctx, s.audience)
	if err != nil {
		return "", fmt.Errorf("the host's identity: %w", err)
	}
	if tok == "" {
		return "", fmt.Errorf("the host's identity: %w", hostidentity.ErrEmpty)
	}
	return tok, nil
}

// metadataSource is the access token of the Google Cloud host's default
// service account, as its metadata server answers it.
type metadataSource struct{ md *metadata.Client }

func (m metadataSource) Token() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()
	raw, err := m.md.GetWithContext(ctx, "instance/service-accounts/default/token?"+
		url.Values{"scopes": {cloudPlatform}}.Encode())
	if err != nil {
		return nil, fmt.Errorf("the Google Cloud metadata server: %w", err)
	}
	var answer struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // the metadata server's spelling
		ExpiresIn   int64  `json:"expires_in"`   //nolint:tagliatelle // as above
		TokenType   string `json:"token_type"`   //nolint:tagliatelle // as above
	}
	if err := json.Unmarshal([]byte(raw), &answer); err != nil || answer.AccessToken == "" {
		return nil, fmt.Errorf("the Google Cloud metadata server: %w", hostidentity.ErrEmpty)
	}
	return &oauth2.Token{
		AccessToken: answer.AccessToken, TokenType: answer.TokenType,
		Expiry: time.Now().Add(time.Duration(answer.ExpiresIn) * time.Second),
	}, nil
}

// answered is the status and body Google's token exchange and
// impersonation put in their errors.
var answered = regexp.MustCompile(`status code (\d{3}): (.*)`)

// refusal is err, a failure to obtain the installation's own token, as a
// *integration.GCPRefused: the token endpoint's HTTP status with its OAuth error
// or Google's error.status, and no answer otherwise. It keeps no answer's
// body, so it never holds a token.
func refusal(err error) error {
	if gcp, ok := errors.AsType[*integration.GCPRefused](err); ok {
		return gcp
	}
	code, body := 0, ""
	if retrieve, ok := errors.AsType[*oauth2.RetrieveError](err); ok && retrieve.Response != nil {
		code, body = retrieve.Response.StatusCode, string(retrieve.Body)
	} else if m := answered.FindStringSubmatch(err.Error()); m != nil {
		code, _ = strconv.Atoi(m[1])
		body = m[2]
	}
	if code == 0 {
		// No answer came, so err is the host's identity or the transport
		// failing, and names no token.
		return &integration.GCPRefused{Err: fmt.Errorf("the installation's token: %w", err)}
	}
	reason, message := refusalOf([]byte(body))
	return &integration.GCPRefused{
		Status: code, Reason: reason, Message: message,
		Err: fmt.Errorf("%w: the installation's token: %d %s", errAnswered, code, reason),
	}
}

// apiError is the error shape of Google's JSON APIs.
type apiError struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

// refusalOf is the error.status and message of body, a Google Cloud API's
// answer, or the OAuth error and description of a token endpoint's.
func refusalOf(body []byte) (reason, message string) {
	var e apiError
	if json.Unmarshal(body, &e) == nil && e.Error.Status != "" {
		return e.Error.Status, e.Error.Message
	}
	var oauth struct {
		Error       string `json:"error"`
		Description string `json:"error_description"` //nolint:tagliatelle // OAuth's spelling
	}
	if json.Unmarshal(body, &oauth) == nil {
		return oauth.Error, oauth.Description
	}
	return "", ""
}

// call sends method to u with in as its JSON body, as the installation,
// and decodes a 2xx answer into out. Another answer is a
// *integration.GCPRefused with its status and Google's error.status and
// message.
func (c *Client) call(ctx context.Context, op, method, u string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("gcp: %s: %w", op, err)
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return &integration.GCPRefused{Err: fmt.Errorf("%s: %w", op, err)}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return refusal(fmt.Errorf("%s: %w", op, err))
	}
	defer resp.Body.Close() //nolint:errcheck // the body is read whole
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return &integration.GCPRefused{Status: resp.StatusCode, Err: fmt.Errorf("%s: %w", op, err)}
	}
	if resp.StatusCode/100 != 2 {
		var e apiError
		_ = json.Unmarshal(b, &e) // a body that is not Google's names no status
		return &integration.GCPRefused{
			Status: resp.StatusCode, Reason: e.Error.Status, Message: e.Error.Message,
			Err: fmt.Errorf("%w: %s: %d %s: %s", errAnswered, op, resp.StatusCode, e.Error.Status, e.Error.Message),
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return &integration.GCPRefused{Status: resp.StatusCode, Err: fmt.Errorf("%s: the answer: %w", op, err)}
	}
	return nil
}

// account is IAM's service account resource, as far as the client reads
// it.
type account struct {
	Email    string `json:"email"`
	UniqueID string `json:"uniqueId"`
}

// accounts is the base URL of the installation project's service
// accounts.
func (c *Client) accounts() string {
	return or(c.settings.IAMEndpoint, DefaultIAMEndpoint) + "/v1/projects/" + url.PathEscape(c.settings.Project) + "/serviceAccounts"
}

// Create creates the service account accountID in the installation's
// project. One that exists already, as one a create whose answer was lost
// made, is answered by its email alone, since IAM may not let it be read
// yet: Get reads the rest.
func (c *Client) Create(ctx context.Context, accountID, displayName, description string) (integration.ServiceAccount, error) {
	var a account
	err := c.call(ctx, "create service account "+accountID, http.MethodPost, c.accounts(), map[string]any{
		"accountId":      accountID,
		"serviceAccount": map[string]string{"displayName": displayName, "description": description},
	}, &a)
	if refused, ok := errors.AsType[*integration.GCPRefused](err); ok && refused.Status == http.StatusConflict {
		return integration.ServiceAccount{Email: accountID + "@" + c.settings.Project + ".iam.gserviceaccount.com"}, nil
	}
	if err != nil {
		return integration.ServiceAccount{}, err
	}
	return integration.ServiceAccount{Email: a.Email, UniqueID: a.UniqueID}, nil
}

// Get reads the service account email.
func (c *Client) Get(ctx context.Context, email string) (integration.ServiceAccount, error) {
	var a account
	if err := c.call(ctx, "read service account "+email, http.MethodGet, c.accounts()+"/"+url.PathEscape(email), nil, &a); err != nil {
		return integration.ServiceAccount{}, err
	}
	return integration.ServiceAccount{Email: a.Email, UniqueID: a.UniqueID}, nil
}

// Delete deletes the service account email; one already gone is deleted.
func (c *Client) Delete(ctx context.Context, email string) error {
	err := c.call(ctx, "delete service account "+email, http.MethodDelete, c.accounts()+"/"+url.PathEscape(email), nil, nil)
	if refused, ok := errors.AsType[*integration.GCPRefused](err); ok && refused.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// listPage is how many service accounts each read of the project's list
// asks for, IAM's largest page.
const listPage = 100

// List lists every service account of the installation's project whose
// account ID starts with prefix, following IAM's nextPageToken from page
// to page.
func (c *Client) List(ctx context.Context, prefix string) ([]integration.ServiceAccount, error) {
	var out []integration.ServiceAccount
	token := ""
	for {
		q := url.Values{"pageSize": {strconv.Itoa(listPage)}}
		if token != "" {
			q.Set("pageToken", token)
		}
		var page struct {
			Accounts      []account `json:"accounts"`
			NextPageToken string    `json:"nextPageToken"`
		}
		if err := c.call(ctx, "list service accounts", http.MethodGet, c.accounts()+"?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, a := range page.Accounts {
			if id, _, _ := strings.Cut(a.Email, "@"); strings.HasPrefix(id, prefix) {
				out = append(out, integration.ServiceAccount{Email: a.Email, UniqueID: a.UniqueID})
			}
		}
		if page.NextPageToken == "" {
			return out, nil
		}
		token = page.NextPageToken
	}
}

// Token mints an access token of the service account email with scopes,
// valid for lifetime, through IAM Credentials' generateAccessToken.
func (c *Client) Token(ctx context.Context, email string, scopes []string, lifetime time.Duration) (integration.AccessToken, error) {
	var out struct {
		AccessToken string    `json:"accessToken"`
		ExpireTime  time.Time `json:"expireTime"`
	}
	u := or(c.settings.IAMCredentialsEndpoint, DefaultIAMCredentialsEndpoint) + "/v1/projects/-/serviceAccounts/" +
		url.PathEscape(email) + ":generateAccessToken"
	err := c.call(ctx, "mint a token for "+email, http.MethodPost, u, map[string]any{
		"scope": scopes, "lifetime": strconv.FormatInt(int64(lifetime/time.Second), 10) + "s",
	}, &out)
	if err != nil {
		return integration.AccessToken{}, err
	}
	if out.AccessToken == "" {
		return integration.AccessToken{}, &integration.GCPRefused{Status: http.StatusOK, Err: fmt.Errorf("%w: mint a token for %s: no token", errAnswered, email)}
	}
	return integration.AccessToken{Value: out.AccessToken, Expires: out.ExpireTime}, nil
}
