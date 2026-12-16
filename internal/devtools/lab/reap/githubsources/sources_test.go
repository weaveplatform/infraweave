package githubsources_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap/githubsources"
)

const (
	organization = "test-organization"
	token        = "ghp_secret_token_value"
)

// organizationFake is the REST API of an organization's repositories.
type organizationFake struct {
	mu       sync.Mutex
	repos    []string
	created  map[string]time.Time
	status   map[string]int
	deleted  []string
	requests []string
	badAuth  int
}

func newOrganization(names ...string) *organizationFake {
	f := &organizationFake{created: map[string]time.Time{}, status: map[string]int{}}
	for i, n := range names {
		f.repos = append(f.repos, n)
		f.created[n] = time.Date(2026, 12, 1, 0, i, 0, 0, time.UTC)
	}
	return f
}

func (f *organizationFake) handler() http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			f.mu.Lock()
			f.requests = append(f.requests, req.Method+" "+req.URL.Path)
			if req.Header.Get("Authorization") != "Bearer "+token {
				f.badAuth++
			}
			code := f.status[req.Method]
			f.mu.Unlock()
			if code != 0 {
				w.WriteHeader(code)
				_, _ = fmt.Fprintf(w, "echo: %s %s", req.Header.Get("Authorization"), token)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/orgs/{org}/repos", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		page, _ := strconv.Atoi(req.URL.Query().Get("page"))
		size, _ := strconv.Atoi(req.URL.Query().Get("per_page"))
		type repo struct {
			Name      string    `json:"name"`
			CreatedAt time.Time `json:"created_at"` //nolint:tagliatelle // GitHub's field name
		}
		out := []repo{}
		for i := (page - 1) * size; i < len(f.repos) && i < page*size; i++ {
			out = append(out, repo{f.repos[i], f.created[f.repos[i]]})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	r.Get("/repos/{org}/{name}", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, n := range f.repos {
			if n == chi.URLParam(req, "name") {
				_, _ = w.Write([]byte("{}"))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	r.Delete("/repos/{org}/{name}", func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		name := chi.URLParam(req, "name")
		f.deleted = append(f.deleted, name)
		for i, n := range f.repos {
			if n == name {
				f.repos = append(f.repos[:i], f.repos[i+1:]...)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	})
	return r
}

func sweeperFor(t *testing.T, f *organizationFake) *githubsources.Sweeper {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	s, err := githubsources.New(env(organization, token), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.Wait = func(context.Context, time.Duration) error { return nil }
	return s
}

func env(org, tok string) func(string) string {
	return func(name string) string {
		return map[string]string{github.EnvOrganization: org, github.EnvAdminToken: tok}[name]
	}
}

func TestUnitLeftoversAreOnlyRepositoriesNamedForARun(t *testing.T) {
	t.Parallel()
	run := journal.SourcesRepository("iw-lab-0001")
	f := newOrganization(
		"infrastructure", run, "infraweave-lab-1765000000-4242", "infraweave-lab-iw-lab-0002-sources-copy",
		"x-infraweave-lab-iw-lab-0003-sources", journal.SourcesRepository("iw-lab-0004"), "infraweave-lab-IW-LAB-5-sources",
	)
	s := sweeperFor(t, f)
	got, err := s.Leftovers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Leftovers = %+v", got)
	}
	want := reap.Leftover{Kind: "github:repository", ID: organization + "/" + run, Owner: "iw-lab-0001", CreatedAt: f.created[run]}
	if got[0] != want || got[1].Owner != "iw-lab-0004" {
		t.Errorf("Leftovers = %+v, want %+v first", got, want)
	}
	if s.Name() != "github-run-sources" {
		t.Errorf("Name = %q", s.Name())
	}
	if f.badAuth != 0 {
		t.Errorf("%d requests lacked the token", f.badAuth)
	}
}

func TestUnitLeftoversPageTheOrganization(t *testing.T) {
	t.Parallel()
	var names []string
	for i := range 230 {
		if i%2 == 0 {
			names = append(names, journal.SourcesRepository(fmt.Sprintf("iw-lab-%04d", i)))
		} else {
			names = append(names, fmt.Sprintf("other-%d", i))
		}
	}
	f := newOrganization(names...)
	got, err := sweeperFor(t, f).Leftovers(t.Context())
	if err != nil || len(got) != 115 {
		t.Fatalf("Leftovers = %d, %v, want 115", len(got), err)
	}
	if n := len(f.requests); n != 3 {
		t.Errorf("%d pages were read: %v", n, f.requests)
	}
}

func TestUnitLeftoversNeverReadAFailedListingAsEmpty(t *testing.T) {
	t.Parallel()
	f := newOrganization(journal.SourcesRepository("iw-lab-0001"))
	f.status[http.MethodGet] = http.StatusForbidden
	s := sweeperFor(t, f)
	if got, err := s.Leftovers(t.Context()); err == nil || got != nil {
		t.Errorf("Leftovers = %v, %v, want an error", got, err)
	}
	f.status[http.MethodGet] = http.StatusInternalServerError
	if _, err := s.Leftovers(t.Context()); err == nil {
		t.Error("Leftovers read a server error as an empty organization")
	}
}

func TestUnitDeleteRefusesANameThatIsNotARunRepository(t *testing.T) {
	t.Parallel()
	run := journal.SourcesRepository("iw-lab-0001")
	f := newOrganization("infrastructure", run, "infraweave-lab-1765000000-4242", "infraweave-lab-iw-lab-0001-sources-x")
	s := sweeperFor(t, f)
	for _, l := range []reap.Leftover{
		{Kind: "github:repository", ID: organization + "/infrastructure", Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: organization + "/infraweave-lab-1765000000-4242", Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: organization + "/infraweave-lab-iw-lab-0001-sources-x", Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: organization + "/" + run, Owner: "iw-lab-0002"},
		{Kind: "github:repository", ID: "another/" + run, Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: organization + "/" + run + "/x", Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: run, Owner: "iw-lab-0001"},
		{Kind: "other", ID: organization + "/" + run, Owner: "iw-lab-0001"},
		{Kind: "github:repository", ID: organization + "/../" + run, Owner: "iw-lab-0001"},
		{},
	} {
		if err := s.Delete(t.Context(), l); !errors.Is(err, githubsources.ErrNotARunRepository) {
			t.Errorf("Delete(%+v) = %v, want ErrNotARunRepository", l, err)
		}
		if _, err := s.Present(t.Context(), l); !errors.Is(err, githubsources.ErrNotARunRepository) {
			t.Errorf("Present(%+v) = %v, want ErrNotARunRepository", l, err)
		}
	}
	if len(f.deleted) != 0 || len(f.requests) != 0 {
		t.Errorf("a request was made: %v", f.requests)
	}
	if err := s.Delete(t.Context(), reap.Leftover{Kind: "github:repository", ID: organization + "/" + run, Owner: "iw-lab-0001"}); err != nil {
		t.Fatal(err)
	}
	if len(f.deleted) != 1 || f.deleted[0] != run {
		t.Errorf("deleted %v", f.deleted)
	}
}

func TestUnitDeleteTreatsNotFoundAsDone(t *testing.T) {
	t.Parallel()
	f := newOrganization()
	s := sweeperFor(t, f)
	l := reap.Leftover{Kind: "github:repository", ID: organization + "/" + journal.SourcesRepository("iw-lab-0001"), Owner: "iw-lab-0001"}
	if err := s.Delete(t.Context(), l); err != nil {
		t.Errorf("Delete of an absent repository = %v", err)
	}
	f.status[http.MethodDelete] = http.StatusForbidden
	if err := s.Delete(t.Context(), l); err == nil {
		t.Error("Delete accepted a 403")
	}
}

func TestUnitPresentNeverReadsAnErrorAsAbsent(t *testing.T) {
	t.Parallel()
	run := journal.SourcesRepository("iw-lab-0001")
	f := newOrganization(run)
	s := sweeperFor(t, f)
	l := reap.Leftover{Kind: "github:repository", ID: organization + "/" + run, Owner: "iw-lab-0001"}
	if found, err := s.Present(t.Context(), l); err != nil || !found {
		t.Errorf("Present = %t, %v, want present", found, err)
	}
	f.repos = nil
	if found, err := s.Present(t.Context(), l); err != nil || found {
		t.Errorf("Present = %t, %v, want absent", found, err)
	}
	for _, code := range []int{http.StatusForbidden, http.StatusUnauthorized, http.StatusInternalServerError} {
		f.status[http.MethodGet] = code
		if found, err := s.Present(t.Context(), l); err == nil || found {
			t.Errorf("Present on %d = %t, %v, want an error", code, found, err)
		}
	}
}

func TestUnitTheTokenAppearsInNoErrorOrReport(t *testing.T) {
	t.Parallel()
	run := journal.SourcesRepository("iw-lab-0001")
	f := newOrganization(run)
	f.status[http.MethodGet] = http.StatusInternalServerError
	f.status[http.MethodDelete] = http.StatusInternalServerError
	s := sweeperFor(t, f)
	l := reap.Leftover{Kind: "github:repository", ID: organization + "/" + run, Owner: "iw-lab-0001"}
	_, e1 := s.Leftovers(t.Context())
	_, e2 := s.Present(t.Context(), l)
	e3 := s.Delete(t.Context(), l)
	for _, err := range []error{e1, e2, e3} {
		if err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "echo") {
			t.Errorf("error %v", err)
		}
	}
	for _, v := range []any{s.Name(), l} {
		if strings.Contains(fmt.Sprint(v), token) {
			t.Errorf("%v names the token", v)
		}
	}
}

func TestUnitNewNamesTheUnsetVariable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ organization, token, want string }{
		{"", token, github.EnvOrganization},
		{organization, "", github.EnvAdminToken},
	} {
		_, err := githubsources.New(env(tc.organization, tc.token), "")
		if !errors.Is(err, githubsources.ErrUnset) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), token) {
			t.Errorf("New = %v, want it to name %s", err, tc.want)
		}
	}
	s, err := githubsources.New(env(organization, token), "")
	if err != nil || s == nil || s.Client == nil || s.Wait == nil {
		t.Fatalf("New = %v, %v", s, err)
	}
	if err := s.Wait(t.Context(), time.Nanosecond); err != nil {
		t.Errorf("Wait = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Wait(ctx, time.Hour); err == nil {
		t.Error("Wait ignored a cancelled context")
	}
}
