package provider_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// TestUnitProviderType accepts lowercase letters and digits, a leading
// digit among them, and refuses upper case, a hyphen, an underscore and
// the empty type, as the reference answers them.
func TestUnitProviderType(t *testing.T) {
	for typ, want := range map[string]bool{
		"widgets": true, "widgets2": true, "2widgets": true,
		"Widgets": false, "my-widgets": false, "my_widgets": false, "": false, "wïdgets": false,
	} {
		if got := provider.ValidType(typ); got != want {
			t.Errorf("ValidType(%q) = %v, want %v", typ, got, want)
		}
	}
}

// TestUnitProviderCreate stores a provider private, at version 1, with
// its labels de-duplicated and sorted, in the space it names, which it
// holds; and refuses a bad type, a taken type and a missing space.
func TestUnitProviderCreate(t *testing.T) {
	ctx := t.Context()
	f := newFixture()
	got, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{
		Space: "legacy", Description: new("Widgets"), Labels: []string{"b", "a", "a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "widgets" || got.Space != f.legacy || got.Public || got.Version != 1 ||
		!slices.Equal(got.Labels, []string{"a", "b"}) || *got.Description != "Widgets" ||
		!got.CreatedAt.Equal(f.now) || !got.UpdatedAt.Equal(f.now) {
		t.Errorf("Create = %+v", got)
	}
	if !slices.Equal(f.access.held, []kernel.ULID{f.legacy}) {
		t.Errorf("held %v, want the space legacy", f.access.held)
	}
	if got, _ := f.svc.Create(ctx, f.p, "gadgets", provider.Input{Space: "legacy"}); got.Labels == nil {
		t.Error("a provider without labels stores nil, want the empty set")
	}

	inv, ok := errors.AsType[*kernel.Invalid](func() error {
		_, err := f.svc.Create(ctx, f.p, "my-widgets", provider.Input{Space: "legacy"})
		return err
	}())
	if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != "/type" ||
		inv.Errors[0].Message != "Provider type must consist of lowercase letters and numbers only." {
		t.Errorf("Create(my-widgets) = %+v, want a *kernel.Invalid at /type", inv)
	}
	if _, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{Space: "team"}); !errors.Is(err, port.ErrExists) {
		t.Errorf("Create of a taken type = %v, want port.ErrExists", err)
	}
	for name, space := range map[string]string{"unknown": "absent", "gone": "team"} {
		f.access.gone[f.team] = name == "gone"
		_, err := f.svc.Create(ctx, f.p, "new"+name, provider.Input{Space: space})
		if m, ok := errors.AsType[*provider.Missing](err); !ok || m.Kind != "space" || m.ID != space {
			t.Errorf("Create in a %s space = %v, want a *provider.Missing space", name, err)
		}
	}
	f.access.gone[f.team] = false
	for _, method := range []string{"Find", "Hold"} {
		f.access.fail[method] = true
		if _, err := f.svc.Create(ctx, f.p, "down", provider.Input{Space: "legacy"}); !errors.Is(err, errDown) {
			t.Errorf("Create when %s fails = %v, want its error", method, err)
		}
		f.access.fail[method] = false
	}
}

// TestUnitProviderUpdate replaces the description and labels, raises the
// version and the update time, refuses a stale version and an unknown
// provider, and moves a provider only for a caller who may create one in
// the space it moves to.
func TestUnitProviderUpdate(t *testing.T) {
	ctx := t.Context()
	f := newFixture()
	if _, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{
		Space: "legacy", Description: new("Old"), Labels: []string{"b"},
	}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	got, err := f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{
		Space: "legacy", Labels: []string{"z", "a", "z"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != nil || !slices.Equal(got.Labels, []string{"a", "z"}) || got.Version != 2 ||
		!got.UpdatedAt.Equal(f.now) || got.CreatedAt.Equal(f.now) {
		t.Errorf("Update = %+v", got)
	}
	if _, err := f.svc.Update(ctx, f.p, "widgets", kernel.ExpectVersions(1), provider.Input{Space: "legacy"}); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("Update at version 1 = %v, want kernel.ErrStale", err)
	}
	if _, err := f.svc.Update(ctx, f.p, "nosuch", kernel.Expect{}, provider.Input{Space: "legacy"}); !errors.As(err, new(*provider.Missing)) {
		t.Errorf("Update of an unknown provider = %v, want a *provider.Missing", err)
	}
	if _, err := f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{Space: "absent"}); !errors.As(err, new(*provider.Missing)) {
		t.Errorf("Update into an unknown space = %v, want a *provider.Missing", err)
	}

	_, err = f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{Space: "team"})
	if d, ok := errors.AsType[*provider.Denied](err); !ok || d.Action != accessapi.ActionTerraformProviderCreate {
		t.Errorf("a move without TERRAFORM_PROVIDER_CREATE in the target = %v, want a *provider.Denied", err)
	}
	if p, _ := f.svc.Get(ctx, f.p.AccountID, "widgets"); p.Space != f.legacy {
		t.Errorf("a refused move left the provider in %v", p.Space)
	}
	f.access.fail["Authorize"] = true
	if _, err := f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{Space: "team"}); !errors.Is(err, errDown) {
		t.Errorf("a move when the authorizer fails = %v, want its error", err)
	}
	f.access.fail["Authorize"] = false
	f.access.grants[f.team] = []accessapi.Action{accessapi.ActionTerraformProviderCreate}
	if got, err := f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{Space: "team"}); err != nil || got.Space != f.team {
		t.Errorf("a move with TERRAFORM_PROVIDER_CREATE in the target = %v in %v", err, got.Space)
	}

	f.store.fail["Provider"] = true
	if _, err := f.svc.Update(ctx, f.p, "widgets", kernel.Expect{}, provider.Input{Space: "team"}); !errors.Is(err, errDown) {
		t.Errorf("Update when the store fails = %v, want its error", err)
	}
}

// TestUnitProviderDelete answers the provider as it was and frees its
// type, and refuses a stale version and an unknown provider.
func TestUnitProviderDelete(t *testing.T) {
	ctx := t.Context()
	f := newFixture()
	if _, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{Space: "legacy", Description: new("W")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Delete(ctx, f.p.AccountID, "widgets", kernel.ExpectVersions(2)); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("Delete at version 2 = %v, want kernel.ErrStale", err)
	}
	got, err := f.svc.Delete(ctx, f.p.AccountID, "widgets", kernel.ExpectVersions(1))
	if err != nil || got.Type != "widgets" || *got.Description != "W" {
		t.Errorf("Delete = %+v, %v", got, err)
	}
	if _, err := f.svc.Get(ctx, f.p.AccountID, "widgets"); !errors.As(err, new(*provider.Missing)) {
		t.Errorf("Get after the delete = %v, want a *provider.Missing", err)
	}
	if _, err := f.svc.Delete(ctx, f.p.AccountID, "widgets", kernel.Expect{}); !errors.As(err, new(*provider.Missing)) {
		t.Errorf("a second Delete = %v, want a *provider.Missing", err)
	}
	if _, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{Space: "legacy"}); err != nil {
		t.Errorf("Create after the delete = %v", err)
	}
	f.store.fail["Provider"] = true
	if _, err := f.svc.Delete(ctx, f.p.AccountID, "widgets", kernel.Expect{}); !errors.Is(err, errDown) {
		t.Errorf("Delete when the store fails = %v, want its error", err)
	}
}

// TestUnitProviderReads resolves a provider's space for the access
// domain, lists by type, and purges one account's providers alone.
func TestUnitProviderReads(t *testing.T) {
	ctx := t.Context()
	f := newFixture()
	other := kernel.Principal{AccountID: kernel.NewAccountID()}
	for _, typ := range []string{"zeta", "alpha"} {
		if _, err := f.svc.Create(ctx, f.p, typ, provider.Input{Space: "team"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.Create(ctx, other, "alpha", provider.Input{Space: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if space, err := f.svc.SpaceOf(ctx, f.p.AccountID, "zeta"); err != nil || space != f.team {
		t.Errorf("SpaceOf(zeta) = %v, %v, want team", space, err)
	}
	if _, err := f.svc.SpaceOf(ctx, f.p.AccountID, "nosuch"); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("SpaceOf(nosuch) = %v, want accessapi.ErrNoSubject", err)
	}
	ps, err := f.svc.List(ctx, f.p.AccountID)
	if err != nil || len(ps) != 2 || ps[0].Type != "alpha" || ps[1].Type != "zeta" {
		t.Errorf("List = %+v, %v, want alpha and zeta", ps, err)
	}
	if err := f.svc.Purge(ctx, f.p.AccountID, 1); err != nil {
		t.Fatal(err)
	}
	if ps, _ := f.svc.List(ctx, f.p.AccountID); len(ps) != 0 {
		t.Errorf("after the purge the account lists %d providers", len(ps))
	}
	if ps, _ := f.svc.List(ctx, other.AccountID); len(ps) != 1 {
		t.Errorf("after the purge the other account lists %d providers, want 1", len(ps))
	}
	f.store.fail["PurgeProviders"] = true
	if err := f.svc.Purge(ctx, other.AccountID, 1); !errors.Is(err, errDown) {
		t.Errorf("Purge when the store fails = %v, want its error", err)
	}
	f.store.fail["Provider"] = true
	if _, err := f.svc.SpaceOf(ctx, f.p.AccountID, "zeta"); !errors.Is(err, errDown) {
		t.Errorf("SpaceOf when the store fails = %v, want its error", err)
	}
}

// TestUnitProviderVisibility makes a provider public and private again,
// refuses making a private provider private as the reference refuses it,
// a public one public in the same way, and an unknown provider.
func TestUnitProviderVisibility(t *testing.T) {
	ctx := t.Context()
	f := newFixture()
	if _, err := f.svc.Create(ctx, f.p, "widgets", provider.Input{Space: "legacy"}); err != nil {
		t.Fatal(err)
	}
	acct := f.p.AccountID
	if _, err := f.svc.SetVisibility(ctx, acct, "widgets", false); !errors.Is(err, provider.ErrAlreadyPrivate) ||
		err.Error() != "provider is already private" {
		t.Errorf("private again = %v, want provider is already private", err)
	}
	f.now = f.now.Add(time.Minute)
	got, err := f.svc.SetVisibility(ctx, acct, "widgets", true)
	if err != nil || !got.Public || got.Version != 2 || !got.UpdatedAt.Equal(f.now) {
		t.Errorf("public = %+v, %v", got, err)
	}
	if _, err := f.svc.SetVisibility(ctx, acct, "widgets", true); !errors.Is(err, provider.ErrAlreadyPublic) ||
		err.Error() != "provider is already public" {
		t.Errorf("public again = %v, want provider is already public", err)
	}
	if got, err := f.svc.SetVisibility(ctx, acct, "widgets", false); err != nil || got.Public || got.Version != 3 {
		t.Errorf("private = %+v, %v", got, err)
	}
	if _, err := f.svc.SetVisibility(ctx, acct, "nosuch", true); !errors.As(err, new(*provider.Missing)) {
		t.Errorf("an unknown provider = %v, want a *provider.Missing", err)
	}
	f.store.fail["Provider"] = true
	if _, err := f.svc.SetVisibility(ctx, acct, "widgets", true); !errors.Is(err, errDown) {
		t.Errorf("when the store fails = %v, want its error", err)
	}
}

// TestUnitProviderErrors names what each refusal names.
func TestUnitProviderErrors(t *testing.T) {
	if got := (&provider.Missing{Kind: "space", ID: "absent"}).Error(); got != `registry: no space "absent"` {
		t.Errorf("Missing.Error() = %q", got)
	}
	if got := (&provider.Denied{Action: accessapi.ActionTerraformProviderCreate}).Error(); got != "registry: denied TERRAFORM_PROVIDER_CREATE" {
		t.Errorf("Denied.Error() = %q", got)
	}
}
