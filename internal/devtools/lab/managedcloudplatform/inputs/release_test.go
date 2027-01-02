package inputs_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	revision    = "0123456789abcdef0123456789abcdef01234567"
	serverImage = "ghcr.io/weaveplatform/infraweave@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// git answers rev-parse with head, or fails with err.
type git struct {
	head  string
	err   error
	calls [][]string
}

func (g *git) Start(s command.Spec) (command.Process, error) {
	g.calls = append(g.calls, s.Args)
	if g.err != nil {
		return nil, g.err
	}
	if slices.Contains(s.Args, "rev-parse") && s.Stdout != nil {
		_, _ = fmt.Fprintln(s.Stdout, g.head)
	}
	return done{}, nil
}

// done is a process that has exited 0.
type done struct{}

func (done) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}
func (done) Wait() error                                  { return nil }
func (done) Terminate(time.Duration, time.Duration) error { return nil }

func lab(g *git) acceptancerun.Lab { return acceptancerun.Lab{Commands: g, Git: "git"} }

// artifacts writes testdata/worker-artifacts.json, changed by mutate.
func artifacts(t *testing.T, mutate func(map[string]any)) string {
	t.Helper()
	raw, err := fs.ReadFile(repofiles.FS(t, testdata), "worker-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(v)
	}
	path := filepath.Join(t.TempDir(), "worker-artifacts.json")
	if err := os.WriteFile(path, encode(t, v), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A release pins the checkout's HEAD, the server image and exactly the
// artifact keys of the published worker-artifacts.json.
func TestUnitReadReleasePinsTheCheckoutAndThePublishedArtifacts(t *testing.T) {
	g := &git{head: revision}
	root := t.TempDir()
	r, err := inputs.ReadRelease(t.Context(), lab(g), root, artifacts(t, nil), serverImage)
	if err != nil {
		t.Fatal(err)
	}
	if r.ModuleRevision != revision || r.ServerImage != serverImage {
		t.Errorf("Release = %+v", r)
	}
	got := r.Artifacts()
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := slices.Sorted(slices.Values(inputs.ArtifactKeys))
	if !slices.Equal(keys, want) || string(got["revision"]) != `"`+revision+`"` {
		t.Errorf("Artifacts() = %v; want exactly %v", keys, want)
	}
	if len(g.calls) == 0 || !slices.Contains(g.calls[0], "rev-parse") || !slices.Contains(g.calls[0], root) {
		t.Errorf("git calls %v; want rev-parse HEAD in the checkout", g.calls)
	}
}

// Every problem of one release is reported together.
func TestUnitReadReleaseReportsEveryProblem(t *testing.T) {
	for name, c := range map[string]struct {
		artifacts func(*testing.T) string
		image     string
		git       *git
		want      []string
	}{
		"nothing supplied": {
			func(*testing.T) string { return "" }, "", &git{head: revision},
			[]string{"no --worker-artifacts", "no --server-image"},
		},
		"unreadable": {
			func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.json") }, serverImage, &git{head: revision},
			[]string{"--worker-artifacts is not a readable"},
		},
		"not json": {func(t *testing.T) string {
			p := filepath.Join(t.TempDir(), "a.json")
			if err := os.WriteFile(p, []byte("["), 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		}, serverImage, &git{head: revision}, []string{"--worker-artifacts is not a readable"}},
		"everything wrong": {func(t *testing.T) string {
			return artifacts(t, func(v map[string]any) {
				v["kind"], v["revision"], v["runner_images"] = "server-image", "main", map[string]any{}
				v["controller_image"] = "ghcr.io/weaveplatform/infraweave-worker:latest"
				chart := v["chart"].(map[string]any) //nolint:forcetypeassert // the fixture's shape
				chart["source"], chart["digest"], chart["sha256"], chart["version"] = "https://ghcr.io/charts", "sha256:x", "x", ""
			})
		}, "ghcr.io/weaveplatform/infraweave:latest", &git{head: "dirty"}, []string{
			"schema 1", "revision is missing or not a commit", "runner_images are missing", "controller_image must be an image reference pinned",
			"chart source", "chart version", "chart digest", "chart sha256", "--server-image must be", "HEAD is not a commit",
		}},
		"chart keys": {func(t *testing.T) string {
			return artifacts(t, func(v map[string]any) { delete(v["chart"].(map[string]any), "digest") }) //nolint:forcetypeassert // the fixture's shape
		}, serverImage, &git{head: revision}, []string{"chart must have exactly"}},
		"no chart": {func(t *testing.T) string {
			return artifacts(t, func(v map[string]any) { delete(v, "chart") })
		}, serverImage, &git{head: revision}, []string{"chart must have exactly"}},
		"runner tag": {func(t *testing.T) string {
			return artifacts(t, func(v map[string]any) { v["runner_images"] = map[string]any{"terraform": "x:latest"} })
		}, serverImage, &git{head: revision}, []string{"runner_images.terraform must be"}},
		"git fails": {
			func(t *testing.T) string { return artifacts(t, nil) }, serverImage, &git{err: errors.New("no git")},
			[]string{"HEAD commit could not be read"},
		},
	} {
		_, err := inputs.ReadRelease(t.Context(), lab(c.git), t.TempDir(), c.artifacts(t), c.image)
		if !errors.Is(err, inputs.ErrRelease) {
			t.Errorf("%s: %v; want ErrRelease", name, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v; want it to say %q", name, err, w)
			}
		}
	}
}

const (
	serverCover = "ghcr.io/weaveplatform/infraweave@sha256:" + "6666666666666666666666666666666666666666666666666666666666666666"
	workerCover = "ghcr.io/weaveplatform/infraweave-worker@sha256:" + "7777777777777777777777777777777777777777777777777777777777777777"
)

// imagesFile writes an images.json naming images.
func imagesFile(t *testing.T, images map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "images.json")
	if err := (image.Images{Schema: image.ImagesSchema, Images: images}).Write(path); err != nil {
		t.Fatal(err)
	}
	return path
}

// A coverage run reads the -cover references from the two publications'
// images.json files and deploys them in place of the server and worker
// controller images, keeping every other pin of the release.
func TestUnitACoverageReleaseDeploysTheCoverImages(t *testing.T) {
	c, err := inputs.ReadCoverImages([]string{
		imagesFile(t, map[string]string{image.TargetServer: serverImage, image.TargetServerCover: serverCover}),
		imagesFile(t, map[string]string{image.TargetWorkerCover: workerCover}),
	})
	if err != nil || c.Server != serverCover || c.Worker != workerCover {
		t.Fatalf("ReadCoverImages = %+v, %v", c, err)
	}
	r, err := inputs.ReadRelease(t.Context(), lab(&git{head: revision}), t.TempDir(), artifacts(t, nil), serverImage)
	if err != nil {
		t.Fatal(err)
	}
	cover := r.WithCover(c)
	if cover.ServerImage != serverCover || string(cover.Artifacts()["controller_image"]) != `"`+workerCover+`"` {
		t.Errorf("WithCover = %+v", cover)
	}
	for key, raw := range r.Artifacts() {
		if key != "controller_image" && string(cover.Artifacts()[key]) != string(raw) {
			t.Errorf("WithCover changed %s: %s; want %s", key, cover.Artifacts()[key], raw)
		}
	}
	if r.ServerImage != serverImage || string(r.Artifacts()["controller_image"]) == `"`+workerCover+`"` {
		t.Errorf("WithCover changed the release it was given: %+v", r)
	}
}

// A coverage run without both -cover references, or with an images.json
// that does not read or disagrees with another, names what is missing.
func TestUnitACoverageReleaseNamesWhatIsMissing(t *testing.T) {
	unreadable := filepath.Join(t.TempDir(), "images.json")
	if err := os.WriteFile(unreadable, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		files []string
		want  []string
	}{
		"none":        {nil, []string{"holds no " + image.TargetServerCover, "holds no " + image.TargetWorkerCover, inputs.CoverImagesDispatch}},
		"server only": {[]string{imagesFile(t, map[string]string{image.TargetServerCover: serverCover})}, []string{"holds no " + image.TargetWorkerCover, inputs.CoverImagesDispatch}},
		"unreadable":  {[]string{unreadable}, []string{"--cover-images"}},
		"disagreeing": {[]string{
			imagesFile(t, map[string]string{image.TargetServerCover: serverCover}),
			imagesFile(t, map[string]string{image.TargetServerCover: workerCover}),
		}, []string{"--cover-images"}},
	} {
		_, err := inputs.ReadCoverImages(c.files)
		if !errors.Is(err, inputs.ErrRelease) {
			t.Errorf("%s: %v; want ErrRelease", name, err)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %v; want it to say %q", name, err, w)
			}
		}
	}
}
