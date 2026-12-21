package reap_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

// The lab workspace's credentials the Bitbucket Cloud fake answers, and
// the lab group's, none of which a record may show.
const (
	labWorkspace = "lab-workspace"
	labEmail     = "lab@infraweave.invalid"
	labAPIToken  = "bb-api-token-9c1e"
	labGroup     = "lab-group-4d2b"
	labToken     = "glpat-lab-token-77aa"
)

// bitbucket is Bitbucket Cloud's REST API for the lab workspace, as the
// provider's sweep and readback call it: a filtered listing, and a GET and
// a DELETE of one repository.
type bitbucket struct {
	mu    sync.Mutex
	repos map[string]bool
	// keep has a DELETE answer 204 and keep the repository, as a service
	// that drops a delete does.
	keep bool
}

func newBitbucket(t *testing.T, names ...string) (*bitbucket, *httptest.Server) {
	t.Helper()
	b := &bitbucket{repos: map[string]bool{}}
	for _, n := range names {
		b.repos[n] = true
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if user, password, ok := r.BasicAuth(); !ok || user != labEmail || password != labAPIToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/repositories/"+labWorkspace, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != `name ~ "`+hostedvcsproviders.RepositoryPrefix+`"` {
			http.Error(w, "unfiltered", http.StatusBadRequest)
			return
		}
		values := []map[string]string{}
		for _, n := range b.names() {
			if strings.Contains(n, hostedvcsproviders.RepositoryPrefix) {
				values = append(values, map[string]string{"slug": n})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"values": values})
	})
	r.Get("/repositories/"+labWorkspace+"/{slug}", func(w http.ResponseWriter, r *http.Request) {
		if !b.has(chi.URLParam(r, "slug")) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	r.Delete("/repositories/"+labWorkspace+"/{slug}", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		slug := chi.URLParam(r, "slug")
		if !b.repos[slug] {
			http.NotFound(w, r)
			return
		}
		if !b.keep {
			delete(b.repos, slug)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	return b, server
}

func (b *bitbucket) names() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.repos))
	for n := range b.repos {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func (b *bitbucket) has(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.repos[name]
}

// runRepository is a run repository's name, created age before the
// fixture's clock.
func runRepository(age time.Duration, run string) string {
	return hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(now.Add(-age).Unix(), 10) + "-" + run
}

// vcsSweeps gives the fixture the sweeps of Bitbucket Cloud, at server,
// and of GitLab, at gitlabAPI, over env, on the fixture's clock and
// without waiting between reads.
func (f *fixture) vcsSweeps(env map[string]string, server *httptest.Server, gitlabAPI string) {
	r := hostedvcsproviders.MustRegistry(bitbucketcloud.Provider{API: server.URL}, gitlab.Provider{HostedAPI: gitlabAPI})
	for _, s := range r.StaleSweeps(hostedvcsproviders.Host{
		Getenv: func(k string) string { return env[k] }, Client: server.Client(),
		Now: func() time.Time { return now }, Wait: func(context.Context, time.Duration) error { return nil },
	}) {
		f.tools.VCSSweeps = append(f.tools.VCSSweeps, s)
	}
}

func bitbucketEnv() map[string]string {
	return map[string]string{
		bitbucketcloud.EnvWorkspace: labWorkspace, bitbucketcloud.EnvEmail: labEmail, bitbucketcloud.EnvAPIToken: labAPIToken,
	}
}

// phases are result.json's phases.
func (f *fixture) phases(t *testing.T) []journal.Phase {
	t.Helper()
	var result journal.Result
	if err := journal.ReadJSON(filepath.Join(f.settings.Directory, reap.ResultFile), &result); err != nil {
		t.Fatal(err)
	}
	return result.Phases
}

// A reap deletes each hosted provider's run repositories a day old and
// reads each back as absent; it keeps a younger one and every name the
// prefix and age rule do not admit, and skips a provider without
// credentials, which fails nothing.
func TestUnitReapSweepsTheHostedVCSProvidersStaleRunRepositories(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old, older, fresh := runRepository(25*time.Hour, "a15967c1a00a"), runRepository(72*time.Hour, "b"), runRepository(time.Hour, "c")
	b, server := newBitbucket(t, old, old+"-other", older, fresh, "infraweave-lab-other", "unrelated")
	f.vcsSweeps(bitbucketEnv(), server, server.URL)
	r := f.reap(t)
	if !r.Passed {
		t.Errorf("the reap failed: %+v", r)
	}
	deleted := slices.Sorted(slices.Values([]string{old, old + "-other", older}))
	want := []reap.VCSProviderReport{
		{Provider: "bitbucket-cloud", Deleted: deleted, Remaining: []string{}},
		{Provider: "gitlab", Skipped: "gitlab's sweep needs LAB_GITLAB_GROUP and LAB_GITLAB_TOKEN, which are unset", Deleted: []string{}, Remaining: []string{}},
	}
	if len(r.VCSProviders) != 2 || !equalVCS(r.VCSProviders[0], want[0]) || !equalVCS(r.VCSProviders[1], want[1]) {
		t.Errorf("the providers' sweeps = %+v; want %+v", r.VCSProviders, want)
	}
	if got := b.names(); !slices.Equal(got, []string{fresh, "infraweave-lab-other", "unrelated"}) {
		t.Errorf("the workspace holds %v after the reap", got)
	}
	var written reap.Report
	f.read(t, reap.ReportFile, &written)
	if len(written.VCSProviders) != 2 {
		t.Errorf("reap.json names %d providers' sweeps", len(written.VCSProviders))
	}
	wantPhases := []journal.Phase{
		{Name: "vcs-provider/bitbucket-cloud", Passed: true, Note: "deleted: " + strings.Join(deleted, ", ")},
		{Name: "vcs-provider/gitlab", Skipped: want[1].Skipped},
	}
	if got := f.phases(t); !slices.Equal(got, wantPhases) {
		t.Errorf("result.json's phases = %+v; want %+v", got, wantPhases)
	}
}

func equalVCS(a, b reap.VCSProviderReport) bool {
	return a.Provider == b.Provider && a.Skipped == b.Skipped && a.Error == b.Error &&
		slices.Equal(a.Deleted, b.Deleted) && slices.Equal(a.Remaining, b.Remaining)
}

// sweepOf is the report's sweep of provider.
func sweepOf(t *testing.T, r reap.Report, provider string) reap.VCSProviderReport {
	t.Helper()
	for _, s := range r.VCSProviders {
		if s.Provider == provider {
			return s
		}
	}
	t.Fatalf("the report names no sweep of %s: %+v", provider, r.VCSProviders)
	return reap.VCSProviderReport{}
}

// A dry run lists what each sweep would delete as remaining, deletes
// nothing, and passes.
func TestUnitADryRunListsTheStaleRunRepositoriesAndDeletesNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old, fresh := runRepository(48*time.Hour, "a"), runRepository(time.Hour, "b")
	b, server := newBitbucket(t, old, fresh)
	env := bitbucketEnv()
	env[gitlab.EnvGroup] = labGroup
	f.vcsSweeps(env, server, server.URL)
	f.settings.DryRun = true
	r := f.reap(t)
	if got := sweepOf(t, r, "gitlab"); got.Skipped != "gitlab's sweep needs LAB_GITLAB_TOKEN, which is unset" {
		t.Errorf("a sweep without its token = %+v", got)
	}
	got := sweepOf(t, r, "bitbucket-cloud")
	if !r.Passed || len(got.Deleted) != 0 || !slices.Equal(got.Remaining, []string{old}) || got.Error != "" {
		t.Errorf("a dry run = passed %t, %+v; want %s remaining", r.Passed, got, old)
	}
	if !slices.Equal(b.names(), []string{old, fresh}) {
		t.Errorf("a dry run deleted: the workspace holds %v", b.names())
	}
	phases := f.phases(t)
	if i := slices.IndexFunc(phases, func(p journal.Phase) bool { return p.Name == "vcs-provider/bitbucket-cloud" }); i < 0 ||
		!phases[i].Passed || phases[i].Note != "would delete: "+old {
		t.Errorf("result.json's phases = %+v", phases)
	}
}

// A swept repository that still answers after its delete is remaining,
// and fails the reap.
func TestUnitASweptRepositoryThatStillAnswersFailsTheReap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	old := runRepository(48*time.Hour, "a")
	b, server := newBitbucket(t, old)
	b.keep = true
	f.vcsSweeps(bitbucketEnv(), server, server.URL)
	r := f.reap(t)
	got := sweepOf(t, r, "bitbucket-cloud")
	if r.Passed || len(got.Deleted) != 0 || !slices.Equal(got.Remaining, []string{old}) || !strings.Contains(got.Error, "still answers") {
		t.Errorf("a repository the delete kept = passed %t, %+v", r.Passed, got)
	}
	phases := f.phases(t)
	if i := slices.IndexFunc(phases, func(p journal.Phase) bool { return p.Name == "vcs-provider/bitbucket-cloud" }); i < 0 ||
		phases[i].Passed || phases[i].Error == "" {
		t.Errorf("result.json's phases = %+v", phases)
	}
}

// A sweep that cannot list fails the reap, and its error names the lab
// group redacted: no record and no printed line shows a credential.
func TestUnitASweepThatCannotListFailsTheReapAndShowsNoCredential(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	refusing := chi.NewRouter()
	refusing.HandleFunc("/*", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, labToken, http.StatusForbidden) })
	gl := httptest.NewServer(refusing)
	t.Cleanup(gl.Close)
	_, server := newBitbucket(t)
	env := bitbucketEnv()
	env[bitbucketcloud.EnvAPIToken] = "a-token-the-workspace-refuses"
	env[gitlab.EnvGroup], env[gitlab.EnvToken] = labGroup, labToken
	f.vcsSweeps(env, server, gl.URL)
	out, err := execute(t, f, f.settings)
	if err == nil {
		t.Fatal("a reap whose sweeps cannot list passed")
	}
	var r reap.Report
	f.read(t, reap.ReportFile, &r)
	for _, provider := range []string{"gitlab", "bitbucket-cloud"} {
		if got := sweepOf(t, r, provider); got.Error == "" || r.Passed {
			t.Errorf("%s's sweep that cannot list = %+v", provider, got)
		}
	}
	if got := sweepOf(t, r, "gitlab"); !strings.Contains(got.Error, "[LAB_GITLAB_GROUP]") {
		t.Errorf("gitlab's error does not name the redacted group: %s", got.Error)
	}
	for _, line := range []string{
		"gitlab stale run repositories failed 0 deleted 0 remaining\n",
		"bitbucket-cloud stale run repositories failed 0 deleted 0 remaining\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("the output lacks %q:\n%s", line, out)
		}
	}
	for name, text := range map[string]string{
		reap.ReportFile: f.read(t, reap.ReportFile, nil), reap.ResultFile: f.read(t, reap.ResultFile, nil), "the output": out,
	} {
		for _, secret := range []string{labGroup, labToken, labEmail, "a-token-the-workspace-refuses"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s shows a credential:\n%s", name, text)
			}
		}
	}
}

// The command prints one line per provider's sweep.
func TestUnitReapCommandPrintsEachProvidersSweep(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, server := newBitbucket(t, runRepository(48*time.Hour, "a"))
	f.vcsSweeps(bitbucketEnv(), server, server.URL)
	out, err := execute(t, f, f.settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"bitbucket-cloud stale run repositories 1 deleted 0 remaining\n",
		"gitlab stale run repositories skipped: gitlab's sweep needs LAB_GITLAB_GROUP and LAB_GITLAB_TOKEN, which are unset\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("the output lacks %q:\n%s", line, out)
		}
	}
}
