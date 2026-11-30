package cloudauth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/aws-sdk-go-v2/service/sts/types"
	"github.com/aws/smithy-go"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// The variables a run receives an assumed role's credentials in, the same
// four the server hands a run of a role it assumes. AWS_SECURITY_TOKEN
// repeats AWS_SESSION_TOKEN for tools that read the older name.
const (
	AccessKeyID     = "AWS_ACCESS_KEY_ID"
	SecretAccessKey = "AWS_SECRET_ACCESS_KEY" //nolint:gosec // an environment variable's name, not a credential
	SecurityToken   = "AWS_SECURITY_TOKEN"    //nolint:gosec // as above
	SessionToken    = "AWS_SESSION_TOKEN"     //nolint:gosec // as above
)

// Variables are the names Assume answers, in the order the run receives
// them.
func Variables() []string {
	return []string{AccessKeyID, SecretAccessKey, SecurityToken, SessionToken}
}

// defaultRegion is the STS region a call goes to when neither the
// assumption nor the SDK's environment names one.
const defaultRegion = "us-east-1"

// accessDenied is STS's error code for a trust policy or condition that
// refuses the caller.
const accessDenied = "AccessDenied"

// TrustDetail is what a refused assumption's failure says after
// AccessDenied. It is the text the server gives a role that refuses it,
// which clients match on, so both paths must keep it the same.
//
// ref: decision 0022 "Errors: a status per class, problem details, Spacelift's words kept (PD-01, option B)"
const TrustDetail = "you need to configure trust relationship section in your AWS account"

// Failed is an assumption that failed: Integration and Role name it, and
// Reason says what failed, never holding a credential. Code is STS's
// error code when it answered one.
type Failed struct {
	Integration string
	Role        string
	Code        string
	Reason      string
	Err         error
}

func (f *Failed) Error() string {
	return fmt.Sprintf("AWS integration %s could not assume role %s: %s", f.Integration, f.Role, f.Reason)
}

func (f *Failed) Unwrap() error { return f.Err }

// ErrNoIdentity is a launcher whose own AWS identity has no credentials,
// which a WORKER_CREDENTIALS assumption needs.
var ErrNoIdentity = errors.New("the launcher's own AWS identity has no credentials in the AWS SDK's " +
	"default chain (environment, shared files, EKS Pod Identity, IRSA or instance role)")

// ErrNoRunToken is a RUN_TOKEN assumption for a phase that has no OIDC
// federation token, as in an account whose tier lacks oidc-federation.
var ErrNoRunToken = errors.New("the run has no OIDC federation token to assume the role with")

// ErrNoCredentialsIssued is an STS answer that carries no credentials.
var ErrNoCredentialsIssued = errors.New("AWS STS answered without credentials")

// errConfig is an AWS SDK configuration, such as a shared file, that
// cannot be read.
var errConfig = errors.New("the AWS SDK's configuration cannot be loaded")

// errMode is an assumption whose assumeWith this worker does not know.
var errMode = errors.New("the worker does not know how to assume the role with")

// Assumer assumes a specification's roles. Its zero value is not usable;
// New returns one.
type Assumer struct {
	load func(context.Context) (aws.Config, error)
	opts []func(*sts.Options)

	mu  sync.Mutex
	cfg *aws.Config
}

// New returns an Assumer over the AWS SDK's default configuration. opts
// change each STS client after the assumption's region does, as a test's
// HTTP client or endpoint does.
func New(opts ...func(*sts.Options)) *Assumer {
	return &Assumer{load: loadDefault, opts: opts}
}

func loadDefault(ctx context.Context) (aws.Config, error) {
	return config.LoadDefaultConfig(ctx) //nolint:wrapcheck // config names what it could not read
}

// config is the SDK's configuration, loaded on the first call that
// succeeds, so the default chain's credential cache lasts across runs; a
// failure is not kept, and the next call loads again.
func (a *Assumer) config(ctx context.Context) (aws.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg != nil {
		return *a.cfg, nil
	}
	cfg, err := a.load(ctx)
	if err != nil {
		return aws.Config{}, fmt.Errorf("%w: %w", errConfig, err)
	}
	a.cfg = &cfg
	return cfg, nil
}

// Assume assumes each of as in order, with runToken, the phase's OIDC
// federation token, for those that assume with RUN_TOKEN, and answers the
// last one's credentials by the names Variables lists. It stops at the
// first that fails, as a *Failed.
func (a *Assumer) Assume(ctx context.Context, as []wire.RunSpecCloudAssumption, runToken string) (map[string]string, error) {
	var out map[string]string
	for _, as := range as {
		c, err := a.assume(ctx, as, runToken)
		if err != nil {
			return nil, failed(as, err)
		}
		out = map[string]string{
			AccessKeyID: aws.ToString(c.AccessKeyId), SecretAccessKey: aws.ToString(c.SecretAccessKey),
			SecurityToken: aws.ToString(c.SessionToken), SessionToken: aws.ToString(c.SessionToken),
		}
	}
	return out, nil
}

func (a *Assumer) assume(ctx context.Context, as wire.RunSpecCloudAssumption, runToken string) (*types.Credentials, error) {
	cfg, err := a.config(ctx)
	if err != nil {
		return nil, err
	}
	opts := append([]func(*sts.Options){func(o *sts.Options) {
		o.Region = cmp.Or(aws.ToString(as.Region), cfg.Region, defaultRegion)
	}}, a.opts...)
	var out *types.Credentials
	switch as.AssumeWith {
	case wire.WORKERCREDENTIALS:
		if !identity(ctx, cfg) {
			return nil, ErrNoIdentity
		}
		req := &sts.AssumeRoleInput{
			RoleArn: aws.String(as.RoleArn), RoleSessionName: aws.String(as.SessionName),
			ExternalId: aws.String(as.ExternalId), DurationSeconds: aws.Int32(as.DurationSeconds),
		}
		for _, k := range slices.Sorted(maps.Keys(as.Tags)) {
			req.Tags = append(req.Tags, types.Tag{Key: aws.String(k), Value: aws.String(as.Tags[k])})
		}
		r, err := sts.NewFromConfig(cfg, opts...).AssumeRole(ctx, req)
		if err != nil {
			return nil, err //nolint:wrapcheck // failed names the call
		}
		out = r.Credentials
	case wire.RUNTOKEN:
		if runToken == "" {
			return nil, ErrNoRunToken
		}
		// The call is unsigned: the token is the caller's identity, so a
		// launcher with no AWS identity of its own can make it.
		opts = append(opts, func(o *sts.Options) { o.Credentials = aws.AnonymousCredentials{} })
		r, err := sts.NewFromConfig(cfg, opts...).AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
			RoleArn: aws.String(as.RoleArn), RoleSessionName: aws.String(as.SessionName),
			WebIdentityToken: aws.String(runToken), DurationSeconds: aws.Int32(as.DurationSeconds),
		})
		if err != nil {
			return nil, err //nolint:wrapcheck // failed names the call
		}
		out = r.Credentials
	default:
		return nil, fmt.Errorf("%w %q", errMode, as.AssumeWith)
	}
	if out == nil {
		return nil, ErrNoCredentialsIssued
	}
	return out, nil
}

// identity reports whether the default chain yields credentials for the
// launcher's own identity. The chain caches what it retrieves, so this
// costs one retrieval per credential lifetime.
func identity(ctx context.Context, cfg aws.Config) bool {
	if cfg.Credentials == nil {
		return false
	}
	v, err := cfg.Credentials.Retrieve(ctx)
	return err == nil && v.HasKeys()
}

// failed is err, the failure of assuming as, as a *Failed: STS's
// AccessDenied with the trust text, another STS error code, no answer, or
// what the worker lacked.
func failed(as wire.RunSpecCloudAssumption, err error) *Failed {
	f := &Failed{Integration: as.Integration, Role: as.RoleArn, Err: err}
	var api smithy.APIError
	switch {
	case errors.As(err, &api) && api.ErrorCode() == accessDenied:
		f.Code, f.Reason = accessDenied, accessDenied+": "+TrustDetail+"."
	case errors.As(err, &api):
		f.Code, f.Reason = api.ErrorCode(), "AWS STS failed: "+api.ErrorCode()+"."
	case errors.Is(err, ErrNoIdentity), errors.Is(err, ErrNoRunToken), errors.Is(err, errMode),
		errors.Is(err, ErrNoCredentialsIssued), errors.Is(err, errConfig):
		f.Reason = err.Error() + "."
	default:
		f.Reason = "AWS STS failed: no answer."
	}
	return f
}
