package pg_test

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// modules is the registry's side of a module's cloud attachments, in
// memory: the account's modules by slug and the AWS and Azure rows
// stored for them, oldest first.
type modules struct {
	mu    sync.Mutex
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
	if t, ok := m.all[slug]; ok {
		return t, nil
	}
	return cloudapi.ModuleTarget{}, cloudapi.ErrNoModule
}

func (m *modules) Module(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	for _, a := range m.aws {
		if a.ID == id {
			return a, true, nil
		}
	}
	return cloudapi.ModuleAwsAttachment{}, false, nil
}

func (m *modules) AwsAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return m.awsWhere(func(a cloudapi.ModuleAwsAttachment) bool { return a.Integration == integration }), nil
}

func (m *modules) ModuleAws(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	return m.awsWhere(func(a cloudapi.ModuleAwsAttachment) bool { return a.Module == module }), nil
}

func (m *modules) awsWhere(keep func(cloudapi.ModuleAwsAttachment) bool) []cloudapi.ModuleAwsAttachment {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []cloudapi.ModuleAwsAttachment
	for _, a := range m.aws {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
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
	for _, a := range m.azure {
		if a.ID == id {
			return a, true, nil
		}
	}
	return cloudapi.ModuleAzureAttachment{}, false, nil
}

func (m *modules) AzureAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return m.azureWhere(func(a cloudapi.ModuleAzureAttachment) bool { return a.Integration == integration }), nil
}

func (m *modules) ModuleAzure(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	return m.azureWhere(func(a cloudapi.ModuleAzureAttachment) bool { return a.Module == module }), nil
}

func (m *modules) azureWhere(keep func(cloudapi.ModuleAzureAttachment) bool) []cloudapi.ModuleAzureAttachment {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []cloudapi.ModuleAzureAttachment
	for _, a := range m.azure {
		if keep(a) {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(a, b cloudapi.ModuleAzureAttachment) int { return cmp.Compare(a.CreatedAt.UnixNano(), b.CreatedAt.UnixNano()) })
	return out
}

func (m *modules) AwsIntegrationDeleted(_ context.Context, _ kernel.AccountID, integration kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.aws = slices.DeleteFunc(m.aws, func(a cloudapi.ModuleAwsAttachment) bool { return a.Integration == integration })
	return nil
}

func (m *modules) AzureIntegrationDeleted(_ context.Context, _ kernel.AccountID, integration kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.azure = slices.DeleteFunc(m.azure, func(a cloudapi.ModuleAzureAttachment) bool { return a.Integration == integration })
	return nil
}

// awsRow is a module AWS attachment the registry would store.
func awsRow(acct kernel.AccountID, module, integration kernel.ULID, read, write bool) cloudapi.ModuleAwsAttachment {
	return cloudapi.ModuleAwsAttachment{
		Account: acct, ID: kernel.NewULID(), Module: module, Integration: integration,
		Read: read, Write: write, CreatedAt: time.Unix(1_800_000_000, 0),
	}
}
