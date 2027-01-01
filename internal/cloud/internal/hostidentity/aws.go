package hostidentity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	outgoing "github.com/weaveplatform/infraweave/internal/platform/httpkit/client"
)

// The parameters of the server's sts:GetWebIdentityToken: RS256, of the
// two algorithms STS signs with the one every relying party verifies,
// Entra ID's federated credentials among them, and five minutes, STS's
// default, as long as one sign-in needs the token.
const (
	signingAlgorithm = "RS256"
	webTokenSeconds  = 300
)

// defaultRegion is the STS region the call goes to when the SDK's
// environment names none. STS serves GetWebIdentityToken at its regional
// endpoints alone, never its global one.
const defaultRegion = "us-east-1"

// AWSRefused is AWS STS refusing, or failing, to issue the server's web
// identity token: Code is STS's error code, such as
// OutboundWebIdentityFederationDisabledException when the account has
// not enabled outbound identity federation, or "" when no answer came
// or the SDK's chain found no credentials to sign the call with, which
// Err then says. It never holds a token.
type AWSRefused struct {
	Code string
	Err  error
}

func (e *AWSRefused) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("AWS STS did not issue the server's web identity token: %v", e.Err)
	}
	return "AWS STS did not issue the server's web identity token: " + e.Code
}

func (e *AWSRefused) Unwrap() error { return e.Err }

// AWS is the IAM role of the server's AWS host, as the SDK's default
// chain finds it, whose JWTs AWS's outbound identity federation issues:
// its iss is the account's issuer, https://<id>.tokens.sts.global.api.aws,
// and its sub the role's ARN. The SDK's configuration is loaded on the
// first call that succeeds and kept.
type AWS struct {
	endpoint string
	opts     []func(*sts.Options)

	mu     sync.Mutex
	client *sts.Client
}

// NewAWS answers the host's role, whose calls go to endpoint, the SDK's
// regional STS endpoint when empty; opts change the STS client after,
// as a test's do.
func NewAWS(endpoint string, opts ...func(*sts.Options)) *AWS {
	return &AWS{endpoint: endpoint, opts: opts}
}

func (a *AWS) load(ctx context.Context) (*sts.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client != nil {
		return a.client, nil
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("aws: load configuration: %w", err)
	}
	opts := append([]func(*sts.Options){func(o *sts.Options) {
		o.Region = cmp.Or(cfg.Region, defaultRegion)
		o.HTTPClient = outgoing.Doer{Dependency: outgoing.AWS, Next: o.HTTPClient}
		if a.endpoint != "" {
			o.BaseEndpoint = awssdk.String(a.endpoint)
		}
	}}, a.opts...)
	a.client = sts.NewFromConfig(cfg, opts...)
	return a.client, nil
}

// Token asks STS for a JWT of the host's role whose aud is audience,
// signed RS256 and valid for five minutes. A refusal, or no answer, is
// an *AWSRefused.
func (a *AWS) Token(ctx context.Context, audience string) (string, error) {
	client, err := a.load(ctx)
	if err != nil {
		return "", err
	}
	out, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{
		Audience: []string{audience}, SigningAlgorithm: awssdk.String(signingAlgorithm),
		DurationSeconds: awssdk.Int32(webTokenSeconds),
	})
	if err != nil {
		refused := &AWSRefused{Err: err}
		if api, ok := errors.AsType[smithy.APIError](err); ok {
			refused.Code = api.ErrorCode()
		}
		return "", refused
	}
	return awssdk.ToString(out.WebIdentityToken), nil
}
