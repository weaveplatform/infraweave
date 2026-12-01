package workeridentity

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
)

// The parameters of the worker's sts:GetWebIdentityToken: RS256, of the
// two algorithms STS signs with the one every relying party verifies,
// Entra ID's federated credentials among them, and five minutes, STS's
// default, as long as one exchange needs the token.
const (
	signingAlgorithm = "RS256"
	webTokenSeconds  = 300
)

// defaultRegion is the STS region the call goes to when the SDK's
// environment names none. STS serves GetWebIdentityToken at its regional
// endpoints alone, never its global one.
const defaultRegion = "us-east-1"

// ErrRefused is STS refusing the role's web identity token; the error
// that wraps it names STS's code and never the API's message.
var ErrRefused = errors.New("AWS STS refused its web identity token")

// AWS is the IAM role of the worker's AWS host, as the SDK's default
// chain finds it: EKS Pod Identity, IRSA, an ECS task role or an
// instance role. AWS's outbound identity federation issues its tokens,
// whose iss is the account's issuer and whose sub is the role's ARN. The
// SDK's configuration is loaded on the first call that succeeds and
// kept; AWS_ENDPOINT_URL_STS, as the SDK reads it, points the call
// elsewhere.
type AWS struct {
	opts []func(*sts.Options)

	mu     sync.Mutex
	client *sts.Client
}

// NewAWS answers the AWS source; opts change its STS client, as a
// test's do.
func NewAWS(opts ...func(*sts.Options)) *AWS { return &AWS{opts: opts} }

func (a *AWS) load(ctx context.Context) (*sts.Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.client != nil {
		return a.client, nil
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("the AWS IAM role: the AWS SDK's configuration: %w", err)
	}
	opts := append([]func(*sts.Options){func(o *sts.Options) {
		o.Region = cmp.Or(cfg.Region, defaultRegion)
	}}, a.opts...)
	a.client = sts.NewFromConfig(cfg, opts...)
	return a.client, nil
}

// Token asks STS for a JWT of the host's role whose aud is audience,
// signed RS256 and valid for five minutes. A refusal names STS's error
// code, such as OutboundWebIdentityFederationDisabledException for an
// account that has not enabled outbound identity federation.
func (a *AWS) Token(ctx context.Context, audience string) (string, error) {
	client, err := a.load(ctx)
	if err != nil {
		return "", err
	}
	out, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{
		Audience: []string{audience}, SigningAlgorithm: aws.String(signingAlgorithm),
		DurationSeconds: aws.Int32(webTokenSeconds),
	})
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		return "", fmt.Errorf("the AWS IAM role: %w: %s", ErrRefused, api.ErrorCode())
	}
	if err != nil {
		return "", fmt.Errorf("the AWS IAM role: %w", err)
	}
	return aws.ToString(out.WebIdentityToken), nil
}
