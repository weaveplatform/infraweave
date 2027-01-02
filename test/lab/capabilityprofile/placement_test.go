package capabilityprofile_test

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	gherkin "github.com/cucumber/gherkin/go/v42"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

func placement(t *testing.T) *capabilityprofile.Placement {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c.Placement()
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

// TestUnitEveryGherkinTagIsPlaced holds every scenario of the acceptance
// features to gherkin-placement.yaml: a tag no placement group lists would
// leave its scenario in no CI job, or in one without its dependency.
//
// ref: decision 0016
func TestUnitEveryGherkinTagIsPlaced(t *testing.T) {
	p := placement(t)
	for name, tags := range scenarioTags(t, "test/acceptance/features") {
		if _, err := p.Place(tags); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	unlisted := 0
	for name, tags := range scenarioTags(t, "test/lab/capabilityprofile/testdata/placement") {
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
	p := placement(t)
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
		{[]string{"@run-credentials", "@vcs-provider-integration"}, "vcs-provider-integration"},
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
		{[]string{"@postgres", "@vcs", "@vcs-provider-integration", "@version-control-provider:gitlab"}, "vcs-provider-integration"},
		{[]string{"@postgres", "@kubernetes", "@kubernetes-worker-execution"}, "kubernetes-worker-execution"},
		{[]string{"@terraform", "@kubernetes-worker-execution"}, "kubernetes-worker-execution"},
		{[]string{"@vcs-provider-integration", "@kubernetes-worker-execution"}, "vcs-provider-integration"},
		{[]string{"@postgres", "@cross-cloud-workers"}, "cross-cloud-workers"},
		{[]string{"@kubernetes-worker-execution", "@cross-cloud-workers"}, "kubernetes-worker-execution"},
		{[]string{"@oidc", "@postgres", "@scim-protocol-compliance"}, "scim-protocol-compliance"},
		{[]string{"@policy-workflows", "@postgres", "@bitbucket-data-center"}, "integrations"},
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

// The placement groups keep the order and tags the acceptance jobs and the
// FIPS matrix are built from.
func TestUnitParallelJobPartitionOrder(t *testing.T) {
	p := placement(t)
	want := "vcs-provider-integration kubernetes-worker-execution cross-cloud-workers scim-protocol-compliance " +
		"chat-service-integration terraform-plans terraform-vcs terraform run-credentials runs integrations identity core"
	if got := strings.Join(p.Names(), " "); got != want {
		t.Errorf("placement groups = %s; want %s", got, want)
	}
	if len(p.NonPlacingTags.Tags) != 36 || len(p.NonPlacingTags.Prefixes) != 9 {
		t.Errorf("nonPlacingTags lists %d tags and %d prefixes; want 36 and 9", len(p.NonPlacingTags.Tags), len(p.NonPlacingTags.Prefixes))
	}
}
