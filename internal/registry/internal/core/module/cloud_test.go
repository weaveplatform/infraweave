package module_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// cloudStore is store with the module AWS and Azure attachment rows, by
// ID, and the module and integration pairs CloudAttached answers, by
// whether they are Azure ones, failing AttachAws and CloudAttached when
// that method is in fail.
type cloudStore struct {
	*store

	aws   map[kernel.ULID]cloudapi.ModuleAwsAttachment
	azure map[kernel.ULID]cloudapi.ModuleAzureAttachment
	cloud map[bool][]port.Pair
}

func (s *cloudStore) CloudAttached(_ context.Context, _ kernel.AccountID, azure bool) ([]port.Pair, error) {
	if err := s.err("CloudAttached"); err != nil {
		return nil, err
	}
	return s.cloud[azure], nil
}

func (s *cloudStore) AttachAws(_ context.Context, a cloudapi.ModuleAwsAttachment) error {
	if err := s.err("AttachAws"); err != nil {
		return err
	}
	s.aws[a.ID] = a
	return nil
}

func (s *cloudStore) UpdateAws(_ context.Context, _ kernel.AccountID, id kernel.ULID, read, write bool) (bool, error) {
	a, ok := s.aws[id]
	a.Read, a.Write = read, write
	if ok {
		s.aws[id] = a
	}
	return ok, nil
}

func (s *cloudStore) DetachAws(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	a, ok := s.aws[id]
	delete(s.aws, id)
	return a, ok, nil
}

func (s *cloudStore) AwsAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error) {
	a, ok := s.aws[id]
	return a, ok, nil
}

func (s *cloudStore) AwsAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	var out []cloudapi.ModuleAwsAttachment
	for _, a := range s.aws {
		if a.Integration == integration {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *cloudStore) ModuleAws(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error) {
	var out []cloudapi.ModuleAwsAttachment
	for _, a := range s.aws {
		if a.Module == module {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *cloudStore) AttachAzure(_ context.Context, a cloudapi.ModuleAzureAttachment) error {
	s.azure[a.ID] = a
	return nil
}

func (s *cloudStore) UpdateAzure(_ context.Context, _ kernel.AccountID, id kernel.ULID, read, write bool, sub *string) (bool, error) {
	a, ok := s.azure[id]
	a.Read, a.Write, a.SubscriptionID = read, write, sub
	if ok {
		s.azure[id] = a
	}
	return ok, nil
}

func (s *cloudStore) DetachAzure(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	a, ok := s.azure[id]
	delete(s.azure, id)
	return a, ok, nil
}

func (s *cloudStore) AzureAttachment(_ context.Context, _ kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error) {
	a, ok := s.azure[id]
	return a, ok, nil
}

func (s *cloudStore) AzureAttachments(_ context.Context, _ kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	var out []cloudapi.ModuleAzureAttachment
	for _, a := range s.azure {
		if a.Integration == integration {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *cloudStore) ModuleAzure(_ context.Context, _ kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error) {
	var out []cloudapi.ModuleAzureAttachment
	for _, a := range s.azure {
		if a.Module == module {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *cloudStore) IntegrationDeleted(_ context.Context, _ kernel.AccountID, integration kernel.ULID, azure bool) error {
	for id, a := range s.aws {
		if !azure && a.Integration == integration {
			delete(s.aws, id)
		}
	}
	for id, a := range s.azure {
		if azure && a.Integration == integration {
			delete(s.azure, id)
		}
	}
	return nil
}

// TestUnitCloudAttachmentsKeepRows checks that the cloud domain's module
// attachments are written to and read from the registry's store as the
// cloud domain hands them over: an AWS and an Azure row attach, change
// their sides and the Azure one its subscription, read by ID, by module
// and by integration, and leave with their integration's delete, each
// kind alone, or with a detach that answers the row as it was; a failing
// write fails.
func TestUnitCloudAttachmentsKeepRows(t *testing.T) {
	t.Parallel()
	cs := &cloudStore{aws: map[kernel.ULID]cloudapi.ModuleAwsAttachment{}, azure: map[kernel.ULID]cloudapi.ModuleAzureAttachment{}}
	f := newFixture(t, func(d *module.Deps) { cs.store = d.Store.(*store); d.Store = cs })
	ctx := t.Context()
	acct := f.p.AccountID
	m := f.create(t, "vpc", false)
	c := f.svc.CloudAttachments()
	integration := kernel.NewULID()
	aws := cloudapi.ModuleAwsAttachment{Account: acct, ID: kernel.NewULID(), Module: m.ID, Integration: integration, Read: true}
	azure := cloudapi.ModuleAzureAttachment{Account: acct, ID: kernel.NewULID(), Module: m.ID, Integration: integration, Write: true}
	if err := c.AttachAws(ctx, aws); err != nil {
		t.Fatal(err)
	}
	if err := c.AttachAzure(ctx, azure); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.UpdateAws(ctx, acct, aws.ID, true, true); !ok || err != nil {
		t.Fatalf("UpdateAws = %t, %v", ok, err)
	}
	sub := "11111111-2222-3333-4444-000000000002"
	if ok, err := c.UpdateAzure(ctx, acct, azure.ID, true, true, &sub); !ok || err != nil {
		t.Fatalf("UpdateAzure = %t, %v", ok, err)
	}
	if got, ok, err := c.AwsAttachment(ctx, acct, aws.ID); !ok || err != nil || !got.Write {
		t.Errorf("AwsAttachment = %+v, %t, %v", got, ok, err)
	}
	if got, ok, err := c.AzureAttachment(ctx, acct, azure.ID); !ok || err != nil || !got.Read || *got.SubscriptionID != sub {
		t.Errorf("AzureAttachment = %+v, %t, %v", got, ok, err)
	}
	if all, err := c.AwsAttachments(ctx, acct, integration); len(all) != 1 || err != nil {
		t.Errorf("AwsAttachments = %+v, %v", all, err)
	}
	if all, err := c.ModuleAws(ctx, acct, m.ID); len(all) != 1 || err != nil {
		t.Errorf("ModuleAws = %+v, %v", all, err)
	}
	if all, err := c.AzureAttachments(ctx, acct, integration); len(all) != 1 || err != nil {
		t.Errorf("AzureAttachments = %+v, %v", all, err)
	}
	if all, err := c.ModuleAzure(ctx, acct, m.ID); len(all) != 1 || err != nil {
		t.Errorf("ModuleAzure = %+v, %v", all, err)
	}
	if err := c.AwsIntegrationDeleted(ctx, acct, integration); err != nil || len(cs.aws) != 0 || len(cs.azure) != 1 {
		t.Errorf("after the AWS integration's delete: %d AWS, %d Azure, %v", len(cs.aws), len(cs.azure), err)
	}
	if err := c.AzureIntegrationDeleted(ctx, acct, integration); err != nil || len(cs.azure) != 0 {
		t.Errorf("after the Azure integration's delete: %d Azure, %v", len(cs.azure), err)
	}
	if err := c.AttachAws(ctx, aws); err != nil {
		t.Fatal(err)
	}
	if err := c.AttachAzure(ctx, azure); err != nil {
		t.Fatal(err)
	}
	if gone, ok, err := c.DetachAws(ctx, acct, aws.ID); !ok || err != nil || gone.ID != aws.ID {
		t.Errorf("DetachAws = %+v, %t, %v", gone, ok, err)
	}
	if gone, ok, err := c.DetachAzure(ctx, acct, azure.ID); !ok || err != nil || gone.ID != azure.ID {
		t.Errorf("DetachAzure = %+v, %t, %v", gone, ok, err)
	}
	cs.fail["AttachAws"] = true
	if err := c.AttachAws(ctx, aws); !errors.Is(err, errDown) {
		t.Errorf("AttachAws with the store down = %v", err)
	}
}

// TestUnitCloudAttachmentsReadModules checks that the cloud domain reads
// a module by slug and by ID, and the modules in spaces, with their space,
// labels and worker pool, an
// absent one as cloudapi.ErrNoModule; that Stored answers every AWS and
// Azure attachment with its module, reading each module once; and that a
// failing read fails each.
func TestUnitCloudAttachmentsReadModules(t *testing.T) {
	t.Parallel()
	cs := &cloudStore{cloud: map[bool][]port.Pair{}}
	f := newFixture(t, func(d *module.Deps) { cs.store = d.Store.(*store); d.Store = cs })
	ctx := t.Context()
	pooled := f.create(t, "vpc", true)
	bare := f.create(t, "dns", false)
	c := f.svc.CloudAttachments()

	got, err := c.Target(ctx, f.p.AccountID, pooled.Slug)
	if err != nil || got.ID != pooled.ID || got.Space != f.team || got.WorkerPool == nil || *got.WorkerPool != f.pool {
		t.Fatalf("Target = %+v, %v", got, err)
	}
	if got, err := c.Module(ctx, f.p.AccountID, bare.ID); err != nil || got.Slug != bare.Slug || got.WorkerPool != nil {
		t.Fatalf("Module = %+v, %v", got, err)
	}
	if _, err := c.Target(ctx, f.p.AccountID, "absent"); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("Target of an absent module = %v", err)
	}
	if _, err := c.Module(ctx, f.p.AccountID, kernel.NewULID()); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("Module of an absent module = %v", err)
	}

	in, err := c.InSpaces(ctx, f.p.AccountID, []kernel.ULID{f.team})
	if err != nil || len(in) != 2 || !slices.ContainsFunc(in, func(t cloudapi.ModuleTarget) bool {
		return t.ID == pooled.ID && t.WorkerPool != nil && *t.WorkerPool == f.pool
	}) {
		t.Fatalf("InSpaces(team) = %+v, %v", in, err)
	}
	if in, err := c.InSpaces(ctx, f.p.AccountID, []kernel.ULID{kernel.NewULID()}); err != nil || len(in) != 0 {
		t.Errorf("InSpaces of a space without modules = %+v, %v", in, err)
	}

	aws, azure := kernel.NewULID(), kernel.NewULID()
	cs.cloud[false] = []port.Pair{{Module: pooled.ID, Entity: aws}, {Module: bare.ID, Entity: aws}}
	cs.cloud[true] = []port.Pair{{Module: pooled.ID, Entity: azure}}
	before := f.store.byID
	all, err := c.Stored(ctx, f.p.AccountID)
	if err != nil || len(all) != 3 {
		t.Fatalf("Stored = %+v, %v", all, err)
	}
	if all[0].Module.ID != pooled.ID || all[0].Integration != aws || all[0].Azure ||
		all[1].Module.Slug != bare.Slug || all[2].Module.ID != pooled.ID || all[2].Integration != azure || !all[2].Azure {
		t.Errorf("Stored = %+v", all)
	}
	if reads := f.store.byID - before; reads != 2 {
		t.Errorf("Stored read modules %d times, want once each", reads)
	}

	f.store.fail["InSpaces"] = true
	if _, err := c.InSpaces(ctx, f.p.AccountID, []kernel.ULID{f.team}); !errors.Is(err, errDown) {
		t.Errorf("InSpaces with the store down = %v", err)
	}
	f.store.fail["ByID"] = true
	if _, err := c.Stored(ctx, f.p.AccountID); !errors.Is(err, errDown) {
		t.Errorf("Stored with the module read down = %v", err)
	}
	f.store.fail["CloudAttached"] = true
	if _, err := c.Stored(ctx, f.p.AccountID); !errors.Is(err, errDown) {
		t.Errorf("Stored with the attachments read down = %v", err)
	}
}
