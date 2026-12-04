package vcsplatform

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/bitbucketdc"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/github"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// ErrPrerequisite reports missing inputs for a required VCS provider.
var ErrPrerequisite = errors.New("missing VCS prerequisite")

// ErrOptionalProvider reports the one provider a suite may skip when its
// prerequisites are absent.
var ErrOptionalProvider = errors.New("optional VCS provider skipped")

type provider struct {
	root        string
	sourceTest  string
	newService  func(platform.Run, Settings) (Provider, error)
	sourceHost  string
	sourceUser  string
	sourceToken string
	hosted      bool
	required    []string
	terraform   map[string]string
	seedUser    string
	credentials []string
}

var providers = map[string]provider{
	"github": { //nolint:gosec // credentials are read by environment variable name
		root: "github", sourceTest: "TestE2EGitHubLab", newService: githubService,
		hosted:     true,
		sourceUser: "LAB_GITHUB_APP_ID", sourceToken: "LAB_GITHUB_APP_PRIVATE_KEY",
		required: []string{"GITHUB_ORGANIZATION", "GITHUB_ADMIN_TOKEN", "GITHUB_APP_ID", "GITHUB_APP_PRIVATE_KEY"},
		terraform: map[string]string{ //nolint:gosec // names of environment variables, not their values
			"TF_VAR_organization": "GITHUB_ORGANIZATION", "TF_VAR_token": "GITHUB_ADMIN_TOKEN", "SEED_TOKEN": "GITHUB_ADMIN_TOKEN",
		},
		seedUser: "x-access-token", credentials: []string{"GITHUB_ADMIN_TOKEN", "GITHUB_APP_PRIVATE_KEY"},
	},
	"gitlab": {root: "gitlab", sourceTest: "TestE2EGitLabLab", newService: gitLabService},
	"bitbucket-cloud": { //nolint:gosec // credentials are read by environment variable name
		root: "bitbucketcloud", sourceTest: "TestE2EBitbucketCloudLab", newService: bitbucketCloudService,
		hosted:     true,
		sourceUser: "LAB_BITBUCKET_CLOUD_EMAIL", sourceToken: "LAB_BITBUCKET_CLOUD_API_TOKEN",
		required: []string{"BITBUCKET_CLOUD_WORKSPACE", "BITBUCKET_CLOUD_PROJECT_KEY", "BITBUCKET_CLOUD_EMAIL", "BITBUCKET_CLOUD_API_TOKEN"},
		terraform: map[string]string{
			"BITBUCKET_USERNAME": "BITBUCKET_CLOUD_EMAIL", "BITBUCKET_PASSWORD": "BITBUCKET_CLOUD_API_TOKEN",
			"TF_VAR_workspace": "BITBUCKET_CLOUD_WORKSPACE", "TF_VAR_project_key": "BITBUCKET_CLOUD_PROJECT_KEY",
			"SEED_TOKEN": "BITBUCKET_CLOUD_API_TOKEN",
		},
		seedUser: "x-bitbucket-api-token-auth", credentials: []string{"BITBUCKET_CLOUD_API_TOKEN"},
	},
	"bitbucket-dc": {
		root: "bitbucketdc", sourceTest: "TestE2EBitbucketDCLab", newService: bitbucketDCService,
		required: []string{"BITBUCKET_DC_LICENSE"}, credentials: []string{"BITBUCKET_DC_LICENSE"},
	},
	"azure-devops": { //nolint:gosec // credentials are read by environment variable name
		root: "azuredevops", sourceTest: "TestE2EAzureDevOpsLab", newService: azureDevOpsService,
		hosted:     true,
		sourceHost: "LAB_AZURE_DEVOPS_ORGANIZATION_URL", sourceToken: "LAB_AZURE_DEVOPS_PAT",
		required: []string{"AZURE_DEVOPS_ORGANIZATION_URL", "AZURE_DEVOPS_PROJECT", "AZURE_DEVOPS_PAT"},
		terraform: map[string]string{ //nolint:gosec // names of environment variables, not their values
			"AZDO_ORG_SERVICE_URL": "AZURE_DEVOPS_ORGANIZATION_URL", "TF_VAR_project": "AZURE_DEVOPS_PROJECT",
			"AZDO_PERSONAL_ACCESS_TOKEN": "AZURE_DEVOPS_PAT", "SEED_TOKEN": "AZURE_DEVOPS_PAT",
		},
		seedUser: "pat", credentials: []string{"AZURE_DEVOPS_PAT"},
	},
}

// Names returns the provider names the Go VCS platform can run.
func Names() []string { return slices.Sorted(maps.Keys(providers)) }

func providerValue(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], name+"="); ok {
			return value
		}
	}
	return ""
}

func githubService(r platform.Run, s Settings) (Provider, error) {
	return github.New(r.Directory, func(name string) string { return providerValue(s.Env, name) }), nil
}

func bitbucketCloudService(r platform.Run, s Settings) (Provider, error) {
	return bitbucketcloud.New(r.Directory, bitbucketcloud.Settings{
		Workspace: providerValue(s.Env, "LAB_BITBUCKET_CLOUD_WORKSPACE"), Project: providerValue(s.Env, "LAB_BITBUCKET_CLOUD_PROJECT_KEY"),
		Email: providerValue(s.Env, "LAB_BITBUCKET_CLOUD_EMAIL"), Token: providerValue(s.Env, "LAB_BITBUCKET_CLOUD_API_TOKEN"),
	}), nil
}

func bitbucketDCService(r platform.Run, s Settings) (Provider, error) {
	fixture, err := bitbucketdc.New(r, bitbucketdc.Settings{
		Docker: s.Docker, License: providerValue(s.Env, "LAB_BITBUCKET_DC_LICENSE"), Runner: s.Runner, Env: s.Env,
	})
	if err != nil {
		return nil, fmt.Errorf("construct local provider fixture: %w", err)
	}
	return fixture, nil
}

func azureDevOpsService(r platform.Run, s Settings) (Provider, error) {
	fixture, err := azuredevops.New(r.Directory, azuredevops.Settings{
		Organization: providerValue(s.Env, "LAB_AZURE_DEVOPS_ORGANIZATION_URL"),
		Project:      providerValue(s.Env, "LAB_AZURE_DEVOPS_PROJECT"), Token: providerValue(s.Env, "LAB_AZURE_DEVOPS_PAT"),
	})
	if err != nil {
		return nil, fmt.Errorf("construct hosted provider fixture: %w", err)
	}
	return fixture, nil
}

func (p provider) environment(name string, base, optional []string, redactor *evidence.Redactor) ([]string, error) {
	if base == nil {
		base = os.Environ()
	}
	values := make(map[string]string, len(base))
	for _, kv := range base {
		key, value, ok := strings.Cut(kv, "=")
		if ok {
			values[key] = value
		}
	}
	var missing []string
	for _, key := range p.required {
		if strings.TrimSpace(values["LAB_"+key]) == "" {
			missing = append(missing, "VCS_"+key)
		}
	}
	if len(missing) > 0 {
		reason := ErrPrerequisite
		if name == "bitbucket-dc" && slices.Contains(optional, p.root) {
			reason = ErrOptionalProvider
		}
		return nil, fmt.Errorf("%w: %s requires %s", reason, name, strings.Join(missing, ", "))
	}
	for _, key := range p.credentials {
		redactor.Secret(values["LAB_"+key], "[redacted VCS credential]")
	}
	for target, source := range p.terraform {
		values[target] = values["LAB_"+source]
	}
	if p.seedUser != "" {
		values["SEED_USER"] = p.seedUser
	}
	env := make([]string, 0, len(values))
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if !strings.HasPrefix(key, "LAB_") {
			env = append(env, key+"="+values[key])
		}
	}
	return env, nil
}
