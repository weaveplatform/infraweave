package http_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// consumerRows is a consumer.Store in which every stack asked of uses v
// of m, and the stack web, among three of any account, consumes every
// version.
type consumerRows struct {
	consumer.Store
	m port.Module
	v version.Version
	f *faults
}

// web is the stack that consumes every version.
var web = stacksapi.Stack{ID: kernel.NewULID(), Slug: "web"}

func (c consumerRows) UsedBy(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]consumer.Used, error) {
	out := map[kernel.ULID][]consumer.Used{}
	for _, id := range stacks {
		out[id] = []consumer.Used{{Module: c.m, Version: c.v}}
	}
	return out, c.f.call()
}

func (c consumerRows) ConsumingStacks(context.Context, kernel.AccountID, version.Version) ([]kernel.ULID, int, error) {
	return []kernel.ULID{web.ID}, 3, c.f.call()
}

// stackRow holds web alone, in space.
type stackRow struct {
	stacksapi.Stacks
	space kernel.ULID
	f     *faults
}

func (s stackRow) ByIDs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	st := web
	st.Space = s.space
	return map[kernel.ULID]stacksapi.Stack{st.ID: st}, s.f.call()
}

// TestUnitStackVersionsAreTheAPIsVersions checks that each stack's module
// versions decode as the API's Version, with the stacks of the caller's
// that consume them and the count of every account's.
func TestUnitStackVersionsAreTheAPIsVersions(t *testing.T) {
	t.Parallel()
	x := newSharingFixture(t, &faults{})
	p, _ := kernel.PrincipalFrom(x.ctx)
	a, b := kernel.NewULID(), kernel.NewULID()
	used, err := x.srv.StackVersions().ModuleVersionsUsed(x.ctx, p, []kernel.ULID{a, b})
	if err != nil {
		t.Fatal(err)
	}
	for _, stack := range []kernel.ULID{a, b} {
		if len(used[stack]) != 1 {
			t.Fatalf("stack %s uses %+v, want one version", stack, used[stack])
		}
		var v api.Version
		if err := json.Unmarshal(used[stack][0].View, &v); err != nil {
			t.Fatal(err)
		}
		if v.Id != x.version.ID.String() || v.Number != "1.0.0" || v.ConsumerCount != 3 ||
			len(v.Consumers) != 1 || v.Consumers[0].Id != "web" {
			t.Errorf("stack %s uses %+v", stack, v)
		}
	}
}

// TestUnitStackVersionOfAnotherAccountNamesNoRun checks that a stack's
// version of a module another account shares keeps that account's test
// runs and logins to itself.
func TestUnitStackVersionOfAnotherAccountNamesNoRun(t *testing.T) {
	t.Parallel()
	f := &faults{}
	x := newSharingFixture(t, f)
	p, _ := kernel.PrincipalFrom(x.ctx)
	v := x.version
	v.TriggeredBy, v.ParseRun = "bob", new(kernel.NewULID())
	access := &faultyAccess{top: kernel.NewULID(), team: kernel.NewULID(), f: f}
	srv := x.srv.WithConsumers(consumer.New(consumer.Deps{
		Store: consumerRows{m: x.store.shared[0].Module, v: v, f: f},
		Rule:  readAll{}, Authz: access, Stacks: stackRow{space: access.team, f: f},
	}))
	stack := kernel.NewULID()
	used, err := srv.StackVersions().ModuleVersionsUsed(x.ctx, p, []kernel.ULID{stack})
	if err != nil {
		t.Fatal(err)
	}
	var got api.Version
	if err := json.Unmarshal(used[stack][0].View, &got); err != nil {
		t.Fatal(err)
	}
	if got.Module.Id != "terraform-aws-net" || !got.Yanked || got.YankedBy != nil || got.TriggeredBy != nil ||
		got.MetadataParsingRun != nil || len(got.Runs) != 0 {
		t.Errorf("another account's version = %+v", got)
	}
}

// readAll lets every caller read every module.
type readAll struct{}

func (readAll) Reads(context.Context, kernel.Principal, port.Module) (bool, error) { return true, nil }
