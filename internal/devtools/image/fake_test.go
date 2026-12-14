package image

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// revision is what the fake git rev-parse HEAD prints.
const revision = "0123456789abcdef0123456789abcdef01234567"

// commitTime is what the fake git show prints.
const commitTime = "2026-12-01T10:20:30Z"

// builtBytes are the bytes the fake go build writes for arch.
func builtBytes(arch string) []byte { return []byte("binary for " + arch) }

// call is one command the fake host ran.
type call struct {
	name string
	args []string
	env  []string
}

func (c call) line() string { return strings.Join(append([]string{c.name}, c.args...), " ") }

// host stands in for git and the Docker CLI: git rev-parse prints
// revision, bake --print resolves the four targets from the BAKE_*
// variables as the bake file does, bake writes each target's index digest
// to its metadata file, and docker image inspect prints an image ID.
type host struct {
	t     *testing.T
	mu    sync.Mutex
	calls []call
	// fail names a verb, such as "git rev-parse" or "docker buildx bake",
	// that exits 1 after writing to standard error.
	fail string
	// print, when set, is what bake --print prints.
	print string
	// digest, when set, replaces the index digest bake records, and id the
	// image ID docker image inspect prints.
	digest, id string
	// packagedValues is the values.yaml helm package found in the chart
	// directory it was given.
	packagedValues string
}

func newHost(t *testing.T) *host {
	t.Helper()
	return &host{t: t}
}

func (h *host) Start(s command.Spec) (command.Process, error) {
	name := filepath.Base(s.Path)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call{name: name, args: slices.Clone(s.Args), env: slices.Clone(s.Env)})
	verb := name + " " + s.Args[0]
	if len(s.Args) > 1 && s.Args[0] == "image" {
		verb += " " + s.Args[1]
	}
	if name == "docker" && len(s.Args) > 2 && s.Args[1] == "bake" {
		verb = "docker buildx bake"
		if slices.Contains(s.Args, "--print") {
			verb += " --print"
		}
	}
	out := writer(s.Stdout)
	if h.fail == verb {
		_, _ = fmt.Fprintf(writer(s.Stderr), "%s: the fake failed\n", verb)
		return done(&command.ExitError{Code: 1}), nil
	}
	switch verb {
	case "git rev-parse":
		_, _ = fmt.Fprintln(out, revision)
	case "git show":
		_, _ = fmt.Fprintln(out, commitTime)
	case "go build":
		if err := os.WriteFile(s.Args[slices.Index(s.Args, "-o")+1], builtBytes(environment(s.Env)["GOARCH"]), 0o600); err != nil {
			return nil, err
		}
	case "docker buildx bake --print":
		if h.print != "" {
			_, _ = io.WriteString(out, h.print)
			break
		}
		_, _ = out.Write(h.definition(s))
	case "docker buildx bake":
		_, _ = fmt.Fprintln(writer(s.Stderr), "#1 building")
		if err := h.metadata(s); err != nil {
			return nil, err
		}
	case "helm package":
		raw, err := os.ReadFile(filepath.Join(s.Args[1], "values.yaml")) //nolint:forbidigo // the chart copy helm was given, in a temporary directory
		if err != nil {
			return nil, err
		}
		h.packagedValues = string(raw)
		_, _ = fmt.Fprintln(out, "Successfully packaged chart and saved it to: x.tgz")
	case "docker image inspect":
		id := h.id
		if id == "" {
			id = "sha256:" + strings.Repeat("c", 64)
		}
		_, _ = fmt.Fprintln(out, id)
	}
	return done(nil), nil
}

// definition is bake --print's output for the targets s names, as the
// bake file resolves them in s's environment.
func (h *host) definition(s command.Spec) []byte {
	env := environment(s.Env)
	registry := env["BAKE_REGISTRY"]
	if registry == "" {
		registry = "ghcr.io/weaveplatform"
	}
	var names []string
	for _, a := range s.Args[slices.Index(s.Args, "--print")+1:] {
		switch a {
		case "cover":
			names = append(names, TargetServerCover, TargetWorkerCover)
		case "runner":
			names = append(names, RunnerPrefix+"terraform", RunnerPrefix+"test-support")
		default:
			names = append(names, a)
		}
	}
	def := map[string]map[string]any{}
	for _, n := range names {
		if kind, ok := strings.CutPrefix(n, RunnerPrefix); ok {
			def[n] = map[string]any{
				"context": "deploy/images/" + n, "tags": []string{registry + "/infraweave-runner-" + kind + ":" + env["BAKE_TAG"]},
				"platforms": Platforms,
			}
			continue
		}
		repo, suffix, ctx := "infraweave", "", env["BAKE_BINARIES"]
		if strings.HasPrefix(n, TargetWorker) {
			repo = "infraweave-worker"
		}
		if strings.HasSuffix(n, "-cover") {
			suffix, ctx = "-cover", env["BAKE_COVER_BINARIES"]
		}
		def[n] = map[string]any{
			"context": ctx, "tags": []string{registry + "/" + repo + ":" + env["BAKE_TAG"] + suffix},
			"platforms": Platforms,
		}
	}
	raw, err := json.Marshal(map[string]any{"target": def})
	if err != nil {
		h.t.Fatal(err)
	}
	return raw
}

// metadata writes the metadata file bake writes after a push: each
// target's index digest, beside a key that names no target.
func (h *host) metadata(s command.Spec) error {
	file := s.Args[slices.Index(s.Args, "--metadata-file")+1]
	m := map[string]any{"buildx.build.warnings": []string{}}
	for _, a := range s.Args {
		if !strings.HasPrefix(a, "-") && a != "buildx" && a != "bake" && a != file && a != BakeFile {
			d := h.digest
			if d == "" {
				d = "sha256:" + strings.Repeat("d", 64)
			}
			m[a] = map[string]any{"containerimage.digest": d, "image.name": a}
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(file, raw, 0o600)
}

// ran returns the calls whose line starts with prefix.
func (h *host) ran(prefix string) []call {
	h.mu.Lock()
	defer h.mu.Unlock()
	var found []call
	for _, c := range h.calls {
		if c.line() == prefix || strings.HasPrefix(c.line(), prefix+" ") {
			found = append(found, c)
		}
	}
	return found
}

// build is the one bake call that builds.
func (h *host) build(t *testing.T) call {
	t.Helper()
	var builds []call
	for _, c := range h.ran("docker buildx bake") {
		if !slices.Contains(c.args, "--print") {
			builds = append(builds, c)
		}
	}
	if len(builds) != 1 {
		t.Fatalf("bake built %d times: %v", len(builds), h.calls)
	}
	return builds[0]
}

// environment is env as a map, the last value of a name winning, as it
// does for a process.
func environment(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

type process struct {
	done chan struct{}
	err  error
}

func done(err error) *process {
	p := &process{done: make(chan struct{}), err: err}
	close(p.done)
	return p
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// fixture is a repository root holding both Dockerfiles and the release
// and -cover binaries' sums, and tools that run on h.
type fixture struct {
	root   string
	h      *host
	t      Tools
	stderr *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	for file, content := range map[string]string{
		ServerDockerfile:     "FROM base AS release\n# server\n",
		WorkerDockerfile:     "FROM base AS release\n# worker\n",
		"dist/" + Sums:       "aaaa  infraweave-linux-amd64\n",
		"dist-cover/" + Sums: "bbbb  infraweave-linux-amd64\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t)
	stderr := &bytes.Buffer{}
	return &fixture{root: root, h: h, stderr: stderr, t: Tools{
		Root: root, Runner: h, Docker: "docker", Go: "go", Git: "git", Helm: "helm",
		Environ: func() []string { return []string{"PATH=/bin", "BAKE_TAG=from-the-caller"} },
		Stdout:  io.Discard, Stderr: stderr,
	}}
}

// settings loads target's linux/amd64 image with the defaults the
// command's flags give.
func settings(targets ...string) BakeSettings {
	return BakeSettings{
		Targets: targets, Version: "0.0.0-check", Binaries: "dist", CoverBinaries: "dist-cover",
		Platform: "linux/amd64", Load: true,
	}
}
