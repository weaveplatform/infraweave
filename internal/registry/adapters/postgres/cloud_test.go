package postgres_test

import (
	"errors"
	"testing"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
)

// TestAccModuleCloudAttachments checks that a module's AWS and Azure
// attachments are written once per integration, read by ID, by module and
// by integration, change their sides and the Azure one its subscription,
// detach as they were, answer none in another account, and go with their
// integration's delete, and that a store that cannot reach PostgreSQL
// answers kernel.ErrUnavailable.
func TestAccModuleCloudAttachments(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := postgres.New(f.db, keys{})
	now := time.Now().UTC().Truncate(time.Microsecond)
	integration := kernel.NewULID()
	aws := cloudapi.ModuleAwsAttachment{
		Account: f.acct, ID: kernel.NewULID(), Module: f.module, Integration: integration,
		Read: true, CreatedAt: now,
	}
	if err := s.AttachAws(ctx, aws); err != nil {
		t.Fatal(err)
	}
	again := aws
	again.ID = kernel.NewULID()
	if err := s.AttachAws(ctx, again); !errors.Is(err, cloudapi.ErrModuleAttached) {
		t.Fatalf("a second attach = %v, want ErrModuleAttached", err)
	}
	if ok, err := s.UpdateAws(ctx, f.acct, aws.ID, true, true); err != nil || !ok {
		t.Fatalf("update = %t, %v", ok, err)
	}
	got, ok, err := s.AwsAttachment(ctx, f.acct, aws.ID)
	if err != nil || !ok || !got.Write || got.Module != f.module || !got.CreatedAt.Equal(now) {
		t.Fatalf("read %+v, %t, %v", got, ok, err)
	}
	for name, read := range map[string]func() ([]cloudapi.ModuleAwsAttachment, error){
		"AwsAttachments": func() ([]cloudapi.ModuleAwsAttachment, error) { return s.AwsAttachments(ctx, f.acct, integration) },
		"ModuleAws":      func() ([]cloudapi.ModuleAwsAttachment, error) { return s.ModuleAws(ctx, f.acct, f.module) },
	} {
		if all, err := read(); err != nil || len(all) != 1 || all[0].ID != aws.ID {
			t.Errorf("%s = %+v, %v", name, all, err)
		}
	}
	sub := "11111111-2222-3333-4444-000000000002"
	azure := cloudapi.ModuleAzureAttachment{
		Account: f.acct, ID: kernel.NewULID(), Module: f.module, Integration: integration,
		Write: true, CreatedAt: now,
	}
	if err := s.AttachAzure(ctx, azure); err != nil {
		t.Fatal(err)
	}
	azureAgain := azure
	azureAgain.ID = kernel.NewULID()
	if err := s.AttachAzure(ctx, azureAgain); !errors.Is(err, cloudapi.ErrModuleAttached) {
		t.Fatalf("a second Azure attach = %v, want ErrModuleAttached", err)
	}
	if ok, err := s.UpdateAzure(ctx, f.acct, azure.ID, true, true, &sub); err != nil || !ok {
		t.Fatalf("Azure update = %t, %v", ok, err)
	}
	if got, ok, err := s.AzureAttachment(ctx, f.acct, azure.ID); err != nil || !ok || !got.Read ||
		got.SubscriptionID == nil || *got.SubscriptionID != sub {
		t.Fatalf("Azure read %+v, %t, %v", got, ok, err)
	}
	if all, err := s.AzureAttachments(ctx, f.acct, integration); err != nil || len(all) != 1 {
		t.Errorf("AzureAttachments = %+v, %v", all, err)
	}
	if all, err := s.ModuleAzure(ctx, f.acct, f.module); err != nil || len(all) != 1 {
		t.Errorf("ModuleAzure = %+v, %v", all, err)
	}
	other := kernel.NewAccountID()
	if ok, err := s.UpdateAws(ctx, other, aws.ID, true, false); err != nil || ok {
		t.Errorf("another account's update = %t, %v", ok, err)
	}
	if ok, err := s.UpdateAzure(ctx, other, azure.ID, true, false, nil); err != nil || ok {
		t.Errorf("another account's Azure update = %t, %v", ok, err)
	}
	if _, ok, err := s.DetachAws(ctx, other, aws.ID); err != nil || ok {
		t.Errorf("another account's detach = %t, %v", ok, err)
	}
	if _, ok, err := s.AzureAttachment(ctx, other, azure.ID); err != nil || ok {
		t.Errorf("another account's Azure read = %t, %v", ok, err)
	}
	if gone, ok, err := s.DetachAws(ctx, f.acct, aws.ID); err != nil || !ok || gone.ID != aws.ID {
		t.Fatalf("detach %+v, %t, %v", gone, ok, err)
	}
	if gone, ok, err := s.DetachAzure(ctx, f.acct, azure.ID); err != nil || !ok || gone.ID != azure.ID {
		t.Fatalf("Azure detach %+v, %t, %v", gone, ok, err)
	}
	if err := s.AttachAws(ctx, again); err != nil {
		t.Fatal(err)
	}
	if err := s.AttachAzure(ctx, azureAgain); err != nil {
		t.Fatal(err)
	}
	for _, isAzure := range []bool{false, true} {
		pairs, err := s.CloudAttached(ctx, f.acct, isAzure)
		if err != nil || len(pairs) != 1 || pairs[0].Module != f.module || pairs[0].Entity != integration {
			t.Errorf("CloudAttached(azure %t) = %+v, %v", isAzure, pairs, err)
		}
		if pairs, err := s.CloudAttached(ctx, kernel.NewAccountID(), isAzure); err != nil || len(pairs) != 0 {
			t.Errorf("another account's CloudAttached(azure %t) = %+v, %v", isAzure, pairs, err)
		}
	}
	if err := s.IntegrationDeleted(ctx, f.acct, integration, false); err != nil {
		t.Fatal(err)
	}
	if all, err := s.ModuleAws(ctx, f.acct, f.module); err != nil || len(all) != 0 {
		t.Errorf("after the AWS integration's delete, AWS %+v, %v", all, err)
	}
	if all, err := s.ModuleAzure(ctx, f.acct, f.module); err != nil || len(all) != 1 {
		t.Errorf("after the AWS integration's delete, Azure %+v, %v", all, err)
	}
	if err := s.IntegrationDeleted(ctx, f.acct, integration, true); err != nil {
		t.Fatal(err)
	}
	if all, err := s.ModuleAzure(ctx, f.acct, f.module); err != nil || len(all) != 0 {
		t.Errorf("after the Azure integration's delete, Azure %+v, %v", all, err)
	}

	down := postgres.New(unreachable(t), keys{})
	for name, call := range map[string]func() error{
		"AttachAws":          func() error { return down.AttachAws(ctx, aws) },
		"UpdateAws":          func() error { _, err := down.UpdateAws(ctx, f.acct, aws.ID, true, false); return err },
		"DetachAws":          func() error { _, _, err := down.DetachAws(ctx, f.acct, aws.ID); return err },
		"AwsAttachment":      func() error { _, _, err := down.AwsAttachment(ctx, f.acct, aws.ID); return err },
		"AwsAttachments":     func() error { _, err := down.AwsAttachments(ctx, f.acct, integration); return err },
		"AttachAzure":        func() error { return down.AttachAzure(ctx, azure) },
		"UpdateAzure":        func() error { _, err := down.UpdateAzure(ctx, f.acct, azure.ID, true, false, nil); return err },
		"DetachAzure":        func() error { _, _, err := down.DetachAzure(ctx, f.acct, azure.ID); return err },
		"AzureAttachment":    func() error { _, _, err := down.AzureAttachment(ctx, f.acct, azure.ID); return err },
		"ModuleAzure":        func() error { _, err := down.ModuleAzure(ctx, f.acct, f.module); return err },
		"IntegrationDeleted": func() error { return down.IntegrationDeleted(ctx, f.acct, integration, false) },
		"ModuleAws":          func() error { _, err := down.ModuleAws(ctx, f.acct, f.module); return err },
		"AzureAttachments":   func() error { _, err := down.AzureAttachments(ctx, f.acct, integration); return err },
		"CloudAttached":      func() error { _, err := down.CloudAttached(ctx, f.acct, true); return err },
	} {
		if err := call(); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s while PostgreSQL is down = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
