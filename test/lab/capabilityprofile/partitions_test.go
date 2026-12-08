package capabilityprofile_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	gherkin "github.com/cucumber/gherkin/go/v42"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func partitions(t *testing.T) *capabilityprofile.Partitions {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c.Partitions()
}

// scenarioTags parses every feature under dir and returns each scenario's
// tags, its feature's included, keyed by "path: scenario", the path below dir.
func scenarioTags(t *testing.T, dir string) map[string][]string {
	t.Helper()
	var paths []string
	err := repofiles.Walk(t, dir, func(p string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".feature") {
			paths = append(paths, p)
		}
		return err
	})
	if err != nil || len(paths) == 0 {
		t.Fatalf("no features in %s: %v", dir, err)
	}
	out := map[string][]string{}
	for _, p := range paths {
		f, err := repofiles.Open(t, p)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := gherkin.ParseGherkinDocument(f, (&messages.Incrementing{}).NewId)
		_ = f.Close()
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, pk := range gherkin.Pickles(*doc, p, (&messages.Incrementing{}).NewId) {
			var tags []string
			for _, tg := range pk.Tags {
				tags = append(tags, tg.Name)
			}
			rel, _ := filepath.Rel(dir, p)
			out[filepath.ToSlash(rel)+": "+pk.Name] = tags
		}
	}
	return out
}

// TestUnitFeaturePartitions holds every scenario of the acceptance features
// to the partitions: a tag no partition lists would leave its scenario in no
// CI job, or in one without its dependency.
//
// ref: decision 0016
func TestUnitFeaturePartitions(t *testing.T) {
	p := partitions(t)
	for name, tags := range scenarioTags(t, "test/acceptance/features") {
		if _, err := p.Place(tags); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	unlisted := 0
	for name, tags := range scenarioTags(t, "test/lab/capabilityprofile/testdata/partitions") {
		if _, err := p.Place(tags); errors.Is(err, capabilityprofile.ErrUnlistedTag) {
			unlisted++
		} else if err != nil || name != "unlisted.feature: A listed scenario" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if unlisted != 1 {
		t.Errorf("the fixture's unlisted tag fails %d scenarios, want 1", unlisted)
	}
}

func TestUnitPlace(t *testing.T) {
	p := partitions(t)
	for _, tc := range []struct {
		tags []string
		want string
	}{
		{nil, "core"},
		{[]string{"@identity", "@postgres"}, "identity"},
		{[]string{"@identity", "@oidc"}, "identity"},
		{[]string{"@identity", "@saml", "@postgres"}, "identity"},
		{[]string{"@saml"}, "core"},
		{[]string{"@identity", "@terraform"}, "terraform"},
		{[]string{"@identity", "@vcs"}, "integrations"},
		{[]string{"@terraform-plans", "@plan-sanitization", "@terraform", "@docker"}, "terraform-plans"},
		{[]string{"@terraform-vcs", "@terraform", "@github", "@docker"}, "terraform-vcs"},
		{[]string{"@plan-sanitization", "@postgres"}, "core"},
		{[]string{"@policy-check", "@postgres"}, "core"},
		{[]string{"@plan-sanitization", "@terraform", "@docker"}, "terraform"},
		{[]string{"@plan-sanitization", "@tofu", "@docker"}, "runs"},
		{[]string{"@run-credentials", "@postgres", "@vcs", "@docker", "@tofu", "@oidc"}, "run-credentials"},
		{[]string{"@run-credentials", "@terraform", "@docker"}, "terraform"},
		{[]string{"@run-credentials", "@vcs-lab"}, "vcs-lab"},
		{[]string{"@plan-sanitization", "@vcs"}, "integrations"},
		{[]string{"@op:stacks", "@case:denial", "@quarantine"}, "core"},
		{[]string{"@postgres"}, "core"},
		{[]string{"@oidc", "@objectstore"}, "core"},
		{[]string{"@postgres", "@vault"}, "core"},
		{[]string{"@postgres", "@terraform"}, "terraform"},
		{[]string{"@runtime-config-reject", "@terraform"}, "terraform"},
		{[]string{"@terraform", "@docker", "@tofu"}, "terraform"},
		{[]string{"@runtime-config-reject", "@tofu"}, "runs"},
		{[]string{"@vcs", "@postgres"}, "integrations"},
		{[]string{"@webhook-controls", "@gitlab", "@postgres"}, "integrations"},
		{[]string{"@webhook-controls", "@postgres"}, "core"},
		{[]string{"@vcs", "@tofu"}, "runs"},
		{[]string{"@postgres", "@vcs", "@terragrunt"}, "runs"},
		{[]string{"@postgres", "@vcs", "@docker"}, "runs"},
		{[]string{"@ai"}, "integrations"},
		{[]string{"@provider:resource:spacelift_stack", "@terraform"}, "terraform"},
		{[]string{"@postgres", "@vcs", "@vcs-lab", "@lab:gitlab"}, "vcs-lab"},
		{[]string{"@postgres", "@kubernetes", "@kubernetes-lab"}, "kubernetes-lab"},
		{[]string{"@terraform", "@kubernetes-lab"}, "kubernetes-lab"},
		{[]string{"@vcs-lab", "@kubernetes-lab"}, "vcs-lab"},
		{[]string{"@postgres", "@managed-cloud-workers"}, "managed-cloud-workers"},
		{[]string{"@kubernetes-lab", "@managed-cloud-workers"}, "kubernetes-lab"},
		{[]string{"@oidc", "@postgres", "@scim-compliance"}, "scim-compliance"},
	} {
		got, err := p.Place(tc.tags)
		if err != nil || got != tc.want {
			t.Errorf("Place(%q) = %q, %v; want %q", tc.tags, got, err, tc.want)
		}
	}
	if _, err := p.Place([]string{"@postgres", "@redis"}); !errors.Is(err, capabilityprofile.ErrUnlistedTag) {
		t.Errorf("an unlisted tag placed: %v", err)
	}
}

// The partitions keep the order and tags the acceptance jobs and the FIPS
// matrix are built from.
func TestUnitPartitionOrder(t *testing.T) {
	p := partitions(t)
	want := "vcs-lab kubernetes-lab managed-cloud-workers scim-compliance " +
		"terraform-plans terraform-vcs terraform run-credentials runs integrations identity core"
	if got := strings.Join(p.Names(), " "); got != want {
		t.Errorf("partitions = %s; want %s", got, want)
	}
	if len(p.Exempt.Tags) != 34 || len(p.Exempt.Prefixes) != 5 {
		t.Errorf("exempt lists %d tags and %d prefixes; want 34 and 5", len(p.Exempt.Tags), len(p.Exempt.Prefixes))
	}
}
