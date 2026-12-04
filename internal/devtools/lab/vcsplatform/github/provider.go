package github

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/hosted"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// Provider adds the dedicated App's configuration checks and recovery to
// GitHub's hosted repository scope.
type Provider struct {
	*hosted.Provider
	directory string
	getenv    func(string) string
	hooks     githubapp.Hooks
}

// New binds the provider and its App to this deployment's directory.
func New(directory string, getenv func(string) string) *Provider {
	return &Provider{
		Provider: &hosted.Provider{
			Tunnel:       hosted.NewTunnel(directory, nil),
			Repositories: hosted.GitHubRepos(getenv("LAB_GITHUB_ORGANIZATION"), getenv("LAB_GITHUB_ADMIN_TOKEN")),
		},
		directory: directory, getenv: getenv, hooks: githubapp.NewAppHooks,
	}
}

// Check checks the App attestation and reads the live parked hook before
// the run changes repositories or hooks. Scenarios verify signed delivery.
func (p *Provider) Check(ctx context.Context) error {
	if err := p.Tunnel.Check(ctx); err != nil {
		return fmt.Errorf("check GitHub delivery: %w", err)
	}
	return p.checkApp(ctx)
}

func (p *Provider) checkApp(ctx context.Context) error {
	if err := githubapp.Check(p.getenv); err != nil {
		return fmt.Errorf("check the dedicated App's attestation: %w", err)
	}
	hooks, err := p.hooks(p.getenv(githubapp.EnvAppID), []byte(p.getenv(githubapp.EnvAppKey)))
	if err != nil {
		return fmt.Errorf("configure the App's hook client: %w", err)
	}
	expected, err := githubapp.ParkingConfig(p.getenv(githubapp.EnvParkedURL))
	if err != nil {
		return fmt.Errorf("read the parked App configuration: %w", err)
	}
	current, err := hooks.Get(ctx)
	if err != nil {
		return fmt.Errorf("read the dedicated GitHub App's live hook: %w", err)
	}
	if current != expected {
		return fmt.Errorf("%w: the dedicated GitHub App's live hook differs from its parked configuration", githubapp.ErrHook)
	}
	return nil
}

// Manifest hands the harness the expected App configuration and attestation.
func (p *Provider) Manifest(vcs *deployment.VCSLab) {
	vcs.GitHub = &deployment.GitHubApp{Ready: p.getenv(githubapp.EnvReady), ParkedURL: p.getenv(githubapp.EnvParkedURL)}
}

// RestoreHooks restores any App hook lease a failed scenario left behind.
func (p *Provider) RestoreHooks(ctx context.Context) error {
	if err := githubapp.RestoreAll(ctx, filepath.Join(p.directory, "hooks"), p.hooks,
		p.getenv(githubapp.EnvAppID), []byte(p.getenv(githubapp.EnvAppKey))); err != nil {
		return fmt.Errorf("restore the dedicated App's hooks: %w", err)
	}
	return nil
}
