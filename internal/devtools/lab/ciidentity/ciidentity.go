package ciidentity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The variables a GitHub Actions job with permissions: id-token: write
// carries: the token endpoint and the bearer token that authorises a
// request to it.
const (
	RequestURLVariable   = "ACTIONS_ID_TOKEN_REQUEST_URL"
	RequestTokenVariable = "ACTIONS_ID_TOKEN_REQUEST_TOKEN" //nolint:gosec // the variable's name, not a token
)

// TokenBound bounds one request to the token endpoint.
const TokenBound = 30 * time.Second

// ErrNoTokenEndpoint is returned outside a job that may mint tokens.
var ErrNoTokenEndpoint = errors.New(RequestURLVariable + " and " + RequestTokenVariable +
	" must both be set: the job needs permissions: id-token: write")

// ErrToken is returned when the token endpoint does not hand out a token.
var ErrToken = errors.New("the GitHub token endpoint did not issue a token")

// Source is a job's GitHub OpenID Connect token endpoint.
type Source struct {
	URL, RequestToken string
	// Client sends the requests; nil is a client bounded by TokenBound.
	Client *http.Client
}

// FromEnviron returns the token endpoint environ names, or
// ErrNoTokenEndpoint when either variable is empty.
func FromEnviron(environ []string) (Source, error) {
	var s Source
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case RequestURLVariable:
			s.URL = v
		case RequestTokenVariable:
			s.RequestToken = v
		}
	}
	if s.URL == "" || s.RequestToken == "" {
		return Source{}, ErrNoTokenEndpoint
	}
	return s, nil
}

// Token returns a token GitHub issues for audience. The endpoint's URL
// already carries a query, so the audience is appended to it. An answer
// other than 200 is an error that names its status and never its body,
// which may echo the request token.
func (s Source) Token(ctx context.Context, audience string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, TokenBound)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"&audience="+url.QueryEscape(audience), nil)
	if err != nil {
		return "", fmt.Errorf("%w: the request URL is invalid", ErrToken)
	}
	req.Header.Set("Authorization", "bearer "+s.RequestToken)
	req.Header.Set("Accept", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: TokenBound}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrToken, redactURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: the endpoint answered %s", ErrToken, resp.Status)
	}
	var answer struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer); err != nil || answer.Value == "" {
		return "", fmt.Errorf("%w: the answer holds no value", ErrToken)
	}
	return answer.Value, nil
}

// redactURL drops the URL from a transport error: the endpoint's query
// is the job's, and the error needs only what failed.
func redactURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// WriteFile writes token to path, readable by its owner alone. It writes
// a temporary file beside path, which os.CreateTemp makes 0600, and
// renames it over path, so a reader such as a cloud SDK re-reading the
// file never sees half a token.
func WriteFile(path, token string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write the token file: %w", err)
	}
	tmp := f.Name()
	_, err = f.WriteString(token)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write the token file: %w", err)
	}
	return nil
}
