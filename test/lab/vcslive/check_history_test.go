package vcslive

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestUnitAProviderRecordShowsACheckPendingBeforeItsOutcome(t *testing.T) {
	const runURL = "https://lab.example.com/api/v1/runs/run"
	for _, c := range []struct {
		provider string
		check    NativeCheck
		answer   any
		want     bool
	}{
		{
			"github",
			NativeCheck{ID: "7", State: "success"},
			map[string]any{"status": "completed", "started_at": "2026-12-20T10:00:00Z", "completed_at": "2026-12-20T10:01:00Z"},
			true,
		},
		{
			"github",
			NativeCheck{ID: "7", State: "success"},
			map[string]any{"status": "completed", "started_at": "2026-12-20T10:00:00Z", "completed_at": "2026-12-20T10:00:00Z"},
			false,
		},
		{"github", NativeCheck{ID: "7", State: "in_progress"}, map[string]any{"status": "in_progress", "started_at": "2026-12-20T10:00:00Z"}, true},
		{"gitlab", NativeCheck{ID: "9", State: "success", URL: runURL}, []map[string]any{
			{"id": 9, "name": "infraweave/lab", "status": "success", "target_url": runURL},
			{"id": 8, "name": "infraweave/lab", "status": "running", "target_url": runURL},
		}, true},
		{"gitlab", NativeCheck{ID: "9", State: "success", URL: runURL}, []map[string]any{
			{"id": 9, "name": "infraweave/lab", "status": "success", "target_url": runURL},
			{"id": 8, "name": "infraweave/lab", "status": "running", "target_url": runURL + "-other"},
		}, false},
		{"azure-devops", NativeCheck{ID: "5", State: "succeeded", URL: runURL}, map[string]any{"value": []map[string]any{
			{"id": 5, "state": "succeeded", "targetUrl": runURL, "context": map[string]string{"name": "infraweave/lab", "genre": "infraweave"}},
			{"id": 4, "state": "pending", "targetUrl": runURL, "context": map[string]string{"name": "infraweave/lab", "genre": "infraweave"}},
		}}, true},
		{"azure-devops", NativeCheck{ID: "5", State: "succeeded", URL: runURL}, map[string]any{"value": []map[string]any{
			{"id": 5, "state": "succeeded", "targetUrl": runURL, "context": map[string]string{"name": "infraweave/lab", "genre": "infraweave"}},
		}}, false},
		{
			"bitbucket-cloud",
			NativeCheck{ID: "infraweave/lab", State: "SUCCESSFUL"},
			map[string]any{"state": "SUCCESSFUL", "created_on": "2026-12-20T10:00:00.1Z", "updated_on": "2026-12-20T10:00:30Z"},
			true,
		},
		{
			"bitbucket-cloud",
			NativeCheck{ID: "infraweave/lab", State: "SUCCESSFUL"},
			map[string]any{"state": "SUCCESSFUL", "created_on": "2026-12-20T10:00:30Z", "updated_on": "2026-12-20T10:00:30Z"},
			false,
		},
	} {
		r := chi.NewRouter()
		r.Get("/*", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(c.answer)
		})
		srv := httptest.NewServer(r)
		n := &Native{Provider: c.provider, Host: srv.URL, Namespace: "group", Repository: "repository", User: "42", token: "private-test-token", client: srv.Client()}
		got, err := n.WasPending(t.Context(), "head", "infraweave/lab", c.check)
		srv.Close()
		if err != nil || got != c.want {
			t.Errorf("%s %+v: pending before its outcome %v, %v; want %v", c.provider, c.answer, got, err, c.want)
		}
	}
	n := &Native{Provider: "bitbucket-data-center"}
	if _, err := n.WasPending(t.Context(), "head", "infraweave/lab", NativeCheck{State: "SUCCESSFUL"}); !errors.Is(err, ErrNative) {
		t.Errorf("Bitbucket Data Center, which keeps no build status history, answered %v", err)
	}
}
