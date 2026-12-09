package vcslive

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// The test binary stands in for docker when this variable is set: it prints
// its arguments and exits with the code the variable names.
const fakeDockerEnv = "VCSLIVE_FAKE_DOCKER_EXIT"

func init() {
	if code := os.Getenv(fakeDockerEnv); code != "" {
		_, _ = os.Stdout.WriteString(strings.Join(os.Args[1:], " ") + "\n")
		if code != "0" {
			os.Exit(3)
		}
		os.Exit(0)
	}
}

// gitlabFakeWithInternalError reports one hook with an answered event and an
// event GitLab recorded as an internal error.
func gitlabFakeWithInternalError(t *testing.T) *Native {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/api/v4/projects/{project}/hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":3,"url":"https://hook.example/webhooks/vcs/gitlab/x"}]`))
	})
	r.Get("/api/v4/projects/{project}/hooks/{hook}/events", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":9,"created_at":"2026-12-08T15:37:49Z","trigger":"push_hooks","response_status":"202"},` +
			`{"id":10,"created_at":"2026-12-08T15:37:57Z","trigger":"push_hooks","response_status":"internal error","response_body":""}]`))
	})
	r.Get("/api/v4/sidekiq/compound_metrics", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &Native{Provider: "gitlab", Host: srv.URL, Namespace: "lab", Repository: "repo", token: "t", client: srv.Client()}
}

// containerFake answers the four reads GitLabHookErrors makes. A path or
// "gitlab-psql" in failing makes that read fail.
func containerFake(failing ...string) (ContainerReader, *[][]string) {
	var calls [][]string
	return func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		key := args[0]
		if key == "tail" {
			key = args[len(args)-1]
		}
		for _, f := range failing {
			if f == key {
				return nil, errors.New("container read refused with leaked-hook-secret")
			}
		}
		switch key {
		case "gitlab-psql":
			return []byte("warning: noise\n[{\"id\":10,\"internal_error_message\":\"connection reset by peer leaked-hook-secret\"}]\n"), nil
		case exceptionsLog:
			return []byte("{\"class\":\"Other\"}\n{\"class\":\"Gitlab::HTTP::BlockedUrlError\",\"message\":\"WebHook blocked\"}\n"), nil
		case applicationLog:
			return []byte("{\"message\":\"unrelated\"}\n{\"message\":\"WebHook Error after 0.06 s: connection reset leaked-hook-secret\"}\n"), nil
		default:
			return []byte("noise\n2026-12-08 WebHookWorker JID-1 done\n"), nil
		}
	}, &calls
}

func readEvidence(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:forbidigo // the evidence file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "leaked-hook-secret") {
		t.Fatalf("%s holds the secret: %s", name, raw)
	}
	return string(raw)
}

func TestUnitFailureEvidenceKeepsGitLabsErrorForAnInternalErrorEvent(t *testing.T) {
	read, calls := containerFake()
	dir := filepath.Join(t.TempDir(), "scenario")
	if err := WriteFailureEvidence(t.Context(), dir, nil, gitlabFakeWithInternalError(t), "", read, nil, "leaked-hook-secret"); err != nil {
		t.Fatal(err)
	}
	var report HookErrorsReport
	if err := json.Unmarshal([]byte(readEvidence(t, dir, HookErrorsFile)), &report); err != nil {
		t.Fatal(err)
	}
	want := FailedDelivery{HookID: 3, EventID: 10, CreatedAt: "2026-12-08T15:37:57Z", ResponseStatus: "internal error", InternalErrorMessage: "connection reset by peer [redacted]"}
	if len(report.Deliveries) != 1 || report.Deliveries[0] != want || report.Error != "" {
		t.Fatalf("report=%+v", report)
	}
	if len(report.Exceptions.Lines) != 1 || !strings.Contains(report.Exceptions.Lines[0], "BlockedUrlError") ||
		len(report.Sidekiq.Lines) != 1 || !strings.Contains(report.Sidekiq.Lines[0], "WebHookWorker") ||
		len(report.Application.Lines) != 1 || !strings.Contains(report.Application.Lines[0], "WebHook Error after") {
		t.Fatalf("log lines: exceptions=%+v sidekiq=%+v", report.Exceptions, report.Sidekiq)
	}
	if len(*calls) != 4 || (*calls)[3][0] != "gitlab-psql" || !strings.Contains((*calls)[3][6], "web_hook_logs_daily WHERE id IN (10)") {
		t.Fatalf("container reads=%v", *calls)
	}
	for _, name := range []string{HookEventsFile, SidekiqMetricsFile} {
		readEvidence(t, dir, name)
	}
}

func TestUnitFailureEvidenceRecordsAFailedContainerReadAndKeepsTheOtherFiles(t *testing.T) {
	for name, failing := range map[string][]string{
		"hook log": {"gitlab-psql"},
		"logs":     {exceptionsLog, sidekiqLog},
	} {
		t.Run(name, func(t *testing.T) {
			read, _ := containerFake(failing...)
			dir := filepath.Join(t.TempDir(), "scenario")
			if err := WriteFailureEvidence(t.Context(), dir, nil, gitlabFakeWithInternalError(t), "", read, nil, "leaked-hook-secret"); err != nil {
				t.Fatal(err)
			}
			var report HookErrorsReport
			if err := json.Unmarshal([]byte(readEvidence(t, dir, HookErrorsFile)), &report); err != nil {
				t.Fatal(err)
			}
			if name == "hook log" && (!strings.Contains(report.Error, "refused") || report.Deliveries[0].InternalErrorMessage != "") {
				t.Fatalf("report=%+v", report)
			}
			if name == "logs" && (!strings.Contains(report.Exceptions.Error, "refused") || !strings.Contains(report.Sidekiq.Error, "refused") ||
				report.Deliveries[0].InternalErrorMessage == "") {
				t.Fatalf("report=%+v", report)
			}
			readEvidence(t, dir, HookEventsFile)
			readEvidence(t, dir, SidekiqMetricsFile)
		})
	}
}

func TestUnitFailureEvidenceSaysWhenGitLabsContainerIsNotNamed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scenario")
	if err := WriteFailureEvidence(t.Context(), dir, nil, gitlabFakeWithInternalError(t), "", nil, nil); err != nil {
		t.Fatal(err)
	}
	var report HookErrorsReport
	if err := json.Unmarshal([]byte(readEvidence(t, dir, HookErrorsFile)), &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Error, "not named") || len(report.Deliveries) != 1 || report.Sidekiq.Error == "" || report.Application.Error == "" {
		t.Fatalf("report=%+v", report)
	}
}

func TestUnitFailureEvidenceWritesNoErrorFileWhenEveryDeliveryWasAnswered(t *testing.T) {
	read, calls := containerFake()
	dir := filepath.Join(t.TempDir(), "scenario")
	if err := WriteFailureEvidence(t.Context(), dir, nil, gitlabFake(t, http.StatusOK), "admin-token", read, nil, "leaked-hook-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, HookErrorsFile)); err == nil || len(*calls) != 0 {
		t.Fatalf("an error file for answered deliveries: %v, reads %v", err, *calls)
	}
}

func TestUnitHookErrorsReadsNumericStatusesAndRejectsAnUnreadableRunnerResult(t *testing.T) {
	hooks := []HookEventLog{{ID: 1, Events: []map[string]any{
		{"id": float64(1), "response_status": float64(500)},
		{"id": float64(2), "response_status": "404"},
		{"id": float64(3)},
	}}}
	for name, out := range map[string]string{"no rows": "nothing useful\n", "bad rows": "[{\n"} {
		read := func(context.Context, ...string) ([]byte, error) { return []byte(out), nil }
		report := GitLabHookErrors(t.Context(), read, hooks)
		if report == nil || len(report.Deliveries) != 1 || report.Deliveries[0].EventID != 3 || report.Error == "" {
			t.Fatalf("%s: report=%+v", name, report)
		}
	}
	if GitLabHookErrors(t.Context(), nil, nil) != nil {
		t.Fatal("a report without hooks")
	}
}

func TestUnitHookErrorsKeepsTheLastBoundedLogLines(t *testing.T) {
	var log strings.Builder
	for range logLinesKept + 5 {
		log.WriteString("WebHookWorker " + strings.Repeat("x", logLineBound*2) + "\n")
	}
	read := func(context.Context, ...string) ([]byte, error) { return []byte(log.String()), nil }
	got := logLines(t.Context(), read, sidekiqLog, "WebHookWorker")
	if len(got.Lines) != logLinesKept || len(got.Lines[0]) != logLineBound {
		t.Fatalf("kept %d lines of %d bytes", len(got.Lines), len(got.Lines[0]))
	}
}

func TestUnitDockerContainerRunsTheCommandInTheContainerAndBoundsItsOutput(t *testing.T) {
	t.Setenv(fakeDockerEnv, "0")
	out, err := DockerContainer(os.Args[0], "lab-gitlab")(t.Context(), "tail", "-n", "5", "/log")
	if err != nil || strings.TrimSpace(string(out)) != "exec lab-gitlab tail -n 5 /log" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	t.Setenv(fakeDockerEnv, "1")
	if _, err := DockerContainer(os.Args[0], "lab-gitlab")(t.Context(), "tail"); !errors.Is(err, ErrHook) {
		t.Fatalf("err=%v", err)
	}
	b := &bounded{limit: 4}
	if n, _ := b.Write([]byte("abcdef")); n != 6 {
		t.Fatalf("Write reported %d", n)
	}
	if n, _ := b.Write([]byte("gh")); n != 2 || b.buf.String() != "abcd" {
		t.Fatalf("kept %q", b.buf.String())
	}
}

func TestUnitHookErrorsKeepsTheTailsAndTheMetricsWhenTheMessageReadHangs(t *testing.T) {
	tailReadBound, messageReadBound = time.Second, 50*time.Millisecond
	t.Cleanup(func() { tailReadBound, messageReadBound = 10*time.Second, 90*time.Second })
	fast, _ := containerFake()
	read := func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "gitlab-psql" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return fast(ctx, args...)
	}
	// The caller's budget is already spent, as after slow API reads.
	spent, cancel := context.WithCancel(t.Context())
	cancel()
	dir := filepath.Join(t.TempDir(), "scenario")
	err := WriteFailureEvidence(spent, dir, nil, gitlabFakeWithInternalError(t), "", read, nil, "leaked-hook-secret")
	if err != nil {
		t.Fatal(err)
	}
	var report HookErrorsReport
	if err := json.Unmarshal([]byte(readEvidence(t, dir, HookErrorsFile)), &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Error, "deadline exceeded") && !strings.Contains(report.Error, "context") {
		t.Fatalf("the message read recorded no error of its own: %q", report.Error)
	}
	if len(report.Exceptions.Lines) != 1 || report.Exceptions.Error != "" ||
		len(report.Application.Lines) != 1 || report.Application.Error != "" ||
		len(report.Sidekiq.Lines) != 1 || report.Sidekiq.Error != "" {
		t.Fatalf("a hung message read cost a tail: %+v", report)
	}
	if !strings.Contains(readEvidence(t, dir, SidekiqMetricsFile), "{}") {
		t.Fatal("no Sidekiq metrics")
	}
}

func TestUnitHookErrorsKeepsTheMessageWhenATailHangs(t *testing.T) {
	tailReadBound = 50 * time.Millisecond
	t.Cleanup(func() { tailReadBound = 10 * time.Second })
	fast, _ := containerFake()
	read := func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "tail" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return fast(ctx, args...)
	}
	hooks := []HookEventLog{{ID: 3, Events: []map[string]any{{"id": float64(10), "response_status": "internal error"}}}}
	report := GitLabHookErrors(t.Context(), read, hooks)
	if report.Deliveries[0].InternalErrorMessage == "" || report.Exceptions.Error == "" ||
		report.Application.Error == "" || report.Sidekiq.Error == "" {
		t.Fatalf("report=%+v", report)
	}
}
