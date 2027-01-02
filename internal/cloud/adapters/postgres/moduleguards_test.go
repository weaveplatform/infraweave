package postgres_test

import (
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestAccModuleGuards checks that a module keeps the integrations stored
// as attached to it within its reach: a move of the module, or of its
// space, that would cut one off names each AWS and Azure integration,
// and the module in a space's refusal; a move that keeps them, a move of
// a space the module is not in and an integration attached by a label
// refuse nothing; and a failing read of the registry fails the check.
func TestAccModuleGuards(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	reg, m := f.bindModule(t, "terraform-aws-vpc", "app", "net")
	guard, space := f.svc.ModuleGuard(), f.svc.SpaceGuard()
	f.create(t, "auto", "team", integration.Input{
		Worker: true, Labels: []string{integration.AutoattachWrite + "net"}, Autoattach: true,
	})
	if lost, err := guard.LostOnMove(ctx, f.acct, m.ID, f.sp["hidden"]); lost != nil || err != nil {
		t.Fatalf("an automatic attachment alone: %v, %v", lost, err)
	}
	if lost, err := space.LostOnMove(ctx, accessapi.SpaceMove{
		Account: f.acct, Space: f.sp["app"], To: []kernel.ULID{f.sp["hidden"], f.acct.ULID},
	}); lost != nil || err != nil {
		t.Fatalf("a space move with an automatic attachment alone: %v, %v", lost, err)
	}

	deploy := f.create(t, "deploy", "team", integration.Input{Worker: true})
	f.attach(t, deploy, "terraform-aws-vpc", true, false)
	az := f.createAzure(t, "az", "team", integration.AzureInput{})
	f.attachAzure(t, az, "terraform-aws-vpc", true, false, nil)
	want := []string{"aws integration deploy", "azure integration az"}
	if lost, err := guard.LostOnMove(ctx, f.acct, m.ID, f.sp["hidden"]); err != nil || !slices.Equal(lost, want) {
		t.Fatalf("a move to hidden: %v, %v; want %v", lost, err, want)
	}
	if lost, err := guard.LostOnMove(ctx, f.acct, m.ID, f.sp["team"]); lost != nil || err != nil {
		t.Fatalf("a move to team: %v, %v", lost, err)
	}
	lost, err := space.LostOnMove(ctx, accessapi.SpaceMove{
		Account: f.acct, Space: f.sp["app"], To: []kernel.ULID{f.sp["hidden"], f.acct.ULID},
	})
	if err != nil || !slices.Equal(lost, []accessapi.LostReach{
		{Stack: "terraform-aws-vpc", Entity: "aws integration deploy", Module: true},
		{Stack: "terraform-aws-vpc", Entity: "azure integration az", Module: true},
	}) {
		t.Fatalf("a move of app under hidden: %v, %v", lost, err)
	}
	if lost, err := space.LostOnMove(ctx, accessapi.SpaceMove{
		Account: f.acct, Space: f.sp["hidden"], To: []kernel.ULID{f.sp["team"]},
	}); lost != nil || err != nil {
		t.Fatalf("a move of a space the module is not in: %v, %v", lost, err)
	}

	reg.err = errBroken
	if _, err := space.LostOnMove(ctx, accessapi.SpaceMove{Account: f.acct, Space: f.sp["app"]}); !errors.Is(err, errBroken) {
		t.Errorf("the registry down: %v", err)
	}
	reg.err = nil
	f.spaces.err = errBroken
	if _, err := guard.LostOnMove(ctx, f.acct, m.ID, f.sp["hidden"]); !errors.Is(err, errBroken) {
		t.Errorf("the tree down: %v", err)
	}
}

// TestAccSpaceInheritanceGuard checks that turning a space's inheritance
// off is refused while a stack or a module below it reaches an
// integration stored as attached to it only through the space's parent,
// naming each as the policies domain's guard names a lost policy; that a
// change keeping the inheritance, of a space the tree lacks, or that cuts
// nothing passes; and that a tree that cannot be read fails the check.
func TestAccSpaceInheritanceGuard(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.bindModule(t, "terraform-aws-vpc", "app")
	guard := f.svc.SpaceGuard()
	off := accessapi.SpaceChange{Account: f.acct, Space: f.sp["team"], Parent: f.acct.ULID, Inherit: false}
	if err := guard.SpaceChanging(ctx, off); err != nil {
		t.Fatalf("with nothing attached: %v", err)
	}
	top := f.create(t, "top", "acme", integration.Input{Worker: true})
	f.attach(t, top, "terraform-aws-vpc", true, false)
	f.attach(t, top, "web", true, false)
	err := guard.SpaceChanging(ctx, off)
	inv, ok := errors.AsType[*kernel.Invalid](err)
	want := "module terraform-aws-vpc would no longer reach aws integration top; " +
		"stack web would no longer reach aws integration top"
	if !ok || inv.Detail != want {
		t.Fatalf("turning team's inheritance off: %v, want %q", err, want)
	}
	on := off
	on.Inherit = true
	if err := guard.SpaceChanging(ctx, on); err != nil {
		t.Errorf("keeping team's inheritance: %v", err)
	}
	if err := guard.SpaceChanging(ctx, accessapi.SpaceChange{Account: f.acct, Space: kernel.NewULID()}); err != nil {
		t.Errorf("a space the tree lacks: %v", err)
	}
	if err := guard.SpaceChanging(ctx, accessapi.SpaceChange{
		Account: f.acct, Space: f.sp["hidden"], Parent: f.acct.ULID, Inherit: true,
	}); err != nil {
		t.Errorf("turning hidden's inheritance on, which cuts nothing: %v", err)
	}
	f.spaces.err = errBroken
	if err := guard.SpaceChanging(ctx, off); !errors.Is(err, errBroken) {
		t.Errorf("the tree down: %v", err)
	}
}

// TestAccModuleRegistryDown checks that a registry that fails is never
// read as a module that does not exist: every module attachment's read
// and write, and every check that reads a module's attachments, fails
// with the registry's error rather than answering not found or nothing.
func TestAccModuleRegistryDown(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	reg, m := f.bindModule(t, "terraform-aws-vpc", "team")
	deploy := f.create(t, "deploy", "team", integration.Input{Worker: true})
	other := f.create(t, "other", "team", integration.Input{Worker: true})
	a := f.attach(t, deploy, "terraform-aws-vpc", true, false)
	az := f.createAzure(t, "az", "team", integration.AzureInput{})
	b := f.attachAzure(t, az, "terraform-aws-vpc", true, false, nil)
	reg.err = errBroken
	for name, call := range map[string]func() error{
		"Attach": func() error {
			_, _, err := f.svc.Attach(ctx, f.admin, m.Slug, other.ID.String(), false, true)
			return err
		},
		"ExternalID": func() error {
			_, _, err := f.svc.ExternalID(ctx, f.admin, other.ID.String(), m.Slug, true, false)
			return err
		},
		"UpdateAttachment": func() error {
			_, _, err := f.svc.UpdateAttachment(ctx, f.admin, a.ID.String(), true, true)
			return err
		},
		"Detach": func() error { _, _, err := f.svc.Detach(ctx, f.admin, a.ID.String()); return err },
		"AttachedStack": func() error {
			_, err := f.svc.AttachedStack(ctx, f.admin, deploy.ID.String(), a.ID.String())
			return err
		},
		"AttachmentSpaceOf": func() error { _, err := f.svc.AttachmentSpaceOf(ctx, f.acct, a.ID.String()); return err },
		"ModuleAttachable": func() error {
			_, _, err := f.svc.ModuleAttachable(ctx, f.admin, m.Slug, integration.Page{Limit: 10})
			return err
		},
		"ModuleAzureAttachable": func() error {
			_, _, err := f.svc.ModuleAzureAttachable(ctx, f.admin, m.Slug, integration.Page{Limit: 10})
			return err
		},
		"UpdateAzureAttachment": func() error {
			_, _, err := f.svc.UpdateAzureAttachment(ctx, f.admin, b.ID.String(), true, true, nil)
			return err
		},
		"DetachAzure": func() error { _, _, err := f.svc.DetachAzure(ctx, f.admin, b.ID.String()); return err },
		"AzureAttachedStack": func() error {
			_, err := f.svc.AzureAttachedStack(ctx, f.admin, az.ID.String(), b.ID.String())
			return err
		},
		"AzureAttachmentSpaceOf": func() error { _, err := f.svc.AzureAttachmentSpaceOf(ctx, f.acct, b.ID.String()); return err },
		"Effective":              func() error { _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, m.ID); return err },
		"ModuleGuard": func() error {
			_, err := f.svc.ModuleGuard().LostOnMove(ctx, f.acct, m.ID, f.sp["hidden"])
			return err
		},
	} {
		if err := call(); !errors.Is(err, errBroken) {
			t.Errorf("%s with the registry down = %v, want its error", name, err)
		}
	}
	if _, err := f.svc.Delete(ctx, f.admin, deploy.ID.String(), kernel.Expect{}); !errors.Is(err, errBroken) {
		t.Errorf("Delete with the registry down = %v, want its error", err)
	}
	if _, err := f.svc.Get(ctx, f.acct, deploy.ID.String()); err != nil {
		t.Errorf("the integration whose delete failed is gone: %v", err)
	}
}

// TestAccModuleWithoutRegistry checks that a server with no registry
// bound answers a module's view and its phase cloudapi.ErrNoModule, and
// that a phase whose tree cannot be read fails before any module is read.
func TestAccModuleWithoutRegistry(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	id := kernel.NewULID()
	if _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, id); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("a view with no registry = %v", err)
	}
	phase := cloudapi.PhaseRequest{Account: f.acct, Module: &id, Run: kernel.NewULID(), Scope: cloudapi.ScopeWrite}
	if _, err := f.svc.ForPhase(ctx, phase); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("a phase with no registry = %v", err)
	}
	f.spaces.err = errBroken
	if _, err := f.svc.ForPhase(ctx, phase); !errors.Is(err, errBroken) {
		t.Errorf("a phase with the tree down = %v", err)
	}
}

// TestAccModuleEffectiveAzure checks that a module's view reads its Azure
// attachments with the attachment's subscription, leaves out an Azure
// integration in a space the reader may not read, and fails when the
// registry or the tree cannot be read.
func TestAccModuleEffectiveAzure(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	reg, m := f.bindModule(t, "terraform-aws-vpc", "team")
	top := f.createAzure(t, "top", "acme", integration.AzureInput{})
	a := f.attachAzure(t, top, "terraform-aws-vpc", true, true, ptr(sub1))
	e, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, m.ID)
	if err != nil || len(e.Aws) != 0 || len(e.Azure) != 1 {
		t.Fatalf("effective %+v, %v", e, err)
	}
	if got := e.Azure[0]; got.ID != a.APIID() || got.Name != "top" || !got.Read || !got.Write || got.Auto ||
		got.SubscriptionID == nil || *got.SubscriptionID != sub1 {
		t.Errorf("Azure %+v", got)
	}
	if e, err := f.svc.ModuleIntegrations().Effective(ctx, f.reader, m.ID); err != nil || len(e.Azure) != 0 {
		t.Errorf("the reader of team alone sees %+v, %v", e, err)
	}
	f.spaces.err = errBroken
	if _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, m.ID); !errors.Is(err, errBroken) {
		t.Errorf("the tree down: %v", err)
	}
	f.spaces.err = nil
	reg.err = errBroken
	if _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, m.ID); !errors.Is(err, errBroken) {
		t.Errorf("the registry down: %v", err)
	}
	if _, err := f.svc.ForPhase(ctx, cloudapi.PhaseRequest{
		Account: f.acct, Module: &m.ID, Run: kernel.NewULID(), Scope: cloudapi.ScopeWrite,
	}); !errors.Is(err, errBroken) {
		t.Errorf("a phase with the registry down: %v", err)
	}
}
