package vcslive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ContainerReader runs a command in GitLab's container and returns what it
// printed. It is how the evidence reaches what only GitLab itself records.
type ContainerReader func(ctx context.Context, args ...string) ([]byte, error)

// containerOutputBound limits what one read keeps, so a log that has grown
// large cannot fill the evidence.
const containerOutputBound = 1 << 20

// DockerContainer reads from the named container by running args in it with
// docker exec. The command inherits ctx's deadline.
func DockerContainer(docker, name string) ContainerReader {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		out := &bounded{limit: containerOutputBound}
		cmd := exec.CommandContext(ctx, docker, append([]string{"exec", name}, args...)...)
		cmd.Stdout = out
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%w: docker exec %s %s: %w", ErrHook, name, args[0], err)
		}
		return out.buf.Bytes(), nil
	}
}

// bounded keeps the first limit bytes written and discards the rest.
type bounded struct {
	buf   bytes.Buffer
	limit int
}

func (b *bounded) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// HookErrorsReport is HookErrorsFile's content: GitLab's own account of each
// delivery it could not make, read from its container.
type HookErrorsReport struct {
	// Deliveries are the hook events whose response_status is no HTTP status,
	// with the message GitLab's hook log keeps for them.
	Deliveries []FailedDelivery `json:"deliveries"`
	// Error says why the hook logs could not be read.
	Error string `json:"error,omitempty"`
	// Exceptions, Application and Sidekiq are the lines of GitLab's logs that
	// name a web hook, newest last. Application is application_json.log, where
	// the web hook service logs "WebHook Error after ...".
	Exceptions  LogExtract `json:"exceptions"`
	Application LogExtract `json:"application"`
	Sidekiq     LogExtract `json:"sidekiq"`
}

// FailedDelivery is one hook event GitLab recorded without an HTTP status.
type FailedDelivery struct {
	HookID         int64  `json:"hookId"`
	EventID        int64  `json:"eventId"`
	CreatedAt      string `json:"createdAt,omitempty"`
	ResponseStatus string `json:"responseStatus"`
	// InternalErrorMessage is the exception message of GitLab's HTTP client,
	// which the hook events API does not return. Empty when the hook log has
	// none.
	InternalErrorMessage string `json:"internalErrorMessage"`
}

// LogExtract is the matching lines of one log, or why it could not be read.
type LogExtract struct {
	Path  string   `json:"path"`
	Lines []string `json:"lines"`
	Error string   `json:"error,omitempty"`
}

// The logs GitLab's Linux package keeps, and how much of each is searched
// and kept.
const (
	exceptionsLog  = "/var/log/gitlab/gitlab-rails/exceptions_json.log"
	applicationLog = "/var/log/gitlab/gitlab-rails/application_json.log"
	sidekiqLog     = "/var/log/gitlab/sidekiq/current"
	logTail        = 5000
	logLinesKept   = 40
	logLineBound   = 4000
	// hookLogQueryFmt reads the hook log table directly, so no Rails process
	// boots. web_hook_logs_daily is the partitioned table GitLab keeps hook
	// logs in, and the events API's ids are its ids.
	hookLogQueryFmt = `SELECT COALESCE(json_agg(json_build_object('id', id, 'internal_error_message', internal_error_message)), '[]'::json) FROM web_hook_logs_daily WHERE id IN (%s)`
)

// failedDeliveries are the events whose response_status is not an HTTP
// status: GitLab writes "internal error" there when its client raised.
func failedDeliveries(hooks []HookEventLog) []FailedDelivery {
	var out []FailedDelivery
	for _, hook := range hooks {
		for _, event := range hook.Events {
			if numeric(event["response_status"]) {
				continue
			}
			d := FailedDelivery{HookID: hook.ID, ResponseStatus: fmt.Sprint(event["response_status"])}
			if id, ok := event["id"].(float64); ok {
				d.EventID = int64(id)
			}
			d.CreatedAt, _ = event["created_at"].(string)
			out = append(out, d)
		}
	}
	return out
}

func numeric(status any) bool {
	switch v := status.(type) {
	case float64:
		return true
	case string:
		_, err := strconv.Atoi(v)
		return err == nil
	default:
		return false
	}
}

// GitLabHookErrors reads GitLab's own record of the failed deliveries: the
// hook log's message for each and the log lines that name a web hook. It
// returns nil when there is no failed delivery. A read that fails is
// recorded in the report, so the rest of it is still kept.
func GitLabHookErrors(ctx context.Context, read ContainerReader, hooks []HookEventLog) *HookErrorsReport {
	failed := failedDeliveries(hooks)
	if len(failed) == 0 {
		return nil
	}
	report := &HookErrorsReport{Deliveries: failed}
	if read == nil {
		report.Error = "GitLab's container is not named, so its logs were not read"
		report.Exceptions = LogExtract{Path: exceptionsLog, Lines: []string{}, Error: report.Error}
		report.Application = LogExtract{Path: applicationLog, Lines: []string{}, Error: report.Error}
		report.Sidekiq = LogExtract{Path: sidekiqLog, Lines: []string{}, Error: report.Error}
		return report
	}
	// The cheap tails run first and the slow message read last, each under its
	// own deadline, so no read starves another.
	report.Exceptions = logLines(ctx, read, exceptionsLog, "WebHook")
	report.Application = logLines(ctx, read, applicationLog, "WebHook Error")
	report.Sidekiq = logLines(ctx, read, sidekiqLog, "WebHookWorker", "WebHook Error")
	report.readMessages(ctx, read)
	return report
}

func (r *HookErrorsReport) readMessages(ctx context.Context, read ContainerReader) {
	ids := make([]string, 0, len(r.Deliveries))
	for _, d := range r.Deliveries {
		ids = append(ids, strconv.FormatInt(d.EventID, 10))
	}
	raw, err := readWithin(ctx, read, messageReadBound, "gitlab-psql", "-d", "gitlabhq_production", "-t", "-A", "-c", fmt.Sprintf(hookLogQueryFmt, strings.Join(ids, ",")))
	if err != nil {
		r.Error = err.Error()
		return
	}
	// psql may print notices before its result; the result is the
	// last line that is a JSON array.
	var rows []struct {
		ID      int64   `json:"id"`
		Message *string `json:"internal_error_message"` //nolint:tagliatelle // GitLab's column
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	decodeErr := fmt.Errorf("%w: gitlab-psql printed no hook log rows", ErrHook)
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			decodeErr = json.Unmarshal([]byte(lines[i]), &rows)
			break
		}
	}
	if decodeErr != nil {
		r.Error = decodeErr.Error()
		return
	}
	for _, row := range rows {
		for i := range r.Deliveries {
			if r.Deliveries[i].EventID == row.ID && row.Message != nil {
				r.Deliveries[i].InternalErrorMessage = *row.Message
			}
		}
	}
}

// logLines keeps the last logLinesKept lines of the log's tail that contain
// any of matches, each cut to logLineBound.
func logLines(ctx context.Context, read ContainerReader, path string, matches ...string) LogExtract {
	out := LogExtract{Path: path, Lines: []string{}}
	raw, err := readWithin(ctx, read, tailReadBound, "tail", "-n", strconv.Itoa(logTail), path)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if slices.ContainsFunc(matches, func(m string) bool { return strings.Contains(line, m) }) {
			out.Lines = append(out.Lines, line[:min(len(line), logLineBound)])
		}
	}
	if len(out.Lines) > logLinesKept {
		out.Lines = out.Lines[len(out.Lines)-logLinesKept:]
	}
	return out
}

// Each container read has its own deadline. A tail is a file read and takes
// moments; the hook log query starts a database client and has room to be
// slow. The deadlines are variables so a test can shorten them.
var (
	tailReadBound    = 10 * time.Second
	messageReadBound = 90 * time.Second
)

// readWithin runs one container read under its own deadline. The deadline
// derives from ctx without its cancellation or deadline, so a read that ran
// long, or a caller whose budget is spent, never shortens another read.
func readWithin(ctx context.Context, read ContainerReader, bound time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bound)
	defer cancel()
	return read(ctx, args...)
}
