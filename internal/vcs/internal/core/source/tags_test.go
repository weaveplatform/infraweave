package source

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

type usedTags struct {
	repos []port.Repository
	err   error
}

func (u *usedTags) Use(_ context.Context, _ kernel.AccountID, repo port.Repository) error {
	u.repos = append(u.repos, repo)
	return u.err
}

// TestUnitTrackListsTheRepositorysTags checks that tracking a stack has its
// repository's tags listed, even when the branch cannot be resolved, whose
// failure it still answers.
func TestUnitTrackListsTheRepositorysTags(t *testing.T) {
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	var got port.Repository
	var tracked []stacksapi.Commit
	url := "https://git.example/infra.git"
	for name, tc := range map[string]struct {
		stacks        stacks
		provider, use error
		want          error
		uses          int
	}{
		"tracked":           {stacks: stacks{settings: settings("GIT", &url)}, uses: 1},
		"no such branch":    {stacks: stacks{settings: settings("GIT", &url)}, provider: port.ErrNotFound, want: port.ErrNotFound, uses: 1},
		"tags unavailable":  {stacks: stacks{settings: settings("GIT", &url)}, use: errOffline, want: errOffline, uses: 1},
		"a deleted stack":   {stacks: stacks{err: stacksapi.ErrNotFound}},
		"stacks are down":   {stacks: stacks{err: errOffline}, want: errOffline},
		"a foreign service": {stacks: stacks{settings: settings("UNKNOWN", nil)}},
	} {
		tc.stacks.tracked = &tracked
		used := &usedTags{err: tc.use}
		s := New(Deps{
			Stacks: tc.stacks, Integrations: integrations{}, Tags: used,
			Providers: map[string]port.Source{"GIT": source{repo: &got, commit: vcsapi.Commit{Hash: "abc"}, err: tc.provider}},
		})
		if err := s.Track(t.Context(), acct, id); !errors.Is(err, tc.want) || len(used.repos) != tc.uses {
			t.Errorf("%s = %v, tags of %+v", name, err, used.repos)
		}
	}
}

// TestUnitModuleCheckListsTheRepositorysTags checks that a module's write
// has its repository's tags listed once its branch resolves.
func TestUnitModuleCheckListsTheRepositorysTags(t *testing.T) {
	var got port.Repository
	src := &moduleSource{source: source{repo: &got, commit: vcsapi.Commit{Hash: "abc"}}}
	used := &usedTags{}
	m := Modules{Service: newService(nil, map[string]port.Source{"GITLAB": src})}
	m.tags = used
	ms := registryapi.ModuleSource{Provider: "GITLAB", Namespace: "acme", Repository: "vpc"}
	if head, err := m.Check(t.Context(), kernel.NewAccountID(), ms, "main"); err != nil || head != "abc" || len(used.repos) != 1 || used.repos[0].Name != "vpc" {
		t.Errorf("Check = %q, %v, tags of %+v", head, err, used.repos)
	}
	used.err = errOffline
	if _, err := m.Check(t.Context(), kernel.NewAccountID(), ms, "main"); !errors.Is(err, errOffline) {
		t.Errorf("Check with the store down = %v", err)
	}
	src.err = port.ErrNotFound
	if _, err := m.Check(t.Context(), kernel.NewAccountID(), ms, "main"); !errors.Is(err, registryapi.ErrRefNotFound) || len(used.repos) != 2 {
		t.Errorf("Check of a missing branch = %v, tags of %+v", err, used.repos)
	}
}
