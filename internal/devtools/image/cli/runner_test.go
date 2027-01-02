package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// runnerRoot is a copy of the repository's deploy/images, bake file and
// generated pins, a root the runner commands read as they read the repository.
func runnerRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	copyFile := func(rel string) error {
		content, err := repofiles.Read(t, rel)
		if err != nil {
			return err
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, content, 0o600)
	}
	err := repofiles.Walk(t, runnerimage.Directory, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "__pycache__":
			return filepath.SkipDir
		case !d.Type().IsRegular():
			return nil
		}
		return copyFile(filepath.ToSlash(p))
	})
	if err == nil {
		err = copyFile(image.BakeFile)
	}
	if err == nil {
		err = copyFile(runnerimage.Generated)
	}
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// runIn runs args on tools rooted at root whose commands r records and
// stops, returning standard output and the error.
func runIn(t *testing.T, root string, r *recorder, args ...string) (string, error) {
	t.Helper()
	cmd := newRoot(func(cmd *cobra.Command) (image.Tools, error) {
		return image.Tools{Root: root, Runner: r, Git: "git", Docker: "docker", Stderr: cmd.ErrOrStderr()}, nil
	})
	var stdout bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.ExecuteContext(t.Context())
	return stdout.String(), err
}

func TestUnitBakeOfARunnerChecksTheGeneratedFilesFirst(t *testing.T) {
	root := runnerRoot(t)
	for _, target := range []string{"runner-pulumi", "runner"} {
		r := &recorder{}
		if _, err := runIn(t, root, r, "bake", target, "--platform", "linux/amd64", "--load"); !errors.Is(err, errStopped) ||
			len(r.calls) != 1 || r.calls[0].Path != "git" {
			t.Errorf("%s with current pins ran %v and returned %v", target, r.calls, err)
		}
	}
	dockerfile := filepath.Join(root, filepath.FromSlash(runnerimage.Directory), "runner-pulumi", "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte("FROM alpine:3.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	_, err := runIn(t, root, r, "bake", "runner-pulumi", "--platform", "linux/amd64", "--load")
	if err == nil || !strings.Contains(err.Error(), "generated files differ: deploy/images/runner-pulumi/Dockerfile") || len(r.calls) != 0 {
		t.Errorf("a stale Dockerfile ran %v and returned %v", r.calls, err)
	}
	r = &recorder{}
	if _, err := runIn(t, root, r, "bake", "worker", "--platform", "linux/amd64", "--load"); !errors.Is(err, errStopped) {
		t.Errorf("a worker build checked the runner images: %v", err)
	}

	s := image.BakeSettings{Targets: []string{"runner-terraform"}}
	if _, err := prepareRunners(t.TempDir(), &s, ""); err == nil {
		t.Error("a root without deploy/images prepared a runner build")
	}
}

func TestUnitRunnerVersionNeedsExactlyOneRunnerTarget(t *testing.T) {
	root := runnerRoot(t)
	for _, targets := range [][]string{{"worker"}, {"runner"}, {"runner-terraform", "runner-opentofu"}} {
		r := &recorder{}
		args := append(append([]string{"bake"}, targets...), "--runner-version", "1.6.6", "--platform", "linux/amd64", "--load")
		if _, err := runIn(t, root, r, args...); !errors.Is(err, errRunnerVersion) || len(r.calls) != 0 {
			t.Errorf("%v: ran %v and returned %v", targets, r.calls, err)
		}
	}
	r := &recorder{}
	if _, err := runIn(t, root, r, "bake", "runner-test-support", "--runner-version", "", "--platform", "linux/amd64", "--load"); !errors.Is(err, errStopped) {
		t.Errorf("an empty version is the default: %v", err)
	}

	s := image.BakeSettings{Targets: []string{"runner-terraform"}}
	cleanup, err := prepareRunners(root, &s, "1.0.0")
	cleanup()
	if err == nil || !strings.Contains(err.Error(), "version is not an approved build input") {
		t.Errorf("an unapproved version: %v", err)
	}
	in, err := runnerimage.ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	previous := in.Tools["terraform"].Previous
	versions := filepath.Join(root, filepath.FromSlash(runnerimage.Directory), "versions.json")
	raw, err := repofiles.Read(t, versions)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["cohorts"] = map[string]any{"terraform": []any{map[string]any{"version": previous.Version, "sha256": previous.SHA256}}}
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(versions, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	recipe, err := runnerimage.Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	s = image.BakeSettings{Targets: []string{"runner-terraform"}}
	cleanup, err = prepareRunners(root, &s, previous.Version)
	if err != nil {
		t.Fatal(err)
	}
	dir := s.Contexts["runner-terraform"]
	dockerfile, err := repofiles.Read(t, filepath.Join(dir, "Dockerfile"))
	if err != nil || !strings.Contains(string(dockerfile), `image.version="`+previous.Version+`"`) || s.RunnerRecipe != recipe {
		t.Errorf("context %s, recipe %s (want %s), Dockerfile %v:\n%s", dir, s.RunnerRecipe, recipe, err, dockerfile)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("cleanup left %s", dir)
	}
	if err := os.WriteFile(versions, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareRunners(root, &s, previous.Version); err == nil {
		t.Error("a malformed versions.json prepared a build")
	}
}

func TestUnitRunnerMatrixPrintsTheInclude(t *testing.T) {
	root := runnerRoot(t)
	out, err := runIn(t, root, &recorder{}, "runner", "matrix")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") || !strings.HasPrefix(out, `{"include":[{"kind":"terraform","tag":`) {
		t.Errorf("matrix printed %q; want one line", out)
	}
	var got struct {
		Include []runnerimage.Candidate `json:"include"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	in, err := runnerimage.ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Include, in.Matrix()) {
		t.Errorf("matrix %+v; want %+v", got.Include, in.Matrix())
	}
	if _, err := runIn(t, t.TempDir(), &recorder{}, "runner", "matrix"); err == nil {
		t.Error("a root without versions.json printed a matrix")
	}
}

func TestUnitRunnerGenerateRecipeAndValidateRevision(t *testing.T) {
	root := runnerRoot(t)
	want, err := runnerimage.Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := runIn(t, root, &recorder{}, "runner", "recipe"); err != nil || out != want+"\n" {
		t.Errorf("recipe printed %q, %v; want %s", out, err, want)
	}
	if _, err := runIn(t, t.TempDir(), &recorder{}, "runner", "recipe"); err == nil {
		t.Error("a root without deploy/images printed a recipe")
	}

	pins := filepath.Join(root, filepath.FromSlash(runnerimage.Generated))
	if err := os.WriteFile(pins, []byte("package runnerimages\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("runner:\n  generate:\n    check: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"runner", "generate", "--check"}, {"runner", "generate", "--config", file}} {
		if _, err := runIn(t, root, &recorder{}, args...); err == nil || !strings.Contains(err.Error(), "generated files differ: "+runnerimage.Generated) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := runIn(t, root, &recorder{}, "runner", "generate"); err != nil {
		t.Fatal(err)
	}
	if _, err := runIn(t, root, &recorder{}, "runner", "generate", "--check"); err != nil {
		t.Errorf("check after generate: %v", err)
	}

	if _, err := runIn(t, root, &recorder{}, "runner", "validate-revision"); !errors.Is(err, errNoBase) {
		t.Errorf("no base: %v", err)
	}
	// The recorder fails git show, as git fails for a base without a lock.
	r := &recorder{}
	if _, err := runIn(t, root, r, "runner", "validate-revision", "--base", "main"); err != nil || len(r.calls) != 1 {
		t.Errorf("a base without a lock ran %v and returned %v", r.calls, err)
	}
	t.Setenv(EnvPrefix+"_RUNNER_VALIDATE_REVISION_BASE", "from-the-environment")
	r = &recorder{}
	if _, err := runIn(t, root, r, "runner", "validate-revision"); err != nil || len(r.calls) != 1 ||
		!strings.Contains(strings.Join(r.calls[0].Args, " "), "from-the-environment:deploy/images/images.lock.json") {
		t.Errorf("the environment's base ran %v and returned %v", r.calls, err)
	}

	failing := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, errStopped })
	failing.SetArgs([]string{"runner", "recipe"})
	if err := failing.ExecuteContext(t.Context()); !errors.Is(err, errStopped) {
		t.Errorf("tools that cannot be found: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(bad, []byte("runner:\n  recipe:\n    colour: blue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runIn(t, root, &recorder{}, "runner", "recipe", "--config", bad); !errors.Is(err, ErrConfig) {
		t.Errorf("an unknown key: %v", err)
	}
}

func TestUnitLockReusablePrintsTrueOrFalse(t *testing.T) {
	root := runnerRoot(t)
	lock := filepath.Join(root, filepath.FromSlash(runnerimage.Directory), "images.lock.json")
	recipe, err := runnerimage.Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	l, err := runnerimage.ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	for kind, e := range l.Images {
		e.Recipe = recipe
		l.Images[kind] = e
	}
	if err := image.WriteJSON(lock, l); err != nil {
		t.Fatal(err)
	}
	if out, err := runIn(t, root, &recorder{}, "runner", "lock-reusable"); err != nil || out != "true\n" {
		t.Errorf("a lock of the current recipe printed %q, %v", out, err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if out, err := runIn(t, root, &recorder{}, "runner", "lock-reusable"); err != nil || out != "false\n" {
		t.Errorf("no lock printed %q, %v", out, err)
	}
	if err := os.WriteFile(lock, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runIn(t, root, &recorder{}, "runner", "lock-reusable"); err == nil {
		t.Error("a malformed lock printed an answer")
	}
}

func TestUnitRunnerCommandsNeedTheirArguments(t *testing.T) {
	root := runnerRoot(t)
	lock := filepath.Join(root, filepath.FromSlash(runnerimage.Directory), "images.lock.json")
	for _, args := range [][]string{
		{"runner", "record"},
		{"runner", "record", "a", "b", "--output", "x"},
		{"runner", "verify-candidate"},
		{"runner", "promote"},
		{"runner", "accept-promotion"},
		{"runner", "promote", lock, lock},
		{"runner", "lock-reusable", lock},
	} {
		r := &recorder{}
		if _, err := runIn(t, root, r, args...); err == nil || len(r.calls) != 0 {
			t.Errorf("%v ran %v and returned %v", args, r.calls, err)
		}
	}
	r := &recorder{}
	if _, err := runIn(t, root, r, "runner", "record", "metadata"); !errors.Is(err, errNoOutput) || len(r.calls) != 0 {
		t.Errorf("record without --output ran %v and returned %v", r.calls, err)
	}
	r = &recorder{}
	if _, err := runIn(t, root, r, "runner", "record", "metadata", "--output", filepath.Join(t.TempDir(), "lock.json")); !errors.Is(err, errStopped) ||
		len(r.calls) != 1 || r.calls[0].Path != "git" {
		t.Errorf("record ran %v and returned %v", r.calls, err)
	}
	r = &recorder{}
	if _, err := runIn(t, root, r, "runner", "verify-candidate", lock); !errors.Is(err, errStopped) || len(r.calls) != 1 || r.calls[0].Path != "docker" {
		t.Errorf("verify-candidate ran %v and returned %v", r.calls, err)
	}
	l, err := runnerimage.ReadLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	for kind, e := range l.Images {
		e.Recipe = strings.Repeat("0", 64)
		l.Images[kind] = e
	}
	if err := image.WriteJSON(lock, l); err != nil {
		t.Fatal(err)
	}
	r = &recorder{}
	if _, err := runIn(t, root, r, "runner", "promote", lock); err == nil || !strings.Contains(err.Error(), "unapproved recipe/tag") || len(r.calls) != 0 {
		t.Errorf("promote of another recipe ran %v and returned %v", r.calls, err)
	}
	t.Setenv("GITHUB_REPOSITORY", "weaveplatform/infraweave")
	t.Setenv("GITHUB_REF", "refs/heads/feature")
	r = &recorder{}
	if _, err := runIn(t, root, r, "runner", "accept-promotion", lock); err == nil ||
		!strings.Contains(err.Error(), "restricted to the trusted main publisher") || len(r.calls) != 0 {
		t.Errorf("accept-promotion off main ran %v and returned %v", r.calls, err)
	}
}
