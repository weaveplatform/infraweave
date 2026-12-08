package acceptancerun_test

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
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
	"INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT=stale", "INFRAWEAVE_ACCEPT_BINARY=/stale/infraweave", "INFRAWEAVE_ACCEPT_CUCUMBER=/stale.json",
	"INFRAWEAVE_LAB_MANIFEST=/stale/acceptance.json", "GOWORK=on", "GODEBUG=http2debug=1",
}

func suiteNamed(t *testing.T, id string) capabilityprofile.Definition {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.ByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// render writes an invocation with slash paths, so one golden serves
// every operating system.
func render(inv acceptancerun.Invocation) string {
	norm := filepath.ToSlash
	var b strings.Builder
	fmt.Fprintf(&b, "entry: %s\ndir: %s\nargs:\n", inv.Entry, norm(inv.Dir))
	for _, a := range inv.Args {
		fmt.Fprintf(&b, "  %s\n", norm(a))
	}
	if len(inv.Packages) > 0 {
		fmt.Fprintf(&b, "packages: %s\nfresh:\n", strings.Join(inv.Packages, " "))
		for _, a := range inv.Fresh {
			fmt.Fprintf(&b, "  %s\n", norm(a))
		}
	}
	b.WriteString("env:\n")
	for _, e := range inv.Env {
		fmt.Fprintf(&b, "  %s\n", norm(e))
	}
	fmt.Fprintf(&b, "cover: %s\ncucumber: %s\nlog: %s\npartition: %s\ntags: %s\nfeatures: %s\nlisted: %t\nlab: %t\n",
		norm(inv.Cover), norm(inv.Cucumber), norm(inv.Log), inv.Partition, inv.Tags,
		strings.Join(inv.Features, acceptancerun.FeatureSeparator), inv.Listed, inv.Lab)
	return b.String()
}

func TestUnitBuildMatchesTheGoldenCommands(t *testing.T) {
	manifest := filepath.Join(directory, acceptancerun.ManifestFile)
	for _, tc := range []struct {
		golden string
		o      acceptancerun.Options
	}{
		{"core", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "core"}},
		{"product-feature-acceptance", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/product-feature-acceptance")}},
		{"identity-features", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "identity", Features: []string{
			"features/auth/sessions_unavailable.feature", "features/auth/sessions_unavailable.feature",
		}}},
		{"core-fips-stress-tags", acceptancerun.Options{
			Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "core", FIPS: true, Stress: acceptancerun.DefaultStress, Tags: "@op:viewer",
			Environ: append([]string{"INFRAWEAVE_ACCEPT_TAGS=@op:ignored", "INFRAWEAVE_ACCEPT_STRESS=cpus=1"}, inherited...),
		}},
		{"core-environment-tags", acceptancerun.Options{
			Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "core", Environ: append([]string{"INFRAWEAVE_ACCEPT_TAGS=@op:viewer"}, inherited...),
		}},
		{"policies", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/policy-workflows"), Manifest: manifest, Tags: "@policy-check"}},
		{"core-local-docker-services", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "core", Platform: capabilityprofile.InfrastructureLocalDockerServices, Manifest: manifest}},
		{"workers-aws", acceptancerun.Options{Suite: suiteNamed(t, "aws/cross-cloud-workers"), Manifest: manifest, FIPS: true}},
		{"native", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/go-acceptance-packages")}},
		{"native-fips", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), FIPS: true}},
		{"native-all", acceptancerun.Options{Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), All: true}},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			tc.o.Root, tc.o.Directory = root, directory
			if tc.o.Environ == nil {
				tc.o.Environ = inherited
			}
			inv, err := acceptancerun.Build(tc.o)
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
	want, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/acceptancerun", path))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
	}
}

func TestUnitListedFeaturesJoinWithASemicolon(t *testing.T) {
	a, b := "features/auth/sessions_unavailable.feature", "features/api/rate_limit_replicas.feature"
	inv, err := acceptancerun.Build(
		acceptancerun.Options{Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{a, b}, Root: root, Directory: directory},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := acceptancerun.EnvFeatures + "=" + a + ";" + b
	if !strings.Contains(strings.Join(inv.Env, "\n"), want) || !inv.Listed {
		t.Errorf("env %v; want %s", inv.Env, want)
	}
}

func TestUnitBuildRefusesWhatASuiteCannotRun(t *testing.T) {
	for name, o := range map[string]acceptancerun.Options{
		"an infrastructure without a manifest": {Suite: suiteNamed(t, "local-machine/policy-workflows")},
		"a partition of an unsplit profile":    {Suite: suiteNamed(t, "local-machine/policy-workflows"), Manifest: "/run/acceptance.json", ParallelJobPartition: "core"},
		"a partition of the packages suite":    {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), ParallelJobPartition: "core"},
		"tags for the packages suite":          {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Tags: "@x"},
		"features for the packages suite":      {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Features: []string{"features/a.feature"}},
		"the packages suite on a lab":          {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Platform: capabilityprofile.InfrastructureLocalDockerServices},
		"a manifest for the packages suite":    {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Manifest: "/run/acceptance.json"},
		"a feature record of packages":         {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), RecordFeatures: true},
		"all for a features suite":             {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), All: true},
		"a feature outside the features":       {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features/../go.mod"}},
		"a directory":                          {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features/auth"}},
		"an unclean path":                      {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features//auth/x.feature"}},
		"a feature of another suite": {
			Suite: suiteNamed(t, "aws/cross-cloud-workers"), Manifest: "/run/acceptance.json", Features: []string{"features/auth/x.feature"},
		},
	} {
		if _, err := acceptancerun.Build(o); !errors.Is(err, acceptancerun.ErrOptions) {
			t.Errorf("%s: %v; want ErrOptions", name, err)
		}
	}
}

func TestUnitARecordedRunAsksTheHarnessForFeatureCoverage(t *testing.T) {
	o := acceptancerun.Options{
		Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "identity", Root: "/repo", Directory: "/run",
		Environ: []string{acceptancerun.EnvFeatureCoverage + "=1", "HOME=/home"},
	}
	plain, err := acceptancerun.Build(o)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Record || slices.ContainsFunc(plain.Env, func(kv string) bool { return strings.HasPrefix(kv, acceptancerun.EnvFeatureCoverage+"=") }) {
		t.Errorf("an unrecorded run records features: %+v", plain)
	}
	o.RecordFeatures = true
	recorded, err := acceptancerun.Build(o)
	if err != nil {
		t.Fatal(err)
	}
	if !recorded.Record || recorded.RecordCapabilityProfile || !slices.Contains(recorded.Env, acceptancerun.EnvFeatureCoverage+"=1") || !slices.Equal(recorded.Args, plain.Args) {
		t.Errorf("a recorded run = %+v", recorded)
	}
	o.Platform, o.Manifest = capabilityprofile.InfrastructureLocalDockerServices, "/run/acceptance.json"
	lab, err := acceptancerun.Build(o)
	if err != nil {
		t.Fatal(err)
	}
	if lab.Record || !lab.RecordCapabilityProfile || slices.ContainsFunc(lab.Env, func(kv string) bool { return strings.HasPrefix(kv, acceptancerun.EnvFeatureCoverage+"=") }) {
		t.Errorf("a recorded lab run = %+v", lab)
	}
}

func TestUnitEntryFollowsThePlatform(t *testing.T) {
	for _, p := range capabilityprofile.Infrastructures {
		want := acceptancerun.FeaturesOnProvisionedInfrastructure
		if p == capabilityprofile.InfrastructureLocalTestcontainers {
			want = acceptancerun.FeaturesOnLocalTestcontainers
		}
		if got := acceptancerun.Entry(p); got != want {
			t.Errorf("Entry(%s) = %s; want %s", p, got, want)
		}
	}
}
