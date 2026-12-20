package status_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/status"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

var errFake = errors.New("fake failure")

// gh records each gh call and fails the one whose arguments hold failOn.
type gh struct {
	calls  [][]string
	failOn string
}

func (g *gh) Start(s command.Spec) (command.Process, error) {
	g.calls = append(g.calls, s.Args)
	for _, a := range s.Args {
		if g.failOn != "" && strings.Contains(a, g.failOn) {
			return &process{code: 1}, nil
		}
	}
	return &process{}, nil
}

type process struct{ code int }

func (p *process) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (p *process) Wait() error {
	if p.code != 0 {
		return &command.ExitError{Code: p.code}
	}
	return nil
}

func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func getenv(k string) string {
	return map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_ID": "9"}[k]
}

func tools(g *gh) status.Tools { return status.Tools{Commands: g, GH: "gh", Getenv: getenv} }

// field is the value of the -f argument named key in call.
func field(call []string, key string) string {
	for i, a := range call {
		if a == "-f" && strings.HasPrefix(call[i+1], key+"=") {
			return strings.TrimPrefix(call[i+1], key+"=")
		}
	}
	return ""
}

func write(t *testing.T, file string, r journal.Result) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteJSON(file, r); err != nil {
		t.Fatal(err)
	}
	return file
}

// passed is a result that passed and recorded its cleanup.
func passed() journal.Result {
	raw := json.RawMessage(`{}`)
	return journal.Result{Passed: true, Cleanup: &raw}
}

// withoutCleanup is a profile's result.json of a whole cloud run, which
// never holds the deployment's cleanup.
func withoutCleanup() journal.Result { return journal.Result{Passed: true} }

func post(t *testing.T, g *gh, s status.Settings) (string, error) {
	t.Helper()
	s.Commit = sha
	var out bytes.Buffer
	err := status.Post(t.Context(), tools(g), s, &out)
	return out.String(), err
}

func TestUnitAPassedResultWithCleanupPostsSuccess(t *testing.T) {
	g := &gh{}
	file := write(t, filepath.Join(t.TempDir(), "result.json"), passed())
	out, err := post(t, g, status.Settings{Result: file, Context: "cloud/aws/object-storage-drivers"})
	if err != nil || len(g.calls) != 1 {
		t.Fatalf("post = %v, calls %q", err, g.calls)
	}
	call := g.calls[0]
	if strings.Join(call[:4], " ") != "api --method POST repos/o/r/statuses/"+sha {
		t.Errorf("the call %q", call)
	}
	for key, want := range map[string]string{
		"state": "success", "context": "cloud/aws/object-storage-drivers", "description": "passed",
		"target_url": "https://github.com/o/r/actions/runs/9",
	} {
		if got := field(call, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if !strings.Contains(out, "cloud/aws/object-storage-drivers: success") {
		t.Errorf("output %q", out)
	}
}

func TestUnitAFailedCleanupPostsFailureNamingIt(t *testing.T) {
	// A single result names its own cleanup failure, however long its first line.
	long := "destroy: " + strings.Repeat("x", 300) + "\nsecond line"
	r := passed()
	r.CleanupError = long
	g := &gh{}
	file := write(t, filepath.Join(t.TempDir(), "result.json"), r)
	if _, err := post(t, g, status.Settings{Result: file, Context: "cloud/aws/a"}); err != nil {
		t.Fatal(err)
	}
	d := field(g.calls[0], "description")
	if field(g.calls[0], "state") != "failure" || !strings.HasPrefix(d, "destroy: xxx") || len([]rune(d)) != status.DescriptionLimit || !strings.HasSuffix(d, "...") {
		t.Errorf("state %q, description %q", field(g.calls[0], "state"), d)
	}

	// A cloud directory whose run-level cleanup failed fails every profile,
	// though each profile's own result passed.
	dir := t.TempDir()
	run := withoutCleanup()
	run.CleanupError = "terraform destroy: 3 resources left\nlog"
	write(t, filepath.Join(dir, "result.json"), run)
	write(t, filepath.Join(dir, "profiles", "a", "result.json"), withoutCleanup())
	write(t, filepath.Join(dir, "profiles", "b", "result.json"), withoutCleanup())
	g = &gh{}
	if _, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"}); err != nil || len(g.calls) != 2 {
		t.Fatalf("post = %v, calls %q", err, g.calls)
	}
	for _, c := range g.calls {
		if field(c, "state") != "failure" || field(c, "description") != "terraform destroy: 3 resources left" {
			t.Errorf("%s: %s %q", field(c, "context"), field(c, "state"), field(c, "description"))
		}
	}
}

func TestUnitANarrowedResultIsRefused(t *testing.T) {
	r := passed()
	r.Narrowed = []string{"worker-pool-cloud=aws", "tags"}
	file := write(t, filepath.Join(t.TempDir(), "result.json"), r)
	g := &gh{}
	_, err := post(t, g, status.Settings{Result: file, Context: "cloud/aws/a"})
	if !errors.Is(err, status.ErrStatus) || !strings.Contains(err.Error(), "worker-pool-cloud=aws, tags") || len(g.calls) != 0 {
		t.Errorf("a narrowed result: %v, calls %q", err, g.calls)
	}

	// One narrowed profile, or a narrowed run, stops every status of the directory.
	for name, narrow := range map[string]string{"profile": "b", "run": ""} {
		dir := t.TempDir()
		run := passed()
		if narrow == "" {
			run.Narrowed = []string{"features"}
		}
		write(t, filepath.Join(dir, "result.json"), run)
		write(t, filepath.Join(dir, "profiles", "a", "result.json"), withoutCleanup())
		b := withoutCleanup()
		if narrow == "b" {
			b.Narrowed = []string{"features"}
		}
		write(t, filepath.Join(dir, "profiles", "b", "result.json"), b)
		g = &gh{}
		if _, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"}); !errors.Is(err, status.ErrStatus) ||
			!strings.Contains(err.Error(), "features") || len(g.calls) != 0 {
			t.Errorf("narrowed %s: %v, calls %q", name, err, g.calls)
		}
	}
}

func TestUnitADirectoryPostsOneStatusPerCapabilityProfile(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "result.json"), passed())
	write(t, filepath.Join(dir, "profiles", "zeta", "result.json"), withoutCleanup())
	write(t, filepath.Join(dir, "profiles", "alpha", "result.json"), withoutCleanup())
	failed := withoutCleanup()
	failed.Passed, failed.Error = false, "feature failed\nstack"
	write(t, filepath.Join(dir, "profiles", "mid", "result.json"), failed)
	write(t, filepath.Join(dir, "profiles", "skipped", "result.json"), journal.Result{Skipped: "an earlier profile failed"})
	write(t, filepath.Join(dir, "profiles", "silent", "result.json"), journal.Result{})
	if err := os.WriteFile(filepath.Join(dir, "profiles", "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	g := &gh{}
	if _, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"}); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(g.calls))
	for _, c := range g.calls {
		got = append(got, field(c, "context")+"="+field(c, "state")+":"+field(c, "description"))
	}
	want := []string{
		"cloud/aws/alpha=success:passed",
		"cloud/aws/mid=failure:feature failed",
		"cloud/aws/silent=failure:failed",
		"cloud/aws/skipped=failure:skipped: an earlier profile failed",
		"cloud/aws/zeta=success:passed",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("statuses\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A profile that passed beside a run that recorded no cleanup never succeeds.
	dir = t.TempDir()
	write(t, filepath.Join(dir, "result.json"), withoutCleanup())
	write(t, filepath.Join(dir, "profiles", "a", "result.json"), withoutCleanup())
	g = &gh{}
	if _, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"}); err != nil ||
		field(g.calls[0], "state") != "failure" || field(g.calls[0], "description") != "cleanup not recorded" {
		t.Errorf("unrecorded cleanup: %v, %q", err, g.calls)
	}
}

func TestUnitADirectoryWithoutTheRunsResultPostsNothing(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "profiles", "a", "result.json"), withoutCleanup())
	g := &gh{}
	_, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"})
	if !errors.Is(err, status.ErrStatus) || !strings.Contains(err.Error(), "cleanup") || len(g.calls) != 0 {
		t.Errorf("no run result: %v, calls %q", err, g.calls)
	}
}

func TestUnitStatusPostsNothingItCannotStandBehind(t *testing.T) {
	good := write(t, filepath.Join(t.TempDir(), "result.json"), passed())
	empty := t.TempDir()
	write(t, filepath.Join(empty, "result.json"), passed())
	noProfiles := t.TempDir()
	write(t, filepath.Join(noProfiles, "result.json"), passed())
	if err := os.MkdirAll(filepath.Join(noProfiles, "profiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	unreadable := t.TempDir()
	write(t, filepath.Join(unreadable, "result.json"), passed())
	write(t, filepath.Join(unreadable, "profiles", "a", "result.json"), withoutCleanup())
	if err := os.WriteFile(filepath.Join(unreadable, "profiles", "b.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(unreadable, "profiles", "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	notJSON := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(notJSON, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, s := range map[string]status.Settings{
		"no settings":                {},
		"both modes":                 {Result: good, Context: "c", Directory: empty, HostingEnvironment: "aws"},
		"result alone":               {Result: good},
		"context alone":              {Context: "c"},
		"directory alone":            {Directory: empty},
		"environment alone":          {HostingEnvironment: "aws"},
		"missing result":             {Result: filepath.Join(t.TempDir(), "none.json"), Context: "c"},
		"unreadable result":          {Result: notJSON, Context: "c"},
		"no profiles directory":      {Directory: empty, HostingEnvironment: "aws"},
		"no profile":                 {Directory: noProfiles, HostingEnvironment: "aws"},
		"a profile without a result": {Directory: unreadable, HostingEnvironment: "aws"},
	} {
		g := &gh{}
		if _, err := post(t, g, s); !errors.Is(err, status.ErrStatus) || len(g.calls) != 0 {
			t.Errorf("%s: %v, calls %q", name, err, g.calls)
		}
	}

	g := &gh{}
	if err := status.Post(t.Context(), tools(g), status.Settings{Result: good, Context: "c"}, &bytes.Buffer{}); !errors.Is(err, status.ErrStatus) {
		t.Errorf("no commit: %v", err)
	}
	for _, missing := range []string{"GITHUB_REPOSITORY", "GITHUB_SERVER_URL", "GITHUB_RUN_ID"} {
		tl := tools(g)
		tl.Getenv = func(k string) string {
			if k == missing {
				return ""
			}
			return getenv(k)
		}
		if err := status.Post(t.Context(), tl, status.Settings{Result: good, Context: "c", Commit: sha}, &bytes.Buffer{}); !errors.Is(err, status.ErrStatus) {
			t.Errorf("no %s: %v", missing, err)
		}
	}
	if len(g.calls) != 0 {
		t.Errorf("calls %q", g.calls)
	}
}

func TestUnitStatusReportsEveryStatusGHRefuses(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "result.json"), passed())
	write(t, filepath.Join(dir, "profiles", "a", "result.json"), withoutCleanup())
	write(t, filepath.Join(dir, "profiles", "b", "result.json"), withoutCleanup())
	g := &gh{failOn: "context=cloud/aws/a"}
	out, err := post(t, g, status.Settings{Directory: dir, HostingEnvironment: "aws"})
	if !errors.Is(err, status.ErrStatus) || !strings.Contains(err.Error(), "cloud/aws/a") || len(g.calls) != 2 || !strings.Contains(out, "cloud/aws/b: success") {
		t.Errorf("a refused status: %v, calls %q, out %q", err, g.calls, out)
	}
}

func TestUnitStatusCommandLoadsItsSettings(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "result.json"), passed())
	g := &gh{}
	load := func(*cobra.Command) (status.Settings, error) {
		return status.Settings{Result: file, Context: "cloud/aws/a", Commit: sha}, nil
	}
	cmd := status.NewCommand(load, tools(g))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); err != nil || len(g.calls) != 1 {
		t.Fatalf("status = %v, calls %q", err, g.calls)
	}
	for _, flag := range []string{"result", "context", "directory", "hosting-environment", "commit"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("no --%s", flag)
		}
	}
	cmd = status.NewCommand(func(*cobra.Command) (status.Settings, error) { return status.Settings{}, errFake }, tools(g))
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, errFake) {
		t.Errorf("settings that do not load: %v", err)
	}
}

// A bootstrapped capability profile runs on one-time cloud resources and
// provisions nothing, so it records no cleanup and its result decides its
// status; a managed cloud platform profile, which provisions, still needs
// its cleanup recorded.
func TestUnitABootstrappedProfileThatPassedPostsSuccessWithoutACleanup(t *testing.T) {
	for profile, want := range map[string]string{
		"aws/object-storage-drivers":   "success: passed",
		"aws/key-encryption-keys":      "success: passed",
		"aws/deployed-server-journeys": "failure: cleanup not recorded",
	} {
		r := withoutCleanup()
		r.CapabilityProfile = profile
		file := write(t, filepath.Join(t.TempDir(), "result.json"), r)
		g := &gh{}
		if _, err := post(t, g, status.Settings{Result: file, Context: "cloud/" + profile}); err != nil || len(g.calls) != 1 {
			t.Fatalf("%s: post = %v, calls %q", profile, err, g.calls)
		}
		if got := field(g.calls[0], "state") + ": " + field(g.calls[0], "description"); got != want {
			t.Errorf("%s posted %q, want %q", profile, got, want)
		}
	}
}
