package vcsplatform

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

func TestUnitRegisteredProvidersCanBeConstructedWithoutContactingTheirServices(t *testing.T) {
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			run := platform.Run{Owner: journal.NewOwner(), Directory: t.TempDir()}
			s := Settings{Env: []string{"LAB_AZURE_DEVOPS_ORGANIZATION_URL=https://azure.example.test/organization"}}
			fixture, err := providers[name].newService(run, s)
			if err != nil || fixture == nil {
				t.Fatalf("construct %s fixture: %v", name, err)
			}
		})
	}
	run := platform.Run{Owner: "invalid"}
	for _, name := range []string{"gitlab", "bitbucket-dc", "azure-devops"} {
		if _, err := providers[name].newService(run, Settings{}); err == nil {
			t.Errorf("%s accepted malformed fixture settings", name)
		}
	}
}

func TestUnitProviderPrerequisitesOnlySkipOptionalBitbucketDataCenter(t *testing.T) {
	for name, p := range providers {
		t.Run(name, func(t *testing.T) {
			_, err := p.environment(name, []string{}, []string{"bitbucketdc"}, &evidence.Redactor{})
			switch name {
			case "gitlab":
				if err != nil {
					t.Errorf("GitLab creates its own credentials: %v", err)
				}
			case "bitbucket-dc":
				if !errors.Is(err, ErrOptionalProvider) || !strings.Contains(err.Error(), "VCS_BITBUCKET_DC_LICENSE") {
					t.Errorf("optional Bitbucket Data Center = %v", err)
				}
				if _, err := p.environment(name, []string{}, nil, &evidence.Redactor{}); !errors.Is(err, ErrPrerequisite) {
					t.Errorf("required Bitbucket Data Center = %v", err)
				}
			default:
				if !errors.Is(err, ErrPrerequisite) {
					t.Fatalf("required provider = %v", err)
				}
				for _, key := range p.required {
					if !strings.Contains(err.Error(), "VCS_"+key) {
						t.Errorf("missing prerequisite name %s", key)
					}
				}
			}
		})
	}
}

func TestUnitProviderEnvironmentPassesOnlyTheStageCredentials(t *testing.T) {
	redactor := &evidence.Redactor{}
	env, err := providers["github"].environment("github", []string{
		"PATH=/bin",
		"LAB_GITHUB_ORGANIZATION=example",
		"LAB_GITHUB_ADMIN_TOKEN=example-provider-token",
		"LAB_GITHUB_APP_ID=1",
		"LAB_GITHUB_APP_PRIVATE_KEY=example-app-key",
		"LAB_AZURE_DEVOPS_PAT=example-unrelated-secret",
		"SEED_USER=wrong",
	}, nil, redactor)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"PATH=/bin", "TF_VAR_organization=example", "TF_VAR_token=example-provider-token",
		"SEED_USER=x-access-token", "SEED_TOKEN=example-provider-token",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("stage environment is missing %s", strings.SplitN(want, "=", 2)[0])
		}
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "LAB_") || strings.Contains(kv, "example-unrelated-secret") {
			t.Error("a workflow credential leaked into the stage environment")
		}
	}
	if strings.Contains(redactor.Redact("Terraform: example-provider-token"), "example-provider-token") {
		t.Error("the stage's token was not redacted")
	}
}
