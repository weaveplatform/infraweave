package hostidentity

import (
	"context"
	"errors"
	"time"
)

// The audiences the server asks its host's tokens for when no setting
// names one: AWS STS's, which a role's trust of Google's provider names
// as accounts.google.com:oaud, and the one Entra ID's federated identity
// credentials name. AWS asks a token for STSAudience, or the audience
// cloud.aws.audience names, and Entra ID for EntraAudience, never a
// shared value, so a token one cloud receives cannot be replayed at the
// other.
const (
	STSAudience   = "sts.amazonaws.com"
	EntraAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience, not a credential
)

// Source answers a token of the server's own identity whose aud is
// audience.
type Source interface {
	Token(ctx context.Context, audience string) (string, error)
}

// Func is a function as a Source, such as the access domain's platform
// assertion.
type Func func(ctx context.Context, audience string) (string, error)

// Token is f's token for audience.
func (f Func) Token(ctx context.Context, audience string) (string, error) { return f(ctx, audience) }

// ErrEmpty is a source that answered no token.
var ErrEmpty = errors.New("the host's identity answered an empty token")

// retrieveTimeout bounds a Retriever's read: stscreds asks for the token
// without a context, and each host's endpoint answers within seconds.
const retrieveTimeout = 30 * time.Second

// Retriever is Src's token for Audience, as stscreds'
// IdentityTokenRetriever takes it.
type Retriever struct {
	Src      Source
	Audience string
}

// GetIdentityToken answers a token for Audience, read within
// retrieveTimeout.
func (r Retriever) GetIdentityToken() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), retrieveTimeout)
	defer cancel()
	tok, err := r.Src.Token(ctx, r.Audience)
	if err != nil {
		return nil, err //nolint:wrapcheck // each source names its platform
	}
	if tok == "" {
		return nil, ErrEmpty
	}
	return []byte(tok), nil
}

// Assertion is src's token for audience, as azidentity's client
// assertion credential asks for it.
func Assertion(src Source, audience string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		tok, err := src.Token(ctx, audience)
		if err != nil {
			return "", err //nolint:wrapcheck // as above
		}
		if tok == "" {
			return "", ErrEmpty
		}
		return tok, nil
	}
}
