package app

import (
	"context"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// TestAccRegistryCloudAttachmentGuards checks that an AWS integration's
// delete racing a module's attach of it never leaves the module attached
// to an integration that is gone, in either order: the integration's
// delete takes its module attachments with it, as it takes a stack's.
func TestAccRegistryCloudAttachmentGuards(t *testing.T) {
	ctx := t.Context()
	w, urls := newGitRepositoriesWorld(t, "terraform-aws-vpc")
	d, q, acct := w.d, w.q, w.acct
	if _, err := d.Registry.API().ModuleCreate(w.admin, api.ModuleCreateRequestObject{
		Body: &api.ModuleCreateInput{
			Provider: new(api.VCSProviderGIT), Repository: "terraform-aws-vpc", RepositoryURL: new(urls["terraform-aws-vpc"]),
			UpdateInput: api.ModuleUpdateInput{Branch: "main", Space: new("kept")},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var id string
	create := func() {
		t.Helper()
		r, err := d.Cloud.API().AwsIntegrationCreate(w.admin, api.AwsIntegrationCreateRequestObject{
			Body: &api.AwsIntegrationCreateRequest{
				Name: "Deploy", Space: new("kept"), RoleArn: "arn:aws:iam::222222222222:role/deploy",
				GenerateCredentialsInWorker: true, Labels: []string{},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		created, ok := r.(api.AwsIntegrationCreate201JSONResponse)
		if !ok {
			t.Fatalf("the create answered %T", r)
		}
		id = created.Body.Id
	}
	attach := func(ctx context.Context) error {
		r, err := d.Cloud.API().AwsIntegrationAttach(ctx, api.AwsIntegrationAttachRequestObject{
			StackId: "terraform-aws-vpc", AwsIntegrationId: id,
			Body: &api.AwsIntegrationAttachRequest{Write: true},
		})
		if err == nil {
			if _, ok := r.(api.AwsIntegrationAttach200JSONResponse); !ok {
				t.Errorf("the attach answered %T", r)
			}
		}
		return err
	}
	remove := func(ctx context.Context) error {
		_, err := d.Cloud.API().AwsIntegrationDelete(ctx, api.AwsIntegrationDeleteRequestObject{AwsIntegrationId: id})
		return err
	}
	dangling := func() int {
		t.Helper()
		var n int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM module_aws_attachments a
			WHERE a.account_id = $1 AND NOT EXISTS (SELECT FROM aws_integrations i
				WHERE i.account_id = a.account_id AND i.id = a.integration_id)`, acct).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	create()
	if a, r := idRace(t, w, attach, remove); a != nil || r != nil {
		t.Errorf("an attach, then a delete: attach = %v, delete = %v", a, r)
	}
	if n := dangling(); n != 0 {
		t.Errorf("after an attach and a delete, %d module attachments name a deleted integration", n)
	}

	create()
	if r, a := idRace(t, w, remove, attach); r != nil || a == nil {
		t.Errorf("a delete, then an attach: delete = %v, attach = %v", r, a)
	}
	if n := dangling(); n != 0 {
		t.Errorf("after a delete and an attach, %d module attachments name a deleted integration", n)
	}
}
