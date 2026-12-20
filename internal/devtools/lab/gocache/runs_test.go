package gocache_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
)

// PullRequestRuns reads a workflow's pull-request runs of one head, as the
// Actions API lists them, and names the call that fails.
func TestUnitPullRequestRunsReadsTheRunsOfAHead(t *testing.T) {
	t.Parallel()
	head := strings.Repeat("e", 40)
	r := chi.NewRouter()
	r.Get("/repos/{owner}/{repo}/actions/workflows/{workflow}/runs", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if chi.URLParam(req, "owner")+"/"+chi.URLParam(req, "repo") != repository || req.Header.Get("Authorization") != "Bearer "+fakeToken ||
			q.Get("event") != "pull_request" || q.Get("head_sha") != head || q.Has("branch") {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		if chi.URLParam(req, "workflow") != "quality-gate.yml" {
			http.Error(w, "broken", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"total_count":1,"workflow_runs":[{"id":90,"status":"completed","conclusion":"success","run_started_at":"2026-12-20T19:05:32Z"}]}`))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	runs, err := gocache.NewRuns(fakeToken, repository, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	got, err := runs.PullRequestRuns(t.Context(), "quality-gate.yml", head)
	want := gocache.Run{ID: 90, Status: "completed", Conclusion: "success", StartedAt: time.Date(2026, 12, 20, 19, 5, 32, 0, time.UTC)}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("runs = %+v, %v; want %+v", got, err, want)
	}
	if _, err := runs.PullRequestRuns(
		t.Context(),
		"other.yml",
		head,
	); !errors.Is(err, gocache.ErrActions) ||
		!strings.Contains(err.Error(), "other.yml runs of "+head+": HTTP 502") {
		t.Errorf("a failed read: %v", err)
	}
	if _, err := gocache.NewRuns(fakeToken, "no-slash", ""); !errors.Is(err, gocache.ErrSettings) {
		t.Errorf("a repository that is not owner/name: %v", err)
	}
}
