package module_test

import (
	"context"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// integrations answers Bindable with err for every integration but ok,
// which it binds.
type integrations struct {
	registryapi.ModuleIntegrations

	ok  kernel.ULID
	err error
}

func (i integrations) Bindable(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _ string, id kernel.ULID) error {
	if id == i.ok {
		return nil
	}
	return i.err
}

// sources answers Check with head, or err, and records each source it
// was asked to check; Resolve answers commit, or err.
type sources struct {
	registryapi.ModuleSources

	head    string
	err     error
	checked []registryapi.ModuleSource
	commit  registryapi.Commit
}

func (s *sources) Check(_ context.Context, _ kernel.AccountID, src registryapi.ModuleSource, _ string) (string, error) {
	s.checked = append(s.checked, src)
	return s.head, s.err
}

func (s *sources) Resolve(context.Context, kernel.AccountID, kernel.ULID, string) (registryapi.Commit, error) {
	return s.commit, s.err
}

// pointedAt reports whether err is a *kernel.Invalid refusing pointer.
func pointedAt(err error, pointer string) bool {
	inv, ok := errors.AsType[*kernel.Invalid](err)
	return ok && len(inv.Errors) == 1 && inv.Errors[0].Pointer == pointer
}

// TestUnitModuleBindsOnlyAnIntegrationItReaches checks that a create
// naming an integration binds it only when the vcs domain answers that
// the module's space reaches it, refuses it at /vcsIntegrationId when
// it is no ID, no vcs domain is bound or the vcs domain refuses it, and
// fails with the vcs domain's failed read.
func TestUnitModuleBindsOnlyAnIntegrationItReaches(t *testing.T) {
	t.Parallel()
	ok := kernel.NewULID()
	other := kernel.NewULID().String()
	for name, c := range map[string]struct {
		named string
		bind  *integrations
		want  func(error) bool
	}{
		"not an ID":   {named: "nope", bind: &integrations{ok: ok}, want: func(err error) bool { return pointedAt(err, "/vcsIntegrationId") }},
		"no vcs":      {named: ok.String(), want: func(err error) bool { return pointedAt(err, "/vcsIntegrationId") }},
		"unreachable": {named: other, bind: &integrations{ok: ok, err: registryapi.ErrNoIntegration}, want: func(err error) bool { return pointedAt(err, "/vcsIntegrationId") }},
		"down":        {named: other, bind: &integrations{ok: ok, err: errDown}, want: func(err error) bool { return errors.Is(err, errDown) }},
	} {
		f := newFixture(t)
		if c.bind != nil {
			f.svc.BindIntegrations(c.bind)
		}
		_, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
			Provider: "GITLAB", Repository: "terraform-aws-vpc", VCSIntegration: &c.named,
			Settings: module.Settings{Branch: "main", Space: "team"},
		})
		if !c.want(err) || len(f.store.rows) != 0 {
			t.Errorf("Create naming the integration (%s) = %v", name, err)
		}
	}
	f := newFixture(t)
	f.svc.BindIntegrations(integrations{ok: ok})
	named := ok.String()
	m, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
		Provider: "GITLAB", Repository: "terraform-aws-vpc", VCSIntegration: &named,
		Settings: module.Settings{Branch: "main", Space: "team"},
	})
	if err != nil || m.VCSIntegration == nil || *m.VCSIntegration != ok {
		t.Errorf("Create naming a reachable integration = %+v, %v", m.VCSIntegration, err)
	}
}

// TestUnitModuleCreateTracksItsBranchHead checks that a create resolves
// its branch on the source it is written with and tracks the head, and
// that a branch the repository lacks is refused at /updateInput/branch,
// and a provider that fails fails the create, each writing nothing.
func TestUnitModuleCreateTracksItsBranchHead(t *testing.T) {
	t.Parallel()
	url, root := "https://git.example/terraform-aws-vpc.git", "net"
	in := module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc", RepositoryURL: &url,
		Settings: module.Settings{Branch: "main", Space: "team", ProjectRoot: &root},
	}
	f := newFixture(t)
	src := &sources{head: "c0ffee"}
	f.svc.BindSources(src)
	m, err := f.svc.Create(t.Context(), f.p, in)
	if err != nil || m.TrackedCommit == nil || *m.TrackedCommit != "c0ffee" {
		t.Fatalf("Create = %+v, %v", m.TrackedCommit, err)
	}
	want := registryapi.ModuleSource{
		Provider: "GIT", Repository: "terraform-aws-vpc", URL: url, Branch: "main", ProjectRoot: root, Space: f.team,
	}
	if len(src.checked) != 1 || src.checked[0] != want {
		t.Errorf("Check was asked of %+v, want %+v", src.checked, want)
	}
	for name, c := range map[string]struct {
		err  error
		want func(error) bool
	}{
		"no branch": {err: registryapi.ErrRefNotFound, want: func(err error) bool {
			inv, ok := errors.AsType[*kernel.Invalid](err)
			return pointedAt(err, "/updateInput/branch") && ok &&
				inv.Detail == `The module's repository has no branch "main".`
		}},
		"down": {err: errDown, want: func(err error) bool { return errors.Is(err, errDown) }},
	} {
		f := newFixture(t)
		f.svc.BindSources(&sources{err: c.err})
		if _, err := f.svc.Create(t.Context(), f.p, in); !c.want(err) || len(f.store.rows) != 0 {
			t.Errorf("Create with %s = %v", name, err)
		}
	}
}

// racing is a store whose module's branch moves to dev just before the
// first write reads it, as a write that commits between an update's
// check and its transaction moves it.
type racing struct {
	*store

	raced bool
}

func (r *racing) BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock port.Lock) (port.Module, error) {
	if lock == port.Update && !r.raced {
		r.raced = true
		m := r.rows[slug]
		m.Branch = "dev"
		r.rows[slug] = m
	}
	return r.store.BySlug(ctx, acct, slug, lock)
}

// TestUnitModuleUpdateChecksABranchItChanges checks that an update that
// keeps the branch resolves nothing, that one that changes it tracks the
// new head and attaches a detached module again, that a branch the
// repository lacks is refused at /branch, leaving the module, and that a
// move or an integration the caller may not bind is refused before the
// provider is called. An update whose module's branch moved after its
// check is stale.
func TestUnitModuleUpdateChecksABranchItChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, "vpc", false)
	src := &sources{head: "beef"}
	f.svc.BindSources(src)
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("team", "")); err != nil || len(src.checked) != 0 {
		t.Fatalf("an update keeping the branch = %v, checked %d", err, len(src.checked))
	}
	row := f.store.rows["terraform-aws-vpc"]
	row.VCSDetached = true
	f.store.rows["terraform-aws-vpc"] = row
	in := update("team", "")
	in.Settings.Branch = "release"
	m, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, in)
	if err != nil || m.TrackedCommit == nil || *m.TrackedCommit != "beef" || m.VCSDetached || len(src.checked) != 1 {
		t.Fatalf("an update to release = %+v, %v, checked %d", m, err, len(src.checked))
	}

	in.Settings.Branch = "no-such-branch"
	src.err = registryapi.ErrRefNotFound
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, in); !pointedAt(err, "/branch") ||
		f.store.rows["terraform-aws-vpc"].Branch != "release" {
		t.Errorf("an update to a branch the repository lacks = %v", err)
	}
	if _, err := f.svc.Update(t.Context(), f.p, "absent", kernel.Expect{}, in); !isMissingModule(err) {
		t.Errorf("an update of no module = %v", err)
	}

	src.checked = nil
	other := kernel.NewULID().String()
	named := in
	named.VCSIntegration = &other
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, named); !pointedAt(err, "/vcsIntegrationId") {
		t.Errorf("an update naming an integration it may not bind = %v", err)
	}
	f.access.deny[accessapi.ActionStackUpdate] = true
	f.access.deny[accessapi.ActionStackManage] = true
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("root", "")); err == nil {
		t.Error("a move the caller may not make was accepted")
	}
	moved := in
	moved.Settings.Space = "root"
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, moved); err == nil || len(src.checked) != 0 {
		t.Errorf("a refused move to a new branch = %v, checked %d", err, len(src.checked))
	}
	f.access.fail["Find"] = true
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, in); !errors.Is(err, errDown) {
		t.Errorf("an update whose space cannot be read = %v", err)
	}

	f = newFixture(t)
	f.create(t, "vpc", false)
	f.store.fail["BySlug"] = true
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("team", "")); !errors.Is(err, errDown) {
		t.Errorf("an update whose module cannot be read = %v", err)
	}

	f = newFixture(t)
	f.create(t, "vpc", false)
	r := &racing{store: f.store}
	f.deps.Store = r
	raced := module.New(f.deps)
	if _, err := raced.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("team", "")); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("an update whose branch moved after its check = %v", err)
	}
}

// TestUnitModuleResolvesThroughItsSources checks that a module's ref is
// resolved through the bound sources, and is unavailable while none is.
func TestUnitModuleResolvesThroughItsSources(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.create(t, "vpc", false)
	if _, err := f.svc.Resolve(t.Context(), f.p.AccountID, m.ID, "main"); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Resolve with no sources = %v", err)
	}
	f.svc.BindSources(&sources{commit: registryapi.Commit{Hash: "c0ffee"}})
	if c, err := f.svc.Resolve(t.Context(), f.p.AccountID, m.ID, "main"); err != nil || c.Hash != "c0ffee" {
		t.Errorf("Resolve = %+v, %v", c, err)
	}
}
