package assembly

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/vcs/gitlabfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// moduleBook answers Source with each module's source, by its ID.
type moduleBook struct {
	registryapi.Modules
	sources map[kernel.ULID]registryapi.ModuleSource
}

func (m moduleBook) Source(_ context.Context, _ kernel.AccountID, id kernel.ULID) (registryapi.ModuleSource, error) {
	src, ok := m.sources[id]
	if !ok {
		return registryapi.ModuleSource{}, registryapi.ErrNotFound
	}
	return src, nil
}

// gitlabHost is a GitLab fake serving acme/terraform-aws-vpc to the user
// dev, a maintainer, with dev's token.
type gitlabHost struct {
	fake  *gitlabfake.Fake
	srv   *gitlabfake.Server
	token string
	repo  *gitlabfake.Repo
}

func newGitLabHost(t *testing.T) gitlabHost {
	t.Helper()
	gl := gitlabfake.New()
	srv := gl.Start()
	t.Cleanup(srv.Close)
	token := gl.AddToken("dev", "api")
	gl.AddMember("acme", "terraform-aws-vpc", "dev", gitlabfake.Maintainer)
	return gitlabHost{fake: gl, srv: srv, token: token, repo: gl.Repo("acme", "terraform-aws-vpc")}
}

// defaultIntegration keeps a default GitLab integration of the world's
// account on h, in its top space, and answers its ID.
func (w *world) defaultIntegration(h gitlabHost) kernel.ULID {
	w.t.Helper()
	return w.keepDefault(integration.GitLab, port.Settings{APIHost: h.srv.URL}, h.token)
}

// keepDefault keeps the default integration of provider of the world's
// account, in its top space, with token as its credential, and answers
// its ID.
func (w *world) keepDefault(provider string, set port.Settings, token string) kernel.ULID {
	w.t.Helper()
	id := kernel.NewULID()
	if err := w.store.Create(w.t.Context(), integration.Integration{
		Account: w.acct, ID: id, Provider: provider, Slug: "i-" + id.String(),
		Name: provider + " " + id.String(), Space: w.acct.ULID, IsDefault: true, Labels: []string{},
		Settings: set, Checks: integration.Checks{Mode: "INDIVIDUAL"},
	}, integration.Secrets{Credential: []byte(token), WebhookSecret: []byte("hook")}); err != nil {
		w.t.Fatal(err)
	}
	return id
}

// TestAccModuleSourcesResolve resolves a branch, a tag and a missing ref
// of a module's repository with the default integration read at each
// call, checks a branch of a source no module holds yet, and refuses a
// detached module. A module binds no integration of another provider,
// and its provider's default is available.
//
// ref: decision 0012 § "Integrations, the default and spaces"
func TestAccModuleSourcesResolve(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	first, second := newGitLabHost(t), newGitLabHost(t)
	var c0, c1 string
	for _, h := range []gitlabHost{first, second} {
		c0 = h.repo.Commit("main", "first", map[string]string{"main.tf": "terraform {}\n"})
		h.repo.Tag("v1.0.0", c0, "v1.0.0")
		c1 = h.repo.Commit("main", "second", map[string]string{"main.tf": "# changed\n"})
		w.cas = append(w.cas, h.srv.CA)
	}
	module, detached := kernel.NewULID(), kernel.NewULID()
	src := registryapi.ModuleSource{
		Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
		Branch: "main", Space: w.acct.ULID,
	}
	gone := src
	gone.Detached = true
	modules := moduleBook{sources: map[kernel.ULID]registryapi.ModuleSource{
		module: src, detached: gone,
	}}
	old := w.defaultIntegration(first)
	w.modules = modules
	w.start("")
	sources := w.domain.ModuleSources()

	for ref, want := range map[string]string{"main": c1, "v1.0.0": c0} {
		got, err := sources.Resolve(ctx, w.acct, module, ref)
		if err != nil || got.Hash != want {
			t.Errorf("Resolve(%s) = %+v, %v, want %s", ref, got, err, want)
		}
	}
	if _, err := sources.Resolve(ctx, w.acct, module, "absent"); !errors.Is(err, registryapi.ErrRefNotFound) {
		t.Errorf("Resolve(absent) = %v, want ErrRefNotFound", err)
	}
	if head, err := sources.Check(ctx, w.acct, src, "main"); err != nil || head != c1 {
		t.Errorf("Check(main) of a source no module holds = %s, %v, want %s", head, err, c1)
	}
	if _, err := sources.Check(ctx, w.acct, src, "absent"); !errors.Is(err, registryapi.ErrRefNotFound) {
		t.Errorf("Check(absent) = %v, want ErrRefNotFound", err)
	}
	if _, err := sources.Check(ctx, w.acct, gone, "main"); err == nil {
		t.Error("Check of a detached source answered a head")
	}

	if err := w.store.Delete(ctx, w.acct, old); err != nil {
		t.Fatal(err)
	}
	current := w.defaultIntegration(second)
	bind := w.domain.ModuleIntegrations()
	if err := bind.Bindable(ctx, w.acct, w.acct.ULID, integration.GitHub, current); !errors.Is(err, registryapi.ErrNoIntegration) {
		t.Errorf("Bindable(the GitLab default, as GitHub) = %v, want ErrNoIntegration", err)
	}
	if ok, err := bind.DefaultAvailable(ctx, w.acct, integration.GitLab); err != nil || !ok {
		t.Errorf("DefaultAvailable(GitLab) = %t, %v", ok, err)
	}
	reads := second.fake.SourceReads()
	before := first.fake.SourceReads()
	if got, err := sources.Resolve(ctx, w.acct, module, "main"); err != nil || got.Hash != c1 {
		t.Errorf("Resolve(main) through the new default = %+v, %v", got, err)
	}
	if second.fake.SourceReads() == reads || first.fake.SourceReads() != before {
		t.Errorf("the new default's host read %d times and the old one's %d, want the new one alone",
			second.fake.SourceReads()-reads, first.fake.SourceReads()-before)
	}

	_, err := sources.Resolve(ctx, w.acct, detached, "main")
	if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("Resolve of a detached module = %v, want a *kernel.Invalid", err)
	}
}

// TestAccModuleSourcesFile reads one file of a module's repository at a
// commit, a path the commit lacks, and a file over the 1 MiB a read
// returns.
func TestAccModuleSourcesFile(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	h := newGitLabHost(t)
	config := "version: 1\n"
	c1 := h.repo.Commit("main", "first", map[string]string{
		".infraweave/config.yml": config,
		"large.bin":              strings.Repeat("x", port.MaxFileSize+1),
	})
	w.cas = append(w.cas, h.srv.CA)
	module := kernel.NewULID()
	w.modules = moduleBook{sources: map[kernel.ULID]registryapi.ModuleSource{module: {
		Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
		Branch: "main", Space: w.acct.ULID,
	}}}
	w.defaultIntegration(h)
	w.start("")
	sources := w.domain.ModuleSources()

	got, ok, err := sources.File(ctx, w.acct, module, c1, ".infraweave/config.yml")
	if err != nil || !ok || string(got) != config {
		t.Errorf("File(.infraweave/config.yml) = %q, %t, %v", got, ok, err)
	}
	got, ok, err = sources.File(ctx, w.acct, module, c1, "absent.tf")
	if err != nil || ok || got != nil {
		t.Errorf("File(absent.tf) = %q, %t, %v, want nil, false, nil", got, ok, err)
	}
	if _, _, err := sources.File(ctx, w.acct, module, c1, "large.bin"); !errors.Is(err, registryapi.ErrTooLarge) {
		t.Errorf("File(large.bin) = %v, want ErrTooLarge", err)
	}
}
