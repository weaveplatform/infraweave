package webhooks_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	infra = stacksapi.Stack{ID: kernel.NewULID(), Slug: "infra", Account: caller.AccountID}
	vpc   = registryapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc"}
)

// stacks holds infra, and modules vpc. fail names the call that answers
// errDown, or gone when what it finds can't be held.
type stacks struct {
	stacksapi.Stacks
	fail string
}

func (s *stacks) BySlug(_ context.Context, account kernel.AccountID, slug string) (stacksapi.Stack, error) {
	switch {
	case s.fail == "find":
		return stacksapi.Stack{}, errDown
	case account != caller.AccountID || slug != infra.Slug:
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return infra, nil
}

func (s *stacks) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return map[string]error{"hold": errDown, "gone": stacksapi.ErrNotFound}[s.fail]
}

type modules struct {
	registryapi.Modules
	fail string
}

func (m *modules) BySlug(_ context.Context, account kernel.AccountID, slug string) (registryapi.Module, error) {
	switch {
	case m.fail == "find":
		return registryapi.Module{}, errDown
	case account != caller.AccountID || slug != vpc.Slug:
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	return vpc, nil
}

func (m *modules) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return map[string]error{"hold": errDown, "gone": registryapi.ErrNotFound}[m.fail]
}

func (s *store) OwnedWebhook(_ context.Context, account kernel.AccountID, owner, id kernel.ULID, _ webhooks.Lock) (webhooks.Webhook, error) {
	w, ok := s.hooks[id.String()]
	if !ok || w.Owner.ID != owner || account != caller.AccountID {
		return webhooks.Webhook{}, webhooks.ErrNotFound
	}
	return w, s.err("read")
}

func (s *store) OwnedWebhooks(_ context.Context, _ kernel.AccountID, owners []kernel.ULID) ([]webhooks.Webhook, error) {
	var out []webhooks.Webhook
	for _, w := range s.hooks {
		if slices.Contains(owners, w.Owner.ID) {
			out = append(out, w)
		}
	}
	return out, s.err("list")
}

func (s *store) DeleteOwnedWebhooks(_ context.Context, _ kernel.AccountID, owner kernel.ULID) error {
	for key, w := range s.hooks {
		if w.Owner.ID == owner {
			delete(s.hooks, key)
		}
	}
	return s.err("delete owned")
}

func owned() webhooks.OwnedInput {
	secret := "signing-secret"
	return webhooks.OwnedInput{Endpoint: "https://hooks.example.com", Enabled: true, Secret: &secret}
}

func (f *fixture) add(t *testing.T, owner string) webhooks.Webhook {
	t.Helper()
	w, err := f.CreateOwned(t.Context(), caller, owner, owned())
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestUnitAStackAndAModuleHaveTheirOwnWebhooks(t *testing.T) {
	f := newFixture()
	for _, owner := range []struct {
		slug, metadata string
		want           webhooks.Owner
	}{
		{"infra", `"stackId":"infra"`, webhooks.Owner{ID: infra.ID, Slug: "infra"}},
		{"terraform-aws-vpc", `"moduleId":"terraform-aws-vpc"`, webhooks.Owner{ID: vpc.ID, Slug: "terraform-aws-vpc", Module: true}},
	} {
		w := f.add(t, owner.slug)
		id := w.ID.String()
		if w.Owner != owner.want || w.Version != 1 || f.store.secrets[id] != "signing-secret" {
			t.Errorf("%s has %+v", owner.slug, w)
		}
		if got, err := f.GetOwned(t.Context(), caller.AccountID, owner.slug, id); err != nil || got.ID != w.ID {
			t.Errorf("read %+v, %v", got, err)
		}
		in := owned()
		in.Secret, in.Enabled, in.Retry = nil, false, true
		changed, err := f.UpdateOwned(t.Context(), caller, owner.slug, id, kernel.ExpectVersions(1), in)
		if err != nil || changed.Enabled || !changed.Retry || changed.Version != 2 || f.store.secrets[id] != "signing-secret" {
			t.Errorf("changed to %+v, %v", changed, err)
		}
		if _, err := f.UpdateOwned(t.Context(), caller, owner.slug, id, kernel.ExpectVersions(1), in); !errors.Is(err, kernel.ErrStale) {
			t.Errorf("a stale update: %v", err)
		}
		if _, err := f.DeleteOwned(t.Context(), caller, owner.slug, id, kernel.Expect{}); err != nil {
			t.Error(err)
		}
		if _, err := f.GetOwned(t.Context(), caller.AccountID, owner.slug, id); !errors.Is(err, webhooks.ErrNotFound) {
			t.Errorf("a deleted webhook: %v", err)
		}
		for i, action := range []string{"webhook.create", "webhook.update", "webhook.delete"} {
			e := f.store.audits[i]
			if e.Action != action || e.AffectedResource.Type != "WEBHOOK" || !strings.Contains(string(e.AffectedResource.Metadata), owner.metadata) ||
				strings.Contains(fmt.Sprintf("%+v%s", e, e.Body), "signing-secret") {
				t.Errorf("%s is audited as %+v", action, e)
			}
		}
		f.store.audits = nil
	}
}

func TestUnitOnlyEnabledWebhooksOfAnOwnerAreCalled(t *testing.T) {
	f := newFixture()
	on := f.add(t, "infra")
	off := owned()
	off.Enabled = false
	if _, err := f.CreateOwned(t.Context(), caller, "infra", off); err != nil {
		t.Fatal(err)
	}
	other := f.add(t, "terraform-aws-vpc")
	if got, err := f.Called(t.Context(), caller.AccountID, infra.ID); err != nil || !slices.Equal(got, []kernel.ULID{on.ID}) {
		t.Errorf("called %v, %v; want %v", got, err, on.ID)
	}
	views, err := f.Reader().Webhooks(t.Context(), caller.AccountID, []kernel.ULID{infra.ID, vpc.ID})
	if err != nil || len(views[infra.ID]) != 2 || len(views[vpc.ID]) != 1 || views[vpc.ID][0] != (stacksapi.Webhook{ID: other.ID, Endpoint: other.Endpoint, Enabled: true}) {
		t.Errorf("shown %+v, %v", views, err)
	}
	guard := f.OwnerGuard()
	if lost, err := guard.LostOnMove(t.Context(), stacksapi.StackMove{}); err != nil || lost != nil {
		t.Errorf("a move loses %v, %v", lost, err)
	}
	if err := guard.Deleting(t.Context(), infra); err != nil || len(f.store.hooks) != 1 {
		t.Errorf("after the stack's delete %d are left, %v", len(f.store.hooks), err)
	}
	if err := guard.DeletingModule(t.Context(), caller.AccountID, vpc.ID); err != nil || len(f.store.hooks) != 0 {
		t.Errorf("after the module's delete %d are left, %v", len(f.store.hooks), err)
	}
}

func TestUnitAnOwnedWebhookThatCannotBe(t *testing.T) {
	f := newFixture()
	w := f.add(t, "infra")
	id := w.ID.String()
	bad := owned()
	bad.Endpoint = "not a url"
	_, created := f.CreateOwned(t.Context(), caller, "infra", bad)
	_, updated := f.UpdateOwned(t.Context(), caller, "infra", id, kernel.Expect{}, bad)
	for _, err := range []error{created, updated} {
		if invalid, ok := errors.AsType[*kernel.Invalid](err); !ok || invalid.Errors[0].Message != `endpoint must be a valid URL (parse "not a url": invalid URI for request)` {
			t.Errorf("a text that is no URL: %+v", err)
		}
	}
	for name, tc := range map[string]struct {
		owner, id string
		want      error
	}{
		"no such owner":           {"absent", id, accessapi.ErrNoSubject},
		"another owner's webhook": {"terraform-aws-vpc", id, webhooks.ErrNotFound},
		"no ID":                   {"infra", "pager", webhooks.ErrNotFound},
	} {
		_, read := f.GetOwned(t.Context(), caller.AccountID, tc.owner, tc.id)
		_, written := f.UpdateOwned(t.Context(), caller, tc.owner, tc.id, kernel.Expect{}, owned())
		_, deleted := f.DeleteOwned(t.Context(), caller, tc.owner, tc.id, kernel.Expect{})
		for _, err := range []error{read, written, deleted} {
			if !errors.Is(err, tc.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if _, err := f.CreateOwned(t.Context(), caller, "absent", owned()); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("created on nothing: %v", err)
	}
	f.stacks.fail, f.modules.fail = "gone", "gone"
	for _, owner := range []string{"infra", "terraform-aws-vpc"} {
		if _, err := f.CreateOwned(t.Context(), caller, owner, owned()); !errors.Is(err, accessapi.ErrNoSubject) {
			t.Errorf("created on %s while it is deleted: %v", owner, err)
		}
	}
}

func TestUnitOwnedWebhooksReportWhatFails(t *testing.T) {
	create := func(owner string) func(*fixture, string) error {
		return func(f *fixture, _ string) error {
			_, err := f.CreateOwned(t.Context(), caller, owner, owned())
			return err
		}
	}
	update := func(f *fixture, id string) error {
		_, err := f.UpdateOwned(t.Context(), caller, "infra", id, kernel.Expect{}, owned())
		return err
	}
	remove := func(f *fixture, id string) error {
		_, err := f.DeleteOwned(t.Context(), caller, "infra", id, kernel.Expect{})
		return err
	}
	for name, tc := range map[string]struct {
		run  func(*fixture, string) error
		down func(*fixture)
	}{
		"find the stack":  {create("infra"), func(f *fixture) { f.stacks.fail = "find" }},
		"find the module": {create("terraform-aws-vpc"), func(f *fixture) { f.modules.fail = "find" }},
		"hold the stack":  {create("infra"), func(f *fixture) { f.stacks.fail = "hold" }},
		"hold the module": {create("terraform-aws-vpc"), func(f *fixture) { f.modules.fail = "hold" }},
		"create":          {create("infra"), func(f *fixture) { f.store.fail = "write" }},
		"audit":           {create("infra"), func(f *fixture) { f.store.fail = "audit" }},
		"read":            {update, func(f *fixture) { f.store.fail = "read" }},
		"write":           {update, func(f *fixture) { f.store.fail = "write" }},
		"delete":          {remove, func(f *fixture) { f.store.fail = "delete" }},
		"list the called": {func(f *fixture, _ string) error {
			_, err := f.Called(t.Context(), caller.AccountID, infra.ID)
			return err
		}, func(f *fixture) { f.store.fail = "list" }},
		"list the shown": {func(f *fixture, _ string) error {
			_, err := f.Reader().Webhooks(t.Context(), caller.AccountID, []kernel.ULID{infra.ID})
			return err
		}, func(f *fixture) { f.store.fail = "list" }},
		"delete with the stack": {
			func(f *fixture, _ string) error { return f.OwnerGuard().Deleting(t.Context(), infra) },
			func(f *fixture) { f.store.fail = "delete owned" },
		},
	} {
		f := newFixture()
		id := f.add(t, "infra").ID.String()
		tc.down(f)
		if err := tc.run(f, id); !errors.Is(err, errDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
