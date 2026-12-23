package vcslive

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestUnitIngressRecordsEveryDeliveryWithItsAnswer(t *testing.T) {
	in, err := StartIngress(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(t.Context()) })
	if len(in.Deliveries()) != 0 {
		t.Fatal("a new listener holds deliveries")
	}
	post := func(path string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+in.Address()+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
	}
	post("/webhooks/vcs/gitlab/one")
	post("/webhooks/vcs/Bad")
	router := chi.NewRouter()
	router.Post("/webhooks/vcs/gitlab/one", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	router.Post("/webhooks/vcs/gitlab/quiet", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(router)
	defer srv.Close()
	if err := in.Attach(srv.URL); err != nil {
		t.Fatal(err)
	}
	post("/webhooks/vcs/gitlab/one")
	post("/webhooks/vcs/gitlab/quiet")

	got := in.Deliveries()
	want := []struct {
		path   string
		status int
	}{
		{"/webhooks/vcs/gitlab/one", http.StatusServiceUnavailable},
		{"/webhooks/vcs/Bad", http.StatusNotFound},
		{"/webhooks/vcs/gitlab/one", http.StatusAccepted},
		{"/webhooks/vcs/gitlab/quiet", http.StatusOK},
	}
	if len(got) != len(want) {
		t.Fatalf("deliveries=%+v", got)
	}
	for i, w := range want {
		if got[i].Path != w.path || got[i].Status != w.status || got[i].Method != http.MethodPost || got[i].Time.IsZero() {
			t.Fatalf("delivery %d=%+v want %+v", i, got[i], w)
		}
		if i > 0 && got[i].Time.Before(got[i-1].Time) {
			t.Fatal("deliveries are out of arrival order")
		}
	}
}

// gitlabFake answers GitLab's hook, event and Sidekiq endpoints.
func gitlabFake(t *testing.T, eventsStatus int) *Native {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/api/v4/projects/{project}/hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":3,"url":"https://hook.example/webhooks/vcs/gitlab/x","token":"leaked-hook-secret"},{"id":4,"url":"https://other.example"}]`))
	})
	r.Get("/api/v4/projects/{project}/hooks/{hook}/events", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "hook") == "4" {
			w.WriteHeader(eventsStatus)
			return
		}
		_, _ = w.Write([]byte(`[{"id":9,"created_at":"2026-12-08T07:39:50Z","trigger":"push_hooks","response_status":"200",` +
			`"response_body":"ok leaked-hook-secret","request_headers":{"X-Gitlab-Token":"leaked-hook-secret"},"request_data":{"big":"payload"}}]`))
	})
	r.Get("/api/v4/sidekiq/compound_metrics", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("PRIVATE-TOKEN") != "admin-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"queues":{"web_hook":{"backlog":2,"latency":301}},"jobs":{"enqueued":2}}`))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &Native{Provider: "gitlab", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "t", client: srv.Client()}
}

func TestUnitFailureEvidenceKeepsHookEventsSidekiqMetricsAndDeliveries(t *testing.T) {
	in, err := StartIngress(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(t.Context()) })
	dir := filepath.Join(t.TempDir(), "scenario")
	err = WriteFailureEvidence(t.Context(), dir, in, gitlabFake(t, http.StatusNotFound), "admin-token", nil, nil, "leaked-hook-secret")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:forbidigo // the evidence file the test just wrote
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "leaked-hook-secret") {
			t.Fatalf("%s holds the secret", name)
		}
		return string(raw)
	}
	var hooks []HookEventLog
	if err := json.Unmarshal([]byte(read(HookEventsFile)), &hooks); err != nil {
		t.Fatal(err)
	}
	if len(hooks) != 2 || hooks[0].ID != 3 || len(hooks[0].Events) != 1 {
		t.Fatalf("hooks=%+v", hooks)
	}
	event := hooks[0].Events[0]
	if event["trigger"] != "push_hooks" || event["response_status"] != "200" || event["created_at"] == nil || event["request_data"] != nil || event["request_headers"] != nil {
		t.Fatalf("event=%+v", event)
	}
	if !strings.Contains(hooks[1].Error, "status404") || hooks[1].Events == nil {
		t.Fatalf("a hook with unreadable events keeps its error and an empty list: %+v", hooks[1])
	}
	if !strings.Contains(read(SidekiqMetricsFile), `"latency": 301`) {
		t.Fatal("Sidekiq's metrics are not kept")
	}
	if strings.TrimSpace(read(DeliveriesFile)) != "[]" {
		t.Fatal("a listener without deliveries writes an empty list")
	}
	if !strings.Contains(read(ConnectionsFile), `"accepted": 0`) || !strings.Contains(read(ConnectionsFile), `"closedBeforeRequest": 0`) {
		t.Fatal("the listener's connection counts are not kept")
	}
}

func TestUnitFailureEvidenceWritesNothingForAnOtherProviderOrNoClients(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "none")
	if err := WriteFailureEvidence(t.Context(), dir, nil, nil, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("evidence directory made without anything to write")
	}
	n := gitlabFake(t, http.StatusOK)
	n.Provider = "github"
	if err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
}

func TestUnitFailureEvidenceReportsAGitLabThatCannotAnswer(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	srv := httptest.NewServer(r)
	defer srv.Close()
	n := &Native{Provider: "gitlab", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "t", client: srv.Client()}
	dir := t.TempDir()
	err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "list GitLab hooks") || strings.Contains(err.Error(), "read Sidekiq metrics") {
		t.Fatalf("err=%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != SidekiqMetricsFile {
		t.Fatalf("files written for answers that failed: %v", entries)
	}
}

func TestUnitFailureEvidenceRefusesAnUnwritableDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	in := &Ingress{}
	if err := WriteFailureEvidence(t.Context(), filepath.Join(file, "sub"), in, nil, "", nil, nil); err == nil {
		t.Fatal("an unwritable directory is not reported")
	}
}

func TestUnitAnsweredExposesItsWriter(t *testing.T) {
	rec := httptest.NewRecorder()
	a := &answered{ResponseWriter: rec, status: http.StatusOK}
	a.WriteHeader(http.StatusTeapot)
	if a.Unwrap() != http.ResponseWriter(rec) || a.status != http.StatusTeapot || rec.Code != http.StatusTeapot {
		t.Fatal("the recorder wrapper loses the status or the writer")
	}
}

// bitbucketFake answers Bitbucket Cloud's hook listing and each hook's read;
// the hook {bad} cannot be read.
func bitbucketFake(t *testing.T) *Native {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/repositories/{ws}/{repo}/hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"values":[{"uuid":"{good}","url":"https://hook.example/a","active":true,"events":["repo:push"]},` +
			`{"uuid":"{bad}","url":"https://hook.example/b","active":true,"events":["repo:push"]}]}`))
	})
	r.Get("/repositories/{ws}/{repo}/hooks/{uid}", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "uid") == "{bad}" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"uuid":"{good}","url":"https://hook.example/a?token=leaked-hook-secret","active":true,` +
			`"events":["repo:push","pullrequest:created"],"secret_set":true}`))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &Native{Provider: "bitbucket-cloud", Host: srv.URL, Namespace: "ws", Repository: "repo", User: "u", token: "leaked-token", client: srv.Client()}
}

func TestUnitFailureEvidenceKeepsBitbucketHooksAndNamesTheMissingHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scenario")
	if err := WriteFailureEvidence(t.Context(), dir, nil, bitbucketFake(t), "", nil, nil, "leaked-hook-secret", "leaked-token"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, BitbucketHooksFile)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "leaked-") {
		t.Fatalf("the file holds a secret: %s", raw)
	}
	var report BitbucketHooksReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if report.RequestHistory != BitbucketHookHistoryAbsent || len(report.Hooks) != 2 {
		t.Fatalf("report=%+v", report)
	}
	good, bad := report.Hooks[0], report.Hooks[1]
	if good.UUID != "{good}" || !good.Active || len(good.Events) != 2 || !strings.Contains(good.URL, "[redacted]") || good.Error != "" {
		t.Fatalf("good=%+v", good)
	}
	if bad.UUID != "{bad}" || bad.URL != "https://hook.example/b" || !strings.Contains(bad.Error, "status500") || len(bad.Events) != 1 {
		t.Fatalf("a hook that cannot be read keeps its listing and its error: %+v", bad)
	}
}

func TestUnitFailureEvidenceReportsABitbucketThatCannotListHooks(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/*", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	srv := httptest.NewServer(r)
	defer srv.Close()
	n := &Native{Provider: "bitbucket-cloud", Host: srv.URL, Namespace: "ws", Repository: "repo", token: "t", client: srv.Client()}
	dir := t.TempDir()
	err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "list Bitbucket Cloud hooks") {
		t.Fatalf("err=%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files written for answers that failed: %v", entries)
	}
}

// Sidekiq's metrics need an instance administrator, which a hosted GitLab
// gives no one, so a refused read is recorded in the file and fails
// nothing: the hook events beside it are still kept.
func TestUnitFailureEvidenceRecordsSidekiqMetricsItMayNotRead(t *testing.T) {
	n := gitlabFake(t, http.StatusOK)
	dir := t.TempDir()
	if err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil); err != nil {
		t.Fatalf("metrics that may not be read failed the evidence: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SidekiqMetricsFile)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]string
	if err := json.Unmarshal(raw, &recorded); err != nil || len(recorded) != 1 ||
		!strings.Contains(recorded["unavailable"], "status403") || !strings.Contains(recorded["unavailable"], "read Sidekiq metrics") {
		t.Fatalf("%s = %s, %v; want why the metrics are unavailable", SidekiqMetricsFile, raw, err)
	}
	if _, err := os.Stat(filepath.Join(dir, HookEventsFile)); err != nil {
		t.Fatalf("the hook events are not kept: %v", err)
	}
}
