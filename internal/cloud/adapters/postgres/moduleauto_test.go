package postgres_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// TestAccModuleLabelAttachments checks that an integration's autoattach
// labels attach it to a module in its reach as they attach it to a stack:
// an AWS integration lists the module among its attachments for the side
// its label names; a federated credential Azure integration's application
// trusts the module's test runs once its label attaches it for write; a
// worker identity one trusts the identity of the module's pool; and a
// module outside the integration's reach, or not carrying the label,
// stays unattached. A registry that fails fails the read.
func TestAccModuleLabelAttachments(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	const oid = "aaaaaaaa-0000-0000-0000-000000000004"
	pool := f.pools.declare("blue", managed(oid))
	reg, m := f.bindModule(t, "terraform-aws-vpc", "app", "net")
	m.WorkerPool = &pool
	reg.all[m.Slug] = m
	unlabelled := m
	unlabelled.ID, unlabelled.Slug, unlabelled.Labels = kernel.NewULID(), "terraform-aws-dns", nil
	reg.all[unlabelled.Slug] = unlabelled
	outside := m
	outside.ID, outside.Slug, outside.Space = kernel.NewULID(), "terraform-aws-iam", f.sp["hidden"]
	reg.all[outside.Slug] = outside
	modulesOf := func(all []integration.Attachment) []string {
		var out []string
		for _, a := range all {
			if a.Module && a.Auto {
				side := "r"
				if a.Write {
					side = "w"
				}
				out = append(out, a.Stack.String()+":"+side)
			}
		}
		return out
	}

	aws := f.create(t, "auto", "team", integration.Input{
		Worker: true, Labels: []string{integration.AutoattachRead + "net"}, Autoattach: true,
	})
	all, err := f.svc.AttachedTo(ctx, aws)
	if got := modulesOf(all); err != nil || !slices.Equal(got, []string{m.ID.String() + ":r"}) {
		t.Errorf("the AWS integration attaches by label to %v, %v; want the labelled module for read", got, err)
	}

	federated := f.createAzure(t, "fed", "team", integration.AzureInput{
		Credential: integration.CredentialFederated, Labels: []string{integration.AutoattachWrite + "net"}, Autoattach: true,
		DefaultSubscription: ptr(sub1),
	})
	all, err = f.svc.AzureAttachedTo(ctx, federated)
	if got := modulesOf(all); err != nil || !slices.Equal(got, []string{m.ID.String() + ":w"}) {
		t.Errorf("the federated integration attaches by label to %v, %v; want the labelled module for write", got, err)
	}
	var trusted []string
	for _, c := range f.apps.credsOf(federated.ObjectID) {
		if strings.Contains(c.Subject, ":module:") {
			trusted = append(trusted, c.Subject)
		}
	}
	if len(trusted) != 1 || !strings.Contains(trusted[0], ":module:terraform-aws-vpc:") {
		t.Errorf("the federated application trusts the modules' runs %v, want the labelled module's test runs", trusted)
	}

	worker := f.createAzure(t, "worker", "team", integration.AzureInput{
		Credential: integration.CredentialWorkerIdentity, Labels: []string{integration.Autoattach + "net"}, Autoattach: true,
		DefaultSubscription: ptr(sub1),
	})
	if got := f.subjects(worker.ObjectID); !slices.Equal(got, []string{oid}) {
		t.Errorf("the worker identity application trusts %v, want the identity of the labelled module's pool", got)
	}

	reg.err = errBroken
	if _, err := f.svc.AttachedTo(ctx, aws); !errors.Is(err, errBroken) {
		t.Errorf("the attachments with the registry down: %v", err)
	}
}
