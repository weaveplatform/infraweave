package releasecheck_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/releasecheck"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	base     = "1111111111111111111111111111111111111111"
	head     = "2222222222222222222222222222222222222222"
	dispatch = "gh workflow run cloud-hosting-environments.yml --ref main -f cadence=pre-release"
)

var errFake = errors.New("fake failure")

// github is a pull request and its base commit's statuses, by context.
type github struct {
	changed  string
	statuses map[string]string
	total    int
	raw      string
	gitErr   error
	ghErr    error
	calls    []string
}

func (g *github) tools() releasecheck.Tools {
	return releasecheck.Tools{
		Git: func(_ context.Context, args ...string) (string, error) {
			g.calls = append(g.calls, "git "+strings.Join(args, " "))
			return g.changed, g.gitErr
		},
		GH: func(_ context.Context, args ...string) ([]byte, error) {
			g.calls = append(g.calls, "gh "+strings.Join(args, " "))
			if g.raw != "" {
				return []byte(g.raw), g.ghErr
			}
			type status struct {
				Context   string `json:"context"`
				State     string `json:"state"`
				TargetURL string `json:"target_url"` //nolint:tagliatelle // GitHub's key
			}
			all := []status{}
			for c, s := range g.statuses {
				all = append(all, status{c, s, "https://example.test/" + c})
			}
			b, err := json.Marshal(map[string]any{"total_count": max(g.total, len(all)), "statuses": all})
			return b, errors.Join(err, g.ghErr)
		},
		Getenv: func(k string) string { return map[string]string{"GITHUB_REPOSITORY": "o/r"}[k] },
	}
}

// released is release-please's pull request on a base where every cloud
// capability profile passed.
func released(t *testing.T) *github {
	t.Helper()
	contexts, err := releasecheck.Required()
	if err != nil {
		t.Fatal(err)
	}
	g := &github{changed: "CHANGELOG.md\x00.release-please-manifest.json\x00", statuses: map[string]string{"local-machine/other": "failure"}}
	for _, c := range contexts {
		g.statuses[c] = "success"
	}
	return g
}

func check(t *testing.T, g *github, s releasecheck.Settings) (string, error) {
	t.Helper()
	cmd := releasecheck.NewCommand(func(*cobra.Command) (releasecheck.Settings, error) { return s, nil }, g.tools())
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func pullRequest() releasecheck.Settings {
	return releasecheck.Settings{Base: base, Head: head, HeadRef: "release-please--branches--main"}
}

func TestUnitAnOrdinaryPullRequestPassesWithoutChecking(t *testing.T) {
	t.Parallel()
	g := &github{gitErr: errFake, ghErr: errFake}
	out, err := check(t, g, releasecheck.Settings{Base: base, Head: head, HeadRef: "feat/release-please--x"})
	if err != nil || out != "not a release pull request\n" || g.calls != nil {
		t.Errorf("%q, %v after %v", out, err, g.calls)
	}
}

func TestUnitAReleaseThatTouchesAnotherFileFails(t *testing.T) {
	t.Parallel()
	g := released(t)
	g.changed += "go.mod\x00docs/a b.md\x00"
	_, err := check(t, g, pullRequest())
	if !errors.Is(err, releasecheck.ErrRelease) || !strings.Contains(err.Error(), "go.mod, docs/a b.md") || strings.Contains(err.Error(), "CHANGELOG.md") {
		t.Errorf("%v", err)
	}
	if want := []string{"git diff --name-only -z " + base + "..." + head}; !slices.Equal(g.calls, want) {
		t.Errorf("ran %v, want %v", g.calls, want)
	}
}

func TestUnitAMissingOrFailedCloudStatusFailsNamingItAndTheDispatch(t *testing.T) {
	t.Parallel()
	g := released(t)
	delete(g.statuses, "cloud/aws/cross-cloud-workers")
	g.statuses["cloud/gcp/key-encryption-keys"] = "failure"
	g.statuses["cloud/azure/object-storage-drivers"] = "pending"
	_, err := check(t, g, pullRequest())
	if !errors.Is(err, releasecheck.ErrRelease) {
		t.Fatal(err)
	}
	for _, want := range []string{
		"cloud/aws/cross-cloud-workers: missing", "cloud/gcp/key-encryption-keys: failure",
		"cloud/azure/object-storage-drivers: pending", base, "\n" + dispatch,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "deployed-server-journeys") || strings.Contains(err.Error(), "local-machine") {
		t.Errorf("the error names a status that passed or is not required: %v", err)
	}
}

func TestUnitEveryCloudProfileFileIsARequiredStatus(t *testing.T) {
	t.Parallel()
	var want []string
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		files, err := filepath.Glob(filepath.Join(repofiles.Root(t), "test/lab/hosting-environments", cloud, "*.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if name := strings.TrimSuffix(filepath.Base(f), ".yaml"); name != "environment" {
				want = append(want, "cloud/"+cloud+"/"+name)
			}
		}
	}
	got, err := releasecheck.Required()
	slices.Sort(want)
	if err != nil || len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("%v, %v; want %v", got, err, want)
	}
}

func TestUnitAllStatusesGreenPasses(t *testing.T) {
	t.Parallel()
	g := released(t)
	s := pullRequest()
	s.Summary = filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(s.Summary, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := check(t, g, s)
	if err != nil || strings.Count(out, "\n- ") != len(g.statuses)-1 ||
		!strings.Contains(out, "- `cloud/aws/cross-cloud-workers`: https://example.test/cloud/aws/cross-cloud-workers\n") {
		t.Errorf("%q, %v", out, err)
	}
	if want := "gh api repos/o/r/commits/" + base + "/status?per_page=100"; g.calls[len(g.calls)-1] != want {
		t.Errorf("ran %v, want %s", g.calls, want)
	}
	if b, err := os.ReadFile(s.Summary); err != nil || string(b) != "before\n"+out { //nolint:forbidigo // the summary the command just wrote
		t.Errorf("the summary is %q, %v", b, err)
	}
}

// Whatever cannot be read fails the check rather than passing a release.
func TestUnitAReleaseCheckThatCannotReadFails(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*github, *releasecheck.Settings){
		"no base":             func(_ *github, s *releasecheck.Settings) { s.Base = "" },
		"no head":             func(_ *github, s *releasecheck.Settings) { s.Head = "" },
		"no head branch":      func(_ *github, s *releasecheck.Settings) { s.HeadRef = "" },
		"git fails":           func(g *github, _ *releasecheck.Settings) { g.gitErr = errFake },
		"nothing changed":     func(g *github, _ *releasecheck.Settings) { g.changed = "" },
		"gh fails":            func(g *github, _ *releasecheck.Settings) { g.ghErr = errFake },
		"no JSON":             func(g *github, _ *releasecheck.Settings) { g.raw = "<html>" },
		"more than one page":  func(g *github, _ *releasecheck.Settings) { g.total = 101 },
		"no such summary dir": func(_ *github, s *releasecheck.Settings) { s.Summary = filepath.Join("no", "such", "dir") },
	} {
		g, s := released(t), pullRequest()
		change(g, &s)
		if _, err := check(t, g, s); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	cmd := releasecheck.NewCommand(func(*cobra.Command) (releasecheck.Settings, error) { return releasecheck.Settings{}, errFake }, (&github{}).tools())
	cmd.SetArgs(nil)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, errFake) {
		t.Errorf("settings that do not load: %v", err)
	}
	g := released(t)
	tools := g.tools()
	tools.Getenv = func(string) string { return "" }
	if _, err := releasecheck.Check(t.Context(), pullRequest(), tools); err == nil {
		t.Error("no repository: passed")
	}
}
