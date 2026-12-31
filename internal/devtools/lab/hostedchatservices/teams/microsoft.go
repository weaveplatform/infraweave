package teams

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
)

// ErrMicrosoft is returned for a call Microsoft did not accept, or an event it
// did not send.
var ErrMicrosoft = errors.New("Microsoft") //nolint:staticcheck,revive // a name

// refusal is an answer of Microsoft's with its own error code.
type refusal struct {
	call          string
	status        int
	code, message string
}

func (r *refusal) Error() string {
	return strings.TrimSpace(fmt.Sprintf("Microsoft answered %d %s to %s: %s", r.status, r.code, r.call, r.message))
}
func (r *refusal) Unwrap() error { return ErrMicrosoft }

const (
	callBound = 30 * time.Second
	// answerLimit bounds an answer that is read.
	answerLimit = 1 << 20
	// early is how long before its end a token is replaced.
	early = 5 * time.Minute
)

// What the app's tokens are for.
const (
	forBot   = "https://api.botframework.com/.default"
	forAzure = "https://management.azure.com/.default"
	forGraph = "https://graph.microsoft.com/.default"
)

// login signs in as the bot's app. Only it holds the app's client secret.
type login struct {
	origin, tenant, app, secret string
	h                           hostedchatservices.Host

	mu     sync.Mutex
	tokens map[string]azcore.AccessToken
}

var _ azcore.TokenCredential = (*login)(nil)

// GetToken implements azcore.TokenCredential.
//
// ref: https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-client-creds-grant-flow
func (l *login) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	scope := strings.Join(o.Scopes, " ")
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.tokens[scope]; ok && l.h.Now().Add(early).Before(t.ExpiresOn) {
		return t, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {l.app}, "client_secret": {l.secret}, "scope": {scope}}
	raw, err := send(ctx, l.h.Client, http.MethodPost, l.origin+"/"+url.PathEscape(l.tenant)+"/oauth2/v2.0/token",
		http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, []byte(form.Encode()), "the app's sign-in")
	if err != nil {
		return azcore.AccessToken{}, err
	}
	//nolint:tagliatelle // OAuth's names
	var out struct {
		Token   string `json:"access_token"`
		Expires int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
		return azcore.AccessToken{}, fmt.Errorf("%w: the app's sign-in was answered without a token", ErrMicrosoft)
	}
	l.h.Secret(out.Token)
	t := azcore.AccessToken{Token: out.Token, ExpiresOn: l.h.Now().Add(time.Duration(out.Expires) * time.Second)}
	l.tokens[scope] = t
	return t, nil
}

func send(ctx context.Context, c *http.Client, method, address string, header http.Header, body []byte, call string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callBound)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body)) //nolint:gosec // Microsoft's own addresses
	if err != nil {
		return nil, fmt.Errorf("make %s: %w", call, err)
	}
	r.Header = header
	res, err := c.Do(r) //nolint:gosec // as above
	if err != nil {
		return nil, fmt.Errorf("make %s: %w", call, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, answerLimit))
	if err != nil {
		return nil, fmt.Errorf("read the answer to %s: %w", call, err)
	}
	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		return nil, refused(call, res.StatusCode, raw)
	}
	return raw, nil
}

// refused reads the two forms of Microsoft's errors: a login names a code and
// describes it, and Azure has both in one object.
func refused(call string, status int, raw []byte) error {
	var plain struct {
		Error       string `json:"error"`
		Description string `json:"error_description"` //nolint:tagliatelle // OAuth's name
	}
	r := &refusal{call: call, status: status}
	if json.Unmarshal(raw, &plain) == nil {
		r.code, r.message = plain.Error, plain.Description
	} else {
		var azure struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &azure) == nil {
			r.code, r.message = azure.Error.Code, azure.Error.Message
		}
	}
	r.message, _, _ = strings.Cut(strings.TrimSpace(r.message), "\n")
	return r
}

// bot is the Azure resource that says where Teams sends the bot's requests.
type bot struct {
	origin, id string
	login      *login
}

// ref: https://learn.microsoft.com/en-us/rest/api/botservice/bots
const botVersion = "2022-09-15"

func (b bot) call(ctx context.Context, method string, body []byte) (map[string]any, error) {
	t, err := b.login.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{forAzure}})
	if err != nil {
		return nil, err
	}
	raw, err := send(ctx, b.login.h.Client, method, b.origin+b.id+"?api-version="+botVersion,
		http.Header{"Authorization": {"Bearer " + t.Token}, "Content-Type": {"application/json"}}, body, "a "+method+" of the bot")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode the bot: %w", err)
	}
	return out, nil
}

// properties are the bot as Azure has it, and what is settable of it.
func (b bot) properties(ctx context.Context) (whole, properties map[string]any, err error) {
	if whole, err = b.call(ctx, http.MethodGet, nil); err != nil {
		return nil, nil, err
	}
	properties, ok := whole["properties"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("%w: the resource is no bot", ErrMicrosoft)
	}
	return whole, properties, nil
}

// lead makes address where the bot's requests go, "" for nowhere. The bot is
// written back whole, for a part alone would reset the rest.
func (b bot) lead(ctx context.Context, address string) error {
	whole, properties, err := b.properties(ctx)
	if err != nil {
		return err
	}
	if now, _ := properties["endpoint"].(string); now == address {
		return nil
	}
	properties["endpoint"] = address
	body, err := json.Marshal(whole)
	if err != nil {
		return fmt.Errorf("encode the bot: %w", err)
	}
	_, err = b.call(ctx, http.MethodPut, body)
	return err
}
