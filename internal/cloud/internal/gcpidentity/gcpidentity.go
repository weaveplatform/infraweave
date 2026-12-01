package gcpidentity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cloud.google.com/go/compute/metadata"
)

// The audiences the server asks its service account's tokens for, one
// per cloud: AWS STS's, which a role's trust names as
// accounts.google.com:oaud, and the one Entra ID's federated identity
// credentials name.
const (
	AWSAudience   = "sts.amazonaws.com"
	EntraAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience, not a credential
)

// Source answers a Google-signed ID token of the server's service
// account whose aud is audience.
type Source interface {
	Token(ctx context.Context, audience string) (string, error)
}

// ErrEmpty is a metadata server that answered no token.
var ErrEmpty = errors.New("the Google Cloud metadata server answered an empty token")

// Metadata is the service account of the server's Google Cloud host, as
// its metadata server answers it.
type Metadata struct {
	md *metadata.Client
}

// NewMetadata answers the host's service account, read through client,
// the metadata package's own when nil, which reaches the metadata server
// directly, past any proxy the environment names.
func NewMetadata(client *http.Client) *Metadata {
	return &Metadata{md: metadata.NewClient(client)}
}

// Token asks the metadata server for an ID token of the default service
// account whose aud is audience, in the full format, which names the
// account's unique ID as sub.
func (m *Metadata) Token(ctx context.Context, audience string) (string, error) {
	q := url.Values{"audience": {audience}, "format": {"full"}}
	tok, err := m.md.GetWithContext(ctx, "instance/service-accounts/default/identity?"+q.Encode())
	if err != nil {
		return "", fmt.Errorf("the Google Cloud metadata server: %w", err)
	}
	if tok = strings.TrimSpace(tok); tok == "" {
		return "", ErrEmpty
	}
	return tok, nil
}

// retrieveTimeout bounds a Retriever's read: stscreds asks for the token
// without a context, and the metadata server answers within a second.
const retrieveTimeout = 30 * time.Second

// Retriever is src's token for AWSAudience, as stscreds'
// IdentityTokenRetriever takes it.
type Retriever struct{ Src Source }

// GetIdentityToken answers a token for AWSAudience, read within
// retrieveTimeout.
func (r Retriever) GetIdentityToken() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), retrieveTimeout)
	defer cancel()
	tok, err := r.Src.Token(ctx, AWSAudience)
	if err != nil {
		return nil, err //nolint:wrapcheck // the source names the metadata server
	}
	return []byte(tok), nil
}

// Assertion is src's token for EntraAudience, as azidentity's client
// assertion credential asks for it.
func Assertion(src Source) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		return src.Token(ctx, EntraAudience) //nolint:wrapcheck // as above
	}
}
