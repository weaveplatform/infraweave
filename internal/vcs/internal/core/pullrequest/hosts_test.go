package pullrequest

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// hostBindings binds GITLAB to host, counting its reads, and nothing else.
type hostBindings struct {
	Integrations
	host  string
	reads int
	err   error
	// provider is the integration's, as it is stored.
	provider string
}

func (b *hostBindings) Binding(_ context.Context, _ kernel.AccountID, provider string, _ *kernel.ULID) (port.Integration, bool, error) {
	b.reads++
	if provider != "GITLAB" {
		return port.Integration{}, false, b.err
	}
	return port.Integration{Provider: b.provider, Settings: port.Settings{UserFacingHost: b.host}}, true, b.err
}

// TestUnitWebHosts checks that stacks on one integration read it once and
// answer its web host, that a raw Git stack, a detached one and a detached
// module answer none, and that a failed read fails.
func TestUnitWebHosts(t *testing.T) {
	t.Parallel()
	const host = "https://gitlab.example.com"
	acct, integration := kernel.NewAccountID(), kernel.NewULID()
	stack := func(provider string, detached bool) stacksapi.Settings {
		return stacksapi.Settings{
			Stack: stacksapi.Stack{ID: kernel.NewULID()}, Provider: provider, VCSIntegration: &integration, VCSDetached: detached,
		}
	}
	a, b, raw, detached := stack("GITLAB", false), stack("GITLAB", false), stack("GIT", false), stack("GITLAB", true)
	bound := &hostBindings{host: host}
	module, unbound, failing := kernel.NewULID(), kernel.NewULID(), errors.New("unavailable")
	sources := moduleSources{sources: map[kernel.ULID]registryapi.ModuleSource{
		module: {Provider: "GITLAB", Integration: &integration}, unbound: {Provider: "GITLAB", Detached: true},
	}}
	s := New(Deps{Integrations: bound, Modules: sources})
	got, err := s.WebHosts(t.Context(), acct, []stacksapi.Settings{a, b, raw, detached})
	if err != nil || !maps.Equal(got, map[kernel.ULID]string{a.ID: host, b.ID: host}) || bound.reads != 2 {
		t.Errorf("hosts = %v, %v after %d reads", got, err, bound.reads)
	}
	for id, want := range map[kernel.ULID]string{module: host, unbound: "", kernel.NewULID(): ""} {
		if got, err := s.Modules().WebHost(t.Context(), acct, registryapi.Module{ID: id}); err != nil || got != want {
			t.Errorf("a module's host = %q, %v; want %q", got, err, want)
		}
	}

	bound.err = failing
	if _, err := s.WebHosts(t.Context(), acct, []stacksapi.Settings{a}); !errors.Is(err, failing) {
		t.Errorf("a failed binding = %v", err)
	}
	sources.err = failing
	if _, err := New(Deps{Modules: sources}).Modules().WebHost(t.Context(), acct, registryapi.Module{ID: module}); !errors.Is(err, failing) {
		t.Errorf("a failed source = %v", err)
	}
	if _, err := New(Deps{}).Modules().WebHost(t.Context(), acct, registryapi.Module{ID: module}); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("no registry = %v", err)
	}
}

// TestUnitWebHostsPublic checks that an integration with a provider's
// public service answers its web host, never GitHub's API host.
//
// ref: Spacelift as observed, 2026-12-24
func TestUnitWebHostsPublic(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ provider, host, want string }{
		{"GITHUB_ENTERPRISE", "", "https://github.com"},
		{"GITHUB_ENTERPRISE", "https://api.github.com", "https://github.com"},
		{"GITHUB_ENTERPRISE", "https://github.example.com", "https://github.example.com"},
		{"GITLAB", "", "https://gitlab.com"},
		{"BITBUCKET_CLOUD", "", "https://bitbucket.org"},
	} {
		s := New(Deps{Integrations: &hostBindings{provider: c.provider, host: c.host}})
		id := kernel.NewULID()
		got, err := s.WebHosts(t.Context(), kernel.NewAccountID(), []stacksapi.Settings{{Stack: stacksapi.Stack{ID: id}, Provider: "GITLAB"}})
		if err != nil || got[id] != c.want {
			t.Errorf("%s at %q = %q, %v; want %q", c.provider, c.host, got[id], err, c.want)
		}
	}
}
