package vcslive

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

const azureListener = "https://tunnel.example/webhooks/vcs/azure_devops/abc"

// azureFake answers the organization's service hook subscriptions and each
// one's notifications. Subscription "bad" cannot be read and "slow" never
// answers until the request is cancelled.
func azureFake(t *testing.T, listingStatus int) *Native {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/_apis/hooks/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		if listingStatus != http.StatusOK {
			w.WriteHeader(listingStatus)
			return
		}
		_, _ = w.Write([]byte(`{"value":[
		{"id":"comment","eventType":"ms.vss-code.git-pullrequest-comment-event","status":"enabled","resourceVersion":"2.0",
		 "publisherInputs":{"repository":"repo-guid","projectId":"project-guid"},
		 "consumerInputs":{"url":"` + azureListener + `","basicAuthPassword":"leaked-hook-secret"}},
		{"id":"other","eventType":"git.push","status":"enabled","consumerInputs":{"url":"https://elsewhere.example/hook"}},
		{"id":"bad","eventType":"git.push","status":"disabledBySystem","resourceVersion":"1.0",
		 "consumerInputs":{"url":"` + azureListener + `"}},
		{"id":"slow","eventType":"git.pullrequest.created","status":"enabled","consumerInputs":{"url":"` + azureListener + `"}}]}`))
	})
	r.Get("/_apis/hooks/subscriptions/{id}/notifications", func(w http.ResponseWriter, req *http.Request) {
		switch chi.URLParam(req, "id") {
		case "bad":
			w.WriteHeader(http.StatusInternalServerError)
		case "slow":
			<-req.Context().Done()
		default:
			_, _ = w.Write([]byte(`{"value":[{"id":4,"createdDate":"2026-12-09T09:02:47.3Z","modifiedDate":"2026-12-09T09:02:48Z",` +
				`"status":"completed","result":"failed","details":{"eventType":"ms.vss-code.git-pullrequest-comment-event",` +
				`"requestAttempts":1,"response":"500 leaked-hook-secret ` + strings.Repeat("x", 3000) + `","errorMessage":"the endpoint refused",` +
				`"event":{"resource":"leaked-hook-secret body"},"request":"POST leaked-hook-secret","consumerInputs":{"basicAuthPassword":"leaked-hook-secret"}}}]}`))
		}
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &Native{Provider: "azure-devops", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "leaked-token", client: srv.Client(), HookURL: azureListener}
}

func readAzureReport(t *testing.T, dir string) (AzureHookNotificationsReport, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, AzureHookNotificationsFile)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	var report AzureHookNotificationsReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	return report, string(raw)
}

func TestUnitFailureEvidenceKeepsAzureSubscriptionsAndNotificationsForTheListenerOnly(t *testing.T) {
	azureReadBound = 300 * time.Millisecond
	t.Cleanup(func() { azureReadBound = 20 * time.Second })
	dir := filepath.Join(t.TempDir(), "scenario")
	in, err := StartIngress(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(t.Context()) })
	if err := WriteFailureEvidence(t.Context(), dir, in, azureFake(t, http.StatusOK), "", nil, nil, "leaked-hook-secret", "leaked-token"); err != nil {
		t.Fatal(err)
	}
	report, raw := readAzureReport(t, dir)
	if strings.Contains(raw, "leaked-") || strings.Contains(raw, "elsewhere") || strings.Contains(raw, "body") {
		t.Fatalf("the file holds a secret, another URL's subscription or a request body: %s", raw)
	}
	if report.ListenerURL != azureListener || report.Error != "" || len(report.Subscriptions) != 3 {
		t.Fatalf("report=%+v", report)
	}
	comment, bad, slow := report.Subscriptions[0], report.Subscriptions[1], report.Subscriptions[2]
	if comment.ID != "comment" || comment.EventType != "ms.vss-code.git-pullrequest-comment-event" || comment.Status != "enabled" ||
		comment.ResourceVersion != "2.0" || comment.Repository != "repo-guid" || comment.Project != "project-guid" || len(comment.Notifications) != 1 {
		t.Fatalf("comment=%+v", comment)
	}
	got := comment.Notifications[0]
	if got.ID != 4 || got.CreatedAt != "2026-12-09T09:02:47.3Z" || got.ModifiedAt != "2026-12-09T09:02:48Z" || got.Status != "completed" ||
		got.Result != "failed" || got.Attempts != 1 || got.ErrorMessage != "the endpoint refused" || !strings.HasPrefix(got.Response, "500 [redacted] x") ||
		len(got.Response) > azureResponseBound+len("[redacted]") {
		t.Fatalf("notification=%+v", got)
	}
	if bad.Status != "disabledBySystem" || !strings.Contains(bad.Error, "status500") || len(bad.Notifications) != 0 {
		t.Fatalf("a subscription that cannot be read keeps its listing and its error: %+v", bad)
	}
	if slow.ID != "slow" || slow.Error == "" {
		t.Fatalf("a hanging read is recorded: %+v", slow)
	}
	if _, err := os.Stat(filepath.Join(dir, DeliveriesFile)); err != nil { //nolint:forbidigo // the evidence file the test just wrote
		t.Fatalf("the other evidence is lost: %v", err)
	}
}

func TestUnitFailureEvidenceRecordsAnAzureListingThatFailsAndKeepsTheOtherFiles(t *testing.T) {
	dir := t.TempDir()
	in, err := StartIngress(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(t.Context()) })
	if err := WriteFailureEvidence(t.Context(), dir, in, azureFake(t, http.StatusBadGateway), "", nil, nil); err != nil {
		t.Fatal(err)
	}
	report, _ := readAzureReport(t, dir)
	if !strings.Contains(report.Error, "status502") || len(report.Subscriptions) != 0 {
		t.Fatalf("report=%+v", report)
	}
	if _, err := os.Stat(filepath.Join(dir, ConnectionsFile)); err != nil { //nolint:forbidigo // the evidence file the test just wrote
		t.Fatalf("the other evidence is lost: %v", err)
	}
}

func TestUnitFailureEvidenceSaysWhenTheAzureListenerURLIsNotNamed(t *testing.T) {
	n := azureFake(t, http.StatusOK)
	n.HookURL = ""
	dir := t.TempDir()
	if err := WriteFailureEvidence(t.Context(), dir, nil, n, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	report, _ := readAzureReport(t, dir)
	if !strings.Contains(report.Error, "not named") || len(report.Subscriptions) != 0 {
		t.Fatalf("report=%+v", report)
	}
}

func TestUnitCommentTimeIsKeptWithItsMarker(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scenario")
	created := time.Date(2026, 12, 9, 9, 2, 47, 250_000_000, time.UTC)
	if err := WriteNativeComment(dir, "ordinary lab delivery proof X", created); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, NativeCommentFile)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	var got NativeCommentRecord
	if err := json.Unmarshal(raw, &got); err != nil || got.Marker != "ordinary lab delivery proof X" || got.CreatedAt == nil || !got.CreatedAt.Equal(created) {
		t.Fatalf("record=%s err=%v", raw, err)
	}
	if err := WriteNativeComment(dir, "no time", time.Time{}); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, NativeCommentFile)) //nolint:forbidigo // the evidence file the test just wrote
	if strings.Contains(string(raw), "createdAt") {
		t.Fatalf("a missing time is written as a value: %s", raw)
	}
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil { //nolint:forbidigo // a file where the directory should be
		t.Fatal(err)
	}
	if err := WriteNativeComment(filepath.Join(file, "sub"), "m", created); err == nil {
		t.Fatal("an unwritable directory was accepted")
	}
}

func TestUnitAzureCommentWithoutAStampLeavesTheZeroTime(t *testing.T) {
	r := chi.NewRouter()
	r.Post("/*", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":1}`)) })
	srv := httptest.NewServer(r)
	defer srv.Close()
	n := &Native{Provider: "azure-devops", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "t", client: srv.Client()}
	created, err := n.Comment(t.Context(), 7, "text")
	if err != nil || !created.IsZero() {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if _, err := n.Comment(t.Context(), 0, "text"); err == nil {
		t.Fatal("a comment on request 0 was sent")
	}
}

// azureDeletedFake is an organization whose listing lacks two subscriptions
// the hooks root created: "gone", which Azure DevOps answers 404 for, and
// "unlisted", which it still serves by its ID. "moved" now delivers to
// another URL and "flaky" cannot be read.
func azureDeletedFake(t *testing.T) *Native {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/_apis/hooks/subscriptions", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"value":[
		{"id":"push","eventType":"git.push","status":"enabled","modifiedDate":"2026-12-15T10:13:41Z","resourceVersion":"1.0",
		 "publisherInputs":{"repository":"repo-guid","projectId":"project-guid"},"consumerInputs":{"url":"` + azureListener + `"}},
		{"id":"moved","eventType":"git.pullrequest.updated","status":"enabled","consumerInputs":{"url":"https://elsewhere.example/hook"}},
		{"id":"stranger","eventType":"git.push","status":"enabled","consumerInputs":{"url":"https://elsewhere.example/hook"}}]}`))
	})
	r.Get("/_apis/hooks/subscriptions/{id}", func(w http.ResponseWriter, req *http.Request) {
		switch chi.URLParam(req, "id") {
		case "unlisted":
			_, _ = w.Write([]byte(`{"id":"unlisted","eventType":"git.pullrequest.merged","status":"disabledBySystem","resourceVersion":"1.0",` +
				`"consumerInputs":{"url":"` + azureListener + `"}}`))
		case "flaky":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	r.Get("/_apis/hooks/subscriptions/{id}/notifications", func(w http.ResponseWriter, req *http.Request) {
		switch chi.URLParam(req, "id") {
		case "push":
			_, _ = w.Write([]byte(`{"value":[{"id":2,"status":"completed","result":"failed"},{"id":3,"status":"completed","result":"succeeded"},` +
				`{"id":1,"status":"completed","result":"succeeded"}]}`))
		default:
			_, _ = w.Write([]byte(`{"value":[]}`))
		}
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &Native{
		Provider: "azure-devops", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "t", client: srv.Client(), HookURL: azureListener,
		CreatedHooks: []CreatedHook{
			{Address: `azuredevops_servicehook_webhook_tfs.lab["push"]`, ID: "push"},
			{Address: `azuredevops_servicehook_webhook_tfs.lab["commented"]`, ID: "gone"},
			{Address: `azuredevops_servicehook_webhook_tfs.lab["updated"]`, ID: "moved"},
			{Address: `azuredevops_servicehook_webhook_tfs.lab["merged"]`, ID: "unlisted"},
			{Address: `azuredevops_servicehook_webhook_tfs.lab["created"]`, ID: "flaky"},
			{Address: `terraform_data.seed["lab"]`, ID: "not-a-subscription"},
		},
	}
}

// A subscription the hooks root created stays in the evidence when Azure
// DevOps no longer lists it under the listener's URL, with Azure DevOps's
// answer for its ID, so a deleted subscription is told from one whose event
// never matched.
func TestUnitAzureEvidenceKeepsEachSubscriptionTheHooksRootCreated(t *testing.T) {
	report := azureDeletedFake(t).AzureHookNotifications(t.Context())
	if report.Error != "" || len(report.Subscriptions) != 5 {
		t.Fatalf("want the five created subscriptions and nothing else: %+v", report)
	}
	byAddress := map[string]AzureHookSubscription{}
	for _, s := range report.Subscriptions {
		byAddress[s.Address] = s
	}
	push := byAddress[`azuredevops_servicehook_webhook_tfs.lab["push"]`]
	if push.ID != "push" || push.Status != "enabled" || push.ModifiedAt != "2026-12-15T10:13:41Z" || push.Absent ||
		push.LastResult != "succeeded" || len(push.Notifications) != 3 {
		t.Errorf("a listed subscription keeps its state and its newest notification's result: %+v", push)
	}
	gone := byAddress[`azuredevops_servicehook_webhook_tfs.lab["commented"]`]
	if gone.ID != "gone" || !gone.Absent || gone.Error != "" || gone.LastResult != "" || gone.Notifications == nil {
		t.Errorf("a created subscription Azure DevOps answers 404 for is kept as absent: %+v", gone)
	}
	moved := byAddress[`azuredevops_servicehook_webhook_tfs.lab["updated"]`]
	if moved.ID != "moved" || moved.Absent || moved.LastResult != azureNoNotification {
		t.Errorf("a created subscription under another URL is kept: %+v", moved)
	}
	unlisted := byAddress[`azuredevops_servicehook_webhook_tfs.lab["merged"]`]
	if unlisted.ID != "unlisted" || unlisted.Status != "disabledBySystem" || unlisted.EventType != "git.pullrequest.merged" ||
		unlisted.Absent || unlisted.LastResult != azureNoNotification {
		t.Errorf("a created subscription the listing lacks is read by its ID: %+v", unlisted)
	}
	flaky := byAddress[`azuredevops_servicehook_webhook_tfs.lab["created"]`]
	if flaky.ID != "flaky" || flaky.Absent || !strings.Contains(flaky.Error, "status503") {
		t.Errorf("a created subscription that cannot be read keeps the failure: %+v", flaky)
	}
}

// A listing that fails still leaves the created subscriptions read by their
// IDs, and created subscriptions alone are enough without a listener URL.
func TestUnitAzureEvidenceReadsCreatedSubscriptionsWithoutTheListing(t *testing.T) {
	n := azureDeletedFake(t)
	n.HookURL = ""
	n.CreatedHooks = n.CreatedHooks[1:2]
	report := n.AzureHookNotifications(t.Context())
	if report.Error != "" || len(report.Subscriptions) != 1 || !report.Subscriptions[0].Absent {
		t.Fatalf("report=%+v", report)
	}
	listingFails := azureFake(t, http.StatusBadGateway)
	listingFails.CreatedHooks = []CreatedHook{{Address: `azuredevops_servicehook_webhook_tfs.lab["commented"]`, ID: "comment"}}
	report = listingFails.AzureHookNotifications(t.Context())
	if !strings.Contains(report.Error, "status502") || len(report.Subscriptions) != 1 || report.Subscriptions[0].ID != "comment" {
		t.Fatalf("report=%+v", report)
	}
}
