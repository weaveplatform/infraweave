package source

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// sourced is a module whose source is src, or err.
type sourced struct {
	registryapi.Modules
	src registryapi.ModuleSource
	err error
}

func (s sourced) Source(context.Context, kernel.AccountID, kernel.ULID) (registryapi.ModuleSource, error) {
	return s.src, s.err
}

// refused is a fetcher that fetches nothing.
type refused struct{ err error }

func (f refused) Fetch(context.Context, port.Fetch) (port.Tree, error) { return nil, f.err }

// moduleSource is a provider that answers ResolveRef and ReadFile with
// err.
type moduleSource struct {
	source
	data []byte
}

func (s moduleSource) ReadFile(context.Context, port.Repository, string, string) ([]byte, error) {
	return s.data, s.err
}

// TestUnitModuleSourceFailures checks that every read of a module's
// repository fails with what stops it: the module, its provider, its
// integration or the repository's identity unread, a detached module and
// a provider with no source refused as invalid, and a provider's refusal
// as the registry names it.
func TestUnitModuleSourceFailures(t *testing.T) {
	invalid := func(err error) bool { _, ok := errors.AsType[*kernel.Invalid](err); return ok }
	is := func(want error) func(error) bool { return func(err error) bool { return errors.Is(err, want) } }
	for name, tc := range map[string]struct {
		setup func(m *Modules, ms *sourced, src *moduleSource)
		want  func(error) bool
		// provided is a failure only the provider's answer meets, which a
		// fetch of the tree does not ask for.
		provided bool
	}{
		"the module is unread": {setup: func(_ *Modules, ms *sourced, _ *moduleSource) { ms.err = errOffline }, want: is(errOffline)},
		"the provider has no source": {setup: func(_ *Modules, ms *sourced, _ *moduleSource) {
			ms.src.Provider = "UNKNOWN"
		}, want: invalid},
		"the module is detached": {setup: func(_ *Modules, ms *sourced, _ *moduleSource) { ms.src.Detached = true }, want: invalid},
		"the integration is unread": {setup: func(m *Modules, _ *sourced, _ *moduleSource) {
			m.integrations = integrations{err: errOffline}
		}, want: is(errOffline)},
		"the repository is another's": {setup: func(m *Modules, _ *sourced, _ *moduleSource) {
			m.integrations, m.identities = integrations{found: true}, &identityGuard{err: errOffline}
		}, want: is(errOffline)},
		"the provider needs an integration": {setup: func(_ *Modules, _ *sourced, src *moduleSource) {
			src.err = port.ErrNoIntegration
		}, want: invalid, provided: true},
		"the provider refuses the URL": {setup: func(_ *Modules, _ *sourced, src *moduleSource) {
			src.err = port.ErrRepositoryURL
		}, want: invalid, provided: true},
		"the provider is offline": {setup: func(_ *Modules, _ *sourced, src *moduleSource) { src.err = errOffline }, want: is(errOffline), provided: true},
	} {
		t.Run(name, func(t *testing.T) {
			var repo port.Repository
			ms := &sourced{src: registryapi.ModuleSource{Provider: "GITLAB", Namespace: "acme", Repository: "vpc"}}
			src := &moduleSource{source: source{repo: &repo}}
			m := Modules{Service: newService(nil, nil)}
			tc.setup(&m, ms, src)
			m.Modules, m.providers = ms, map[string]port.Source{"GITLAB": src}
			ctx, acct, id := t.Context(), kernel.NewAccountID(), kernel.NewULID()
			calls := map[string]error{}
			_, calls["Resolve"] = m.Resolve(ctx, acct, id, "main")
			_, _, calls["File"] = m.File(ctx, acct, id, "sha", "main.tf")
			if ms.err == nil {
				_, calls["Check"] = m.Check(ctx, acct, ms.src, "main")
			}
			if !tc.provided {
				_, calls["Tree"] = m.Tree(ctx, acct, id, "sha", "", 1)
				_, calls["ModuleRuns.Source"] = ModuleRuns{m}.Source(ctx, acct, id, kernel.NewULID(), runsapi.SourceRequest{})
			}
			for call, err := range calls {
				if !tc.want(err) {
					t.Errorf("%s = %v", call, err)
				}
			}
		})
	}
}

// TestUnitModuleTreeAndFileBounds checks that a file or a tree over its
// bound is registryapi.ErrTooLarge, a commit the repository lacks is
// registryapi.ErrRefNotFound, a missing file is no error, and that a
// fetch whose integration gives no credential, and a run's source with
// nothing to build archives, fail.
func TestUnitModuleTreeAndFileBounds(t *testing.T) {
	var repo port.Repository
	ctx, acct, id := t.Context(), kernel.NewAccountID(), kernel.NewULID()
	src := &moduleSource{source: source{repo: &repo}}
	m := Modules{Service: newService(nil, map[string]port.Source{"GITLAB": src}), Modules: sourced{src: registryapi.ModuleSource{Provider: "GITLAB"}}}
	src.data = make([]byte, registryapi.MaxFileSize+1)
	if _, _, err := m.File(ctx, acct, id, "sha", "main.tf"); !errors.Is(err, registryapi.ErrTooLarge) {
		t.Errorf("a file over the limit = %v", err)
	}
	src.err = port.ErrNotFound
	if _, found, err := m.File(ctx, acct, id, "sha", "main.tf"); err != nil || found {
		t.Errorf("a missing file = %t, %v", found, err)
	}
	for from, want := range map[error]error{
		port.ErrTooLarge: registryapi.ErrTooLarge, port.ErrNotFound: registryapi.ErrRefNotFound, errOffline: errOffline,
	} {
		m.fetcher = refused{from}
		if _, err := m.Tree(ctx, acct, id, "sha", "", 1); !errors.Is(err, want) {
			t.Errorf("a tree the fetch answers %v for = %v, want %v", from, err, want)
		}
	}
	if _, err := (ModuleRuns{m}).Source(ctx, acct, id, kernel.NewULID(), runsapi.SourceRequest{}); !errors.Is(err, errNoArchiver) {
		t.Errorf("a run's source with no archiver = %v", err)
	}
	m.integrations = integrations{found: true}
	if _, err := m.Tree(ctx, acct, id, "sha", "", 1); !errors.Is(err, ErrNoCredential) {
		t.Errorf("a tree whose integration gives no credential = %v", err)
	}
}
