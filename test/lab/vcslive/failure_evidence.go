package vcslive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The files WriteFailureEvidence leaves beside a failed scenario's evidence.
const (
	DeliveriesFile = "listener-deliveries.json"
	HookEventsFile = "gitlab-hook-events.json"
	// HookErrorsFile holds GitLab's own message for each delivery it recorded
	// without an HTTP status, and the log lines that name a web hook.
	HookErrorsFile = "gitlab-hook-errors.json"
	// ConnectionsFile holds the listener's connection counts.
	ConnectionsFile = "listener-connections.json"
	// BitbucketHooksFile holds each Bitbucket Cloud hook's URL, state and
	// events, and says why no request history accompanies them.
	BitbucketHooksFile = "bitbucket-hook-requests.json"
	// SidekiqMetricsFile holds Sidekiq's queue metrics, or why they are
	// unavailable.
	SidekiqMetricsFile = "sidekiq-metrics.json"
	// QueueJobsFile holds the platform queue's jobs that had not succeeded,
	// with the database sessions waiting on a lock, or why they could not
	// be read.
	QueueJobsFile = "queue-jobs.json"
)

const evidenceBound = 30 * time.Second

// HookEventLog is one repository hook with its recent events. A GitLab that
// cannot answer for a hook leaves Error instead of the events, so one hook's
// failure does not hide the others.
type HookEventLog struct {
	ID     int64            `json:"id"`
	URL    string           `json:"url"`
	Events []map[string]any `json:"events"`
	Error  string           `json:"error,omitempty"`
}

// eventKeys are the fields of a hook event worth keeping: when GitLab sent
// it, what triggered it and what the listener answered. The request's
// headers and body are left out, since they carry the hook's token and the
// push's payload.
var eventKeys = []string{
	"id", "created_at", "trigger", "url", "response_status", "response_body", "execution_duration", "internal_error_message",
}

// WriteFailureEvidence writes what a failed scenario's reader needs to tell a
// hook GitLab sent late or never from one the listener refused, into dir: the
// listener's deliveries and, for GitLab, the repository hooks' recent events
// and Sidekiq's queue metrics and, for each delivery GitLab recorded without an
// HTTP status, its own error message and log lines, and, for Bitbucket Cloud,
// the repository hooks' state, and, for Azure DevOps, the service hook
// subscriptions that deliver to the scenario's listener or that the hooks root
// created, with each one's state and the notifications Azure DevOps recorded
// for it. The listener's connection counts accompany its
// deliveries. When jobs is set, the queue's jobs that have not succeeded and
// the sessions and locks that show a waiting query are read through it into
// QueueJobsFile, or why they could not be read. Each secret is replaced
// wherever it appears.
// Either of in and n may be nil. Sidekiq's metrics need an instance
// administrator's token, so they are read with administrator when it is set
// and with n's token otherwise; a hosted GitLab gives no one that token, so
// metrics that cannot be read are recorded in SidekiqMetricsFile as
// unavailable, with the reason, and fail nothing. container reads GitLab's container and may be nil when the
// container is not named. The files that can be written are written even when
// another fails, and every failure is returned.
func WriteFailureEvidence(ctx context.Context, dir string, in *Ingress, n *Native, administrator string, container ContainerReader, jobs DatabaseReader, secrets ...string) error {
	if in == nil && n == nil && jobs == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: create evidence directory", ErrHook)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), evidenceBound)
	defer cancel()
	var err error
	write := func(name string, value any, fetchErr error) {
		if fetchErr != nil {
			err = errors.Join(err, fetchErr)
			return
		}
		if value == nil {
			return
		}
		raw, marshalErr := json.MarshalIndent(value, "", "  ")
		if marshalErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: encode %s", ErrHook, name))
			return
		}
		text := string(raw) + "\n"
		for _, secret := range secrets {
			if secret != "" {
				text = strings.ReplaceAll(text, secret, "[redacted]")
			}
		}
		if writeErr := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); writeErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: write %s", ErrHook, name))
		}
	}
	if in != nil {
		deliveries := in.Deliveries()
		if deliveries == nil {
			deliveries = []Delivery{}
		}
		write(DeliveriesFile, deliveries, nil)
		write(ConnectionsFile, in.Connections(), nil)
	}
	if n != nil && n.Provider == "gitlab" {
		hooks, hookErr := n.GitLabHookEvents(ctx)
		write(HookEventsFile, hooks, hookErr)
		admin := *n
		if administrator != "" {
			admin.token = administrator
		}
		sidekiq, sidekiqErr := admin.GitLabSidekiqMetrics(ctx)
		if sidekiqErr != nil {
			sidekiq = map[string]any{"unavailable": sidekiqErr.Error()}
		}
		write(SidekiqMetricsFile, sidekiq, nil)
		// The container reads follow the API reads and carry their own deadlines,
		// so a slow container never costs the metrics.
		if report := GitLabHookErrors(ctx, container, hooks); report != nil {
			write(HookErrorsFile, report, nil)
		}
	}
	if n != nil && n.Provider == "azure-devops" {
		write(AzureHookNotificationsFile, n.AzureHookNotifications(ctx), nil)
	}
	if n != nil && n.Provider == "bitbucket-cloud" {
		hooks, hookErr := n.BitbucketHooks(ctx)
		write(BitbucketHooksFile, hooks, hookErr)
	}
	if jobs != nil {
		write(QueueJobsFile, QueueJobs(ctx, jobs), nil)
	}
	return err
}

// GitLabHookEvents reads each hook of the repository and its recent events,
// which GitLab keeps for every delivery it attempted.
func (n *Native) GitLabHookEvents(ctx context.Context) ([]HookEventLog, error) {
	var hooks []struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	base := n.repoPath() + "/hooks"
	if err := n.send(ctx, http.MethodGet, base, nil, &hooks); err != nil {
		return nil, fmt.Errorf("%w: list GitLab hooks", err)
	}
	out := make([]HookEventLog, 0, len(hooks))
	for _, hook := range hooks {
		entry := HookEventLog{ID: hook.ID, URL: hook.URL, Events: []map[string]any{}}
		var events []map[string]any
		if err := n.send(ctx, http.MethodGet, base+"/"+strconv.FormatInt(hook.ID, 10)+"/events", nil, &events); err != nil {
			entry.Error = err.Error()
		}
		for _, event := range events {
			kept := map[string]any{}
			for _, key := range eventKeys {
				if v, ok := event[key]; ok {
					kept[key] = v
				}
			}
			entry.Events = append(entry.Events, kept)
		}
		out = append(out, entry)
	}
	return out, nil
}

// GitLabSidekiqMetrics reads Sidekiq's queue sizes and latencies, which show
// whether hook deliveries wait in GitLab's queue.
func (n *Native) GitLabSidekiqMetrics(ctx context.Context) (map[string]any, error) {
	var metrics map[string]any
	if err := n.send(ctx, http.MethodGet, "/api/v4/sidekiq/compound_metrics", nil, &metrics); err != nil {
		return nil, fmt.Errorf("%w: read Sidekiq metrics", err)
	}
	return metrics, nil
}

// BitbucketHookHistoryAbsent is why BitbucketHooksFile holds no request
// history: Bitbucket Cloud's REST API (version 2.0) has no endpoint for a
// hook's requests, which only the repository's "View requests" page shows
// once the hook's history is enabled. A reader tells a delivery Bitbucket
// never sent from one the tunnel lost with the listener's deliveries and the
// tunnel's log and metrics.
const BitbucketHookHistoryAbsent = "Bitbucket Cloud's REST API serves no hook request history; " +
	"read it on the repository's webhooks page, under View requests"

// BitbucketHook is one repository hook as Bitbucket Cloud reports it. A hook
// that cannot be read leaves Error and what the listing gave, so one hook's
// failure does not hide the others.
type BitbucketHook struct {
	UUID   string   `json:"uuid"`
	URL    string   `json:"url"`
	Active bool     `json:"active"`
	Events []string `json:"events"`
	Error  string   `json:"error,omitempty"`
}

// BitbucketHooksReport is BitbucketHooksFile's content.
type BitbucketHooksReport struct {
	RequestHistory string          `json:"requestHistory"`
	Hooks          []BitbucketHook `json:"hooks"`
}

// BitbucketHooks reads the repository's hooks, each by its own request so
// that a hook that fails to read is recorded beside the ones that do.
func (n *Native) BitbucketHooks(ctx context.Context) (*BitbucketHooksReport, error) {
	var listing struct {
		Values []BitbucketHook `json:"values"`
	}
	base := n.repoPath() + "/hooks"
	if err := n.send(ctx, http.MethodGet, base+"?pagelen=100", nil, &listing); err != nil {
		return nil, fmt.Errorf("%w: list Bitbucket Cloud hooks", err)
	}
	report := &BitbucketHooksReport{RequestHistory: BitbucketHookHistoryAbsent, Hooks: make([]BitbucketHook, 0, len(listing.Values))}
	for _, listed := range listing.Values {
		hook := BitbucketHook{}
		if err := n.send(ctx, http.MethodGet, base+"/"+url.PathEscape(listed.UUID), nil, &hook); err != nil {
			hook = listed
			hook.Error = err.Error()
		}
		if hook.UUID == "" {
			hook.UUID = listed.UUID
		}
		if hook.Events == nil {
			hook.Events = []string{}
		}
		report.Hooks = append(report.Hooks, hook)
	}
	return report, nil
}
