package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var digest = "sha256:" + strings.Repeat("a", 64)

// registry answers docker buildx imagetools inspect --raw with an index
// of both platforms, each at digest, and records every command.
type registry struct{ calls []string }

func (r *registry) Start(s command.Spec) (command.Process, error) {
	line := strings.Join(append([]string{filepath.Base(s.Path)}, s.Args...), " ")
	r.calls = append(r.calls, line)
	if !strings.HasPrefix(line, "docker buildx imagetools inspect ") || !strings.HasSuffix(line, " --raw") {
		return nil, errStopped
	}
	_, _ = fmt.Fprintf(s.Stdout, `{"manifests":[`+
		`{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},`+
		`{"digest":%q,"platform":{"os":"linux","architecture":"arm64"}},`+
		`{"digest":%q,"platform":{"os":"unknown","architecture":"unknown"}}]}`, digest, digest, digest)
	return exited{}, nil
}

// exited is a process that exited 0.
type exited struct{}

func (exited) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}
func (exited) Wait() error                                  { return nil }
func (exited) Terminate(time.Duration, time.Duration) error { return nil }

// releaseRoot is a repository root holding a runner lock, and a release's
// binaries' sums and chart package below it.
func releaseRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		image.RunnerLock: `{"images":{"terraform":{"reference":"ghcr.io/weaveplatform/infraweave-runner-terraform@` + digest + `"}}}`,
		"dist/" + image.Sums: strings.Repeat("b", 64) + "  infraweave-linux-amd64\n" +
			strings.Repeat("c", 64) + "  infraweave-linux-arm64\n",
		"charts/infraweave-workers-0.1.0.tgz": "chart",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// runOn runs the command tree on runner in root and returns its error and
// standard output.
func runOn(t *testing.T, root string, runner command.Runner, args ...string) (string, error) {
	t.Helper()
	var stdout bytes.Buffer
	cmd := newRoot(func(c *cobra.Command) (image.Tools, error) {
		return image.Tools{Root: root, Runner: runner, Docker: "docker", Git: "git", Stdout: c.OutOrStdout(), Stderr: io.Discard}, nil
	})
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(t.Context())
	return stdout.String(), err
}

// document is the file at path below root, which the test wrote.
func document(t *testing.T, root, path string) map[string]any {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "{\n  \"binaries\": {\n") || !strings.HasSuffix(string(raw), "\n}\n") {
		t.Errorf("%s is not sorted, indented JSON ending in a newline:\n%s", path, raw)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestUnitSmokeRefusesAnUnknownTarget(t *testing.T) {
	for name, args := range map[string][]string{
		"runner target": {"smoke", "runner-terraform", "r", "--platform", "linux/amd64", "--version", "1"},
		"no reference":  {"smoke", "server", "--platform", "linux/amd64", "--version", "1"},
		"verify runner": {"verify", "runner-terraform", "r", "--binaries", "dist"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &recorder{}
			if _, err := runOn(t, t.TempDir(), r, args...); err == nil || len(r.calls) != 0 {
				t.Errorf("ran %v and returned %v", r.calls, err)
			}
		})
	}
	var stderr bytes.Buffer
	if code := Run(t.Context(), []string{"smoke", "worker-x", "r"}, &bytes.Buffer{}, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "infraweave-image: config: target worker-x is none of server, server-cover, worker, worker-cover") {
		t.Errorf("exit %d: %s", code, stderr.String())
	}
}

func TestUnitSmokeAndVerifyRunDockerOnTheirSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("smoke:\n  platform: linux/arm64\n  version: 1.2.3\n  revision: abc\n"+
		"verify:\n  binaries: dist\n  revision: abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"smoke flags":  {"smoke", "worker", "r", "--platform", "linux/arm64", "--version", "1.2.3"},
		"smoke file":   {"smoke", "server-cover", "r", "--config", file},
		"verify flags": {"verify", "worker", "r@" + digest, "--binaries", "dist"},
		"verify file":  {"verify", "server", "r@" + digest, "--config", file},
		"verify cover": {"verify", "server-cover", "r@" + digest, "--binaries", "dist-cover"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &recorder{}
			_, err := runOn(t, t.TempDir(), r, args...)
			if !errors.Is(err, errStopped) || len(r.calls) != 1 || r.calls[0].Path != "docker" {
				t.Errorf("ran %v and returned %v", r.calls, err)
			}
		})
	}
	for _, args := range [][]string{
		{"smoke", "worker", "r", "--platform", "linux/arm64", "--version", "1"},
		{"verify", "worker", "r", "--binaries", "dist"},
		{"manifest", "worker", "--version", "1"},
		{"manifest", "server", "--version", "1"},
	} {
		failing := newRoot(func(*cobra.Command) (image.Tools, error) { return image.Tools{}, errStopped })
		failing.SetArgs(args)
		if err := failing.ExecuteContext(t.Context()); !errors.Is(err, errStopped) {
			t.Errorf("%v with tools that cannot be found: %v", args, err)
		}
		bad := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(bad, []byte(args[0]+":\n  colour: blue\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := runOn(t, t.TempDir(), &recorder{}, append(args, "--config", bad)...); !errors.Is(err, ErrConfig) {
			t.Errorf("%v with an unknown key: %v", args, err)
		}
	}
}

func TestUnitManifestWorkerWritesTheDocument(t *testing.T) {
	root := releaseRoot(t)
	r := &registry{}
	t.Setenv(EnvPrefix+"_MANIFEST_WORKER_CHART_DIGEST", digest)
	_, err := runOn(t, root, r, "manifest", "worker", "--version", "0.1.0", "--revision", "abc",
		"--image", "ghcr.io/weaveplatform/infraweave-worker@"+digest, "--binaries", "dist",
		"--chart-source", "oci://ghcr.io/weaveplatform/charts/infraweave-workers",
		"--chart-package", "charts/infraweave-workers-0.1.0.tgz", "--out", "worker-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	m := document(t, root, "worker-artifacts.json")
	chart, _ := m["chart"].(map[string]any)
	runners, _ := m["runner_images"].(map[string]any)
	platforms, _ := m["platforms"].(map[string]any)
	if m["kind"] != "worker-artifacts" || m["revision"] != "abc" || chart["digest"] != digest ||
		chart["sha256"] != "sha256:cc57fc1903e444cf6a726490b43b27ee9f87facc037f86872201847c565b45fb" ||
		runners["terraform"] != "ghcr.io/weaveplatform/infraweave-runner-terraform@"+digest ||
		platforms["linux/arm64"] != digest || len(platforms) != 2 {
		t.Errorf("worker-artifacts.json = %v", m)
	}
	if len(r.calls) != 1 {
		t.Errorf("ran %v; want the one index inspect", r.calls)
	}
}

func TestUnitManifestServerWritesTheDocument(t *testing.T) {
	root := releaseRoot(t)
	file := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(file, []byte("manifest:\n  server:\n    version: 0.1.0\n    revision: abc\n"+
		"    image: ghcr.io/weaveplatform/infraweave@"+digest+"\n    binaries: dist\n    out: server-image.json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runOn(t, root, &registry{}, "manifest", "server", "--config", file); err != nil {
		t.Fatal(err)
	}
	m := document(t, root, "server-image.json")
	ports, _ := m["ports"].(map[string]any)
	if m["kind"] != "server-image" || m["user"] != "65532:65532" || ports["admin"] != 9090.0 || ports["api"] != 8080.0 {
		t.Errorf("server-image.json = %v", m)
	}
	if _, err := runOn(t, root, &registry{}, "manifest", "server", "--config", file, "--image", "x:latest"); err == nil ||
		!strings.Contains(err.Error(), "the server image must be pinned by digest: x:latest") {
		t.Errorf("a tagged image: %v", err)
	}
}

func TestUnitManifestSignerRefDefaultsToMain(t *testing.T) {
	root := releaseRoot(t)
	server := []string{
		"manifest", "server", "--version", "0.1.0", "--revision", "abc",
		"--image", "ghcr.io/weaveplatform/infraweave@" + digest, "--binaries", "dist", "--out", "server-image.json",
	}
	worker := []string{
		"manifest", "worker", "--version", "0.1.0", "--revision", "abc",
		"--image", "ghcr.io/weaveplatform/infraweave-worker@" + digest, "--binaries", "dist",
		"--chart-source", "oci://ghcr.io/weaveplatform/charts/infraweave-workers", "--chart-digest", digest,
		"--chart-package", "charts/infraweave-workers-0.1.0.tgz", "--out", "worker-artifacts.json",
	}
	identity := func(name string) any {
		signature, _ := document(t, root, name)["signature"].(map[string]any)
		return signature["identity"]
	}
	for _, c := range []struct {
		args       []string
		out, main  string
		workflow   string
		envSetting string
	}{
		{server, "server-image.json", image.ServerSigner, "server-image.yml", EnvPrefix + "_MANIFEST_SERVER_SIGNER_REF"},
		{worker, "worker-artifacts.json", image.WorkerSigner, "worker-artifacts.yml", EnvPrefix + "_MANIFEST_WORKER_SIGNER_REF"},
	} {
		if _, err := runOn(t, root, &registry{}, c.args...); err != nil {
			t.Fatal(err)
		}
		if got := identity(c.out); got != c.main {
			t.Errorf("%s without --signer-ref: identity %v; want %s", c.out, got, c.main)
		}
		if _, err := runOn(t, root, &registry{}, append(c.args, "--signer-ref", "refs/heads/cloud-run/fix")...); err != nil {
			t.Fatal(err)
		}
		want := "https://github.com/weaveplatform/infraweave/.github/workflows/" + c.workflow + "@refs/heads/cloud-run/fix"
		if got := identity(c.out); got != want {
			t.Errorf("%s with --signer-ref: identity %v; want %s", c.out, got, want)
		}
		t.Setenv(c.envSetting, "refs/heads/feature")
		if _, err := runOn(t, root, &registry{}, c.args...); !errors.Is(err, image.ErrImage) ||
			!strings.Contains(err.Error(), "the signing ref must be main or a cloud-run branch: refs/heads/feature") {
			t.Errorf("%s with the setting on another ref: %v", c.out, err)
		}
	}
}
