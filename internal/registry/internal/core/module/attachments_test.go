package module_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
)

// attachments is a store that records each attachment and element
// method it is asked, and answers each with errDown, so a call that
// reaches it is told apart from one the service answers itself.
type attachments struct {
	*store

	asked []string
}

func (a *attachments) ask(method string) error {
	a.asked = append(a.asked, method)
	return errDown
}

func (a *attachments) AttachContext(context.Context, configapi.ModuleContextAttachment) error {
	return a.ask("AttachContext")
}

func (a *attachments) DetachContext(context.Context, kernel.AccountID, kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	return configapi.ModuleContextAttachment{}, false, a.ask("DetachContext")
}

func (a *attachments) ContextAttachment(context.Context, kernel.AccountID, kernel.ULID) (configapi.ModuleContextAttachment, bool, error) {
	return configapi.ModuleContextAttachment{}, false, a.ask("ContextAttachment")
}

func (a *attachments) ContextAttachments(context.Context, kernel.AccountID, ...kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return nil, a.ask("ContextAttachments")
}

func (a *attachments) ContextDeleted(context.Context, kernel.AccountID, kernel.ULID) error {
	return a.ask("ContextDeleted")
}

func (a *attachments) SetElement(context.Context, kernel.AccountID, kernel.ULID, configapi.Element) error {
	return a.ask("SetElement")
}

func (a *attachments) DeleteElement(context.Context, kernel.AccountID, kernel.ULID, string) (bool, error) {
	return false, a.ask("DeleteElement")
}

func (a *attachments) Element(context.Context, kernel.AccountID, kernel.ULID, string) (configapi.Element, bool, error) {
	return configapi.Element{}, false, a.ask("Element")
}

func (a *attachments) AttachPolicy(context.Context, policyapi.ModulePolicyAttachment) error {
	return a.ask("AttachPolicy")
}

func (a *attachments) DetachPolicy(context.Context, kernel.AccountID, kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	return policyapi.ModulePolicyAttachment{}, false, a.ask("DetachPolicy")
}

func (a *attachments) PolicyAttachment(context.Context, kernel.AccountID, kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error) {
	return policyapi.ModulePolicyAttachment{}, false, a.ask("PolicyAttachment")
}

func (a *attachments) PolicyAttachments(context.Context, kernel.AccountID, ...kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return nil, a.ask("PolicyAttachments")
}

func (a *attachments) PolicyDeleted(context.Context, kernel.AccountID, kernel.ULID) error {
	return a.ask("PolicyDeleted")
}

// TestUnitModuleAttachmentsReachTheStore checks that each attachment and
// element operation the configuration and policies domains decide is
// the store's, failing with its failure, that a module read by its ID
// answers as each domain names a missing module, and that the labelled
// modules of a space fail with the store's read.
func TestUnitModuleAttachmentsReachTheStore(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	m := f.create(t, "vpc", false)
	a := &attachments{store: f.store}
	f.deps.Store = a
	svc := module.New(f.deps)
	ctx, acct, id := t.Context(), f.p.AccountID, kernel.NewULID()
	c, p := svc.ContextAttachments(), svc.PolicyAttachments()
	calls := []error{
		c.AttachContext(ctx, configapi.ModuleContextAttachment{}),
		second(c.DetachContext(ctx, acct, id)),
		second(c.ContextAttachment(ctx, acct, id)),
		first(c.ContextAttachments(ctx, acct, id)),
		c.ContextDeleted(ctx, acct, id),
		c.SetElement(ctx, acct, id, configapi.Element{}),
		first(c.DeleteElement(ctx, acct, id, "X")),
		second(c.Element(ctx, acct, id, "X")),
		p.AttachPolicy(ctx, policyapi.ModulePolicyAttachment{}),
		second(p.DetachPolicy(ctx, acct, id)),
		second(p.PolicyAttachment(ctx, acct, id)),
		first(p.PolicyAttachments(ctx, acct, id)),
		p.PolicyDeleted(ctx, acct, id),
	}
	for i, err := range calls {
		if !errors.Is(err, errDown) {
			t.Errorf("call %d = %v, want the store's failure", i, err)
		}
	}
	want := []string{
		"AttachContext", "DetachContext", "ContextAttachment", "ContextAttachments", "ContextDeleted",
		"SetElement", "DeleteElement", "Element",
		"AttachPolicy", "DetachPolicy", "PolicyAttachment", "PolicyAttachments", "PolicyDeleted",
	}
	if !slices.Equal(a.asked, want) {
		t.Errorf("the store was asked %v, want %v", a.asked, want)
	}

	if got, err := c.TargetByID(ctx, acct, m.ID); err != nil || got.Slug != m.Slug {
		t.Errorf("context TargetByID = %+v, %v", got, err)
	}
	if _, err := c.TargetByID(ctx, acct, id); !errors.Is(err, configapi.ErrNoModule) {
		t.Errorf("context TargetByID of no module = %v", err)
	}
	if got, err := p.TargetByID(ctx, acct, m.ID); err != nil || got.Slug != m.Slug {
		t.Errorf("policy TargetByID = %+v, %v", got, err)
	}
	if _, err := p.TargetByID(ctx, acct, id); !errors.Is(err, policyapi.ErrNoModule) {
		t.Errorf("policy TargetByID of no module = %v", err)
	}
	if _, err := c.ModuleContexts(ctx, acct, m.ID); err != nil {
		t.Errorf("ModuleContexts = %v", err)
	}
	if _, err := p.ModulePolicies(ctx, acct, m.ID); err != nil {
		t.Errorf("ModulePolicies = %v", err)
	}
	if got, _, err := svc.Policies(ctx, acct, m); err != nil || got.ID != m.ID {
		t.Errorf("Policies = %+v, %v", got, err)
	}
	if space, err := svc.SpaceOf(ctx, acct, m.Slug); err != nil || space != f.team {
		t.Errorf("SpaceOf = %s, %v", space, err)
	}
	if _, err := svc.SpaceOf(ctx, acct, "absent"); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("SpaceOf(absent) = %v", err)
	}
	f.store.fail["InSpaces"] = true
	if _, err := c.Labelled(ctx, acct, []kernel.ULID{f.team}); !errors.Is(err, errDown) {
		t.Errorf("context Labelled = %v", err)
	}
	if _, err := p.Labelled(ctx, acct, []kernel.ULID{f.team}); !errors.Is(err, errDown) {
		t.Errorf("policy Labelled = %v", err)
	}
}

func first[T any](_ T, err error) error { return err }

func second[T any](_ T, _ bool, err error) error { return err }
