package gitlab_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The lab's group and its owner's token the hosted tests set.
const (
	labGroup = "infraweave-lab-group"
	labToken = "glpat-lab-owner-token"
)

// entry is a group or project of the gitlab.com fake, by its full path.
type entry struct {
	id      int
	project bool
	// marked is the path GitLab renamed it to when it marked it for
	// deletion, empty while it is not marked.
	marked string
}

// gitlabCom is gitlab.com's API for the lab's groups and projects. A
// delete marks a group or project for deletion and renames it, so its
// path no longer answers; a delete of a marked one, by its id, with
// permanently_remove and the renamed path as full_path, removes it for
// good, and any other permanent delete answers 400, as GitLab does. A
// subgroup listing answers pageSize subgroups a page, whatever per_page
// asks.
type gitlabCom struct {
	router   chi.Router
	pageSize int
	// failing answers every call 500.
	failing bool
	// token is the only token it answers; any other is 401.
	token string

	mu      sync.Mutex
	entries map[string]*entry
	ids     []string
	calls   []string
}

func newGitLabCom() *gitlabCom {
	f := &gitlabCom{router: chi.NewRouter(), pageSize: 2, entries: map[string]*entry{}, token: labToken}
	f.router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
			failing, token := f.failing, f.token
			f.mu.Unlock()
			switch {
			case failing:
				w.WriteHeader(http.StatusInternalServerError)
			case r.Header.Get("PRIVATE-TOKEN") != token:
				w.WriteHeader(http.StatusUnauthorized)
			default:
				next.ServeHTTP(w, r)
			}
		})
	})
	f.router.Get("/api/v4/groups/*", f.get)
	f.router.Get("/api/v4/projects/*", f.get)
	f.router.Delete("/api/v4/groups/*", f.delete)
	f.router.Delete("/api/v4/projects/*", f.delete)
	return f
}

// set makes the fake fail every call, or answer token alone.
func (f *gitlabCom) set(failing bool, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing, f.token = failing, token
}

// regexpID is a call that names a group by its id.
var regexpID = regexp.MustCompile(`^[A-Z]+ /api/v4/groups/[0-9]+(\?|$)`)

func (f *gitlabCom) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.router.ServeHTTP(w, r) }

// add makes a group, or a project, at path exist.
func (f *gitlabCom) add(path string, project bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, path)
	f.entries[path] = &entry{id: len(f.ids), project: project}
}

// has reports whether anything of path is left, marked or not.
func (f *gitlabCom) has(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.entries[path]
	return ok
}

// mark marks path for deletion, as the root's destroy of a group does.
func (f *gitlabCom) mark(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[path]
	e.marked = path + "-deletion_scheduled-" + strconv.Itoa(e.id)
}

// lookup is the entry ref names below collection, a path or an id, and
// whether ref is its id. A marked entry answers by its id alone.
func (f *gitlabCom) lookup(r *http.Request) (string, *entry, bool, bool) {
	collection := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v4/"), "/")[0]
	ref := strings.TrimPrefix(r.URL.Path, "/api/v4/"+collection+"/")
	f.mu.Lock()
	defer f.mu.Unlock()
	path, byID := ref, false
	if n, err := strconv.Atoi(ref); err == nil {
		byID = true
		if n < 1 || n > len(f.ids) {
			return "", nil, true, false
		}
		path = f.ids[n-1]
	}
	e, ok := f.entries[path]
	if !ok || e.project != (collection == "projects") || (e.marked != "" && !byID) {
		return "", nil, byID, false
	}
	return path, e, byID, true
}

func (f *gitlabCom) get(w http.ResponseWriter, r *http.Request) {
	if parent, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v4/groups/"), "/subgroups"); ok && strings.HasPrefix(r.URL.Path, "/api/v4/groups/") {
		f.subgroups(w, r, parent)
		return
	}
	path, e, _, ok := f.lookup(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	full := path
	if e.marked != "" {
		full = e.marked
	}
	key := "full_path"
	if e.project {
		key = "path_with_namespace"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": e.id, key: full})
}

func (f *gitlabCom) subgroups(w http.ResponseWriter, r *http.Request, parent string) {
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	search := r.URL.Query().Get("search")
	f.mu.Lock()
	var children []map[string]any
	for _, path := range f.ids {
		e, ok := f.entries[path]
		rest, below := strings.CutPrefix(path, parent+"/")
		if !ok || e.project || !below || strings.Contains(rest, "/") || !strings.Contains(rest, search) {
			continue
		}
		name := rest
		if e.marked != "" {
			name = strings.TrimPrefix(e.marked, parent+"/")
		}
		children = append(children, map[string]any{"id": e.id, "path": name, "full_path": parent + "/" + name})
	}
	f.mu.Unlock()
	from := min((page-1)*f.pageSize, len(children))
	_ = json.NewEncoder(w).Encode(append([]map[string]any{}, children[from:min(from+f.pageSize, len(children))]...))
}

func (f *gitlabCom) delete(w http.ResponseWriter, r *http.Request) {
	path, e, byID, ok := f.lookup(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case q.Get("permanently_remove") == "" && e.marked == "":
		e.marked = path + "-deletion_scheduled-" + strconv.Itoa(e.id)
		// Marking a group marks its projects with it.
		for p, child := range f.entries {
			if strings.HasPrefix(p, path+"/") && child.marked == "" {
				child.marked = p + "-deletion_scheduled-" + strconv.Itoa(child.id)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	case q.Get("permanently_remove") == "true" && byID && e.marked != "" && q.Get("full_path") == e.marked:
		for p := range f.entries {
			if p == path || strings.HasPrefix(p, path+"/") {
				delete(f.entries, p)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// hostedHost is a run's host for the hosted form against server, with
// env set and every docker call recorded by d.
func hostedHost(t *testing.T, server *httptest.Server, d *docker, env map[string]string) hostedvcsproviders.Host {
	t.Helper()
	h := host(t, server, d)
	bundle := h.Getenv("LAB_CA_BUNDLE")
	h.Getenv = func(k string) string {
		if k == "LAB_CA_BUNDLE" {
			return bundle
		}
		return env[k]
	}
	return h
}

func labEnv() map[string]string {
	return map[string]string{gitlab.EnvGroup: labGroup, gitlab.EnvToken: labToken}
}

// runGroup is the name of a run group the run of suffix makes.
func runGroup(start time.Time, id string) string {
	return hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(start.Unix(), 10) + "-" + id
}

func TestUnitHostedGitLabStartsNoContainerAndMintsNoToken(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	for _, tc := range []struct {
		name     string
		provider hostedvcsproviders.Provider
		// container is whether Start runs docker.
		container bool
	}{
		{"LAB_GITLAB_TOKEN set, no attached deployment: the container starts", gitlab.Provider{Host: newServer(t).URL}, true},
		{"an attached deployment: gitlab.com, no container and no token minted", gitlab.Provider{HostedAPI: server.URL}.Attached(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &docker{}
			h := hostedHost(t, server, d, labEnv())
			if err := tc.provider.Start(t.Context(), h); err != nil {
				t.Fatal(err)
			}
			_, bridged := tc.provider.(hostedvcsproviders.Bridged)
			if ran := len(d.specs) > 0; ran != tc.container || bridged != tc.container ||
				(tc.provider.Spec().Delivery == hostedvcsproviders.Bridge) != tc.container {
				t.Fatalf("docker ran %d times, bridged %t, delivery %s", len(d.specs), bridged, tc.provider.Spec().Delivery)
			}
			env, err := tc.provider.Environment(h)
			if err != nil {
				t.Fatal(err)
			}
			if minted := env["GITLAB_TOKEN"] != labToken; minted != tc.container {
				t.Errorf("GITLAB_TOKEN is the stored token = %t", !minted)
			}
			if tc.container {
				return
			}
			entries, err := os.ReadDir(h.Directory)
			if err != nil || len(entries) != 0 {
				t.Errorf("the hosted form wrote %v, %v", entries, err)
			}
			want := map[string]string{
				"GITLAB_TOKEN": labToken, "TF_VAR_token": labToken, "TF_VAR_host": server.URL, "TF_VAR_parent_group": labGroup,
				"TF_VAR_ca_file": "", "SEED_USER": "oauth2", "SEED_TOKEN": labToken,
			}
			if fmt.Sprint(env) != fmt.Sprint(want) {
				t.Errorf("environment %v; want %v", env, want)
			}
			tests, err := tc.provider.TestEnv(h, map[string]string{
				"host": server.URL, "token": labToken, "namespace": labGroup + "/infraweave-lab-1-a", "repository": "infraweave-lab-1-a", "other": "infraweave-lab-1-a-other",
			})
			if err != nil || tests[hostedvcsproviders.EnvTestHost] != server.URL || tests[hostedvcsproviders.EnvTestToken] != labToken ||
				tests[hostedvcsproviders.EnvTestNamespace] != labGroup+"/infraweave-lab-1-a" || tests[hostedvcsproviders.EnvTestCAFile] != h.Getenv("LAB_CA_BUNDLE") ||
				tests[hostedvcsproviders.EnvTestContainer] != "" {
				t.Errorf("tests' environment %v, %v", tests, err)
			}
			if err := tc.provider.Stop(t.Context(), h); err != nil || len(d.specs) != 0 {
				t.Errorf("Stop = %v, docker %d", err, len(d.specs))
			}
			if err := tc.provider.Check(t.Context(), h); err != nil {
				t.Errorf("Check = %v", err)
			}
		})
	}
	if (gitlab.Hosted{}).Spec().Name != (gitlab.Provider{}).Spec().Name {
		t.Error("the hosted form is another provider")
	}
	if _, err := hostedvcsproviders.NewRegistry(gitlab.Provider{}); err != nil {
		t.Errorf("the registry refuses gitlab: %v", err)
	}
}

// newServer is the container's GitLab, ready at once.
func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(newFake())
	t.Cleanup(server.Close)
	return server
}

func TestUnitHostedGitLabSweepsOnlyLabSubgroupsOfItsGroup(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	now := time.Now()
	fresh, old, older := runGroup(now.Add(-time.Hour), "fresh"), runGroup(now.Add(-25*time.Hour), "old"), runGroup(now.Add(-72*time.Hour), "older")
	for _, g := range []string{fresh, old, older, "kept-team", "kept-team/" + runGroup(now.Add(-48*time.Hour), "nested")} {
		f.add(labGroup+"/"+g, false)
	}
	f.add(labGroup+"/"+old+"/"+old, true)
	f.add(labGroup+"/"+old+"/"+old+"-other", true)
	f.add("someone-else/"+runGroup(now.Add(-48*time.Hour), "outside"), false)
	// A group already marked for deletion lists under its renamed path,
	// which names no run group, and is left to GitLab's retention.
	marked := runGroup(now.Add(-30*time.Hour), "marked")
	f.add(labGroup+"/"+marked, false)
	f.mark(labGroup + "/" + marked)
	h := hostedHost(t, server, &docker{}, labEnv())
	h.Now = func() time.Time { return now }
	swept, err := gitlab.Hosted{API: server.URL}.Sweep(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{old, older}
	slices.Sort(swept)
	slices.Sort(want)
	if !slices.Equal(swept, want) {
		t.Errorf("swept %v; want %s and %s", swept, old, older)
	}
	for _, gone := range []string{old, older, old + "/" + old} {
		if f.has(labGroup + "/" + gone) {
			t.Errorf("%s survived the sweep", gone)
		}
	}
	for _, kept := range []string{
		labGroup + "/" + fresh, labGroup + "/kept-team", labGroup + "/kept-team/" + runGroup(now.Add(-48*time.Hour), "nested"),
		"someone-else/" + runGroup(now.Add(-48*time.Hour), "outside"), labGroup + "/" + marked,
	} {
		if !f.has(kept) {
			t.Errorf("the sweep deleted %s", kept)
		}
	}
	for _, call := range f.calls {
		if !strings.Contains(call, "/api/v4/groups/"+strings.ReplaceAll(labGroup, "/", "%2F")) && !strings.Contains(call, "/api/v4/groups/"+labGroup) &&
			!regexpID.MatchString(call) {
			t.Errorf("the sweep called %s outside the lab group", call)
		}
	}
}

// The reaper lists the lab group's stale run groups without deleting any,
// and reads back each group a sweep deleted for good: one that answers
// again is reported and deleted again.
func TestUnitHostedGitLabListsAndReadsBackWhatTheReaperSweeps(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	now := time.Now()
	fresh, old := runGroup(now.Add(-time.Hour), "fresh"), runGroup(now.Add(-25*time.Hour), "old")
	outside := "someone-else/" + runGroup(now.Add(-48*time.Hour), "outside")
	for _, g := range []string{labGroup + "/" + fresh, labGroup + "/" + old, outside} {
		f.add(g, false)
	}
	h := hostedHost(t, server, &docker{}, labEnv())
	p := gitlab.Hosted{API: server.URL}
	if !slices.Equal(p.SweepVariables(), []string{gitlab.EnvGroup, gitlab.EnvToken}) {
		t.Errorf("the sweep reads %v", p.SweepVariables())
	}
	listed, err := p.Stale(t.Context(), h)
	if err != nil || !slices.Equal(listed, []string{old}) || !f.has(labGroup+"/"+old) {
		t.Fatalf("the stale listing = %v, %v; want %s, still there", listed, err, old)
	}
	swept, err := p.Sweep(t.Context(), h)
	if err != nil || !slices.Equal(swept, []string{old}) {
		t.Fatalf("the sweep = %v, %v", swept, err)
	}
	if got, err := p.SweptRemaining(t.Context(), h, swept); err != nil || !got.Absent() {
		t.Errorf("the readback of a sweep = %+v, %v", got, err)
	}
	f.add(labGroup+"/"+old, false)
	got, err := p.SweptRemaining(t.Context(), h, swept)
	if err != nil || !slices.Equal(got.Repositories, []string{old}) || f.has(labGroup+"/"+old) {
		t.Errorf("a swept group that answers again = %+v, %v; want it reported and deleted for good", got, err)
	}
	if !f.has(labGroup+"/"+fresh) || !f.has(outside) {
		t.Error("the reaper's sweep deleted a group its rule does not admit")
	}
	if _, err := (gitlab.Hosted{API: server.URL}).Stale(t.Context(), hostedHost(t, server, &docker{}, map[string]string{})); !errors.Is(err, hostedvcsproviders.ErrPrerequisite) {
		t.Errorf("a listing without the group and token = %v", err)
	}
	if _, err := (gitlab.Hosted{API: server.URL}).SweptRemaining(
		t.Context(),
		hostedHost(t, server, &docker{}, map[string]string{}),
		swept,
	); !errors.Is(
		err,
		hostedvcsproviders.ErrPrerequisite,
	) {
		t.Errorf("a readback without the group and token = %v", err)
	}
}

func TestUnitHostedGitLabReadsBackTheRunsGroupAndProjects(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	run := runGroup(time.Now(), "run")
	names := hostedvcsproviders.Names(strings.TrimPrefix(run, hostedvcsproviders.RepositoryPrefix))
	p := gitlab.Hosted{API: server.URL}
	h := hostedHost(t, server, &docker{}, labEnv())
	// The destroy removed the second project for good and marked the group
	// for deletion; the first project outlived it.
	f.add(labGroup+"/"+run, false)
	f.mark(labGroup + "/" + run)
	f.add(labGroup+"/"+run+"/"+names[0], true)
	got, err := p.Remaining(t.Context(), h, hostedvcsproviders.Readback{Repositories: names})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Repositories, []string{run + "/" + names[0]}) || f.has(labGroup+"/"+run+"/"+names[0]) {
		t.Errorf("remaining %+v; want the project that outlived the destroy, deleted for good", got)
	}
	if !f.has(labGroup + "/" + run) {
		t.Error("the readback removed the group GitLab had marked for deletion")
	}
	clean, err := p.Remaining(t.Context(), h, hostedvcsproviders.Readback{Repositories: names})
	if err != nil || !clean.Absent() {
		t.Errorf("the second readback = %+v, %v", clean, err)
	}
	if none, err := p.Remaining(t.Context(), h, hostedvcsproviders.Readback{}); err != nil || !none.Absent() {
		t.Errorf("a readback of no repositories = %+v, %v", none, err)
	}
}

func TestUnitHostedGitLabNamesTheMissingGroupAndToken(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	p := gitlab.Hosted{API: server.URL}
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, "LAB_GITLAB_GROUP and LAB_GITLAB_TOKEN"},
		{map[string]string{gitlab.EnvToken: labToken}, "needs LAB_GITLAB_GROUP"},
		{map[string]string{gitlab.EnvGroup: labGroup, gitlab.EnvToken: " "}, "needs LAB_GITLAB_TOKEN"},
	} {
		h := hostedHost(t, server, &docker{}, tc.env)
		if missing := p.Spec().Missing(h.Getenv); len(missing) == 0 {
			t.Errorf("%v: Missing found nothing", tc.env)
		}
		_, envErr := p.Environment(h)
		_, sweepErr := p.Sweep(t.Context(), h)
		_, readErr := p.Remaining(t.Context(), h, hostedvcsproviders.Readback{Repositories: []string{"infraweave-lab-1-a"}})
		for _, err := range []error{envErr, sweepErr, readErr} {
			if !errors.Is(err, hostedvcsproviders.ErrPrerequisite) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%v: %v; want ErrPrerequisite naming %s", tc.env, err, tc.want)
			}
		}
	}
	if missing := p.Spec().Missing(func(string) string { return "" }); !slices.Equal(missing, []string{gitlab.EnvGroup, gitlab.EnvToken}) {
		t.Errorf("Missing = %v", missing)
	}
	for _, q := range p.Spec().Prerequisites {
		if !q.Secret {
			t.Errorf("%s is no secret", q.Env)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("a run without its group and token called gitlab.com: %v", f.calls)
	}
}

func TestUnitHostedGitLabNeverPrintsItsToken(t *testing.T) {
	f := newGitLabCom()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	p := gitlab.Hosted{API: server.URL}
	var lines bytes.Buffer
	h := hostedHost(t, server, &docker{}, labEnv())
	h.Progress = evidence.NewProgress(&lines, nil)
	f.add(labGroup+"/"+runGroup(time.Now(), "run"), false)
	for name, fault := range map[string]func(){
		"a server error": func() { f.set(true, labToken) },
		"a refusal":      func() { f.set(false, "another-token") },
	} {
		fault()
		_, sweepErr := p.Sweep(t.Context(), h)
		_, readErr := p.Remaining(t.Context(), h, hostedvcsproviders.Readback{Repositories: []string{runGroup(time.Now(), "run")}})
		for _, err := range []error{sweepErr, readErr} {
			if err != nil && strings.Contains(err.Error(), labToken) {
				t.Errorf("%s: the error carries the token: %v", name, err)
			}
		}
		if sweepErr == nil || readErr == nil {
			t.Errorf("%s: sweep %v, readback %v", name, sweepErr, readErr)
		}
	}
	if strings.Contains(lines.String(), labToken) {
		t.Errorf("progress carries the token: %s", lines.String())
	}
	for _, call := range f.calls {
		if strings.Contains(call, labToken) {
			t.Errorf("the call %s carries the token in its URL", call)
		}
	}
}

func TestUnitTheGitLabRootPlansNoUserOrTokenUnderAParentGroup(t *testing.T) {
	const dir = "test/terraform/hosted-vcs-providers/gitlab"
	raw, err := repofiles.Read(t, dir+"/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	file, diags := hclsyntax.ParseConfig(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), dir+"/main.tf", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	body := file.Body.(*hclsyntax.Body) //nolint:forcetypeassert // hclsyntax always parses to its own body
	count := func(parent cty.Value, typ, name string) (int64, bool) {
		for _, b := range body.Blocks {
			if len(b.Labels) != 2 || b.Labels[0] != typ || b.Labels[1] != name {
				continue
			}
			attr, ok := b.Body.Attributes["count"]
			if !ok {
				return 1, true
			}
			v, diags := attr.Expr.Value(&hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{"parent_group": parent})}})
			if diags.HasErrors() {
				t.Fatalf("%s.%s's count: %v", typ, name, diags)
			}
			n, _ := v.AsBigFloat().Int64()
			return n, true
		}
		return 0, false
	}
	for _, tc := range []struct {
		parent cty.Value
		// local is whether the container's administrator calls are planned.
		local bool
	}{{cty.NullVal(cty.String), true}, {cty.StringVal(labGroup), false}} {
		for _, r := range [][2]string{
			{"gitlab_user", "integration"},
			{"gitlab_group_membership", "integration"},
			{"gitlab_personal_access_token", "integration"},
			{"time_offset", "token"},
		} {
			n, found := count(tc.parent, r[0], r[1])
			if !found || (n == 1) != tc.local || n > 1 {
				t.Errorf("parent_group %v: %s.%s planned %d times (found %t)", tc.parent.GoString(), r[0], r[1], n, found)
			}
		}
		if n, found := count(tc.parent, "data", "gitlab_group"); found && (n == 1) == tc.local {
			t.Errorf("parent_group %v: the parent group is read %d times", tc.parent.GoString(), n)
		}
	}
	for _, b := range body.Blocks {
		if b.Type == "data" && len(b.Labels) == 2 && b.Labels[0] == "gitlab_group" && b.Labels[1] == "parent" {
			v, diags := b.Body.Attributes["count"].Expr.Value(&hcl.EvalContext{Variables: map[string]cty.Value{
				"var": cty.ObjectVal(map[string]cty.Value{"parent_group": cty.StringVal(labGroup)}),
			}})
			if n, _ := v.AsBigFloat().Int64(); diags.HasErrors() || n != 1 {
				t.Errorf("the parent group is read %d times under a parent: %v", n, diags)
			}
			return
		}
	}
	t.Error("main.tf reads no data.gitlab_group.parent")
}
