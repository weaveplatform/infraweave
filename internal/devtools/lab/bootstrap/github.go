package bootstrap

import (
	"bytes"
	"context"
	"crypto/fips140"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"golang.org/x/crypto/nacl/box"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// DefaultRepository is the repository whose environments hold the test
// infrastructure's secrets.
const DefaultRepository = "weaveplatform/infraweave"

// ghTimeout bounds gh auth token.
const ghTimeout = 30 * time.Second

var (
	// ErrGitHub is returned for a GitHub call that fails; it names the
	// call and the status, never a value.
	ErrGitHub = errors.New("GitHub")
	// ErrNoEnvironment is returned for an environment the repository does
	// not have.
	ErrNoEnvironment = errors.New("the repository has no such environment")
)

// Secrets are a repository's environment secrets.
type Secrets interface {
	// Environment returns ErrNoEnvironment when env does not exist.
	Environment(ctx context.Context, env string) error
	// Names lists the names of env's secrets.
	Names(ctx context.Context, env string) ([]string, error)
	// RepositoryNames lists the names of the repository's own secrets.
	RepositoryNames(ctx context.Context) ([]string, error)
	// Put writes value as env's secret name, sealed to the environment's
	// public key, so only GitHub can read it.
	Put(ctx context.Context, env, name, value string) error
	// PutRepository writes value as the repository's own secret name,
	// sealed to the repository's public key.
	PutRepository(ctx context.Context, name, value string) error
}

// Token returns the maintainer's GitHub token from gh auth token, captured
// in memory: never printed, logged or passed on a command line.
func Token(ctx context.Context, r command.Runner, gh string) (string, error) {
	var out bytes.Buffer
	if err := command.Run(ctx, r, command.Spec{
		Path: gh, Args: []string{"auth", "token"}, Stdout: &out, Bound: ghTimeout, Label: "gh auth token",
	}); err != nil {
		return "", fmt.Errorf("%w: %w; sign in with gh auth login", ErrGitHub, err)
	}
	token := strings.TrimSpace(out.String())
	if token == "" {
		return "", fmt.Errorf("%w: gh auth token printed no token; sign in with gh auth login", ErrGitHub)
	}
	return token, nil
}

// NewGitHub returns the Secrets of repository, owner/name, through the
// GitHub API at base, or api.github.com when base is empty, as token.
func NewGitHub(token, repository, base string) (Secrets, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("%w: repository %q is not owner/name", ErrGitHub, repository)
	}
	options := []github.ClientOptionsFunc{github.WithAuthToken(token), github.WithTimeout(30 * time.Second)}
	if base != "" {
		options = append(options, github.WithURLs(&base, &base))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return nil, fmt.Errorf("%w: client: %w", ErrGitHub, err)
	}
	return &gitHub{client: client, owner: owner, repo: name}, nil
}

type gitHub struct {
	client      *github.Client
	owner, repo string
}

// failed names the call and the response's status: a GitHub error's own
// message can quote the request.
func failed(call string, resp *github.Response) error {
	if resp != nil && resp.Response != nil {
		return fmt.Errorf("%w: %s: HTTP %d", ErrGitHub, call, resp.StatusCode)
	}
	return fmt.Errorf("%w: %s: no response", ErrGitHub, call)
}

func (g *gitHub) Environment(ctx context.Context, env string) error {
	_, resp, err := g.client.Repositories.GetEnvironment(ctx, g.owner, g.repo, env)
	if err == nil {
		return nil
	}
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", ErrNoEnvironment, env)
	}
	return failed("read environment "+env, resp)
}

func (g *gitHub) Names(ctx context.Context, env string) ([]string, error) {
	return listNames("list "+env+" secrets", func(opts *github.ListOptions) (*github.Secrets, *github.Response, error) {
		return g.client.Actions.ListEnvSecrets(ctx, g.owner, g.repo, env, opts)
	})
}

func (g *gitHub) RepositoryNames(ctx context.Context) ([]string, error) {
	return listNames("list repository secrets", func(opts *github.ListOptions) (*github.Secrets, *github.Response, error) {
		return g.client.Actions.ListRepoSecrets(ctx, g.owner, g.repo, opts)
	})
}

// listNames pages list and returns the secrets' names; call names the
// listing in an error.
func listNames(call string, list func(*github.ListOptions) (*github.Secrets, *github.Response, error)) ([]string, error) {
	var names []string
	opts := &github.ListOptions{PerPage: 100}
	for {
		page, resp, err := list(opts)
		if err != nil {
			return nil, failed(call, resp)
		}
		for _, s := range page.Secrets {
			names = append(names, s.Name)
		}
		if resp.NextPage == 0 {
			return names, nil
		}
		opts.Page = resp.NextPage
	}
}

func (g *gitHub) Put(ctx context.Context, env, name, value string) error {
	key, resp, err := g.client.Actions.GetEnvPublicKey(ctx, g.owner, g.repo, env)
	if err != nil {
		return failed("read "+env+"'s public key", resp)
	}
	sealed, err := seal(key.GetKey(), value)
	if err != nil {
		return fmt.Errorf("%w: seal %s: %w", ErrGitHub, name, err)
	}
	resp, err = g.client.Actions.CreateOrUpdateEnvSecret(ctx, g.owner, g.repo, env, name, github.SecretRequest{
		KeyID: key.GetKeyID(), EncryptedValue: sealed,
	})
	if err != nil {
		return failed("write "+env+" secret "+name, resp)
	}
	return nil
}

func (g *gitHub) PutRepository(ctx context.Context, name, value string) error {
	key, resp, err := g.client.Actions.GetRepoPublicKey(ctx, g.owner, g.repo)
	if err != nil {
		return failed("read the repository's public key", resp)
	}
	sealed, err := seal(key.GetKey(), value)
	if err != nil {
		return fmt.Errorf("%w: seal %s: %w", ErrGitHub, name, err)
	}
	resp, err = g.client.Actions.CreateOrUpdateRepoSecret(ctx, g.owner, g.repo, name, github.SecretRequest{
		KeyID: key.GetKeyID(), EncryptedValue: sealed,
	})
	if err != nil {
		return failed("write repository secret "+name, resp)
	}
	return nil
}

// errPublicKey is returned for an environment public key that is not a
// base64 Curve25519 key.
var errPublicKey = errors.New("the environment's public key is not a 32-byte base64 key")

// seal encrypts value to the base64 Curve25519 public key as a libsodium
// sealed box, which GitHub requires of a secret. The box is sealed with
// FIPS 140-only enforcement lifted: X25519 is outside the FIPS 140-3
// module, and GitHub accepts no other format. The value reaches GitHub
// over TLS, which stays enforced.
func seal(publicKey, value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(raw) != 32 {
		return "", errPublicKey
	}
	var recipient [32]byte
	copy(recipient[:], raw)
	var sealed []byte
	fips140.WithoutEnforcement(func() {
		sealed, err = box.SealAnonymous(nil, []byte(value), &recipient, rand.Reader)
	})
	if err != nil {
		return "", fmt.Errorf("seal: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}
