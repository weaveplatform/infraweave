package pg_test

import (
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/core"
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
	f.create(t, "auto", "team", core.Input{
		Worker: true, Labels: []string{core.AutoattachWrite + "net"}, Autoattach: true,
	})
	if lost, err := guard.LostOnMove(ctx, f.acct, m.ID, f.sp["hidden"]); lost != nil || err != nil {
		t.Fatalf("an automatic attachment alone: %v, %v", lost, err)
	}
	if lost, err := space.LostOnMove(ctx, accessapi.SpaceMove{
		Account: f.acct, Space: f.sp["app"], To: []kernel.ULID{f.sp["hidden"], f.acct.ULID},
	}); lost != nil || err != nil {
		t.Fatalf("a space move with an automatic attachment alone: %v, %v", lost, err)
	}

	deploy := f.create(t, "deploy", "team", core.Input{Worker: true})
	f.attach(t, deploy, "terraform-aws-vpc", true, false)
	az := f.createAzure(t, "az", "team", core.AzureInput{})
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

// TestAccModuleEffectiveAzure checks that a module's view reads its Azure
// attachments with the attachment's subscription, leaves out an Azure
// integration in a space the reader may not read, and fails when the
// registry or the tree cannot be read.
func TestAccModuleEffectiveAzure(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	reg, m := f.bindModule(t, "terraform-aws-vpc", "team")
	top := f.createAzure(t, "top", "acme", core.AzureInput{})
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
