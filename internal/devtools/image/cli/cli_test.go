package cli

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// recorder stands in for git and docker: it records each command and
// fails every one, so a bake stops at its first command, git rev-parse,
// once its settings have loaded and been checked.
type recorder struct{ calls []command.Spec }

var errStopped = errors.New("the recorder stops every command")

func (r *recorder) Start(s command.Spec) (command.Process, error) {
	r.calls = append(r.calls, s)
	return nil, errStopped
}

// captured is a bake command whose image.Bake call is replaced by one
// that records its settings.
func captured(t *testing.T) (*cobra.Command, *image.BakeSettings) {
	t.Helper()
	var got image.BakeSettings
	root := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, nil })
	bake, _, err := root.Find([]string{"bake"})
	if err != nil {
		t.Fatal(err)
	}
	bake.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := load(cmd)
		if err != nil {
			return err
		}
		got = c.Bake.BakeSettings
		got.Targets = args
		return nil
	}
	return root, &got
}

func TestUnitBakeFlagsEnvironmentAndFileSetTheSameSettings(t *testing.T) {
	want := image.BakeSettings{
		Targets: []string{"worker"}, Version: "1.2.3", Tag: "check-amd64", Registry: "infraweave.test",
		Binaries: "out", CoverBinaries: "out-cover", Platform: "linux/amd64", Load: true,
		Labels: map[string]string{"io.infraweave.owner": "run-1", "a": "b"}, ImagesFile: "images.json",
		Bound: 5 * time.Minute,
	}
	flags := []string{
		"--version", "1.2.3", "--tag", "check-amd64", "--registry", "infraweave.test", "--binaries", "out",
		"--cover-binaries", "out-cover", "--platform", "linux/amd64", "--label", "io.infraweave.owner=run-1",
		"--label", "a=b", "--images-file", "images.json", "--bound", "5m",
	}
	env := map[string]string{
		"VERSION": "1.2.3", "TAG": "check-amd64", "REGISTRY": "infraweave.test", "BINARIES": "out",
		"COVER_BINARIES": "out-cover", "PLATFORM": "linux/amd64", "LABEL": "io.infraweave.owner=run-1,a=b",
		"IMAGES_FILE": "images.json", "BOUND": "5m",
	}
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("bake:\n  version: 1.2.3\n  tag: check-amd64\n  registry: infraweave.test\n"+
		"  binaries: out\n  cover-binaries: out-cover\n  platform: linux/amd64\n"+
		"  label:\n    io.infraweave.owner: run-1\n    a: b\n  images-file: images.json\n  bound: 5m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, how string, args []string) {
		t.Helper()
		root, got := captured(t)
		root.SetArgs(append([]string{"bake", "worker", "--load"}, args...))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		if err := root.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		if !slices.Equal(got.Targets, want.Targets) || !maps.Equal(got.Labels, want.Labels) {
			t.Errorf("%s: targets %v labels %v", how, got.Targets, got.Labels)
		}
		g, w := *got, want
		g.Targets, g.Labels, w.Targets, w.Labels = nil, nil, nil, nil
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s: settings %+v; want %+v", how, g, w)
		}
	}
	check(t, "flags", flags)
	check(t, "file", []string{"--config", file})
	for k, v := range env {
		t.Setenv(EnvPrefix+"_BAKE_"+k, v)
	}
	check(t, "environment", nil)

	t.Setenv(EnvPrefix+"_BAKE_TAG", "from-the-environment")
	root, got := captured(t)
	root.SetArgs([]string{"bake", "worker", "--load", "--tag", "from-a-flag", "--config", file})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got.Tag != "from-a-flag" {
		t.Errorf("a flag lost to the environment: tag %s", got.Tag)
	}
	root, got = captured(t)
	root.SetArgs([]string{"bake", "worker", "--load", "--config", file})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got.Tag != "from-the-environment" {
		t.Errorf("the file won over the environment: tag %s", got.Tag)
	}

	t.Setenv(EnvPrefix+"_BAKE_LABEL", "no-pair")
	root, _ = captured(t)
	root.SetArgs([]string{"bake", "worker", "--load"})
	if err := root.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), "no key=value pair") {
		t.Errorf("a label without a value: %v", err)
	}
}

func TestUnitBakeDefaultsAreTheBakeFilesAndTheCheckJobsNeedNoFlagsBeyondThem(t *testing.T) {
	root, got := captured(t)
	root.SetArgs([]string{"bake", "server", "--push"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got.Version != "0.0.0-dev" || got.Binaries != "dist" || got.CoverBinaries != "dist-cover" ||
		got.Bound != buildBound || got.Tag != "" || got.Registry != "" || !got.Push || got.Load || len(got.Labels) != 0 {
		t.Errorf("defaults %+v", *got)
	}
}

func TestUnitAnUnknownConfigKeyIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"unknown key":       "bake:\n  colour: blue\n",
		"targets":           "bake:\n  targets: [worker]\n",
		"unknown section":   "publish:\n  version: 1.2.3\n",
		"another's key":     "manifest:\n  server:\n    chart-source: oci://x\n",
		"not YAML":          "bake: [\n",
		"a label list":      "bake:\n  label: [a]\n",
		"a bound with unit": "bake:\n  bound: soon\n",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "settings.yaml")
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			if code := Run(t.Context(), []string{"bake", "worker", "--load", "--config", file}, &bytes.Buffer{}, &stderr); code != 1 ||
				!strings.Contains(stderr.String(), "infraweave-image: config") {
				t.Errorf("exit %d: %s", code, stderr.String())
			}
		})
	}
	var stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	if code := Run(t.Context(), []string{"bake", "worker", "--load", "--config", missing}, &bytes.Buffer{}, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), missing) {
		t.Errorf("a missing config file: exit %d: %s", code, stderr.String())
	}
}

func TestUnitAFailureExitsOneNamingTheTool(t *testing.T) {
	for name, args := range map[string][]string{
		"no target":          {"bake", "--load"},
		"load and push":      {"bake", "worker", "--load", "--push"},
		"neither":            {"bake", "worker"},
		"load all platforms": {"bake", "worker", "--load"},
	} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			code := Run(t.Context(), args, &bytes.Buffer{}, &stderr)
			if code != 1 || !strings.HasPrefix(stderr.String(), "infraweave-image: ") {
				t.Errorf("exit %d: %q", code, stderr.String())
			}
		})
	}

	r := &recorder{}
	root := newRoot(func(cmd *cobra.Command) (image.Tools, error) {
		return image.Tools{Root: t.TempDir(), Runner: r, Git: "git", Docker: "docker", Stderr: cmd.ErrOrStderr()}, nil
	})
	var stderr bytes.Buffer
	root.SetArgs([]string{"bake", "worker", "--platform", "linux/amd64", "--load"})
	root.SetErr(&stderr)
	err := root.ExecuteContext(t.Context())
	if !errors.Is(err, errStopped) || len(r.calls) != 1 || r.calls[0].Path != "git" {
		t.Errorf("bake ran %v and returned %v", r.calls, err)
	}

	failing := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, errStopped })
	failing.SetArgs([]string{"bake", "worker", "--load"})
	if err := failing.ExecuteContext(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("tools that cannot be found: %v", err)
	}
}

func TestUnitHelpNamesEveryCommand(t *testing.T) {
	var stdout bytes.Buffer
	if code := Run(t.Context(), []string{"--help"}, &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("--help exited %d", code)
	}
	for _, want := range []string{"infraweave-image", "bake", "binaries", "chart", "smoke", "verify", "manifest", "INFRAWEAVE_IMAGE_", "--config"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, stdout.String())
		}
	}
	stdout.Reset()
	if code := Run(t.Context(), []string{"bake", "--help"}, &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("bake --help exited %d", code)
	}
	flags := []string{
		"--version", "--tag", "--registry", "--binaries", "--cover-binaries", "--platform",
		"--load", "--push", "--label", "--images-file", "--bound",
	}
	for _, flag := range flags {
		if !strings.Contains(stdout.String(), flag) {
			t.Errorf("bake's help lacks %s", flag)
		}
	}
}

func TestUnitTheRepositoryRootHoldsTheModulesGoMod(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("// the module\nmodule "+module+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	below := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := repositoryRoot(below); err != nil || got != dir {
		t.Errorf("root = %s, %v; want %s", got, err, dir)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "go.mod"), []byte("module example.com/other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := repositoryRoot(other); !errors.Is(err, ErrConfig) {
		t.Errorf("another module's root: %v", err)
	}

	cmd := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	tools, err := toolsIn(func() (string, error) { return below, nil })(cmd)
	if err != nil || tools.Root != dir || tools.Stdout != &stdout || tools.Stderr != &stderr || tools.Docker != "docker" {
		t.Errorf("tools below the root = %+v, %v", tools, err)
	}
	if _, err := toolsIn(func() (string, error) { return other, nil })(cmd); !errors.Is(err, ErrConfig) ||
		!strings.Contains(err.Error(), "no directory above the working directory") {
		t.Errorf("outside the repository: %v", err)
	}
	if _, err := toolsIn(func() (string, error) { return "", errStopped })(cmd); !errors.Is(err, errStopped) {
		t.Errorf("no working directory: %v", err)
	}
}

func TestUnitExecuteRunsTheProcesssArguments(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{"infraweave-image", "--version"}
	if code := Execute(); code != 0 {
		t.Errorf("--version exited %d", code)
	}
}

func TestUnitBinariesRequiresAVersionAndAnOutputDirectory(t *testing.T) {
	for name, args := range map[string][]string{
		"no version": {"binaries", "--out", "dist"},
		"no out":     {"binaries", "--version", "1.2.3"},
		"neither":    {"binaries"},
	} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			code := Run(t.Context(), args, &bytes.Buffer{}, &stderr)
			if code != 1 || !strings.HasPrefix(stderr.String(), "infraweave-image: ") || !strings.Contains(stderr.String(), "--version and --out") {
				t.Errorf("exit %d: %q", code, stderr.String())
			}
		})
	}
}

func TestUnitBinariesFlagsEnvironmentAndFileSetTheSameSettings(t *testing.T) {
	want := image.BinariesSettings{
		Version: "1.2.3", Out: "dist", Platforms: []string{"linux/amd64", "linux/arm64"}, Cover: true, Bound: 5 * time.Minute,
	}
	check := func(how string, args []string) {
		t.Helper()
		var got image.BinariesSettings
		root := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, nil })
		cmd, _, _ := root.Find([]string{"binaries"})
		cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			got = c.Binaries
			return err
		}
		root.SetArgs(append([]string{"binaries"}, args...))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		if err := root.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: settings %+v; want %+v", how, got, want)
		}
	}
	check("flags", []string{
		"--version", "1.2.3", "--out", "dist", "--platform", "linux/amd64", "--platform", "linux/arm64", "--cover", "--bound", "5m",
	})
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("binaries:\n  version: 1.2.3\n  out: dist\n  platform: [linux/amd64, linux/arm64]\n  cover: true\n  bound: 5m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("file", []string{"--config", file})
	for k, v := range map[string]string{
		"VERSION": "1.2.3", "OUT": "dist", "PLATFORM": "linux/amd64,linux/arm64", "COVER": "true", "BOUND": "5m",
	} {
		t.Setenv(EnvPrefix+"_BINARIES_"+k, v)
	}
	check("environment", nil)
}

func TestUnitBinariesRunTheGoToolchainInTheRepository(t *testing.T) {
	r := &recorder{}
	root := newRoot(func(cmd *cobra.Command) (image.Tools, error) {
		return image.Tools{Root: t.TempDir(), Runner: r, Git: "git", Go: "go"}, nil
	})
	root.SetArgs([]string{"binaries", "--version", "1.2.3", "--out", "dist"})
	if err := root.ExecuteContext(t.Context()); !errors.Is(err, errStopped) || len(r.calls) != 1 || r.calls[0].Path != "git" {
		t.Errorf("binaries ran %v and returned %v", r.calls, err)
	}
	failing := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, errStopped })
	failing.SetArgs([]string{"binaries", "--version", "1.2.3", "--out", "dist"})
	if err := failing.ExecuteContext(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("tools that cannot be found: %v", err)
	}
}

func TestUnitChartRefusalExitsOne(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), []string{"chart", "--version", "0.1.0", "--image", "x:latest", "--out", t.TempDir()}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "infraweave-image: ") ||
		!strings.Contains(stderr.String(), "the chart's image must be pinned by digest: x:latest") || stdout.Len() != 0 {
		t.Errorf("exit %d: stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestUnitChartFlagsEnvironmentAndFileSetTheSameSettings(t *testing.T) {
	want := image.ChartSettings{Version: "1.2.3", Image: "r@sha256:" + strings.Repeat("a", 64), Out: "charts"}
	check := func(how string, args []string) {
		t.Helper()
		var got image.ChartSettings
		root := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, nil })
		cmd, _, _ := root.Find([]string{"chart"})
		cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			got = c.Chart
			return err
		}
		root.SetArgs(append([]string{"chart"}, args...))
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		if err := root.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		if got != want {
			t.Errorf("%s: settings %+v; want %+v", how, got, want)
		}
	}
	check("flags", []string{"--version", want.Version, "--image", want.Image, "--out", want.Out})
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("chart:\n  version: 1.2.3\n  image: "+want.Image+"\n  out: charts\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("file", []string{"--config", file})
	t.Setenv(EnvPrefix+"_CHART_VERSION", want.Version)
	t.Setenv(EnvPrefix+"_CHART_IMAGE", want.Image)
	t.Setenv(EnvPrefix+"_CHART_OUT", want.Out)
	check("environment", nil)
}

func TestUnitChartRunsHelmInTheRepository(t *testing.T) {
	root := t.TempDir()
	chart := filepath.Join(root, filepath.FromSlash(image.ChartDirectory))
	if err := os.MkdirAll(chart, 0o750); err != nil {
		t.Fatal(err)
	}
	values := "controller:\n  image:\n    repository: ghcr.io/weaveplatform/infraweave-worker\n    digest: \"\"\n"
	if err := os.WriteFile(filepath.Join(chart, "values.yaml"), []byte(values), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	cmd := newRoot(func(*cobra.Command) (image.Tools, error) {
		return image.Tools{Root: root, Runner: r, Helm: "helm"}, nil
	})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"chart", "--version", "1.2.3", "--out", "charts", "--image", "ghcr.io/weaveplatform/infraweave-worker@sha256:" + strings.Repeat("b", 64)})
	err := cmd.ExecuteContext(t.Context())
	if !errors.Is(err, errStopped) || len(r.calls) != 1 || r.calls[0].Path != "helm" {
		t.Errorf("chart ran %v and returned %v", r.calls, err)
	}
	failing := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, errStopped })
	failing.SetArgs([]string{"chart", "--version", "1", "--out", "c", "--image", "r@sha256:" + strings.Repeat("b", 64)})
	if err := failing.ExecuteContext(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("tools that cannot be found: %v", err)
	}
}
