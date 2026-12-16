package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v93/github"
)

type appClient struct {
	client   *github.Client
	identity string
}

func (c *appClient) Identity() string { return c.identity }

// NewAppHooks reaches only the dedicated GitHub App's hook configuration with
// its App JWT. This verification client does not expand product purpose routes.
func NewAppHooks(appID string, privateKey []byte) (AppHooks, error) {
	return NewAppHooksAt(appID, privateKey, "")
}

// NewAppHooksAt is NewAppHooks reaching the GitHub API at base, a URL
// ending in a slash, or at api.github.com when base is empty.
func NewAppHooksAt(appID string, privateKey []byte, base string) (AppHooks, error) {
	key, err := DeriveAppKey(appID, privateKey)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(appID, 10, 64)
	if err != nil || id <= 0 {
		return nil, ErrAppKey
	}
	transport, err := ghinstallation.NewAppsTransport(http.DefaultTransport, id, privateKey)
	if err != nil {
		return nil, ErrAppKey
	}
	options := []github.ClientOptionsFunc{github.WithHTTPClient(&http.Client{Transport: transport, Timeout: 30 * time.Second})}
	if base != "" {
		options = append(options, github.WithURLs(&base, &base))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return nil, ErrAppKey
	}
	return &appClient{client: client, identity: key.Readiness}, nil
}

func (c *appClient) Get(ctx context.Context) (HookConfig, error) {
	v, _, err := c.client.Apps.GetHookConfig(ctx)
	if err != nil || v == nil || v.URL == nil || v.ContentType == nil || v.InsecureSSL == nil {
		return HookConfig{}, fmt.Errorf("%w: read App hook", ErrHook)
	}
	return HookConfig{URL: v.GetURL(), ContentType: v.GetContentType(), InsecureSSL: v.GetInsecureSSL()}, nil
}

func (c *appClient) Patch(ctx context.Context, config HookConfig) error {
	// Deliberately construct a fresh request. A GET secret is masked, and
	// copying it would replace the established secret with that mask.
	_, _, err := c.client.Apps.UpdateHookConfig(ctx, github.HookConfig{
		URL: &config.URL, ContentType: &config.ContentType, InsecureSSL: &config.InsecureSSL,
	})
	if err != nil {
		return fmt.Errorf("%w: update App hook", ErrHook)
	}
	return nil
}

// Installations reads where an App is installed, authenticated as the App.
type Installations interface {
	// Installation reports whether the App is installed on organization
	// and, when it is, its repository selection: all or selected.
	Installation(ctx context.Context, organization string) (found bool, repositorySelection string, err error)
}

var _ Installations = (*appClient)(nil)

// ErrInstallation is returned when an App's installation cannot be read.
var ErrInstallation = errors.New("the GitHub App's installation could not be read")

// Installation reads GET /orgs/<organization>/installation: 200 is
// installed, with its repository selection, and 404 is not installed.
func (c *appClient) Installation(ctx context.Context, organization string) (bool, string, error) {
	inst, resp, err := c.client.Apps.GetOrganizationInstallation(ctx, organization)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return false, "", nil
	}
	if err != nil || inst == nil {
		return false, "", fmt.Errorf("%w: read the organization's installation", ErrInstallation)
	}
	return true, inst.GetRepositorySelection(), nil
}
