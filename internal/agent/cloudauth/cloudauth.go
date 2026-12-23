package cloudauth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/aws-sdk-go-v2/service/sts/types"
	"github.com/aws/smithy-go"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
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
// error code when it answered one, and Detail its message, which names
// the principal a trust policy refused or the claim of a web identity it
// rejected. Error leaves Detail out: a run's note keeps to words a client
// may match, and the worker's log carries the rest.
type Failed struct {
	Integration string
	Role        string
	Code        string
	Reason      string
	Detail      string
	// Presented describes the token STS refused, nil for a signed call.
	Presented *Presented
	Err       error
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
	host *HostRole
	// hostSeen is what the host's last token for its role says of itself.
	hostSeen atomic.Pointer[Presented]

	mu  sync.Mutex
	cfg *aws.Config
}

// HostRole is the launcher's own AWS role, RoleARN, which its host's
// identity, Holder, such as "Google service account", assumes with the
// tokens Src answers for Audience.
type HostRole struct {
	RoleARN  string
	Audience string
	Holder   string
	Src      workeridentity.Source
}

// The names the launcher's host identities go by in a HostRefused.
const (
	GCPHolder   = "Google service account"
	AzureHolder = "Azure managed identity"
)

// New returns an Assumer over the AWS SDK's default configuration. opts
// change each STS client after the assumption's region does, as a test's
// HTTP client or endpoint does.
func New(opts ...func(*sts.Options)) *Assumer {
	return &Assumer{load: loadDefault, opts: opts}
}

// NewHosted returns an Assumer whose own AWS identity, which
// WORKER_CREDENTIALS assumptions are signed with, is a session of
// h.RoleARN that the host's tokens for h.Audience assume, in place of
// the default chain's credentials; opts are New's. A role assumed from
// that session is chained to it, so STS holds it to an hour.
func NewHosted(h HostRole, opts ...func(*sts.Options)) *Assumer {
	a := New(opts...)
	a.host = &h
	return a
}

// STSAudience is the audience of the Google ID token the launcher's own
// role is assumed with, the one its trust names as
// accounts.google.com:oaud.
const STSAudience = "sts.amazonaws.com"

// hostSession is the session the launcher's host identity opens of its
// own role, which CloudTrail names it by.
const hostSession = "infraweave-launcher"

// tokenTimeout bounds the read of a host's token, which stscreds asks for
// without a context.
const tokenTimeout = 30 * time.Second

// hostToken is the host's token for its role's audience, as stscreds'
// IdentityTokenRetriever takes it.
type hostToken struct {
	h *HostRole
	// seen, when set, keeps what the last token says of itself.
	seen *atomic.Pointer[Presented]
}

func (g hostToken) GetIdentityToken() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tokenTimeout)
	defer cancel()
	tok, err := g.h.Src.Token(ctx, g.h.Audience)
	if err != nil {
		return nil, err //nolint:wrapcheck // the source names its platform
	}
	if tok == "" {
		return nil, workeridentity.ErrEmpty
	}
	if g.seen != nil {
		g.seen.Store(presented(tok, g.h.Audience))
	}
	return []byte(tok), nil
}

// HostRefused is the launcher's host identity, Holder, failing to assume
// the launcher's own role: STS refused its token, with Code and the
// message Detail, or the host answered none. It holds no token, and does
// not unwrap to STS's error, which is not the integration's role
// refusing.
type HostRefused struct {
	Holder    string
	Role      string
	Code      string
	Detail    string
	Presented *Presented
}

func (g *HostRefused) Error() string {
	return fmt.Sprintf("the launcher's %s could not assume its AWS role %s: %s",
		g.Holder, g.Role, cmp.Or(g.Code, "no token or no answer"))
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
	if a.host != nil {
		// The web identity call is unsigned; the cache renews the session
		// it opens before it expires.
		web := sts.NewFromConfig(cfg, append([]func(*sts.Options){func(o *sts.Options) {
			o.Region = cmp.Or(cfg.Region, defaultRegion)
		}}, a.opts...)...)
		cfg.Credentials = aws.NewCredentialsCache(stscreds.NewWebIdentityRoleProvider(
			web, a.host.RoleARN, hostToken{a.host, &a.hostSeen},
			func(o *stscreds.WebIdentityRoleOptions) { o.RoleSessionName = hostSession }))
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
			f := failed(as, err)
			if as.AssumeWith == wire.RUNTOKEN {
				f.Presented = presented(runToken, "")
			}
			return nil, f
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
		if err := a.identity(ctx, cfg); err != nil {
			return nil, err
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

// identity is nil when the launcher's own identity has credentials: the
// default chain's, ErrNoIdentity without them, or the session its host
// identity opens, *HostRefused when STS refuses it. Both cache
// what they retrieve, so this costs one retrieval per credential
// lifetime.
func (a *Assumer) identity(ctx context.Context, cfg aws.Config) error {
	if cfg.Credentials == nil {
		return ErrNoIdentity
	}
	v, err := cfg.Credentials.Retrieve(ctx)
	var api smithy.APIError
	switch {
	case err != nil && a.host != nil && errors.As(err, &api):
		return &HostRefused{Holder: a.host.Holder, Role: a.host.RoleARN, Code: api.ErrorCode(), Detail: stsDetail(api), Presented: a.hostSeen.Load()}
	case err != nil && a.host != nil:
		return &HostRefused{Holder: a.host.Holder, Role: a.host.RoleARN}
	case err != nil || !v.HasKeys():
		return ErrNoIdentity
	}
	return nil
}

// stsDetail is STS's message for the error it answered, as one line of at
// most detailLimit bytes. STS writes it about the caller, the role and
// the token's claims; it holds no credential.
func stsDetail(api smithy.APIError) string { return oneLine(api.ErrorMessage()) }

// failed is err, the failure of assuming as, as a *Failed: STS's
// AccessDenied with the trust text, another STS error code, no answer, or
// what the worker lacked.
func failed(as wire.RunSpecCloudAssumption, err error) *Failed {
	f := &Failed{Integration: as.Integration, Role: as.RoleArn, Err: err}
	var api smithy.APIError
	var host *HostRefused
	switch {
	case errors.As(err, &host):
		f.Code, f.Reason, f.Detail, f.Presented = host.Code, host.Error()+".", host.Detail, host.Presented
	case errors.As(err, &api) && api.ErrorCode() == accessDenied:
		f.Code, f.Reason, f.Detail = accessDenied, accessDenied+": "+TrustDetail+".", stsDetail(api)
	case errors.As(err, &api):
		f.Code, f.Reason, f.Detail = api.ErrorCode(), "AWS STS failed: "+api.ErrorCode()+".", stsDetail(api)
	case errors.Is(err, ErrNoIdentity), errors.Is(err, ErrNoRunToken), errors.Is(err, errMode),
		errors.Is(err, ErrNoCredentialsIssued), errors.Is(err, errConfig):
		f.Reason = err.Error() + "."
	default:
		f.Reason = "AWS STS failed: no answer."
	}
	return f
}
