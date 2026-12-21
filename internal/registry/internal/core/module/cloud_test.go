package module_test

import (
	"context"
	"errors"
	"testing"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// cloudStore is store with the module AWS and Azure attachments of cloud,
// by whether they are Azure ones, failing CloudAttached when that method
// is in fail.
type cloudStore struct {
	*store

	cloud map[bool][]port.Pair
}

func (s *cloudStore) CloudAttached(_ context.Context, _ kernel.AccountID, azure bool) ([]port.Pair, error) {
	if err := s.err("CloudAttached"); err != nil {
		return nil, err
	}
	return s.cloud[azure], nil
}

// TestUnitCloudAttachmentsReadModules checks that the cloud domain reads
// a module by slug and by ID with its space, labels and worker pool, an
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

	f.store.fail["ByID"] = true
	if _, err := c.Stored(ctx, f.p.AccountID); !errors.Is(err, errDown) {
		t.Errorf("Stored with the module read down = %v", err)
	}
	f.store.fail["CloudAttached"] = true
	if _, err := c.Stored(ctx, f.p.AccountID); !errors.Is(err, errDown) {
		t.Errorf("Stored with the attachments read down = %v", err)
	}
}
