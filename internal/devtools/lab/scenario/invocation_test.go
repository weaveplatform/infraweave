package scenario_test

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// root and directory stand for the repository and the run directory.
var (
	root      = filepath.FromSlash("/repo")
	directory = filepath.FromSlash("/run")
)

// inherited is the environment of a CI job that ran an earlier run.
var inherited = []string{
	"PATH=/usr/bin", "INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1", "INFRAWEAVE_ACCEPT_PROGRESS=1",
	"INFRAWEAVE_ACCEPT_PARTITION=stale", "INFRAWEAVE_ACCEPT_BINARY=/stale/infraweave", "INFRAWEAVE_ACCEPT_CUCUMBER=/stale.json",
	"INFRAWEAVE_LAB_MANIFEST=/stale/acceptance.json", "GOWORK=on", "GODEBUG=http2debug=1",
}

func suiteNamed(t *testing.T, name string) suite.Suite {
	t.Helper()
	c, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Suite(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// render writes an invocation with slash paths and ":" between listed
// paths, so one golden serves every operating system.
func render(inv scenario.Invocation) string {
	norm := func(s string) string {
		return filepath.ToSlash(strings.ReplaceAll(s, string(filepath.ListSeparator), ":"))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "entry: %s\ndir: %s\nargs:\n", inv.Entry, norm(inv.Dir))
	for _, a := range inv.Args {
		fmt.Fprintf(&b, "  %s\n", norm(a))
	}
	b.WriteString("env:\n")
	for _, e := range inv.Env {
		fmt.Fprintf(&b, "  %s\n", norm(e))
	}
	fmt.Fprintf(&b, "cover: %s\ncucumber: %s\nlog: %s\npartition: %s\ntags: %s\nfeatures: %s\nlisted: %t\nstrict: %t\n",
		norm(inv.Cover), norm(inv.Cucumber), norm(inv.Log), inv.Partition, inv.Tags,
		norm(strings.Join(inv.Features, string(filepath.ListSeparator))), inv.Listed, inv.Strict)
	return b.String()
}

func TestUnitBuildMatchesTheGoldenCommands(t *testing.T) {
	manifest := filepath.Join(directory, scenario.ManifestFile)
	for _, tc := range []struct {
		golden string
		o      scenario.Options
	}{
		{"core", scenario.Options{Suite: suiteNamed(t, "core")}},
		{"identity-features", scenario.Options{Suite: suiteNamed(t, "identity"), Features: []string{
			"features/auth/sessions_unavailable.feature", "features/auth/sessions_unavailable.feature",
		}}},
		{"core-fips-stress-tags", scenario.Options{
			Suite: suiteNamed(t, "core"), FIPS: true, Stress: scenario.DefaultStress, Tags: "@op:viewer",
			Environ: append([]string{"INFRAWEAVE_ACCEPT_TAGS=@op:ignored", "INFRAWEAVE_ACCEPT_STRESS=cpus=1"}, inherited...),
		}},
		{"core-environment-tags", scenario.Options{
			Suite: suiteNamed(t, "core"), Environ: append([]string{"INFRAWEAVE_ACCEPT_TAGS=@op:viewer"}, inherited...),
		}},
		{"policies", scenario.Options{Suite: suiteNamed(t, "policies"), Manifest: manifest, Tags: "@policy-check"}},
		{"core-dockerservices", scenario.Options{Suite: suiteNamed(t, "core"), Platform: suite.PlatformDockerServices, Manifest: manifest}},
		{"workers-aws", scenario.Options{Suite: suiteNamed(t, "workers-aws"), Manifest: manifest, FIPS: true}},
		{"native", scenario.Options{Suite: suiteNamed(t, "native")}},
		{"native-plan", scenario.Options{Suite: suiteNamed(t, "native"), Packages: []string{
			scenario.Module + "/internal/platform/sql", scenario.Module + "/test/acceptance",
		}}},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			tc.o.Root, tc.o.Directory = root, directory
			if tc.o.Environ == nil {
				tc.o.Environ = inherited
			}
			inv, err := scenario.Build(tc.o)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, tc.golden+".golden", render(inv))
		})
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/scenario", path))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
	}
}

func TestUnitListedFeaturesJoinWithThePathListSeparator(t *testing.T) {
	a, b := "features/auth/sessions_unavailable.feature", "features/api/rate_limit_replicas.feature"
	inv, err := scenario.Build(scenario.Options{Suite: suiteNamed(t, "core"), Features: []string{a, b}, Root: root, Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	want := scenario.EnvFeatures + "=" + a + string(filepath.ListSeparator) + b
	if !strings.Contains(strings.Join(inv.Env, "\n"), want) || !inv.Listed {
		t.Errorf("env %v; want %s", inv.Env, want)
	}
}

func TestUnitBuildRefusesWhatASuiteCannotRun(t *testing.T) {
	for name, o := range map[string]scenario.Options{
		"a lab platform without a manifest": {Suite: suiteNamed(t, "policies")},
		"packages for a features suite":     {Suite: suiteNamed(t, "core"), Packages: []string{scenario.Module + "/x"}},
		"tags for the packages suite":       {Suite: suiteNamed(t, "native"), Tags: "@x"},
		"features for the packages suite":   {Suite: suiteNamed(t, "native"), Features: []string{"features/a.feature"}},
		"the packages suite on a lab":       {Suite: suiteNamed(t, "native"), Platform: suite.PlatformDockerServices},
		"a manifest for the packages suite": {Suite: suiteNamed(t, "native"), Manifest: "/run/acceptance.json"},
		"a feature outside the features":    {Suite: suiteNamed(t, "core"), Features: []string{"features/../go.mod"}},
		"a directory":                       {Suite: suiteNamed(t, "core"), Features: []string{"features/auth"}},
		"an unclean path":                   {Suite: suiteNamed(t, "core"), Features: []string{"features//auth/x.feature"}},
		"a feature of another suite": {
			Suite: suiteNamed(t, "workers-aws"), Manifest: "/run/acceptance.json", Features: []string{"features/auth/x.feature"},
		},
	} {
		if _, err := scenario.Build(o); !errors.Is(err, scenario.ErrOptions) {
			t.Errorf("%s: %v; want ErrOptions", name, err)
		}
	}
}

func TestUnitEntryFollowsThePlatform(t *testing.T) {
	for _, p := range suite.Platforms {
		want := scenario.FeaturesOnLab
		if p == suite.PlatformContainers {
			want = scenario.FeaturesOnContainers
		}
		if got := scenario.Entry(p); got != want {
			t.Errorf("Entry(%s) = %s; want %s", p, got, want)
		}
	}
}
