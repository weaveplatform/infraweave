package postgres_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// modules is the registry's side of a module's cloud attachments, in
// memory: the account's modules by slug and the AWS and Azure rows
// stored for them, oldest first. Its reads fail with err when it is set.
type modules struct {
	mu    sync.Mutex
	err   error
	all   map[string]cloudapi.ModuleTarget
	aws   []cloudapi.ModuleAwsAttachment
	azure []cloudapi.ModuleAzureAttachment
}

var _ cloudapi.ModuleAttachments = (*modules)(nil)

// bindModule binds f's service to a registry holding the module slug in
// space, labelled labels, and answers it.
func (f *fixture) bindModule(t *testing.T, slug, space string, labels ...string) (*modules, cloudapi.ModuleTarget) {
	t.Helper()
	m := cloudapi.ModuleTarget{ID: kernel.NewULID(), Slug: slug, Name: slug, Space: f.sp[space], Labels: labels}
	reg := &modules{all: map[string]cloudapi.ModuleTarget{slug: m}}
	f.svc.BindModules(reg)
	return reg, m
}

func (m *modules) Target(_ context.Context, _ kernel.AccountID, slug string) (cloudapi.ModuleTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return cloudapi.ModuleTarget{}, m.err
	}
	if t, ok := m.all[slug]; ok {
		return t, nil
	}
	return cloudapi.ModuleTarget{}, cloudapi.ErrNoModule
}

func (m *modules) Module(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return cloudapi.ModuleTarget{}, m.err
	}
	for _, t := range m.all {
		if t.ID == id {
			return t, nil
		}
	}
	return cloudapi.ModuleTarget{}, cloudapi.ErrNoModule
}

func (m *modules) AttachAws(_ context.Context, a cloudapi.ModuleAwsAttachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.aws, func(o cloudapi.ModuleAwsAttachment) bool {
		return o.Module == a.Module && o.Integration == a.Integration
	}) {
		return cloudapi.ErrModuleAttached
	}
	m.aws = append(m.aws, a)
	return nil
}

func (m *modules) UpdateAws(_ context.Context, _ kernel.AccountID, id kernel.ULID, read, write bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n := range m.aws {
		if m.aws[n].ID == id {
			m.aws[n].Read, m.aws[n].Write = read, write
			return true, nil
		}
	}
	return false, nil
}

func (m *modules) DetachAws(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n, a := range m.aws {
		if a.ID == id {
			m.aws = slices.Delete(m.aws, n, n+1)
			return a, true, nil
		}
	}
	return cloudapi.ModuleAwsAttachment{}, false, nil
}

func (m *modules) AwsAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return cloudapi.ModuleAwsAttachment{}, false, m.err
	}
	for _, a := range m.aws {
		if a.ID == id {
			return a, true, nil
		}
	}
	return cloudapi.ModuleAwsAttachment{}, false, nil
}

func (m *modules) AwsAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return m.awsWhere(func(a cloudapi.ModuleAwsAttachment) bool { return a.Integration == integration })
}

func (m *modules) ModuleAws(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return m.awsWhere(func(a cloudapi.ModuleAwsAttachment) bool { return a.Module == module })
}

func (m *modules) awsWhere(keep func(cloudapi.ModuleAwsAttachment) bool) ([]cloudapi.ModuleAwsAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var out []cloudapi.ModuleAwsAttachment
	for _, a := range m.aws {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *modules) AttachAzure(_ context.Context, a cloudapi.ModuleAzureAttachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.azure, func(o cloudapi.ModuleAzureAttachment) bool {
		return o.Module == a.Module && o.Integration == a.Integration
	}) {
		return cloudapi.ErrModuleAttached
	}
	m.azure = append(m.azure, a)
	return nil
}

func (m *modules) UpdateAzure(_ context.Context, _ kernel.AccountID, id kernel.ULID, read, write bool, sub *string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n := range m.azure {
		if m.azure[n].ID == id {
			m.azure[n].Read, m.azure[n].Write, m.azure[n].SubscriptionID = read, write, sub
			return true, nil
		}
	}
	return false, nil
}

func (m *modules) DetachAzure(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n, a := range m.azure {
		if a.ID == id {
			m.azure = slices.Delete(m.azure, n, n+1)
			return a, true, nil
		}
	}
	return cloudapi.ModuleAzureAttachment{}, false, nil
}

func (m *modules) AzureAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return cloudapi.ModuleAzureAttachment{}, false, m.err
	}
	for _, a := range m.azure {
		if a.ID == id {
			return a, true, nil
		}
	}
	return cloudapi.ModuleAzureAttachment{}, false, nil
}

func (m *modules) AzureAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return m.azureWhere(func(a cloudapi.ModuleAzureAttachment) bool { return a.Integration == integration })
}

func (m *modules) ModuleAzure(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return m.azureWhere(func(a cloudapi.ModuleAzureAttachment) bool { return a.Module == module })
}

func (m *modules) azureWhere(keep func(cloudapi.ModuleAzureAttachment) bool) ([]cloudapi.ModuleAzureAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var out []cloudapi.ModuleAzureAttachment
	for _, a := range m.azure {
		if keep(a) {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(a, b cloudapi.ModuleAzureAttachment) int {
		return cmp.Compare(a.CreatedAt.UnixNano(), b.CreatedAt.UnixNano())
	})
	return out, nil
}

func (m *modules) InSpaces(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]cloudapi.ModuleTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	var out []cloudapi.ModuleTarget
	for _, t := range m.all {
		if slices.Contains(spaces, t.Space) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b cloudapi.ModuleTarget) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out, nil
}

func (m *modules) Stored(context.Context, kernel.AccountID) ([]cloudapi.ModuleStoredAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	byID := map[kernel.ULID]cloudapi.ModuleTarget{}
	for _, t := range m.all {
		byID[t.ID] = t
	}
	var out []cloudapi.ModuleStoredAttachment
	for _, a := range m.aws {
		out = append(out, cloudapi.ModuleStoredAttachment{Module: byID[a.Module], Integration: a.Integration})
	}
	for _, a := range m.azure {
		out = append(out, cloudapi.ModuleStoredAttachment{Module: byID[a.Module], Integration: a.Integration, Azure: true})
	}
	return out, nil
}

func (m *modules) AwsIntegrationDeleted(_ context.Context, _ kernel.AccountID, integration kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.aws = slices.DeleteFunc(m.aws, func(a cloudapi.ModuleAwsAttachment) bool { return a.Integration == integration })
	return nil
}

// TestAccModuleAwsAttachments checks that an AWS integration attaches to
// a module in a stack's place: the external ID names the module's slug,
// the attach is trust-checked with it and stored through the registry,
// a second attach of the integration and a second writer are refused,
// the attachment's space is the module's, its sides change and it
// detaches, and the module's view reads its stored and automatic
// attachments with the module's external IDs.
func TestAccModuleAwsAttachments(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	reg, m := f.bindModule(t, "terraform-aws-vpc", "team", "net")
	deploy := f.create(t, "deploy", "team", integration.Input{})
	other := f.create(t, "other", "team", integration.Input{Worker: true})
	auto := f.create(t, "auto", "acme", integration.Input{
		Worker: true, Labels: []string{integration.AutoattachWrite + "net"}, Autoattach: true,
	})
	read, _, err := f.svc.ExternalID(ctx, f.admin, deploy.ID.String(), "terraform-aws-vpc", true, false)
	if want := "acme@" + deploy.ID.String() + "@terraform-aws-vpc@read"; err != nil || read != want {
		t.Fatalf("external ID %q, %v; want %q", read, err, want)
	}
	f.roles.trusted[deploy.RoleARN] = []string{"acme@" + deploy.ID.String() + "@terraform-aws-vpc@read"}
	a, st, err := f.svc.Attach(ctx, f.admin, "terraform-aws-vpc", deploy.ID.String(), true, false)
	if err != nil || !a.Module || st.ID != m.ID || len(reg.aws) != 1 {
		t.Fatalf("attach %+v %+v %v, registry %+v", a, st, err, reg.aws)
	}
	if got := f.roles.externalIDs(); len(got) != 1 || got[0] != read {
		t.Fatalf("assumed with %v", got)
	}
	if _, _, err := f.svc.Attach(ctx, f.admin, "terraform-aws-vpc", deploy.ID.String(), false, true); !isConflict(err) {
		t.Fatalf("a second attach of one integration: %v", err)
	}
	if _, _, err := f.svc.Attach(ctx, f.admin, "terraform-aws-vpc", other.ID.String(), true, false); !isConflict(err) {
		t.Fatalf("a second reader: %v", err)
	}
	if _, _, err := f.svc.Attach(ctx, f.admin, "absent", other.ID.String(), true, false); !isMissing(err) {
		t.Fatalf("an absent target: %v", err)
	}
	if sp, err := f.svc.AttachmentSpaceOf(ctx, f.acct, a.ID.String()); err != nil || sp != f.sp["team"] {
		t.Fatalf("space %v %v", sp, err)
	}
	if got, err := f.svc.AttachedStack(ctx, f.admin, deploy.ID.String(), a.ID.String()); err != nil || !got.Module {
		t.Fatalf("attached stack %+v %v", got, err)
	}
	page, _, err := f.svc.ModuleAttachable(ctx, f.admin, "terraform-aws-vpc", integration.Page{Limit: 10})
	if err != nil || len(page) != 3 {
		t.Fatalf("attachable %+v %v", page, err)
	}
	if _, _, err := f.svc.ModuleAttachable(ctx, f.admin, "absent", integration.Page{Limit: 10}); !isMissing(err) {
		t.Fatalf("attachable for an absent module: %v", err)
	}
	if _, _, err := f.svc.ModuleAzureAttachable(ctx, f.admin, "absent", integration.Page{Limit: 10}); !isMissing(err) {
		t.Fatalf("Azure attachable for an absent module: %v", err)
	}
	e, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, m.ID)
	if err != nil || len(e.Aws) != 2 || len(e.Azure) != 0 {
		t.Fatalf("effective %+v %v", e, err)
	}
	if got := e.Aws[0]; got.Name != "deploy" || !got.Read || got.Write || got.Auto || got.ExternalID != read {
		t.Errorf("stored %+v", got)
	}
	if got := e.Aws[1]; got.Name != "auto" || got.Read || !got.Write || !got.Auto ||
		got.ID != integration.AutoID(auto.ID, m.ID) {
		t.Errorf("automatic %+v", got)
	}
	if _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, kernel.NewULID()); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("an absent module's integrations: %v", err)
	}
	// The reader reads team alone, so auto, which lives in acme, is left
	// out of what it sees.
	if e, err := f.svc.ModuleIntegrations().Effective(ctx, f.reader, m.ID); err != nil ||
		len(e.Aws) != 1 || e.Aws[0].Name != "deploy" {
		t.Errorf("the reader's view %+v %v", e, err)
	}
	f.roles.trusted[deploy.RoleARN] = append(f.roles.trusted[deploy.RoleARN],
		"acme@"+deploy.ID.String()+"@terraform-aws-vpc@write")
	up, _, err := f.svc.UpdateAttachment(ctx, f.admin, a.ID.String(), true, true)
	if err != nil || !up.Write || !reg.aws[0].Write {
		t.Fatalf("update %+v %v, registry %+v", up, err, reg.aws)
	}
	gone, st, err := f.svc.Detach(ctx, f.admin, a.ID.String())
	if err != nil || gone.ID != a.ID || st.Slug != "terraform-aws-vpc" || len(reg.aws) != 0 {
		t.Fatalf("detach %+v %+v %v, registry %+v", gone, st, err, reg.aws)
	}
	if _, _, err := f.svc.Detach(ctx, f.admin, a.ID.String()); !isMissing(err) {
		t.Fatalf("a second detach: %v", err)
	}
	if _, err := f.svc.Delete(ctx, f.admin, other.ID.String(), kernel.Expect{}); err != nil {
		t.Fatal(err)
	}
}

// TestAccModuleTargetsUnbound checks that until the registry is bound an
// ID that names no stack names nothing.
func TestAccModuleTargetsUnbound(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	i := f.create(t, "deploy", "team", integration.Input{Worker: true})
	if _, _, err := f.svc.Attach(ctx, f.admin, "terraform-aws-vpc", i.ID.String(), true, false); !isMissing(err) {
		t.Fatalf("attach %v", err)
	}
	if _, _, err := f.svc.ModuleAttachable(ctx, f.admin, "terraform-aws-vpc", integration.Page{Limit: 1}); !isMissing(err) {
		t.Fatalf("attachable %v", err)
	}
	if _, err := f.svc.ModuleIntegrations().Effective(ctx, f.admin, kernel.NewULID()); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Fatalf("effective %v", err)
	}
}

func (m *modules) AzureIntegrationDeleted(_ context.Context, _ kernel.AccountID, integration kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.azure = slices.DeleteFunc(m.azure, func(a cloudapi.ModuleAzureAttachment) bool { return a.Integration == integration })
	return nil
}
