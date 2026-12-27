package pg_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/tags"
)

func (f *fixture) integration(t *testing.T, provider string, isDefault bool) kernel.ULID {
	t.Helper()
	id := kernel.NewULID()
	if err := f.store.Create(t.Context(), integration.Integration{
		Account: f.acct, ID: id, Provider: provider, Slug: id.String(), Name: "tags", Space: f.acct.ULID, IsDefault: isDefault,
		Labels: []string{}, Checks: integration.Checks{Mode: "INDIVIDUAL"}, CreatedAt: time.Now(), UpdatedAt: time.Now(), Version: 1,
	}, integration.Secrets{Credential: []byte("token"), WebhookSecret: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestAccRepositoryTags checks a list's life: due until its provider lists
// it, moved by pushes and deletions, held against a listing a push overtook,
// copied by a rename, read for many stacks at once through a named and a
// default integration, and gone with its integration.
func TestAccRepositoryTags(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	id, other := f.integration(t, "GITLAB", true), f.integration(t, "GITLAB", false)
	k := tags.Key{Account: f.acct, Integration: id, Namespace: "acme", Name: "infra"}
	now := time.Now().UTC().Truncate(time.Microsecond)

	if _, found, err := f.store.PushTag(ctx, k, "v1", false, 3); err != nil || found {
		t.Fatalf("a push to a repository with no list = %t, %v", found, err)
	}
	if _, _, found, err := f.store.HeldTags(ctx, k); err != nil || found {
		t.Fatalf("a list nothing made = %t, %v", found, err)
	}
	for range 2 {
		if unlisted, err := f.store.UseTags(ctx, k, now); err != nil || !unlisted {
			t.Fatalf("UseTags = %t, %v", unlisted, err)
		}
	}
	gone := k
	gone.Integration = kernel.NewULID()
	if unlisted, err := f.store.UseTags(ctx, gone, now); err != nil || unlisted {
		t.Errorf("a use through a deleted integration = %t, %v", unlisted, err)
	}
	_, revision, found, err := f.store.HeldTags(ctx, k)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if left, found, err := f.store.PushTag(ctx, k, "v1", false, 3); err != nil || !found || left != 1 {
		t.Fatalf("PushTag = %d, %t, %v", left, found, err)
	}
	if stored, err := f.store.PutTags(ctx, k, revision, []string{"stale"}, now, now); err != nil || stored {
		t.Errorf("a listing a push overtook = %t, %v", stored, err)
	}
	if stored, err := f.store.PutTags(ctx, k, revision+1, []string{"v1", "v0"}, now, now.Add(time.Hour)); err != nil || !stored {
		t.Fatalf("PutTags = %t, %v", stored, err)
	}
	if unlisted, err := f.store.UseTags(ctx, k, now); err != nil || unlisted {
		t.Errorf("a use of a listed repository = %t, %v", unlisted, err)
	}
	for _, step := range []struct {
		tag     string
		deleted bool
		want    []string
	}{{"v2", false, []string{"v2", "v1", "v0"}}, {"v3", false, []string{"v3", "v2", "v1"}}, {"v2", false, []string{"v2", "v3", "v1"}}, {"v3", true, []string{"v2", "v1"}}} {
		if _, _, err := f.store.PushTag(ctx, k, step.tag, step.deleted, 3); err != nil {
			t.Fatal(err)
		}
		if held, _, _, err := f.store.HeldTags(ctx, k); err != nil || !slices.Equal(held, step.want) {
			t.Errorf("after %+v = %v, %v", step, held, err)
		}
	}

	if unlisted, err := f.store.CopyTags(ctx, k, stacksapi.VCSRepository{Namespace: "acme", Name: "renamed"}); err != nil || unlisted {
		t.Errorf("CopyTags = %t, %v", unlisted, err)
	}
	if err := f.store.DueTags(ctx, k, now); err != nil {
		t.Fatal(err)
	}
	repos, err := f.store.TagRepositories(ctx, f.acct, id)
	if err != nil || len(repos) != 2 || repos[0].Name != "infra" || !repos[0].Listed || !repos[0].DueAt.Equal(now) || repos[1].Name != "renamed" {
		t.Errorf("TagRepositories = %+v, %v", repos, err)
	}

	stacks := []tags.Binding{
		{ID: kernel.NewULID(), Provider: "GITLAB", Namespace: "acme", Name: "infra"},
		{ID: kernel.NewULID(), Provider: "GITLAB", Integration: &id, Namespace: "acme", Name: "renamed"},
		{ID: kernel.NewULID(), Provider: "GITLAB", Integration: &other, Namespace: "acme", Name: "infra"},
		{ID: kernel.NewULID(), Provider: "BITBUCKET_CLOUD", Namespace: "acme", Name: "infra"},
	}
	got, err := f.store.TagsOf(ctx, f.acct, stacks)
	want := []string{"v2", "v1"}
	if err != nil || len(got) != 2 || !slices.Equal(got[stacks[0].ID], want) || !slices.Equal(got[stacks[1].ID], want) {
		t.Errorf("TagsOf = %v, %v", got, err)
	}
	if got, err := f.store.TagsOf(ctx, kernel.NewAccountID(), stacks); err != nil || len(got) != 0 {
		t.Errorf("another account's TagsOf = %v, %v", got, err)
	}

	refs, err := f.store.TagIntegrations(ctx, kernel.ULID{}, 1000)
	if err != nil || !slices.Contains(refs, tags.IntegrationRef{Account: f.acct, ID: id}) {
		t.Errorf("TagIntegrations = %v, %v", refs, err)
	}
	if err := f.store.DropTags(ctx, tags.Key{Account: f.acct, Integration: id, Namespace: "acme", Name: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `DELETE FROM vcs_integrations WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if repos, err := f.store.TagRepositories(ctx, f.acct, id); err != nil || len(repos) != 0 {
		t.Errorf("a deleted integration's lists = %v, %v", repos, err)
	}
}

// TestAccRepositoryTagsUnavailable checks that every read and write on a
// closed pool fails, and not as a missing row.
func TestAccRepositoryTagsUnavailable(t *testing.T) {
	f := newFixture(t)
	f.db.Close()
	ctx, k, now := t.Context(), tags.Key{Account: f.acct, Integration: kernel.NewULID(), Namespace: "acme", Name: "infra"}, time.Now()
	fails := map[string]error{"DueTags": f.store.DueTags(ctx, k, now), "DropTags": f.store.DropTags(ctx, k)}
	_, fails["UseTags"] = f.store.UseTags(ctx, k, now)
	_, _, _, fails["HeldTags"] = f.store.HeldTags(ctx, k)
	_, fails["PutTags"] = f.store.PutTags(ctx, k, 0, nil, now, now)
	_, _, fails["PushTag"] = f.store.PushTag(ctx, k, "v1", false, 1)
	_, fails["CopyTags"] = f.store.CopyTags(ctx, k, stacksapi.VCSRepository{Namespace: "acme", Name: "new"})
	_, fails["TagRepositories"] = f.store.TagRepositories(ctx, k.Account, k.Integration)
	_, fails["TagIntegrations"] = f.store.TagIntegrations(ctx, k.Integration, 1)
	_, fails["TagsOf"] = f.store.TagsOf(ctx, k.Account, []tags.Binding{{}})
	for name, err := range fails {
		if err == nil || errors.Is(err, integration.ErrNotFound) {
			t.Errorf("%s with the database gone = %v", name, err)
		}
	}
}
