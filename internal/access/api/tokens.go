package api

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// The worker protocol's audiences: a worker session token's and a run
// token's. Neither is the API's, so the API treats both as no credential.
//
// ref: decision 0006 § "Token kinds"
const (
	WorkerAudience = "infraweave-worker"
	RunnerAudience = "infraweave-runner"
)

// ErrInvalidToken is every token Tokens refuses, whichever part failed.
var ErrInvalidToken = errors.New("invalid token")

// Token is a minted bearer token and when it expires. WorkerSerial is positive
// only for worker sessions and remains unchanged on renewal.
type Token struct {
	Raw          string
	Expires      time.Time
	WorkerSerial int64
}

// Bearer is what a verified worker session token or run token names:
// the worker or the run, and when the token expires. WorkerSerial is the signed
// worker-only certificate generation; runner bearers leave it zero.
type Bearer struct {
	ID           kernel.ULID
	Expires      time.Time
	WorkerSerial int64
}

type bearerKey struct{}

// WithBearer is ctx carrying b, the worker session token the worker API's
// authenticator verified, which the worker API's handlers read with
// BearerFrom.
func WithBearer(ctx context.Context, b Bearer) context.Context {
	return context.WithValue(ctx, bearerKey{}, b)
}

// BearerFrom is the bearer WithBearer put on ctx, and whether there is
// one.
func BearerFrom(ctx context.Context) (Bearer, bool) {
	b, ok := ctx.Value(bearerKey{}).(Bearer)
	return b, ok
}

// InRunRequest names the run an in-run API token acts for: its account,
// the run, and the slug of its stack or module, which with the run's ULID
// makes the token's sub.
type InRunRequest struct {
	Account kernel.AccountID
	Run     kernel.ULID
	Slug    string
}

// The callerType of a federation token: a stack's run, or a module's test
// run.
const (
	FederationStack  = "stack"
	FederationModule = "module"
)

// FederationRequest names the run an OIDC federation token is minted for:
// its account, the run, its type, its caller, FederationStack or
// FederationModule, by slug, the caller's space, whose ancestry the
// access domain reads, the state whose handover starts the phase, and
// whether the stack deploys automatically, which with the type and the
// state pick the token's scope. A stack's run also carries the stack's
// OIDC audiences, which the token's aud lists after the account's, and
// its labels, whose feature:aws_oidc_session_tagging puts AWS session
// tags in the token; a module's test run carries neither.
type FederationRequest struct {
	Account    kernel.AccountID
	Run        kernel.ULID
	RunType    kernel.RunType
	CallerType string
	Caller     string
	Space      kernel.ULID
	Phase      kernel.RunState
	Autodeploy bool
	Audiences  []string
	Labels     []string
}

// FederationTrustRequest names the runs a relying party trusts ahead of
// them: the account, the caller, FederationStack or FederationModule, by
// slug, the caller's space, and the run type and scope, "read" or
// "write", of the runs.
type FederationTrustRequest struct {
	Account    kernel.AccountID
	CallerType string
	Caller     string
	Space      kernel.ULID
	RunType    kernel.RunType
	Scope      string
}

// FederationTrust is what an OIDC federation token of the runs a
// FederationTrustRequest names carries, which a relying party matches
// exactly: its iss, the account's audience, which every such token's aud
// holds, and its sub.
type FederationTrust struct {
	Issuer, Audience, Subject string
}

// ErrRunSubject reports an account whose subject template names {runId},
// so no subject is known before its run exists.
var ErrRunSubject = errors.New("the account's OIDC subject template names each run's ID")

// FederationTrusts renders the claims a relying party trusts the OIDC
// federation tokens of a caller's runs by, as the token those runs
// receive renders them. A template that names {runId} is ErrRunSubject.
type FederationTrusts interface {
	FederationTrust(ctx context.Context, r FederationTrustRequest) (FederationTrust, error)
}

// PlatformAssertions signs the server's own client assertion for an
// audience a foreign cloud's relying party names: the platform's
// federation issuer, a subject no run's token holds, and a lifetime of
// minutes, signed by the active federation key. A server with no
// foreign identity of its own signs in with it where that party trusts
// the platform's issuer.
//
// ref: decision 0006 § "The server's identity across clouds"
type PlatformAssertions interface {
	PlatformAssertion(ctx context.Context, audience string) (Token, error)
}

// Tokens mints and verifies the tokens the worker protocol hands out. A
// worker session token names a worker and positive certificate serial, and lives
// auth.tokens.worker.ttl; a
// run token names a run and lives auth.tokens.run.ttl, and its holder is
// accepted only while the caller finds the run in a worker state. An
// in-run API token is an API token of a session with actor kind run,
// living auth.tokens.run_api.ttl, which authenticates only while
// Runs.RunAccess finds its run live. An OIDC federation token is signed
// by the active federation key, lives auth.tokens.federation.ttl and has
// no session row: nothing stores it, and only its expiry bounds it.
//
// ref: decision 0006 § "Token kinds", § "In-run API token", § "OIDC federation token"
type Tokens interface {
	WorkerToken(ctx context.Context, worker kernel.ULID, serial int64) (Token, error)
	// VerifyWorker is the worker a worker session token names; any other
	// token is ErrInvalidToken.
	VerifyWorker(ctx context.Context, raw string) (Bearer, error)
	RunToken(ctx context.Context, run kernel.ULID) (Token, error)
	// VerifyRun is the run a run token names; any other token is
	// ErrInvalidToken.
	VerifyRun(ctx context.Context, raw string) (Bearer, error)
	InRunToken(ctx context.Context, r InRunRequest) (Token, error)
	// FederationToken is an OIDC federation token for r's run. A parse
	// run, which gets none, and an incomplete request are refused, as is
	// a space the account lacks.
	FederationToken(ctx context.Context, r FederationRequest) (Token, error)
	// RunTokenKeys are what verifies a run token apart from the server.
	RunTokenKeys(ctx context.Context) (RunTokenKeys, error)
}

// RunTokenKeys are what verifies a run token apart from the server that
// issued it: the iss and the one aud its claims name, and the public half
// of each signing key that may have signed it.
//
// ref: decision 0006 § "Signing keys"
type RunTokenKeys struct {
	Issuer   string
	Audience string
	Keys     []RunTokenKey
}

// RunTokenKey is the public half of an ES256 signing key on P-256: its
// kid, and its point's coordinates, each base64url without padding as an
// RFC 7517 JSON Web Key carries them.
type RunTokenKey struct {
	ID string
	X  string
	Y  string
}

// RunAccess is what authenticating an in-run API token needs of its run:
// its stack, the space the stack lives in, and whether the run is in a
// state whose token authenticates.
type RunAccess struct {
	Stack kernel.ULID
	Space kernel.ULID
	Live  bool
}

// Runs is the back edge an in-run API token's authentication reads its
// run through, which the runs domain implements. RunAccess answers
// ErrNoSubject for a run acct does not have.
//
// ref: decision 0006 § "In-run API token"
type Runs interface {
	RunAccess(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (RunAccess, error)
}
