package managedcloudplatform_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	vcsgitlab "github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
)

// cloudVersionControlProviders are the providers a cloud run reaches,
// gitlab in its attached form, and a container provider no cloud run
// reaches.
func cloudVersionControlProviders() hostedvcsproviders.Cloud {
	return hostedvcsproviders.Cloud{Registry: hostedvcsproviders.MustRegistry(
		github.Provider{}, vcsgitlab.Provider{}, bitbucketcloud.Provider{}, azuredevops.Provider{}, bitbucketdatacenter.Provider{},
	)}
}

func TestUnitPreflightNamesEveryMissingProviderVariable(t *testing.T) {
	l := newLab(t)
	for _, name := range []string{
		bitbucketcloud.EnvWorkspace, bitbucketcloud.EnvProjectKey, bitbucketcloud.EnvEmail, bitbucketcloud.EnvAPIToken,
		azuredevops.EnvOrganizationURL, azuredevops.EnvProject, azuredevops.EnvPAT, vcsgitlab.EnvGroup, vcsgitlab.EnvToken,
	} {
		delete(l.variables, name)
	}
	rv := l.review(t)
	if rv.Passed || rv.VersionControlProviders["github"] != managedcloudplatform.OK {
		t.Fatalf("review %+v", rv.VersionControlProviders)
	}
	want := map[string][]string{
		"bitbucket-cloud": {bitbucketcloud.EnvWorkspace, bitbucketcloud.EnvProjectKey, bitbucketcloud.EnvEmail, bitbucketcloud.EnvAPIToken},
		"azure-devops":    {azuredevops.EnvOrganizationURL, azuredevops.EnvProject, azuredevops.EnvPAT},
		"gitlab":          {vcsgitlab.EnvGroup, vcsgitlab.EnvToken},
	}
	lines := rv.Lines()
	for provider, variables := range want {
		i := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, provider+": ") })
		if i < 0 {
			t.Errorf("no problem names %s: %v", provider, lines)
			continue
		}
		if !strings.Contains(lines[i], strings.Join(variables, ", ")) {
			t.Errorf("%s: %q; want each of %v", provider, lines[i], variables)
		}
	}
	if _, err := l.platform.Preflight(t.Context(), l.run); err == nil {
		t.Error("a preflight without the providers' variables passed")
	}
	// The run narrowed to github needs github's variables alone.
	l.platform.Settings.VersionControlProviders = []string{"github"}
	if rv := l.review(t); !rv.Passed || len(rv.VersionControlProviders) != 1 {
		t.Errorf("a run narrowed to github: %v", rv.Lines())
	}
	// A run that does not select vcs-provider-integration needs none.
	l.platform.Settings.VersionControlProviders = nil
	l.platform.Settings.CapabilityProfiles = []string{"cross-cloud-workers"}
	if rv := l.review(t); !rv.Passed || rv.VersionControlProviders != nil {
		t.Errorf("a run without vcs-provider-integration: %v", rv.Lines())
	}
}

func TestUnitPreflightRefusesAContainerProviderOnACloud(t *testing.T) {
	l := newLab(t)
	l.platform.Settings.VersionControlProviders = []string{"bitbucket-data-center"}
	rv := l.review(t)
	if rv.Passed || !slices.ContainsFunc(rv.Lines(), func(line string) bool {
		return strings.Contains(line, "no version-control-provider root for bitbucket-data-center")
	}) {
		t.Errorf("a cloud run of bitbucket-data-center: %v", rv.Lines())
	}
	l.platform.Settings.VersionControlProviders = nil
	l.platform.VersionControlProviders = nil
	if rv := l.review(t); rv.Passed || !strings.Contains(strings.Join(rv.Lines(), "\n"), "no version control provider is registered") {
		t.Errorf("a run without version control providers: %v", rv.Lines())
	}
	if err := cloudVersionControlProviders().Admit("bitbucket-data-center", "aws", func(string) string { return "set" }); err == nil ||
		!strings.Contains(err.Error(), "aws hosting environment") {
		t.Errorf("Admit a container provider = %v", err)
	}
}
