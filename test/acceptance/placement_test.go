package acceptance

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

func TestUnitTagExpression(t *testing.T) {
	ordinary := "~@vcs-provider-integration && ~@kubernetes-worker-execution && ~@cross-cloud-workers && ~@scim-protocol-compliance && ~@chat-service-integration"
	credentialPrefix := ordinary + " && ~@terraform-plans && ~@terraform-vcs && ~@terraform && "
	runPrefix := credentialPrefix + "~@run-credentials && "
	integrationPrefix := runPrefix + "~@docker && ~@tofu && ~@terragrunt && ~@kubernetes && ~@flows-agent && "
	corePrefix := integrationPrefix + "~@vcs && ~@github && ~@gitlab && ~@bitbucket-cloud && ~@bitbucket-data-center && ~@azure-devops && ~@ai"
	for name, want := range map[string]string{
		"":                            ordinary,
		"vcs-provider-integration":    "@vcs-provider-integration",
		"kubernetes-worker-execution": "~@vcs-provider-integration && @kubernetes-worker-execution",
		"cross-cloud-workers":         "~@vcs-provider-integration && ~@kubernetes-worker-execution && @cross-cloud-workers",
		"scim-protocol-compliance":    "~@vcs-provider-integration && ~@kubernetes-worker-execution && ~@cross-cloud-workers && @scim-protocol-compliance",
		"chat-service-integration":    "~@vcs-provider-integration && ~@kubernetes-worker-execution && ~@cross-cloud-workers && ~@scim-protocol-compliance && @chat-service-integration",
		"terraform-plans":             ordinary + " && @terraform-plans",
		"terraform-vcs":               ordinary + " && ~@terraform-plans && @terraform-vcs",
		"terraform":                   ordinary + " && ~@terraform-plans && ~@terraform-vcs && @terraform",
		"run-credentials":             credentialPrefix + "@run-credentials",
		"runs":                        strings.ReplaceAll("@docker,@tofu,@terragrunt,@kubernetes,@flows-agent", "@", runPrefix+"@"),
		"integrations":                strings.ReplaceAll("@vcs,@github,@gitlab,@bitbucket-cloud,@bitbucket-data-center,@azure-devops,@ai", "@", integrationPrefix+"@"),
		"identity":                    corePrefix + " && @identity",
		"core":                        corePrefix + " && ~@identity",
	} {
		got, err := harness.TagExpression(name)
		if err != nil || got != want {
			t.Errorf("TagExpression(%q) = %q, %v; want %q", name, got, err, want)
		}
	}

	if _, err := harness.TagExpression("everything"); !errors.Is(err, harness.ErrUnknownPartition) {
		t.Errorf("an unknown partition: %v", err)
	}
	for want, exprs := range map[string][]string{
		"":                          {"", ""},
		"@vcs-provider-integration": {"@vcs-provider-integration", ""},
		"@vcs-provider-integration && @version-control-provider:gitlab": {"@vcs-provider-integration", "", "@version-control-provider:gitlab"},
		"@a && @c,@a && @d,@b && @c,@b && @d":                           {"@a,@b", "@c,@d"},
		"~@a && @b,~@a && @c":                                           {"~@a", "@b,@c"},
	} {
		if got := harness.And(exprs...); got != want {
			t.Errorf("And(%q) = %q, want %q", exprs, got, want)
		}
	}
}

// Godog's filter reads only ",", "&&" and "~"; Cucumber's operators are
// distributed into that form, with every negation on a tag.
//
// ref: decision 0016
func TestUnitGodogTags(t *testing.T) {
	for expr, want := range map[string]string{
		"@version-control-provider:github": "@version-control-provider:github",
		"@op:a or @op:b":                   "@op:a,@op:b",
		"@op:a and not @op:b":              "@op:a && ~@op:b",
		"not (@op:a or @op:b)":             "~@op:a && ~@op:b",
		"not (@op:a and @op:b)":            "~@op:a,~@op:b",
		"not not @op:a":                    "@op:a",
		"(@a or @b) and (@c or @d)":        "@a && @c,@a && @d,@b && @c,@b && @d",
		"@a or @b and @c":                  "@a,@b && @c",
		"(@vcs-provider-integration) and (@version-control-provider:gitlab)": "@vcs-provider-integration && @version-control-provider:gitlab",
		"@a,@b":                             "@a,@b",
		"~@a&&@b, @c":                       "~@a && @b,@c",
		"  @op:a   or\t@op:b  ":             "@op:a,@op:b",
		"not (@a and (@b or not @c)) or @d": "~@a,~@b && @c,@d",
	} {
		if got, err := harness.GodogTags(expr); err != nil || got != want {
			t.Errorf("GodogTags(%q) = %q, %v; want %q", expr, got, err, want)
		}
	}
	for _, expr := range []string{
		"", "@a or", "@a and and @b", "op:a", "@", "(@a or @b", "@a)", "@a @b", "not", "@a,,@b", "@a &&",
	} {
		if got, err := harness.GodogTags(expr); !errors.Is(err, harness.ErrTagExpression) {
			t.Errorf("GodogTags(%q) = %q, %v; want %v", expr, got, err, harness.ErrTagExpression)
		}
	}
}

// A focus that selects nothing fails the run before it starts, naming the
// expression; the selected scenarios are those godog's own filter picks.
//
// ref: decision 0016
func TestUnitSelection(t *testing.T) {
	dir := filepath.Join("testdata", "selection")
	first, second, both := "The first operation's", "The second operation's", "Both operations'"
	for _, tc := range []struct {
		partition, focus string
		want             []string
	}{
		{"core", "@op:first or @op:second", []string{first, second, both}},
		{"core", "@op:first,@op:second", []string{first, second, both}},
		{"core", "@op:first and not @op:second", []string{first}},
		{"core", "~@op:first && @op:second", []string{second}},
		{"core", "not (@op:first or @op:second)", []string{"Neither operation's"}},
		{"vcs-provider-integration", "@op:first", []string{"A lab's first operation's"}},
		{"core", "", []string{first, second, both, "Neither operation's"}},
	} {
		expr, err := harness.Selection([]string{dir}, tc.partition, tc.focus)
		if err != nil {
			t.Errorf("Selection(%q, %q): %v", tc.partition, tc.focus, err)
			continue
		}
		suite := godog.TestSuite{Options: &godog.Options{Paths: []string{dir}, Tags: expr}}
		features, err := suite.RetrieveFeatures()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range features {
			for _, p := range f.Pickles {
				got = append(got, p.Name)
			}
		}
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("Selection(%q, %q) = %q selects %q, want %q", tc.partition, tc.focus, expr, got, tc.want)
		}
	}

	_, err := harness.Selection([]string{dir}, "core", "@no-such-tag")
	if !errors.Is(err, harness.ErrNoScenario) || !strings.Contains(err.Error(), `INFRAWEAVE_ACCEPT_TAGS="@no-such-tag"`) {
		t.Errorf("a focus that selects nothing: %v", err)
	}
	if _, err := harness.Selection([]string{dir}, "core", "@op:first or"); !errors.Is(err, harness.ErrTagExpression) {
		t.Errorf("a focus that does not parse: %v", err)
	}
	if _, err := harness.Selection([]string{dir}, "everything", "@op:first"); !errors.Is(err, harness.ErrUnknownPartition) {
		t.Errorf("an unknown partition: %v", err)
	}
	if _, err := harness.Selection([]string{filepath.Join(dir, "absent")}, "core", "@op:first"); err == nil {
		t.Error("features that do not exist selected scenarios")
	}
}

func TestUnitAFeatureListThatSelectsNoScenarioFails(t *testing.T) {
	file := filepath.Join("testdata", "selection", "selection.feature")
	if _, err := harness.Selection([]string{file}, "vcs-provider-integration", ""); err != nil {
		t.Errorf("a list selecting the lab's scenario: %v", err)
	}
	_, err := harness.Selection([]string{file, file}, "terraform", "")
	listed := filepath.ToSlash(file) + harness.FeatureSeparator + filepath.ToSlash(file)
	if !errors.Is(err, harness.ErrNoScenario) || !strings.Contains(err.Error(), harness.EnvFeatures+`="`+listed+`"`) {
		t.Errorf("a list selecting nothing in its partition: %v", err)
	}
	if _, err := harness.Selection([]string{harness.DefaultFeatures}, "terraform", ""); err != nil {
		t.Errorf("the whole features directory is never narrowed: %v", err)
	}
}

func TestUnitFeaturePathsSplitOnASemicolon(t *testing.T) {
	t.Setenv(harness.EnvFeatures, "")
	if got := harness.FeaturePaths(); !slices.Equal(got, []string{harness.DefaultFeatures}) {
		t.Errorf("unset: %v", got)
	}
	t.Setenv(harness.EnvFeatures, "features/a.feature;features\\b;")
	if got := harness.FeaturePaths(); !slices.Equal(got, []string{"features/a.feature", filepath.ToSlash(`features\b`)}) {
		t.Errorf("a list: %v", got)
	}
}

func TestUnitDockerTags(t *testing.T) {
	got := harness.DockerTags([]string{
		"@postgres", "@identity", "@run-credentials", "@oidc", "@saml", "@ai", "@op:stacks", "@vcs", "@runtime-config-reject", "@webhook-controls",
	})
	if !slices.Equal(got, []string{"@postgres", "@oidc", "@vcs"}) {
		t.Errorf("dockerTags = %q", got)
	}
}

func TestUnitSlug(t *testing.T) {
	if got := harness.Slug(
		"A failed scenario's evidence, @postgres!",
	); got != "a-failed-scenario-s-evidence-postgres" {
		t.Errorf("slug = %q", got)
	}
}

// Use Godog's actual selector, including every outline example, rather than
// equating the intended partition with the string used to request it.
func TestUnitPartitionSelections(t *testing.T) {
	all := godogScenarios(t, "")
	owners := map[string][]string{}
	catalog, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	partitions := catalog.Placement().Placing()
	for _, partition := range partitions {
		t.Run(partition.Name, func(t *testing.T) {
			expr, err := harness.TagExpression(partition.Name)
			if err != nil {
				t.Fatal(err)
			}
			actual := godogScenarios(t, expr)
			for id := range actual {
				owners[id] = append(owners[id], partition.Name)
			}
			for _, selector := range []struct {
				name string
				tags []string
			}{
				{name: "all"},
				{name: "comments", tags: []string{"@case:plan-comments"}},
				{name: "success-or-denial", tags: []string{"@case:success", "@case:denial"}},
			} {
				t.Run(selector.name, func(t *testing.T) {
					selected := godogScenarios(t, harness.And(expr, strings.Join(selector.tags, ",")))
					for id, scenario := range all {
						tags := pickleTags(scenario)
						owner, err := harness.Place(tags)
						if err != nil {
							t.Fatal(err)
						}
						want := owner == partition.Name && (len(selector.tags) == 0 || slices.ContainsFunc(selector.tags, func(tag string) bool {
							return slices.Contains(tags, tag)
						}))
						if _, got := selected[id]; got != want {
							t.Errorf("%s: %s selected=%t, want %t", scenario.Uri, scenario.Name, got, want)
						}
					}
				})
			}
			t.Logf("%d expanded scenarios", len(actual))
		})
	}
	for id, scenario := range all {
		if got := owners[id]; len(got) != 1 {
			t.Errorf("%s: %s has %d owners: %v", scenario.Uri, scenario.Name, len(got), got)
		}
	}
	expr, err := harness.TagExpression("")
	if err != nil {
		t.Fatal(err)
	}
	withoutLabs := godogScenarios(t, expr)
	for id, scenario := range all {
		tags := pickleTags(scenario)
		want := !slices.Contains(tags, "@vcs-provider-integration") && !slices.Contains(tags, "@kubernetes-worker-execution") &&
			!slices.Contains(tags, "@cross-cloud-workers") && !slices.Contains(tags, "@scim-protocol-compliance") &&
			!slices.Contains(tags, "@chat-service-integration")
		if _, got := withoutLabs[id]; got != want {
			t.Errorf("default selection of %s: %s = %t, want %t", scenario.Uri, scenario.Name, got, want)
		}
	}
}

// The split must preserve the actual parser's complete previous Terraform
// selection, with no duplicated or misplaced scenario in any required job.
func TestUnitTerraformSplitCoverage(t *testing.T) {
	legacy := godogScenarios(
		t,
		"~@vcs-provider-integration && ~@kubernetes-worker-execution && ~@cross-cloud-workers && ~@scim-protocol-compliance && ~@chat-service-integration && @terraform",
	)
	union := map[string]string{}
	for _, name := range []string{"terraform", "terraform-plans", "terraform-vcs"} {
		expr, err := harness.TagExpression(name)
		if err != nil {
			t.Fatal(err)
		}
		actual := godogScenarios(t, expr)
		if len(actual) == 0 {
			t.Fatalf("required partition %s has no real scenarios", name)
		}
		for id, scenario := range actual {
			if _, ok := legacy[id]; !ok {
				t.Errorf("%s: %s is misplaced in %s", scenario.Uri, scenario.Name, name)
			}
			if previous, ok := union[id]; ok {
				t.Errorf("%s: %s runs in both %s and %s", scenario.Uri, scenario.Name, previous, name)
			}
			union[id] = name
			tags := pickleTags(scenario)
			if name == "terraform-vcs" && !strings.Contains(scenario.Uri, "/vcs/") && !slices.Contains(tags, "@policy-push-range") &&
				!slices.Contains(tags, "@policy-push-workers") {
				t.Errorf("%s: %s is outside the native VCS workflow workload", scenario.Uri, scenario.Name)
			}
			if name == "terraform-plans" && !slices.Contains(tags, "@plan-sanitization") && !slices.Contains(tags, "@policy-plan-worker") {
				t.Errorf("%s: %s is outside the plan artifact workload", scenario.Uri, scenario.Name)
			}
		}
		t.Logf("%s: %d expanded scenarios", name, len(actual))
	}
	for id, scenario := range legacy {
		if _, ok := union[id]; !ok {
			t.Errorf("%s: %s disappeared from Terraform acceptance", scenario.Uri, scenario.Name)
		}
	}
	t.Logf("preserved union: %d expanded scenarios", len(legacy))
}

func godogScenarios(t *testing.T, expr string) map[string]*messages.Pickle {
	t.Helper()
	suite := godog.TestSuite{Options: &godog.Options{Paths: []string{"features"}, Tags: expr}}
	features, err := suite.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*messages.Pickle{}
	for _, feature := range features {
		for _, scenario := range feature.Pickles {
			// The example AST ID keeps identical outline names distinct.
			out[scenario.Uri+":"+strings.Join(scenario.AstNodeIds, ":")] = scenario
		}
	}
	return out
}

func pickleTags(scenario *messages.Pickle) []string {
	tags := make([]string, 0, len(scenario.Tags))
	for _, tag := range scenario.Tags {
		tags = append(tags, tag.Name)
	}
	return tags
}

// The two jobs must preserve the previous core workload, including outline
// examples, while earlier dependency partitions retain their ownership.
func TestUnitCoreIdentitySplitCoverage(t *testing.T) {
	legacy := godogScenarios(
		t,
		"~@vcs-provider-integration && ~@cross-cloud-workers && ~@scim-protocol-compliance && ~@chat-service-integration && ~@terraform-plans && ~@terraform-vcs && ~@terraform && ~@docker && ~@tofu && ~@terragrunt && ~@kubernetes && ~@flows-agent && ~@vcs && ~@github && ~@gitlab && ~@bitbucket-cloud && ~@bitbucket-data-center && ~@azure-devops && ~@ai",
	)
	union := map[string]string{}
	for _, name := range []string{"core", "identity"} {
		expr, err := harness.TagExpression(name)
		if err != nil {
			t.Fatal(err)
		}
		selected := godogScenarios(t, expr)
		if len(selected) == 0 {
			t.Fatalf("required partition %s has no scenarios", name)
		}
		for id, scenario := range selected {
			if _, ok := legacy[id]; !ok {
				t.Errorf("%s: %s moved from an earlier dependency partition", scenario.Uri, scenario.Name)
			}
			if prior, ok := union[id]; ok {
				t.Errorf("%s: %s belongs to both %s and %s", scenario.Uri, scenario.Name, prior, name)
			}
			identity := strings.HasPrefix(scenario.Uri, "features/auth/") || strings.HasPrefix(scenario.Uri, "features/authz/")
			if (name == "identity") != identity {
				t.Errorf("%s: %s has incorrect identity ownership %s", scenario.Uri, scenario.Name, name)
			}
			union[id] = name
		}
		t.Logf("%s: %d expanded scenarios", name, len(selected))
	}
	for id, scenario := range legacy {
		if _, ok := union[id]; !ok {
			t.Errorf("%s: %s disappeared from core acceptance", scenario.Uri, scenario.Name)
		}
	}
	t.Logf("preserved core union: %d expanded scenarios", len(legacy))
}

// The two jobs must preserve the previous runs workload, including outline
// examples. run-credentials owns exactly the run scenarios that hand a run an
// OIDC federation token (@oidc) or assumed cloud credentials (features/cloud/),
// so a new one that omits @run-credentials fails here rather than landing in
// runs unseen.
func TestUnitRunCredentialsSplitCoverage(t *testing.T) {
	legacy := godogScenarios(t, harness.And(
		"~@vcs-provider-integration && ~@kubernetes-worker-execution && ~@cross-cloud-workers && ~@scim-protocol-compliance && ~@chat-service-integration && ~@terraform-plans && ~@terraform-vcs && ~@terraform",
		"@docker,@tofu,@terragrunt,@kubernetes,@flows-agent",
	))
	union := map[string]string{}
	for _, name := range []string{"run-credentials", "runs"} {
		expr, err := harness.TagExpression(name)
		if err != nil {
			t.Fatal(err)
		}
		selected := godogScenarios(t, expr)
		if len(selected) == 0 {
			t.Fatalf("required partition %s has no scenarios", name)
		}
		for id, scenario := range selected {
			if _, ok := legacy[id]; !ok {
				t.Errorf("%s: %s moved into %s from another partition or carries no run dependency", scenario.Uri, scenario.Name, name)
			}
			if prior, ok := union[id]; ok {
				t.Errorf("%s: %s belongs to both %s and %s", scenario.Uri, scenario.Name, prior, name)
			}
			credentials := slices.Contains(pickleTags(scenario), "@oidc") || strings.HasPrefix(scenario.Uri, "features/cloud/")
			if (name == "run-credentials") != credentials {
				t.Errorf("%s: %s has incorrect run credential ownership %s", scenario.Uri, scenario.Name, name)
			}
			union[id] = name
		}
		t.Logf("%s: %d expanded scenarios", name, len(selected))
	}
	for id, scenario := range legacy {
		if _, ok := union[id]; !ok {
			t.Errorf("%s: %s disappeared from run acceptance", scenario.Uri, scenario.Name)
		}
	}
	t.Logf("preserved runs union: %d expanded scenarios", len(legacy))
}
