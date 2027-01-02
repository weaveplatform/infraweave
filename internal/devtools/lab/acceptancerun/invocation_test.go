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
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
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
		norm(inv.Cover), norm(inv.Cucumber), norm(inv.Log), inv.GherkinPlacement, inv.Tags,
		strings.Join(inv.Features, acceptancerun.FeatureSeparator), inv.Listed, inv.Deployed)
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
		{"aws-cross-cloud-workers", acceptancerun.Options{Suite: suiteNamed(t, "aws/cross-cloud-workers"), Manifest: manifest, FIPS: true}},
		{"aws-cross-cloud-workers-worker-pool-clouds", acceptancerun.Options{
			Suite: suiteNamed(t, "aws/cross-cloud-workers"), Manifest: manifest, Tags: "@target:deployed",
			Dimensions: map[string][]string{"worker-pool-cloud": {"azure", "gcp"}},
		}},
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
		"an infrastructure without a manifest":               {Suite: suiteNamed(t, "local-machine/policy-workflows")},
		"a parallel job partition of an unsplit profile":     {Suite: suiteNamed(t, "local-machine/policy-workflows"), Manifest: "/run/acceptance.json", ParallelJobPartition: "core"},
		"a parallel job partition of go-acceptance-packages": {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), ParallelJobPartition: "core"},
		"tags for go-acceptance-packages":                    {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Tags: "@x"},
		"features for go-acceptance-packages":                {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Features: []string{"features/a.feature"}},
		"go-acceptance-packages on local-docker-services":    {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Platform: capabilityprofile.InfrastructureLocalDockerServices},
		"a manifest for go-acceptance-packages":              {Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Manifest: "/run/acceptance.json"},
		"all for a gherkin features profile":                 {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), All: true},
		"a feature outside the features":                     {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features/../go.mod"}},
		"a directory":                                        {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features/auth"}},
		"an unclean path":                                    {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), Features: []string{"features//auth/x.feature"}},
		"a feature of another capability profile": {
			Suite: suiteNamed(t, "aws/cross-cloud-workers"), Manifest: "/run/acceptance.json", Features: []string{"features/auth/x.feature"},
		},
	} {
		if _, err := acceptancerun.Build(o); !errors.Is(err, acceptancerun.ErrOptions) {
			t.Errorf("%s: %v; want ErrOptions", name, err)
		}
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

// A run of the features' test binary records the repository files step
// code opens into its run directory's reads, replacing a recording
// directory its caller exported; a run of the Go packages keeps the
// caller's, as the go-acceptance-packages job exports it.
func TestUnitAFeaturesRunRecordsReads(t *testing.T) {
	exported := repofiles.EnvVar + "=" + filepath.Join(directory, "exported")
	want := repofiles.EnvVar + "=" + filepath.Join(directory, acceptancerun.ReadsDirectory)
	manifest := filepath.Join(directory, acceptancerun.ManifestFile)
	for name, o := range map[string]acceptancerun.Options{
		"TestAccFeatures": {Suite: suiteNamed(t, "local-machine/product-feature-acceptance"), ParallelJobPartition: "core"},
		"TestE2EFeatures": {Suite: suiteNamed(t, "local-machine/policy-workflows"), Manifest: manifest},
	} {
		t.Run(name, func(t *testing.T) {
			o.Root, o.Directory, o.Environ = root, directory, append([]string{exported}, inherited...)
			inv, err := acceptancerun.Build(o)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Entry != name || inv.Reads != filepath.Join(directory, acceptancerun.ReadsDirectory) ||
				!slices.Contains(inv.Env, want) || slices.Contains(inv.Env, exported) {
				t.Errorf("%s: reads %q, environment %v; want %s alone", inv.Entry, inv.Reads, inv.Env, want)
			}
		})
	}
	inv, err := acceptancerun.Build(acceptancerun.Options{
		Suite: suiteNamed(t, "local-machine/go-acceptance-packages"), Root: root, Directory: directory, Environ: append([]string{exported}, inherited...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Reads != "" || !slices.Contains(inv.Env, exported) {
		t.Errorf("the Go packages' run: reads %q, environment %v; want the caller's %s", inv.Reads, inv.Env, exported)
	}
}

func TestUnitOptionsNameWhatNarrowedThem(t *testing.T) {
	for name, tc := range map[string]struct {
		o    acceptancerun.Options
		want []string
	}{
		"whole":     {acceptancerun.Options{}, nil},
		"partition": {acceptancerun.Options{ParallelJobPartition: "core"}, []string{"parallel-job-partition=core"}},
		"dimensions": {
			acceptancerun.Options{Dimensions: map[string][]string{"worker-pool-cloud": {"gcp", "aws"}, "b": nil, "a": {"x"}}},
			[]string{"a=x", "worker-pool-cloud=gcp,aws"},
		},
		"tags":        {acceptancerun.Options{Tags: "@a"}, []string{"tags"}},
		"environment": {acceptancerun.Options{Environ: []string{acceptancerun.EnvTags + "=@a"}}, []string{"tags"}},
		"no tags":     {acceptancerun.Options{Environ: []string{acceptancerun.EnvTags + "="}}, nil},
		"features":    {acceptancerun.Options{Features: []string{"features/a.feature"}}, []string{"features"}},
	} {
		if got := tc.o.Narrowed(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: Narrowed = %q, want %q", name, got, tc.want)
		}
	}
}
